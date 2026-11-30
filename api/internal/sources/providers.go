package sources

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os/exec"
	"strings"
	"time"
)

// Spec 010 US3 (FR-007): Pluggable TranscriptProvider cascade
// (Supadata -> TranscriptAPI -> Direct Innertube/Watch/yt-dlp -> optional legacy youtube-transcript.ai).

// TranscriptProvider is a pluggable server-side YouTube caption source.
type TranscriptProvider interface {
	Name() string
	Enabled() bool
	Fetch(ctx context.Context, videoID, rawURL, language string) (CaptionResult, error)
}

type supadataProvider struct{ cfg Config }

func (p supadataProvider) Name() string  { return "supadata" }
func (p supadataProvider) Enabled() bool { return strings.TrimSpace(p.cfg.SupadataAPIKey) != "" }

func (p supadataProvider) Fetch(ctx context.Context, videoID, rawURL, language string) (CaptionResult, error) {
	base := or(p.cfg.SupadataBaseURL, "https://api.supadata.ai/v1/youtube/transcript")
	q := url.Values{}
	q.Set("url", rawURL)
	if l := baseLanguage(language); l != "" {
		q.Set("lang", l)
	}
	reqCtx, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, base+"?"+q.Encode(), nil)
	if err != nil {
		return CaptionResult{}, &CaptionError{Code: "network", Message: err.Error()}
	}
	req.Header.Set("x-api-key", p.cfg.SupadataAPIKey)
	resp, err := p.cfg.client().Do(req)
	if err != nil {
		return CaptionResult{}, &CaptionError{Code: "network", Message: err.Error()}
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusTooManyRequests {
		return CaptionResult{}, &CaptionError{Code: "rate_limited", Message: "Supadata limitou temporariamente (429)."}
	}
	if resp.StatusCode == http.StatusNotFound {
		return CaptionResult{}, &CaptionError{Code: "no_captions", Message: "Supadata não encontrou legenda para este vídeo."}
	}
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return CaptionResult{}, &CaptionError{Code: "network", Message: fmt.Sprintf("Supadata HTTP %d.", resp.StatusCode)}
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, captionBytes))
	if err != nil {
		return CaptionResult{}, &CaptionError{Code: "network", Message: err.Error()}
	}
	var parsed struct {
		Lang    string          `json:"lang"`
		Content json.RawMessage `json:"content"`
		Title   string          `json:"title"`
	}
	if json.Unmarshal(body, &parsed) != nil {
		return CaptionResult{}, &CaptionError{Code: "network", Message: "Resposta inválida do Supadata."}
	}
	text := extractTranscriptPayloadText(parsed.Content)
	if text == "" {
		return CaptionResult{}, &CaptionError{Code: "no_captions", Message: "Supadata retornou legenda vazia."}
	}
	return CaptionResult{
		Title:    parsed.Title,
		Language: or(parsed.Lang, language),
		Content:  CleanTranscript(text),
		Route:    "supadata",
	}, nil
}

type transcriptAPIProvider struct{ cfg Config }

func (p transcriptAPIProvider) Name() string  { return "transcriptapi" }
func (p transcriptAPIProvider) Enabled() bool { return strings.TrimSpace(p.cfg.TranscriptAPIKey) != "" }

