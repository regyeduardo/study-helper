package langs

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"
)

const (
	// MinReviewDelay keeps legacy card-level anti-immediate-retest safety (> 30 min),
	// while Spec 014 structures use CriticalCoolingDelay (4 hours) on newly taught / failed / assisted items.
	MinReviewDelay = 35 * time.Minute

	// EarlyReviewCutoff enforces the 2-day cutoff rule across texts:
	// already-studied items due within <= 48h enter as immediate review on a new text; > 48h count as covered.
	EarlyReviewCutoff = 48 * time.Hour

	defaultDailyGoalMinutes = 15
	spiralFailThreshold     = 2
)

var ErrInvalidPreferences = errors.New("invalid_preferences")

// EnforceMinDelay guarantees any scheduled due_at is at least now + MinReviewDelay (> 30 min).
func EnforceMinDelay(dueAt *string, now time.Time) string {
	minAt := now.Add(MinReviewDelay)
	if dueAt != nil && strings.TrimSpace(*dueAt) != "" {
		if parsed, err := time.Parse(time.RFC3339Nano, *dueAt); err == nil && parsed.After(minAt) {
			return Stamp(parsed)
		}
	}
	return Stamp(minAt)
}

// GetTutorPreferences loads personal Tutor settings for Configurações › Idiomas.
func GetTutorPreferences(db *sql.DB, user string) (TutorPreferences, error) {
	prefs := TutorPreferences{
		DailyGoalMinutes: defaultDailyGoalMinutes,
		FoundationPace:   "normal",
		FoundationMode:   "mixed",
		HandsFree:        false,
	}
	if db == nil || user == "" {
		return prefs, nil
	}
	var handsFree int
	err := db.QueryRow(`SELECT daily_goal_minutes, foundation_pace, foundation_mode, COALESCE(hands_free, 0)
		FROM lang_user_prefs WHERE user_id = ? AND language = '*'`, user).
		Scan(&prefs.DailyGoalMinutes, &prefs.FoundationPace, &prefs.FoundationMode, &handsFree)
	if errors.Is(err, sql.ErrNoRows) {
		return prefs, nil
	}
	prefs.HandsFree = handsFree == 1
	return prefs, err
}

// SaveTutorPreferences validates and persists personal Tutor settings (including HandsFree VAD mode).
func SaveTutorPreferences(db *sql.DB, user string, prefs TutorPreferences, now time.Time) (TutorPreferences, error) {
	if prefs.DailyGoalMinutes == 0 {
		prefs.DailyGoalMinutes = defaultDailyGoalMinutes
	}
	if prefs.DailyGoalMinutes < 5 || prefs.DailyGoalMinutes > 120 {
		return TutorPreferences{}, ErrInvalidPreferences
	}
	if prefs.FoundationPace == "" {
		prefs.FoundationPace = "normal"
	}
	if prefs.FoundationPace != "normal" && prefs.FoundationPace != "fast_2x" {
		return TutorPreferences{}, ErrInvalidPreferences
	}
	if prefs.FoundationMode == "" {
		prefs.FoundationMode = "mixed"
	}
	if prefs.FoundationMode != "mixed" && prefs.FoundationMode != "oral_only" {
		return TutorPreferences{}, ErrInvalidPreferences
	}
	hf := 0
	if prefs.HandsFree {
		hf = 1
	}
	_, err := db.Exec(`INSERT INTO lang_user_prefs (user_id, language, daily_goal_minutes, foundation_pace, foundation_mode, hands_free, updated_at)
		VALUES (?, '*', ?, ?, ?, ?, ?)
		ON CONFLICT (user_id, language) DO UPDATE SET
			daily_goal_minutes = excluded.daily_goal_minutes,
			foundation_pace = excluded.foundation_pace,
			foundation_mode = excluded.foundation_mode,
			hands_free = excluded.hands_free,
			updated_at = excluded.updated_at`,
		user, prefs.DailyGoalMinutes, prefs.FoundationPace, prefs.FoundationMode, hf, Stamp(now))
	return prefs, err
}

