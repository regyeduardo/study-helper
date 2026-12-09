package langs

import "strings"

// Rich 2-level taxonomy axes replacing the vague generic "Léxico" label (Spec 013 / FR-004).
// Anchored in the English Grammar Profile (EGP / CEFR) and universal parts of speech.
const (
	// Stage 1 — Vocabulário (atomic lexical items by grammatical class)
	AxisVerb        = "verbo"
	AxisNoun        = "substantivo"
	AxisAdjective   = "adjetivo"
	AxisAdverb      = "adverbio"
	AxisPronoun     = "pronome"
	AxisDeterminer  = "determinante"
	AxisConjunction = "conjuncao"

	// Stage 2 — Gramática e Estruturas (verb system, syntax, regency, sounds/spelling)
	AxisVerbSystem         = "sistema_verbal"
	AxisSyntax             = "sintaxe"
	AxisPrepositionRegency = "preposicao_regencia"
	AxisSoundsSpelling     = "sons_escrita"

	// Stage 3 — Expressões e Uso Natural
	AxisPhrasalVerb        = "phrasal_verb"
	AxisCollocation        = "collocation"
	AxisFixedExpression    = "expressao_fixa"
	AxisPolysemy           = "polissemia"
	AxisRegisterPragmatics = "registro_pragmatica"
)

// Honest structure mastery statuses (Spec 013 / FR-002, FR-007).
const (
	StatusUnseen    = "unseen"
	StatusAcquiring = "acquiring"
	StatusPartial   = "partial"
	StatusMastered  = "mastered"
	StatusRegressed = "regressed"
)

var axisLabels = map[string]string{
	AxisVerb:               "Verbo",
	AxisNoun:               "Substantivo",
	AxisAdjective:          "Adjetivo",
	AxisAdverb:             "Advérbio",
	AxisPronoun:            "Pronome",
	AxisDeterminer:         "Determinante",
	AxisConjunction:        "Conjunção",
	AxisVerbSystem:         "Sistema Verbal",
	AxisSyntax:             "Sintaxe",
	AxisPrepositionRegency: "Preposição e Regência",
	AxisSoundsSpelling:     "Sons e Escrita",
	AxisPhrasalVerb:        "Phrasal Verb",
	AxisCollocation:        "Collocation",
	AxisFixedExpression:    "Expressão Fixa",
	AxisPolysemy:           "Polissemia",
	AxisRegisterPragmatics: "Registro e Pragmática",
}

var axisDefaultSub = map[string]string{
	AxisVerb:               "Verbo",
	AxisNoun:               "Substantivo",
	AxisAdjective:          "Adjetivo",
	AxisAdverb:             "Advérbio",
	AxisPronoun:            "Pronome",
	AxisDeterminer:         "Artigo e determinante",
	AxisConjunction:        "Conjunção e conectivo",
	AxisVerbSystem:         "Tempo e aspecto verbal",
	AxisSyntax:             "Construção de frase",
	AxisPrepositionRegency: "Preposição e regência",
	AxisSoundsSpelling:     "Pronúncia e escrita",
	AxisPhrasalVerb:        "Phrasal verb",
	AxisCollocation:        "Combinação natural",
	AxisFixedExpression:    "Expressão idiomática",
	AxisPolysemy:           "Sentido em uso",
	AxisRegisterPragmatics: "Registro e uso social",
}

// AxisLabel returns the Portuguese display label for a taxonomy axis (never generic "Léxico").
func AxisLabel(axis string) string {
	if label, ok := axisLabels[strings.ToLower(strings.TrimSpace(axis))]; ok {
		return label
	}
	return "Vocabulário"
}

// StageForAxis deterministically routes a 2-level taxonomy axis to stages 1, 2, or 3 ($0 tokens).
func StageForAxis(axis string) int {
	switch strings.ToLower(strings.TrimSpace(axis)) {
	case AxisVerbSystem, AxisSyntax, AxisPrepositionRegency, AxisSoundsSpelling:
		return StageGrammar
	case AxisPhrasalVerb, AxisCollocation, AxisFixedExpression, AxisPolysemy, AxisRegisterPragmatics:
		return StageExpressions
	case AxisVerb, AxisNoun, AxisAdjective, AxisAdverb, AxisPronoun, AxisDeterminer, AxisConjunction:
		return StageVocab
	default:
		return 0
	}
}

