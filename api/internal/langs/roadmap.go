package langs

import (
	"database/sql"
	"sort"
	"strings"
	"time"
)

// RoadmapNode defines one canonical structural competency in a language's A1 -> C2 roadmap.
// Anchored in CEFR / English Grammar Profile categories rewritten in original Estudo wording.
type RoadmapNode struct {
	ID            string   `json:"id"`
	CEFR          string   `json:"cefr"`
	Axis          string   `json:"axis"`
	Category      string   `json:"category"`
	Title         string   `json:"title"`
	Description   string   `json:"description"`
	Prerequisites []string `json:"prerequisites"`
	Keywords      []string `json:"-"`
}

// RoadmapNodeView enriches a canonical node with the learner's live progression/regression state.
type RoadmapNodeView struct {
	RoadmapNode
	Status        string  `json:"status"` // unseen | acquiring | partial | mastered | regressed
	EvidenceCount int     `json:"evidenceCount"`
	LastDelta     string  `json:"lastDelta,omitempty"` // progressed | regressed
	LastDeltaAt   *string `json:"lastDeltaAt,omitempty"`
}

// RoadmapLevelView groups nodes under one CEFR tier (A1..C2).
type RoadmapLevelView struct {
	CEFR     string            `json:"cefr"`
	Label    string            `json:"label"`
	Mastered int               `json:"mastered"`
	Partial  int               `json:"partial"`
	Total    int               `json:"total"`
	Nodes    []RoadmapNodeView `json:"nodes"`
}

// RoadmapEvent represents a recent progression or regression displayed in Configurações › Idiomas.
type RoadmapEvent struct {
	NodeID string `json:"nodeId"`
	Title  string `json:"title"`
	CEFR   string `json:"cefr"`
	At     string `json:"at"`
}

// RoadmapSummary counts nodes across statuses.
type RoadmapSummary struct {
	Total     int `json:"total"`
	Mastered  int `json:"mastered"`
	Partial   int `json:"partial"`
	Acquiring int `json:"acquiring"`
	Regressed int `json:"regressed"`
	Unseen    int `json:"unseen"`
}

// RoadmapView is returned by GET /v1/languages/{code}/roadmap (read-only progress inside Configurações).
type RoadmapView struct {
	Language           string             `json:"language"`
	EstimatedCEFR      string             `json:"estimatedCefr"`
	Calibrated         bool               `json:"calibrated"`
	Summary            RoadmapSummary     `json:"summary"`
	RecentProgressions []RoadmapEvent     `json:"recentProgressions"`
	RecentRegressions  []RoadmapEvent     `json:"recentRegressions"`
	Levels             []RoadmapLevelView `json:"levels"`
}

// RoadmapChange captures one status transition on a Roadmap node.
type RoadmapChange struct {
	NodeID string `json:"nodeId"`
	From   string `json:"from"`
	To     string `json:"to"`
	Delta  string `json:"delta"` // progressed | regressed | unchanged
}

var cefrOrder = []struct {
	code  string
	label string
}{
	{"A1", "A1 · Base e Sobrevivência"},
	{"A2", "A2 · Rotina e Estruturas Essenciais"},
	{"B1", "B1 · Independência Comunicativa"},
	{"B2", "B2 · Precisão e Naturalidade"},
	{"C1", "C1 · Domínio Avançado e Nuance"},
	{"C2", "C2 · Fluência Plena"},
}

func statusRank(s string) int {
	switch s {
	case StatusUnseen:
		return 0
	case StatusRegressed:
		return 1
	case StatusAcquiring:
		return 2
	case StatusPartial:
		return 3
	case StatusMastered:
		return 4
	default:
		return 0
	}
}

// CanonicalRoadmap returns the structured A1..C2 prerequisite graph for a language.
// English ("en") and Spanish ("es") carry tailored titles/keywords; any other language gets a complete generic CEFR tree.
func CanonicalRoadmap(code string) []RoadmapNode {
	c := strings.ToLower(strings.TrimSpace(code))
	if c == "" {
		c = "en"
	}
	if c == "en" {
		return englishRoadmap()
	}
	if c == "es" {
		return spanishRoadmap()
	}
	return genericRoadmap(c)
}

