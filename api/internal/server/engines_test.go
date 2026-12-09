package server

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

// T207 (FR-084): a transcription by any engine the app has (src/lib/transcription/providers: OpenAI, OpenAI that separates who speaks,
// Gemini, a model that hears through chat, a service in the OpenAI format like Groq) runs in Go, asked as the app asks it, and the note
// gets it as the app writes it; nothing goes to the Chromium.

// fakeEngines answers as each provider does, and keeps what each was asked.
func fakeEngines(t *testing.T) (*httptest.Server, *sync.Map) {
	asked := &sync.Map{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		answer := func(value any) { _ = json.NewEncoder(w).Encode(value) }
		switch {
		case strings.HasSuffix(r.URL.Path, "/audio/transcriptions"):
			if err := r.ParseMultipartForm(32 << 20); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			file, header, err := r.FormFile("file")
			if err != nil {
				http.Error(w, "sem arquivo", http.StatusBadRequest)
				return
			}
			head := make([]byte, 4)
			_, _ = io.ReadFull(file, head)
			form := map[string]any{"path": r.URL.Path, "auth": r.Header.Get("Authorization"), "file": header.Filename, "head": string(head)}
			for key, values := range r.MultipartForm.Value {
				form[key] = strings.Join(values, "|")
			}
			model := r.FormValue("model")
			asked.Store(model, form)
			switch model {
			case "whisper-1":
				answer(map[string]any{"text": "Bom dia.", "words": []map[string]any{{"word": "Bom", "start": 0.5, "end": 0.9}, {"word": "dia.", "start": 1, "end": 1.4}}})
			case "gpt-4o-transcribe-diarize":
				answer(map[string]any{"segments": []map[string]any{{"speaker": "A", "start": 0.5, "end": 2, "text": "Bom dia."}, {"speaker": "B", "start": 2.5, "end": 4, "text": "O orçamento fecha na sexta."}}})
			default:
				answer(map[string]any{"text": "Bom dia.", "segments": []map[string]any{{"start": 0.5, "end": 2, "text": "Bom dia, pessoal."}}})
			}
		case strings.Contains(r.URL.Path, ":generateContent"):
			var body struct {
				Contents []struct {
					Parts []struct {
						Inline *struct {
							Mime string `json:"mime_type"`
							Data string `json:"data"`
						} `json:"inline_data"`
						Text string `json:"text"`
					} `json:"parts"`
				} `json:"contents"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			wav, _ := base64.StdEncoding.DecodeString(body.Contents[0].Parts[0].Inline.Data)
			asked.Store("gemini", map[string]any{"path": r.URL.Path, "key": r.Header.Get("X-Goog-Api-Key"), "mime": body.Contents[0].Parts[0].Inline.Mime, "head": string(wav[:4]), "instruction": body.Contents[0].Parts[1].Text})
			answer(map[string]any{"candidates": []map[string]any{{"content": map[string]any{"parts": []map[string]any{{"text": `{"falas": [{"falante": "F1", "inicio": 0.5, "fim": 2, "texto": "Bom dia do Gemini."}]}`}}}}}})
		case strings.HasSuffix(r.URL.Path, "/chat/completions"):
			raw, _ := io.ReadAll(r.Body)
			if strings.Contains(string(raw), "input_audio") {
				var body struct {
					Model     string         `json:"model"`
					Reasoning map[string]any `json:"reasoning"`
					Messages  []struct {
						Content []struct {
							Type  string `json:"type"`
							Audio struct {
								Data   string `json:"data"`
								Format string `json:"format"`
							} `json:"input_audio"`
							Text string `json:"text"`
						} `json:"content"`
					} `json:"messages"`
				}
				_ = json.Unmarshal(raw, &body)
				content := body.Messages[0].Content
				wav, _ := base64.StdEncoding.DecodeString(content[0].Audio.Data)
				asked.Store("chat", map[string]any{"model": body.Model, "format": content[0].Audio.Format, "head": string(wav[:4]), "instruction": content[1].Text, "reasoning": body.Reasoning["enabled"]})
				answer(map[string]any{"choices": []map[string]any{{"message": map[string]any{"content": "Aqui está:\n```json\n{\"falas\": [{\"falante\": \"F1\", \"inicio\": 0.5, \"fim\": 2, \"texto\": \"Bom dia do ouvinte.\"}]}\n```"}}}})
				return
			}
			answer(map[string]any{"choices": []map[string]any{{"message": map[string]any{"content": `{"titulo": "Bom dia", "nomes": [], "correcoes": []}`}}}})
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(server.Close)
	return server, asked
}

