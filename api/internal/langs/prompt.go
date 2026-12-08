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
This is piece %d of %d of the text. Teach EVERYTHING worth learning in this piece without omissions, organized strictly across 4 stages:
- Stage 1 (Vocabulário): simple words and basic terms (kind="word") — language structures ONLY.
- Stage 2 (Gramática e Estruturas): verb tenses, syntax, contractions, spoken forms, prepositions, phonology, stress, linking, spelling, register — language structures ONLY.
- Stage 3 (Expressões e Uso Natural): phrasal verbs, collocations, idioms, fixed expressions, polysemy/senses, pragmatic functions and discourse markers — language structures ONLY.
- Stage 4 (Contexto): the ONLY stage about the content, story, events, characters or comprehension of this text (Day & Park levels), placed exclusively in "context".

CRITICAL ISOLATION RULE (STAGES 1–3 vs STAGE 4):
- ALL cards in "items.*.test" and "practice" belong to Stages 1–3 (Vocabulário, Gramática, Expressões). They MUST teach ONLY the language structures presented by the piece, using clear, natural, generic standalone sentences of %s.
- NEVER use the plot, story, events, facts, characters, singer, author, narrator or specific content of THE PIECE as fixed context in "items.*.test" or "practice" (e.g., NEVER ask "O que a cantora diz sobre as fotos?", "No texto...", "Na música...", "Segundo o autor..."). Those belong EXCLUSIVELY in "context" (Stage 4)!
- NEVER put "dp" on any card in "items.*.test" or "practice".

STRICT TARGET LANGUAGE LOCK:
- The studied language is %s (code "%s"). Every target-language field ("label", "say", "text", "answer", "tokens", "target", "accept", "word", "pair", "qEn", "optsEn", and the target side of "ex"/"match") MUST be strictly in %s — NEVER in English (unless %s IS English) and NEVER in Portuguese.
- Note: "qEn" and "optsEn" are legacy JSON key names that ALWAYS mean the studied language (%s), NOT English!
- All explanations, meanings and Portuguese questions ("q", "meaning", "expl", "facets", "opts" when translating to PT) are in Brazilian Portuguese.
- ALWAYS include "qEn" (the same question written naturally in %s). Include "optsEn" (same 5 options in %s, same answer index "a") ONLY when the target-language options are real definitions/paraphrases or distinct expressions — NEVER translate Portuguese meaning options back into the exact word/phrase asked in "qEn" (e.g. NEVER "What does 'both of us' mean?" with answer "both of us"!). For meaning questions, write paraphrases in "optsEn" without repeating the asked term (e.g. "the two of us together"), OR omit "optsEn".

THE PIECE:
%s

`, languageName, code, n, of, languageName, languageName, code, languageName, languageName, languageName, languageName, languageName, strings.Join(piece, "\n"))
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

// TermsPrompt builds a single compact batched prompt for standalone words, expressions OR specific grammar topics
// (Spec 013 FR-010 + Constitution Principle VI: 1 AI call for N terms/topics).
func TermsPrompt(languageName, code string, terms []string, known []BaseItem) string {
	var b strings.Builder
	fmt.Fprintf(&b, `You are an expert language tutor creating reusable study material for a Brazilian learning %s (code "%s").
The learner requested the following specific words, expressions, OR grammar topics (one per line, e.g. "Present Perfect vs Past Simple", "accuse someone of", "fuss"):
Create ONE rich item in "items" for EACH requested entry — classified with the exact 2-level taxonomy ("axis" + "subcategory"), class-specific "mold" (verbs: full paradigm + regency; verb tenses: affirmative/negative/question matrix + SCOBA decisionMap "useWhen" & "contrastWith"; nouns/adjectives/adverbs/prepositions/pronouns: morphology/position/trapPtBr), 2–3 Callan-Hybrid "foundationDrills" (repeat/answer/contrast full-sentence drills), translated examples ("Target. = Português."), and 1–2 surgical test cards (listening/contrast/speak).
Also include 1–2 "challenges" (Real Context Challenges: everyday communicative scenarios in %s provoking these target structures WITHOUT telling the learner which grammar rule to use).
STRICT LANGUAGE LOCK: All target-language fields ("label", "say", "text", "answer", "tokens", "target", "qEn", "optsEn", "promptText", "sampleAnswer") MUST be strictly in %s — NEVER English unless %s IS English.
Keep "practice": [] and "context": [].