func englishRoadmap() []RoadmapNode {
	return []RoadmapNode{
		// A1
		{ID: "en.a1.verb_to_be", CEFR: "A1", Axis: AxisVerbSystem, Category: "Sistema Verbal", Title: "Verbo to be (ser/estar)", Description: "Afirmativa, negativa, pergunta e contrações (I'm, isn't, aren't).", Prerequisites: []string{}, Keywords: []string{"to be", "am", "is", "are", "i'm", "she's", "he's", "we're"}},
		{ID: "en.a1.pronouns_determiners", CEFR: "A1", Axis: AxisPronoun, Category: "Pronomes e Determinantes", Title: "Pronomes pessoais, possessivos e artigos", Description: "Sujeito/objeto (I/me, he/him), a/an/the e demonstrativos.", Prerequisites: []string{}, Keywords: []string{"pronome", "artigo", "determinante", "this", "that", "nobody", "somebody", "everyone"}},
		{ID: "en.a1.present_simple", CEFR: "A1", Axis: AxisVerbSystem, Category: "Sistema Verbal", Title: "Present Simple (rotina e fatos)", Description: "Rotina, 3ª pessoa (-s/-es), negativas e perguntas com do/does.", Prerequisites: []string{"en.a1.verb_to_be"}, Keywords: []string{"present simple", "do", "does", "don't", "doesn't", "rotina"}},
		{ID: "en.a1.core_lexicon", CEFR: "A1", Axis: AxisVerb, Category: "Vocabulário Base", Title: "Verbos e substantivos essenciais do cotidiano", Description: "Ações, objetos e palavras de altíssima frequência no dia a dia.", Prerequisites: []string{}, Keywords: []string{"verbo", "substantivo", "adjetivo", "sun", "mind", "home", "day"}},
		{ID: "en.a1.basic_prepositions", CEFR: "A1", Axis: AxisPrepositionRegency, Category: "Preposições", Title: "Preposições básicas de tempo e lugar (in, on, at)", Description: "Localização, horários, dias e direção básica.", Prerequisites: []string{"en.a1.pronouns_determiners"}, Keywords: []string{"in", "on", "at", "preposição", "preposition"}},
		{ID: "en.a1.questions_negation", CEFR: "A1", Axis: AxisSyntax, Category: "Sintaxe", Title: "Perguntas Wh- e negação básica", Description: "What, where, who, why, when e ordem auxiliar + sujeito + verbo.", Prerequisites: []string{"en.a1.present_simple"}, Keywords: []string{"question", "pergunta", "negação", "negation", "what", "why", "where"}},

		// A2
		{ID: "en.a2.present_continuous", CEFR: "A2", Axis: AxisVerbSystem, Category: "Sistema Verbal", Title: "Present Continuous vs Present Simple", Description: "Ações acontecendo agora ou temporárias em contraste com rotina.", Prerequisites: []string{"en.a1.verb_to_be", "en.a1.present_simple"}, Keywords: []string{"present continuous", "continuous", "progressivo", "staring", "wondering", "fighting", "screaming", "listening"}},
		{ID: "en.a2.past_simple", CEFR: "A2", Axis: AxisVerbSystem, Category: "Sistema Verbal", Title: "Past Simple (regulares e irregulares)", Description: "Ações concluídas no passado, did/didn't e paradigmas irregulares.", Prerequisites: []string{"en.a1.present_simple"}, Keywords: []string{"past simple", "passado", "did", "didn't", "left", "lost", "fought", "accused"}},
		{ID: "en.a2.future_forms", CEFR: "A2", Axis: AxisVerbSystem, Category: "Sistema Verbal", Title: "Futuro (will, going to e Present Continuous)", Description: "Decisões na hora, planos, previsões e promessas (won't / gonna).", Prerequisites: []string{"en.a2.present_continuous"}, Keywords: []string{"future", "futuro", "will", "won't", "going to", "gonna"}},
		{ID: "en.a2.comparatives_adverbs", CEFR: "A2", Axis: AxisAdjective, Category: "Adjetivos e Advérbios", Title: "Comparativos, superlativos e advérbios de frequência", Description: "Formas regulares e irregulares (bad/worse/worst) e posição do advérbio.", Prerequisites: []string{"en.a1.core_lexicon"}, Keywords: []string{"comparativ", "superlativ", "worse", "better", "constantly", "even", "advérbio", "adjetivo"}},
		{ID: "en.a2.dependent_prepositions", CEFR: "A2", Axis: AxisPrepositionRegency, Category: "Preposições e Regência", Title: "Regência verbal e preposições dependentes", Description: "Verbos e adjetivos que exigem preposição fixa (listen to, stare at, accuse of).", Prerequisites: []string{"en.a1.basic_prepositions"}, Keywords: []string{"regência", "regency", "listen to", "stare at", "accuse", "of", "depend"}},
		{ID: "en.a2.contractions_sounds", CEFR: "A2", Axis: AxisSoundsSpelling, Category: "Sons e Escrita", Title: "Contrações faladas, redução e pares confundíveis", Description: "Contrações naturais (wanna, gonna, 'cause), sílaba tônica e ortografia crítica.", Prerequisites: []string{"en.a1.verb_to_be"}, Keywords: []string{"contração", "contraction", "wanna", "gonna", "cause", "spelling", "ortografia", "pronúncia", "stress", "linking"}},

		// B1
		{ID: "en.b1.present_perfect", CEFR: "B1", Axis: AxisVerbSystem, Category: "Sistema Verbal", Title: "Present Perfect vs Past Simple", Description: "Experiências de vida, passado conectado ao presente e marcadores (ever, never, already, yet).", Prerequisites: []string{"en.a2.past_simple"}, Keywords: []string{"present perfect", "have", "has", "ever", "never", "already", "yet", "since", "for"}},
		{ID: "en.b1.modals_core", CEFR: "B1", Axis: AxisVerbSystem, Category: "Modalidade", Title: "Modais no cotidiano (can, could, should, must, might)", Description: "Capacidade, conselho, obrigação, permissão e probabilidade.", Prerequisites: []string{"en.a1.present_simple", "en.a2.future_forms"}, Keywords: []string{"modal", "can", "can't", "could", "should", "must", "might", "may", "would"}},
		{ID: "en.b1.gerund_infinitive", CEFR: "B1", Axis: AxisVerbSystem, Category: "Padrões Verbais", Title: "Gerúndio (-ing) vs Infinitivo (to + verbo)", Description: "Verbos que pedem -ing, to + verbo, ou mudam de sentido conforme o padrão.", Prerequisites: []string{"en.a2.present_continuous", "en.a2.dependent_prepositions"}, Keywords: []string{"gerund", "gerúndio", "infinitiv", "seem to", "want to", "stop", "lying", "start"}},
		{ID: "en.b1.quantifiers_indefinites", CEFR: "B1", Axis: AxisPronoun, Category: "Pronomes e Quantificadores", Title: "Neither, either, both, none e concordância", Description: "Referência a pares, negação dupla evitada e concordância verbal.", Prerequisites: []string{"en.a1.pronouns_determiners"}, Keywords: []string{"neither", "either", "both", "none", "quantifier", "indefinido"}},
		{ID: "en.b1.phrasal_verbs_core", CEFR: "B1", Axis: AxisPhrasalVerb, Category: "Expressões e Uso Natural", Title: "Phrasal verbs de alta frequência", Description: "Verbos frasais separáveis e inseparáveis no inglês falado (turn into, let go, make up, give up).", Prerequisites: []string{"en.a2.dependent_prepositions"}, Keywords: []string{"phrasal", "turn into", "let go", "make up", "give up", "take off", "yell over"}},
		{ID: "en.b1.clauses_conditionals", CEFR: "B1", Axis: AxisSyntax, Category: "Sintaxe", Title: "Orações relativas, subordinadas e condicionais 0/1/2", Description: "Conectar ideias complexas (who/which/that, if, unless, because, although).", Prerequisites: []string{"en.a1.questions_negation", "en.a2.future_forms"}, Keywords: []string{"conditional", "condicional", "relative", "relativa", "subordin", "clause", "conjunc", "what she's"}},

		// B2
		{ID: "en.b2.past_perfect_continuous", CEFR: "B2", Axis: AxisVerbSystem, Category: "Sistema Verbal", Title: "Past Continuous, Past Perfect e narrativa fluida", Description: "Situar eventos anteriores no passado e ações interrompidas (used to / would).", Prerequisites: []string{"en.b1.present_perfect"}, Keywords: []string{"past perfect", "past continuous", "used to", "narrative", "narrativa"}},
		{ID: "en.b2.passive_reported", CEFR: "B2", Axis: AxisSyntax, Category: "Sintaxe", Title: "Voz passiva e discurso indireto (Reported Speech)", Description: "Mudar o foco para o resultado e relatar falas com ajuste de tempo.", Prerequisites: []string{"en.b1.present_perfect", "en.b1.clauses_conditionals"}, Keywords: []string{"passive", "passiva", "reported", "discurso indireto"}},
		{ID: "en.b2.collocations_polysemy", CEFR: "B2", Axis: AxisCollocation, Category: "Expressões e Uso Natural", Title: "Collocations naturais e polissemia por padrão", Description: "Combinações idiomáticas e múltiplos sentidos de verbos/palavras-chave.", Prerequisites: []string{"en.b1.phrasal_verbs_core"}, Keywords: []string{"collocation", "polissemia", "sense", "sentido", "combinação", "for nothing", "sleep through"}},
		{ID: "en.b2.register_pragmatics", CEFR: "B2", Axis: AxisRegisterPragmatics, Category: "Registro e Pragmática", Title: "Registro informal/formal, ênfase e vocativos", Description: "Ajustar tom, intensidade emocional (what the hell, vocativos) e polidez.", Prerequisites: []string{"en.b1.modals_core"}, Keywords: []string{"registro", "register", "pragmát", "vocativ", "informal", "formal", "hell", "girl", "fuss", "discourse"}},

		// C1
		{ID: "en.c1.perfect_modals_hypotheticals", CEFR: "C1", Axis: AxisVerbSystem, Category: "Sistema Verbal", Title: "Modais no passado e condicionais mistas (3ª / mista)", Description: "Arrependimento, dedução sobre o passado e hipóteses complexas (should have, would have, might have).", Prerequisites: []string{"en.b2.past_perfect_continuous", "en.b1.modals_core"}, Keywords: []string{"third conditional", "mixed conditional", "should have", "would have", "might have", "could have", "modal passado"}},
		{ID: "en.c1.focus_inversion", CEFR: "C1", Axis: AxisSyntax, Category: "Sintaxe Avançada", Title: "Ênfase, frases clivadas e inversão enfática", Description: "All that means is..., What's even worse..., Never have I..., fronting.", Prerequisites: []string{"en.b2.passive_reported"}, Keywords: []string{"inversão", "inversion", "cleft", "ênfase", "focus", "all that"}},
		{ID: "en.c1.idioms_nuance", CEFR: "C1", Axis: AxisFixedExpression, Category: "Expressões Avançadas", Title: "Expressões idiomáticas e linguagem figurada", Description: "Idioms culturais, metáforas naturais e precisão lexical (saving grace, etc.).", Prerequisites: []string{"en.b2.collocations_polysemy"}, Keywords: []string{"idiom", "saving grace", "expressão fixa", "figurad", "metáfora"}},

		// C2
		{ID: "en.c2.discourse_mastery", CEFR: "C2", Axis: AxisRegisterPragmatics, Category: "Fluência Plena", Title: "Marcadores discursivos sutis e pragmática avançada", Description: "Ironia, atenuação, implicitude e fluidez espontânea em qualquer registro.", Prerequisites: []string{"en.c1.focus_inversion", "en.b2.register_pragmatics"}, Keywords: []string{"ironia", "nuance", "sutil", "pragmática avançada", "c2"}},
		{ID: "en.c2.precision_style", CEFR: "C2", Axis: AxisFixedExpression, Category: "Fluência Plena", Title: "Precisão estilística, prosódia e domínio idiomático pleno", Description: "Seleção precisa entre quase-sinônimos, ritmo natural e domínio sem esforço.", Prerequisites: []string{"en.c1.idioms_nuance", "en.c1.perfect_modals_hypotheticals"}, Keywords: []string{"estilo", "prosódia avançada", "quase-sinônimo"}},
	}
}

