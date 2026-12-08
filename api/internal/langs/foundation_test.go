package langs

import (
	"testing"
	"time"
)

func TestCompleteFoundationEnforcesMin30MinAndNeverMasters(t *testing.T) {
	db := newDB(t)
	ana := person(t, db, "ana")
	now := time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)
	_, _ = AddLanguage(db, ana, "en", "", "", now)

	// Seed one item with rich taxonomy
	textID := readyText(t, db, ana, "en", "Mad")
	st, err := CompleteFoundation(db, ana, "en", "walk", textID, 3, now)
	if err != nil {
		t.Fatalf("CompleteFoundation: %v", err)
	}
	if st.Status != StatusAcquiring {
		t.Fatalf("expected status=%q after Stage 0 (never mastered), got %q", StatusAcquiring, st.Status)
	}
	if st.WrittenProven || st.SpokenProven {
		t.Fatalf("Stage 0 must not mark written/spoken proven")
	}
	if st.DueAt == nil {
		t.Fatalf("expected DueAt scheduled > 30 min after Stage 0")
	}
	due, err := time.Parse("2006-01-02T15:04:05.000Z", *st.DueAt)
	if err != nil {
		t.Fatalf("parse dueAt %q: %v", *st.DueAt, err)
	}
	if due.Sub(now) <= 30*time.Minute {
		t.Fatalf("due delay = %v, MUST be > 30m (anti cafe-com-leite)", due.Sub(now))
	}
}

func TestTwoDayCutoffXRayAcrossTexts(t *testing.T) {
	db := newDB(t)
	ana := person(t, db, "ana")
	now := time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)
	_, _ = AddLanguage(db, ana, "en", "", "", now)

	// Item A: fresh (due in 5 days > 2 days) -> FreshCovered
	freshDue := Stamp(now.Add(5 * 24 * time.Hour))
	_, _ = db.Exec(`INSERT INTO lang_structure_state (user_id, language, item_id, status, written_proven, spoken_proven, fsrs_state, due_at, updated_at)
		VALUES (?, 'en', 'item_fresh', 'mastered', 1, 1, 'review', ?, ?)`, ana, freshDue, Stamp(now))

	// Item B: due in 36 hours (<= 2 days cutoff) -> ImmediateReview
	soonDue := Stamp(now.Add(36 * time.Hour))
	_, _ = db.Exec(`INSERT INTO lang_structure_state (user_id, language, item_id, status, written_proven, spoken_proven, fsrs_state, due_at, updated_at)
		VALUES (?, 'en', 'item_soon', 'partial', 1, 0, 'review', ?, ?)`, ana, soonDue, Stamp(now))

	// Item C: never seen -> NewForFoundation
	xray, states, err := ComputeTextXRay(db, ana, "en", []string{"item_fresh", "item_soon", "item_new"}, now)
	if err != nil {
		t.Fatalf("ComputeTextXRay: %v", err)
	}
	if xray.FreshCovered != 1 || xray.ImmediateReview != 1 || xray.NewForFoundation != 1 {
		t.Fatalf("unexpected xray: %+v (want fresh=1, immediate=1, new=1)", xray)
	}
	if states["item_fresh"].Status != StatusMastered || states["item_soon"].Status != StatusPartial {
		t.Fatalf("unexpected states: %+v", states)
	}
}

func TestDontKnowAnswerForcesMin30MinAndIncrementsFails(t *testing.T) {
	db := newDB(t)
	ana := person(t, db, "ana")
	now := time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)
	_, _ = AddLanguage(db, ana, "en", "", "", now)
	textID := readyText(t, db, ana, "en", "Mad")

	no := false
	tooSoon := Stamp(now.Add(5 * time.Minute)) // simulates client sending < 30m
	err := RecordAnswer(db, ana, "en", Answer{
		TextID:     textID,
		CardID:     "t_walk_mc",
		Stage:      "vocab",
		PromptLang: "native",
		Answer:     "",
		OK:         &no,
		DontKnow:   true,
		Schedule:   &Schedule{State: "relearning", Step: 0, Stability: 1, Difficulty: 5, DueAt: &tooSoon, Reps: 1, Lapses: 1},
	}, now)
	if err != nil {
		t.Fatalf("RecordAnswer dontKnow: %v", err)
	}
	var savedDue string
	if err := db.QueryRow(`SELECT due_at FROM lang_card_schedule WHERE user_id = ? AND language = 'en' AND card_id = 't_walk_mc'`, ana).Scan(&savedDue); err != nil {
		t.Fatalf("read schedule: %v", err)
	}
	parsed, _ := time.Parse("2006-01-02T15:04:05.000Z", savedDue)
	if parsed.Sub(now) <= 30*time.Minute {
		t.Fatalf("saved card due_at = %v after now, MUST be > 30m", parsed.Sub(now))
	}
	var fails int
	if err := db.QueryRow(`SELECT consecutive_fails FROM lang_structure_state WHERE user_id = ? AND language = 'en' AND item_id = 'walk'`, ana).Scan(&fails); err != nil {
		t.Fatalf("read structure state: %v", err)
	}
	if fails < 1 {
		t.Fatalf("expected consecutive_fails >= 1 after dontKnow, got %d", fails)
	}
}

func TestGapAmbiguityCatchesLongBareSongLines(t *testing.T) {
	items := map[string]Item{
		"even": {Area: "lexico", Kind: "word", Axis: AxisAdverb, Label: "even", Meaning: "até, mesmo"},
		"girl": {Area: "lexico", Kind: "word", Axis: AxisRegisterPragmatics, Label: "girl", Meaning: "garota"},
	}
	card1 := Card{
		ID:     "even__3",
		Type:   "gap",
		Skill:  "read",
		Q:      "Complete:",
		Text:   "___ the sun doesn't seem to last.",
		Opts:   []string{"Even", "Only", "Also", "Just", "But"},
		Covers: []string{"even"},
	}
	if prob := GapAmbiguityProblem(card1, items, "even"); prob == "" {
		t.Fatalf("expected GapAmbiguityProblem to catch bare 6-word ambiguous gap %q", card1.Text)
	}
	cardGood := Card{
		ID:     "even__ok",
		Type:   "gap",
		Skill:  "read",
		Q:      `Complete com sentido de "Até mesmo o sol não parece durar":`,
		Text:   "___ the sun doesn't seem to last.",
		Opts:   []string{"Even", "Only", "Also", "Just", "But"},
		Covers: []string{"even"},
	}
	if prob := GapAmbiguityProblem(cardGood, items, "even"); prob != "" {
		t.Fatalf("did not expect problem when Portuguese meaning clue is given, got: %s", prob)
	}
}
