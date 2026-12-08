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

// ConversationSession represents a live 4-6 turn back-and-forth Tutor dialogue (FR-006).
type ConversationSession struct {
	ID                 string                 `json:"id"`
	Language           string                 `json:"language"`
	CEFR               string                 `json:"cefr"`
	ScenarioPt         string                 `json:"scenarioPt"`
	TargetItemIDs      []string               `json:"targetItemIds"`
	RecommendedChannel string                 `json:"recommendedChannel"`
	Turns              []ConversationTurn     `json:"turns"`
	TurnCount          int                    `json:"turnCount"`
	MaxTurns           int                    `json:"maxTurns"`
	Status             string                 `json:"status"` // active | completed
	Summary            *AssessContextResponse `json:"summary,omitempty"`
}

// ConversationTurnRequest submits one learner message (spoken WAV up to 60 s or written text) in a live conversation.
type ConversationTurnRequest struct {
	UserID         string `json:"-"`
	Language       string `json:"-"`
	ConversationID string `json:"-"`
	Channel        string `json:"channel"` // speak | write
	Text           string `json:"text"`
	Finish         bool   `json:"finish"`
	Audio          []byte `json:"-"`
}

// ConversationEngine orchestrates multi-turn live conversations, 60s STT transcription,
// avoidance detection, spaced dual-channel mastery, FIRe prerequisite credit, and Roadmap updates.
type ConversationEngine struct {
	DB     *sql.DB
	AI     Chatter
	Models []ai.Model
	Speech *speech.Assessor
	Now    func() time.Time
}

func (e *ConversationEngine) now() time.Time {
	if e != nil && e.Now != nil {
		return e.Now()
	}
	return time.Now().UTC()
}

func (e *ConversationEngine) askJSON(ctx context.Context, op, system, userPrompt string, dst any) error {
	if e == nil || e.AI == nil || len(e.Models) == 0 {
		return ai.ErrNoKey
	}
	callCtx := ctx
	var lastErr error = ai.ErrProviderDown
	for _, model := range e.Models {
		var (
			raw string
			err error
		)
		if sc, ok := e.AI.(SystemChatter); ok && system != "" {
			raw, err = sc.ChatSystem(callCtx, model, system, userPrompt, true)
		} else {
			raw, err = e.AI.Chat(callCtx, model, system+"\n\n"+userPrompt, true)
		}
		if err != nil {
			lastErr = err
			continue
		}
		if err := extractJSONObject(raw, dst); err != nil {
			lastErr = err
			continue
		}
		return nil
	}
	return lastErr
}