func spanishRoadmap() []RoadmapNode {
	return []RoadmapNode{
		// A1
		{ID: "es.a1.ser_estar", CEFR: "A1", Axis: AxisVerbSystem, Category: "Sistema Verbal", Title: "Ser vs Estar e Presente do Indicativo", Description: "Identidade permanente vs estado/localização e conjugação regular básica.", Prerequisites: []string{}, Keywords: []string{"ser", "estar", "estabas", "es", "soy", "estoy"}},
		{ID: "es.a1.pronouns_articles", CEFR: "A1", Axis: AxisPronoun, Category: "Pronomes e Determinantes", Title: "Artigos, gênero/número e pronomes pessoais", Description: "Concordância de gênero/número e pronomes de sujeito/objeto (me, te, lo, la).", Prerequisites: []string{}, Keywords: []string{"artigo", "pronome", "me", "te", "ella", "él", "uno"}},
		{ID: "es.a1.core_lexicon", CEFR: "A1", Axis: AxisVerb, Category: "Vocabulário Base", Title: "Verbos e palavras essenciais do cotidiano", Description: "Vocabulário de alta frequência e falsos cognatos básicos com o português.", Prerequisites: []string{}, Keywords: []string{"verbo", "substantivo", "adjetivo", "ayer", "verdad", "feliz", "contento"}},
		{ID: "es.a1.basic_prepositions", CEFR: "A1", Axis: AxisPrepositionRegency, Category: "Preposições", Title: "Preposições básicas (a, de, en, con, para, por)", Description: "Objeto direto pessoal com 'a' e diferença inicial entre por e para.", Prerequisites: []string{"es.a1.pronouns_articles"}, Keywords: []string{"por", "para", "preposição", "a ella", "en"}},

		// A2
		{ID: "es.a2.gerundio_perifrasis", CEFR: "A2", Axis: AxisVerbSystem, Category: "Sistema Verbal", Title: "Estar + gerúndio e verbos reflexivos", Description: "Ações em curso (me estoy curando) e colocação de pronomes reflexivos.", Prerequisites: []string{"es.a1.ser_estar", "es.a1.pronouns_articles"}, Keywords: []string{"gerúndio", "gerundio", "estoy", "reflexiv", "curando", "besándola"}},
		{ID: "es.a2.preterito_indefinido", CEFR: "A2", Axis: AxisVerbSystem, Category: "Sistema Verbal", Title: "Pretérito Indefinido (ações concluídas)", Description: "Passado pontual concluído (ayer te vi) e irregulares essenciais.", Prerequisites: []string{"es.a1.ser_estar"}, Keywords: []string{"indefinido", "pretérito", "vi", "fui", "dijo", "passado"}},
		{ID: "es.a2.preterito_imperfecto", CEFR: "A2", Axis: AxisVerbSystem, Category: "Sistema Verbal", Title: "Pretérito Imperfecto vs Indefinido", Description: "Cenário, hábito no passado e estado contínuo (estabas, besabas) vs fato pontual.", Prerequisites: []string{"es.a2.preterito_indefinido"}, Keywords: []string{"imperfecto", "imperfeito", "estabas", "besabas", "antes"}},
		{ID: "es.a2.gustar_verbos_afectivos", CEFR: "A2", Axis: AxisSyntax, Category: "Sintaxe", Title: "Verbos tipo gustar / alegrar (me alegra que...)", Description: "Estrutura com pronome indireto + sujeito pós-verbal.", Prerequisites: []string{"es.a1.pronouns_articles"}, Keywords: []string{"gustar", "alegra", "doler", "importar"}},
		{ID: "es.a2.sounds_spelling", CEFR: "A2", Axis: AxisSoundsSpelling, Category: "Sons e Escrita", Title: "Pronúncia, sílaba tônica e acentuação", Description: "Sons r/rr, j/g, b/v, queda do -s final na fala caribenha/coloquial e acento gráfico.", Prerequisites: []string{"es.a1.core_lexicon"}, Keywords: []string{"sílaba", "pronúncia", "ortografia", "acento", "besaba'", "som"}},

		// B1
		{ID: "es.b1.por_vs_para", CEFR: "B1", Axis: AxisPrepositionRegency, Category: "Preposições e Regência", Title: "Domínio completo de Por vs Para e regências", Description: "Causa, troca, meio, finalidade e prazo sem interferência do português.", Prerequisites: []string{"es.a1.basic_prepositions"}, Keywords: []string{"por vs para", "regência"}},
		{ID: "es.b1.subjuntivo_presente", CEFR: "B1", Axis: AxisVerbSystem, Category: "Sistema Verbal", Title: "Presente do Subjuntivo (desejo, emoção, dúvida)", Description: "Gatilhos emocionais e opinativos (me alegra que..., espero que..., si te dicen).", Prerequisites: []string{"es.a2.gustar_verbos_afectivos", "es.a2.preterito_imperfecto"}, Keywords: []string{"subjuntiv", "emoção", "dúvida", "que"}},
		{ID: "es.b1.clitic_combinations", CEFR: "B1", Axis: AxisSyntax, Category: "Sintaxe", Title: "Duplo pronome e posição enclítica (besándola, dímelo)", Description: "Combinação de objeto direto e indireto antes do verbo ou ligado ao gerúndio/infinitivo.", Prerequisites: []string{"es.a2.gerundio_perifrasis"}, Keywords: []string{"enclít", "clític", "besándola", "pronome duplo"}},
		{ID: "es.b1.expressions_collocations", CEFR: "B1", Axis: AxisCollocation, Category: "Expressões e Uso Natural", Title: "Collocations, conectivos e expressões cotidianas", Description: "En parte, es la verdad, dar ganas, echar de menos e uso natural.", Prerequisites: []string{"es.a1.core_lexicon"}, Keywords: []string{"collocation", "expressão", "en parte", "aparentemente"}},

		// B2
		{ID: "es.b2.past_narration_perfect", CEFR: "B2", Axis: AxisVerbSystem, Category: "Sistema Verbal", Title: "Contraste de passados (Perfecto, Indefinido, Imperfecto, Pluscuamperfecto)", Description: "Escolha situacional precisa de todos os tempos do passado.", Prerequisites: []string{"es.a2.preterito_imperfecto", "es.b1.subjuntivo_presente"}, Keywords: []string{"pluscuamperfecto", "perfecto", "narrativa"}},
		{ID: "es.b2.register_regional", CEFR: "B2", Axis: AxisRegisterPragmatics, Category: "Registro e Pragmática", Title: "Registro coloquial, regionalismos e pragmática", Description: "Fala natural hispânica, gírias, atenuação e marcadores de conversa.", Prerequisites: []string{"es.b1.expressions_collocations"}, Keywords: []string{"registro", "coloquial", "regional", "pragmática", "gíria"}},

		// C1
		{ID: "es.c1.subjuntivo_pasado_condicionales", CEFR: "C1", Axis: AxisVerbSystem, Category: "Sistema Verbal", Title: "Imperfecto do Subjuntivo e hipóteses complexas", Description: "Condicionais irreais, concessivas e discurso indireto no passado.", Prerequisites: []string{"es.b2.past_narration_perfect"}, Keywords: []string{"hipótese", "condicional", "subjuntivo passado"}},
		{ID: "es.c1.idioms_nuance", CEFR: "C1", Axis: AxisFixedExpression, Category: "Expressões Avançadas", Title: "Expressões idiomáticas e precisão lexical", Description: "Falsos cognatos sutis com português e expressões figuradas.", Prerequisites: []string{"es.b2.register_regional"}, Keywords: []string{"idiom", "falso cognato", "figurad"}},

		// C2
		{ID: "es.c2.fluency_mastery", CEFR: "C2", Axis: AxisRegisterPragmatics, Category: "Fluência Plena", Title: "Fluência estilística e pragmática plena", Description: "Domínio espontâneo de nuances, humor, registro culto e coloquial.", Prerequisites: []string{"es.c1.subjuntivo_pasado_condicionales", "es.c1.idioms_nuance"}, Keywords: []string{"c2", "nuance", "estilo"}},
	}
}

