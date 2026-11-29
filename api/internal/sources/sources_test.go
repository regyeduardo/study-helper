package sources

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
)

// T207: what the app reads of a source (src/controllers/sources.controller.ts, src/lib/generation/inputs.ts), read the same way in Go.
// The tables are the ones of src/test/generation/links.test.ts and youtube-caption-choice.test.ts.

const jinaBody = "Title: Página de Teste\n\nURL Source: https://exemplo.com/a\n\nMarkdown Content:\n# Olá\n\nTexto da página.\n"

// asked is what a fake service received.
type asked struct {
	mu    sync.Mutex
	calls []*http.Request
}

func (a *asked) add(r *http.Request) {
	a.mu.Lock()
	a.calls = append(a.calls, r)
	a.mu.Unlock()
}

func (a *asked) all() []*http.Request {
	a.mu.Lock()
	defer a.mu.Unlock()
	return append([]*http.Request(nil), a.calls...)
}

// public says every name is a public address, as a real site is.
func public(context.Context, string) ([]net.IPAddr, error) {
	return []net.IPAddr{{IP: net.ParseIP("93.184.216.34")}}, nil
}

// services is one fake for all the services a source is read from; `answer` gets the request and writes the answer.
func services(t *testing.T, answer func(w http.ResponseWriter, r *http.Request)) (Config, *asked) {
	t.Helper()
	seen := &asked{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen.add(r)
		answer(w, r)
	}))
	t.Cleanup(server.Close)
	return Config{HTTP: server.Client(), Jina: server.URL + "/jina/", Transcript: server.URL + "/yt/transcript/", OEmbed: server.URL + "/oembed", NoEmbed: server.URL + "/noembed", Lookup: public}, seen
}

func TestYoutubeIDAndWebLinks(t *testing.T) {
	for link, id := range map[string]string{
		"https://www.youtube.com/watch?v=dQw4w9WgXcQ": "dQw4w9WgXcQ",
		"https://youtu.be/dQw4w9WgXcQ?t=10":           "dQw4w9WgXcQ",
		"https://m.youtube.com/shorts/dQw4w9WgXcQ":    "dQw4w9WgXcQ",
		"youtube.com/embed/dQw4w9WgXcQ":               "dQw4w9WgXcQ",
		"https://www.youtube.com/live/dQw4w9WgXcQ":    "dQw4w9WgXcQ",
		"https://exemplo.com/watch?v=dQw4w9WgXcQ":     "",
	} {
		if got := YoutubeID(link); got != id {
			t.Errorf("YoutubeID(%s) = %q, want %q", link, got, id)
		}
	}
	if !IsWebURL("https://exemplo.com/a") || IsWebURL("ftp://x.com") || IsWebURL("exemplo.com") {
		t.Fatal("IsWebURL")
	}
}

