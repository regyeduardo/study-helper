// Package sources reads, in Go, the material of a source the way the app reads it (src/controllers/sources.controller.ts and
// src/lib/generation/inputs.ts, resolveInput): a link's page through the Jina reader, a YouTube video's legenda through
// youtube-transcript.ai and its title by oEmbed, the text of a file kept in the App (PDF, Word, subtitle, text), a topic. T207: a
// generation whose material has to be read first no longer goes to the Chromium.
package sources

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"
)

// The services the app reads sources with (sources.controller.ts).
const (
	jinaReader       = "https://r.jina.ai/"
	youtubeTranscipt = "https://youtube-transcript.ai/transcript/"
	youtubeOEmbed    = "https://www.youtube.com/oembed"
	noEmbed          = "https://noembed.com/embed"
)

// The most a service's answer may have, and how long it may take.
const (
	pageBytes    = 8 << 20
	captionBytes = 8 << 20
	titleBytes   = 1 << 20
	pageTime     = 2 * time.Minute
	captionTime  = time.Minute
	titleTime    = 15 * time.Second
)

var (
	youtubeIDRe = regexp.MustCompile(`^[a-zA-Z0-9_-]{11}$`)
	webURL      = regexp.MustCompile(`^https?://[^\s/$.?#].\S*$`)
	jinaTitle   = regexp.MustCompile(`(?m)^Title:[ \t]*(.+)$`)
)

// Config is where the sources are read; an empty field is the service the app uses. The tests give fake ones.
type Config struct {
	// HTTP asks the services (the reader, the legendas, the titles); nil is a client of its own.
	HTTP *http.Client
	// Jina, Transcript, OEmbed and NoEmbed are the addresses of the services.
	Jina, Transcript, OEmbed, NoEmbed string
	// Lookup finds the addresses of a name, to refuse a link to an internal network; nil asks the system.
	Lookup func(ctx context.Context, host string) ([]net.IPAddr, error)
	// Private lets Download reach an address of an internal network (only the tests, whose fake services are local).
	Private bool
	// Spec 010: resilient multi-provider YouTube caption configuration (all optional).
	SupadataAPIKey    string
	SupadataBaseURL   string
	TranscriptAPIKey  string
	TranscriptAPIBase string
	ProxyURL          string
	YtDlpPath         string
	// LegacyFallback enables youtube-transcript.ai as last resort when nil (default true for backward compat) or *true.
	LegacyFallback *bool
	// InnertubeURL and WatchBaseURL override YouTube endpoints in tests.
	InnertubeURL string
	WatchBaseURL string
}

// Error is a source that could not be read, in the words the app says it (SourceError).
type Error struct{ Message string }

func (e *Error) Error() string { return e.Message }

func said(message string) error { return &Error{Message: message} }

// Fetched is a page or a video read: its title and its text.
type Fetched struct {
	Title, Content string
}

// Settings are what the person chose for reading sources (Configurações › Links): who reads a YouTube legenda and in which language.
type Settings struct {
	// Reader is "youtube-transcript" or "gemini".
	Reader   string
	Language string
}

// Resolved is a link read as resolveInput gives it: the material, the title, and the origin's input ("url" or "youtube").
type Resolved struct {
	Content, Title, Input string
}

// YoutubeID extracts the canonical 11-character YouTube video ID from any supported URL format
// (watch, m.youtube, youtu.be, shorts, live, embed, /v/, with any query parameter order).
func YoutubeID(link string) string {
	raw := strings.TrimSpace(link)
	if raw == "" {
		return ""
	}
	if !strings.Contains(raw, "://") {
		raw = "https://" + raw
	}
	u, err := url.Parse(raw)
	if err != nil {
		return ""
	}
	host := strings.ToLower(u.Hostname())
	host = strings.TrimPrefix(host, "www.")
	host = strings.TrimPrefix(host, "m.")
	host = strings.TrimPrefix(host, "music.")
	var candidate string
	switch host {
	case "youtu.be":
		segs := strings.Split(strings.Trim(u.Path, "/"), "/")
		if len(segs) > 0 {
			candidate = segs[0]
		}
	case "youtube.com", "youtube-nocookie.com":
		p := strings.Trim(u.Path, "/")
		switch {
		case p == "watch" || p == "":
			candidate = u.Query().Get("v")
		default:
			segs := strings.Split(p, "/")
			if len(segs) >= 2 {
				switch segs[0] {
				case "shorts", "live", "embed", "v":
					candidate = segs[1]
				}
			}
			if candidate == "" {
				candidate = u.Query().Get("v")
			}
		}
	default:
		return ""
	}
	if youtubeIDRe.MatchString(candidate) {
		return candidate
	}
	return ""
}

// IsWebURL says the link is of a site (http or https).
func IsWebURL(link string) bool { return webURL.MatchString(strings.TrimSpace(link)) }

func (c Config) client() *http.Client {
	if c.HTTP != nil {
		return c.HTTP
	}
	return http.DefaultClient
}

