package server

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/binary"
	"math"
	"strings"
	"testing"
	"time"

	"github.com/regyeduardo/study-helper/api/internal/ai"
)

type fluencyFakeAI struct{}

func (f *fluencyFakeAI) Chat(_ context.Context, _ ai.Model, prompt string, _ bool) (string, error) {
	switch {
	case strings.Contains(prompt, "PROACTIVE_ROADMAP_NODE"):
		return `{
			"equivalences": [["isn't", "is not"]],
			"items": {
				"verb_be_core": {
					"area": "gramatica",
					"kind": "structure",
					"axis": "sistema_verbal",
					"subcategory": "Verbo to be",
					"roadmapNodeId": "en.a1.verb_to_be",
					"label": "am / is / are",
					"say": "She isn't ready yet.",
					"meaning": "ser ou estar",
					"expl": "Formas afirmativas e negativas do verbo to be.",
					"ex": ["She isn't ready yet. = Ela ainda não está pronta.", "They're waiting outside. = Eles estão esperando lá fora."],
					"needs": [],
					"mold": {
						"ruleShort": "I am, he/she/it is, we/you/they are.",
						"matrix": {"affirmative": "She is ready.", "negative": "She isn't ready.", "question": "Is she ready?"}
					},
					"foundationDrills": [
						{"gear": 1, "kind": "repeat", "promptPt": "Ouça e repita:", "target": "She isn't ready yet."},
						{"gear": 2, "kind": "answer", "directionPt": "Negativa", "starterCue": "No, she isn't...", "promptTarget": "Is she ready right now?", "target": "No, she isn't ready right now.", "accept": ["No, she is not ready right now."]},
						{"gear": 2, "kind": "answer", "directionPt": "Afirmativa", "starterCue": "Yes, they're...", "promptTarget": "Are they waiting outside?", "target": "Yes, they're waiting outside.", "accept": ["Yes, they are waiting outside."]}
					],
					"test": [
						{"id": "be_dict", "type": "dictation", "skill": "listen", "q": "Ouça e digite a frase completa:", "say": "She isn't ready yet.", "covers": ["verb_be_core"]}
					]
				}
			},
			"practice": [],
			"context": []
		}`, nil
	case strings.Contains(prompt, "CONVERSATION_OPEN"):
		return `{"scenarioPt": "Conversa rápida na recepção do trabalho.", "openingTutor": "Hi! Are you ready for the morning meeting?"}`, nil
	case strings.Contains(prompt, "CONVERSATION_TURN"):
		return `{"tutorReply": "No problem! Is the team waiting in the main room right now?"}`, nil
	case strings.Contains(prompt, "CONVERSATION_EVAL"):
		return `{
			"pass": true,
			"overallFeedbackPt": "Excelente fluidez nos 4 turnos!",
			"correction": "",
			"closingTutor": "See you inside in two minutes!",
			"items": [{"itemId": "verb_be_core", "passed": true, "avoided": false, "feedbackPt": "Uso natural do verbo to be e contrações."}]
		}`, nil
	case strings.Contains(prompt, "IMMERSION_GENERATE"):
		return `{
			"title": "Antes da reunião",
			"retellPromptPt": "Conte o que aconteceu antes da reunião começar.",
			"lines": [
				{"speaker": "Ana", "text": "Hi Leo, are you ready?", "translationPt": "Oi Leo, você está pronto?"},
				{"speaker": "Leo", "text": "Not yet, my laptop is updating.", "translationPt": "Ainda não, meu notebook está atualizando."},
				{"speaker": "Ana", "text": "Everyone is already in the room.", "translationPt": "Todo mundo já está na sala."},
				{"speaker": "Leo", "text": "Is Sarah there too?", "translationPt": "A Sarah está lá também?"},
				{"speaker": "Ana", "text": "No, she isn't here today.", "translationPt": "Não, ela não está aqui hoje."},
				{"speaker": "Leo", "text": "Okay, I'm coming right now.", "translationPt": "Certo, estou indo agora mesmo."}
			]
		}`, nil
	case strings.Contains(prompt, "IMMERSION_ASSESS"):
		return `{"pass": true, "feedbackPt": "Ritmo contínuo excelente!", "naturalModel": "Leo isn't ready yet because his laptop is updating, and Sarah isn't at the office today.", "usedFocusItemIds": ["verb_be_core"]}`, nil
	default:
		return `{}`, nil
	}
}