func TestAWebPageIsReadThroughTheJinaReaderAsTheAppReadsIt(t *testing.T) {
	cfg, seen := services(t, func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte(jinaBody)) })
	page, err := cfg.WebPage(context.Background(), " https://exemplo.com/a?b=1 ")
	if err != nil {
		t.Fatal(err)
	}
	call := seen.all()[0]
	if call.URL.RequestURI() != "/jina/https://exemplo.com/a?b=1" || call.Header.Get("Accept") != "text/plain" || call.Header.Get("X-Respond-With") != "markdown" || call.Header.Get("X-Retain-Images") != "none" ||
		call.Header.Get("X-Remove-Selector") != "header, footer, nav, aside, [role=navigation], [role=banner], [role=contentinfo], .noprint" {
		t.Fatalf("asked %s %v", call.URL.RequestURI(), call.Header)
	}
	if page != (Fetched{Title: "Página de Teste", Content: "# Olá\n\nTexto da página."}) {
		t.Fatalf("page %+v", page)
	}
	// without the reader's headers: the address as the title and the whole body
	cfg, _ = services(t, func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte("só texto")) })
	if page, _ := cfg.WebPage(context.Background(), "https://exemplo.com"); page != (Fetched{Title: "https://exemplo.com", Content: "só texto"}) {
		t.Fatalf("plain %+v", page)
	}
	for status, message := range map[int]string{429: "O leitor de sites (Jina) pediu pra esperar: o limite grátis por minuto acabou.", 451: "O site não pôde ser lido (451)."} {
		cfg, _ = services(t, func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(status) })
		if _, err := cfg.WebPage(context.Background(), "https://exemplo.com"); err == nil || err.Error() != message {
			t.Fatalf("%d: %v", status, err)
		}
	}
	cfg, _ = services(t, func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("Title: x\nMarkdown Content:\n   "))
	})
	if _, err := cfg.WebPage(context.Background(), "https://exemplo.com"); err == nil || err.Error() != "O site não tem texto que dê pra ler." {
		t.Fatalf("empty: %v", err)
	}
	cfg.Jina = "http://127.0.0.1:1/"
	var said *Error
	if _, err := cfg.WebPage(context.Background(), "https://exemplo.com"); !errors.As(err, &said) || err.Error() != "Não consegui ler o site agora (o leitor Jina não respondeu)." {
		t.Fatalf("offline: %v", err)
	}
}

func TestAnAddressOfAnInternalNetworkIsNeverRead(t *testing.T) {
	cfg, seen := services(t, func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte(jinaBody)) })
	cfg.Lookup = func(_ context.Context, host string) ([]net.IPAddr, error) {
		if host == "intranet.exemplo.com" {
			return []net.IPAddr{{IP: net.ParseIP("192.168.0.10")}}, nil
		}
		return public(context.Background(), host)
	}
	for _, link := range []string{"http://127.0.0.1/admin", "http://localhost:8080/", "http://10.0.0.5/x", "http://[::1]/", "http://169.254.169.254/latest/meta-data", "https://intranet.exemplo.com/a", "http://0.0.0.0/", "http://100.64.1.1/", "http://[fd00::1]/", "http://servidor.localhost/"} {
		if _, err := cfg.WebPage(context.Background(), link); err == nil || err.Error() != internalAddress {
			t.Errorf("%s: %v", link, err)
		}
	}
	if len(seen.all()) != 0 {
		t.Fatalf("the reader was asked %d times", len(seen.all()))
	}
	// a file kept in a service of its own (Filebin) is fetched by the server itself: an internal address is refused at the connection
	local := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte("segredo")) }))
	defer local.Close()
	cfg = Config{Lookup: public}
	var got strings.Builder
	if err := cfg.Download(context.Background(), local.URL+"/arquivo.pdf", &got, 1<<20); err == nil || err.Error() != internalAddress {
		t.Fatalf("download: %v", err)
	}
	// a name that says it is public and is not (or a redirect) is refused at the connection
	if _, err := cfg.guarded().Get(local.URL); !errors.Is(err, errInternal) {
		t.Fatalf("connection: %v", err)
	}
	cfg.Private = true
	if err := cfg.Download(context.Background(), local.URL+"/arquivo.pdf", &got, 1<<20); err != nil || got.String() != "segredo" {
		t.Fatalf("allowed: %q %v", got.String(), err)
	}
	if err := cfg.Download(context.Background(), local.URL+"/arquivo.pdf", &got, 3); err == nil || err.Error() != tooBigFile {
		t.Fatalf("too big: %v", err)
	}
}