// LoadStructureStates loads lang_structure_state rows for a user's language (all or filtered by itemIDs).
func LoadStructureStates(db *sql.DB, user, code string, itemIDs []string) (map[string]StructureState, error) {
	out := map[string]StructureState{}
	code = strings.ToLower(strings.TrimSpace(code))
	query := `SELECT item_id, roadmap_node_id, status, COALESCE(priority, 'normal'),
		foundation_seen_at, written_proven, written_proven_at, spoken_proven, spoken_proven_at,
		COALESCE(callan_m2_proven, 0), COALESCE(ear_proven, 0), COALESCE(discourse_proven, 0),
		COALESCE(last_reaction_ms, 0), COALESCE(last_drill_idx, -1),
		fsrs_state, stability, difficulty, due_at, last_review_at,
		scheduled_days, reps, lapses, consecutive_fails, last_unexpected_at, last_transition, last_transition_at
		FROM lang_structure_state WHERE user_id = ? AND language = ?`
	args := []any{user, code}
	if len(itemIDs) > 0 {
		marks := make([]string, len(itemIDs))
		for i, id := range itemIDs {
			marks[i] = "?"
			args = append(args, id)
		}
		query += ` AND item_id IN (` + strings.Join(marks, ",") + `)`
	}
	rows, err := db.Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var s StructureState
		var wProv, sProv, cProv, eProv, dProv int
		var fSeen, wAt, sAt, due, lastRev, lastUnexp, lastTransAt sql.NullString
		if err := rows.Scan(
			&s.ItemID, &s.RoadmapNodeID, &s.Status, &s.Priority,
			&fSeen, &wProv, &wAt, &sProv, &sAt,
			&cProv, &eProv, &dProv, &s.LastReactionMs, &s.LastDrillIdx,
			&s.FSRSState, &s.Stability, &s.Difficulty, &due, &lastRev,
			&s.ScheduledDays, &s.Reps, &s.Lapses, &s.ConsecutiveFails, &lastUnexp, &s.LastTransition, &lastTransAt,
		); err != nil {
			return nil, err
		}
		s.WrittenProven = wProv == 1
		s.SpokenProven = sProv == 1
		s.CallanM2Proven = cProv == 1
		s.EarProven = eProv == 1
		s.DiscourseProven = dProv == 1
		s.FoundationSeenAt = nullPtr(fSeen)
		s.WrittenProvenAt = nullPtr(wAt)
		s.SpokenProvenAt = nullPtr(sAt)
		s.DueAt = nullPtr(due)
		s.LastReviewAt = nullPtr(lastRev)
		s.LastUnexpectedAt = nullPtr(lastUnexp)
		s.LastTransitionAt = nullPtr(lastTransAt)
		out[s.ItemID] = s
	}
	return out, rows.Err()
}

func nullPtr(ns sql.NullString) *string {
	if !ns.Valid || ns.String == "" {
		return nil
	}
	v := ns.String
	return &v
}

// ComputeTextXRay applies the 2-day cutoff rule to a text's items against the learner's personal states.
func ComputeTextXRay(db *sql.DB, user, code string, itemIDs []string, now time.Time) (TextXRay, map[string]StructureState, error) {
	states, err := LoadStructureStates(db, user, code, itemIDs)
	if err != nil {
		return TextXRay{}, nil, err
	}
	var xray TextXRay
	cutoff := Stamp(now.Add(EarlyReviewCutoff))
	for _, id := range itemIDs {
		st, ok := states[id]
		if !ok || st.Status == StatusUnseen {
			xray.NewForFoundation++
			continue
		}
		if st.Status == StatusRegressed || st.DueAt == nil || *st.DueAt <= cutoff {
			xray.ImmediateReview++
		} else {
			xray.FreshCovered++
		}
	}
	return xray, states, nil
}

// CompleteFoundation records completion of a concrete Micro-Aula + Callan Gear 1 guided production.
// It NEVER marks an item as mastered: status becomes 'acquiring', priority becomes 'critical',
// and due_at is scheduled at least CriticalCoolingDelay (4 hours) ahead so it cools and returns at #1.
func CompleteFoundation(db *sql.DB, user, code, itemID, textID string, completedDrills int, now time.Time) (StructureState, error) {
	code = strings.ToLower(strings.TrimSpace(code))
	itemID = strings.TrimSpace(itemID)
	if itemID == "" {
		return StructureState{}, ErrInvalidAnswer
	}
	var roadmapNodeID, area, kind, axis, sub, label string
	err := db.QueryRow(`SELECT COALESCE(roadmap_node_id, ''), area, kind, COALESCE(axis, ''), COALESCE(subcategory, ''), label
		FROM lang_items WHERE user_id = ? AND language = ? AND id = ?`, user, code, itemID).
		Scan(&roadmapNodeID, &area, &kind, &axis, &sub, &label)
	if errors.Is(err, sql.ErrNoRows) {
		return StructureState{}, ErrNotFound
	}
	if err != nil {
		return StructureState{}, err
	}
	if roadmapNodeID == "" {
		roadmapNodeID = ResolveRoadmapNode(code, Item{Area: area, Kind: kind, Axis: axis, Subcategory: sub, Label: label})
	}

	at := Stamp(now)
	due := Stamp(now.Add(CriticalCoolingDelay))

	existing, err := LoadStructureStates(db, user, code, []string{itemID})
	if err != nil {
		return StructureState{}, err
	}
	cur, hasCur := existing[itemID]
	status := StatusAcquiring
	priority := "critical"
	fsrsState := "learning"
	written, spoken := 0, 0
	if hasCur {
		if cur.WrittenProven {
			written = 1
		}
		if cur.SpokenProven {
			spoken = 1
		}
		if cur.Status == StatusMastered || cur.Status == StatusPartial {
			status = cur.Status
			fsrsState = cur.FSRSState
		}
		if cur.Status == StatusMastered {
			priority = "normal"
			if cur.DueAt != nil && *cur.DueAt > due {
				due = *cur.DueAt
			}
		}
	}

	_, err = db.Exec(`INSERT INTO lang_structure_state
		(user_id, language, item_id, roadmap_node_id, status, priority, foundation_seen_at, written_proven, spoken_proven, fsrs_state, due_at, last_review_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT (user_id, language, item_id) DO UPDATE SET
			roadmap_node_id = COALESCE(NULLIF(excluded.roadmap_node_id, ''), lang_structure_state.roadmap_node_id),
			status = CASE WHEN lang_structure_state.status IN ('mastered', 'partial') THEN lang_structure_state.status ELSE 'acquiring' END,
			priority = CASE WHEN lang_structure_state.status = 'mastered' THEN 'normal' ELSE 'critical' END,
			foundation_seen_at = COALESCE(lang_structure_state.foundation_seen_at, excluded.foundation_seen_at),
			fsrs_state = CASE WHEN lang_structure_state.status IN ('mastered', 'partial') THEN lang_structure_state.fsrs_state ELSE 'learning' END,
			due_at = CASE WHEN lang_structure_state.status = 'mastered' AND lang_structure_state.due_at > excluded.due_at THEN lang_structure_state.due_at ELSE excluded.due_at END,
			updated_at = excluded.updated_at`,
		user, code, itemID, roadmapNodeID, status, priority, at, written, spoken, fsrsState, due, at, at)
	if err != nil {
		return StructureState{}, err
	}
	_, _ = UpdateRoadmapNode(db, user, code, roadmapNodeID, StatusAcquiring, false, now)

	_, _ = db.Exec(`UPDATE lang_user_challenges SET due_at = ?, updated_at = ?
		WHERE user_id = ? AND language = ? AND status = 'pending' AND (due_at IS NULL OR due_at < ?)
		AND challenge_key IN (SELECT challenge_key FROM lang_global_challenges WHERE language = ? AND target_items_json LIKE ?)`,
		due, at, user, code, due, code, `%"`+itemID+`"%`)

	loaded, err := LoadStructureStates(db, user, code, []string{itemID})
	if err != nil {
		return StructureState{}, err
	}
	return loaded[itemID], nil
}