func genericRoadmap(code string) []RoadmapNode {
	p := code + "."
	return []RoadmapNode{
		{ID: p + "a1.basic_verbs", CEFR: "A1", Axis: AxisVerbSystem, Category: "Sistema Verbal", Title: "Verbos essenciais e presente", Description: "Afirmativa, negativa e pergunta no presente.", Prerequisites: []string{}},
		{ID: p + "a1.pronouns_articles", CEFR: "A1", Axis: AxisPronoun, Category: "Pronomes e Determinantes", Title: "Pronomes, artigos e determinantes", Description: "Referência básica a pessoas e objetos.", Prerequisites: []string{}},
		{ID: p + "a1.core_lexicon", CEFR: "A1", Axis: AxisVerb, Category: "Vocabulário Base", Title: "Vocabulário essencial do dia a dia", Description: "Verbos, substantivos e adjetivos de alta frequência.", Prerequisites: []string{}},
		{ID: p + "a2.past_future", CEFR: "A2", Axis: AxisVerbSystem, Category: "Sistema Verbal", Title: "Passado, futuro e ações em andamento", Description: "Relatar eventos passados, planos futuros e ações no momento.", Prerequisites: []string{p + "a1.basic_verbs"}},
		{ID: p + "a2.prepositions_regency", CEFR: "A2", Axis: AxisPrepositionRegency, Category: "Preposições e Regência", Title: "Preposições e regência verbal", Description: "Conexões de tempo, lugar e preposições fixas.", Prerequisites: []string{p + "a1.pronouns_articles"}},
		{ID: p + "a2.sounds_spelling", CEFR: "A2", Axis: AxisSoundsSpelling, Category: "Sons e Escrita", Title: "Pronúncia, prosódia e escrita", Description: "Sons críticos, sílaba tônica e ortografia.", Prerequisites: []string{p + "a1.core_lexicon"}},
		{ID: p + "b1.tense_contrast", CEFR: "B1", Axis: AxisVerbSystem, Category: "Sistema Verbal", Title: "Contraste de tempos e modalidade", Description: "Escolher o tempo e modal corretos para cada situação.", Prerequisites: []string{p + "a2.past_future"}},
		{ID: p + "b1.syntax_clauses", CEFR: "B1", Axis: AxisSyntax, Category: "Sintaxe", Title: "Orações complexas e conectivos", Description: "Subordinação, relativas e condicionais.", Prerequisites: []string{p + "a2.prepositions_regency"}},
		{ID: p + "b1.expressions", CEFR: "B1", Axis: AxisCollocation, Category: "Expressões e Uso Natural", Title: "Combinações naturais e expressões", Description: "Collocations, phrasal verbs e usos idiomáticos frequentes.", Prerequisites: []string{p + "a2.prepositions_regency"}},
		{ID: p + "b2.narrative_voice", CEFR: "B2", Axis: AxisSyntax, Category: "Sintaxe", Title: "Narrativa avançada, voz passiva e relato", Description: "Precisão sintática e mudança de foco discursivo.", Prerequisites: []string{p + "b1.tense_contrast", p + "b1.syntax_clauses"}},
		{ID: p + "b2.register_pragmatics", CEFR: "B2", Axis: AxisRegisterPragmatics, Category: "Registro e Pragmática", Title: "Registro formal/informal e pragmática", Description: "Adequação social, polidez e linguagem falada natural.", Prerequisites: []string{p + "b1.expressions"}},
		{ID: p + "c1.hypotheticals_nuance", CEFR: "C1", Axis: AxisVerbSystem, Category: "Sistema Verbal", Title: "Hipóteses complexas e nuance modal", Description: "Expressão precisa de improbabilidade, arrependimento e dedução.", Prerequisites: []string{p + "b2.narrative_voice"}},
		{ID: p + "c1.idioms_style", CEFR: "C1", Axis: AxisFixedExpression, Category: "Expressões Avançadas", Title: "Idioms e linguagem figurada", Description: "Expressões culturais e seleção lexical refinada.", Prerequisites: []string{p + "b2.register_pragmatics"}},
		{ID: p + "c2.full_fluency", CEFR: "C2", Axis: AxisRegisterPragmatics, Category: "Fluência Plena", Title: "Domínio discursivo e fluência plena", Description: "Uso espontâneo, natural e preciso em qualquer contexto.", Prerequisites: []string{p + "c1.hypotheticals_nuance", p + "c1.idioms_style"}},
	}
}