func (p transcriptAPIProvider) Fetch(ctx context.Context, videoID, rawURL, language string) (CaptionResult, error) {
	base := or(p.cfg.TranscriptAPIBase, "https://transcriptapi.com/api/v2/youtube/transcript")
	q := url.Values{}
	q.Set("video_url", rawURL)
	if l := baseLanguage(language); l != "" {
		q.Set("lang", l)
	}
	reqCtx, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, base+"?"+q.Encode(), nil)
	if err != nil {
		return CaptionResult{}, &CaptionError{Code: "network", Message: err.Error()}
	}
	req.Header.Set("Authorization", "Bearer "+p.cfg.TranscriptAPIKey)
	resp, err := p.cfg.client().Do(req)
	if err != nil {
		return CaptionResult{}, &CaptionError{Code: "network", Message: err.Error()}
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusTooManyRequests {
		return CaptionResult{}, &CaptionError{Code: "rate_limited", Message: "TranscriptAPI limitou temporariamente (429)."}
	}
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return CaptionResult{}, &CaptionError{Code: "network", Message: fmt.Sprintf("TranscriptAPI HTTP %d.", resp.StatusCode)}
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, captionBytes))
	if err != nil {
		return CaptionResult{}, &CaptionError{Code: "network", Message: err.Error()}
	}
	var parsed struct {
		Title      string          `json:"title"`
		Language   string          `json:"language"`
		Transcript json.RawMessage `json:"transcript"`
		Content    json.RawMessage `json:"content"`
	}
	if json.Unmarshal(body, &parsed) != nil {
		return CaptionResult{}, &CaptionError{Code: "network", Message: "Resposta inválida do TranscriptAPI."}
	}
	raw := parsed.Transcript
	if len(raw) == 0 {
		raw = parsed.Content
	}
	text := extractTranscriptPayloadText(raw)
	if text == "" {
		return CaptionResult{}, &CaptionError{Code: "no_captions", Message: "TranscriptAPI retornou legenda vazia."}
	}
	return CaptionResult{
		Title:    parsed.Title,
		Language: or(parsed.Language, language),
		Content:  CleanTranscript(text),
		Route:    "transcriptapi",
	}, nil
}

func extractTranscriptPayloadText(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	var asStr string
	if json.Unmarshal(raw, &asStr) == nil && strings.TrimSpace(asStr) != "" {
		return asStr
	}
	var segments []struct {
		Text string `json:"text"`
	}
	if json.Unmarshal(raw, &segments) == nil && len(segments) > 0 {
		lines := make([]string, 0, len(segments))
		for _, seg := range segments {
			if t := strings.TrimSpace(seg.Text); t != "" {
				lines = append(lines, t)
			}
		}
		return strings.Join(lines, "\n")
	}
	return ""
}

type ytDlpProvider struct{ cfg Config }

func (p ytDlpProvider) Name() string  { return "ytdlp" }
func (p ytDlpProvider) Enabled() bool { return strings.TrimSpace(p.cfg.YtDlpPath) != "" }

func (p ytDlpProvider) Fetch(ctx context.Context, videoID, rawURL, language string) (CaptionResult, error) {
	runCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	args := []string{"--skip-download", "--dump-single-json", "--no-warnings"}
	if strings.TrimSpace(p.cfg.ProxyURL) != "" {
		args = append(args, "--proxy", strings.TrimSpace(p.cfg.ProxyURL))
	}
	args = append(args, rawURL)
	out, err := exec.CommandContext(runCtx, p.cfg.YtDlpPath, args...).Output()
	if err != nil {
		return CaptionResult{}, &CaptionError{Code: "network", Message: "yt-dlp não conseguiu ler os metadados de legenda."}
	}
	var meta struct {
		Title             string `json:"title"`
		Subtitles         map[string][]struct {
			Ext string `json:"ext"`
			URL string `json:"url"`
		} `json:"subtitles"`
		AutomaticCaptions map[string][]struct {
			Ext string `json:"ext"`
			URL string `json:"url"`
		} `json:"automatic_captions"`
	}
	if json.Unmarshal(out, &meta) != nil {
		return CaptionResult{}, &CaptionError{Code: "network", Message: "Saída inválida do yt-dlp."}
	}
	pickFrom := func(source map[string][]struct {
		Ext string `json:"ext"`
		URL string `json:"url"`
	}, auto bool) (ytCaptionTrack, bool) {
		target := baseLanguage(language)
		for lang, fmts := range source {
			if target != "" && baseLanguage(lang) != target {
				continue
			}
			for _, f := range fmts {
				if f.Ext == "json3" || f.Ext == "srv3" || f.Ext == "srv1" {
					kind := ""
					if auto {
						kind = "asr"
					}
					return ytCaptionTrack{BaseURL: f.URL, LanguageCode: lang, Kind: kind}, true
				}
			}
		}
		return ytCaptionTrack{}, false
	}
	if track, ok := pickFrom(meta.Subtitles, false); ok {
		return p.cfg.downloadTrackContent(ctx, track, "ytdlp", meta.Title)
	}
	if track, ok := pickFrom(meta.AutomaticCaptions, true); ok {
		return p.cfg.downloadTrackContent(ctx, track, "ytdlp", meta.Title)
	}
	return CaptionResult{}, &CaptionError{Code: "no_captions", Message: "yt-dlp não encontrou legendas para este vídeo."}
}

