package langs

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/regyeduardo/study-helper/api/internal/ai"
	"github.com/regyeduardo/study-helper/api/internal/speech"
)

var (
	ErrResponseRequired = errors.New("response_required")
	ErrInvalidChannel   = errors.New("invalid_channel")
)

// AssessContextRequest is sent to ContextAssessor.Assess for written or spoken Real Context Challenges.
type AssessContextRequest struct {
	UserID       string `json:"-"`
	Language     string `json:"-"`
	ChallengeID  string `json:"challengeId"`
	ChallengeKey string `json:"challengeKey"`
	Channel      string `json:"channel"` // write | speak
	Response     string `json:"response"`
	Unexpected   bool   `json:"unexpected"`
	Audio        []byte `json:"-"`
}

// ContextItemResult is the strict verdict for one target structure inside a Real Context Challenge.
type ContextItemResult struct {
	ItemID        string `json:"itemId"`
	Passed        bool   `json:"passed"`
	Avoided       bool   `json:"avoided"`
	FeedbackPt    string `json:"feedbackPt"`
	NewStatus     string `json:"newStatus"`
	WrittenProven bool   `json:"writtenProven"`
	SpokenProven  bool   `json:"spokenProven"`
	DueAt         string `json:"dueAt"`
}

// AssessContextResponse is returned by POST /v1/languages/{code}/assess-context.
type AssessContextResponse struct {
	Pass               bool                   `json:"pass"`
	Channel            string                 `json:"channel"`
	Transcript         string                 `json:"transcript"`
	OverallFeedbackPt  string                 `json:"overallFeedbackPt"`
	Correction         string                 `json:"correction"`
	ItemResults        []ContextItemResult    `json:"itemResults"`
	FireCredited       []string               `json:"fireCredited"`
	RoadmapChanges     []RoadmapChange        `json:"roadmapChanges"`
	RemediationItemIDs []string               `json:"remediationItemIds"`
	Speech             *speech.AssessResponse `json:"speech,omitempty"`
}

// ContextAssessor evaluates spontaneous learner responses in real everyday scenarios using
// AI structural/pragmatic grading + optional pronunciation proofs + dual-channel mastery + FIRe.
type ContextAssessor struct {
	DB      *sql.DB
	AI      Chatter
	Models  []ai.Model
	Speech  *speech.Assessor
	Catalog *Catalog
	Now     func() time.Time
}

const contextAssessorSystemPrompt = `You are a strict, honest, encouraging language tutor evaluating a Brazilian learner's spontaneous response to a real-world communicative scenario.
Your job is NOT to be lenient: true fluency requires accurate grammar, tense/aspect choice, verbal regency/prepositions, semantics, and natural appropriateness in context.

RULES:
1. Evaluate EACH target structure independently.
2. Mark "passed": true ONLY if the learner genuinely and accurately USED that target structure in their response with correct form, tense/aspect, preposition/regency, and meaning for the situation.
3. If the learner wrote a grammatically valid sentence that AVOIDED using a target structure (esquiva), mark "passed": false, "avoided": true, and explain in Portuguese how to include that structure naturally.
4. If the learner attempted a target structure with an error (wrong tense, missing preposition, wrong word order, wrong meaning), mark "passed": false, "avoided": false, explain clearly in Brazilian Portuguese why it was wrong, and provide a natural corrected version in "correction".
5. Respond with ONE valid JSON object ONLY (no prose around it):
{
  "pass": true,
  "overallFeedbackPt": "Feedback claro e objetivo em português.",
  "correction": "Versão natural corrigida no idioma estudado (ou string vazia se já estiver perfeita).",
  "items": [
    {
      "itemId": "<exact itemId>",
      "passed": true,
      "avoided": false,
      "feedbackPt": "Explicação curta e específica em português."
    }
  ]
}`

type aiContextVerdict struct {
	Pass              bool   `json:"pass"`
	OverallFeedbackPt string `json:"overallFeedbackPt"`
	Correction        string `json:"correction"`
	Items             []struct {
		ItemID     string `json:"itemId"`
		Passed     bool   `json:"passed"`
		Avoided    bool   `json:"avoided"`
		FeedbackPt string `json:"feedbackPt"`
	} `json:"items"`
}