// StartConversation creates a new 4-6 turn live conversation targeting ONLY already-taught structures (Hard Prerequisite Gate).
func (e *ConversationEngine) StartConversation(ctx context.Context, user, code string, requestedTargets []string, channel string) (ConversationSession, error) {
	if e == nil || e.DB == nil {
		return ConversationSession{}, ErrNotFound
	}
	code = strings.ToLower(strings.TrimSpace(code))
	l, err := language(e.DB, user, code)
	if err != nil {
		return ConversationSession{}, err
	}
	allItems, err := loadAllUserItems(e.DB, user, l.Code)
	if err != nil {
		return ConversationSession{}, err
	}
	allStates, err := LoadStructureStates(e.DB, user, l.Code, nil)
	if err != nil {
		return ConversationSession{}, err
	}
	needsMap, _ := needsOf(e.DB, user, l.Code)

	isTaught := func(id string) bool {
		if _, exists := allItems.ByID[id]; !exists {
			return false
		}
		st, ok := allStates[id]
		if !ok || st.FoundationSeenAt == nil {
			return false
		}
		for _, dep := range needsMap[id] {
			if _, depInBase := allItems.ByID[dep]; depInBase {
				dst, dok := allStates[dep]
				if !dok || dst.FoundationSeenAt == nil {
					return false
				}
			}
		}
		return true
	}

	targetIDs := make([]string, 0, 4)
	seen := map[string]bool{}
	for _, id := range requestedTargets {
		id = strings.TrimSpace(id)
		if id != "" && !seen[id] && isTaught(id) {
			seen[id] = true
			targetIDs = append(targetIDs, id)
		}
	}
	if len(targetIDs) == 0 {
		for _, id := range allItems.Keys {
			if len(targetIDs) >= 4 {
				break
			}
			if !seen[id] && isTaught(id) {
				st := allStates[id]
				if st.Status != StatusMastered {
					seen[id] = true
					targetIDs = append(targetIDs, id)
				}
			}
		}
	}
	if len(targetIDs) == 0 {
		for _, id := range allItems.Keys {
			if len(targetIDs) >= 3 {
				break
			}
			if !seen[id] && isTaught(id) {
				seen[id] = true
				targetIDs = append(targetIDs, id)
			}
		}
	}
	if len(targetIDs) == 0 {
		return ConversationSession{}, ErrInvalidAnswer
	}

	now := e.now()
	rm, _ := GetRoadmap(e.DB, user, l.Code, now)
	cefr := rm.EstimatedCEFR
	if cefr == "" {
		cefr = "A1"
	}
	recChannel := strings.ToLower(strings.TrimSpace(channel))
	if recChannel != "speak" && recChannel != "write" {
		recChannel = pickPendingChannel(targetIDs, allStates, "")
	}

	descs := make([]string, 0, len(targetIDs))
	for _, tid := range targetIDs {
		it := allItems.ByID[tid]
		descs = append(descs, fmt.Sprintf("- %s: %s (%s)", tid, it.Label, it.Meaning))
	}

	var openOut struct {
		ScenarioPt   string `json:"scenarioPt"`
		OpeningTutor string `json:"openingTutor"`
	}
	openPrompt := fmt.Sprintf(`CONVERSATION_OPEN
You are starting a natural everyday live conversation with a Brazilian learning %s (%s, level %s).
Design an authentic real-life situation that will naturally invite these structures across 4-5 turns WITHOUT ever naming grammar terms or telling the learner which rule to use:
%s

Respond ONLY with JSON:
{"scenarioPt": "Descrição curta e concreta da situação em português do Brasil.", "openingTutor": "Fala inicial natural do Tutor em %s (1 ou 2 frases + pergunta aberta)."}`,
		l.Name, l.Code, cefr, strings.Join(descs, "\n"), l.Name)

	_ = e.askJSON(WithContextMeta(ctx, user, "conversation_turn"), "conversation_turn", "", openPrompt, &openOut)
	if strings.TrimSpace(openOut.ScenarioPt) == "" {
		openOut.ScenarioPt = "Conversa cotidiana com o Tutor sobre o seu dia e o que está acontecendo ao seu redor."
	}
	if strings.TrimSpace(openOut.OpeningTutor) == "" {
		if l.Code == "es" {
			openOut.OpeningTutor = "¡Hola! ¿Cómo va tu día hoy y en qué estás trabajando ahora mismo?"
		} else {
			openOut.OpeningTutor = "Hey! How is your day going so far, and what are you working on right now?"
		}
	}

	at := Stamp(now)
	convID := "conv_" + newTextID()
	turns := []ConversationTurn{{
		Role:      "tutor",
		Text:      strings.TrimSpace(openOut.OpeningTutor),
		AudioText: strings.TrimSpace(openOut.OpeningTutor),
		CreatedAt: at,
	}}
	maxTurns := 5
	targetsRaw, _ := json.Marshal(targetIDs)
	turnsRaw, _ := json.Marshal(turns)

	_, err = e.DB.Exec(`INSERT INTO lang_conversations
		(id, user_id, language, cefr, scenario_pt, target_items_json, turns_json, max_turns, turn_count, status, summary_json, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, 0, 'active', '{}', ?, ?)`,
		convID, user, l.Code, cefr, strings.TrimSpace(openOut.ScenarioPt), string(targetsRaw), string(turnsRaw), maxTurns, at, at)
	if err != nil {
		return ConversationSession{}, err
	}

	return ConversationSession{
		ID:                 convID,
		Language:           l.Code,
		CEFR:               cefr,
		ScenarioPt:         strings.TrimSpace(openOut.ScenarioPt),
		TargetItemIDs:      targetIDs,
		RecommendedChannel: recChannel,
		Turns:              turns,
		TurnCount:          0,
		MaxTurns:           maxTurns,
		Status:             "active",
	}, nil
}