// ResolveRoadmapNode deterministically maps any Item to a valid canonical RoadmapNode ID ($0 tokens).
func ResolveRoadmapNode(code string, it Item) string {
	nodes := CanonicalRoadmap(code)
	if len(nodes) == 0 {
		return ""
	}
	byID := make(map[string]RoadmapNode, len(nodes))
	for _, n := range nodes {
		byID[n.ID] = n
	}
	if id := strings.TrimSpace(it.RoadmapNodeID); id != "" {
		if _, ok := byID[id]; ok {
			return id
		}
	}
	it = NormalizeItemTaxonomy(it)
	hay := strings.ToLower(strings.Join([]string{it.Label, it.Subcategory, it.Expl, it.Pattern, it.Meaning}, " "))
	bestID := ""
	bestScore := 0
	for _, n := range nodes {
		score := 0
		if n.Axis == it.Axis {
			score += 3
		}
		for _, kw := range n.Keywords {
			if kw != "" && strings.Contains(hay, strings.ToLower(kw)) {
				score += 5
			}
		}
		if score > bestScore {
			bestScore = score
			bestID = n.ID
		}
	}
	if bestID != "" {
		return bestID
	}
	// Fallback: first node matching same stage.
	for _, n := range nodes {
		if StageForAxis(n.Axis) == it.Stage {
			return n.ID
		}
	}
	return nodes[0].ID
}

