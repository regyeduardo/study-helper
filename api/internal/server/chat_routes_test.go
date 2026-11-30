package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/regyeduardo/study-helper/api/internal/transcribe"
)

func TestBuildChatContextLoadsParentTranscriptScreensMarksChildrenAndHighlights(t *testing.T) {
	h := newHarness(t)
	var capturedPrompt string
	mockAI := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Messages []struct {
				Role    string `json:"role"`
				Content string `json:"content"`
			} `json:"messages"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		for _, m := range body.Messages {
			capturedPrompt += "\n" + m.Content
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []map[string]any{{"message": map[string]any{"content": "Resposta profunda com [▸ 82:15]."}}},
			"usage":   map[string]any{"cost": 0.0001},
		})
	}))
	t.Cleanup(mockAI.Close)
	h.srv.cfg.AI = AIConfig{Keys: map[string]string{"openrouter": "or"}, Origins: map[string]string{"openrouter": mockAI.URL}}
	uses := `{"providers":[{"id":"or","type":"openrouter"}],"models":[{"uid":"or::texto","pid":"or","mid":"texto"}],"defaults":{"estudo":"or::texto","tutor":"or::texto"}}`
	_, _ = h.db.Exec(`INSERT OR REPLACE INTO app_settings (key, value) VALUES ('ai_uses', ?)`, uses)
	client, userID := h.account("enabled", true, "chatdeep@exemplo.com")

	// Parent recording note with transcript + frame + mark
	noteIn(t, h, userID, "parent1", "Reunião Pessoal NOVO", `{"id":"parent1","name":"Reunião Pessoal NOVO"}`, "")
	rec := transcribe.Recording{
		Speakers: []transcribe.Speaker{{ID: "s1", Name: "Regy"}},
		Blocks:   []transcribe.Block{{Speaker: "s1", Start: 4935, End: 4950, Text: "Na homologação o F&I ficou zerado depois da troca de filial."}},
		Frames:   []transcribe.Frame{{At: 4940, Text: "Tela: Portal Concessionária - DRE 2027"}},
		Marks:    json.RawMessage(`[{"at":4938,"text":"Conferir filial"}]`),
	}
	_, _ = h.srv.writePart(context.Background(), userID, "parent1", "transcript", transcribe.TranscriptPart(rec, "Regy: Na homologação o F&I ficou zerado."))

	// Child Ata note referencing parent1 + highlight + sibling child note
	_, err := h.db.Exec(`INSERT INTO library_items (user_id, id, item_kind, note_type, name, parent_file_id, place, position, meta, created_at, updated_at, rev, seq) VALUES (?, 'ata1', 'file', 'meeting', 'Ata: Reunião Pessoal NOVO', 'parent1', 'app', 1, ?, '2026-11-28T10:00:00Z', '2026-11-28T10:00:00Z', 1, 2)`,
		userID, `{"id":"ata1","name":"Ata: Reunião Pessoal NOVO","parentFileId":"parent1"}`)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = h.srv.writePart(context.Background(), userID, "ata1", "text", []byte("# Ata\n\nResumo curto da reunião."))
	_, _ = h.srv.writePart(context.Background(), userID, "ata1", "highlights", []byte(`[{"quote":"Atenção especial ao F&I","note":"Validar antes de domingo"}]`))

	res, body := h.do(client, call{
		method: http.MethodPost,
		path:   "/v1/notes/ata1/tutor",
		body: map[string]any{
			"messages": []map[string]any{{"role": "user", "content": "O que o Regy falou sobre F&I e qual tela estava aberta?"}},
		},
	})
	if res.StatusCode != http.StatusOK || body["reply"] == nil {
		t.Fatalf("expected 200 reply, got %d %+v", res.StatusCode, body)
	}
	for _, must := range []string{"F&I ficou zerado", "Portal Concessionária - DRE 2027", "Conferir filial", "Atenção especial ao F&I"} {
		if !strings.Contains(capturedPrompt, must) {
			t.Fatalf("expected BuildChatContext to include %q in prompt, got:\n%s", must, capturedPrompt)
		}
	}
}