func TestTheLegendaOfAYoutubeVideoIsReadAsTheAppReadsIt(t *testing.T) {
	link := "https://www.youtube.com/watch?v=dQw4w9WgXcQ&t=5"
	cfg, seen := services(t, func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasPrefix(r.URL.Path, "/yt/"):
			_, _ = w.Write([]byte("Olá pessoal\n\nolá   PESSOAL\nHoje vamos ver\n"))
		case r.URL.Path == "/oembed":
			_ = json.NewEncoder(w).Encode(map[string]string{"title": "Aula de Física"})
		default:
			http.NotFound(w, r)
		}
	})
	video, err := cfg.YoutubeTranscript(context.Background(), link, "pt")
	if err != nil {
		t.Fatal(err)
	}
	calls := seen.all()
	if calls[0].URL.RequestURI() != "/yt/transcript/dQw4w9WgXcQ.txt?lang=pt" || calls[1].URL.RequestURI() != "/oembed?format=json&url="+url.QueryEscape(link) {
		t.Fatalf("asked %s %s", calls[0].URL.RequestURI(), calls[1].URL.RequestURI())
	}
	if video != (Fetched{Title: "Aula de Física", Content: "Olá pessoal\nHoje vamos ver"}) {
		t.Fatalf("video %+v", video)
	}
	// automatic language: no lang; the title from noembed, then the default
	cfg, seen = services(t, func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/yt/") {
			_, _ = w.Write([]byte("fala"))
			return
		}
		w.WriteHeader(http.StatusInternalServerError)
	})
	video, _ = cfg.YoutubeTranscript(context.Background(), "https://youtu.be/dQw4w9WgXcQ", "")
	calls = seen.all()
	if calls[0].URL.RequestURI() != "/yt/transcript/dQw4w9WgXcQ.txt" || !strings.HasPrefix(calls[2].URL.RequestURI(), "/noembed?url=") || video.Title != "Vídeo do YouTube" {
		t.Fatalf("auto %v %+v", calls[0].URL, video)
	}
	for status, message := range map[int]string{
		404: "Esse vídeo não tem legenda que dê pra ler pelo youtube-transcript.ai.",
		429: "O youtube-transcript.ai pediu pra esperar (uso justo). Tente em alguns minutos ou use o Gemini.",
		500: "O youtube-transcript.ai recusou (500).",
	} {
		cfg, _ = services(t, func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(status) })
		if _, err := cfg.YoutubeTranscript(context.Background(), "https://youtu.be/dQw4w9WgXcQ", ""); err == nil || err.Error() != message {
			t.Fatalf("%d: %v", status, err)
		}
	}
	cfg, seen = services(t, func(w http.ResponseWriter, r *http.Request) {})
	if _, err := cfg.YoutubeTranscript(context.Background(), "https://exemplo.com", ""); err == nil || err.Error() != "Esse link não parece ser de um vídeo do YouTube." || len(seen.all()) != 0 {
		t.Fatalf("not youtube: %v", err)
	}
	if got := CleanTranscript(" A b \n\na  B\nc"); got != "A b\nc" {
		t.Fatalf("clean %q", got)
	}
}

func captionHeader(language, others string) string {
	return "# Transcript: Palestra\n\nSource video: https://www.youtube.com/watch?v=HsQx02JdZ2Q\nLanguage: " + language + " · Duration: 16:18 · Words: 10\nOther available languages: " + others +
		"\nTo request a specific language: https://youtube-transcript.ai/transcript/HsQx02JdZ2Q.txt?lang=LANG_CODE\n\n## Transcript\n"
}

func captions(t *testing.T, tracks map[string]string) (Config, *[]string) {
	langs := &[]string{}
	var mu sync.Mutex
	cfg, _ := services(t, func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasPrefix(r.URL.Path, "/yt/") {
			_ = json.NewEncoder(w).Encode(map[string]string{"title": "Palestra"})
			return
		}
		lang := r.URL.Query().Get("lang")
		mu.Lock()
		*langs = append(*langs, lang)
		mu.Unlock()
		if tracks[lang] == "" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		_, _ = w.Write([]byte(tracks[lang]))
	})
	return cfg, langs
}