// RoadmapPrerequisites returns the prerequisite node IDs for a given canonical roadmap node.
func RoadmapPrerequisites(code, nodeID string) []string {
	for _, n := range CanonicalRoadmap(code) {
		if n.ID == nodeID {
			return n.Prerequisites
		}
	}
	return nil
}

// UpdateRoadmapNode persists a progression or regression on one canonical node (called automatically from real learner evidence).
func UpdateRoadmapNode(db *sql.DB, user, code, nodeID, newStatus string, addEvidence bool, now time.Time) (*RoadmapChange, error) {
	if db == nil || user == "" || nodeID == "" {
		return nil, nil
	}
	code = strings.ToLower(strings.TrimSpace(code))
	var prevStatus string
	var prevEvidence int
	err := db.QueryRow(`SELECT status, evidence_count FROM lang_roadmap_state WHERE user_id = ? AND language = ? AND node_id = ?`, user, code, nodeID).Scan(&prevStatus, &prevEvidence)
	if err == sql.ErrNoRows {
		prevStatus = StatusUnseen
		prevEvidence = 0
	} else if err != nil {
		return nil, err
	}

	delta := ""
	target := newStatus
	if target == StatusRegressed {
		if prevStatus == StatusMastered || prevStatus == StatusPartial {
			delta = "regressed"
		} else {
			// A node never proven yet stays acquiring rather than falsely marking regression.
			target = StatusAcquiring
		}
	} else if statusRank(target) > statusRank(prevStatus) {
		delta = "progressed"
	} else if prevStatus == StatusRegressed && (target == StatusPartial || target == StatusMastered) {
		delta = "progressed"
	} else if statusRank(target) < statusRank(prevStatus) && prevStatus != StatusRegressed {
		// Do not silently downgrade mastered -> acquiring unless explicitly regressed.
		target = prevStatus
	}

	ev := prevEvidence
	if addEvidence {
		ev++
	}
	at := Stamp(now)
	var deltaAt any
	if delta != "" {
		deltaAt = at
	}
	_, err = db.Exec(`INSERT INTO lang_roadmap_state (user_id, language, node_id, status, evidence_count, last_delta, last_delta_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT (user_id, language, node_id) DO UPDATE SET
			status = excluded.status,
			evidence_count = excluded.evidence_count,
			last_delta = CASE WHEN excluded.last_delta != '' THEN excluded.last_delta ELSE lang_roadmap_state.last_delta END,
			last_delta_at = CASE WHEN excluded.last_delta != '' THEN excluded.last_delta_at ELSE lang_roadmap_state.last_delta_at END,
			updated_at = excluded.updated_at`,
		user, code, nodeID, target, ev, delta, deltaAt, at)
	if err != nil {
		return nil, err
	}
	if delta == "" {
		return nil, nil
	}
	return &RoadmapChange{NodeID: nodeID, From: prevStatus, To: target, Delta: delta}, nil
}