// NormalizeAxis maps raw or legacy axis/area/kind values to one of the canonical taxonomy axes.
func NormalizeAxis(rawAxis, area, kind, label string, mold *ItemMold) string {
	a := strings.ToLower(strings.TrimSpace(rawAxis))
	if _, ok := axisLabels[a]; ok {
		return a
	}
	// Accept common English/Portuguese synonyms emitted by models.
	switch a {
	case "verb", "verbs", "verbo_lema":
		return AxisVerb
	case "noun", "nouns":
		return AxisNoun
	case "adjective", "adjectives":
		return AxisAdjective
	case "adverb", "adverbs":
		return AxisAdverb
	case "pronoun", "pronouns":
		return AxisPronoun
	case "determiner", "determiners", "article", "articles":
		return AxisDeterminer
	case "conjunction", "conjunctions", "connector":
		return AxisConjunction
	case "verb_system", "tense", "verb_tense", "modality", "aspect", "tempos_verbais":
		return AxisVerbSystem
	case "syntax", "clause", "clauses", "questions", "negation", "passive", "contraction":
		return AxisSyntax
	case "preposition", "prepositions", "regency", "regencia", "preposicao":
		return AxisPrepositionRegency
	case "phonology", "spelling", "pronunciation", "sounds", "ortografia", "fonologia":
		return AxisSoundsSpelling
	case "phrasal", "phrasal_verbs":
		return AxisPhrasalVerb
	case "collocations":
		return AxisCollocation
	case "idiom", "fixed_expression", "expression":
		return AxisFixedExpression
	case "sense", "polysemy", "meaning":
		return AxisPolysemy
	case "register", "pragmatics", "discourse", "registro", "pragmatica":
		return AxisRegisterPragmatics
	}

	k := strings.ToLower(strings.TrimSpace(kind))
	ar := strings.ToLower(strings.TrimSpace(area))

	// Check explicit structural cues first (preventing regency/register/tense leakage into Stage 1).
	if mold != nil && mold.Matrix != nil && (mold.Matrix.Affirmative != "" || mold.Matrix.Negative != "" || mold.Matrix.Question != "") {
		return AxisVerbSystem
	}
	if mold != nil && strings.TrimSpace(mold.Regency) != "" && strings.Contains(strings.TrimSpace(label), " ") {
		return AxisPrepositionRegency
	}
	switch k {
	case "phrasal_verb":
		return AxisPhrasalVerb
	case "collocation":
		return AxisCollocation
	case "idiom", "fixed_expression":
		return AxisFixedExpression
	case "sense":
		return AxisPolysemy
	case "register", "function", "discourse":
		return AxisRegisterPragmatics
	case "sound", "stress", "linking", "spelling":
		return AxisSoundsSpelling
	case "contraction", "spoken_form":
		return AxisSyntax
	case "structure":
		if strings.Contains(strings.ToLower(label), "present") || strings.Contains(strings.ToLower(label), "past") ||
			strings.Contains(strings.ToLower(label), "future") || strings.Contains(strings.ToLower(label), "perfect") ||
			strings.Contains(strings.ToLower(label), "continuous") || strings.Contains(strings.ToLower(label), "modal") ||
			strings.Contains(strings.ToLower(label), "passive") || strings.Contains(strings.ToLower(label), "conditional") ||
			strings.Contains(strings.ToLower(label), "gerund") || strings.Contains(strings.ToLower(label), "infinitive") ||
			strings.Contains(strings.ToLower(label), "subjunctive") || strings.Contains(strings.ToLower(label), "pretérito") ||
			strings.Contains(strings.ToLower(label), "imperfeito") || strings.Contains(strings.ToLower(label), "futuro") {
			return AxisVerbSystem
		}
		return AxisSyntax
	}

	switch ar {
	case "registro", "pragmatica":
		return AxisRegisterPragmatics
	case "semantica":
		return AxisPolysemy
	case "fonologia", "ortografia":
		return AxisSoundsSpelling
	case "gramatica":
		return AxisSyntax
	}

	if mold != nil && mold.Paradigm != nil && mold.Paradigm.Base != "" {
		return AxisVerb
	}
	// Infer simple lexical POS from Portuguese meaning or label hints when model omits axis.
	lowLabel := strings.ToLower(strings.TrimSpace(label))
	if strings.HasSuffix(lowLabel, "ly") && !strings.Contains(lowLabel, " ") {
		return AxisAdverb
	}
	if strings.HasPrefix(lowLabel, "to ") {
		return AxisVerb
	}
	return AxisNoun
}

