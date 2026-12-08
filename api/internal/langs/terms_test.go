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

func TestSpecificGrammarTopicAndRegencyIngestion(t *testing.T) {
	ctx := context.Background()
	db := newDB(t)
	mem := blobs.NewMemory()
	cat := NewCatalog(db, mem)
	ana := person(t, db, "ana")
	_, _ = AddLanguage(db, ana, "en", "", "", day)

	batchJSON := `{
		"equivalences":[],
		"items":{
			"present_perfect_vs_past_simple":{
				"area":"gramatica","kind":"structure","axis":"sistema_verbal","subcategory":"Present Perfect vs Past Simple",
				"label":"Present Perfect vs Past Simple","meaning":"passado conectado ao agora vs tempo acabado",
				"expl":"Use Present Perfect sem data fechada; Past Simple com tempo específico.",
				"ex":["I have lived here for 5 years. = Eu moro aqui há 5 anos.","I visited Rome in 2022. = Eu visitei Roma em 2022."],
				"mold":{
					"ruleShort":"Sem data fechada: have/has + particípio; data fechada: passado simples.",
					"matrix":{"affirmative":"I have worked here.","negative":"I haven't worked here.","question":"Have you worked here?"},
					"decisionMap":{"useWhen":"Conexão com o presente","contrastWith":[{"other":"Past Simple","difference":"tempo já encerrado (yesterday, in 2022)"}]}
				},
				"foundationDrills":[{"kind":"contrast","promptPt":"Diga que você já visitou Londres (sem dizer quando):","target":"I have visited London."}],
				"test":[{"id":"pp_1","type":"mc","skill":"read","q":"Qual frase expressa experiência de vida sem data fechada?","opts":["I have visited Rome.","I visited Rome yesterday.","I am visiting Rome.","I visit Rome.","I will visit Rome."],"a":0,"covers":["present_perfect_vs_past_simple"]}]
			},
			"accuse_of":{
				"area":"gramatica","kind":"structure","axis":"preposicao_regencia","subcategory":"Regência verbal",
				"label":"accuse someone of","meaning":"acusar alguém de",
				"expl":"O verbo accuse exige a preposição of + verbo-ing ou substantivo.",
				"ex":["They accused him of lying. = Eles o acusaram de mentir."],
				"mold":{"regency":"accuse + alguém + of + substantivo / verbo-ing","trapPtBr":"Não use 'from' nem 'to'."},
				"foundationDrills":[{"kind":"repeat","promptPt":"Diga que acusaram ele de mentir:","target":"They accused him of lying."}],
				"test":[{"id":"acc_1","type":"mc","skill":"read","q":"Qual preposição acompanha o verbo 'accuse'?","opts":["of","for","to","with","from"],"a":0,"covers":["accuse_of"]}]
			}
		},
		"practice":[],
		"challenges":[{
			"id":"ch_topic_1","variantGroup":"v1","stage":2,"cefr":"B1",
			"situationPt":"Um colega diz que você nunca viajou a trabalho e te acusa de atrasar o relatório.",
			"promptText":"Have you ever traveled for work, and why are they blaming you?",
			"targetItemIds":["present_perfect_vs_past_simple","accuse_of"]
		}],
		"context":[]
	}`

	calls := 0
	g := &Generator{
		DB:      db,
		AI:      &fakeAI{answer: func(int, ai.Model, string) (string, error) { calls++; return batchJSON, nil }},
		Models:  models,
		Now:     func() time.Time { return day },
		Catalog: cat,
	}

	res, err := g.AddTerms(ctx, ana, "en", []string{"Present Perfect vs Past Simple", "accuse someone of"})
	if err != nil {
		t.Fatalf("AddTerms grammar topics: %v", err)
	}
	if calls != 1 || res.Added != 2 || res.Generated != 2 {
		t.Fatalf("unexpected result: calls=%d res=%+v", calls, res)
	}
	listed, err := ListStandaloneTerms(db, ana, "en", day)
	if err != nil || len(listed) != 2 {
		t.Fatalf("ListStandaloneTerms: len=%d err=%v", len(listed), err)
	}
	axes := map[string]string{}
	for _, it := range listed {
		axes[it.ID] = it.Axis
	}
	if axes["present_perfect_vs_past_simple"] != AxisVerbSystem {
		t.Fatalf("expected axis %q, got %q", AxisVerbSystem, axes["present_perfect_vs_past_simple"])
	}
	if axes["accuse_of"] != AxisPrepositionRegency {
		t.Fatalf("expected axis %q, got %q", AxisPrepositionRegency, axes["accuse_of"])
	}
	var chCount int
	if err := db.QueryRow(`SELECT COUNT(*) FROM lang_user_challenges WHERE user_id = ? AND language = 'en'`, ana).Scan(&chCount); err != nil || chCount != 1 {
		t.Fatalf("expected 1 persisted real-context challenge for specific topics, got %d err=%v", chCount, err)
	}
}
