package langs

import (
	"encoding/json"
	"testing"
	"time"
)

func TestAnswerSpoilerAndClosedCardBan(t *testing.T) {
	// Screenshot 1 exact bug: order card leaking the English target sentence inside qEn.
	spoilerOrder := Card{
		ID:     "ord_spoiler",
		Type:   "order",
		Skill:  "read",
		Q:      `Monte a frase: "Eu não sei o seu nome."`,
		QEn:    `Arrange the sentence: "I don't know your name."`,
		Tokens: []string{"your", "I", "name.", "don't", "know"},
		Answer: "I don't know your name.",
	}
	if !HasAnswerSpoiler(spoilerOrder) {
		t.Fatalf("expected HasAnswerSpoiler=true when qEn contains the exact order answer")
	}

	// Screenshot 2 exact bug: gap card leaking the completed English sentence inside qEn.
	spoilerGap := Card{
		ID:    "gap_spoiler",
		Type:  "gap",
		Skill: "read",
		Q:     `Complete para dizer "Eu não sei como fazer isso":`,
		QEn:   `Complete to say "I don't know how to do this":`,
		Text:  "I don't know ___ to do this.",
		Opts:  []string{"what", "how", "who", "where", "why"},
		A:     json.RawMessage(`1`),
	}
	if !HasAnswerSpoiler(spoilerGap) {
		t.Fatalf("expected HasAnswerSpoiler=true when qEn contains the completed gap sentence")
	}

	// Dictation leaking spoken sentence visibly in question.
	spoilerDict := Card{
		ID:    "dict_spoiler",
		Type:  "dictation",
		Skill: "listen",
		Q:     "Ouça e escreva:",
		QEn:   `Listen and type: "She isn't working today"`,
		Say:   json.RawMessage(`"She isn't working today"`),
	}
	if !HasAnswerSpoiler(spoilerDict) {
		t.Fatalf("expected HasAnswerSpoiler=true when dictation leaks say inside qEn")
	}

	cleanDict := Card{
		ID:    "dict_clean",
		Type:  "dictation",
		Skill: "listen",
		Q:     "Ouça a fala natural e digite a frase completa:",
		Say:   json.RawMessage(`"She isn't working today."`),
	}
	if HasAnswerSpoiler(cleanDict) {
		t.Fatalf("did not expect HasAnswerSpoiler on clean dictation")
	}

	// Verify 100% ban on closed multiple-choice / chip types.
	for _, banned := range []string{"mc", "tf", "order", "match", "odd", "gap", "listen_mc"} {
		if !IsBannedClosedCardType(banned) {
			t.Fatalf("expected card type %q to be banned in Tutor fluency sessions", banned)
		}
	}
	for _, allowed := range []string{"dictation", "minimal_pair", "speak"} {
		if IsBannedClosedCardType(allowed) {
			t.Fatalf("did not expect %q to be banned", allowed)
		}
	}
}