type fluencyFakeSpeech struct {
	transcript string
}

func (s *fluencyFakeSpeech) Transcribe(_ context.Context, _ ai.Model, _ []byte, _ string) (string, error) {
	return s.transcript, nil
}

func (s *fluencyFakeSpeech) ListenAudio(_ context.Context, _ ai.Model, _ []byte, _, _ string) (string, ai.ChatUsage, error) {
	return `{"ok":true,"issues":[]}`, ai.ChatUsage{}, nil
}

func makeServerWAVBase64(seconds float64) string {
	sr := 16000
	n := int(float64(sr) * seconds)
	var buf bytes.Buffer
	buf.WriteString("RIFF")
	_ = binary.Write(&buf, binary.LittleEndian, uint32(36+n*2))
	buf.WriteString("WAVEfmt ")
	_ = binary.Write(&buf, binary.LittleEndian, uint32(16))
	_ = binary.Write(&buf, binary.LittleEndian, uint16(1))
	_ = binary.Write(&buf, binary.LittleEndian, uint16(1))
	_ = binary.Write(&buf, binary.LittleEndian, uint32(sr))
	_ = binary.Write(&buf, binary.LittleEndian, uint32(sr*2))
	_ = binary.Write(&buf, binary.LittleEndian, uint16(2))
	_ = binary.Write(&buf, binary.LittleEndian, uint16(16))
	buf.WriteString("data")
	_ = binary.Write(&buf, binary.LittleEndian, uint32(n*2))
	for i := 0; i < n; i++ {
		v := int16(0.2 * 32767 * math.Sin(2*math.Pi*300*float64(i)/float64(sr)))
		_ = binary.Write(&buf, binary.LittleEndian, v)
	}
	return base64.StdEncoding.EncodeToString(buf.Bytes())
}

