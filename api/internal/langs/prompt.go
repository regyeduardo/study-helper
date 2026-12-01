package langs

import (
	"fmt"
	"strings"
)

// SystemPrompt returns the static format/pedagogical rules suitable for provider prompt caching.
func SystemPrompt() string {
	return promptRules
}

// UserPrompt returns the dynamic per-piece content (the piece text, ready shared items, and the learner's known items).
func UserPrompt(languageName, code string, piece []string, known []BaseItem, ready []ReadyItem, n, of int) string {
	var b strings.Builder
	fmt.Fprintf(&b, `You write study material for a Brazilian who is learning a language (%s, code "%s") from a text they chose (a song, an article, a dialogue...).
This is piece %d of %d of the text. Teach EVERYTHING worth learning in this piece without omissions, organized naturally across:
- Stage 1 (Vocabulário): simple words and basic terms (kind="word").
- Stage 2 (Gramática e Estruturas): verb tenses, syntax, contractions, spoken forms, prepositions, phonology, stress, linking, spelling, register.
- Stage 3 (Expressões e Uso Natural): phrasal verbs, collocations, idioms, fixed expressions, polysemy/senses, pragmatic functions and discourse markers.
- Stage 4 (Contexto): pure comprehension of this text (Day & Park levels), in "context".

All explanations, meanings and Portuguese questions ("q", "meaning", "expl", "facets", "opts") are in Brazilian Portuguese.
ALWAYS include "qEn" (the same question written naturally in %s) and, when options are in Portuguese or target-language equivalents make sense, include "optsEn" (same 5 options in %s, same answer index "a") so the app can progressively challenge the learner in %s across reading, listening, writing and speaking!

THE PIECE:
%s

`, languageName, code, n, of, languageName, languageName, languageName, strings.Join(piece, "\n"))
	if len(ready) > 0 {
		b.WriteString("READY ITEMS (already written and shared; id | label | kind). When this piece uses one, put its id in \"reuse\" and do NOT write it in \"items\"; \"needs\" and \"covers\" may point to it:\n")
		for _, item := range ready {
			fmt.Fprintf(&b, "%s | %s | %s\n", item.ID, item.Label, item.Kind)
		}
		b.WriteString("\n")
	}
	if len(known) > 0 {
		b.WriteString("ITEMS THIS PERSON ALREADY HAS (id | label | kind). When this piece uses one, use THE SAME id (never a new id for the same thing) and put it in \"items\" with its test cards:\n")
		for _, item := range known {
			fmt.Fprintf(&b, "%s | %s | %s\n", item.ID, item.Label, item.Kind)
		}
		b.WriteString("\n")
	}
	return b.String()
}

// TermsPrompt builds a single compact batched prompt for standalone words/terms (Constitution Principle VI: 1 AI call for N terms).
func TermsPrompt(languageName, code string, terms []string, known []BaseItem) string {
	var b strings.Builder
	fmt.Fprintf(&b, `You write standalone study items for a Brazilian learning %s (code "%s").
The learner added the following words, phrases, phrasal verbs, collocations or grammar structures (one per line).
Create ONE item in "items" for EACH term listed below — classify each accurately with "area" and "kind" (Stage 1 = word; Stage 2 = structure/contraction/spoken_form/sound/stress/linking/spelling/register; Stage 3 = phrasal_verb/collocation/idiom/fixed_expression/sense/function/discourse).
Each item MUST have 2 or 3 test cards exercising DIFFERENT senses (mix of reading/writing, listening, and speaking with type="speak").
ALWAYS include "qEn" (in %s) and "optsEn" when appropriate. Keep "practice": [] and "context": [].

TERMS TO CREATE:
%s

`, languageName, code, languageName, strings.Join(terms, "\n"))
	if len(known) > 0 {
		b.WriteString("EXISTING ITEM IDS (reuse id if identical, or reference in \"needs\"):\n")
		for _, item := range known {
			fmt.Fprintf(&b, "%s | %s | %s\n", item.ID, item.Label, item.Kind)
		}
		b.WriteString("\n")
	}
	return b.String()
}

// Prompt is what the AI gets for one piece of a text (prototipo/SCHEMA.md, v2): the piece, the items the language already has (to reuse
// their ids) and the rules of the format. Everything the person answers is closed: the app grades it by itself, no AI judges.
func Prompt(languageName, code string, piece []string, known []BaseItem, ready []ReadyItem, n, of int) string {
	return UserPrompt(languageName, code, piece, known, ready, n, of) + SystemPrompt()
}

