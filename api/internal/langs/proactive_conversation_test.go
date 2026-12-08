package langs

import (
	"bytes"
	"context"
	"encoding/binary"
	"math"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/regyeduardo/study-helper/api/internal/ai"
	"github.com/regyeduardo/study-helper/api/internal/blobs"
	"github.com/regyeduardo/study-helper/api/internal/speech"
)

type scriptedFluencyAI struct {
	mu             sync.Mutex
	proactiveCalls int
	convTurnCalls  int
	convEvalCalls  int
	immersionCalls int
}

func (s *scriptedFluencyAI) Chat(_ context.Context, _ ai.Model, prompt string, _ bool) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	switch {
	case strings.Contains(prompt, "PROACTIVE_ROADMAP_NODE"):
		s.proactiveCalls++
		return `{
			"equivalences": [["isn't", "is not"], ["aren't", "are not"]],
			"items": {
				"verb_to_be_affirm": {
					"area": "gramatica",
					"kind": "structure",
					"axis": "sistema_verbal",
					"subcategory": "Verbo to be",
					"roadmapNodeId": "en.a1.verb_to_be",
					"label": "am / is / are (afirmativa e negativa)",
					"say": "She isn't at home right now.",
					"meaning": "ser ou estar no presente",
					"expl": "Em inglês o verbo to be muda conforme a pessoa (I am, he/she/it is, we/you/they are) e faz a negativa direto com isn't / aren't.",
					"ex": ["I'm tired today. = Estou cansado hoje.", "She isn't ready yet. = Ela ainda não está pronta."],
					"needs": [],
					"mold": {
						"ruleShort": "I am · he/she/it is · we/you/they are; negativa com am not / isn't / aren't.",
						"matrix": {"affirmative": "She is ready.", "negative": "She isn't ready.", "question": "Is she ready?"},
						"decisionMap": {"useWhen": "Estado, identidade ou localização atual.", "contrastWith": [{"other": "do/does", "difference": "Nunca use don't/doesn't com am/is/are."}]},
						"trapPtBr": "Brasileiros costumam esquecer o sujeito ('Is raining' em vez de 'It is raining')."
					},
					"foundationDrills": [
						{"gear": 1, "kind": "repeat", "promptPt": "Ouça e sinta a contração natural:", "target": "She isn't at the office today."},
						{"gear": 1, "kind": "answer", "directionPt": "Negativa", "starterCue": "No, she isn't...", "promptPt": "Responda negando em frase completa:", "promptTarget": "Is she at the office today?", "target": "No, she isn't at the office today.", "accept": ["No, she is not at the office today."]},
						{"gear": 2, "kind": "answer", "directionPt": "Afirmativa", "starterCue": "Yes, they're...", "promptPt": "Responda afirmando:", "promptTarget": "Are they ready for the meeting?", "target": "Yes, they're ready for the meeting.", "accept": ["Yes, they are ready for the meeting."]},
						{"gear": 2, "kind": "answer", "directionPt": "Negativa", "starterCue": "No, I'm not...", "promptPt": "Responda negando:", "promptTarget": "Are you busy right now?", "target": "No, I'm not busy right now.", "accept": ["No, I am not busy right now."]}
					],
					"test": [
						{"id": "be_dict_1", "type": "dictation", "skill": "listen", "q": "Ouça a fala conectada e digite a frase completa:", "say": "She isn't ready for the meeting yet.", "covers": ["verb_to_be_affirm"]}
					]
				}
			},
			"practice": [],
			"context": []
		}`, nil
	case strings.Contains(prompt, "CONVERSATION_OPEN"):
		return `{"scenarioPt": "Um colega de trabalho liga para saber como está o andamento da mudança de escritório hoje.", "openingTutor": "Hey! How are things going at the new office today? Is everyone working from there right now?"}`, nil
	case strings.Contains(prompt, "CONVERSATION_EVAL"):
		s.convEvalCalls++
		return `{
			"pass": true,
			"overallFeedbackPt": "Ótima conversa! Você sustentou os turnos com naturalidade e aplicou o Present Continuous sem esquiva.",
			"correction": "",
			"closingTutor": "Got it, thanks for the update! Let's catch up tomorrow morning.",
			"items": [
				{"itemId": "present_continuous", "passed": true, "avoided": false, "feedbackPt": "Usou am/is/are + -ing de forma natural para descrever o que está acontecendo hoje."}
			]
		}`, nil
	case strings.Contains(prompt, "CONVERSATION_TURN"):
		s.convTurnCalls++
		return `{"tutorReply": "Oh, really? Why isn't the internet working on the second floor right now?"}`, nil
	case strings.Contains(prompt, "IMMERSION_GENERATE"):
		s.immersionCalls++
		return `{
			"title": "Manhã de chuva na estação",
			"retellPromptPt": "Conte com suas próprias palavras o que está acontecendo na estação e o que Ana decidiu fazer.",
			"lines": [
				{"speaker": "Ana", "text": "Look at the sky. It's raining heavily again.", "translationPt": "Olhe para o céu. Está chovendo forte de novo."},
				{"speaker": "Leo", "text": "Yeah, and everyone is waiting for the train inside.", "translationPt": "Pois é, e todo mundo está esperando o trem lá dentro."},
				{"speaker": "Ana", "text": "My manager is calling me right now.", "translationPt": "Meu gerente está me ligando agora mesmo."},
				{"speaker": "Leo", "text": "Are you working from the office today?", "translationPt": "Você está trabalhando do escritório hoje?"},
				{"speaker": "Ana", "text": "No, I'm going back home because the trains aren't moving.", "translationPt": "Não, estou voltando para casa porque os trens não estão andando."},
				{"speaker": "Leo", "text": "Smart move. I'm grabbing a coffee first.", "translationPt": "Boa ideia. Vou pegar um café primeiro."}
			]
		}`, nil
	case strings.Contains(prompt, "IMMERSION_ASSESS"):
		return `{
			"pass": true,
			"feedbackPt": "Fala contínua clara e com ritmo mais fluido na segunda rodada!",
			"naturalModel": "Everyone is waiting inside the station because it's raining and the trains aren't moving, so Ana is going back home to work remotely.",
			"usedFocusItemIds": ["present_continuous"]
		}`, nil
	default:
		return `{}`, nil
	}
}