func TestTheLegendaIsTheOneOfTheSpokenLanguageMadeByPeopleWhenThereIsOne(t *testing.T) {
	tracks := map[string]string{
		"":      captionHeader("ar", "a-pt (pt) [auto], pt-BR (pt-BR)") + "[0:09] نص عربي",
		"pt":    captionHeader("pt (auto-generated)", "en (en), pt-BR (pt-BR)") + "[0:09] haverá quem diga que haverá quem diga que felicidade é você ter",
		"pt-BR": captionHeader("pt-BR", "en (en), a-pt (pt) [auto]") + "[0:09] Haverá quem diga que felicidade é você ter o que você quer.",
	}
	cfg, langs := captions(t, tracks)
	video, err := cfg.YoutubeTranscript(context.Background(), "https://www.youtube.com/watch?v=HsQx02JdZ2Q", "")
	if err != nil || strings.Join(*langs, ",") != ",pt-BR" || !strings.Contains(video.Content, "Haverá quem diga que felicidade é você ter o que você quer.") || strings.Contains(video.Content, "Other available languages") {
		t.Fatalf("%v %v %q", err, *langs, video.Content)
	}
	cfg, langs = captions(t, tracks)
	if _, err := cfg.YoutubeTranscript(context.Background(), "https://youtu.be/HsQx02JdZ2Q", "pt"); err != nil || strings.Join(*langs, ",") != "pt,pt-BR" {
		t.Fatalf("pt: %v %v", err, *langs)
	}
	cfg, _ = captions(t, map[string]string{"pt": captionHeader("pt (auto-generated)", "en (en)") + "[0:09] felicidade é você ter o que você felicidade é você ter o que você felicidade é você ter o que você quer"})
	if video, err := cfg.YoutubeTranscript(context.Background(), "https://youtu.be/HsQx02JdZ2Q", "pt"); err != nil || video.Content != "[0:09] felicidade é você ter o que você quer" {
		t.Fatalf("auto: %v %q", err, video.Content)
	}
	if CollapseRepeats("a b c a b c d") != "a b c d" || CollapseRepeats("muito muito bom") != "muito muito bom" {
		t.Fatal("collapse")
	}
}

func TestALinkIsReadAsResolveInputReadsIt(t *testing.T) {
	cfg, _ := services(t, func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasPrefix(r.URL.Path, "/jina/"):
			_, _ = w.Write([]byte(jinaBody))
		case strings.HasPrefix(r.URL.Path, "/yt/"):
			_, _ = w.Write([]byte("Hoje vamos ver limites"))
		default:
			_ = json.NewEncoder(w).Encode(map[string]string{"title": "Aula de Cálculo"})
		}
	})
	said := []string{}
	progress := func(message string) { said = append(said, message) }
	page, err := cfg.Link(context.Background(), "https://exemplo.com/a", Settings{Reader: "youtube-transcript", Language: "pt"}, progress)
	if err != nil || page.Content != "# Página de Teste\n\n# Olá\n\nTexto da página." || page.Title != "Página de Teste" || page.Input != "url" {
		t.Fatalf("page %+v %v", page, err)
	}
	video, err := cfg.Link(context.Background(), "https://youtu.be/dQw4w9WgXcQ", Settings{Reader: "youtube-transcript", Language: "pt"}, progress)
	if err != nil || video.Content != "# Aula de Cálculo\n\nHoje vamos ver limites" || video.Title != "Aula de Cálculo" || video.Input != "youtube" {
		t.Fatalf("video %+v %v", video, err)
	}
	if strings.Join(said, "|") != "Lendo a página|Lendo a legenda do vídeo" {
		t.Fatalf("said %v", said)
	}
	// the Gemini key never goes to the account (the index is kept without keys): the reader by Gemini says what is missing
	if _, err := cfg.Link(context.Background(), "https://youtu.be/dQw4w9WgXcQ", Settings{Reader: "gemini"}, progress); err == nil || err.Error() != "Falta a chave do Gemini nas Configurações (é grátis no Google AI Studio)." {
		t.Fatalf("gemini: %v", err)
	}
	if _, err := cfg.Link(context.Background(), "exemplo.com", Settings{}, progress); err == nil || err.Error() != "Esse endereço não parece um link de site (precisa começar com http:// ou https://)." {
		t.Fatalf("not a site: %v", err)
	}
}
