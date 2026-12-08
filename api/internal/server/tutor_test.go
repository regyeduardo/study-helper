package server

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/regyeduardo/study-helper/api/internal/ai"
	"github.com/regyeduardo/study-helper/api/internal/langs"
)

type tutorMockAI struct {
	cardWriter
	contextReply string
}

func (m *tutorMockAI) Chat(ctx context.Context, model ai.Model, prompt string, asJSON bool) (string, error) {
	if strings.Contains(prompt, "Learner response:") {
		if m.contextReply != "" {
			return m.contextReply, nil
		}
		raw, _ := json.Marshal(map[string]any{
			"pass":              true,
			"overallFeedbackPt": "Ótimo uso natural das estruturas.",
			"correction":        "",
			"items": []map[string]any{
				{"itemId": "walk", "passed": true, "avoided": false, "feedbackPt": "Usou corretamente no contexto."},
			},
		})
		return string(raw), nil
	}
	return m.cardWriter.Chat(ctx, model, prompt, asJSON)
}

func TestTutorPreferencesFoundationAssessAndRoadmapHTTP(t *testing.T) {
	h := newHarness(t)
	mock := &tutorMockAI{}
	voice := &modelVoice{}
	h.srv.cfg.LanguagesAI, h.srv.cfg.Voice = mock, voice
	h.srv.cfg.LeadIn = func(b []byte) []byte { return b }
	h.srv.startLanguages()

	ana, _ := h.account("enabled", true, "ana@tutor.dev")

	// 1. Preferences GET/PUT
	res, body := h.do(ana, call{path: "/v1/languages/preferences"})
	if res.StatusCode != http.StatusOK || body["dailyGoalMinutes"] != float64(15) {
		t.Fatalf("GET prefs: %d %v", res.StatusCode, body)
	}
	res, body = h.do(ana, call{method: "PUT", path: "/v1/languages/preferences", body: map[string]any{
		"dailyGoalMinutes": 20,
		"foundationPace":   "fast_2x",
		"foundationMode":   "mixed",
	}})
	if res.StatusCode != http.StatusOK || body["dailyGoalMinutes"] != float64(20) {
		t.Fatalf("PUT prefs: %d %v", res.StatusCode, body)
	}
	if res, _ := h.do(ana, call{method: "PUT", path: "/v1/languages/preferences", body: map[string]any{"dailyGoalMinutes": 2}}); res.StatusCode != http.StatusUnprocessableEntity {
		t.Fatalf("expected 422 for out-of-range goal, got %d", res.StatusCode)
	}

	// 2. Add language & generate first text
	h.do(ana, call{method: "POST", path: "/v1/languages", body: map[string]any{"code": "en"}})
	_, created := h.do(ana, call{method: "POST", path: "/v1/languages/en/texts", body: map[string]any{
		"title": "Chuva",
		"text":  "I used to walk to school every day\nBut now I won't walk in the rain",
	}})
	h.srv.WaitLanguages()
	textID := created["id"].(string)

	// 3. Complete Stage 0 Foundation -> acquiring (never mastered) + due > 30m
	res, body = h.do(ana, call{method: "POST", path: "/v1/languages/en/foundation/complete", body: map[string]any{
		"itemId":          "walk",
		"textId":          textID,
		"completedDrills": 3,
	}})
	if res.StatusCode != http.StatusOK || body["status"] != langs.StatusAcquiring {
		t.Fatalf("foundation complete: %d %v", res.StatusCode, body)
	}

	// 4. Tutor session ("Estudar agora") respects dailyGoalMinutes=20
	res, body = h.do(ana, call{path: "/v1/languages/en/tutor"})
	if res.StatusCode != http.StatusOK || body["dailyGoalMinutes"] != float64(20) {
		t.Fatalf("GET tutor: %d %v", res.StatusCode, body)
	}

	// 5. Seed a Real Context Challenge and test POST /assess-context (422 empty, 200 write pass)
	cat := langs.NewCatalog(h.srv.db, nil)
	chKey, err := cat.PutChallenge(context.Background(), "en", langs.RealContextChallenge{
		VariantGroup:  "v1",
		Stage:         langs.StageVocab,
		SituationPt:   "Conte que você caminha todo dia para o trabalho.",
		PromptText:    "How do you usually get to work?",
		TargetItemIDs: []string{"walk"},
	}, h.srv.cfg.Now())
	if err != nil {
		t.Fatalf("PutChallenge: %v", err)
	}
	res, body = h.do(ana, call{method: "POST", path: "/v1/languages/en/assess-context", body: map[string]any{
		"challengeKey": chKey,
		"channel":      "write",
		"response":     "   ",
	}})
	if res.StatusCode != http.StatusUnprocessableEntity || body["error"] != "response_required" {
		t.Fatalf("expected 422 response_required, got %d %v", res.StatusCode, body)
	}

	res, body = h.do(ana, call{method: "POST", path: "/v1/languages/en/assess-context", body: map[string]any{
		"challengeKey": chKey,
		"channel":      "write",
		"response":     "I usually walk to work every morning.",
	}})
	if res.StatusCode != http.StatusOK || body["pass"] != true {
		t.Fatalf("POST assess-context: %d %v", res.StatusCode, body)
	}

	// 6. GET /v1/languages/en/roadmap shows automatic calibration from first text
	res, body = h.do(ana, call{path: "/v1/languages/en/roadmap"})
	if res.StatusCode != http.StatusOK || body["calibrated"] != true {
		t.Fatalf("GET roadmap: %d %v", res.StatusCode, body)
	}
	levels, ok := body["levels"].([]any)
	if !ok || len(levels) != 6 {
		t.Fatalf("expected 6 CEFR levels A1..C2, got %v", body["levels"])
	}
}
