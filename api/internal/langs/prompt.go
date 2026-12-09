package langs

import (
	"fmt"
	"strings"
)

// SystemPrompt returns the static Schema v2 fluency rules suitable for provider prompt caching.
func SystemPrompt() string {
	return promptRules
}

// UserPrompt returns the dynamic per-piece content (the piece text, ready shared items, and the learner's known items).
func UserPrompt(languageName, code string, piece []string, known []BaseItem, ready []ReadyItem, n, of int) string {
	var b strings.Builder
	fmt.Fprintf(&b, `You write fluency-oriented study material for a Brazilian learning %s (code "%s") from a text they chose.
This is piece %d of %d of the text. Extract and teach every high-value linguistic element in this piece without omissions:
- Stage 1 (Vocabulário): core verbs, nouns, adjectives, adverbs, pronouns, determiners, conjunctions.
- Stage 2 (Gramática e Estruturas): verb tenses/aspects, syntax, contractions, prepositions/regency, connected-speech reductions, critical sounds & stress.
- Stage 3 (Expressões e Uso Natural): phrasal verbs, collocations, idioms, fixed expressions, polysemy/senses, register and pragmatic functions.

RADICAL FLUENCY RULE — ZERO MULTIPLE CHOICE OR WORD CHIPS:
- NEVER generate "mc", "tf", "order", "match", "odd", "gap", or "listen_mc" cards anywhere in "items.*.test" or "practice"!
- Every item teaches concretely BEFORE evaluation via a crystal-clear "mold" + 3 to 4 Callan 2-Gear "foundationDrills" (using distinct everyday sentences so every spaced return uses a fresh sentence!) + 1 or 2 connected-speech "dictation", "minimal_pair", or "speak" items in "test".
- NEVER put the target answer or target sentence inside "q" or "qEn" (ZERO answer spoilers!).
- NEVER reference the plot, characters, singer, author, or specific story of the piece in "items" or "practice" — use standalone everyday sentences of %s.

STRICT TARGET LANGUAGE LOCK:
- Every target-language field ("label", "say", "target", "accept", "promptTarget", "starterCue", "word", "pair", "promptText", "sampleAnswer", and the target side of "ex") MUST be strictly in %s (code "%s") — NEVER English unless %s IS English, and NEVER Portuguese.
- Explanations, meanings, traps, and direction cues ("q", "meaning", "expl", "directionPt", "ruleShort", "trapPtBr", "situationPt") MUST be in clear Brazilian Portuguese.

THE PIECE:
%s

`, languageName, code, n, of, languageName, languageName, code, languageName, strings.Join(piece, "\n"))
	if len(ready) > 0 {
		b.WriteString("READY ITEMS (already written and shared; id | label | kind). When this piece uses one, put its id in \"reuse\" and do NOT write it in \"items\"; \"needs\" and \"covers\" may point to it:\n")
		for _, item := range ready {
			fmt.Fprintf(&b, "%s | %s | %s\n", item.ID, item.Label, item.Kind)
		}
		b.WriteString("\n")
	}
	if len(known) > 0 {
		b.WriteString("ITEMS THIS PERSON ALREADY HAS (id | label | kind). When this piece uses one, use THE SAME id and put it in \"items\":\n")
		for _, item := range known {
			fmt.Fprintf(&b, "%s | %s | %s\n", item.ID, item.Label, item.Kind)
		}
		b.WriteString("\n")
	}
	return b.String()
}

// TermsPrompt builds a single compact batched prompt for standalone words, expressions OR specific grammar topics (Schema v2, zero MC).
func TermsPrompt(languageName, code string, terms []string, known []BaseItem) string {
	var b strings.Builder
	fmt.Fprintf(&b, `You are an expert language tutor creating reusable fluency material for a Brazilian learning %s (code "%s").
Create ONE rich Schema v2 item in "items" for EACH requested word, expression, or grammar topic below:
- Exact 2-level taxonomy ("axis" + "subcategory").
- Concrete teaching "mold" (verbs: full paradigm + regency; verb tenses/syntax: affirmative/negative/question matrix + decisionMap with "useWhen" & "contrastWith"; prepositions/lexicon: morphology/position/trapPtBr).
- 3 to 4 Callan 2-Gear "foundationDrills" (1–2 with "gear": 1 and "starterCue" for guided first production; 2–3 with "gear": 2, "kind": "answer", "directionPt", "starterCue", "promptTarget", and distinct "target" sentences for spaced ear-only returns).
- 1 connected-speech "dictation" (or "minimal_pair" if phonetically tricky for Brazilians) in "test" — ZERO "mc", "tf", "order", "match", "odd", "gap", or "listen_mc"!
- NEVER leak the answer sentence inside "q" or "qEn".
- Include 1–2 "challenges" (everyday communicative scenarios provoking these structures without naming grammar rules).
- Keep "practice": [] and "context": [].

SPECIFIC TERMS OR TOPICS TO CREATE:
%s

`, languageName, code, strings.Join(terms, "\n"))
	if len(known) > 0 {
		b.WriteString("EXISTING ITEM IDS (reuse id if identical, or reference in \"needs\"):\n")
		for _, item := range known {
			fmt.Fprintf(&b, "%s | %s | %s\n", item.ID, item.Label, item.Kind)
		}
		b.WriteString("\n")
	}
	return b.String()
}