// GetRoadmap builds the complete read-only A1..C2 roadmap view for Configurações › Idiomas.
func GetRoadmap(db *sql.DB, user, code string, now time.Time) (RoadmapView, error) {
	code = strings.ToLower(strings.TrimSpace(code))
	nodes := CanonicalRoadmap(code)
	stored := map[string]struct {
		status      string
		evidence    int
		lastDelta   string
		lastDeltaAt *string
	}{}
	rows, err := db.Query(`SELECT node_id, status, evidence_count, last_delta, last_delta_at
		FROM lang_roadmap_state WHERE user_id = ? AND language = ?`, user, code)
	if err != nil {
		return RoadmapView{}, err
	}
	defer rows.Close()
	for rows.Next() {
		var id, st, delta string
		var ev int
		var deltaAt sql.NullString
		if err := rows.Scan(&id, &st, &ev, &delta, &deltaAt); err != nil {
			return RoadmapView{}, err
		}
		var ptr *string
		if deltaAt.Valid && deltaAt.String != "" {
			s := deltaAt.String
			ptr = &s
		}
		stored[id] = struct {
			status      string
			evidence    int
			lastDelta   string
			lastDeltaAt *string
		}{status: st, evidence: ev, lastDelta: delta, lastDeltaAt: ptr}
	}
	if err := rows.Err(); err != nil {
		return RoadmapView{}, err
	}

	view := RoadmapView{
		Language:           code,
		EstimatedCEFR:      "A1",
		RecentProgressions: []RoadmapEvent{},
		RecentRegressions:  []RoadmapEvent{},
		Levels:             make([]RoadmapLevelView, 0, len(cefrOrder)),
	}
	byLevel := map[string]*RoadmapLevelView{}
	for _, lv := range cefrOrder {
		view.Levels = append(view.Levels, RoadmapLevelView{
			CEFR:  lv.code,
			Label: lv.label,
			Nodes: []RoadmapNodeView{},
		})
		byLevel[lv.code] = &view.Levels[len(view.Levels)-1]
	}

	for _, n := range nodes {
		nv := RoadmapNodeView{
			RoadmapNode: n,
			Status:      StatusUnseen,
		}
		if st, ok := stored[n.ID]; ok {
			nv.Status = st.status
			nv.EvidenceCount = st.evidence
			nv.LastDelta = st.lastDelta
			nv.LastDeltaAt = st.lastDeltaAt
			if st.status != StatusUnseen {
				view.Calibrated = true
			}
			if st.lastDelta == "progressed" && st.lastDeltaAt != nil {
				view.RecentProgressions = append(view.RecentProgressions, RoadmapEvent{
					NodeID: n.ID, Title: n.Title, CEFR: n.CEFR, At: *st.lastDeltaAt,
				})
			} else if st.lastDelta == "regressed" && st.lastDeltaAt != nil {
				view.RecentRegressions = append(view.RecentRegressions, RoadmapEvent{
					NodeID: n.ID, Title: n.Title, CEFR: n.CEFR, At: *st.lastDeltaAt,
				})
			}
		}
		view.Summary.Total++
		switch nv.Status {
		case StatusMastered:
			view.Summary.Mastered++
		case StatusPartial:
			view.Summary.Partial++
		case StatusAcquiring:
			view.Summary.Acquiring++
		case StatusRegressed:
			view.Summary.Regressed++
		default:
			view.Summary.Unseen++
		}
		if lv := byLevel[n.CEFR]; lv != nil {
			lv.Total++
			if nv.Status == StatusMastered {
				lv.Mastered++
			} else if nv.Status == StatusPartial {
				lv.Partial++
			}
			lv.Nodes = append(lv.Nodes, nv)
		}
	}

	// Estimate current CEFR frontier: highest tier with mastered/partial evidence (anchored by lower tiers).
	for _, lv := range view.Levels {
		if lv.Total == 0 {
			continue
		}
		if lv.Mastered > 0 || (lv.Partial*2 >= lv.Total) {
			view.EstimatedCEFR = lv.CEFR
		}
	}

	sort.Slice(view.RecentProgressions, func(i, j int) bool {
		return view.RecentProgressions[i].At > view.RecentProgressions[j].At
	})
	sort.Slice(view.RecentRegressions, func(i, j int) bool {
		return view.RecentRegressions[i].At > view.RecentRegressions[j].At
	})
	if len(view.RecentProgressions) > 6 {
		view.RecentProgressions = view.RecentProgressions[:6]
	}
	if len(view.RecentRegressions) > 6 {
		view.RecentRegressions = view.RecentRegressions[:6]
	}
	return view, nil
}
