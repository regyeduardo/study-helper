package server

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/regyeduardo/study-helper/api/internal/prompts"
)

// T208 (FR-080: 1h30 with the screen in 1 minute; research R33): the screen of the recording is read while the voices are split, not
// after: where the speech points at the screen is asked as soon as the text of the parts is known.
func TestTheScreenIsReadWhileTheVoicesAreSplit(t *testing.T) {
	h := newHarness(t)
	looked := make(chan struct{})
	var once sync.Once
	late := false
	providers := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		answer := func(content string) {
			_ = json.NewEncoder(w).Encode(map[string]any{"choices": []map[string]any{{"message": map[string]any{"content": content}}}})
		}
		switch {
		case strings.HasSuffix(r.URL.Path, "/v1/openai/audio/transcriptions"):
			_, _ = io.Copy(io.Discard, r.Body)
			_ = json.NewEncoder(w).Encode(map[string]any{"text": " parte.", "duration": 3, "words": []map[string]any{{"word": " olha", "start": 0.5, "end": 1}, {"word": " aqui.", "start": 1, "end": 1.5}}})
		case strings.HasSuffix(r.URL.Path, "/v1/inference/nvidia/Nemotron-3-Diarization"):
			_, _ = io.Copy(io.Discard, r.Body)
			select {
			case <-looked:
			case <-time.After(5 * time.Second):
				late = true
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"speaker_segments": []map[string]any{{"start": 0, "end": 8, "speaker": "speaker_0"}}})
		case strings.HasSuffix(r.URL.Path, "/api/v1/chat/completions"):
			raw, _ := io.ReadAll(r.Body)
			body := string(raw)
			switch {
			case strings.Contains(body, "input_audio"):
				answer("Olha aqui o Projeto Atlas.")
			case strings.Contains(body, "Responda só: ok"):
				answer("ok")
			case strings.Contains(body, "image_url"):
				once.Do(func() { close(looked) })
				answer(`{"texto": "Projeto Atlas", "nome": ""}`)
			case strings.Contains(body, jsonText(prompts.Text("SCREEN_ASKS_PROMPT"))):
				answer(`{"horas": ["00:00:01"]}`)
			default:
				answer(`{"titulo": "Projeto Atlas", "nomes": [], "correcoes": []}`)
			}
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(providers.Close)
	h.srv.cfg.AI = AIConfig{Keys: map[string]string{"deepinfra": "di", "openrouter": "or"}, Origins: map[string]string{"deepinfra": providers.URL, "openrouter": providers.URL}}
	h.srv.cfg.JobRunner = func(ctx context.Context, start JobStart) error { <-ctx.Done(); return nil }
	ana, anaID := h.account("enabled", true, "ana@exemplo.com")
	screenNote(t, h, anaID)
	_, body := h.do(ana, call{method: http.MethodPost, path: "/v1/jobs", body: map[string]any{"call": "transcribeNote", "args": []any{"n2", nil, nil, "", map[string]any{"read": true}}, "fileId": "n2", "title": "Transcrição · Reunião"}})
	job := waitJob(t, h, ana, body["id"].(string))
	if job["state"] != "done" {
		t.Fatalf("job %v", job)
	}
	if late {
		t.Fatal("the screen was read only after the voices were split")
	}
	row, _ := findRow(h.db, anaID, "n2")
	part := h.srv.readPart(context.Background(), anaID, row, "transcript")
	if !strings.Contains(part, `"frames":[{"at":`) || !strings.Contains(part, `"text":"Projeto Atlas"`) || !strings.Contains(part, `"speaker":"speaker_0"`) {
		t.Fatalf("%s", part)
	}
}

// jsonText is how a text goes inside a JSON body.
func jsonText(text string) string {
	raw, _ := json.Marshal(text)
	return strings.Trim(string(raw), `"`)
}