// ProactiveNodePrompt builds a lean micro-batch prompt (2 core structures) for an unlocked Canonical A1->C2 Roadmap node (FR-005).
func ProactiveNodePrompt(languageName, code string, node RoadmapNode, known []BaseItem) string {
	var b strings.Builder
	fmt.Fprintf(&b, `PROACTIVE_ROADMAP_NODE
You are an autonomous language tutor advancing a Brazilian learner along the %s (%s) CEFR Roadmap toward real fluency.
Generate a lean, high-impact micro-batch of 2 essential structures for this unlocked Roadmap competency:
- Node ID: %s
- CEFR Level: %s
- Competency: %s — %s

REQUIREMENTS:
1. Set "roadmapNodeId": %q on each item in "items", ordered by prerequisite ("needs") so foundational concept comes first.
2. Provide a concrete, crystal-clear Micro-Lesson ("expl", "ex" with "Target. = Português.", and rich "mold" with ruleShort, paradigm/matrix, decisionMap contrasts, and Brazilian Portuguese trapPtBr).
3. Provide 4 Callan drills in "foundationDrills" per item:
   - 1–2 "gear": 1 guided drills (repeat + guided answer with "starterCue") so the learner feels the structure in the mouth right after the Micro-Lesson;
   - 2–3 "gear": 2 ear-only spaced Q&A drills ("kind": "answer", "directionPt": "Afirmativa"|"Negativa", "starterCue", "promptTarget" question in %s, "target" full natural contracted sentence in %s, "accept" full uncontracted equivalent) — each using a DIFFERENT everyday sentence!
4. In "test", include 1 connected-speech "dictation" card per item (natural everyday sentence, NEVER leaking the sentence in "q" or "qEn"). ZERO "mc", "tf", "order", "match", "odd", "gap", or "listen_mc"!
5. Keep "practice": [] and "context": [].

`, languageName, code, node.ID, node.CEFR, node.Title, node.Description, node.ID, languageName, languageName)
	if len(known) > 0 {
		b.WriteString("ALREADY TAUGHT PREREQUISITE ITEM IDS (reference in \"needs\" when appropriate, do NOT recreate):\n")
		limit := min(len(known), 30)
		for _, item := range known[:limit] {
			fmt.Fprintf(&b, "%s | %s | %s\n", item.ID, item.Label, item.Kind)
		}
		b.WriteString("\n")
	}
	return b.String()
}

// Prompt combines UserPrompt + SystemPrompt for single-message callers.
func Prompt(languageName, code string, piece []string, known []BaseItem, ready []ReadyItem, n, of int) string {
	return UserPrompt(languageName, code, piece, known, ready, n, of) + SystemPrompt()
}