// Assess evaluates a Real Context Challenge response, updates dual-channel mastery, propagates FIRe credit,
// updates the Canonical Roadmap (progression or regression), and rotates scenarios > 30 min on failure.
func (a *ContextAssessor) Assess(ctx context.Context, req AssessContextRequest) (AssessContextResponse, error) {
	code := strings.ToLower(strings.TrimSpace(req.Language))
	channel := strings.ToLower(strings.TrimSpace(req.Channel))
	if channel == "" {
		channel = "write"
	}
	if channel != "write" && channel != "speak" {
		return AssessContextResponse{}, ErrInvalidChannel
	}
	now := time.Now().UTC()
	if a.Now != nil {
		now = a.Now()
	}

	// Resolve the Real Context Challenge from user link or global catalog.
	cat := a.Catalog
	if cat == nil && a.DB != nil {
		cat = NewCatalog(a.DB, nil)
	}
	chKey := strings.TrimSpace(req.ChallengeKey)
	if chKey == "" && strings.TrimSpace(req.ChallengeID) != "" && a.DB != nil {
		_ = a.DB.QueryRow(`SELECT challenge_key FROM lang_user_challenges WHERE id = ? AND user_id = ?`, req.ChallengeID, req.UserID).Scan(&chKey)
	}
	ch, ok := cat.GetChallenge(code, chKey)
	if !ok {
		return AssessContextResponse{}, ErrNotFound
	}

	transcript := strings.TrimSpace(req.Response)
	var speechRes *speech.AssessResponse
	if channel == "speak" && len(req.Audio) > 0 && a.Speech != nil {
		expected := ch.SampleAnswer
		if expected == "" {
			expected = ch.PromptText
		}
		assessed, err := a.Speech.Assess(WithContextMeta(ctx, req.UserID, "speech_assess"), speech.AssessRequest{
			UserID:   req.UserID,
			Lang:     code,
			CardID:   ch.ChallengeKey,
			Expected: expected,
			Audio:    req.Audio,
		})
		if err != nil {
			return AssessContextResponse{}, err
		}
		speechRes = &assessed
		if strings.TrimSpace(assessed.Transcript) != "" {
			transcript = strings.TrimSpace(assessed.Transcript)
		}
	}
	if transcript == "" {
		return AssessContextResponse{}, ErrResponseRequired
	}
	if a.AI == nil || len(a.Models) == 0 {
		return AssessContextResponse{}, ai.ErrNoKey
	}

	// Load target item metadata so the AI evaluator checks the exact structures cleanly.
	targetDescs := make([]string, 0, len(ch.TargetItemIDs))
	itemMap := map[string]Item{}
	if a.DB != nil {
		allItems, _ := loadAllUserItems(a.DB, req.UserID, code)
		for _, tid := range ch.TargetItemIDs {
			if it, found := allItems.ByID[tid]; found {
				itemMap[tid] = it
				targetDescs = append(targetDescs, fmt.Sprintf("- %s | %s (%s · %s): %s", tid, it.Label, AxisLabel(it.Axis), it.Subcategory, it.Meaning))
			} else {
				targetDescs = append(targetDescs, fmt.Sprintf("- %s", tid))
			}
		}
	}

	lName := code
	if kl, ok := Known[code]; ok {
		lName = kl.Name
	}
	var userPrompt strings.Builder
	fmt.Fprintf(&userPrompt, "Language: %s (%s)\nChannel: %s\nSituation (PT): %s\nPrompt (%s): %s\n",
		lName, code, channel, ch.SituationPt, lName, ch.PromptText)
	if ch.SampleAnswer != "" {
		fmt.Fprintf(&userPrompt, "Reference natural answer: %s\n", ch.SampleAnswer)
	}
	fmt.Fprintf(&userPrompt, "Target structures to verify:\n%s\n\nLearner response: %q\n", strings.Join(targetDescs, "\n"), transcript)

	evalCtx := WithContextMeta(ctx, req.UserID, "context_assess")
	var verdict aiContextVerdict
	var lastErr error = ai.ErrProviderDown
	for _, model := range a.Models {
		var raw string
		var err error
		if sc, ok := a.AI.(SystemChatter); ok {
			raw, err = sc.ChatSystem(evalCtx, model, contextAssessorSystemPrompt, userPrompt.String(), true)
		} else {
			raw, err = a.AI.Chat(evalCtx, model, contextAssessorSystemPrompt+"\n\n"+userPrompt.String(), true)
		}
		if err != nil {
			lastErr = err
			continue
		}
		if err := extractJSONObject(raw, &verdict); err != nil {
			lastErr = err
			continue
		}
		lastErr = nil
		break
	}
	if lastErr != nil {
		return AssessContextResponse{}, lastErr
	}

	// Combine pronunciation proof when spoken: a failed pronunciation never falsely passes spoken mastery.
	pronunciationFailed := channel == "speak" && speechRes != nil && speechRes.Pass != nil && !*speechRes.Pass
	verdictByItem := map[string]struct {
		passed, avoided bool
		feedback        string
	}{}
	for _, iv := range verdict.Items {
		verdictByItem[iv.ItemID] = struct {
			passed, avoided bool
			feedback        string
		}{passed: iv.Passed && !pronunciationFailed, avoided: iv.Avoided, feedback: strings.TrimSpace(iv.FeedbackPt)}
	}

	out := AssessContextResponse{
		Pass:               verdict.Pass && !pronunciationFailed,
		Channel:            channel,
		Transcript:         transcript,
		OverallFeedbackPt:  strings.TrimSpace(verdict.OverallFeedbackPt),
		Correction:         strings.TrimSpace(verdict.Correction),
		ItemResults:        make([]ContextItemResult, 0, len(ch.TargetItemIDs)),
		FireCredited:       []string{},
		RoadmapChanges:     []RoadmapChange{},
		RemediationItemIDs: []string{},
		Speech:             speechRes,
	}
	if pronunciationFailed && out.OverallFeedbackPt == "" {
		out.OverallFeedbackPt = "A estrutura estava próxima, mas a pronúncia precisa de ajuste para validar a fala."
	}

	at := Stamp(now)
	existingStates, _ := LoadStructureStates(a.DB, req.UserID, code, ch.TargetItemIDs)
	needsMap, _ := needsOf(a.DB, req.UserID, code)
	allPassed := true
	passedItems := []string{}
	failedItems := []string{}
	creditedSet := map[string]bool{}

	for _, tid := range ch.TargetItemIDs {
		iv, found := verdictByItem[tid]
		if !found {
			iv.passed = out.Pass
			iv.feedback = out.OverallFeedbackPt
		}
		if !iv.passed {
			allPassed = false
		}
		cur := existingStates[tid]
		nodeID := cur.RoadmapNodeID
		if nodeID == "" {
			if it, ok := itemMap[tid]; ok {
				nodeID = ResolveRoadmapNode(code, it)
			}
		}

		written := cur.WrittenProven
		spoken := cur.SpokenProven
		writtenAt := cur.WrittenProvenAt
		spokenAt := cur.SpokenProvenAt
		fails := cur.ConsecutiveFails
		lapses := cur.Lapses
		reps := cur.Reps + 1
		stability := cur.Stability
		schedDays := cur.ScheduledDays
		nextStatus := cur.Status
		if nextStatus == "" {
			nextStatus = StatusUnseen
		}
		var nextDue string
		fsrsState := "review"
		lastTrans := ""

		if iv.passed && !iv.avoided {
			passedItems = append(passedItems, tid)
			fails = 0
			if channel == "write" {
				written = true
				w := at
				writtenAt = &w
			} else {
				spoken = true
				s := at
				spokenAt = &s
			}
			if stability < 1 {
				stability = 1
			} else {
				stability *= 2.2
			}
			if schedDays < 1 {
				schedDays = 1
			} else {
				schedDays = int(float64(schedDays)*2.1 + 1)
			}
			if schedDays > 180 {
				schedDays = 180
			}
			nextDue = Stamp(now.Add(time.Duration(schedDays) * 24 * time.Hour))
			if written && spoken {
				if nextStatus != StatusMastered {
					lastTrans = "promoted"
				}
				nextStatus = StatusMastered
			} else {
				if nextStatus == StatusUnseen || nextStatus == StatusAcquiring || nextStatus == StatusRegressed {
					lastTrans = "promoted"
				}
				if nextStatus != StatusMastered {
					nextStatus = StatusPartial
				}
			}
		} else {
			failedItems = append(failedItems, tid)
			nextDue = Stamp(now.Add(MinReviewDelay)) // strict > 30 min floor!
			fsrsState = "relearning"
			if !iv.avoided {
				fails++
				lapses++
				out.RemediationItemIDs = append(out.RemediationItemIDs, tid)
				if cur.Status == StatusMastered || (req.Unexpected && cur.Status == StatusPartial) {
					nextStatus = StatusRegressed
					lastTrans = "regressed"
				} else if nextStatus == StatusUnseen {
					nextStatus = StatusAcquiring
				}
			} else if nextStatus == StatusUnseen {
				nextStatus = StatusAcquiring
			}
		}

		var wInt, sInt int
		if written {
			wInt = 1
		}
		if spoken {
			sInt = 1
		}
		var unexpAt, transAt any
		if req.Unexpected {
			unexpAt = at
		}
		if lastTrans != "" {
			transAt = at
		}
		_, _ = a.DB.Exec(`INSERT INTO lang_structure_state
			(user_id, language, item_id, roadmap_node_id, status, written_proven, written_proven_at, spoken_proven, spoken_proven_at,
			 fsrs_state, stability, difficulty, due_at, last_review_at, scheduled_days, reps, lapses, consecutive_fails,
			 last_unexpected_at, last_transition, last_transition_at, updated_at)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
			ON CONFLICT (user_id, language, item_id) DO UPDATE SET
				roadmap_node_id = COALESCE(NULLIF(excluded.roadmap_node_id, ''), lang_structure_state.roadmap_node_id),
				status = excluded.status,
				written_proven = excluded.written_proven,
				written_proven_at = COALESCE(excluded.written_proven_at, lang_structure_state.written_proven_at),
				spoken_proven = excluded.spoken_proven,
				spoken_proven_at = COALESCE(excluded.spoken_proven_at, lang_structure_state.spoken_proven_at),
				fsrs_state = excluded.fsrs_state,
				stability = excluded.stability,
				due_at = excluded.due_at,
				last_review_at = excluded.last_review_at,
				scheduled_days = excluded.scheduled_days,
				reps = excluded.reps,
				lapses = excluded.lapses,
				consecutive_fails = excluded.consecutive_fails,
				last_unexpected_at = COALESCE(excluded.last_unexpected_at, lang_structure_state.last_unexpected_at),
				last_transition = CASE WHEN excluded.last_transition != '' THEN excluded.last_transition ELSE lang_structure_state.last_transition END,
				last_transition_at = CASE WHEN excluded.last_transition != '' THEN excluded.last_transition_at ELSE lang_structure_state.last_transition_at END,
				updated_at = excluded.updated_at`,
			req.UserID, code, tid, nodeID, nextStatus, wInt, ptrVal(writtenAt), sInt, ptrVal(spokenAt),
			fsrsState, stability, 5.0, nextDue, at, schedDays, reps, lapses, fails,
			unexpAt, lastTrans, transAt, at)

		if nodeID != "" {
			if rc, err := UpdateRoadmapNode(a.DB, req.UserID, code, nodeID, nextStatus, iv.passed && !iv.avoided, now); err == nil && rc != nil {
				out.RoadmapChanges = append(out.RoadmapChanges, *rc)
			}
		}

		out.ItemResults = append(out.ItemResults, ContextItemResult{
			ItemID:        tid,
			Passed:        iv.passed,
			Avoided:       iv.avoided,
			FeedbackPt:    iv.feedback,
			NewStatus:     nextStatus,
			WrittenProven: written,
			SpokenProven:  spoken,
			DueAt:         nextDue,
		})
	}
	out.Pass = allPassed && !pronunciationFailed

	// FIRe (Fractional Implicit Repetition): propagate schedule credit to prerequisites of passed structures.
	for _, pid := range passedItems {
		for _, dep := range needsMap[pid] {
			if creditedSet[dep] {
				continue
			}
			if extendPrerequisiteFIRe(a.DB, req.UserID, code, dep, now) {
				creditedSet[dep] = true
				out.FireCredited = append(out.FireCredited, dep)
			}
		}
	}

	// Update user challenge record & rotate to an alternate scenario on failure (> 30 min later).
	if strings.TrimSpace(req.ChallengeID) != "" && a.DB != nil {
		fbJSON, _ := json.Marshal(out)
		nextChStatus := "pending"
		nextChDue := Stamp(now.Add(MinReviewDelay))
		nextChKey := ch.ChallengeKey
		if out.Pass {
			allDualDone := true
			for _, ir := range out.ItemResults {
				if !ir.WrittenProven || !ir.SpokenProven {
					allDualDone = false
					break
				}
			}
			if allDualDone {
				nextChStatus = "completed"
				nextChDue = Stamp(now.Add(7 * 24 * time.Hour))
			} else if channel == "write" {
				nextChStatus = "written_done"
				nextChDue = Stamp(now.Add(24 * time.Hour))
			} else {
				nextChStatus = "spoken_done"
				nextChDue = Stamp(now.Add(24 * time.Hour))
			}
		} else {
			if alt, found := cat.FindAlternateChallenge(code, ch.ChallengeKey, failedItems); found {
				nextChKey = alt.ChallengeKey
			}
		}
		_, _ = a.DB.Exec(`UPDATE lang_user_challenges
			SET challenge_key = ?, status = ?, due_at = ?, attempts = attempts + 1, last_channel = ?, last_response = ?, last_feedback_json = ?, updated_at = ?
			WHERE id = ? AND user_id = ?`,
			nextChKey, nextChStatus, nextChDue, channel, transcript, string(fbJSON), at, req.ChallengeID, req.UserID)
	}

	return out, nil
}