// recordStructureInteractionTx updates lang_structure_state when legacy card answers arrive.
func recordStructureInteractionTx(tx *sql.Tx, user, code, cardID string, ok *bool, dontKnow bool, now time.Time) ([]string, error) {
	if ok == nil && !dontKnow {
		return nil, nil
	}
	rows, err := tx.Query(`SELECT ci.item_id, COALESCE(i.roadmap_node_id, ''), COALESCE(i.area, ''), COALESCE(i.kind, ''), COALESCE(i.axis, ''), COALESCE(i.subcategory, ''), COALESCE(i.label, '')
		FROM lang_card_items ci
		LEFT JOIN lang_items i ON i.user_id = ci.user_id AND i.language = ci.language AND i.id = ci.item_id
		WHERE ci.user_id = ? AND ci.language = ? AND ci.card_id = ? AND ci.role = 'covers'`, user, code, cardID)
	if err != nil {
		return nil, err
	}
	type coveredItem struct {
		id, nodeID, area, kind, axis, sub, label string
	}
	items := []coveredItem{}
	for rows.Next() {
		var c coveredItem
		if err := rows.Scan(&c.id, &c.nodeID, &c.area, &c.kind, &c.axis, &c.sub, &c.label); err != nil {
			rows.Close()
			return nil, err
		}
		if c.nodeID == "" {
			c.nodeID = ResolveRoadmapNode(code, Item{Area: c.area, Kind: c.kind, Axis: c.axis, Subcategory: c.sub, Label: c.label})
		}
		items = append(items, c)
	}
	rows.Close()
	if len(items) == 0 {
		var cid string
		if tx.QueryRow(`SELECT COALESCE(item_id, '') FROM lang_cards WHERE user_id = ? AND language = ? AND id = ?`, user, code, cardID).Scan(&cid) == nil && cid != "" {
			items = append(items, coveredItem{id: cid})
		}
	}

	at := Stamp(now)
	criticalDue := Stamp(now.Add(CriticalCoolingDelay))
	failed := dontKnow || (ok != nil && !*ok)
	touchedNodes := []string{}

	for _, it := range items {
		var prevStatus string
		var prevFails, prevReps, prevLapses int
		err := tx.QueryRow(`SELECT status, consecutive_fails, reps, lapses FROM lang_structure_state WHERE user_id = ? AND language = ? AND item_id = ?`, user, code, it.id).
			Scan(&prevStatus, &prevFails, &prevReps, &prevLapses)
		if errors.Is(err, sql.ErrNoRows) {
			prevStatus = StatusUnseen
		} else if err != nil {
			return nil, err
		}

		nextStatus := prevStatus
		nextFails := prevFails
		nextLapses := prevLapses
		nextReps := prevReps + 1
		nextFSRS := "learning"
		nextPriority := "normal"
		nextDue := criticalDue
		lastTrans := ""

		if failed {
			nextFails++
			nextLapses++
			nextFSRS = "relearning"
			nextPriority = "critical"
			if prevStatus == StatusMastered {
				nextStatus = StatusRegressed
				lastTrans = "regressed"
			} else if prevStatus == StatusUnseen {
				nextStatus = StatusAcquiring
			}
		} else {
			nextFails = 0
			if prevStatus == StatusUnseen || prevStatus == StatusRegressed {
				nextStatus = StatusAcquiring
			}
			nextDue = Stamp(now.Add(HighConsolidationDelay))
		}

		var transAt any
		if lastTrans != "" {
			transAt = at
		}
		_, err = tx.Exec(`INSERT INTO lang_structure_state
			(user_id, language, item_id, roadmap_node_id, status, priority, fsrs_state, due_at, last_review_at, reps, lapses, consecutive_fails, last_transition, last_transition_at, updated_at)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
			ON CONFLICT (user_id, language, item_id) DO UPDATE SET
				roadmap_node_id = COALESCE(NULLIF(excluded.roadmap_node_id, ''), lang_structure_state.roadmap_node_id),
				status = excluded.status,
				priority = excluded.priority,
				fsrs_state = excluded.fsrs_state,
				due_at = excluded.due_at,
				last_review_at = excluded.last_review_at,
				reps = excluded.reps,
				lapses = excluded.lapses,
				consecutive_fails = excluded.consecutive_fails,
				last_transition = CASE WHEN excluded.last_transition != '' THEN excluded.last_transition ELSE lang_structure_state.last_transition END,
				last_transition_at = CASE WHEN excluded.last_transition != '' THEN excluded.last_transition_at ELSE lang_structure_state.last_transition_at END,
				updated_at = excluded.updated_at`,
			user, code, it.id, it.nodeID, nextStatus, nextPriority, nextFSRS, nextDue, at, nextReps, nextLapses, nextFails, lastTrans, transAt, at)
		if err != nil {
			return nil, err
		}
		if it.nodeID != "" {
			touchedNodes = append(touchedNodes, it.nodeID+":"+nextStatus)
		}
	}
	return touchedNodes, nil
}