// SubmitTurn processes one learner turn (up to 60 s audio or written text), generates the Tutor's live response,
// or completes the conversation with strict per-structure grading, FIRe credit, and spaced dual-channel mastery.
func (e *ConversationEngine) SubmitTurn(ctx context.Context, req ConversationTurnRequest) (ConversationSession, error) {
	if e == nil || e.DB == nil {
		return ConversationSession{}, ErrNotFound
	}
	code := strings.ToLower(strings.TrimSpace(req.Language))
	channel := strings.ToLower(strings.TrimSpace(req.Channel))
	if channel == "" {
		channel = "write"
	}
	if channel != "speak" && channel != "write" {
		return ConversationSession{}, ErrInvalidChannel
	}

	var (
		cefr, scenarioPt, targetsJSON, turnsJSON, status, summaryJSON string
		maxTurns, turnCount                                           int
	)
	err := e.DB.QueryRow(`SELECT cefr, scenario_pt, target_items_json, turns_json, max_turns, turn_count, status, summary_json
		FROM lang_conversations WHERE id = ? AND user_id = ? AND language = ?`,
		strings.TrimSpace(req.ConversationID), req.UserID, code).
		Scan(&cefr, &scenarioPt, &targetsJSON, &turnsJSON, &maxTurns, &turnCount, &status, &summaryJSON)
	if errors.Is(err, sql.ErrNoRows) {
		return ConversationSession{}, ErrNotFound
	}
	if err != nil {
		return ConversationSession{}, err
	}

	var targetIDs []string
	var turns []ConversationTurn
	_ = json.Unmarshal([]byte(targetsJSON), &targetIDs)
	_ = json.Unmarshal([]byte(turnsJSON), &turns)

	if status == "completed" {
		var sum AssessContextResponse
		_ = json.Unmarshal([]byte(summaryJSON), &sum)
		return ConversationSession{
			ID:                 req.ConversationID,
			Language:           code,
			CEFR:               cefr,
			ScenarioPt:         scenarioPt,
			TargetItemIDs:      targetIDs,
			RecommendedChannel: channel,
			Turns:              turns,
			TurnCount:          turnCount,
			MaxTurns:           maxTurns,
			Status:             status,
			Summary:            &sum,
		}, nil
	}

	transcript := strings.TrimSpace(req.Text)
	var durationMs, wpm int
	var recURL string
	if channel == "speak" && len(req.Audio) > 0 {
		if e.Speech == nil {
			return ConversationSession{}, ai.ErrNoKey
		}
		tr, err := e.Speech.TranscribeLong(WithContextMeta(ctx, req.UserID, "speech_assess"), req.UserID, code, req.ConversationID, req.Audio, speech.MaxLongAudioSeconds)
		if err != nil {
			return ConversationSession{}, err
		}
		if strings.TrimSpace(tr.Transcript) != "" {
			transcript = strings.TrimSpace(tr.Transcript)
		}
		durationMs = tr.DurationMs
		wpm = tr.WPM
		recURL = tr.RecordingURL
	}
	if transcript == "" {
		return ConversationSession{}, ErrResponseRequired
	}

	now := e.now()
	at := Stamp(now)
	turns = append(turns, ConversationTurn{
		Role:         "learner",
		Text:         transcript,
		Channel:      channel,
		DurationMs:   durationMs,
		WPM:          wpm,
		RecordingURL: recURL,
		CreatedAt:    at,
	})
	turnCount++

	allItems, _ := loadAllUserItems(e.DB, req.UserID, code)
	lName := code
	if kl, ok := Known[code]; ok {
		lName = kl.Name
	}
	descs := make([]string, 0, len(targetIDs))
	for _, tid := range targetIDs {
		if it, ok := allItems.ByID[tid]; ok {
			descs = append(descs, fmt.Sprintf("- %s | %s (%s): %s", tid, it.Label, it.Subcategory, it.Meaning))
		} else {
			descs = append(descs, "- "+tid)
		}
	}

	var history strings.Builder
	for _, t := range turns {
		role := "Tutor"
		if t.Role == "learner" {
			role = "Learner"
		}
		fmt.Fprintf(&history, "%s: %s\n", role, t.Text)
	}

	shouldFinish := turnCount >= maxTurns || (req.Finish && turnCount >= 4)
	if !shouldFinish {
		var replyOut struct {
			TutorReply string `json:"tutorReply"`
		}
		turnPrompt := fmt.Sprintf(`CONVERSATION_TURN
You are conducting a live everyday conversation in %s (%s, level %s).
Scenario (PT): %s
Target structures to provoke naturally across the dialogue (NEVER name grammar rules or correct mid-flow unless incomprehensible):
%s

Dialogue so far:
%s

Reply naturally in %s (1-2 concise sentences) reacting directly to what the learner just said and asking a follow-up question that gently invites any not-yet-used target structure.
Respond ONLY with JSON: {"tutorReply": "..."}`,
			lName, code, cefr, scenarioPt, strings.Join(descs, "\n"), history.String(), lName)

		if err := e.askJSON(WithContextMeta(ctx, req.UserID, "conversation_turn"), "conversation_turn", "", turnPrompt, &replyOut); err != nil {
			return ConversationSession{}, err
		}
		tutorMsg := strings.TrimSpace(replyOut.TutorReply)
		if tutorMsg == "" {
			tutorMsg = "Interesting! Can you tell me a bit more about what is happening there right now?"
		}
		turns = append(turns, ConversationTurn{
			Role:      "tutor",
			Text:      tutorMsg,
			AudioText: tutorMsg,
			CreatedAt: at,
		})
		turnsRaw, _ := json.Marshal(turns)
		_, err = e.DB.Exec(`UPDATE lang_conversations SET turns_json = ?, turn_count = ?, updated_at = ? WHERE id = ? AND user_id = ?`,
			string(turnsRaw), turnCount, at, req.ConversationID, req.UserID)
		if err != nil {
			return ConversationSession{}, err
		}
		return ConversationSession{
			ID:                 req.ConversationID,
			Language:           code,
			CEFR:               cefr,
			ScenarioPt:         scenarioPt,
			TargetItemIDs:      targetIDs,
			RecommendedChannel: channel,
			Turns:              turns,
			TurnCount:          turnCount,
			MaxTurns:           maxTurns,
			Status:             "active",
		}, nil
	}

	// Final multi-turn evaluation: strict grammar/regency/pragmatics check + avoidance detection + FIRe + dual-channel mastery.
	var evalOut struct {
		Pass              bool   `json:"pass"`
		OverallFeedbackPt string `json:"overallFeedbackPt"`
		Correction        string `json:"correction"`
		ClosingTutor      string `json:"closingTutor"`
		Items             []struct {
			ItemID     string `json:"itemId"`
			Passed     bool   `json:"passed"`
			Avoided    bool   `json:"avoided"`
			FeedbackPt string `json:"feedbackPt"`
		} `json:"items"`
	}
	evalPrompt := fmt.Sprintf(`CONVERSATION_EVAL
You are a strict, encouraging fluency evaluator grading a Brazilian learner's %d-turn conversation in %s (%s, level %s).
Scenario (PT): %s
Target structures:
%s

Full conversation:
%s

RULES:
1. Evaluate EACH target structure across the learner's turns.
2. "passed": true ONLY if the learner genuinely and accurately used that structure with right tense, verb form, preposition/regency, and meaning.
3. If the learner wrote/spoke valid sentences that dodged a target structure, set "passed": false, "avoided": true.
4. Provide specific Brazilian Portuguese feedback and a natural corrected phrasing in "correction" if any mistake occurred.
Respond ONLY with JSON:
{
  "pass": true,
  "overallFeedbackPt": "...",
  "correction": "",
  "closingTutor": "Short natural closing remark in %s",
  "items": [{"itemId": "...", "passed": true, "avoided": false, "feedbackPt": "..."}]
}`, turnCount, lName, code, cefr, scenarioPt, strings.Join(descs, "\n"), history.String(), lName)

	if err := e.askJSON(WithContextMeta(ctx, req.UserID, "conversation_eval"), "conversation_eval", "", evalPrompt, &evalOut); err != nil {
		return ConversationSession{}, err
	}
	if strings.TrimSpace(evalOut.ClosingTutor) != "" {
		turns = append(turns, ConversationTurn{
			Role:      "tutor",
			Text:      strings.TrimSpace(evalOut.ClosingTutor),
			AudioText: strings.TrimSpace(evalOut.ClosingTutor),
			CreatedAt: at,
		})
	}

	verdictByItem := map[string]struct {
		passed, avoided bool
		feedback        string
	}{}
	for _, iv := range evalOut.Items {
		verdictByItem[iv.ItemID] = struct {
			passed, avoided bool
			feedback        string
		}{passed: iv.Passed, avoided: iv.Avoided, feedback: strings.TrimSpace(iv.FeedbackPt)}
	}

	existingStates, _ := LoadStructureStates(e.DB, req.UserID, code, targetIDs)
	needsMap, _ := needsOf(e.DB, req.UserID, code)
	summary := AssessContextResponse{
		Channel:            channel,
		Transcript:         transcript,
		OverallFeedbackPt:  strings.TrimSpace(evalOut.OverallFeedbackPt),
		Correction:         strings.TrimSpace(evalOut.Correction),
		ItemResults:        make([]ContextItemResult, 0, len(targetIDs)),
		FireCredited:       []string{},
		RoadmapChanges:     []RoadmapChange{},
		RemediationItemIDs: []string{},
	}

	allPassed := true
	passedItems := []string{}
	creditedSet := map[string]bool{}

	for _, tid := range targetIDs {
		iv, found := verdictByItem[tid]
		if !found {
			iv.passed = evalOut.Pass
			iv.feedback = summary.OverallFeedbackPt
		}
		if !iv.passed || iv.avoided {
			allPassed = false
		}
		cur := existingStates[tid]
		nodeID := cur.RoadmapNodeID
		if nodeID == "" {
			if it, ok := allItems.ByID[tid]; ok {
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
		difficulty := cur.Difficulty
		if difficulty <= 0 {
			difficulty = 5.0
		}
		schedDays := cur.ScheduledDays
		nextStatus := cur.Status
		if nextStatus == "" || nextStatus == StatusUnseen {
			nextStatus = StatusAcquiring
		}
		priority := "normal"
		fsrsState := "review"
		var nextDue string
		lastTrans := ""
		discourseInt := 0
		if cur.DiscourseProven {
			discourseInt = 1
		}

		if iv.passed && !iv.avoided {
			passedItems = append(passedItems, tid)
			fails = 0
			discourseInt = 1
			otherStamp := (*string)(nil)
			if channel == "write" {
				written = true
				w := at
				writtenAt = &w
				otherStamp = spokenAt
			} else {
				spoken = true
				s := at
				spokenAt = &s
				otherStamp = writtenAt
			}

			stability, difficulty, schedDays = computeFSRS6GoodInterval(stability, difficulty, schedDays, reps)
			nextDue = Stamp(now.Add(time.Duration(schedDays) * 24 * time.Hour))

			spacedDual := false
			if written && spoken {
				if otherStamp == nil {
					spacedDual = true
				} else if prevT, err := time.Parse("2006-01-02T15:04:05.000Z", *otherStamp); err == nil {
					if now.Sub(prevT) >= CriticalCoolingDelay {
						spacedDual = true
					}
				}
			}
			if written && spoken && spacedDual {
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
				if written && spoken && !spacedDual {
					nextDue = Stamp(now.Add(HighConsolidationDelay))
				}
			}
		} else {
			priority = "critical"
			fsrsState = "relearning"
			nextDue = Stamp(now.Add(CriticalCoolingDelay))
			schedDays = 0
			if !iv.avoided {
				fails++
				lapses++
				summary.RemediationItemIDs = append(summary.RemediationItemIDs, tid)
				if cur.Status == StatusMastered {
					nextStatus = StatusRegressed
					lastTrans = "regressed"
				}
			}
		}

		wInt, sInt := 0, 0
		if written {
			wInt = 1
		}
		if spoken {
			sInt = 1
		}
		var transAt any
		if lastTrans != "" {
			transAt = at
		}
		_, _ = e.DB.Exec(`INSERT INTO lang_structure_state
			(user_id, language, item_id, roadmap_node_id, status, foundation_seen_at, priority,
			 written_proven, written_proven_at, spoken_proven, spoken_proven_at, discourse_proven,
			 fsrs_state, stability, difficulty, due_at, last_review_at, scheduled_days, reps, lapses,
			 consecutive_fails, last_transition, last_transition_at, updated_at)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
			ON CONFLICT (user_id, language, item_id) DO UPDATE SET
				roadmap_node_id = COALESCE(NULLIF(excluded.roadmap_node_id, ''), lang_structure_state.roadmap_node_id),
				status = excluded.status,
				foundation_seen_at = COALESCE(lang_structure_state.foundation_seen_at, excluded.foundation_seen_at),
				priority = excluded.priority,
				written_proven = excluded.written_proven,
				written_proven_at = COALESCE(excluded.written_proven_at, lang_structure_state.written_proven_at),
				spoken_proven = excluded.spoken_proven,
				spoken_proven_at = COALESCE(excluded.spoken_proven_at, lang_structure_state.spoken_proven_at),
				discourse_proven = MAX(lang_structure_state.discourse_proven, excluded.discourse_proven),
				fsrs_state = excluded.fsrs_state,
				stability = excluded.stability,
				difficulty = excluded.difficulty,
				due_at = excluded.due_at,
				last_review_at = excluded.last_review_at,
				scheduled_days = excluded.scheduled_days,
				reps = excluded.reps,
				lapses = excluded.lapses,
				consecutive_fails = excluded.consecutive_fails,
				last_transition = CASE WHEN excluded.last_transition != '' THEN excluded.last_transition ELSE lang_structure_state.last_transition END,
				last_transition_at = CASE WHEN excluded.last_transition != '' THEN excluded.last_transition_at ELSE lang_structure_state.last_transition_at END,
				updated_at = excluded.updated_at`,
			req.UserID, code, tid, nodeID, nextStatus, at, priority,
			wInt, ptrVal(writtenAt), sInt, ptrVal(spokenAt), discourseInt,
			fsrsState, stability, difficulty, nextDue, at, schedDays, reps, lapses,
			fails, lastTrans, transAt, at)

		if nodeID != "" {
			if rc, err := UpdateRoadmapNode(e.DB, req.UserID, code, nodeID, nextStatus, iv.passed && !iv.avoided, now); err == nil && rc != nil {
				summary.RoadmapChanges = append(summary.RoadmapChanges, *rc)
			}
		}

		summary.ItemResults = append(summary.ItemResults, ContextItemResult{
			ItemID:        tid,
			Passed:        iv.passed && !iv.avoided,
			Avoided:       iv.avoided,
			FeedbackPt:    iv.feedback,
			NewStatus:     nextStatus,
			WrittenProven: written,
			SpokenProven:  spoken,
			DueAt:         nextDue,
		})
	}
	summary.Pass = allPassed

	// FIRe (Fractional Implicit Repetition): credit prerequisites of passed structures.
	for _, pid := range passedItems {
		for _, dep := range needsMap[pid] {
			if creditedSet[dep] {
				continue
			}
			if extendPrerequisiteFIRe(e.DB, req.UserID, code, dep, now) {
				creditedSet[dep] = true
				summary.FireCredited = append(summary.FireCredited, dep)
			}
		}
	}

	turnsRaw, _ := json.Marshal(turns)
	sumRaw, _ := json.Marshal(summary)
	_, err = e.DB.Exec(`UPDATE lang_conversations SET turns_json = ?, turn_count = ?, status = 'completed', summary_json = ?, updated_at = ?
		WHERE id = ? AND user_id = ?`,
		string(turnsRaw), turnCount, string(sumRaw), at, req.ConversationID, req.UserID)
	if err != nil {
		return ConversationSession{}, err
	}

	return ConversationSession{
		ID:                 req.ConversationID,
		Language:           code,
		CEFR:               cefr,
		ScenarioPt:         scenarioPt,
		TargetItemIDs:      targetIDs,
		RecommendedChannel: channel,
		Turns:              turns,
		TurnCount:          turnCount,
		MaxTurns:           maxTurns,
		Status:             "completed",
		Summary:            &summary,
	}, nil
}
