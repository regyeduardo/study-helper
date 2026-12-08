package langs

import "testing"

func TestNormalizeTaxonomyAndStageRouting(t *testing.T) {
	cases := []struct {
		name      string
		item      Item
		wantAxis  string
		wantSub   string
		wantStage int
	}{
		{
			name:      "verb tense routes to grammar never vocab",
			item:      Item{Area: "gramatica", Kind: "structure", Axis: "sistema_verbal", Subcategory: "Present Continuous", Label: "be + -ing"},
			wantAxis:  AxisVerbSystem,
			wantSub:   "Present Continuous",
			wantStage: StageGrammar,
		},
		{
			name:      "verbal regency misclassified as word routes to grammar",
			item:      Item{Area: "lexico", Kind: "word", Axis: "preposicao_regencia", Subcategory: "Regência verbal", Label: "listen to"},
			wantAxis:  AxisPrepositionRegency,
			wantSub:   "Regência verbal",
			wantStage: StageGrammar,
		},
		{
			name:      "register vocative never stays in vocab",
			item:      Item{Area: "registro", Kind: "word", Label: "girl"},
			wantAxis:  AxisRegisterPragmatics,
			wantSub:   "Registro e uso social",
			wantStage: StageExpressions,
		},
		{
			name:      "plain verb infers verb axis in stage 1",
			item:      Item{Area: "lexico", Kind: "word", Label: "lose", Mold: &ItemMold{Paradigm: &VerbParadigm{Base: "lose", Past: "lost", Participle: "lost"}}},
			wantAxis:  AxisVerb,
			wantSub:   "Verbo",
			wantStage: StageVocab,
		},
		{
			name:      "phrasal verb routes to stage 3 expressions",
			item:      Item{Area: "lexico", Kind: "phrasal_verb", Label: "turn into"},
			wantAxis:  AxisPhrasalVerb,
			wantSub:   "Phrasal verb",
			wantStage: StageExpressions,
		},
		{
			name:      "orthography confusable pair routes to grammar",
			item:      Item{Area: "ortografia", Kind: "spelling", Label: "lose vs loose"},
			wantAxis:  AxisSoundsSpelling,
			wantSub:   "Ortografia e pares confundíveis",
			wantStage: StageGrammar,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := NormalizeItemTaxonomy(tc.item)
			if got.Axis != tc.wantAxis {
				t.Fatalf("axis = %q, want %q", got.Axis, tc.wantAxis)
			}
			if got.Subcategory != tc.wantSub {
				t.Fatalf("subcategory = %q, want %q", got.Subcategory, tc.wantSub)
			}
			if got.Stage != tc.wantStage {
				t.Fatalf("stage = %d, want %d", got.Stage, tc.wantStage)
			}
			if AxisLabel(got.Axis) == "" || AxisLabel(got.Axis) == "Léxico" {
				t.Fatalf("axis label must be rich, never generic Léxico; got %q", AxisLabel(got.Axis))
			}
		})
	}
}

func TestEnsureItemMoldSynthesizesDefaults(t *testing.T) {
	it := NormalizeItemTaxonomy(Item{
		Area:    "gramatica",
		Kind:    "structure",
		Axis:    AxisVerbSystem,
		Label:   "Present Continuous",
		Meaning: "ação em andamento agora",
		Expl:    "Usa am/is/are + verbo-ing para o que está acontecendo agora.",
		Ex:      []string{"She is staring at me. = Ela está me encarando."},
	})
	if it.Mold == nil {
		t.Fatalf("expected non-nil Mold after normalization")
	}
	if it.Mold.ClassLabel != "Sistema Verbal" {
		t.Fatalf("mold classLabel = %q, want Sistema Verbal", it.Mold.ClassLabel)
	}
	if it.Mold.RuleShort == "" {
		t.Fatalf("expected RuleShort populated from Expl/Meaning")
	}
}