type fakeLongSpeechAI struct {
	transcript string
}

func (f *fakeLongSpeechAI) Transcribe(_ context.Context, _ ai.Model, _ []byte, _ string) (string, error) {
	return f.transcript, nil
}

func (f *fakeLongSpeechAI) ListenAudio(_ context.Context, _ ai.Model, _ []byte, _, _ string) (string, ai.ChatUsage, error) {
	return `{"ok":true,"issues":[]}`, ai.ChatUsage{}, nil
}

func makeSpeechWAV(seconds float64) []byte {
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
		v := int16(0.22 * 32767 * math.Sin(2*math.Pi*320*float64(i)/float64(sr)))
		_ = binary.Write(&buf, binary.LittleEndian, v)
	}
	return buf.Bytes()
}

func TestProactiveCurriculumZeroUserTextsAndGlobalCatalogReuse(t *testing.T) {
	db := newDB(t)
	ctx := context.Background()
	now := time.Date(2026, 12, 8, 10, 0, 0, 0, time.UTC)
	ana := person(t, db, "ana")
	bia := person(t, db, "bia")
	_, _ = AddLanguage(db, ana, "en", "", "", now)
	_, _ = AddLanguage(db, bia, "en", "", "", now)

	fakeAI := &scriptedFluencyAI{}
	gen := &Generator{
		DB:      db,
		AI:      fakeAI,
		Models:  []ai.Model{{Provider: "openai", ID: "gpt-test"}},
		Now:     func() time.Time { return now },
		Catalog: NewCatalog(db, blobs.NewMemory()),
	}

	// Ana has ZERO texts and ZERO standalone terms -> Proactive Tutor must automatically unlock A1 node!
	sessAna, err := gen.BuildProactiveTutorSession(ctx, ana, "en", "", 15, now)
	if err != nil {
		t.Fatalf("BuildProactiveTutorSession Ana: %v", err)
	}
	if len(sessAna.Steps) == 0 {
		t.Fatalf("SC-003 violation: expected proactive A1 steps even with 0 user texts")
	}
	if sessAna.Steps[0].Kind != "micro_lesson" {
		t.Fatalf("expected first proactive step to be concrete micro_lesson, got %q", sessAna.Steps[0].Kind)
	}
	if fakeAI.proactiveCalls != 1 {
		t.Fatalf("expected 1 lean proactive AI micro-batch call for Ana, got %d", fakeAI.proactiveCalls)
	}

	// Bia also has ZERO texts -> must reuse the Cross-User Global Catalog at ZERO AI tokens!
	sessBia, err := gen.BuildProactiveTutorSession(ctx, bia, "en", "", 15, now)
	if err != nil {
		t.Fatalf("BuildProactiveTutorSession Bia: %v", err)
	}
	if len(sessBia.Steps) == 0 || sessBia.Steps[0].ItemID != "verb_to_be_affirm" {
		t.Fatalf("expected Bia to receive reused A1 micro_lesson, got %+v", sessBia.Steps)
	}
	if fakeAI.proactiveCalls != 1 {
		t.Fatalf("SC-003 / Principle VI violation: expected 0 extra AI calls for Bia via global catalog reuse, got %d total calls", fakeAI.proactiveCalls)
	}
}

