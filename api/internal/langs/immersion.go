package langs

import (
	"context"
	"crypto/sha1"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/regyeduardo/study-helper/api/internal/ai"
	"github.com/regyeduardo/study-helper/api/internal/speech"
)

// ImmersionAssessRequest submits one continuous speech round (45 s -> 30 s) on an i+1 Immersion story.
type ImmersionAssessRequest struct {
	UserID       string `json:"-"`
	Language     string `json:"-"`
	ImmersionKey string `json:"immersionKey"`
	Round        int    `json:"round"` // 1 (45s) | 2 (30s)
	PreviousWPM  int    `json:"previousWpm"`
	Transcript   string `json:"transcript"`
	Audio        []byte `json:"-"`
}

// ImmersionAssessResponse returns speaking rate (WPM), compression fluency delta, and natural coaching.
type ImmersionAssessResponse struct {
	Round            int      `json:"round"`
	Pass             bool     `json:"pass"`
	Transcript       string   `json:"transcript"`
	DurationMs       int      `json:"durationMs"`
	WordCount        int      `json:"wordCount"`
	WPM              int      `json:"wpm"`
	WPMDelta         int      `json:"wpmDelta"`
	RecordingURL     string   `json:"recordingUrl,omitempty"`
	FeedbackPt       string   `json:"feedbackPt"`
	NaturalModel     string   `json:"naturalModel,omitempty"`
	UsedFocusItemIDs []string `json:"usedFocusItemIds"`
}

// ImmersionEngine powers Engine 4: Comprehensible Input i+1 (~95% known + ~5% acquiring)
// followed by 45s -> 30s time-compressed continuous speech (Nation's 4/3/2 adapted).
type ImmersionEngine struct {
	DB     *sql.DB
	AI     Chatter
	Models []ai.Model
	Speech *speech.Assessor
	Now    func() time.Time
}

func (e *ImmersionEngine) now() time.Time {
	if e != nil && e.Now != nil {
		return e.Now()
	}
	return time.Now().UTC()
}

func immersionGlobalKey(code, cefr string, focusIDs []string) string {
	sorted := append([]string{}, focusIDs...)
	sort.Strings(sorted)
	raw := strings.ToLower(strings.TrimSpace(code)) + "|" + strings.ToUpper(strings.TrimSpace(cefr)) + "|" + strings.Join(sorted, ",")
	sum := sha1.Sum([]byte(raw))
	return hex.EncodeToString(sum[:10])
}

