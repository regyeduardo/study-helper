package server

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/regyeduardo/study-helper/api/internal/generate"
	"github.com/regyeduardo/study-helper/api/internal/transcribe"
)

// streamingFakeWriter supports both non-streaming JSON and SSE streaming (stream: true).
func streamingFakeWriter(t *testing.T, answers map[string]string) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Stream   bool `json:"stream"`
			Messages []struct {
				Role    string `json:"role"`
				Content string `json:"content"`
			} `json:"messages"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		system := ""
		for _, m := range body.Messages {
			if m.Role == "system" {
				system = m.Content
			}
		}
		matched := ""
		for piece, answer := range answers {
			if piece == "*" {
				continue
			}
			if strings.Contains(system, piece) {
				matched = answer
				break
			}
		}
		if matched == "" {
			// Fallback default answer
			if answer, ok := answers["*"]; ok {
				matched = answer
			} else {
				http.Error(w, "instrução desconhecida: "+system[:min(len(system), 80)], http.StatusBadRequest)
				return
			}
		}
		if body.Stream {
			w.Header().Set("Content-Type", "text/event-stream")
			flusher, _ := w.(http.Flusher)
			// Split into chunks to force progressive deltas
			mid := len(matched) / 2
			chunks := []string{matched[:mid], matched[mid:]}
			for _, ch := range chunks {
				if ch == "" {
					continue
				}
				payload, _ := json.Marshal(map[string]any{
					"choices": []map[string]any{{"delta": map[string]any{"content": ch}}},
				})
				fmt.Fprintf(w, "data: %s\n\n", payload)
				if flusher != nil {
					flusher.Flush()
				}
			}
			fmt.Fprint(w, "data: [DONE]\n\n")
			if flusher != nil {
				flusher.Flush()
			}
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []map[string]any{{"message": map[string]any{"content": matched}}},
			"usage":   map[string]any{"prompt_tokens": 10, "completion_tokens": 20, "cost": 0.0001},
		})
	}))
	t.Cleanup(srv.Close)
	return srv
}

func setupStreamingAccount(t *testing.T, h *harness, answers map[string]string) (*http.Client, string) {
	t.Helper()
	ai := streamingFakeWriter(t, answers)
	h.srv.cfg.AI = AIConfig{Keys: map[string]string{"openrouter": "or"}, Origins: map[string]string{"openrouter": ai.URL}}
	h.srv.cfg.JobRunner = func(ctx context.Context, start JobStart) error { <-ctx.Done(); return nil }
	uses := `{"providers":[{"id":"or","type":"openrouter"}],"models":[{"uid":"or::texto","pid":"or","mid":"texto"}],"defaults":{"estudo":"or::texto","ata":"or::texto","aula":"or::texto","explicacao":"or::texto"}}`
	if _, err := h.db.Exec(`INSERT OR REPLACE INTO app_settings (key, value) VALUES ('ai_uses', ?)`, uses); err != nil {
		t.Fatal(err)
	}
	return h.account("enabled", true, "stream@exemplo.com")
}

func TestAtaStreamsProgressivelyAndCreatesGeneratingNoteImmediately(t *testing.T) {
	h := newHarness(t)
	client, userID := setupStreamingAccount(t, h, map[string]string{
		"ENTENDER": "",
		"*":        "# Planejamento Q1\n\n## Decisões\n- Ana envia relatório sexta [▸ 00:05]\n",
	})
	// Build a recording with blocks on a source note
	noteIn(t, h, userID, "rec1", "Reunião Q1", `{"id":"rec1","name":"Reunião Q1","origin":{"input":"recording","mime":"audio/webm","name":"Reunião Q1"}}`, "Ana: Eu envio sexta.")
	rec := transcribe.Recording{
		Speakers: []transcribe.Speaker{{ID: "s1", Name: "Ana"}},
		Blocks:   []transcribe.Block{{Speaker: "s1", Start: 5, End: 12, Text: "Eu envio o relatório na sexta."}},
	}
	recPart := transcribe.TranscriptPart(rec, "Ana: Eu envio o relatório na sexta.")
	if _, err := h.srv.writePart(context.Background(), userID, "rec1", "transcript", recPart); err != nil {
		t.Fatal(err)
	}

	// Override fake AI with JSON for ENTENDER/ESTADO_FINAL and Markdown for write
	ai := streamingFakeWriter(t, map[string]string{
		generate.AtaPrompt("ENTENDER")[:30]:     `{"assunto":"Planejamento Q1","contexto":"Alinhamento.","pessoas":[{"nome":"Ana","papel":"Líder","participou":true,"prova":"00:05"}],"telas":[],"cartoes":[],"glossario":[],"erros_de_leitura_da_tela":[]}`,
		generate.AtaPrompt("ESTADO_FINAL")[:30]: `{"assuntos":[{"assunto":"Entrega","importancia":"1","passos":["00:05 · decidido · Ana envia sexta"],"estado_final":"Ana envia sexta","descartado":[]}],"prazos":[],"compromissos":[{"quem":"Ana","o_que":"Enviar relatório","prazo":"sexta","minuto":"00:05","vale_no_fim":true,"mudou":""}],"pedidos_sem_aceite":[],"nao_ficou_claro":[],"conflitos_com_a_tela":[]}`,
		"*":                                     "# Planejamento Q1\n\n## Decisões\n- Ana envia relatório sexta [▸ 00:05]\n",
	})
	h.srv.cfg.AI = AIConfig{Keys: map[string]string{"openrouter": "or"}, Origins: map[string]string{"openrouter": ai.URL}}

	var mu sync.Mutex
	var streamEvents []map[string]any
	var endEvents []map[string]any
	var sawGeneratingNote bool
	h.srv.live.watch(userID, func(msg any) {
		m, ok := msg.(map[string]any)
		if !ok {
			return
		}
		mu.Lock()
		defer mu.Unlock()
		switch m["type"] {
		case "note_stream":
			streamEvents = append(streamEvents, m)
			if fid, _ := m["fileId"].(string); fid != "" {
				if row, err := findRow(h.db, userID, fid); err == nil && row != nil {
					var meta map[string]any
					_ = json.Unmarshal(row.Meta, &meta)
					if meta["status"] == "generating" {
						sawGeneratingNote = true
					}
				}
			}
		case "note_stream_end":
			endEvents = append(endEvents, m)
		}
	})

	_, body := h.do(client, call{
		method: http.MethodPost,
		path:   "/v1/jobs",
		body: map[string]any{
			"call":   "generateAta",
			"args":   []any{"rec1", []string{}, "ata-executiva", map[string]any{}, "home", "", nil, "transcricao"},
			"fileId": "rec1",
			"title":  "Ata: Reunião Q1",
		},
	})
	job := waitJob(t, h, client, body["id"].(string))
	if job["state"] != "done" {
		t.Fatalf("expected ata job done, got %+v", job)
	}

	mu.Lock()
	defer mu.Unlock()
	if len(streamEvents) == 0 {
		t.Fatalf("expected note_stream events during Ata generation, got 0")
	}
	if !sawGeneratingNote {
		t.Fatalf("expected Ata destination note to exist in status=generating while streaming")
	}
	if len(endEvents) == 0 || endEvents[len(endEvents)-1]["status"] != "done" {
		t.Fatalf("expected note_stream_end with status=done, got %+v", endEvents)
	}
}

func TestExplainGapsStreamsAndSecondaryArtifactsDoNotStream(t *testing.T) {
	h := newHarness(t)
	client, userID := setupStreamingAccount(t, h, map[string]string{
		"Você faz o mapa de uma nota": `{"nome": "Limites", "forma": "arvore", "raiz": {"texto": "Limites", "filhos": [{"texto": "Laterais", "filhos": []}]}}`,
		"Você dá nome a um material":  `{"nome": "Limites"}`,
		"*":                           "# Explicação das lacunas\n\nConteúdo detalhado sobre limites laterais e continuidade.",
	})
	noteIn(t, h, userID, "n1", "Cálculo 1", `{"id":"n1","name":"Cálculo 1"}`, "Limites laterais e continuidade.")

	var mu sync.Mutex
	var events []map[string]any
	h.srv.live.watch(userID, func(msg any) {
		if m, ok := msg.(map[string]any); ok {
			if m["type"] == "note_stream" || m["type"] == "note_stream_end" || m["type"] == "transcript_stream" {
				mu.Lock()
				events = append(events, m)
				mu.Unlock()
			}
		}
	})

	// 1. Secondary artifact (mapa) must NOT emit stream events (FR-002)
	_, mapBody := h.do(client, call{
		method: http.MethodPost,
		path:   "/v1/jobs",
		body: map[string]any{
			"call":   "generateArtifact",
			"args":   []any{map[string]any{"fileId": "n1", "artifact": "mapa"}},
			"fileId": "n1",
			"title":  "Mapa",
		},
	})
	mapJob := waitJob(t, h, client, mapBody["id"].(string))
	if mapJob["state"] != "done" {
		t.Fatalf("expected mapa job done, got %+v", mapJob)
	}
	mu.Lock()
	if len(events) != 0 {
		mu.Unlock()
		t.Fatalf("FR-002 violation: secondary artifact (mapa) emitted stream events: %+v", events)
	}
	mu.Unlock()

	// 2. explainGaps (Explicação) MUST emit note_stream and note_stream_end
	_, gapBody := h.do(client, call{
		method: http.MethodPost,
		path:   "/v1/jobs",
		body: map[string]any{
			"call":   "explainGaps",
			"args":   []any{map[string]any{"fileId": "n1", "gaps": []string{"limites laterais"}}},
			"fileId": "n1",
			"title":  "Lacunas",
		},
	})
	gapJob := waitJob(t, h, client, gapBody["id"].(string))
	if gapJob["state"] != "done" {
		t.Fatalf("expected explainGaps job done, got %+v", gapJob)
	}
	mu.Lock()
	defer mu.Unlock()
	var sawStream, sawEnd bool
	for _, ev := range events {
		if ev["type"] == "note_stream" {
			sawStream = true
		}
		if ev["type"] == "note_stream_end" && ev["status"] == "done" {
			sawEnd = true
		}
	}
	if !sawStream || !sawEnd {
		t.Fatalf("expected explainGaps to emit note_stream and note_stream_end, got %+v", events)
	}
}

func TestNoteStreamEndpointHydratesTranscriptAndNoteStreamsAndReasonOnFailure(t *testing.T) {
	h := newHarness(t)
	client, userID := h.account("enabled", true, "hydrate@exemplo.com")

	// Publish an active transcript stream
	h.srv.live.publishTranscriptStream(userID, "rec2", "job-t1", "transcribing",
		[]transcribe.Block{{Speaker: "s1", Start: 0, End: 4, Text: "Bom dia"}},
		map[string]transcribe.Speaker{"s1": {ID: "s1", Name: "Falante 1"}},
		1, 3,
	)
	res, body := h.do(client, call{method: http.MethodGet, path: "/v1/notes/rec2/stream"})
	if res.StatusCode != http.StatusOK {
		t.Fatalf("expected 200, got %d", res.StatusCode)
	}
	if body["active"] != true || body["streamType"] != "transcript" || body["blocks"] == nil {
		t.Fatalf("expected active transcript snapshot, got %+v", body)
	}

	// End with failure reason
	var ended map[string]any
	h.srv.live.watch(userID, func(msg any) {
		if m, ok := msg.(map[string]any); ok && m["type"] == "transcript_stream_end" {
			ended = m
		}
	})
	h.srv.live.endTranscriptStream(userID, "rec2", "job-t1", "failed", "erro na transcrição")
	if ended == nil || ended["status"] != "failed" || ended["reason"] != "erro na transcrição" {
		t.Fatalf("expected transcript_stream_end with reason, got %+v", ended)
	}
}
