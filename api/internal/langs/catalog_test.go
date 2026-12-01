package langs

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/regyeduardo/study-helper/api/internal/blobs"
)

func TestStageOfDeterministicMapping(t *testing.T) {
	cases := []struct {
		area string
		kind string
		want int
	}{
		{"lexico", "word", StageVocab},
		{"gramatica", "structure", StageGrammar},
		{"gramatica", "contraction", StageGrammar},
		{"fonologia", "sound", StageGrammar},
		{"fonologia", "linking", StageGrammar},
		{"ortografia", "spelling", StageGrammar},
		{"registro", "register", StageGrammar},
		{"lexico", "phrasal_verb", StageExpressions},
		{"lexico", "collocation", StageExpressions},
		{"lexico", "idiom", StageExpressions},
		{"lexico", "fixed_expression", StageExpressions},
		{"semantica", "sense", StageExpressions},
		{"pragmatica", "function", StageExpressions},
		{"pragmatica", "discourse", StageExpressions},
	}
	for _, tc := range cases {
		if got := StageOf(tc.area, tc.kind); got != tc.want {
			t.Errorf("StageOf(%q, %q) = %d, want %d", tc.area, tc.kind, got, tc.want)
		}
	}
	if StageSlug(StageVocab) != "vocab" || StageSlug(StageGrammar) != "grammar" || StageSlug(StageExpressions) != "expressions" || StageSlug(StageContext) != "context" {
		t.Fatalf("unexpected stage slugs")
	}
}

func TestGlobalCatalogCrossUserReuse(t *testing.T) {
	ctx := context.Background()
	db := newDB(t)
	store := blobs.NewMemory()
	cat := NewCatalog(db, store)

	item := Item{
		Area:    "lexico",
		Kind:    "phrasal_verb",
		Label:   "take off",
		Meaning: "decolar / tirar",
		Expl:    "Verbo frasal muito comum.",
		Test: []Card{
			{
				ID:     "take_off_mc",
				Type:   "mc",
				Skill:  "read",
				Q:      "O que significa 'take off'?",
				QEn:    "What does 'take off' mean?",
				Opts:   []string{"decolar", "pousar", "correr", "dormir", "cantar"},
				OptsEn: []string{"to leave the ground", "to land", "to run", "to sleep", "to sing"},
				A:      json.RawMessage("0"),
				Covers: []string{"take_off"},
			},
			{
				ID:     "take_off_speak",
				Type:   "speak",
				Skill:  "speak",
				Mode:   "repeat",
				Q:      "Repita a frase:",
				QEn:    "Repeat the sentence:",
				Say:    json.RawMessage(`"The plane will take off soon."`),
				Target: "The plane will take off soon.",
				Covers: []string{"take_off"},
			},
		},
	}

	// Save item + reusable cards (stage 3) into global catalog (R2 + SQLite).
	if err := cat.PutItem(ctx, "en", "take_off", item, "model-a", day); err != nil {
		t.Fatalf("PutItem: %v", err)
	}
	practiceCard := Card{
		ID:     "p_take_off_listen",
		Type:   "listen_mc",
		Skill:  "listen",
		Q:      "O que a frase diz?",
		Say:    json.RawMessage(`"Take off your shoes."`),
		Opts:   []string{"Tire os sapatos", "Vista os sapatos", "Compre sapatos", "Lave os sapatos", "Guarde os sapatos"},
		A:      json.RawMessage("0"),
		Covers: []string{"take_off"},
	}
	key, err := cat.PutCard(ctx, "en", "take_off", StageExpressions, practiceCard, day)
	if err != nil || key == "" {
		t.Fatalf("PutCard: key=%q err=%v", key, err)
	}

	// Context cards (stage 4) must NEVER enter global catalog.
	ctxCard := Card{ID: "c1", Type: "mc", Skill: "read", Q: "Sobre o texto", DP: "literal", Opts: []string{"a", "b", "c", "d", "e"}, A: json.RawMessage("0")}
	if k, err := cat.PutCard(ctx, "en", "", StageContext, ctxCard, day); err != nil || k != "" {
		t.Fatalf("stage 4 must be skipped from global catalog: key=%q err=%v", k, err)
	}

	// Verify R2 files exist at exact expected paths.
	if r, _, err := store.Get(ctx, "lang/items/en/take_off.json", nil); err != nil {
		t.Fatalf("expected item blob in R2: %v", err)
	} else {
		r.Close()
	}
	if r, _, err := store.Get(ctx, "lang/cards/en/"+key+".json", nil); err != nil {
		t.Fatalf("expected card blob in R2: %v", err)
	} else {
		r.Close()
	}

	// Lookup by term (case-insensitive) works for another user with 0 AI calls.
	found, err := cat.FindByTerm(ctx, "en", "Take Off")
	if err != nil || !found.Found || found.ItemID != "take_off" || found.Stage != StageExpressions {
		t.Fatalf("FindByTerm: %+v err=%v", found, err)
	}
	if len(found.Item.Test) != 2 {
		t.Fatalf("expected 2 test cards loaded from catalog, got %d", len(found.Item.Test))
	}
	cards, err := cat.CardsForItem(ctx, "en", "take_off")
	if err != nil || len(cards) < 3 {
		t.Fatalf("expected test + practice cards in lang_global_cards, got %d err=%v", len(cards), err)
	}
}