const promptRules = `ANSWER with ONE JSON object only (no markdown prose around it), matching this Schema v2 structure:
{
  "equivalences": [["isn't", "is not"], ["gonna", "going to"]],
  "reuse": [],
  "items": {
    "<id>": {
      "area": "gramatica",           // lexico | gramatica | semantica | fonologia | ortografia | registro | pragmatica
      "kind": "structure",           // word | fixed_expression | phrasal_verb | idiom | collocation | structure | contraction | spoken_form | sense | sound | stress | linking | spelling | register | function | discourse
      "axis": "sistema_verbal",      // Stage 1: verbo | substantivo | adjetivo | adverbio | pronome | determinante | conjuncao; Stage 2: sistema_verbal | sintaxe | preposicao_regencia | sons_escrita; Stage 3: phrasal_verb | collocation | expressao_fixa | polissemia | registro_pragmatica
      "subcategory": "Present Continuous",
      "roadmapNodeId": "en.a2.present_continuous",
      "label": "be + -ing (Present Continuous)",
      "say": "She isn't working at the office today.",
      "meaning": "ação acontecendo agora ou fase temporária",
      "word": "", "pattern": "", "core": "", // required ONLY when kind == "sense"
      "expl": "Explicação concreta e direta em português mostrando a lógica estrutural antes de qualquer cobrança.",
      "ex": [
        "I'm waiting for the bus right now. = Estou esperando o ônibus agora mesmo.",
        "She isn't working today. = Ela não está trabalhando hoje."
      ],
      "needs": [],
      "mold": {
        "ruleShort": "am / is / are + verbo com -ing para o que está em andamento agora.",
        "paradigm": null,
        "matrix": {"affirmative": "She is working.", "negative": "She isn't working.", "question": "Is she working?"},
        "decisionMap": {
          "useWhen": "Ação em progresso no momento da fala ou situação temporária desta semana/mês.",
          "contrastWith": [{"other": "Present Simple (She works)", "difference": "Present Simple é hábito/rotina fixa; Present Continuous é agora/temporário."}]
        },
        "regency": "",
        "morphology": "",
        "trapPtBr": "Nunca esqueça o verbo to be antes do -ing ('She working' está errado -> 'She's working')."
      },
      "foundationDrills": [
        {
          "gear": 1,
          "kind": "repeat",
          "promptPt": "Ouça e repita sentindo a contração natural:",
          "target": "She isn't working at the office today.",
          "accept": ["She is not working at the office today."]
        },
        {
          "gear": 1,
          "kind": "answer",
          "directionPt": "Negativa",
          "starterCue": "No, she isn't...",
          "promptPt": "Responda negando em frase completa:",
          "promptTarget": "Is she working at the office today?",
          "target": "No, she isn't working at the office today.",
          "accept": ["No, she is not working at the office today."]
        },
        {
          "gear": 2,
          "kind": "answer",
          "directionPt": "Afirmativa",
          "starterCue": "Yes, they're...",
          "promptPt": "Responda afirmando em frase completa:",
          "promptTarget": "Are they waiting for the train right now?",
          "target": "Yes, they're waiting for the train right now.",
          "accept": ["Yes, they are waiting for the train right now."]
        },
        {
          "gear": 2,
          "kind": "answer",
          "directionPt": "Negativa",
          "starterCue": "No, he isn't...",
          "promptPt": "Responda negando em frase completa:",
          "promptTarget": "Is he sleeping at the moment?",
          "target": "No, he isn't sleeping at the moment.",
          "accept": ["No, he is not sleeping at the moment."]
        }
      ],
      "test": [
        {
          "id": "<id>__dict1",
          "type": "dictation",
          "skill": "listen",
          "q": "Ouça a fala natural conectada e digite a frase completa:",
          "say": "They aren't waiting outside anymore.",
          "covers": ["<id>"],
          "expl": "Na fala rápida, 'aren't' emenda direto com 'waiting'."
        }
      ]
    }
  },
  "practice": [],
  "challenges": [
    {
      "variantGroup": "v1",
      "stage": 2,
      "cefr": "A2",
      "situationPt": "Um colega pergunta onde está a equipe hoje. Explique o que cada pessoa está fazendo neste momento.",
      "promptText": "Hey, the office looks empty! Where is everyone working today?",
      "promptAudio": "Hey, the office looks empty! Where is everyone working today?",
      "targetItemIds": ["<id>"],
      "expectedConcepts": ["Uso natural da estrutura em contexto real"],
      "sampleAnswer": "Most people are working from home today because technicians are fixing the air conditioning."
    }
  ],
  "context": []
}

STRICT VALIDATION RULES:
1. BANNED TYPES: NEVER output "mc", "tf", "order", "match", "odd", "gap", or "listen_mc" in "items.*.test" or "practice". Allowed "test" types are ONLY "dictation", "minimal_pair" (two distinct phonetically tricky words in "pair": ["ship", "sheep"]), "same_diff", "stress", or "speak".
2. NO ANSWER SPOILERS: NEVER include the target sentence or answer inside "q" or "qEn". For "dictation", omit "qEn" or write ONLY "Listen and type the full sentence:" — NEVER quote "say" inside "q" or "qEn"!
3. PREREQUISITE INTEGRITY: Do not use advanced untaught structures inside beginner A1/A2 drills; list any required item ID from this answer or known items in "needs" (no cycles).
4. DISTINCT CALLAN SENTENCES: Each item MUST have at least 2 distinct "gear": 2 "answer" drills with natural spoken questions in "promptTarget" (spoken via TTS) and clear intent in "directionPt" ("Afirmativa", "Negativa", or concise communicative intent) so spaced reviews never repeat the exact same sentence back-to-back.
5. TEACH LANGUAGE, NOT LITERARY ANALYSIS: Teach the language itself — never analyse the text as a literary work and never ask about rhyme, verse, chorus, stanza, meter, or author intention.
6. VERB PARADIGM LOCK: Fill "mold.paradigm" ONLY when "axis" == "verbo" and "paradigm.base" is the exact lexical verb taught in "label". For grammar structures ("sistema_verbal", "sintaxe"), expressions, nouns, adjectives, etc., "mold.paradigm" MUST be null (NEVER conjugate an example verb like "work" inside a grammar structure!).
`