// GetOrCreateImmersion returns a cached or newly generated 6-8 line i+1 dialogue/micro-story
// strictly restricted to already-taught structures (Hard Prerequisite Gate).
func (e *ImmersionEngine) GetOrCreateImmersion(ctx context.Context, user, code string, requestedFocus []string) (ImmersionStory, error) {
	if e == nil || e.DB == nil {
		return ImmersionStory{}, ErrNotFound
	}
	code = strings.ToLower(strings.TrimSpace(code))
	l, err := language(e.DB, user, code)
	if err != nil {
		return ImmersionStory{}, err
	}
	allItems, err := loadAllUserItems(e.DB, user, l.Code)
	if err != nil {
		return ImmersionStory{}, err
	}
	allStates, err := LoadStructureStates(e.DB, user, l.Code, nil)
	if err != nil {
		return ImmersionStory{}, err
	}

	focusIDs := make([]string, 0, 3)
	seen := map[string]bool{}
	for _, id := range requestedFocus {
		id = strings.TrimSpace(id)
		if st, ok := allStates[id]; ok && st.FoundationSeenAt != nil && !seen[id] {
			if _, exists := allItems.ByID[id]; exists {
				seen[id] = true
				focusIDs = append(focusIDs, id)
			}
		}
	}
	if len(focusIDs) == 0 {
		for _, id := range allItems.Keys {
			if len(focusIDs) >= 2 {
				break
			}
			if st, ok := allStates[id]; ok && st.FoundationSeenAt != nil && !seen[id] {
				seen[id] = true
				focusIDs = append(focusIDs, id)
			}
		}
	}
	if len(focusIDs) == 0 {
		return ImmersionStory{}, ErrInvalidAnswer
	}

	now := e.now()
	rm, _ := GetRoadmap(e.DB, user, l.Code, now)
	cefr := rm.EstimatedCEFR
	if cefr == "" {
		cefr = "A1"
	}

	key := immersionGlobalKey(l.Code, cefr, focusIDs)
	var cachedRaw string
	if e.DB.QueryRow(`SELECT payload_json FROM lang_global_immersions WHERE language = ? AND immersion_key = ?`, l.Code, key).Scan(&cachedRaw) == nil {
		var story ImmersionStory
		if json.Unmarshal([]byte(cachedRaw), &story) == nil && len(story.Lines) > 0 {
			story.ImmersionKey = key
			return story, nil
		}
	}

	focusDescs := make([]string, 0, len(focusIDs))
	for _, fid := range focusIDs {
		it := allItems.ByID[fid]
		focusDescs = append(focusDescs, fmt.Sprintf("- %s: %s (%s)", fid, it.Label, it.Meaning))
	}

	var genOut struct {
		Title          string          `json:"title"`
		RetellPromptPt string          `json:"retellPromptPt"`
		Lines          []ImmersionLine `json:"lines"`
	}
	if e.AI != nil && len(e.Models) > 0 {
		prompt := fmt.Sprintf(`IMMERSION_GENERATE
Write an engaging 6-line everyday dialogue or micro-story in %s (%s, CEFR %s) following Comprehensible Input i+1 (~95%% simple high-frequency known base + ~5%% focus structures):
Focus structures:
%s

Respond ONLY with JSON:
{
  "title": "Título curto em português",
  "retellPromptPt": "Instrução curta em português pedindo para recontar o que aconteceu e dar uma opinião com suas próprias palavras.",
  "lines": [
    {"speaker": "Ana", "text": "Natural line in %s.", "translationPt": "Tradução natural em português."}
  ]
}`, l.Name, l.Code, cefr, strings.Join(focusDescs, "\n"), l.Name)

		callCtx := WithContextMeta(ctx, user, "immersion")
		for _, m := range e.Models {
			var (
				raw string
				err error
			)
			if sc, ok := e.AI.(SystemChatter); ok {
				raw, err = sc.ChatSystem(callCtx, m, "", prompt, true)
			} else {
				raw, err = e.AI.Chat(callCtx, m, prompt, true)
			}
			if err == nil && extractJSONObject(raw, &genOut) == nil && len(genOut.Lines) >= 4 {
				break
			}
		}
	}

	if len(genOut.Lines) == 0 {
		// Deterministic fallback built from the focus items' own taught examples when offline.
		genOut.Title = "Cena cotidiana em ritmo natural"
		genOut.RetellPromptPt = "Conte com suas próprias palavras a situação abaixo em voz alta, primeiro em 45 s e depois de forma mais enxuta e fluida em 30 s."
		for _, fid := range focusIDs {
			it := allItems.ByID[fid]
			for _, ex := range it.Ex {
				parts := strings.SplitN(ex, " = ", 2)
				tr := it.Meaning
				if len(parts) == 2 {
					tr = strings.TrimSpace(parts[1])
				}
				genOut.Lines = append(genOut.Lines, ImmersionLine{
					Speaker:       "Tutor",
					Text:          strings.TrimSpace(parts[0]),
					TranslationPt: tr,
				})
			}
		}
		for len(genOut.Lines) < 6 {
			it := allItems.ByID[focusIDs[0]]
			s := strings.TrimSpace(it.Say)
			if s == "" {
				s = it.Label
			}
			genOut.Lines = append(genOut.Lines, ImmersionLine{
				Speaker:       "Tutor",
				Text:          s,
				TranslationPt: it.Meaning,
			})
		}
	}

	story := ImmersionStory{
		ImmersionKey:   key,
		CEFR:           cefr,
		Title:          strings.TrimSpace(genOut.Title),
		KnownRatio:     0.95,
		FocusItemIDs:   focusIDs,
		Lines:          genOut.Lines,
		RetellPromptPt: strings.TrimSpace(genOut.RetellPromptPt),
		Round1Seconds:  45,
		Round2Seconds:  30,
	}
	focusJSON, _ := json.Marshal(focusIDs)
	payloadJSON, _ := json.Marshal(story)
	_, _ = e.DB.Exec(`INSERT INTO lang_global_immersions (language, immersion_key, cefr, focus_items_json, payload_json, created_at)
		VALUES (?, ?, ?, ?, ?, ?)
		ON CONFLICT (language, immersion_key) DO UPDATE SET payload_json = excluded.payload_json`,
		l.Code, key, cefr, string(focusJSON), string(payloadJSON), Stamp(now))
	return story, nil
}