func TestATranscriptionByEveryEngineTheAppHasRunsInGo(t *testing.T) {
	h := newHarness(t)
	ai, asked := fakeEngines(t)
	h.srv.cfg.AI = AIConfig{Keys: map[string]string{"openai": "oa", "gemini": "gm", "openrouter": "or", "groq": "gq"},
		Origins: map[string]string{"openai": ai.URL, "gemini": ai.URL, "openrouter": ai.URL, "groq": ai.URL}}
	chromium := &sync.Map{}
	h.srv.cfg.JobRunner = func(ctx context.Context, start JobStart) error {
		chromium.Store(start.ID, true)
		return io.EOF
	}
	uses := `{"providers":[{"id":"oa","type":"openai"},{"id":"gm","type":"gemini"},{"id":"or","type":"openrouter"},{"id":"gq","type":"groq"}],` +
		`"models":[{"uid":"oa::whisper-1","pid":"oa","mid":"whisper-1"},{"uid":"oa::gpt-4o-transcribe-diarize","pid":"oa","mid":"gpt-4o-transcribe-diarize"},{"uid":"gm::gemini-2.5-flash","pid":"gm","mid":"gemini-2.5-flash"},` +
		`{"uid":"or::ouvinte-omni","pid":"or","mid":"ouvinte-omni"},{"uid":"gq::whisper-large-v3","pid":"gq","mid":"whisper-large-v3"},{"uid":"or::texto","pid":"or","mid":"texto"}],"defaults":{"estudo":"or::texto"}}`
	if _, err := h.db.Exec(`INSERT OR REPLACE INTO app_settings (key, value) VALUES ('ai_uses', ?)`, uses); err != nil {
		t.Fatal(err)
	}
	ana, anaID := h.account("enabled", true, "ana@exemplo.com")
	recordingIn(t, h, anaID, "g1", "stored")
	for _, c := range []struct{ uid, engine, provider, said string }{
		{"oa::whisper-1", "openai", "openai", "Bom dia."},
		{"oa::gpt-4o-transcribe-diarize", "openai", "openai", "O orçamento fecha na sexta."},
		{"gm::gemini-2.5-flash", "gemini", "gemini", "Bom dia do Gemini."},
		{"or::ouvinte-omni", "chat", "openrouter", "Bom dia do ouvinte."},
		{"gq::whisper-large-v3", "custom", "groq", "Bom dia, pessoal."},
	} {
		_, body := h.do(ana, call{method: http.MethodPost, path: "/v1/jobs", body: map[string]any{"call": "transcribeNote", "args": []any{"g1", nil, c.uid, "", nil}, "fileId": "g1", "title": "Transcrição"}})
		id, _ := body["id"].(string)
		job := waitJob(t, h, ana, id)
		if _, went := chromium.Load(id); went || job["state"] != "done" {
			t.Fatalf("%s: job %v, chromium %v", c.uid, job, went)
		}
		row, _ := findRow(h.db, anaID, "g1")
		if part := h.srv.readPart(context.Background(), anaID, row, "transcript"); !strings.Contains(part, c.said) {
			t.Fatalf("%s: transcript %s", c.uid, part)
		}
		var meta map[string]any
		_ = json.Unmarshal(row.Meta, &meta)
		generation, _ := meta["generation"].(map[string]any)
		if generation["transcriptionEngine"] != c.engine || generation["provider"] != c.provider {
			t.Fatalf("%s: generation %v", c.uid, generation)
		}
	}
	form := func(key string) map[string]any {
		value, _ := asked.Load(key)
		out, _ := value.(map[string]any)
		return out
	}
	// as the app asks each one (openai.ts, gemini.ts, chat.ts, custom.ts)
	if whisper := form("whisper-1"); whisper["path"] != "/v1/audio/transcriptions" || whisper["auth"] != "Bearer oa" || whisper["response_format"] != "verbose_json" || whisper["timestamp_granularities[]"] != "segment|word" || whisper["temperature"] != "0" || whisper["language"] != "pt" || whisper["head"] != "RIFF" || whisper["prompt"] != nil {
		t.Fatalf("whisper %v", whisper)
	}
	if diarize := form("gpt-4o-transcribe-diarize"); diarize["response_format"] != "diarized_json" || diarize["chunking_strategy"] != "auto" {
		t.Fatalf("diarize %v", diarize)
	}
	if gemini := form("gemini"); gemini["path"] != "/v1beta/models/gemini-2.5-flash:generateContent" || gemini["key"] != "gm" || gemini["mime"] != "audio/wav" || gemini["head"] != "RIFF" || !strings.HasPrefix(gemini["instruction"].(string), "Transcreva este áudio por inteiro, palavra por palavra, no idioma falado (pt), sem resumir") {
		t.Fatalf("gemini %v", gemini)
	}
	if chat := form("chat"); chat["model"] != "ouvinte-omni" || chat["format"] != "wav" || chat["head"] != "RIFF" || chat["reasoning"] != false || !strings.Contains(chat["instruction"].(string), `{"falas": [`) {
		t.Fatalf("chat %v", chat)
	}
	if groq := form("whisper-large-v3"); groq["path"] != "/openai/v1/audio/transcriptions" || groq["auth"] != "Bearer gq" || groq["response_format"] != "verbose_json" || groq["file"] != "trecho.ogg" || groq["head"] != "OggS" {
		t.Fatalf("groq %v", groq)
	}
}