func TestFluencyRoutesProactiveCallanEarConversationAndImmersion(t *testing.T) {
	h := newHarness(t)
	now := time.Date(2026, 12, 8, 9, 0, 0, 0, time.UTC)
	h.srv.cfg.Now = func() time.Time { return now }
	h.srv.cfg.LanguagesAI = &fluencyFakeAI{}
	speechFake := &fluencyFakeSpeech{transcript: "No, I'm not ready yet, the team is waiting in the main room right now."}
	h.srv.cfg.SpeechAI = speechFake
	h.srv.startLanguages()

	ana, _ := h.account("enabled", true, "ana-fluency@exemplo.com")
	if res, _ := h.do(ana, call{method: "POST", path: "/v1/languages", body: map[string]any{"code": "en"}}); res.StatusCode != 201 {
		t.Fatalf("create en: %d", res.StatusCode)
	}

	// 1. Save Hands-Free preference
	res, prefs := h.do(ana, call{method: "PUT", path: "/v1/languages/preferences", body: map[string]any{
		"dailyGoalMinutes": 20,
		"foundationPace":   "fast_2x",
		"foundationMode":   "mixed",
		"handsFree":        true,
	}})
	if res.StatusCode != 200 || prefs["handsFree"] != true {
		t.Fatalf("PUT preferences handsFree: %d %v", res.StatusCode, prefs)
	}

	// 2. Proactive Tutor session with 0 user texts -> creates A1 micro_lesson!
	res, sess := h.do(ana, call{path: "/v1/languages/en/tutor"})
	steps, _ := sess["steps"].([]any)
	if res.StatusCode != 200 || len(steps) == 0 {
		t.Fatalf("GET /tutor proactive: %d %v", res.StatusCode, sess)
	}
	firstStep := steps[0].(map[string]any)
	if firstStep["kind"] != "micro_lesson" || firstStep["itemId"] != "verb_be_core" {
		t.Fatalf("expected proactive micro_lesson for verb_be_core, got %v", firstStep)
	}

	// 3. Complete Micro-Aula -> 4h critical cooling
	res, st := h.do(ana, call{method: "POST", path: "/v1/languages/en/foundation/complete", body: map[string]any{
		"itemId":          "verb_be_core",
		"completedDrills": 2,
	}})
	if res.StatusCode != 200 || st["priority"] != "critical" {
		t.Fatalf("complete foundation: %d %v", res.StatusCode, st)
	}

	// 4. Advance +4h10m -> #1 Callan M2 return -> test speed-aware Callan & Real Ear endpoints
	now = now.Add(4*time.Hour + 10*time.Minute)
	res, sess2 := h.do(ana, call{path: "/v1/languages/en/tutor"})
	steps2, _ := sess2["steps"].([]any)
	if res.StatusCode != 200 || len(steps2) == 0 {
		t.Fatalf("GET /tutor after 4h: %d %v", res.StatusCode, sess2)
	}
	callanStep := steps2[0].(map[string]any)
	if callanStep["kind"] != "callan_m2" {
		t.Fatalf("expected #1 critical return callan_m2, got %v", callanStep)
	}
	drill := callanStep["callanDrill"].(map[string]any)
	res, callanAns := h.do(ana, call{method: "POST", path: "/v1/languages/en/callan/answer", body: map[string]any{
		"itemId":     "verb_be_core",
		"drillIdx":   callanStep["drillIdx"],
		"channel":    "speak",
		"response":   drill["target"],
		"reactionMs": 2200,
		"usedHelp":   false,
	}})
	if res.StatusCode != 200 || callanAns["pass"] != true || callanAns["rating"] != "good" {
		t.Fatalf("POST /callan/answer: %d %v", res.StatusCode, callanAns)
	}

	res, earAns := h.do(ana, call{method: "POST", path: "/v1/languages/en/ear/answer", body: map[string]any{
		"itemId":   "verb_be_core",
		"kind":     "dictation",
		"expected": "She isn't ready yet.",
		"response": "She isn't ready yet.",
	}})
	if res.StatusCode != 200 || earAns["pass"] != true {
		t.Fatalf("POST /ear/answer: %d %v", res.StatusCode, earAns)
	}

	// 5. Multi-turn Live Conversation with 35-second WAV (> 10s limit!)
	res, conv := h.do(ana, call{method: "POST", path: "/v1/languages/en/conversations", body: map[string]any{
		"targetItemIds": []string{"verb_be_core"},
		"channel":       "speak",
	}})
	if res.StatusCode != 201 || conv["id"] == "" {
		t.Fatalf("POST /conversations: %d %v", res.StatusCode, conv)
	}
	convID := conv["id"].(string)
	wav35 := makeServerWAVBase64(35.0)
	for turn := 1; turn <= 4; turn++ {
		res, conv = h.do(ana, call{method: "POST", path: "/v1/languages/en/conversations/" + convID + "/turn", body: map[string]any{
			"channel": "speak",
			"audio":   wav35,
			"finish":  turn == 4,
		}})
		if res.StatusCode != 200 {
			t.Fatalf("conversation turn %d (35s WAV): %d %v", turn, res.StatusCode, conv)
		}
	}
	if conv["status"] != "completed" || conv["summary"] == nil {
		t.Fatalf("expected completed conversation with summary, got %v", conv)
	}

	// 6. Immersion i+1 + 45s -> 30s fluency speech compression
	immStepFound := false
	var immKey string
	for _, rawSt := range steps2 {
		m := rawSt.(map[string]any)
		if m["kind"] == "immersion_i1" && m["immersion"] != nil {
			immKey = m["immersion"].(map[string]any)["immersionKey"].(string)
			immStepFound = true
			break
		}
	}
	if !immStepFound || immKey == "" {
		t.Fatalf("expected immersion_i1 step in session, steps=%v", steps2)
	}

	res, imm1 := h.do(ana, call{method: "POST", path: "/v1/languages/en/immersion/assess", body: map[string]any{
		"immersionKey": immKey,
		"round":        1,
		"audio":        makeServerWAVBase64(42.0),
	}})
	if res.StatusCode != 200 || imm1["wpm"].(float64) <= 0 {
		t.Fatalf("POST /immersion/assess round 1: %d %v", res.StatusCode, imm1)
	}
	res, imm2 := h.do(ana, call{method: "POST", path: "/v1/languages/en/immersion/assess", body: map[string]any{
		"immersionKey": immKey,
		"round":        2,
		"previousWpm":  imm1["wpm"],
		"audio":        makeServerWAVBase64(26.0),
	}})
	if res.StatusCode != 200 || imm2["wpmDelta"].(float64) <= 0 {
		t.Fatalf("POST /immersion/assess round 2 expected positive wpmDelta: %d %v", res.StatusCode, imm2)
	}
}
