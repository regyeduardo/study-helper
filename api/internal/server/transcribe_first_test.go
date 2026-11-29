package server

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
)

// T207 (FR-084: "a transcrição feita antes de gerar"): an Ata or an Aula asked of a recording not yet transcribed is transcribed by the
// backend in Go first, in the same job, as the app does (src/stores/jobs.ts: transcribeNote before generateAta and generateFromNote);
// the transcription stays in the recording, and nothing goes to the Chromium.

// transcribingWriter is DeepInfra and OpenRouter for both: the transcription of fakeProviders, and each instruction of the writing
// answered by what `answers` says for a piece of it (anything else is the review of the transcription).
func transcribingWriter(t *testing.T, answers map[string]string) (*httptest.Server, *sync.Map) {
	seen := &sync.Map{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/v1/openai/audio/transcriptions"):
			_, _ = io.Copy(io.Discard, r.Body)
			seen.Store("whisper", true)
			_ = json.NewEncoder(w).Encode(map[string]any{"text": " parte.", "duration": 3, "words": []map[string]any{{"word": " parte", "start": 0.5, "end": 1}, {"word": " um.", "start": 1, "end": 1.5}}})
		case strings.HasSuffix(r.URL.Path, "/v1/inference/nvidia/Nemotron-3-Diarization"):
			_, _ = io.Copy(io.Discard, r.Body)
			_ = json.NewEncoder(w).Encode(map[string]any{"speaker_segments": []map[string]any{{"start": 0, "end": 8, "speaker": "speaker_0"}}, "inference_status": map[string]any{"cost": 0.002}})
		case strings.HasSuffix(r.URL.Path, "/chat/completions"):
			raw, _ := io.ReadAll(r.Body)
			if strings.Contains(string(raw), "input_audio") {
				seen.Store("listener", true)
				_ = json.NewEncoder(w).Encode(map[string]any{"choices": []map[string]any{{"message": map[string]any{"content": "O orçamento fecha na sexta."}}}, "usage": map[string]any{"cost": 0.0004}})
				return
			}
			var body struct {
				Messages []struct {
					Role    string `json:"role"`
					Content string `json:"content"`
				} `json:"messages"`
			}
			_ = json.Unmarshal(raw, &body)
			system, user := "", ""
			for _, m := range body.Messages {
				if m.Role == "system" {
					system = m.Content
				} else {
					user = m.Content
				}
			}
			for piece, answer := range answers {
				if strings.Contains(system, piece) {
					seen.Store(piece, user)
					_ = json.NewEncoder(w).Encode(map[string]any{"choices": []map[string]any{{"message": map[string]any{"content": answer}}}, "usage": map[string]any{"cost": 0.0001}})
					return
				}
			}
			seen.Store("polish", true)
			_ = json.NewEncoder(w).Encode(map[string]any{"choices": []map[string]any{{"message": map[string]any{"content": `{"titulo": "Orçamento da sexta", "nomes": [], "correcoes": []}`}}}})
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(server.Close)
	return server, seen
}

// untranscribedRecording is an audio note kept in the App, with its media and no transcription yet.
func untranscribedRecording(t *testing.T, h *harness, answers map[string]string) (*http.Client, string, *sync.Map, *bool) {
	t.Helper()
	ai, seen := transcribingWriter(t, answers)
	h.srv.cfg.AI = AIConfig{Keys: map[string]string{"deepinfra": "di", "openrouter": "or"}, Origins: map[string]string{"deepinfra": ai.URL, "openrouter": ai.URL}}
	chromium := false
	h.srv.cfg.JobRunner = func(ctx context.Context, start JobStart) error { chromium = true; <-ctx.Done(); return nil }
	uses := `{"providers":[{"id":"di","type":"deepinfra"},{"id":"or","type":"openrouter"}],"models":[{"uid":"di::openai/whisper-large-v3-turbo","pid":"di","mid":"openai/whisper-large-v3-turbo"},{"uid":"or::texto","pid":"or","mid":"texto"}],"defaults":{"transcricao":"di::openai/whisper-large-v3-turbo","estudo":"or::texto"}}`
	if _, err := h.db.Exec(`INSERT OR REPLACE INTO app_settings (key, value) VALUES ('ai_uses', ?)`, uses); err != nil {
		t.Fatal(err)
	}
	ana, anaID := h.account("enabled", true, "ana@exemplo.com")
	audio := audioOf(t)
	if err := h.blobs.Put(context.Background(), "u/"+anaID+"/m/g1/m1", audio, "audio/webm", nil); err != nil {
		t.Fatal(err)
	}
	if _, err := h.db.Exec(`INSERT INTO library_items (user_id, id, item_kind, note_type, name, place, position, meta, media, media_bytes, created_at, updated_at, rev, seq) VALUES (?, 'g1', 'file', 'audio', 'Reunião 28-11-2026', 'app', 0, ?, ?, ?, '2026-11-28T10:00:00Z', '2026-11-28T10:00:00Z', 1, 1)`,
		anaID, `{"id":"g1","name":"Reunião 28-11-2026","type":"audio","origin":{"input":"recording","name":"Reunião 28-11-2026.webm","mime":"audio/webm"}}`, `{"id":"m1","key":"u/`+anaID+`/m/g1/m1","mime":"audio/webm","bytes":`+strconv.Itoa(len(audio))+`,"status":"stored"}`, len(audio)); err != nil {
		t.Fatal(err)
	}
	return ana, anaID, seen, &chromium
}

func transcribed(t *testing.T, h *harness, userID string) string {
	t.Helper()
	row, err := findRow(h.db, userID, "g1")
	if err != nil || row == nil {
		t.Fatal(err)
	}
	return h.srv.readPart(context.Background(), userID, row, "transcript")
}

func TestAnAtaOfARecordingNotYetTranscribedIsTranscribedInGoFirst(t *testing.T) {
	h := newHarness(t)
	ana, anaID, seen, chromium := untranscribedRecording(t, h, map[string]string{
		"Você prepara o CONTEXTO de uma reunião":          `{"assunto": "Orçamento", "contexto": "Revisão.", "pessoas": [], "glossario": []}`,
		"Você monta a LINHA DO TEMPO INTERNA":             `{"assuntos": [{"assunto": "Orçamento", "estado_final": "fecha na sexta"}]}`,
		"Você escreve, em português do Brasil, uma parte": "# Orçamento da sexta\n\n- O orçamento fecha na sexta [▸ 00:00]",
	})
	_, body := h.do(ana, call{method: http.MethodPost, path: "/v1/jobs", body: map[string]any{"call": "generateAta", "args": []any{"g1", []string{"resumo"}, nil, map[string]any{}, "home", ""}, "fileId": "g1", "title": "Ata"}})
	job := waitJob(t, h, ana, body["id"].(string))
	id, _ := job["result"].(string)
	if job["state"] != "done" || *chromium || id == "" {
		t.Fatalf("job %v chromium %v", job, *chromium)
	}
	// the transcription stays in the recording, as the app's transcribeNote leaves it (the screen never read: "Só a transcrição")
	if part := transcribed(t, h, anaID); !strings.Contains(part, `"text":"O orçamento fecha na sexta."`) || !strings.Contains(part, `"heard":{"screen":false}`) {
		t.Fatalf("transcript %s", part)
	}
	for _, step := range []string{"whisper", "listener"} {
		if _, ok := seen.Load(step); !ok {
			t.Fatalf("%s was not asked", step)
		}
	}
	ata, _ := findRow(h.db, anaID, id)
	if text := h.srv.readPart(context.Background(), anaID, ata, "text"); !strings.Contains(text, "# Orçamento da sexta") || !strings.Contains(text, "## Resumo") {
		t.Fatalf("ata %q", text)
	}
	if asked, _ := seen.Load("Você escreve, em português do Brasil, uma parte"); !strings.Contains(asked.(string), "O orçamento fecha na sexta.") {
		t.Fatalf("asked %q", asked)
	}
}

func TestAnAulaOfARecordingNotYetTranscribedIsTranscribedInGoFirst(t *testing.T) {
	h := newHarness(t)
	ana, anaID, seen, chromium := untranscribedRecording(t, h, map[string]string{
		"Você é o Agente Aula":  `{"markdown": {"elements": [{"type": "paragraph", "text": "Aula do orçamento."}]}}`,
		"Você sugere etiquetas": `{"etiquetas": []}`,
	})
	_, body := h.do(ana, call{method: http.MethodPost, path: "/v1/jobs", body: map[string]any{"call": "generateFromNote", "args": []any{"g1", "lesson", nil, "home", ""}, "fileId": "g1", "title": "Aula"}})
	job := waitJob(t, h, ana, body["id"].(string))
	id, _ := job["result"].(string)
	if job["state"] != "done" || *chromium || id == "" {
		t.Fatalf("job %v chromium %v", job, *chromium)
	}
	if part := transcribed(t, h, anaID); !strings.Contains(part, `"text":"O orçamento fecha na sexta."`) {
		t.Fatalf("transcript %s", part)
	}
	lesson, _ := findRow(h.db, anaID, id)
	if lesson == nil || lesson.Name != "Aula: Reunião 28-11-2026" || h.srv.readPart(context.Background(), anaID, lesson, "text") != "Aula do orçamento.\n" {
		t.Fatalf("lesson %+v", lesson)
	}
	if asked, _ := seen.Load("Você é o Agente Aula"); !strings.HasPrefix(asked.(string), "# Conteúdo\n\n") || !strings.Contains(asked.(string), "O orçamento fecha na sexta.") {
		t.Fatalf("asked %q", asked)
	}
}

// the transcription that fails fails the Ata saying why, before any writing
func TestAnAtaWhoseTranscriptionFailsSaysWhy(t *testing.T) {
	h := newHarness(t)
	ana, anaID, seen, chromium := untranscribedRecording(t, h, map[string]string{})
	// the media went missing from the storage: the transcription cannot open it
	if err := h.blobs.Delete(context.Background(), "u/"+anaID+"/m/g1/m1"); err != nil {
		t.Fatal(err)
	}
	_, body := h.do(ana, call{method: http.MethodPost, path: "/v1/jobs", body: map[string]any{"call": "generateAta", "args": []any{"g1", []string{"resumo"}, nil, map[string]any{}, "home", ""}, "fileId": "g1", "title": "Ata"}})
	job := waitJob(t, h, ana, body["id"].(string))
	if job["state"] != "failed" || *chromium || !strings.Contains(job["error"].(string), "A transcrição não saiu") {
		t.Fatalf("job %v chromium %v", job, *chromium)
	}
	if _, ok := seen.Load("Você escreve, em português do Brasil, uma parte"); ok {
		t.Fatal("the Ata was written without the transcription")
	}
}