func TestHardPrerequisiteGateFamilyBuryingAnd4hCriticalCooling(t *testing.T) {
	db := newDB(t)
	ana := person(t, db, "ana")
	t0 := time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)
	_, _ = AddLanguage(db, ana, "en", "", "", t0)

	// Seed prerequisite verb_be (unseen) and dependent present_continuous (needs verb_be),
	// plus a legacy closed "mc" card in lang_cards to guarantee 0% banned cards leak into BuildTutorSession.
	drillsBe, _ := json.Marshal([]FoundationDrill{
		{Gear: 1, Kind: "repeat", PromptPt: "Ouça e repita:", Target: "She is at home."},
		{Gear: 2, Kind: "answer", DirectionPt: "Negativa", StarterCue: "No, she isn't...", PromptTarget: "Is she at work right now?", Target: "No, she isn't at work right now.", Accept: []string{"No, she is not at work right now."}},
		{Gear: 2, Kind: "answer", DirectionPt: "Afirmativa", StarterCue: "Yes, they're...", PromptTarget: "Are they ready to leave?", Target: "Yes, they're ready to leave.", Accept: []string{"Yes, they are ready to leave."}},
	})
	drillsCont, _ := json.Marshal([]FoundationDrill{
		{Gear: 1, Kind: "repeat", PromptPt: "Ouça e repita:", Target: "She is working right now."},
		{Gear: 2, Kind: "answer", DirectionPt: "Negativa", StarterCue: "No, he isn't...", PromptTarget: "Is he sleeping right now?", Target: "No, he isn't sleeping right now."},
	})
	_, err := db.Exec(`INSERT INTO lang_items
		(user_id, language, id, area, kind, axis, subcategory, roadmap_node_id, label, meaning, data, mold_json, drills_json, stage, source, created_at, updated_at)
		VALUES
		(?, 'en', 'present_continuous', 'gramatica', 'structure', 'sistema_verbal', 'Present Continuous', 'en.a2.present_continuous', 'be + -ing', 'ação agora', '{"expl":"am/is/are + verbo-ing"}', '{"ruleShort":"am/is/are + -ing"}', ?, 2, 'text', ?, ?),
		(?, 'en', 'verb_be', 'gramatica', 'structure', 'sistema_verbal', 'Verbo to be', 'en.a1.verb_to_be', 'am / is / are', 'ser ou estar', '{"expl":"Formas do verbo to be"}', '{"ruleShort":"I am, he/she is, we/you/they are"}', ?, 2, 'text', ?, ?)`,
		ana, string(drillsCont), Stamp(t0), Stamp(t0),
		ana, string(drillsBe), Stamp(t0), Stamp(t0))
	if err != nil {
		t.Fatalf("seed items: %v", err)
	}
	_, _ = db.Exec(`INSERT INTO lang_item_needs (user_id, language, item_id, needs_id) VALUES (?, 'en', 'present_continuous', 'verb_be')`, ana)
	// Even if an erroneous state marked present_continuous as acquiring before verb_be was taught,
	// the Hard Prerequisite Gate MUST refuse to test present_continuous until verb_be is taught!
	_, _ = db.Exec(`INSERT INTO lang_cards (user_id, language, id, item_id, type, skill, stage, data, created_at)
		VALUES (?, 'en', 'legacy_mc', 'verb_be', 'mc', 'read', 2, '{"id":"legacy_mc","type":"mc","skill":"read","q":"Escolha:","opts":["a","b","c","d","e"],"a":0}', ?)`,
		ana, Stamp(t0))
	pastDue := Stamp(t0.Add(-10 * time.Minute))
	_, _ = db.Exec(`INSERT INTO lang_card_schedule (user_id, language, card_id, state, stability, difficulty, due_at, scheduled_days, reps, lapses)
		VALUES (?, 'en', 'legacy_mc', 'relearning', 1, 5, ?, 0, 1, 1)`, ana, pastDue)

	sess, err := BuildTutorSession(db, ana, "en", "", 15, t0)
	if err != nil {
		t.Fatalf("BuildTutorSession t0: %v", err)
	}
	if len(sess.Steps) == 0 {
		t.Fatalf("expected steps in TutorSession")
	}

	seenFamilies := map[string]bool{}
	bePos, contPos := -1, -1
	for i, st := range sess.Steps {
		if st.Card != nil && IsBannedClosedCardType(st.Card.Type) {
			t.Fatalf("SC-001 violation: banned closed card type %q emitted in TutorSession", st.Card.Type)
		}
		if st.ItemID != "" {
			if seenFamilies[st.ItemID] {
				t.Fatalf("SC-002 violation: duplicate step for same structure/family %q in a single session", st.ItemID)
			}
			seenFamilies[st.ItemID] = true
		}
		if st.ItemID == "verb_be" {
			bePos = i
			if st.Kind != "micro_lesson" && st.Kind != "foundation" {
				t.Fatalf("expected untaught verb_be to enter as micro_lesson first, got %q", st.Kind)
			}
		}
		if st.ItemID == "present_continuous" {
			contPos = i
			if st.Kind != "micro_lesson" && st.Kind != "foundation" {
				t.Fatalf("Hard Prerequisite Gate violation: untaught present_continuous scheduled as %q before teaching", st.Kind)
			}
		}
	}
	if bePos == -1 {
		t.Fatalf("expected prerequisite verb_be in session")
	}
	if contPos != -1 && contPos < bePos {
		t.Fatalf("Hard Prerequisite Gate violation: dependent present_continuous (%d) came before prerequisite verb_be (%d)", contPos, bePos)
	}

	// Complete Micro-Aula + Callan Gear 1 for verb_be -> must set acquiring + priority="critical" + 4h cooling floor!
	stBe, err := CompleteFoundation(db, ana, "en", "verb_be", "", 3, t0)
	if err != nil {
		t.Fatalf("CompleteFoundation verb_be: %v", err)
	}
	if stBe.Status != StatusAcquiring || stBe.Priority != "critical" || stBe.FoundationSeenAt == nil {
		t.Fatalf("expected status=acquiring, priority=critical, foundationSeenAt!=nil; got %+v", stBe)
	}
	dueTime, _ := time.Parse("2006-01-02T15:04:05.000Z", *stBe.DueAt)
	if dueTime.Sub(t0) < CriticalCoolingDelay {
		t.Fatalf("expected >= 4h critical cooling delay, got %v", dueTime.Sub(t0))
	}

	// Query 45 min later (still inside 4h cooling window): verb_be MUST NOT appear!
	sessCooling, err := BuildTutorSession(db, ana, "en", "", 15, t0.Add(45*time.Minute))
	if err != nil {
		t.Fatalf("BuildTutorSession +45m: %v", err)
	}
	for _, st := range sessCooling.Steps {
		if st.ItemID == "verb_be" {
			t.Fatalf("SC-002 violation: verb_be reappeared after 45m inside 4h CriticalCoolingDelay (%+v)", st)
		}
	}

	// Query 4h05m later: verb_be MUST return at #1 top of queue as Callan Gear 2!
	t4h := t0.Add(4*time.Hour + 5*time.Minute)
	sessReturn, err := BuildTutorSession(db, ana, "en", "", 15, t4h)
	if err != nil {
		t.Fatalf("BuildTutorSession +4h05m: %v", err)
	}
	if len(sessReturn.Steps) == 0 || sessReturn.Steps[0].ItemID != "verb_be" {
		t.Fatalf("expected critical due verb_be at #1 top of queue after 4h, got steps=%+v", sessReturn.Steps)
	}
	if sessReturn.Steps[0].Kind != "callan_m2" || sessReturn.Steps[0].CallanDrill == nil {
		t.Fatalf("expected #1 critical return to be callan_m2 with drill, got %+v", sessReturn.Steps[0])
	}
}