func ptrVal(s *string) any {
	if s == nil || *s == "" {
		return nil
	}
	return *s
}

// extendPrerequisiteFIRe applies fractional implicit repetition credit to an already-partial/mastered prerequisite.
func extendPrerequisiteFIRe(db *sql.DB, user, code, prereqID string, now time.Time) bool {
	if db == nil || prereqID == "" {
		return false
	}
	var status string
	var stability float64
	var schedDays int
	var due sql.NullString
	err := db.QueryRow(`SELECT status, stability, scheduled_days, due_at FROM lang_structure_state
		WHERE user_id = ? AND language = ? AND item_id = ?`, user, code, prereqID).
		Scan(&status, &stability, &schedDays, &due)
	if err != nil || (status != StatusPartial && status != StatusMastered) {
		return false
	}
	baseTime := now
	if due.Valid && due.String != "" {
		if parsed, err := time.Parse(time.RFC3339Nano, due.String); err == nil && parsed.After(baseTime) {
			baseTime = parsed
		}
	}
	bonusDays := int(float64(schedDays) * 0.3)
	if bonusDays < 2 {
		bonusDays = 2
	}
	newDue := Stamp(baseTime.Add(time.Duration(bonusDays) * 24 * time.Hour))
	newStability := stability * 1.2
	if newStability < 2 {
		newStability = 2
	}
	_, err = db.Exec(`UPDATE lang_structure_state SET stability = ?, scheduled_days = ?, due_at = ?, last_review_at = ?, updated_at = ?
		WHERE user_id = ? AND language = ? AND item_id = ?`,
		newStability, schedDays+bonusDays, newDue, Stamp(now), Stamp(now), user, code, prereqID)
	return err == nil
}