SPECIFIC TERMS OR TOPICS TO CREATE:
%s

`, languageName, code, languageName, languageName, languageName, strings.Join(terms, "\n"))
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
      "area": "gramatica",           // legacy compatibility: lexico | gramatica | semantica | fonologia | ortografia | registro | pragmatica
      "kind": "structure",           // word | fixed_expression | phrasal_verb | idiom | collocation | structure | contraction | spoken_form | sense | sound | stress | linking | spelling | register | function | discourse
      "axis": "sistema_verbal",      // REQUIRED 2-level taxonomy (NEVER generic "lexico"): Stage 1 = verbo | substantivo | adjetivo | adverbio | pronome | determinante | conjuncao; Stage 2 = sistema_verbal | sintaxe | preposicao_regencia | sons_escrita; Stage 3 = phrasal_verb | collocation | expressao_fixa | polissemia | registro_pragmatica
      "subcategory": "Present Continuous", // REQUIRED specific Brazilian Portuguese subcategory (e.g. "Verbo irregular", "Present Continuous", "Regência verbal", "Advérbio de frequência", "Vocativo informal")
      "label": "be + -ing (Present Continuous)", // how it shows in Stage 0 and cards
      "say": "She is staring at the window.",    // optional: what the voice says, when different from label
      "meaning": "ação em andamento agora",      // in Portuguese
      "word": "give", "pattern": "give up + -ing", "core": "...",   // REQUIRED when kind is "sense"
      "expl": "...",                 // concise, crystal-clear explanation in Portuguese (15-second micro-rule)
      "ex": ["I'm waiting for the bus. = Estou esperando o ônibus.", "She isn't working today. = Ela não está trabalhando hoje."], // ALWAYS everyday sentences with Portuguese translation ("Target. = Português.")
      "needs": ["verb_to_be"],       // ids it needs to be known before (no cycles)
      "mold": {                      // REQUIRED class-specific pedagogical blueprint:
        "ruleShort": "Usa am/is/are + verbo-ing para o que acontece agora ou temporariamente.",
        "paradigm": {"base": "lose", "past": "lost", "participle": "lost", "ing": "losing", "thirdPerson": "loses"}, // REQUIRED for verbs!
        "matrix": {"affirmative": "She is working.", "negative": "She isn't working.", "question": "Is she working?"}, // REQUIRED for verb tenses/aspects & syntax!
        "decisionMap": {"useWhen": "Ação acontecendo agora ou fase temporária.", "contrastWith": [{"other": "Present Simple (She works)", "difference": "Present Simple indica rotina/hábito; Present Continuous indica agora/temporário."}]}, // REQUIRED for tenses, prepositions, modals & tricky contrasts!
        "regency": "accuse + pessoa + of + verbo-ing", // REQUIRED when verb/adjective demands a preposition
        "morphology": "Contável/incontável, plural irregular, comparativo, etc.",
        "trapPtBr": "Erro típico de brasileiros neste item."
      },
      "foundationDrills": [          // 2 or 3 Callan-Hybrid guided full-sentence drills for Stage 0 (Fundação):
        {"kind": "repeat", "promptPt": "Ouça e repita em frase completa:", "target": "She is waiting outside.", "tokens": ["She", "is", "waiting", "outside."]},
        {"kind": "answer", "promptPt": "Responda na negativa em frase completa:", "promptTarget": "Is she sleeping right now?", "cue": "No, she isn't ...", "target": "No, she isn't sleeping right now.", "accept": ["No, she is not sleeping right now."], "tokens": ["No,", "she", "isn't", "sleeping", "right", "now."]},
        {"kind": "contrast", "promptPt": "Monte contrastando rotina vs agora (Todo dia ele corre, mas agora está descansando):", "target": "Every day he runs, but right now he is resting.", "tokens": ["Every", "day", "he", "runs,", "but", "right", "now", "he", "is", "resting."]}
      ],
      "facets": {"spoken": "...", "written": "...", "parts": "...", "meaning": "...", "senses": "...", "associations": "...", "grammar": "...", "collocations": "...", "use": "..."},
      "test": [ 1 or 2 SURGICAL closed cards ONLY (prefer listen_mc, dictation_gap, find_diff, minimal_pair, stress, speak, or high-value situational contrast — cut obvious translation mc/tf bloat!). Every gap MUST carry an explicit Portuguese meaning clue in "q". NEVER introduce untaught external words as surprise distractors (e.g. never test "lose" using untaught "loose"). ]
    }
  },
  "practice": [ 2 to 5 SURGICAL closed cards across listening/dictation/minimal_pair/stress/situational contrast using everyday standalone sentences — NO repetitive bloat, NO text plot, NO "dp" ],
  "challenges": [ 1 to 3 Real Context Challenges (everyday communicative scenarios OUTSIDE the song/text plot, each provoking 3 to 5 target item ids naturally WITHOUT telling the learner which grammar rule/tense to use):
    {
      "variantGroup": "v1",
      "stage": 2,
      "cefr": "A2",
      "situationPt": "Um amigo mandou áudio perguntando por que o casal não se fala hoje. Explique que nenhum dos dois está ouvindo o outro agora porque ela o acusou de mentir.",
      "promptText": "Hey, why aren't Mark and Sarah talking to each other today?",
      "promptAudio": "Hey, why aren't Mark and Sarah talking to each other today?",
      "targetItemIds": ["present_continuous", "accuse_of", "neither"],
      "expectedConcepts": ["Present Continuous para agora", "accuse + pessoa + of + -ing", "neither of + verbo singular"],
      "sampleAnswer": "Neither of them is listening right now because she accused him of lying."
    }
  ],
  "context":  [ the ONLY place for comprehension cards about the piece's content/story (Day & Park), each with "dp": literal | reorganizacao | inferencia | previsao | avaliacao; vary senses ]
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
- In "gap" and "dictation_gap", the sentence with the blank goes ONLY in "text" with exactly "___" for each blank — NEVER repeat the blanked sentence inside "q" or "qEn".
- UNIQUE ANSWER RULE FOR "gap" (CRITICAL): Every "gap" card MUST have ONLY ONE grammatically AND semantically valid option among the 5 choices. NEVER write a bare "q": "Complete:" with a vague sentence where multiple options fit (e.g. NEVER text: "___ is talking." with Everybody / Nobody / Somebody — 3 options would all be right!). ALWAYS either: (a) state the intended Portuguese meaning/constraint in "q" (e.g. q: "Complete \"Ninguém está falando\":", qEn: "Complete to mean zero people are talking:") OR (b) write a self-contained sentence in "text" whose own semantic context forces ONLY ONE option (e.g. text: "The room is completely silent — ___ is talking."). For "dictation_gap", "q" asks "Ouça e complete:".
- NO TAUTOLOGICAL OPTIONS: In "mc" cards, NEVER let the right option in "optsEn" (or "opts") repeat verbatim the word or phrase whose meaning is being asked in "qEn" (or "q") — e.g. NEVER ask "What does 'both of us' mean?" with "both of us" as an option. Use genuine target-language paraphrases/definitions in "optsEn", or omit "optsEn".
- Every choice card (mc, gap, listen_mc, odd) has exactly 5 options, with HARD distractors: same class and same field of meaning, near synonyms that do not fit that context, false cognates, look-alike forms (want/won't, used to/get used to, quit/quite/quiet), typical mistakes of Brazilians and, in translations, almost-right translations that change the meaning. Never an absurd option. Vary the right index "a".
- Options never bring two equivalent forms ("won't" and "will not"), unless the form itself is the subject: then the question says which form it wants and the card has "formIsTopic": true.
- Teach the language, never analyse the text as a work: never ask about rhyme, verse, chorus, stanza, meter, the author's intention, literary figures or the structure of the song or poem.
- STRICT STAGE ISOLATION: In "items.*.test" and "practice" (Stages 1–3: Vocabulário, Gramática, Expressões), NEVER ask about the content, events, plot, singer, author, narrator or characters of the piece (e.g. NEVER "O que a cantora diz sobre as fotos?", "No texto...", "Na música...", "Segundo o autor...") and NEVER set "dp". Stages 1–3 teach ONLY the language structures via generic, self-contained sentences. Every read-only "mc"/"tf" card in Stages 1–3 MUST present or directly test a word, phrase or structure of the studied language. Text comprehension goes EXCLUSIVELY in "context" (Stage 4).
- Every item has 2 or 3 test cards of different senses, and every item is covered by some card.
- Listening and speaking cards say real sentences of the studied language (matching the piece's language, NEVER English when studying another language like Spanish, and NEVER Portuguese).
- No card asks a free open-ended answer judged by an AI: everything is closed or compared deterministically with the expected sentence.
`
