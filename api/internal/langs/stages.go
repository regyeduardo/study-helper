package langs

import "strings"

// The 5 study stages of the Tutor model (Spec 013):
// 0 = Fundação (Callan-Hybrid active acquisition before practice; skippable, marks 'acquiring' -> >30m)
// 1 = Vocabulário (lexical classes: verb lemmas, nouns, adjectives, adverbs, pronouns, determiners, conjunctions)
// 2 = Gramática (verb system, syntax, prepositions/regency, sounds & spelling)
// 3 = Expressões (phrasal verbs, collocations, idioms, fixed expressions, polysemy, register & pragmatics)
// 4 = Contexto (pure text comprehension; never enters general review nor global catalog)
const (
	StageFoundation  = 0
	StageVocab       = 1
	StageGrammar     = 2
	StageExpressions = 3
	StageContext     = 4
)

// StageInfo describes one study stage for UI rendering.
type StageInfo struct {
	Stage int    `json:"stage"`
	Slug  string `json:"slug"`
	Label string `json:"label"`
	Total int    `json:"total"`
	Seen  int    `json:"seen"`
	Fixed int    `json:"fixed"`
	Due   int    `json:"due"`
}

// StageOf maps an item's (area, kind) deterministically to stages 1, 2, or 3 ($0 token cost).
func StageOf(area, kind string) int {
	a := strings.ToLower(strings.TrimSpace(area))
	k := strings.ToLower(strings.TrimSpace(kind))
	switch k {
	case "phrasal_verb", "collocation", "idiom", "fixed_expression", "sense", "function", "discourse":
		return StageExpressions
	case "structure", "contraction", "spoken_form", "sound", "stress", "linking", "spelling", "register":
		return StageGrammar
	case "word":
		return StageVocab
	}
	switch a {
	case "semantica", "pragmatica":
		return StageExpressions
	case "gramatica", "fonologia", "ortografia", "registro":
		return StageGrammar
	default:
		return StageVocab
	}
}

// StageSlug returns the URL/JSON slug for a stage number.
func StageSlug(stage int) string {
	switch stage {
	case StageFoundation:
		return "foundation"
	case StageVocab:
		return "vocab"
	case StageGrammar:
		return "grammar"
	case StageExpressions:
		return "expressions"
	case StageContext:
		return "context"
	default:
		return "vocab"
	}
}

// StageLabel returns the Brazilian Portuguese label for a stage number.
func StageLabel(stage int) string {
	switch stage {
	case StageFoundation:
		return "Fundação"
	case StageVocab:
		return "Vocabulário"
	case StageGrammar:
		return "Gramática"
	case StageExpressions:
		return "Expressões"
	case StageContext:
		return "Contexto"
	default:
		return "Vocabulário"
	}
}

// ParseStage parses either a numeric string ("0".."4") or slug ("foundation", "vocab", "grammar", "expressions", "context").
// Returns 0 when empty or unknown so callers filtering stages 1..3 treat 0 as "no stage filter".
func ParseStage(raw string) int {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "0", "foundation":
		return StageFoundation
	case "1", "vocab":
		return StageVocab
	case "2", "grammar":
		return StageGrammar
	case "3", "expressions":
		return StageExpressions
	case "4", "context":
		return StageContext
	default:
		return 0
	}
}

// CardStage resolves a card's stage (1..4) from its explicit stage, context markers, owner item, or covered items.
func CardStage(card Card, items map[string]Item, part string) int {
	if part == "context" || card.Stage == StageContext || strings.TrimSpace(card.DP) != "" || TextContextProblem(card) != "" {
		return StageContext
	}
	if card.Stage >= StageVocab && card.Stage <= StageExpressions {
		return card.Stage
	}
	best := 0
	for _, id := range card.Covers {
		if it, ok := items[id]; ok {
			st := it.Stage
			if st < StageVocab || st > StageExpressions {
				st = StageOf(it.Area, it.Kind)
			}
			if st > best {
				best = st
			}
		}
	}
	if best == 0 {
		return StageVocab
	}
	return best
}