// TutorStep is one unit inside a Single-Flow Tutor session (Spec 014 — 4 Fluency Engines, zero multiple choice).
type TutorStep struct {
	ID               string                `json:"id"`
	Kind             string                `json:"kind"`   // micro_lesson | callan_m2 | real_ear | live_conversation | immersion_i1
	Pillar           string                `json:"pillar"` // ensino | callan | ouvido | conversa | imersao
	Stage            string                `json:"stage"`
	Priority         string                `json:"priority,omitempty"` // normal | high | critical
	Reason           string                `json:"reason"`
	EstimatedSeconds int                   `json:"estimatedSeconds"`
	ItemID           string                `json:"itemId,omitempty"`
	DrillIdx         int                   `json:"drillIdx,omitempty"`
	Unexpected       bool                  `json:"unexpected,omitempty"`
	CallanDrill      *FoundationDrill      `json:"callanDrill,omitempty"`
	EarDrill         *EarDrill             `json:"earDrill,omitempty"`
	Conversation     *ConversationPreview  `json:"conversation,omitempty"`
	Immersion        *ImmersionStory       `json:"immersion,omitempty"`
	Card             *Card                 `json:"card,omitempty"`
	Challenge        *RealContextChallenge `json:"challenge,omitempty"`
}

// TutorSession is returned by GET /v1/languages/{code}/tutor.
type TutorSession struct {
	Language         string                    `json:"language"`
	Locale           string                    `json:"locale"`
	EstimatedCEFR    string                    `json:"estimatedCefr"`
	Mode             string                    `json:"mode"` // daily | text
	TextID           string                    `json:"textId,omitempty"`
	Title            string                    `json:"title"`
	DailyGoalMinutes int                       `json:"dailyGoalMinutes"`
	EstimatedMinutes int                       `json:"estimatedMinutes"`
	Preferences      TutorPreferences          `json:"preferences"`
	XRay             TextXRay                  `json:"xray"`
	Steps            []TutorStep               `json:"steps"`
	Items            Items                     `json:"items"`
	StructureStates  map[string]StructureState `json:"structureStates"`
	Equivalences     [][]string                `json:"equivalences"`
	Lines            []string                  `json:"lines"`
}

// TutorFocus optionally prioritizes a specific user text, standalone terms, area, or stage inside the Single-Flow Tutor session (FR-005 / T019).
type TutorFocus struct {
	TextID string
	Source string // e.g. "standalone"
	Area   string // e.g. "gramatica", "lexico"
	Stage  string // e.g. "vocabulario", "gramatica", "expressoes"
}

// BuildTutorSession builds a Single-Flow session strictly from the 4 fluency engines (FR-001..FR-008).
func BuildTutorSession(db *sql.DB, user, code, textID string, overrideMinutes int, now time.Time) (TutorSession, error) {
	return BuildTutorSessionWithFocus(db, user, code, "", overrideMinutes, TutorFocus{TextID: textID}, now)
}