func or(value, fallback string) string {
	if value != "" {
		return value
	}
	return fallback
}

// get asks a service, within the time; the body is read up to the limit (more: errTooBig).
func (c Config) get(ctx context.Context, address string, header http.Header, limit time.Duration, most int64) (int, []byte, error) {
	ctx, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, address, nil)
	if err != nil {
		return 0, nil, err
	}
	for key, values := range header {
		request.Header[key] = values
	}
	response, err := c.client().Do(request)
	if err != nil {
		return 0, nil, err
	}
	defer response.Body.Close()
	body, err := io.ReadAll(io.LimitReader(response.Body, most+1))
	if err != nil {
		return response.StatusCode, nil, err
	}
	if int64(len(body)) > most {
		return response.StatusCode, nil, errTooBig
	}
	return response.StatusCode, body, nil
}

var errTooBig = errors.New("too big")

// WebPage is a site's page read by the Jina reader (fetchWebPageController); an address of an internal network is never asked.
func (c Config) WebPage(ctx context.Context, link string) (Fetched, error) {
	link = strings.TrimSpace(link)
	if err := c.Public(ctx, link); err != nil {
		return Fetched{}, err
	}
	header := http.Header{}
	header.Set("Accept", "text/plain")
	header.Set("X-Respond-With", "markdown")
	header.Set("X-Retain-Images", "none")
	header.Set("X-Remove-Selector", "header, footer, nav, aside, [role=navigation], [role=banner], [role=contentinfo], .noprint")
	status, body, err := c.get(ctx, or(c.Jina, jinaReader)+link, header, pageTime, pageBytes)
	if errors.Is(err, errTooBig) {
		return Fetched{}, said("A página é grande demais para ler (mais de 8 MB de texto).")
	}
	if err != nil {
		if ctx.Err() != nil {
			return Fetched{}, ctx.Err()
		}
		return Fetched{}, said("Não consegui ler o site agora (o leitor Jina não respondeu).")
	}
	if status == http.StatusTooManyRequests {
		return Fetched{}, said("O leitor de sites (Jina) pediu pra esperar: o limite grátis por minuto acabou.")
	}
	if status < 200 || status > 299 {
		return Fetched{}, said(fmt.Sprintf("O site não pôde ser lido (%d).", status))
	}
	text := string(body)
	title := link
	if found := jinaTitle.FindStringSubmatch(text); found != nil && strings.TrimSpace(found[1]) != "" {
		title = strings.TrimSpace(found[1])
	}
	content := text
	if marker := strings.Index(text, "Markdown Content:"); marker >= 0 {
		content = text[marker+len("Markdown Content:"):]
	}
	content = strings.TrimSpace(content)
	if content == "" {
		return Fetched{}, said("O site não tem texto que dê pra ler.")
	}
	return Fetched{Title: title, Content: content}, nil
}

// YoutubeTitle is the video's title by oEmbed, else by noembed, else "Vídeo do YouTube" (youtubeTitle).
func (c Config) YoutubeTitle(ctx context.Context, link string) string {
	for _, endpoint := range []string{or(c.OEmbed, youtubeOEmbed) + "?format=json&url=" + url.QueryEscape(link), or(c.NoEmbed, noEmbed) + "?url=" + url.QueryEscape(link)} {
		status, body, err := c.get(ctx, endpoint, nil, titleTime, titleBytes)
		if err != nil || status < 200 || status > 299 {
			continue
		}
		var answer struct {
			Title string `json:"title"`
		}
		if json.Unmarshal(body, &answer) == nil && answer.Title != "" {
			return answer.Title
		}
	}
	return "Vídeo do YouTube"
}

// Link is a link read as resolveInput reads it: a YouTube video by its legenda, any other site by its page.
func (c Config) Link(ctx context.Context, link string, settings Settings, progress func(string)) (Resolved, error) {
	link = strings.TrimSpace(link)
	if YoutubeID(link) != "" {
		progress("Lendo a legenda do vídeo")
		var fetched Fetched
		var err error
		if settings.Reader == "gemini" {
			// the Gemini key of Configurações › Links stays in the device: the index goes to the account without any key
			err = said("Falta a chave do Gemini nas Configurações (é grátis no Google AI Studio).")
		} else {
			fetched, err = c.YoutubeTranscript(ctx, link, settings.Language)
		}
		if err != nil {
			return Resolved{}, err
		}
		return Resolved{Content: "# " + fetched.Title + "\n\n" + fetched.Content, Title: fetched.Title, Input: "youtube"}, nil
	}
	if !IsWebURL(link) {
		return Resolved{}, said("Esse endereço não parece um link de site (precisa começar com http:// ou https://).")
	}
	progress("Lendo a página")
	fetched, err := c.WebPage(ctx, link)
	if err != nil {
		return Resolved{}, err
	}
	return Resolved{Content: "# " + fetched.Title + "\n\n" + fetched.Content, Title: fetched.Title, Input: "url"}, nil
}
