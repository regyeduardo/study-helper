package langs

import (
	"bytes"
	"encoding/json"
	"errors"
	"strings"
)

// The format of a generated text (prototipo/SCHEMA.md, v2): everything the person answers is closed, so the app grades it by itself.

// Card is one closed question. Only the fields of its type are filled; `A` is an index, a bool (tf) or "same"/"diff" (same_diff),
// and `Say` is a sentence or, in same_diff, the two words.
type Card struct {
	ID          string          `json:"id"`
	Type        string          `json:"type"`
	Skill       string          `json:"skill"`
	Q           string          `json:"q"`
	QEn         string          `json:"qEn,omitempty"`
	Covers      []string        `json:"covers,omitempty"`
	Needs       []string        `json:"needs,omitempty"`
	Expl        string          `json:"expl,omitempty"`
	DP          string          `json:"dp,omitempty"`
	Opts        []string        `json:"opts,omitempty"`
	OptsEn      []string        `json:"optsEn,omitempty"`
	A           json.RawMessage `json:"a,omitempty"`
	Text        string          `json:"text,omitempty"`
	Tokens      []string        `json:"tokens,omitempty"`
	Answer      string          `json:"answer,omitempty"`
	Pairs       [][]string      `json:"pairs,omitempty"`
	Say         json.RawMessage `json:"say,omitempty"`
	Pair        []string        `json:"pair,omitempty"`
	Word        string          `json:"word,omitempty"`
	Syllables   []string        `json:"syllables,omitempty"`
	Answers     []Accepted      `json:"answers,omitempty"`
	Mode        string          `json:"mode,omitempty"`
	Target      string          `json:"target,omitempty"`
	Accept      []string        `json:"accept,omitempty"`
	FormIsTopic bool            `json:"formIsTopic,omitempty"`
	Stage       int             `json:"stage,omitempty"`
	GlobalKey   string          `json:"globalKey,omitempty"`
}