// AssessRound grades one 45s or 30s time-compressed speech round, measuring WPM fluency gain and marking discourse_proven.
func (e *ImmersionEngine) AssessRound(ctx context.Context, req ImmersionAssessRequest) (ImmersionAssessResponse, error) {
	if e == nil || e.DB == nil {
		return ImmersionAssessResponse{}, ErrNotFound
	}
	code := strings.ToLower(strings.TrimSpace(req.Language))
	round := req.Round
	if round != 2 {
		round = 1
	}

	var story ImmersionStory
	var rawStory string
	if err := e.DB.QueryRow(`SELECT payload_json FROM lang_global_immersions WHERE language = ? AND immersion_key = ?`, code, strings.TrimSpace(req.ImmersionKey)).Scan(&rawStory); err != nil {
		return ImmersionAssessResponse{}, ErrNotFound
	}
	_ = json.Unmarshal([]byte(rawStory), &story)

	transcript := strings.TrimSpace(req.Transcript)
	var durationMs, wordCount, wpm int
	var recURL string
	if len(req.Audio) > 0 {
		if e.Speech == nil {
			return ImmersionAssessResponse{}, ai.ErrNoKey
		}
		tr, err := e.Speech.TranscribeLong(WithContextMeta(ctx, req.UserID, "speech_assess"), req.UserID, code, req.ImmersionKey, req.Audio, speech.MaxLongAudioSeconds)
		if err != nil {
			return ImmersionAssessResponse{}, err
		}
		if strings.TrimSpace(tr.Transcript) != "" {
			transcript = strings.TrimSpace(tr.Transcript)
		}
		durationMs = tr.DurationMs
		wordCount = tr.WordCount
		wpm = tr.WPM
		recURL = tr.RecordingURL
	} else if transcript != "" {
		wordCount = len(strings.Fields(transcript))
		targetSec := 45
		if round == 2 {
			targetSec = 30
		}
		durationMs = targetSec * 1000
		wpm = (wordCount * 60) / targetSec
	}
	if transcript == "" {
		return ImmersionAssessResponse{}, ErrResponseRequired
	}

	wpmDelta := 0
	if round == 2 && req.PreviousWPM > 0 {
		wpmDelta = wpm - req.PreviousWPM
	}

	out := ImmersionAssessResponse{
		Round:            round,
		Pass:             wordCount >= 6,
		Transcript:       transcript,
		DurationMs:       durationMs,
		WordCount:        wordCount,
		WPM:              wpm,
		WPMDelta:         wpmDelta,
		RecordingURL:     recURL,
		FeedbackPt:       "Ótimo ritmo! Agora comprima a mesma ideia em 30 segundos mantendo a clareza.",
		UsedFocusItemIDs: story.FocusItemIDs,
	}
	if round == 2 {
		out.FeedbackPt = fmt.Sprintf("Excelente compressão de fluência (%d palavras/min)!", wpm)
	}

	if e.AI != nil && len(e.Models) > 0 {
		var aiOut struct {
			Pass             bool     `json:"pass"`
			FeedbackPt       string   `json:"feedbackPt"`
			NaturalModel     string   `json:"naturalModel"`
			UsedFocusItemIDs []string `json:"usedFocusItemIds"`
		}
		var storyText strings.Builder
		for _, ln := range story.Lines {
			fmt.Fprintf(&storyText, "%s: %s\n", ln.Speaker, ln.Text)
		}
		prompt := fmt.Sprintf(`IMMERSION_ASSESS
Evaluate a Brazilian learner's continuous spoken retelling (Round %d, %d WPM) of this %s dialogue:
%s
Focus structures: %s
Learner speech transcript: %q

Respond ONLY with JSON:
{"pass": true, "feedbackPt": "Feedback curto e prático em português.", "naturalModel": "Natural 2-sentence retelling model in the target language.", "usedFocusItemIds": %s}`,
			round, wpm, code, storyText.String(), strings.Join(story.FocusItemIDs, ", "), transcript, mustJSON(story.FocusItemIDs))

		callCtx := WithContextMeta(ctx, req.UserID, "immersion")
		for _, m := range e.Models {
			raw, err := e.AI.Chat(callCtx, m, prompt, true)
			if err == nil && extractJSONObject(raw, &aiOut) == nil {
				out.Pass = aiOut.Pass
				if strings.TrimSpace(aiOut.FeedbackPt) != "" {
					out.FeedbackPt = strings.TrimSpace(aiOut.FeedbackPt)
				}
				out.NaturalModel = strings.TrimSpace(aiOut.NaturalModel)
				if len(aiOut.UsedFocusItemIDs) > 0 {
					out.UsedFocusItemIDs = aiOut.UsedFocusItemIDs
				}
				break
			}
		}
	}

	if round == 2 && out.Pass {
		at := Stamp(e.now())
		for _, fid := range out.UsedFocusItemIDs {
			_, _ = e.DB.Exec(`UPDATE lang_structure_state SET discourse_proven = 1, updated_at = ?
				WHERE user_id = ? AND language = ? AND item_id = ?`, at, req.UserID, code, fid)
		}
	}
	return out, nil
}

func mustJSON(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}