// NormalizeSubcategory ensures every item has a concrete Portuguese subcategory (never empty or "Léxico").
func NormalizeSubcategory(axis, rawSub, kind string) string {
	sub := strings.TrimSpace(rawSub)
	if sub != "" && !strings.EqualFold(sub, "léxico") && !strings.EqualFold(sub, "lexico") {
		return sub
	}
	switch strings.ToLower(strings.TrimSpace(kind)) {
	case "spelling":
		return "Ortografia e pares confundíveis"
	case "sound", "stress", "linking":
		return "Pronúncia e prosódia"
	case "contraction", "spoken_form":
		return "Contração e forma falada"
	case "idiom":
		return "Expressão idiomática"
	case "fixed_expression":
		return "Expressão fixa"
	case "discourse":
		return "Marcador discursivo"
	case "function":
		return "Função comunicativa"
	}
	if d, ok := axisDefaultSub[axis]; ok {
		return d
	}
	return "Estrutura"
}

// NormalizeItemTaxonomy canonicalizes axis, subcategory, stage, and synthesizes default Mold fields.
func NormalizeItemTaxonomy(it Item) Item {
	it.Axis = NormalizeAxis(it.Axis, it.Area, it.Kind, it.Label, it.Mold)
	it.Subcategory = NormalizeSubcategory(it.Axis, it.Subcategory, it.Kind)
	if st := StageForAxis(it.Axis); st > 0 {
		it.Stage = st
	} else {
		it.Stage = StageOf(it.Area, it.Kind)
	}
	it.Mold = EnsureItemMold(it)
	return it
}

func paradigmMatchesVerbLabel(base, label string) bool {
	b := Clean(base)
	l := Clean(label)
	if b == "" || l == "" {
		return true
	}
	for _, tok := range strings.Fields(l) {
		if tok == b || strings.HasPrefix(tok, b) || strings.HasPrefix(b, tok) {
			return true
		}
	}
	return strings.Contains(l, b)
}

// EnsureItemMold guarantees every item carries a class-appropriate ItemMold for Stage 0 and LearnCard,
// stripping any intruding VerbParadigm from non-verb structures (e.g. "work" paradigm inside "used to + base verb").
func EnsureItemMold(it Item) *ItemMold {
	m := &ItemMold{}
	if it.Mold != nil {
		copied := *it.Mold
		m = &copied
	}
	if it.Axis != AxisVerb || (m.Paradigm != nil && !paradigmMatchesVerbLabel(m.Paradigm.Base, it.Label)) {
		m.Paradigm = nil
	}
	if m.ClassLabel == "" {
		m.ClassLabel = AxisLabel(it.Axis)
	}
	if m.Subcategory == "" {
		m.Subcategory = it.Subcategory
	}
	if m.RuleShort == "" {
		if strings.TrimSpace(it.Expl) != "" {
			m.RuleShort = strings.TrimSpace(it.Expl)
		} else if strings.TrimSpace(it.Meaning) != "" {
			m.RuleShort = strings.TrimSpace(it.Meaning)
		}
	}
	return m
}

// TaxonomyKicker formats the rich 2-level label shown in the UI (e.g. "Sistema Verbal · Present Continuous").
func TaxonomyKicker(axis, subcategory string) string {
	main := AxisLabel(axis)
	sub := strings.TrimSpace(subcategory)
	if sub == "" || strings.EqualFold(sub, main) {
		return main
	}
	return main + " · " + sub
}
