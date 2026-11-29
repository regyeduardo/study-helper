package sources

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"strings"
)

// The legenda of a YouTube video by youtube-transcript.ai (sources.controller.ts, fetchYoutubeTranscriptController): the one of the
// spoken language, made by people when there is one; an automatic one without the repeats of the rolling captions.

var (
	languageLine = regexp.MustCompile(`(?m)^Language:\s*([\w-]+)(\s*\(auto-generated\))?`)
	othersLine   = regexp.MustCompile(`(?m)^Other available languages:\s*(.+)$`)
	otherTrack   = regexp.MustCompile(`([\w-]+)\s*\(([\w-]+)\)(\s*\[auto\])?`)
)

type captionTrack struct {
	code, language string
	auto           bool
}

func baseLanguage(code string) string {
	return strings.ToLower(strings.Split(strings.TrimPrefix(code, "a-"), "-")[0])
}

func captionTracks(body string) (*captionTrack, []captionTrack) {
	var current *captionTrack
	all := []captionTrack{}
	if found := languageLine.FindStringSubmatch(body); found != nil {
		current = &captionTrack{code: found[1], language: found[1], auto: found[2] != ""}
		all = append(all, *current)
	}
	if found := othersLine.FindStringSubmatch(body); found != nil {
		for _, match := range otherTrack.FindAllStringSubmatch(found[1], -1) {
			all = append(all, captionTrack{code: match[1], language: match[2], auto: match[3] != "" || strings.HasPrefix(match[1], "a-")})
		}
	}
	return current, all
}

func bestTrack(body, language string) *captionTrack {
	current, all := captionTracks(body)
	spoken := ""
	if language != "" {
		spoken = baseLanguage(language)
	} else {
		guess := ""
		if current != nil {
			guess = current.language
		}
		for _, track := range all {
			if track.auto {
				guess = track.language
				break
			}
		}
		spoken = baseLanguage(guess)
	}
	var first *captionTrack
	for i := range all {
		if baseLanguage(all[i].language) != spoken {
			continue
		}
		if !all[i].auto {
			return &all[i]
		}
		if first == nil {
			first = &all[i]
		}
	}
	return first
}

func transcriptBody(body string) string {
	if marker := strings.Index(body, "## Transcript"); marker >= 0 {
		return body[marker+len("## Transcript"):]
	}
	return body
}

func repeatsLastRun(keys []string, size int) bool {
	end := len(keys)
	for offset := 1; offset <= size; offset++ {
		if keys[end-offset] != keys[end-size-offset] {
			return false
		}
	}
	return true
}

// CollapseRepeats takes out of a line of an automatic legenda the run of 3 to 12 words it repeats right after (collapseRepeats).
func CollapseRepeats(line string) string {
	kept := []string{}
	keys := []string{}
	for _, word := range strings.Fields(line) {
		kept = append(kept, word)
		keys = append(keys, strings.ToLower(word))
		for size := min(12, len(keys)/2); size >= 3; size-- {
			if !repeatsLastRun(keys, size) {
				continue
			}
			kept, keys = kept[:len(kept)-size], keys[:len(keys)-size]
			break
		}
	}
	return strings.Join(kept, " ")
}

// CleanTranscript drops the blank lines and the ones said before, by their words in small letters (cleanTranscript).
func CleanTranscript(raw string) string {
	seen := map[string]bool{}
	kept := []string{}
	for _, line := range strings.Split(raw, "\n") {
		text := strings.TrimSpace(line)
		if text == "" {
			continue
		}
		key := strings.Join(strings.Fields(strings.ToLower(text)), " ")
		if seen[key] {
			continue
		}
		seen[key] = true
		kept = append(kept, text)
	}
	return strings.TrimSpace(strings.Join(kept, "\n"))
}

func (c Config) caption(ctx context.Context, id, language string) (string, error) {
	query := ""
	if language != "" {
		query = "?lang=" + url.QueryEscape(language)
	}
	status, body, err := c.get(ctx, or(c.Transcript, youtubeTranscipt)+id+".txt"+query, nil, captionTime, captionBytes)
	if errors.Is(err, errTooBig) {
		return "", said("A legenda é grande demais para ler (mais de 8 MB).")
	}
	if err != nil {
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		return "", said("O youtube-transcript.ai não respondeu. Tente de novo ou use o Gemini nas Configurações.")
	}
	switch {
	case status == http.StatusNotFound:
		return "", said("Esse vídeo não tem legenda que dê pra ler pelo youtube-transcript.ai.")
	case status == http.StatusTooManyRequests:
		return "", said("O youtube-transcript.ai pediu pra esperar (uso justo). Tente em alguns minutos ou use o Gemini.")
	case status < 200 || status > 299:
		return "", said(fmt.Sprintf("O youtube-transcript.ai recusou (%d).", status))
	}
	return string(body), nil
}

// YoutubeTranscript is a video's legenda and title (fetchYoutubeTranscriptController); `language` "" is the one the video speaks.
func (c Config) YoutubeTranscript(ctx context.Context, link, language string) (Fetched, error) {
	id := YoutubeID(link)
	if id == "" {
		return Fetched{}, said("Esse link não parece ser de um vídeo do YouTube.")
	}
	body, err := c.caption(ctx, id, language)
	if err != nil {
		return Fetched{}, err
	}
	best := bestTrack(body, language)
	current, _ := captionTracks(body)
	if best != nil && (current == nil || best.code != current.code || best.auto != current.auto) {
		if body, err = c.caption(ctx, id, best.code); err != nil {
			return Fetched{}, err
		}
	}
	auto := false
	if now, _ := captionTracks(body); now != nil {
		auto = now.auto
	}
	text := transcriptBody(body)
	if auto {
		lines := strings.Split(text, "\n")
		for i, line := range lines {
			lines[i] = CollapseRepeats(line)
		}
		text = strings.Join(lines, "\n")
	}
	content := CleanTranscript(text)
	if content == "" {
		return Fetched{}, said("A legenda veio vazia.")
	}
	return Fetched{Title: c.YoutubeTitle(ctx, link), Content: content}, nil
}