const promptRules = `ANSWER with ONE JSON object only (no text around it), with these keys:
{
  "equivalences": [["won't", "will not"], ["gonna", "going to"]],   // forms that say the same thing, lower case: only the ones this piece uses or that confuse
  "reuse": ["give_up"],              // ids of READY ITEMS this piece uses (not written again)
  "items": {
    "<id>": {                        // id: lower case letters, digits and _ ("give_up", "mind_v"); the same thing in another text has the same id
      "area": "lexico",              // lexico | gramatica | semantica | fonologia | ortografia | registro | pragmatica
      "kind": "phrasal_verb",        // word | fixed_expression | phrasal_verb | idiom | collocation | structure | contraction | spoken_form | sense | sound | stress | linking | spelling | register | function | discourse
      "label": "give up",            // how it shows in the card
      "say": "give up",              // optional: what the voice says, when different from label
      "meaning": "desistir",         // in Portuguese
      "word": "give", "pattern": "give up + -ing", "core": "...",   // REQUIRED when kind is "sense": the mother word, the pattern that identifies the sense, the central sense that links the others
      "expl": "...",                 // concise explanation in Portuguese
      "ex": ["Don't give up! = Não desista!"],
      "needs": ["give", "up"],       // ids it needs to be known before (no cycles)
      "facets": {"spoken": "...", "written": "...", "parts": "...", "meaning": "...", "senses": "...", "associations": "...", "grammar": "...", "collocations": "...", "use": "..."},  // only the ones that matter
      "test": [ 2 or 3 closed cards of DIFFERENT senses (mix read/write, listen, and speak). They are shared with ALL learners: use clear generic example sentences, NEVER a unique sentence from the piece ]
    }
  },
  "practice": [ closed cards applying the piece's sentences across ALL senses (read, listen, write/order/dictation_gap, speak); each one is self-contained without needing to remember the text ],
  "context":  [ closed comprehension cards about the piece (Day & Park), each with "dp": literal | reorganizacao | inferencia | previsao | avaliacao; vary senses (mc, tf, listen_mc, gap, speak) ]
}

CARD: common fields "id" (unique in the whole answer), "type", "skill" (read | listen | speak), "q" (question in Portuguese), "qEn" (same question in the studied language), "covers" (item ids the card trains), "needs" (item ids needed to understand the question in the studied language), "expl" (shown after answering).
type          fields                                                      skill
mc            opts (exactly 5), a (index of the right one), optsEn?       read
tf            a (true/false); q is the statement                          read
gap           text with exactly one ___, opts (exactly 5), a, optsEn?     read
order         tokens (the pieces, shuffled), answer (the sentence)        read
match         pairs [[left, right], ...] (2 or more)                      read
odd           opts (exactly 5), a (index of the odd one), optsEn?         read
listen_mc     say (the sentence the voice says), opts (exactly 5), a, optsEn? listen
minimal_pair  pair [x, y] (two different words; the app says one)         listen
same_diff     say [x, y], a ("same" or "diff")                            listen
find_diff     text (shown), say (the audio, with ONE word changed), a (index of that word in text, counting words split by spaces)   listen
stress        word, syllables (they make the word together), a (index of the strong syllable)   listen
dictation     say (the sentence to write)                                 listen
dictation_gap say, text (say with ___ for each blank), answers (one list of accepted answers per blank; the blanks filled must give say)   listen
speak         mode (repeat | read | shadow | answer | translate), say?, target, accept []   speak

BALANCED MULTIMODAL MIX (ALL 4 SENSES — NO REPETITIVE BLOAT):
- Do NOT generate a dictation for every line of the piece. Pick only the most useful sentences!
- Across each piece's "practice", include a balanced mix:
  * Reading & writing: mc, gap, order, match, odd, tf.
  * Listening: listen_mc, dictation_gap, find_diff, plus minimal_pair/same_diff/stress only when genuinely tricky for Brazilians, and at most 2 concise dictation cards per piece.
  * Speaking: include 2 to 4 "speak" cards (modes: repeat, read, shadow, translate or answer) with short natural sentences (under 10 seconds to say).
- Include at least 1 "speak" card in item "test" cards where pronunciation/fluency matters (phrasal verbs, contractions, linking, tricky words).
- In "context", include 3 to 6 comprehension cards covering Day & Park levels, mixing read, listen_mc and speak/answer where natural.

RULES:
- Cover EVERYTHING worth learning in the piece (Stage 1 vocabulary, Stage 2 grammar/structures/phonology/register, Stage 3 phrasal verbs/collocations/idioms/senses/pragmatics) without skipping important terms.
- In "gap" and "dictation_gap" the sentence with the blank goes in "text" with exactly "___" for each blank; "q" only asks ("Complete:").
- Every choice card (mc, gap, listen_mc, odd) has exactly 5 options, with HARD distractors: same class and same field of meaning, near synonyms that do not fit that context, false cognates, look-alike forms (want/won't, used to/get used to, quit/quite/quiet), typical mistakes of Brazilians and, in translations, almost-right translations that change the meaning. Never an absurd option. Vary the right index "a".
- Options never bring two equivalent forms ("won't" and "will not"), unless the form itself is the subject: then the question says which form it wants and the card has "formIsTopic": true.
- Teach the language, never analyse the text as a work: never ask about rhyme, verse, chorus, stanza, meter, the author's intention, literary figures or the structure of the song or poem.
- In "practice", never a question that needs remembering the text.
- Every item has 2 or 3 test cards of different senses, and every item is covered by some card.
- Listening and speaking cards say real sentences of the studied language, never Portuguese.
- No card asks a free open-ended answer judged by an AI: everything is closed or compared deterministically with the expected sentence.
`
