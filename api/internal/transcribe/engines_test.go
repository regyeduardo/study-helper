package transcribe

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// T207: the other engines in Go on a recording of two parts, as the app's providers do (providers/openai.ts, gemini.ts, chat.ts,
// custom.ts): the voices already named go along, the speeches before too, each part's times start where it starts.

func sound(t *testing.T, seconds string) string {
	t.Helper()
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("sem ffmpeg nesta máquina")
	}
	path := filepath.Join(t.TempDir(), "gravacao.webm")
	if out, err := exec.Command("ffmpeg", "-loglevel", "error", "-f", "lavfi", "-i", "sine=frequency=440:duration="+seconds, "-c:a", "libopus", "-b:a", "16k", "-f", "webm", path).CombinedOutput(); err != nil {
		t.Fatalf("ffmpeg: %v %s", err, out)
	}
	return path
}

// hearBy runs an engine against `answer`, which gets each request (its number, the form or the JSON body) and answers it.
func hearBy(t *testing.T, e Engine, terms, seconds string, answer func(n int, r *http.Request, w http.ResponseWriter)) (Result, error) {
	t.Helper()
	var mu sync.Mutex
	asked := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		n := asked
		asked++
		mu.Unlock()
		answer(n, r, w)
	}))
	defer server.Close()
	media := sound(t, seconds)
	cfg := Config{Keys: map[string]string{e.Provider: "k"}, Origins: map[string]string{e.Provider: server.URL}, Language: "pt", Terms: terms}
	return RunEngine(context.Background(), cfg, e, media, nil, t.TempDir())
}

func write(w http.ResponseWriter, value any) { _ = json.NewEncoder(w).Encode(value) }

func TestOpenAIThatSeparatesVoicesKeepsTheirNamesFromOnePartToTheNext(t *testing.T) {
	var second map[string][]string
	result, err := hearBy(t, EngineOf("openai", "gpt-4o-transcribe-diarize"), "Kubernetes", "304", func(n int, r *http.Request, w http.ResponseWriter) {
		_ = r.ParseMultipartForm(64 << 20)
		if n == 0 {
			if r.MultipartForm.Value["known_speaker_names[]"] != nil || r.MultipartForm.Value["prompt"] != nil {
				t.Errorf("first part %v", r.MultipartForm.Value)
			}
			write(w, map[string]any{"segments": []map[string]any{{"speaker": "A", "start": 0, "end": 1, "text": "Curta."}, {"speaker": "A", "start": 2, "end": 30, "text": "Bom dia a todos."}, {"speaker": "B", "start": 31, "end": 32.5, "text": "Oi."}}})
			return
		}
		second = r.MultipartForm.Value
		write(w, map[string]any{"segments": []map[string]any{{"speaker": "A", "start": 1, "end": 3, "text": "Fechamos na sexta."}}})
	})
	if err != nil {
		t.Fatal(err)
	}
	// B spoke 1.5 s: too short for a sample (openai.ts, SAMPLE_MIN_SECONDS); A goes by its longest stretch, cut to 10 s
	if names := second["known_speaker_names[]"]; len(names) != 1 || names[0] != "A" {
		t.Fatalf("second part %v", names)
	}
	if sample := second["known_speaker_references[]"]; len(sample) != 1 || !strings.HasPrefix(sample[0], "data:audio/wav;base64,UklGR") || len(sample[0]) < 420000 || len(sample[0]) > 430000 {
		t.Fatalf("sample of %d", len(strings.Join(sample, "")))
	}
	last := result.Blocks[len(result.Blocks)-1]
	if last.Start != 301 || last.Text != "Fechamos na sexta." || len(result.Speakers) != 2 || result.Warning != "" || len(result.Stages) != 2 || result.Stages[0].Name != "Preparar o áudio" {
		t.Fatalf("%+v", result)
	}
}

