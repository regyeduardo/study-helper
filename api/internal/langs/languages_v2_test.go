package langs

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/regyeduardo/study-helper/api/internal/ai"
	"github.com/regyeduardo/study-helper/api/internal/blobs"
)

func TestKnownByTextCountsLearningWithFutureDue(t *testing.T) {
	db := newDB(t)
	ana := person(t, db, "ana")
	_, _ = AddLanguage(db, ana, "en", "", "", day)
	id := readyText(t, db, ana, "en", "Caminhar")
	yes := true

	// First right answer puts card in FSRS "learning" with due_at 10 minutes in the future.
	if err := RecordAnswer(db, ana, "en", Answer{
		TextID:     id,
		CardID:     "t_walk_mc",
		Stage:      "vocab",
		PromptLang: "native",
		Answer:     "caminhar",
		OK:         &yes,
		Schedule:   schedule("learning", 0, day.Add(10*time.Minute)),
	}, day); err != nil {
		t.Fatalf("RecordAnswer learning: %v", err)
	}

	// Immediately after answering right (before 10 min due), "você já sabe X%" must be > 0%.
	detail, err := LanguageDetail(db, ana, "en", day.Add(time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	if detail.Texts[0].Known != 25 {
		t.Fatalf("expected 25%% known right after learning answer, got %d%%", detail.Texts[0].Known)
	}
	if len(detail.Stages) != 3 {
		t.Fatalf("expected 3 reusable stage summaries, got %+v", detail.Stages)
	}

	// After 15 minutes (past due_at), the card is now due for review so known drops back until reviewed.
	detailLater, err := LanguageDetail(db, ana, "en", day.Add(15*time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	if detailLater.Due == 0 {
		t.Fatalf("expected card to become due after 15m, got due=%d", detailLater.Due)
	}
}

func TestGeneralReviewExcludesContextAndUnifiesSchedule(t *testing.T) {
	db := newDB(t)
	ana := person(t, db, "ana")
	_, _ = AddLanguage(db, ana, "en", "", "", day)
	textID := readyText(t, db, ana, "en", "Caminhar")
	yes := true

	// Answer a stage 1 card and a stage 4 context card, both becoming overdue later.
	if err := RecordAnswer(db, ana, "en", Answer{
		TextID:     textID,
		CardID:     "t_walk_mc",
		Stage:      "vocab",
		PromptLang: "native",
		OK:         &yes,
		Schedule:   schedule("review", 1, day.Add(24*time.Hour)),
	}, day); err != nil {
		t.Fatal(err)
	}
	if err := RecordAnswer(db, ana, "en", Answer{
		TextID:     textID,
		CardID:     textID + ".c_lit",
		Stage:      "context",
		PromptLang: "native",
		OK:         &yes,
		Schedule:   schedule("review", 1, day.Add(24*time.Hour)),
	}, day); err != nil {
		t.Fatal(err)
	}

	later := day.Add(48 * time.Hour)
	rev, err := Review(db, ana, "en", ReviewOptions{Limit: 50}, later)
	if err != nil {
		t.Fatalf("Review: %v", err)
	}
	if len(rev.Context) != 0 {
		t.Fatalf("context cards must NEVER enter general review, got %d", len(rev.Context))
	}
	foundWalk := false
	for _, c := range rev.Practice {
		if c.Stage == StageContext || c.ID == textID+".c_lit" {
			t.Fatalf("stage 4 context card leaked into general review: %+v", c)
		}
		if c.ID == "t_walk_mc" {
			foundWalk = true
		}
	}
	for _, it := range rev.Items.ByID {
		for _, c := range it.Test {
			if c.ID == "t_walk_mc" {
				foundWalk = true
			}
		}
	}
	if !foundWalk {
		t.Fatalf("expected overdue t_walk_mc in general review, got items=%v practice=%d", rev.Items.Keys, len(rev.Practice))
	}

	// Answering via general review (empty textId) updates the same unified schedule.
	if err := RecordAnswer(db, ana, "en", Answer{
		TextID:     "",
		CardID:     "t_walk_mc",
		Stage:      "review",
		PromptLang: "target",
		OK:         &yes,
		Schedule:   schedule("review", 7, later.Add(7*24*time.Hour)),
	}, later); err != nil {
		t.Fatalf("RecordAnswer review: %v", err)
	}
	out, _, err := TextOut(db, ana, "en", textID)
	if err != nil {
		t.Fatal(err)
	}
	if sc, ok := out.Schedules["t_walk_mc"]; !ok || sc.ScheduledDays != 7 {
		t.Fatalf("expected unified schedule updated to 7d on text, got %+v", out.Schedules["t_walk_mc"])
	}
}

func TestGeneratorPersistsToGlobalCatalogAndReusesAcrossUsers(t *testing.T) {
	db := newDB(t)
	mem := blobs.NewMemory()
	ana, bia := person(t, db, "ana"), person(t, db, "bia")
	_, _ = AddLanguage(db, ana, "en", "", "", day)
	_, _ = AddLanguage(db, bia, "en", "", "", day)

	g := &Generator{
		DB:      db,
		AI:      &fakeAI{answer: func(int, ai.Model, string) (string, error) { return okJSON(t), nil }},
		Models:  models,
		Now:     func() time.Time { return day },
		Cache:   &ItemCache{Blobs: mem},
		Catalog: NewCatalog(db, mem),
	}
	anaText, _ := AddText(db, ana, "en", "Chuva", "I used to walk to school every day\nBut now I won't walk in the rain", day)
	if err := g.Run(context.Background(), ana, anaText); err != nil {
		t.Fatal(err)
	}

	// Verify items and reusable cards were indexed into SQLite global catalog + R2.
	var globalItems, globalCards int
	_ = db.QueryRow(`SELECT COUNT(*) FROM lang_global_items WHERE language = 'en'`).Scan(&globalItems)
	_ = db.QueryRow(`SELECT COUNT(*) FROM lang_global_cards WHERE language = 'en'`).Scan(&globalCards)
	if globalItems < 4 || globalCards < 4 {
		t.Fatalf("expected global catalog populated: items=%d cards=%d", globalItems, globalCards)
	}

	// User B submits a text reusing "walk": prompt receives global ready items from SQL without needing index.json.
	reuseResp := `{"equivalences":[],"reuse":["walk"],"items":{"rain":{"area":"lexico","kind":"word","label":"rain","meaning":"chuva","test":[{"id":"rain_mc","type":"mc","skill":"read","q":"O que é rain?","qEn":"What is rain?","opts":["chuva","sol","vento","neve","nuvem"],"a":0,"covers":["rain"]}]}},"practice":[],"context":[]}`
	var gotPrompt string
	g.AI = &fakeAI{answer: func(_ int, _ ai.Model, p string) (string, error) { gotPrompt = p; return reuseResp, nil }}
	biaText, _ := AddText(db, bia, "en", "Na chuva", "I walk in the rain", day)
	if err := g.Run(context.Background(), bia, biaText); err != nil {
		t.Fatal(err)
	}
	if !json.Valid([]byte(reuseResp)) || gotPrompt == "" {
		t.Fatal("sanity")
	}
	out, _, err := TextOut(db, bia, "en", biaText)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := out.Items.ByID["walk"]; !ok {
		t.Fatalf("expected user B to receive reused global item 'walk', got %v", out.Items.Keys)
	}
	if out.Items.ByID["walk"].Stage != StageVocab {
		t.Fatalf("expected stage 1 on walk, got %d", out.Items.ByID["walk"].Stage)
	}
}

func TestTextOutSelfHealsLegacyTextContextCardIntoStage4AndCatalogRejectsIt(t *testing.T) {
	db := newDB(t)
	mem := blobs.NewMemory()
	cat := NewCatalog(db, mem)
	ana := person(t, db, "ana")
	_, _ = AddLanguage(db, ana, "es", "", "", day)
	textID := readyText(t, db, ana, "es", "Canción")

	// Simulate an already-saved poisoned practice card from before this fix ("O que a cantora diz sobre as fotos?").
	poisoned := Card{
		ID:     textID + ".p_singer",
		Type:   "mc",
		Skill:  "read",
		Stage:  StageVocab,
		Q:      "O que a cantora diz sobre as fotos?",
		Opts:   []string{"Ela as apaga", "Ela as queima", "Ela as deleta", "Ela as guarda todas", "Ela as publica"},
		A:      json.RawMessage("1"),
		Covers: []string{"walk"},
	}
	raw, _ := json.Marshal(poisoned)
	if _, err := db.Exec(`INSERT INTO lang_cards (user_id, language, id, type, skill, stage, data, created_at) VALUES (?, 'es', ?, 'mc', 'read', 1, ?, ?)`,
		ana, poisoned.ID, string(raw), Stamp(day)); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO lang_text_cards (user_id, text_id, language, card_id, part, position) VALUES (?, ?, 'es', ?, 'practice', 99)`,
		ana, textID, poisoned.ID); err != nil {
		t.Fatal(err)
	}

	// 1. Global catalog must reject it.
	if gk, err := cat.PutCard(context.Background(), "es", "walk", StageVocab, poisoned, day); err != nil || gk != "" {
		t.Fatalf("expected global catalog to reject text-context card, got key=%q err=%v", gk, err)
	}

	// 2. TextOut self-heals: poisoned card is removed from Practice (Stages 1–3) and moved to Context (Stage 4).
	out, _, err := TextOut(db, ana, "es", textID)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range out.Practice {
		if c.ID == poisoned.ID {
			t.Fatalf("poisoned text-context card leaked into Practice: %+v", c)
		}
	}
	foundInContext := false
	for _, c := range out.Context {
		if c.ID == poisoned.ID && c.Stage == StageContext {
			foundInContext = true
		}
	}
	if !foundInContext {
		t.Fatalf("expected poisoned card self-healed into Context, got %+v", out.Context)
	}

	// 3. General Review must strictly exclude it even if scheduled due.
	yes := true
	_ = RecordAnswer(db, ana, "es", Answer{
		TextID:     textID,
		CardID:     poisoned.ID,
		Stage:      "vocab",
		PromptLang: "native",
		OK:         &yes,
		Schedule:   schedule("review", 1, day.Add(time.Hour)),
	}, day)
	rev, err := Review(db, ana, "es", ReviewOptions{Limit: 50}, day.Add(48*time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range rev.Practice {
		if c.ID == poisoned.ID {
			t.Fatalf("poisoned text-context card leaked into General Review: %+v", c)
		}
	}
}
