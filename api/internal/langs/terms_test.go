package langs

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/regyeduardo/study-helper/api/internal/ai"
	"github.com/regyeduardo/study-helper/api/internal/blobs"
)

func TestStandaloneTermsReuseZeroTokensAndBatchNew(t *testing.T) {
	ctx := context.Background()
	db := newDB(t)
	mem := blobs.NewMemory()
	cat := NewCatalog(db, mem)
	ana := person(t, db, "ana")
	_, _ = AddLanguage(db, ana, "en", "", "", day)

	// Pre-seed "take off" in the cross-user global catalog (as if another user generated it).
	seeded := Item{
		Area:    "lexico",
		Kind:    "phrasal_verb",
		Label:   "take off",
		Meaning: "decolar / tirar",
		Test: []Card{
			{
				ID:     "take_off__1",
				Type:   "mc",
				Skill:  "read",
				Q:      "O que significa 'take off'?",
				QEn:    "What does 'take off' mean?",
				Opts:   []string{"decolar", "pousar", "sentar", "olhar", "correr"},
				A:      json.RawMessage("0"),
				Covers: []string{"take_off"},
			},
			{
				ID:     "take_off__2",
				Type:   "speak",
				Skill:  "speak",
				Mode:   "repeat",
				Q:      "Repita:",
				Say:    json.RawMessage(`"The plane will take off."`),
				Target: "The plane will take off.",
				Covers: []string{"take_off"},
			},
		},
	}
	if err := cat.PutItem(ctx, "en", "take_off", seeded, "seed", day); err != nil {
		t.Fatal(err)
	}

	calls := 0
	batchJSON := `{"equivalences":[],"items":{
		"used_to":{"area":"gramatica","kind":"structure","label":"used to","meaning":"costumava","expl":"Hábito passado","test":[
			{"id":"used_to__1","type":"mc","skill":"read","q":"'I used to swim' significa:","qEn":"What does 'I used to swim' express?","opts":["Eu costumava nadar","Eu nado todo dia","Eu vou nadar","Eu estou nadando","Eu nunca nadei"],"a":0,"covers":["used_to"]},
			{"id":"used_to__2","type":"listen_mc","skill":"listen","q":"Ouça:","say":"I used to live here.","opts":["Eu costumava morar aqui","Eu moro aqui","Eu vou morar aqui","Eu nunca morei aqui","Eu quero morar aqui"],"a":0,"covers":["used_to"]}
		]},
		"mind_the_gap":{"area":"lexico","kind":"fixed_expression","label":"mind the gap","meaning":"cuidado com o vão","expl":"Aviso típico no metrô","test":[
			{"id":"mind_the_gap__1","type":"mc","skill":"read","q":"'Mind the gap' quer dizer:","opts":["Cuidado com o vão","Pule o espaço","Feche a porta","Espere na fila","Olhe o relógio"],"a":0,"covers":["mind_the_gap"]},
			{"id":"mind_the_gap__2","type":"speak","skill":"speak","mode":"repeat","q":"Fale:","say":"Mind the gap.","target":"Mind the gap.","covers":["mind_the_gap"]}
		]}
	},"practice":[],"context":[]}`

	g := &Generator{
		DB:      db,
		AI:      &fakeAI{answer: func(int, ai.Model, string) (string, error) { calls++; return batchJSON, nil }},
		Models:  models,
		Now:     func() time.Time { return day },
		Catalog: cat,
	}

	// 1 existing term + 2 new terms => MUST make exactly 1 AI batch call (Principle VI).
	res, err := g.AddTerms(ctx, ana, "en", []string{"take off", "used to", "mind the gap"})
	if err != nil {
		t.Fatalf("AddTerms: %v", err)
	}
	if calls != 1 {
		t.Fatalf("expected exactly 1 batched AI call for 2 new terms, got %d", calls)
	}
	if res.Added != 3 || res.Reused != 1 || res.Generated != 2 {
		t.Fatalf("unexpected AddTerms counts: %+v", res)
	}

	// Adding all 3 again for another user MUST make 0 AI calls!
	bia := person(t, db, "bia")
	_, _ = AddLanguage(db, bia, "en", "", "", day)
	res2, err := g.AddTerms(ctx, bia, "en", []string{"take off", "used to", "mind the gap"})
	if err != nil {
		t.Fatalf("AddTerms second user: %v", err)
	}
	if calls != 1 {
		t.Fatalf("expected 0 extra AI calls on full catalog hit, got total calls=%d", calls)
	}
	if res2.Reused != 3 || res2.Generated != 0 {
		t.Fatalf("expected 3 reused and 0 generated, got %+v", res2)
	}

	// List standalone terms and verify stages.
	terms, err := ListStandaloneTerms(db, ana, "en", day)
	if err != nil || len(terms) != 3 {
		t.Fatalf("ListStandaloneTerms: len=%d err=%v", len(terms), err)
	}
	// Delete one standalone term: disappears from user's standalone list, stays in global catalog.
	if err := DeleteStandaloneTerm(db, ana, "en", "take_off"); err != nil {
		t.Fatalf("DeleteStandaloneTerm: %v", err)
	}
	termsAfter, _ := ListStandaloneTerms(db, ana, "en", day)
	if len(termsAfter) != 2 {
		t.Fatalf("expected 2 standalone terms after delete, got %d", len(termsAfter))
	}
	if hit, _ := cat.FindByTerm(ctx, "en", "take off"); !hit.Found {
		t.Fatalf("global catalog must retain take_off after user deletes standalone term")
	}
}