func TestTheGeminiIsToldTheSpeechesBeforeSoTheVoicesKeepTheirLabels(t *testing.T) {
	second := ""
	result, err := hearBy(t, EngineOf("gemini", ""), "", "304", func(n int, r *http.Request, w http.ResponseWriter) {
		var body struct {
			Contents []struct {
				Parts []struct {
					Text string `json:"text"`
				} `json:"parts"`
			} `json:"contents"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		said := `{"falas": [{"falante": "F1", "inicio": 1, "fim": 4, "texto": "Bom dia."}, {"falante": "F2", "inicio": "5", "fim": 2, "texto": "Oi."}, {"falante": "F2", "inicio": null, "texto": "sem hora"}]}`
		if n == 1 {
			second = body.Contents[0].Parts[1].Text
			said = `{"falas": [{"falante": "F2", "inicio": 2, "fim": 3, "texto": "Até sexta."}]}`
		}
		if !strings.HasSuffix(r.URL.Path, "/v1beta/models/gemini-flash-latest:generateContent") || r.Header.Get("X-Goog-Api-Key") != "k" || r.Header.Get("Authorization") != "" {
			t.Errorf("%s %v", r.URL.Path, r.Header)
		}
		write(w, map[string]any{"candidates": []map[string]any{{"content": map[string]any{"parts": []map[string]any{{"text": said}}}}}})
	})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(second, "as últimas falas antes deste trecho foram:\nF1: Bom dia.\nF2: Oi.\nUse o MESMO rótulo") || strings.Contains(second, "{falante}") || strings.Contains(second, "{idioma}") {
		t.Fatalf("second part %q", second)
	}
	last := result.Blocks[len(result.Blocks)-1]
	if last.Start != 302 || last.Text != "Até sexta." || len(result.Speakers) != 2 {
		t.Fatalf("%+v", result)
	}
}

func TestAServiceInTheOpenAIFormatGetsTheTermsAndSaysWhenItDoesNotSeparateVoices(t *testing.T) {
	prompts, tries := &sync.Map{}, 0
	var mu sync.Mutex
	result, err := hearBy(t, EngineOf("groq", "distil-transcribe"), "Kubernetes; Nemotron", "304", func(n int, r *http.Request, w http.ResponseWriter) {
		// a busy service is asked again, when it says
		mu.Lock()
		tries++
		first := tries == 1
		mu.Unlock()
		if first {
			w.Header().Set("Retry-After", "1")
			w.WriteHeader(http.StatusTooManyRequests)
			return
		}
		_ = r.ParseMultipartForm(64 << 20)
		prompts.Store(r.FormValue("prompt"), true)
		write(w, map[string]any{"text": "Parte."})
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := prompts.Load("Termos que aparecem nesta gravação: Kubernetes, Nemotron."); !ok || tries != 3 {
		t.Fatalf("terms not sent, %d tries", tries)
	}
	// the second part starts where the packets were cut, not at zero
	last := result.Blocks[len(result.Blocks)-1]
	if last.Start < 299 || last.Start > 301 || result.Warning != noSpeakers || result.Duration < 303 {
		t.Fatalf("%+v", result)
	}
}

func TestAnEngineThatRefusesSaysItInTheAppsWords(t *testing.T) {
	for _, c := range []struct {
		engine Engine
		status int
		body   string
		says   string
	}{
		{EngineOf("openai", "whisper-1"), http.StatusUnauthorized, "", "A chave da OpenAI foi recusada."},
		{EngineOf("openai", "whisper-1"), http.StatusRequestEntityTooLarge, "", "A OpenAI recusou o áudio (413)."},
		{EngineOf("gemini", "gemini-x"), http.StatusTooManyRequests, "", "O Gemini pediu pra esperar: a cota desta chave acabou por agora."},
		{EngineOf("gemini", "gemini-x"), http.StatusBadRequest, "", "A chave do Gemini foi recusada."},
		{EngineOf("gemini", "gemini-x"), http.StatusInternalServerError, "", "O Gemini recusou o áudio (500)."},
		{EngineOf("openrouter", "ouvinte"), http.StatusPaymentRequired, "", "O modelo ouvinte recusou o áudio (402)."},
		{EngineOf("openrouter", "ouvinte"), http.StatusOK, `{"choices":[{"message":{"content":"não sei"}}]}`, "O modelo ouvinte devolveu uma transcrição que não deu para ler. Tente de novo."},
		{EngineOf("groq", "whisper-large-v3"), http.StatusForbidden, "", "A chave do provedor personalizado foi recusada."},
	} {
		_, err := hearBy(t, c.engine, "", "3", func(n int, r *http.Request, w http.ResponseWriter) {
			w.WriteHeader(c.status)
			_, _ = w.Write([]byte(c.body))
		})
		if err == nil || err.Error() != c.says {
			t.Errorf("%+v %d: %v, want %q", c.engine, c.status, err, c.says)
		}
	}
	for _, e := range []Engine{EngineOf("", ""), EngineOf("anthropic", "claude"), EngineOf("openai", "whisper-1"), EngineOf("gemini", "x")} {
		if (Config{Keys: map[string]string{"anthropic": "k"}}).Hears(e) == nil {
			t.Errorf("%+v is heard without a key or an address", e)
		}
	}
}

// a service that never answers is tried 3 times, not 6 (TIMEOUT_ATTEMPTS): it fails before long
func TestAServiceThatNeverAnswersIsTriedThreeTimes(t *testing.T) {
	before := audioWait
	audioWait = func(float64) time.Duration { return 100 * time.Millisecond }
	defer func() { audioWait = before }()
	tries := 0
	_, err := hearBy(t, EngineOf("openai", "whisper-1"), "", "3", func(n int, r *http.Request, w http.ResponseWriter) {
		tries = n + 1
		time.Sleep(300 * time.Millisecond)
	})
	if err == nil || err.Error() != "A OpenAI não respondeu depois de 3 tentativas. Tente de novo." || tries != 3 {
		t.Fatalf("%v after %d tries", err, tries)
	}
}