// UnmarshalJSON reads a card even when the AI wrote a field in another shape (syllables or tokens as one string, the pair as "a/b");
// a card that still cannot be read comes back without a type, and the repair drops it alone.
func (c *Card) UnmarshalJSON(raw []byte) error {
	type plain Card
	var card plain
	if json.Unmarshal(raw, &card) == nil {
		*c = Card(card)
		return nil
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil {
		return err
	}
	split := func(key string, separators string) {
		var text string
		if value, ok := fields[key]; ok && json.Unmarshal(value, &text) == nil {
			parts := strings.FieldsFunc(text, func(r rune) bool { return strings.ContainsRune(separators, r) })
			fields[key], _ = json.Marshal(parts)
		}
	}
	split("syllables", "-·| ")
	split("tokens", " |")
	split("pair", "/|,")
	split("opts", "|")
	fixed, _ := json.Marshal(fields)
	if json.Unmarshal(fixed, &card) == nil {
		*c = Card(card)
		return nil
	}
	var id struct {
		ID string `json:"id"`
	}
	_ = json.Unmarshal(raw, &id)
	*c = Card{ID: id.ID, Type: "unreadable"}
	return nil
}

// Accepted is the answers accepted in one blank; the generation may send just one, as a string.
type Accepted []string

func (a *Accepted) UnmarshalJSON(raw []byte) error {
	var one string
	if json.Unmarshal(raw, &one) == nil {
		*a = Accepted{one}
		return nil
	}
	var many []string
	if err := json.Unmarshal(raw, &many); err != nil {
		return err
	}
	*a = many
	return nil
}

// SayText is what the voice says in the card ("" when it is not one sentence).
func (c Card) SayText() string {
	var text string
	if json.Unmarshal(c.Say, &text) != nil {
		return ""
	}
	return text
}

// SayList is what the voice says, one after the other (a sentence alone or a list of them, as listen_mc may have).
func (c Card) SayList() []string {
	if text := c.SayText(); text != "" {
		return []string{text}
	}
	return c.SayPair()
}

// SayPair is the two words of a same_diff card.
func (c Card) SayPair() []string {
	var pair []string
	if json.Unmarshal(c.Say, &pair) != nil {
		return nil
	}
	return pair
}

// VerbParadigm holds the core inflections of a verb so learners never miss irregular or progressive forms.
type VerbParadigm struct {
	Base        string `json:"base,omitempty"`
	Past        string `json:"past,omitempty"`
	Participle  string `json:"participle,omitempty"`
	Ing         string `json:"ing,omitempty"`
	ThirdPerson string `json:"thirdPerson,omitempty"`
}

// TenseMatrix shows affirmative, negative, and question patterns for a verb tense/aspect or syntactic structure.
type TenseMatrix struct {
	Affirmative string `json:"affirmative,omitempty"`
	Negative    string `json:"negative,omitempty"`
	Question    string `json:"question,omitempty"`
}

// ContrastItem compares a structure against a competing alternative (Larsen-Freeman Use / SCOBA).
type ContrastItem struct {
	Other      string `json:"other"`
	Difference string `json:"difference"`
}

// DecisionMap materializes a SCOBA ("Quando usar X vs Y") so learners know which structure fits a real situation.
type DecisionMap struct {
	UseWhen      string         `json:"useWhen,omitempty"`
	ContrastWith []ContrastItem `json:"contrastWith,omitempty"`
}

// ItemMold is the class-specific pedagogical blueprint for Stage 0 (Fundação) and LearnCard.
type ItemMold struct {
	ClassLabel    string        `json:"classLabel,omitempty"`
	Subcategory   string        `json:"subcategory,omitempty"`
	RuleShort     string        `json:"ruleShort,omitempty"`
	Paradigm      *VerbParadigm `json:"paradigm,omitempty"`
	Matrix        *TenseMatrix  `json:"matrix,omitempty"`
	DecisionMap   *DecisionMap  `json:"decisionMap,omitempty"`
	Regency       string        `json:"regency,omitempty"`
	Morphology    string        `json:"morphology,omitempty"`
	Position      string        `json:"position,omitempty"`
	RegisterLevel string        `json:"registerLevel,omitempty"`
	TrapPtBr      string        `json:"trapPtBr,omitempty"`
}

// FoundationDrill is one guided full-sentence Callan drill:
// Gear 1 (inside Micro-Aula) shows StarterCue to guide first mouth feel;
// Gear 2 (spaced returns) is ear-only 2x spoken prompt with measured reaction latency.
type FoundationDrill struct {
	Gear         int      `json:"gear,omitempty"`        // 1 = guided inside Micro-Aula, 2 = spaced ear-only reflex
	Kind         string   `json:"kind"`                  // repeat | answer | contrast
	DirectionPt  string   `json:"directionPt,omitempty"` // e.g. "Negativa", "Afirmativa"
	StarterCue   string   `json:"starterCue,omitempty"`  // e.g. "No, she isn't..."
	PromptPt     string   `json:"promptPt"`
	PromptTarget string   `json:"promptTarget,omitempty"`
	Cue          string   `json:"cue,omitempty"`
	Target       string   `json:"target"`
	Accept       []string `json:"accept,omitempty"`
	Tokens       []string `json:"tokens,omitempty"`
}

// EarDrill powers Engine 2 (Ouvido Real): connected-speech dictation typed from scratch or surgical minimal-pair contrast.
type EarDrill struct {
	Kind            string   `json:"kind"` // dictation | contrast
	Say             string   `json:"say"`
	Accept          []string `json:"accept,omitempty"`
	ConnectedNotePt string   `json:"connectedNotePt,omitempty"`
	Pair            []string `json:"pair,omitempty"`
	TargetWord      string   `json:"targetWord,omitempty"`
	PhoneticTipPt   string   `json:"phoneticTipPt,omitempty"`
}

// EarWordDiff represents word-level feedback on a connected-speech dictation.
type EarWordDiff struct {
	Word     string `json:"word"`
	Expected string `json:"expected,omitempty"`
	Status   string `json:"status"` // ok | wrong | missing | extra
}

// ConversationTurn is one message inside a Live Multi-Turn Tutor Conversation (4-6 turns, up to 60 s audio/turn).
type ConversationTurn struct {
	Role         string `json:"role"` // tutor | learner
	Text         string `json:"text"`
	AudioText    string `json:"audioText,omitempty"`
	Channel      string `json:"channel,omitempty"` // speak | write
	DurationMs   int    `json:"durationMs,omitempty"`
	WPM          int    `json:"wpm,omitempty"`
	RecordingURL string `json:"recordingUrl,omitempty"`
	CreatedAt    string `json:"createdAt"`
}

// ConversationPreview describes a scheduled Live Multi-Turn Conversation step inside TutorSession.
type ConversationPreview struct {
	CEFR               string   `json:"cefr"`
	ScenarioPt         string   `json:"scenarioPt"`
	TargetItemIDs      []string `json:"targetItemIds"`
	RecommendedChannel string   `json:"recommendedChannel"` // speak | write
	MaxTurns           int      `json:"maxTurns"`
}

// ImmersionLine is one spoken line inside an i+1 continuous dialogue or micro-story.
type ImmersionLine struct {
	Speaker       string `json:"speaker,omitempty"`
	Text          string `json:"text"`
	TranslationPt string `json:"translationPt"`
}

// ImmersionStory powers Engine 4 (Imersão i+1 + Fala Contínua 45s -> 30s).
type ImmersionStory struct {
	ImmersionKey   string          `json:"immersionKey"`
	CEFR           string          `json:"cefr"`
	Title          string          `json:"title"`
	KnownRatio     float64         `json:"knownRatio"`
	FocusItemIDs   []string        `json:"focusItemIds"`
	Lines          []ImmersionLine `json:"lines"`
	RetellPromptPt string          `json:"retellPromptPt"`
	Round1Seconds  int             `json:"round1Seconds"`
	Round2Seconds  int             `json:"round2Seconds"`
}

// RealContextChallenge is an authentic everyday communicative scenario provoking 3-5 target structures
// without telling the learner which grammar rule to apply.
type RealContextChallenge struct {
	ID                 string   `json:"id,omitempty"`
	ChallengeKey       string   `json:"challengeKey,omitempty"`
	VariantGroup       string   `json:"variantGroup,omitempty"`
	Stage              int      `json:"stage,omitempty"`
	CEFR               string   `json:"cefr,omitempty"`
	RecommendedChannel string   `json:"recommendedChannel,omitempty"` // write | speak
	SituationPt        string   `json:"situationPt"`
	PromptText         string   `json:"promptText"`
	PromptAudio        string   `json:"promptAudio,omitempty"`
	TargetItemIDs      []string `json:"targetItemIds"`
	ExpectedConcepts   []string `json:"expectedConcepts,omitempty"`
	SampleAnswer       string   `json:"sampleAnswer,omitempty"`
}

// StructureState tracks honest dual-channel mastery (Write AND Speak in real context), 4h Critical Priority, and FSRS-6 state.
type StructureState struct {
	ItemID           string  `json:"itemId"`
	RoadmapNodeID    string  `json:"roadmapNodeId,omitempty"`
	Status           string  `json:"status"`             // unseen | acquiring | partial | mastered | regressed
	Priority         string  `json:"priority,omitempty"` // normal | high | critical
	FoundationSeenAt *string `json:"foundationSeenAt,omitempty"`
	WrittenProven    bool    `json:"writtenProven"`
	WrittenProvenAt  *string `json:"writtenProvenAt,omitempty"`
	SpokenProven     bool    `json:"spokenProven"`
	SpokenProvenAt   *string `json:"spokenProvenAt,omitempty"`
	CallanM2Proven   bool    `json:"callanM2Proven"`
	EarProven        bool    `json:"earProven"`
	DiscourseProven  bool    `json:"discourseProven"`
	LastReactionMs   int     `json:"lastReactionMs,omitempty"`
	LastDrillIdx     int     `json:"lastDrillIdx"`
	FSRSState        string  `json:"fsrsState"`
	Stability        float64 `json:"stability"`
	Difficulty       float64 `json:"difficulty"`
	DueAt            *string `json:"dueAt,omitempty"`
	LastReviewAt     *string `json:"lastReviewAt,omitempty"`
	ScheduledDays    int     `json:"scheduledDays"`
	Reps             int     `json:"reps"`
	Lapses           int     `json:"lapses"`
	ConsecutiveFails int     `json:"consecutiveFails"`
	LastUnexpectedAt *string `json:"lastUnexpectedAt,omitempty"`
	LastTransition   string  `json:"lastTransition,omitempty"`
	LastTransitionAt *string `json:"lastTransitionAt,omitempty"`
}

// TutorPreferences holds the learner's Configurações › Idiomas settings.
type TutorPreferences struct {
	DailyGoalMinutes int    `json:"dailyGoalMinutes"`
	FoundationPace   string `json:"foundationPace"` // normal | fast_2x
	FoundationMode   string `json:"foundationMode"` // mixed | oral_only
	HandsFree        bool   `json:"handsFree"`
}

// TextXRay summarizes the 2-day cutoff classification of a text's structures against the learner's history.
type TextXRay struct {
	FreshCovered     int `json:"freshCovered"`     // due > 2 days ahead (covered)
	ImmediateReview  int `json:"immediateReview"`  // studied, due now or within <= 2 days
	NewForFoundation int `json:"newForFoundation"` // unseen -> Stage 0 Fundação
}

// Item is one thing learned from the text, classified in 2-level taxonomy with class-specific mold.
type Item struct {
	Area             string            `json:"area"`
	Kind             string            `json:"kind"`
	Axis             string            `json:"axis,omitempty"`
	Subcategory      string            `json:"subcategory,omitempty"`
	RoadmapNodeID    string            `json:"roadmapNodeId,omitempty"`
	Stage            int               `json:"stage,omitempty"`
	Source           string            `json:"source,omitempty"`
	Label            string            `json:"label"`
	Say              string            `json:"say,omitempty"`
	Meaning          string            `json:"meaning"`
	Word             string            `json:"word,omitempty"`
	Pattern          string            `json:"pattern,omitempty"`
	Core             string            `json:"core,omitempty"`
	Expl             string            `json:"expl,omitempty"`
	Ex               []string          `json:"ex,omitempty"`
	Needs            []string          `json:"needs,omitempty"`
	Facets           map[string]string `json:"facets,omitempty"`
	Mold             *ItemMold         `json:"mold,omitempty"`
	FoundationDrills []FoundationDrill `json:"foundationDrills,omitempty"`
	Test             []Card            `json:"test"`
}

// Items keeps the items in the order they came (their position in the text).
type Items struct {
	Keys []string
	ByID map[string]Item
}

func (items *Items) UnmarshalJSON(raw []byte) error {
	decoder := json.NewDecoder(bytes.NewReader(raw))
	start, err := decoder.Token()
	if err != nil {
		return err
	}
	if delim, ok := start.(json.Delim); !ok || delim != '{' {
		return errors.New("items is not an object")
	}
	items.Keys, items.ByID = nil, map[string]Item{}
	for decoder.More() {
		key, err := decoder.Token()
		if err != nil {
			return err
		}
		id, _ := key.(string)
		var item Item
		if err := decoder.Decode(&item); err != nil {
			return err
		}
		if _, seen := items.ByID[id]; !seen {
			items.Keys = append(items.Keys, id)
		}
		items.ByID[id] = item
	}
	_, err = decoder.Token()
	return err
}

func (items Items) MarshalJSON() ([]byte, error) {
	var out bytes.Buffer
	out.WriteByte('{')
	for n, id := range items.Keys {
		if n > 0 {
			out.WriteByte(',')
		}
		key, _ := json.Marshal(id)
		value, err := json.Marshal(items.ByID[id])
		if err != nil {
			return nil, err
		}
		out.Write(key)
		out.WriteByte(':')
		out.Write(value)
	}
	out.WriteByte('}')
	return out.Bytes(), nil
}

// Add puts an item at the end (or replaces the one with the same id, in its place).
func (items *Items) Add(id string, item Item) {
	if items.ByID == nil {
		items.ByID = map[string]Item{}
	}
	if _, seen := items.ByID[id]; !seen {
		items.Keys = append(items.Keys, id)
	}
	items.ByID[id] = item
}

// Content is what the generation gives for a text: its items, surgical practice, real-context challenges, context and equivalences.
type Content struct {
	Lines        []string   `json:"lines"`
	Equivalences [][]string `json:"equivalences"`
	// Reuse are the ready items (shared by everyone, in R2) the piece uses: the AI only names them, never writes them again
	Reuse      []string               `json:"reuse,omitempty"`
	Items      Items                  `json:"items"`
	Practice   []Card                 `json:"practice"`
	Challenges []RealContextChallenge `json:"challenges,omitempty"`
	Context    []Card                 `json:"context"`
}