func (c Config) legacyEnabled() bool {
	if c.LegacyFallback == nil {
		return true
	}
	return *c.LegacyFallback
}

// FetchYoutubeCaptionCascade runs Layers 2 & 3 (managed providers -> direct Go Innertube/Watch/yt-dlp)
// plus optional Layer 4 legacy fallback when includeLegacy is true. Stops immediately on definitive errors.
func (c Config) FetchYoutubeCaptionCascade(ctx context.Context, rawURL, language string) (CaptionResult, error) {
	return c.FetchYoutubeCaptionCascadeOpts(ctx, rawURL, language, true)
}

// FetchYoutubeCaptionCascadeOpts runs the pluggable server cascade with control over legacy fallback.
func (c Config) FetchYoutubeCaptionCascadeOpts(ctx context.Context, rawURL, language string, includeLegacy bool) (CaptionResult, error) {
	videoID := YoutubeID(rawURL)
	if videoID == "" {
		return CaptionResult{}, &CaptionError{Code: "unavailable", Message: "Esse link não parece ser de um vídeo do YouTube.", Definitive: true}
	}
	canonicalURL := "https://www.youtube.com/watch?v=" + videoID
	var lastErr error

	// Layer 2: Managed pluggable API providers (Supadata -> TranscriptAPI)
	for _, prov := range []TranscriptProvider{supadataProvider{cfg: c}, transcriptAPIProvider{cfg: c}} {
		if !prov.Enabled() {
			continue
		}
		res, err := prov.Fetch(ctx, videoID, canonicalURL, language)
		if err == nil {
			return res, nil
		}
		var ce *CaptionError
		if errors.As(err, &ce) && ce.Definitive {
			return CaptionResult{}, err
		}
		lastErr = err
	}

	// Layer 3: Direct Go routes (Innertube multi-profile -> /watch HTML -> optional yt-dlp)
	res, err := c.FetchInnertubeCaptions(ctx, videoID, language)
	if err == nil {
		return res, nil
	}
	var ce *CaptionError
	if errors.As(err, &ce) && ce.Definitive {
		return CaptionResult{}, err
	}
	lastErr = err

	res, err = c.FetchWatchCaptions(ctx, videoID, language)
	if err == nil {
		return res, nil
	}
	if errors.As(err, &ce) && ce.Definitive {
		return CaptionResult{}, err
	}
	lastErr = err

	dlp := ytDlpProvider{cfg: c}
	if dlp.Enabled() {
		res, err = dlp.Fetch(ctx, videoID, canonicalURL, language)
		if err == nil {
			return res, nil
		}
		if errors.As(err, &ce) && ce.Definitive {
			return CaptionResult{}, err
		}
		lastErr = err
	}

	// Optional legacy fallback (youtube-transcript.ai) only if enabled
	if includeLegacy && c.legacyEnabled() {
		res, err = c.FetchLegacyYoutubeTranscript(ctx, canonicalURL, language)
		if err == nil {
			return res, nil
		}
		lastErr = err
	}

	if lastErr == nil {
		lastErr = &CaptionError{Code: "no_captions", Message: "Este vídeo não tem legendas disponíveis."}
	}
	return CaptionResult{}, lastErr
}