func TestCallanSpeedAwareFSRSDrillRotationAndRealEar(t *testing.T) {
	db := newDB(t)
	ana := person(t, db, "ana")
	t0 := time.Date(2026, 12, 8, 9, 0, 0, 0, time.UTC)
	_, _ = AddLanguage(db, ana, "en", "", "", t0)

	drills, _ := json.Marshal([]FoundationDrill{
		{Gear: 1, Kind: "repeat", PromptPt: "Ouça e repita:", Target: "She isn't working today."},
		{Gear: 2, Kind: "answer", DirectionPt: "Negativa", StarterCue: "No, she isn't...", PromptTarget: "Is she working at the office today?", Target: "No, she isn't working at the office today.", Accept: []string{"No, she is not working at the office today."}},
		{Gear: 2, Kind: "answer", DirectionPt: "Afirmativa", StarterCue: "Yes, he's...", PromptTarget: "Is he waiting for the train right now?", Target: "Yes, he's waiting for the train right now.", Accept: []string{"Yes, he is waiting for the train right now."}},
	})
	_, err := db.Exec(`INSERT INTO lang_items
		(user_id, language, id, area, kind, axis, subcategory, roadmap_node_id, label, meaning, data, mold_json, drills_json, stage, source, created_at, updated_at)
		VALUES (?, 'en', 'pres_cont', 'gramatica', 'structure', 'sistema_verbal', 'Present Continuous', 'en.a2.present_continuous', 'be + -ing', 'ação agora', '{"ex":["She isn''t working today. = Ela não está trabalhando hoje."]}', '{"ruleShort":"am/is/are + -ing"}', ?, 2, 'text', ?, ?)`,
		ana, string(drills), Stamp(t0), Stamp(t0))
	if err != nil {
		t.Fatalf("seed item: %v", err)
	}
	_, _ = CompleteFoundation(db, ana, "en", "pres_cont", "", 1, t0)

	// 1. At t0 + 4h10m, fetch Callan M2 step #1
	t1 := t0.Add(4*time.Hour + 10*time.Minute)
	sess1, err := BuildTutorSession(db, ana, "en", "", 15, t1)
	if err != nil || len(sess1.Steps) == 0 {
		t.Fatalf("sess1: %v %+v", err, sess1.Steps)
	}
	step1 := sess1.Steps[0]
	firstTarget := step1.CallanDrill.Target

	// Learner makes an error -> must require immediate Callan repetition + critical 4h cooling!
	resFail, err := RecordCallanAttempt(db, ana, "en", CallanAttemptRequest{
		ItemID:     "pres_cont",
		DrillIdx:   step1.DrillIdx,
		Channel:    "speak",
		Response:   "No she not working today",
		ReactionMs: 2800,
		UsedHelp:   false,
	}, t1)
	if err != nil {
		t.Fatalf("RecordCallanAttempt fail: %v", err)
	}
	if resFail.Pass || !resFail.NeedsImmediateRepeat || resFail.ModelSentence != firstTarget {
		t.Fatalf("expected NeedsImmediateRepeat=true with ModelSentence=%q, got %+v", firstTarget, resFail)
	}
	if resFail.State.Priority != "critical" {
		t.Fatalf("expected priority=critical after error, got %q", resFail.State.Priority)
	}
	failDue, _ := time.Parse("2006-01-02T15:04:05.000Z", *resFail.State.DueAt)
	if failDue.Sub(t1) < CriticalCoolingDelay {
		t.Fatalf("expected >= 4h cooling after error, got %v", failDue.Sub(t1))
	}

	// 2. At t1 + 4h10m, item returns at #1 with a ROTATED NOVEL SENTENCE!
	t2 := t1.Add(4*time.Hour + 10*time.Minute)
	sess2, err := BuildTutorSession(db, ana, "en", "", 15, t2)
	if err != nil || len(sess2.Steps) == 0 {
		t.Fatalf("sess2: %v", err)
	}
	step2 := sess2.Steps[0]
	if step2.CallanDrill == nil || step2.CallanDrill.Target == firstTarget {
		t.Fatalf("SC-002 violation: expected rotated novel sentence on critical return, got %q again", firstTarget)
	}

	// Learner answers accurately, WITHOUT help, but SLOWLY (9.5s > 4.5s speak reflex threshold) -> Hard / priority="high" (~24h)
	resSlow, err := RecordCallanAttempt(db, ana, "en", CallanAttemptRequest{
		ItemID:     "pres_cont",
		DrillIdx:   step2.DrillIdx,
		Channel:    "speak",
		Response:   step2.CallanDrill.Target,
		ReactionMs: 9500,
		UsedHelp:   false,
	}, t2)
	if err != nil {
		t.Fatalf("RecordCallanAttempt slow: %v", err)
	}
	if !resSlow.Pass || resSlow.Rating != "hard" || resSlow.State.Priority != "high" {
		t.Fatalf("expected Pass=true, Rating=hard, Priority=high for slow translating answer; got %+v", resSlow)
	}
	slowDue, _ := time.Parse("2006-01-02T15:04:05.000Z", *resSlow.State.DueAt)
	if slowDue.Sub(t2) < 20*time.Hour || slowDue.Sub(t2) > 30*time.Hour {
		t.Fatalf("expected ~24h consolidation for slow Hard answer, got %v", slowDue.Sub(t2))
	}

	// 3. Next day (t2 + 25h): learner answers accurately AND FAST (2.1s <= 4.5s) -> Good / priority="normal" / multi-day FSRS-6 jump!
	t3 := t2.Add(25 * time.Hour)
	resFast, err := RecordCallanAttempt(db, ana, "en", CallanAttemptRequest{
		ItemID:     "pres_cont",
		DrillIdx:   step1.DrillIdx,
		Channel:    "speak",
		Response:   firstTarget,
		ReactionMs: 2100,
		UsedHelp:   false,
	}, t3)
	if err != nil {
		t.Fatalf("RecordCallanAttempt fast: %v", err)
	}
	if !resFast.Pass || resFast.Rating != "good" || resFast.State.Priority != "normal" || !resFast.State.CallanM2Proven {
		t.Fatalf("expected Pass=true, Rating=good, Priority=normal, CallanM2Proven=true; got %+v", resFast)
	}
	if resFast.State.ScheduledDays < 2 {
		t.Fatalf("expected multi-day FSRS-6 jump (>=2 days) on fast Good reflex, got %d", resFast.State.ScheduledDays)
	}

	// 4. Real Ear connected-speech dictation grading (word-by-word diff + ear_proven).
	resEarBad, err := RecordEarAttempt(db, ana, "en", EarAttemptRequest{
		ItemID:   "pres_cont",
		Kind:     "dictation",
		Expected: "She isn't working today.",
		Response: "She is working today",
	}, t3.Add(5*time.Minute))
	if err != nil {
		t.Fatalf("RecordEarAttempt bad: %v", err)
	}
	if resEarBad.Pass || len(resEarBad.WordDiff) == 0 || resEarBad.State.Priority != "critical" {
		t.Fatalf("expected failed dictation with word diff and critical priority, got %+v", resEarBad)
	}

	resEarOK, err := RecordEarAttempt(db, ana, "en", EarAttemptRequest{
		ItemID:   "pres_cont",
		Kind:     "dictation",
		Expected: "She isn't working today.",
		Response: "She isn't working today.",
	}, t3.Add(5*time.Hour))
	if err != nil {
		t.Fatalf("RecordEarAttempt ok: %v", err)
	}
	if !resEarOK.Pass || !resEarOK.State.EarProven || resEarOK.State.Priority != "normal" {
		t.Fatalf("expected EarProven=true and Priority=normal on accurate dictation, got %+v", resEarOK)
	}
}