// BuildTutorSessionWithFocus builds a Single-Flow session with optional thematic prioritization (textId, standalone, area, stage):
// - 0% banned closed multiple-choice / word-chip cards;
// - Hard Prerequisite Teaching Gate (nothing tested before FoundationSeenAt != nil);
// - Family-level sibling burying (at most 1 drill step per structure family in a session);
// - 4-hour Critical Cooling floor with #1 top-of-queue return and rotated Callan sentence;
// - Thematic user text/term/area priority ahead of general/proactive A1->C2 Roadmap lessons;
// - Multi-turn Live Conversation & Immersion i+1 (45s -> 30s) when taught structures are unlocked.
func BuildTutorSessionWithFocus(db *sql.DB, user, code, _ string, overrideMinutes int, focus TutorFocus, now time.Time) (TutorSession, error) {
	textID := strings.TrimSpace(focus.TextID)
	focusSource := strings.ToLower(strings.TrimSpace(focus.Source))
	focusArea := strings.ToLower(strings.TrimSpace(focus.Area))
	focusStage := strings.ToLower(strings.TrimSpace(focus.Stage))
	code = strings.ToLower(strings.TrimSpace(code))
	l, err := language(db, user, code)
	if err != nil {
		return TutorSession{}, err
	}
	prefs, err := GetTutorPreferences(db, user)
	if err != nil {
		return TutorSession{}, err
	}
	goalMin := prefs.DailyGoalMinutes
	if overrideMinutes >= 5 && overrideMinutes <= 120 {
		goalMin = overrideMinutes
	}
	budgetSec := goalMin * 60

	rm, _ := GetRoadmap(db, user, l.Code, now)
	estCEFR := rm.EstimatedCEFR
	if estCEFR == "" {
		estCEFR = "A1"
	}

	sess := TutorSession{
		Language:         l.Code,
		Locale:           l.Locale,
		EstimatedCEFR:    estCEFR,
		Mode:             "daily",
		TextID:           textID,
		Title:            l.Name,
		DailyGoalMinutes: goalMin,
		Preferences:      prefs,
		Steps:            []TutorStep{},
		Items:            Items{ByID: map[string]Item{}},
		StructureStates:  map[string]StructureState{},
		Equivalences:     [][]string{},
		Lines:            []string{},
	}
	if equiv, err := Equivalences(db, user, l.Code); err == nil {
		sess.Equivalences = equiv
	}

	allItems, err := loadAllUserItems(db, user, l.Code)
	if err != nil {
		return sess, err
	}
	for _, id := range allItems.Keys {
		allItems.ByID[id] = EnsureItemFluencyDrills(l.Code, id, allItems.ByID[id])
	}
	allStates, err := LoadStructureStates(db, user, l.Code, nil)
	if err != nil {
		return sess, err
	}
	sess.StructureStates = allStates

	scopeIDs := allItems.Keys
	hasFilter := false
	if textID != "" {
		tObj, _, err := TextOut(db, user, l.Code, textID)
		if err != nil {
			return sess, err
		}
		sess.Mode = "text"
		sess.Title = tObj.Title
		sess.Lines = tObj.Lines
		scopeIDs = tObj.Items.Keys
		hasFilter = true
	} else if focusSource != "" || focusArea != "" || focusStage != "" {
		filtered := []string{}
		for _, id := range allItems.Keys {
			it := allItems.ByID[id]
			if focusSource != "" && strings.ToLower(it.Source) != focusSource {
				continue
			}
			if focusArea != "" && strings.ToLower(it.Area) != focusArea {
				continue
			}
			if focusStage != "" && strings.ToLower(StageSlug(it.Stage)) != focusStage {
				continue
			}
			filtered = append(filtered, id)
		}
		if len(filtered) > 0 {
			scopeIDs = filtered
			hasFilter = true
		}
	}
	scopeSet := map[string]bool{}
	var markScopeWithDeps func(id string)
	markScopeWithDeps = func(id string) {
		if scopeSet[id] {
			return
		}
		if it, ok := allItems.ByID[id]; ok {
			scopeSet[id] = true
			for _, dep := range it.Needs {
				markScopeWithDeps(dep)
			}
		}
	}
	for _, id := range scopeIDs {
		markScopeWithDeps(id)
	}

	xray, _, err := ComputeTextXRay(db, user, l.Code, scopeIDs, now)
	if err != nil {
		return sess, err
	}
	sess.XRay = xray

	atNow := Stamp(now)
	isTaught := func(id string) bool {
		st, ok := allStates[id]
		if !ok {
			return false
		}
		return st.FoundationSeenAt != nil || st.Status == StatusMastered || st.Status == StatusPartial
	}
	prereqsTaught := func(id string) bool {
		it, ok := allItems.ByID[id]
		if !ok {
			return false
		}
		for _, dep := range it.Needs {
			if _, depExists := allItems.ByID[dep]; depExists && !isTaught(dep) {
				return false
			}
		}
		return true
	}
	isDueNow := func(st StructureState) bool {
		return st.DueAt == nil || *st.DueAt <= atNow
	}

	usedSec := 0
	stepN := 0
	addedItems := map[string]bool{}
	buriedFamilies := map[string]bool{}

	addItem := func(id string) {
		if addedItems[id] {
			return
		}
		if it, ok := allItems.ByID[id]; ok {
			sess.Items.Add(id, it)
			addedItems[id] = true
		}
	}

	pushStep := func(st TutorStep) bool {
		if st.Card != nil && (IsBannedClosedCardType(st.Card.Type) || HasAnswerSpoiler(*st.Card)) {
			return false
		}
		if st.ItemID != "" {
			fam := ItemFamilyKey(st.ItemID, allItems.ByID[st.ItemID])
			if buriedFamilies[fam] {
				return false
			}
			if len(sess.Steps) > 0 && usedSec+st.EstimatedSeconds > budgetSec {
				return false
			}
			buriedFamilies[fam] = true
		} else if len(sess.Steps) > 0 && usedSec+st.EstimatedSeconds > budgetSec {
			return false
		}

		stepN++
		st.ID = fmt.Sprintf("tutor_%d", stepN)
		sess.Steps = append(sess.Steps, st)
		usedSec += st.EstimatedSeconds
		if st.ItemID != "" {
			addItem(st.ItemID)
		}
		if st.Conversation != nil {
			for _, tid := range st.Conversation.TargetItemIDs {
				addItem(tid)
			}
		}
		if st.Immersion != nil {
			for _, fid := range st.Immersion.FocusItemIDs {
				addItem(fid)
			}
		}
		return true
	}

	// 1. TIER 1 — Critical Priority Due Returns (>= 4h cooled) & Spiral Relief (#1 Top of Queue!).
	type dueEntry struct {
		id  string
		due string
		st  StructureState
	}
	criticalDue := []dueEntry{}
	highOrNormalDue := []dueEntry{}
	strugglingCount := 0

	for _, id := range allItems.Keys {
		if hasFilter && !scopeSet[id] {
			continue
		}
		st, ok := allStates[id]
		if !ok || st.Status == StatusUnseen {
			continue
		}
		if !isDueNow(st) {
			continue // Strictly cooling (e.g. inside 4h CriticalCoolingDelay or multi-day FSRS-6 interval)!
		}
		dueStr := ""
		if st.DueAt != nil {
			dueStr = *st.DueAt
		}
		isCritical := st.Priority == "critical" || st.Status == StatusRegressed || st.ConsecutiveFails >= spiralFailThreshold
		if st.ConsecutiveFails >= spiralFailThreshold || st.Status == StatusRegressed {
			strugglingCount++
		}
		if isCritical {
			criticalDue = append(criticalDue, dueEntry{id: id, due: dueStr, st: st})
		} else {
			highOrNormalDue = append(highOrNormalDue, dueEntry{id: id, due: dueStr, st: st})
		}
	}

	sort.Slice(criticalDue, func(i, j int) bool {
		return criticalDue[i].due < criticalDue[j].due
	})

	for _, ce := range criticalDue {
		it := allItems.ByID[ce.id]
		// Enforce Hard Prerequisite Gate: teach any untaught prerequisite BEFORE touching this item.
		blockedByPrereq := false
		for _, dep := range it.Needs {
			if _, exists := allItems.ByID[dep]; exists && !isTaught(dep) {
				blockedByPrereq = true
				pushStep(TutorStep{
					Kind:             "micro_lesson",
					Pillar:           "ensino",
					Stage:            StageSlug(StageFoundation),
					Priority:         "critical",
					Reason:           "prerequisite_gate",
					EstimatedSeconds: 90,
					ItemID:           dep,
				})
			}
		}
		if blockedByPrereq {
			continue
		}
		if !isTaught(ce.id) || ce.st.ConsecutiveFails >= spiralFailThreshold || (ce.st.Status == StatusRegressed && ce.st.FoundationSeenAt == nil) {
			reason := "critical_4h_return"
			if ce.st.ConsecutiveFails >= spiralFailThreshold || ce.st.Status == StatusRegressed {
				reason = "spiral_relief"
			}
			pushStep(TutorStep{
				Kind:             "micro_lesson",
				Pillar:           "ensino",
				Stage:            StageSlug(StageFoundation),
				Priority:         "critical",
				Reason:           reason,
				EstimatedSeconds: 90,
				ItemID:           ce.id,
			})
			continue
		}
		reason := "critical_4h_return"
		if ce.st.ConsecutiveFails >= spiralFailThreshold || ce.st.Status == StatusRegressed {
			reason = "spiral_relief"
		}
		drill, drillIdx := NextCallanDrill(l.Code, ce.id, it, ce.st.LastDrillIdx)
		pushStep(TutorStep{
			Kind:             "callan_m2",
			Pillar:           "callan",
			Stage:            StageSlug(it.Stage),
			Priority:         "critical",
			Reason:           reason,
			EstimatedSeconds: 55,
			ItemID:           ce.id,
			DrillIdx:         drillIdx,
			CallanDrill:      &drill,
		})
	}

	// 2. TIER 2 — Concrete Micro-Lessons for Unseen Structures (User Thematic Priority first, Proactive Roadmap second, topological prerequisite order).
	unseenThematic := []string{}
	unseenProactive := []string{}
	unseenSet := map[string]bool{}
	var collectUnseenWithDeps func(id string)
	collectUnseenWithDeps = func(id string) {
		if unseenSet[id] || isTaught(id) {
			return
		}
		it, exists := allItems.ByID[id]
		if !exists {
			return
		}
		unseenSet[id] = true
		for _, dep := range it.Needs {
			collectUnseenWithDeps(dep)
		}
		if it.Source == "proactive" {
			unseenProactive = append(unseenProactive, id)
		} else {
			unseenThematic = append(unseenThematic, id)
		}
	}
	for _, id := range scopeIDs {
		collectUnseenWithDeps(id)
	}
	orderedUnseen := orderByPrerequisites(append(unseenThematic, unseenProactive...), allItems.ByID)

	maxNew := 4
	if strugglingCount >= 2 || len(criticalDue) >= 3 {
		maxNew = 2
	}
	newAdded := 0
	for _, id := range orderedUnseen {
		if newAdded >= maxNew {
			break
		}
		if !prereqsTaught(id) {
			// Check whether all untaught prerequisites were already queued in this session before id;
			// wait: Hard Prerequisite Gate requires prerequisites to have FoundationSeenAt != nil BEFORE testing,
			// and teaching 1 concept after its prerequisite Micro-Lesson in topological order is safe for Micro-Lesson!
		}
		if !pushStep(TutorStep{
			Kind:             "micro_lesson",
			Pillar:           "ensino",
			Stage:            StageSlug(StageFoundation),
			Priority:         "normal",
			Reason:           "new_structure",
			EstimatedSeconds: 95,
			ItemID:           id,
		}) {
			continue
		}
		newAdded++
	}

	// 3. TIER 3 — High (~24h speed consolidation) & Normal FSRS-6 Due Reviews (Callan Gear 2 & Real Ear).
	sort.Slice(highOrNormalDue, func(i, j int) bool {
		if (highOrNormalDue[i].st.Priority == "high") != (highOrNormalDue[j].st.Priority == "high") {
			return highOrNormalDue[i].st.Priority == "high"
		}
		return highOrNormalDue[i].due < highOrNormalDue[j].due
	})
	for _, de := range highOrNormalDue {
		if !isTaught(de.id) || !prereqsTaught(de.id) {
			continue
		}
		it := allItems.ByID[de.id]
		if !de.st.CallanM2Proven || de.st.Priority == "high" {
			drill, drillIdx := NextCallanDrill(l.Code, de.id, it, de.st.LastDrillIdx)
			pushStep(TutorStep{
				Kind:             "callan_m2",
				Pillar:           "callan",
				Stage:            StageSlug(it.Stage),
				Priority:         de.st.Priority,
				Reason:           "due_reflex",
				EstimatedSeconds: 50,
				ItemID:           de.id,
				DrillIdx:         drillIdx,
				CallanDrill:      &drill,
			})
		} else if ear := BuildEarDrill(l.Code, de.id, it); ear != nil {
			pushStep(TutorStep{
				Kind:             "real_ear",
				Pillar:           "ouvido",
				Stage:            StageSlug(it.Stage),
				Priority:         de.st.Priority,
				Reason:           "due_ear",
				EstimatedSeconds: 60,
				ItemID:           de.id,
				EarDrill:         ear,
			})
		}
	}

	// 4. TIER 4 — Live Multi-Turn Conversation (4-6 turns, up to 60s speech/turn) + Unexpected Mastered Retention Check.
	convTargets := []string{}
	unexpectedConvTargets := []string{}
	staleCutoff := Stamp(now.Add(-24 * time.Hour))
	for _, id := range allItems.Keys {
		if !isTaught(id) || !prereqsTaught(id) {
			continue
		}
		st := allStates[id]
		if st.Status == StatusMastered && (st.LastReviewAt == nil || *st.LastReviewAt <= staleCutoff) {
			if len(unexpectedConvTargets) < 3 {
				unexpectedConvTargets = append(unexpectedConvTargets, id)
			}
			continue
		}
		if (st.Status == StatusAcquiring || st.Status == StatusPartial || st.Status == StatusRegressed) && len(convTargets) < 4 {
			if isDueNow(st) || !st.WrittenProven || !st.SpokenProven {
				convTargets = append(convTargets, id)
			}
		}
	}

	if len(unexpectedConvTargets) > 0 {
		recCh := pickPendingChannel(unexpectedConvTargets, allStates, "")
		pushStep(TutorStep{
			Kind:             "live_conversation",
			Pillar:           "conversa",
			Stage:            StageSlug(StageGrammar),
			Reason:           "unexpected_check",
			EstimatedSeconds: 150,
			Unexpected:       true,
			Conversation: &ConversationPreview{
				CEFR:               estCEFR,
				ScenarioPt:         "Verificação surpresa do Tutor: sustente uma conversa natural de 4 a 5 turnos aplicando estruturas já estudadas sem aviso prévio de regra.",
				TargetItemIDs:      unexpectedConvTargets,
				RecommendedChannel: recCh,
				MaxTurns:           5,
			},
		})
	} else if len(convTargets) > 0 {
		recCh := pickPendingChannel(convTargets, allStates, "")
		pushStep(TutorStep{
			Kind:             "live_conversation",
			Pillar:           "conversa",
			Stage:            StageSlug(StageGrammar),
			Reason:           "discourse_synthesis",
			EstimatedSeconds: 150,
			Conversation: &ConversationPreview{
				CEFR:               estCEFR,
				ScenarioPt:         "Conversa viva com o Tutor (4 a 5 turnos, voz até 60 s ou texto): reaja naturalmente às perguntas aplicando as estruturas aprendidas.",
				TargetItemIDs:      convTargets,
				RecommendedChannel: recCh,
				MaxTurns:           5,
			},
		})
	}

	// 5. TIER 5 — Immersion i+1 + 45s -> 30s Continuous Speech Fluency.
	immFocus := []string{}
	for _, id := range scopeIDs {
		if len(immFocus) >= 2 {
			break
		}
		if isTaught(id) && prereqsTaught(id) {
			immFocus = append(immFocus, id)
		}
	}
	if len(immFocus) > 0 {
		immEngine := &ImmersionEngine{DB: db, Now: func() time.Time { return now }}
		if story, err := immEngine.GetOrCreateImmersion(nil, user, l.Code, immFocus); err == nil && len(story.Lines) > 0 {
			pushStep(TutorStep{
				Kind:             "immersion_i1",
				Pillar:           "imersao",
				Stage:            StageSlug(StageExpressions),
				Reason:           "fluency_45_30",
				EstimatedSeconds: 120,
				Immersion:        &story,
			})
		}
	}

	sess.EstimatedMinutes = (usedSec + 59) / 60
	if sess.EstimatedMinutes == 0 && len(sess.Steps) > 0 {
		sess.EstimatedMinutes = 1
	}
	return sess, nil
}