func TestLiveMultiTurnConversationDualChannelFIReAnd60sAudio(t *testing.T) {
	db := newDB(t)
	ctx := context.Background()
	tDay1 := time.Date(2026, 12, 8, 10, 0, 0, 0, time.UTC)
	ana := person(t, db, "ana")
	_, _ = AddLanguage(db, ana, "en", "", "", tDay1)

	// Seed verb_be (already partial -> eligible for FIRe credit), present_continuous (taught, needs verb_be),
	// and future_will (UNTAUGHT -> must be excluded by Hard Prerequisite Gate!).
	_, err := db.Exec(`INSERT INTO lang_items
		(user_id, language, id, area, kind, axis, subcategory, roadmap_node_id, label, meaning, data, stage, source, created_at, updated_at)
		VALUES
		(?, 'en', 'verb_be', 'gramatica', 'structure', 'sistema_verbal', 'Verbo to be', 'en.a1.verb_to_be', 'am / is / are', 'ser/estar', '{}', 2, 'proactive', ?, ?),
		(?, 'en', 'present_continuous', 'gramatica', 'structure', 'sistema_verbal', 'Present Continuous', 'en.a2.present_continuous', 'be + -ing', 'ação agora', '{}', 2, 'proactive', ?, ?),
		(?, 'en', 'future_will', 'gramatica', 'structure', 'sistema_verbal', 'Future will', 'en.a2.future_forms', 'will / won''t', 'futuro', '{}', 2, 'proactive', ?, ?)`,
		ana, Stamp(tDay1), Stamp(tDay1),
		ana, Stamp(tDay1), Stamp(tDay1),
		ana, Stamp(tDay1), Stamp(tDay1))
	if err != nil {
		t.Fatalf("seed items: %v", err)
	}
	_, _ = db.Exec(`INSERT INTO lang_item_needs (user_id, language, item_id, needs_id) VALUES (?, 'en', 'present_continuous', 'verb_be')`, ana)
	_, _ = db.Exec(`INSERT INTO lang_structure_state
		(user_id, language, item_id, roadmap_node_id, status, foundation_seen_at, written_proven, spoken_proven, stability, scheduled_days, due_at, updated_at)
		VALUES
		(?, 'en', 'verb_be', 'en.a1.verb_to_be', 'partial', ?, 1, 0, 3.0, 4, ?, ?),
		(?, 'en', 'present_continuous', 'en.a2.present_continuous', 'acquiring', ?, 0, 0, 1.0, 1, ?, ?)`,
		ana, Stamp(tDay1.Add(-48*time.Hour)), Stamp(tDay1.Add(24*time.Hour)), Stamp(tDay1),
		ana, Stamp(tDay1.Add(-5*time.Hour)), Stamp(tDay1.Add(-1*time.Hour)), Stamp(tDay1))

	fakeAI := &scriptedFluencyAI{}
	speechAI := &fakeLongSpeechAI{
		transcript: "Right now everyone is working from the first floor because technicians are fixing the router upstairs and nobody is complaining.",
	}
	nowVar := tDay1
	assessor := &speech.Assessor{
		DB:    db,
		Blobs: blobs.NewMemory(),
		AI:    speechAI,
		Now:   func() time.Time { return nowVar },
	}
	engine := &ConversationEngine{
		DB:     db,
		AI:     fakeAI,
		Models: []ai.Model{{Provider: "openai", ID: "gpt-test"}},
		Speech: assessor,
		Now:    func() time.Time { return nowVar },
	}

	// Day 1: Written 4-turn live conversation (even if caller passes future_will, untaught items are filtered out!).
	conv1, err := engine.StartConversation(ctx, ana, "en", []string{"present_continuous", "future_will"}, "write")
	if err != nil {
		t.Fatalf("StartConversation write: %v", err)
	}
	for _, tid := range conv1.TargetItemIDs {
		if tid == "future_will" {
			t.Fatalf("Hard Prerequisite Gate violation: untaught future_will allowed into Live Conversation")
		}
	}
	if len(conv1.Turns) != 1 || conv1.Turns[0].Role != "tutor" {
		t.Fatalf("expected opening Tutor turn, got %+v", conv1.Turns)
	}

	// Turns 1..3: dynamic back-and-forth
	for turn := 1; turn <= 3; turn++ {
		conv1, err = engine.SubmitTurn(ctx, ConversationTurnRequest{
			UserID:         ana,
			Language:       "en",
			ConversationID: conv1.ID,
			Channel:        "write",
			Text:           "Most people are working from the café downstairs while the IT team is checking the cables.",
		})
		if err != nil {
			t.Fatalf("SubmitTurn write %d: %v", turn, err)
		}
		if conv1.Status != "active" {
			t.Fatalf("expected active status at turn %d, got %q", turn, conv1.Status)
		}
	}
	// Turn 4 (finish): triggers strict evaluation + FIRe credit
	conv1, err = engine.SubmitTurn(ctx, ConversationTurnRequest{
		UserID:         ana,
		Language:       "en",
		ConversationID: conv1.ID,
		Channel:        "write",
		Text:           "They are replacing the main switch right now, so everything is coming back soon.",
		Finish:         true,
	})
	if err != nil {
		t.Fatalf("SubmitTurn write finish: %v", err)
	}
	if conv1.Status != "completed" || conv1.Summary == nil || !conv1.Summary.Pass {
		t.Fatalf("expected completed conversation with passing summary, got %+v", conv1)
	}
	if !contains(conv1.Summary.FireCredited, "verb_be") {
		t.Fatalf("expected FIRe prerequisite credit propagated to verb_be, got %+v", conv1.Summary.FireCredited)
	}
	statesDay1, _ := LoadStructureStates(db, ana, "en", []string{"present_continuous"})
	if !statesDay1["present_continuous"].WrittenProven || statesDay1["present_continuous"].Status != StatusPartial {
		t.Fatalf("expected WrittenProven=true and Status=partial (awaiting spoken proof on a spaced occasion), got %+v", statesDay1["present_continuous"])
	}

	// Day 2 (+26h): Spoken 4-turn live conversation with 35-second WAV audio (> 10s limit, up to 60s)!
	nowVar = tDay1.Add(26 * time.Hour)
	conv2, err := engine.StartConversation(ctx, ana, "en", []string{"present_continuous"}, "speak")
	if err != nil {
		t.Fatalf("StartConversation speak Day 2: %v", err)
	}
	wav35s := makeSpeechWAV(35.0)
	for turn := 1; turn <= 4; turn++ {
		conv2, err = engine.SubmitTurn(ctx, ConversationTurnRequest{
			UserID:         ana,
			Language:       "en",
			ConversationID: conv2.ID,
			Channel:        "speak",
			Audio:          wav35s,
			Finish:         turn == 4,
		})
		if err != nil {
			t.Fatalf("SubmitTurn 35s audio turn %d: %v", turn, err)
		}
	}
	statesDay2, _ := LoadStructureStates(db, ana, "en", []string{"present_continuous"})
	if !statesDay2["present_continuous"].SpokenProven || statesDay2["present_continuous"].Status != StatusMastered {
		t.Fatalf("expected dual-channel StatusMastered after Write (Day 1) + Speak 35s (Day 2), got %+v", statesDay2["present_continuous"])
	}
}

