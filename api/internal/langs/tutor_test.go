package langs

import (
	"context"
	"testing"
	"time"
)

func TestBuildTutorSessionRespectsDailyGoalSpiralReliefAndUnexpected(t *testing.T) {
	db := newDB(t)
	ana := person(t, db, "ana")
	now := time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)
	_, _ = AddLanguage(db, ana, "en", "", "", now)

	// Set 10-minute daily goal in preferences
	prefs, err := SaveTutorPreferences(db, ana, TutorPreferences{
		DailyGoalMinutes: 10,
		FoundationPace:   "fast_2x",
		FoundationMode:   "mixed",
	}, now)
	if err != nil {
		t.Fatalf("SaveTutorPreferences: %v", err)
	}
	if prefs.DailyGoalMinutes != 10 || prefs.FoundationPace != "fast_2x" {
		t.Fatalf("unexpected saved prefs: %+v", prefs)
	}

	// Seed 1 mastered item from older text (eligible for unexpected test), 1 struggling item (consecutive_fails=2 -> spiral relief), and 1 unseen item
	_, _ = db.Exec(`INSERT INTO lang_items (user_id, language, id, area, kind, axis, subcategory, roadmap_node_id, label, meaning, data, stage, source, created_at, updated_at)
		VALUES
		(?, 'en', 'old_mastered', 'gramatica', 'structure', 'sistema_verbal', 'Past Simple', 'en.a2.past_simple', 'Past Simple', 'passado concluído', '{}', 2, 'text', ?, ?),
		(?, 'en', 'hard_item', 'gramatica', 'structure', 'preposicao_regencia', 'Regência verbal', 'en.a2.dependent_prepositions', 'accuse someone of', 'acusar alguém de', '{}', 2, 'text', ?, ?),
		(?, 'en', 'new_word', 'lexico', 'word', 'verbo', 'Verbo irregular', 'en.a1.core_lexicon', 'lose', 'perder', '{}', 1, 'text', ?, ?)`,
		ana, Stamp(now.Add(-10*24*time.Hour)), Stamp(now.Add(-10*24*time.Hour)),
		ana, Stamp(now.Add(-2*24*time.Hour)), Stamp(now.Add(-2*24*time.Hour)),
		ana, Stamp(now), Stamp(now))

	_, _ = db.Exec(`INSERT INTO lang_structure_state (user_id, language, item_id, roadmap_node_id, status, written_proven, spoken_proven, fsrs_state, due_at, consecutive_fails, last_review_at, updated_at)
		VALUES
		(?, 'en', 'old_mastered', 'en.a2.past_simple', 'mastered', 1, 1, 'review', ?, 0, ?, ?),
		(?, 'en', 'hard_item', 'en.a2.dependent_prepositions', 'regressed', 0, 0, 'relearning', ?, 2, ?, ?)`,
		ana, Stamp(now.Add(10*24*time.Hour)), Stamp(now.Add(-5*24*time.Hour)), Stamp(now),
		ana, Stamp(now.Add(-1*time.Hour)), Stamp(now.Add(-2*time.Hour)), Stamp(now))

	cat := NewCatalog(db, nil)
	chOld, _ := cat.PutChallenge(context.Background(), "en", RealContextChallenge{
		VariantGroup:  "v1",
		Stage:         StageGrammar,
		SituationPt:   "Conte a um amigo o que você fez ontem.",
		PromptText:    "How was your weekend?",
		TargetItemIDs: []string{"old_mastered"},
	}, now.Add(-10*24*time.Hour))
	_, _ = db.Exec(`INSERT INTO lang_user_challenges (id, user_id, language, text_id, challenge_key, stage, status, due_at, created_at, updated_at)
		VALUES ('ch_old', ?, 'en', 'old_text', ?, 2, 'completed', ?, ?, ?)`, ana, chOld, Stamp(now.Add(5*24*time.Hour)), Stamp(now.Add(-10*24*time.Hour)), Stamp(now))

	sess, err := BuildTutorSession(db, ana, "en", "", 0, now)
	if err != nil {
		t.Fatalf("BuildTutorSession: %v", err)
	}
	if sess.DailyGoalMinutes != 10 {
		t.Fatalf("expected DailyGoalMinutes=10 from prefs, got %d", sess.DailyGoalMinutes)
	}
	if len(sess.Steps) == 0 {
		t.Fatalf("expected non-empty Tutor session steps")
	}
	var sawSpiral, sawUnexpected, sawFoundation bool
	for _, st := range sess.Steps {
		if st.Reason == "spiral_relief" {
			sawSpiral = true
		}
		if st.Kind == "unexpected_challenge" || st.Unexpected {
			sawUnexpected = true
		}
		if st.Kind == "foundation" || st.Kind == "micro_lesson" {
			sawFoundation = true
		}
	}
	if !sawSpiral {
		t.Fatalf("expected spiral_relief step for hard_item (consecutive_fails=2), steps=%+v", sess.Steps)
	}
	if !sawUnexpected {
		t.Fatalf("expected unexpected_challenge injected from older mastered/pending lesson, steps=%+v", sess.Steps)
	}
	if !sawFoundation {
		t.Fatalf("expected foundation step for unseen new_word mixed lightly with old items, steps=%+v", sess.Steps)
	}
}