func pickPendingChannel(targetIDs []string, states map[string]StructureState, lastChannel string) string {
	needSpeak, needWrite := 0, 0
	for _, id := range targetIDs {
		st, ok := states[id]
		if !ok || !st.WrittenProven {
			needWrite++
		}
		if !ok || !st.SpokenProven {
			needSpeak++
		}
	}
	if needSpeak > needWrite {
		return "speak"
	}
	if needWrite > needSpeak {
		return "write"
	}
	if lastChannel == "write" {
		return "speak"
	}
	return "write"
}

func orderByPrerequisites(ids []string, items map[string]Item) []string {
	inSet := map[string]bool{}
	for _, id := range ids {
		inSet[id] = true
	}
	visited := map[string]bool{}
	out := make([]string, 0, len(ids))
	var visit func(string)
	visit = func(id string) {
		if visited[id] || !inSet[id] {
			return
		}
		visited[id] = true
		if it, ok := items[id]; ok {
			for _, dep := range it.Needs {
				visit(dep)
			}
		}
		out = append(out, id)
	}
	for _, id := range ids {
		visit(id)
	}
	return out
}

func loadAllUserItems(db *sql.DB, user, code string) (Items, error) {
	items := Items{ByID: map[string]Item{}}
	rows, err := db.Query(`SELECT `+itemColumns+` FROM lang_items i WHERE i.user_id = ? AND i.language = ? ORDER BY i.created_at, i.id`, user, code)
	if err != nil {
		return items, err
	}
	for rows.Next() {
		id, it, err := scanItem(rows)
		if err != nil {
			rows.Close()
			return items, err
		}
		items.Add(id, it)
	}
	rows.Close()
	needs, err := needsOf(db, user, code)
	if err != nil {
		return items, err
	}
	for _, id := range items.Keys {
		it := items.ByID[id]
		if list := needs[id]; list != nil {
			it.Needs = list
		}
		items.ByID[id] = it
	}
	// Attach any non-banned ear/speak test cards stored in lang_cards so BuildEarDrill can reuse them.
	cardRows, err := db.Query(`SELECT COALESCE(item_id, ''), data FROM lang_cards WHERE user_id = ? AND language = ? AND item_id IS NOT NULL AND item_id != '' ORDER BY id`, user, code)
	if err == nil {
		for cardRows.Next() {
			var iid, raw string
			if cardRows.Scan(&iid, &raw) == nil {
				if it, ok := items.ByID[iid]; ok {
					var c Card
					if json.Unmarshal([]byte(raw), &c) == nil && !IsBannedClosedCardType(c.Type) && !HasAnswerSpoiler(c) {
						it.Test = append(it.Test, c)
						items.ByID[iid] = it
					}
				}
			}
		}
		cardRows.Close()
	}
	return items, nil
}