func TestImmersionIPlusOneAnd45to30FluencyCompression(t *testing.T) {
	db := newDB(t)
	ctx := context.Background()
	now := time.Date(2026, 12, 8, 14, 0, 0, 0, time.UTC)
	ana := person(t, db, "ana")
	_, _ = AddLanguage(db, ana, "en", "", "", now)

	_, _ = db.Exec(`INSERT INTO lang_items
		(user_id, language, id, area, kind, axis, subcategory, roadmap_node_id, label, meaning, data, stage, source, created_at, updated_at)
		VALUES (?, 'en', 'present_continuous', 'gramatica', 'structure', 'sistema_verbal', 'Present Continuous', 'en.a2.present_continuous', 'be + -ing', 'ação agora', '{}', 2, 'proactive', ?, ?)`,
		ana, Stamp(now), Stamp(now))
	_, _ = db.Exec(`INSERT INTO lang_structure_state (user_id, language, item_id, roadmap_node_id, status, foundation_seen_at, due_at, updated_at)
		VALUES (?, 'en', 'present_continuous', 'en.a2.present_continuous', 'acquiring', ?, ?, ?)`,
		ana, Stamp(now.Add(-6*time.Hour)), Stamp(now), Stamp(now))

	fakeAI := &scriptedFluencyAI{}
	speechAI := &fakeLongSpeechAI{
		transcript: "Everyone is waiting inside the train station because it is raining heavily and the trains are not moving so Ana is going back home to work remotely today.",
	}
	imm := &ImmersionEngine{
		DB:     db,
		AI:     fakeAI,
		Models: []ai.Model{{Provider: "openai", ID: "gpt-test"}},
		Speech: &speech.Assessor{DB: db, Blobs: blobs.NewMemory(), AI: speechAI, Now: func() time.Time { return now }},
		Now:    func() time.Time { return now },
	}

	story1, err := imm.GetOrCreateImmersion(ctx, ana, "en", []string{"present_continuous"})
	if err != nil {
		t.Fatalf("GetOrCreateImmersion 1: %v", err)
	}
	if len(story1.Lines) < 6 || story1.Round1Seconds != 45 || story1.Round2Seconds != 30 {
		t.Fatalf("expected 6+ i+1 lines and 45s->30s rounds, got %+v", story1)
	}
	// Second fetch hits lang_global_immersions at 0 tokens!
	_, err = imm.GetOrCreateImmersion(ctx, ana, "en", []string{"present_continuous"})
	if err != nil || fakeAI.immersionCalls != 1 {
		t.Fatalf("expected cached global immersion (1 call total), calls=%d err=%v", fakeAI.immersionCalls, err)
	}

	// Round 1: 42s recording
	r1, err := imm.AssessRound(ctx, ImmersionAssessRequest{
		UserID:       ana,
		Language:     "en",
		ImmersionKey: story1.ImmersionKey,
		Round:        1,
		Audio:        makeSpeechWAV(42.0),
	})
	if err != nil {
		t.Fatalf("AssessRound 1 (42s): %v", err)
	}
	// Round 2: same 28-word story retold in 27s -> WPM increases!
	r2, err := imm.AssessRound(ctx, ImmersionAssessRequest{
		UserID:       ana,
		Language:     "en",
		ImmersionKey: story1.ImmersionKey,
		Round:        2,
		PreviousWPM:  r1.WPM,
		Audio:        makeSpeechWAV(27.0),
	})
	if err != nil {
		t.Fatalf("AssessRound 2 (27s): %v", err)
	}
	if r2.WPM <= r1.WPM || r2.WPMDelta <= 0 {
		t.Fatalf("expected WPM gain from 45s round (%d WPM) to 30s round (%d WPM, delta=%d)", r1.WPM, r2.WPM, r2.WPMDelta)
	}
	st, _ := LoadStructureStates(db, ana, "en", []string{"present_continuous"})
	if !st["present_continuous"].DiscourseProven {
		t.Fatalf("expected DiscourseProven=true after completing 45s->30s fluency compression, got %+v", st["present_continuous"])
	}
}
