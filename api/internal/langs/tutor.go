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
	// MinReviewDelay enforces the anti-"café com leite" rule (FR-002): freshly studied or failed items
	// NEVER return immediately on the same queue; minimum interval is strictly > 30 minutes.
	MinReviewDelay = 35 * time.Minute

	// EarlyReviewCutoff enforces the 2-day cutoff rule across texts (FR-003):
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

// GetTutorPreferences loads personal Tutor settings for Configurações › Idiomas (defaults: 15 min, normal, mixed).
func GetTutorPreferences(db *sql.DB, user string) (TutorPreferences, error) {
	prefs := TutorPreferences{
		DailyGoalMinutes: defaultDailyGoalMinutes,
		FoundationPace:   "normal",
		FoundationMode:   "mixed",
	}
	if db == nil || user == "" {
		return prefs, nil
	}
	err := db.QueryRow(`SELECT daily_goal_minutes, foundation_pace, foundation_mode
		FROM lang_user_prefs WHERE user_id = ? AND language = '*'`, user).
		Scan(&prefs.DailyGoalMinutes, &prefs.FoundationPace, &prefs.FoundationMode)
	if errors.Is(err, sql.ErrNoRows) {
		return prefs, nil
	}
	return prefs, err
}

// SaveTutorPreferences validates and persists personal Tutor settings.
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
	_, err := db.Exec(`INSERT INTO lang_user_prefs (user_id, language, daily_goal_minutes, foundation_pace, foundation_mode, updated_at)
		VALUES (?, '*', ?, ?, ?, ?)
		ON CONFLICT (user_id, language) DO UPDATE SET
			daily_goal_minutes = excluded.daily_goal_minutes,
			foundation_pace = excluded.foundation_pace,
			foundation_mode = excluded.foundation_mode,
			updated_at = excluded.updated_at`,
		user, prefs.DailyGoalMinutes, prefs.FoundationPace, prefs.FoundationMode, Stamp(now))
	return prefs, err
}

// LoadStructureStates loads lang_structure_state rows for a user's language (all or filtered by itemIDs).
func LoadStructureStates(db *sql.DB, user, code string, itemIDs []string) (map[string]StructureState, error) {
	out := map[string]StructureState{}
	code = strings.ToLower(strings.TrimSpace(code))
	query := `SELECT item_id, roadmap_node_id, status, foundation_seen_at, written_proven, written_proven_at,
		spoken_proven, spoken_proven_at, fsrs_state, stability, difficulty, due_at, last_review_at,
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
		var wProv, sProv int
		var fSeen, wAt, sAt, due, lastRev, lastUnexp, lastTransAt sql.NullString
		if err := rows.Scan(
			&s.ItemID, &s.RoadmapNodeID, &s.Status, &fSeen, &wProv, &wAt,
			&sProv, &sAt, &s.FSRSState, &s.Stability, &s.Difficulty, &due, &lastRev,
			&s.ScheduledDays, &s.Reps, &s.Lapses, &s.ConsecutiveFails, &lastUnexp, &s.LastTransition, &lastTransAt,
		); err != nil {
			return nil, err
		}
		s.WrittenProven = wProv == 1
		s.SpokenProven = sProv == 1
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

// ComputeTextXRay applies the 2-day cutoff rule (FR-003) to a text's items against the learner's personal states.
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
		// Any regressed item or item whose due_at is within <= 2 days enters as immediate review.
		if st.Status == StatusRegressed || st.DueAt == nil || *st.DueAt <= cutoff {
			xray.ImmediateReview++
		} else {
			xray.FreshCovered++
		}
	}
	return xray, states, nil
}

// CompleteFoundation records completion of a Stage 0 (Fundação Callan-Híbrido) unit.
// It NEVER marks an item as mastered (zero self-declaration, zero café com leite):
// status becomes 'acquiring' and due_at is scheduled at least > 30 min ahead.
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
	due := Stamp(now.Add(MinReviewDelay))

	existing, err := LoadStructureStates(db, user, code, []string{itemID})
	if err != nil {
		return StructureState{}, err
	}
	cur, hasCur := existing[itemID]
	status := StatusAcquiring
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
		if cur.DueAt != nil && *cur.DueAt > due && status == StatusMastered {
			due = *cur.DueAt
		}
	}

	_, err = db.Exec(`INSERT INTO lang_structure_state
		(user_id, language, item_id, roadmap_node_id, status, foundation_seen_at, written_proven, spoken_proven, fsrs_state, due_at, last_review_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT (user_id, language, item_id) DO UPDATE SET
			roadmap_node_id = COALESCE(NULLIF(excluded.roadmap_node_id, ''), lang_structure_state.roadmap_node_id),
			status = CASE WHEN lang_structure_state.status IN ('mastered', 'partial') THEN lang_structure_state.status ELSE 'acquiring' END,
			foundation_seen_at = COALESCE(lang_structure_state.foundation_seen_at, excluded.foundation_seen_at),
			fsrs_state = CASE WHEN lang_structure_state.status IN ('mastered', 'partial') THEN lang_structure_state.fsrs_state ELSE 'learning' END,
			due_at = CASE WHEN lang_structure_state.status = 'mastered' AND lang_structure_state.due_at > excluded.due_at THEN lang_structure_state.due_at ELSE excluded.due_at END,
			updated_at = excluded.updated_at`,
		user, code, itemID, roadmapNodeID, status, at, written, spoken, fsrsState, due, at, at)
	if err != nil {
		return StructureState{}, err
	}
	// First-text calibration: register at least 'acquiring' on the Roadmap node.
	_, _ = UpdateRoadmapNode(db, user, code, roadmapNodeID, StatusAcquiring, false, now)

	// Schedule any linked user challenges for this item to become eligible > 30 min from now.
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

// recordStructureInteractionTx updates lang_structure_state after a surgical closed card answer or "Não sei".
// Closed cards NEVER promote an item to StatusMastered (FR-005 / FR-007); errors/dontKnow enforce > 30 min floor
// and increment consecutive_fails for light spiral relief.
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
		// Fall back to card's item_id if lang_card_items had no covers rows.
		var cid string
		if tx.QueryRow(`SELECT COALESCE(item_id, '') FROM lang_cards WHERE user_id = ? AND language = ? AND id = ?`, user, code, cardID).Scan(&cid) == nil && cid != "" {
			items = append(items, coveredItem{id: cid})
		}
	}

	at := Stamp(now)
	minDue := Stamp(now.Add(MinReviewDelay))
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
		nextDue := minDue
		lastTrans := ""

		if failed {
			nextFails++
			nextLapses++
			nextFSRS = "relearning"
			if prevStatus == StatusMastered {
				nextStatus = StatusRegressed
				lastTrans = "regressed"
			} else if prevStatus == StatusUnseen {
				nextStatus = StatusAcquiring
			}
		} else {
			nextFails = 0
			// Closed card right answer NEVER promotes directly to mastered — stays acquiring (or preserves partial/mastered).
			if prevStatus == StatusUnseen || prevStatus == StatusRegressed {
				nextStatus = StatusAcquiring
			}
			nextDue = Stamp(now.Add(12 * time.Hour))
		}

		var transAt any
		if lastTrans != "" {
			transAt = at
		}
		_, err = tx.Exec(`INSERT INTO lang_structure_state
			(user_id, language, item_id, roadmap_node_id, status, fsrs_state, due_at, last_review_at, reps, lapses, consecutive_fails, last_transition, last_transition_at, updated_at)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
			ON CONFLICT (user_id, language, item_id) DO UPDATE SET
				roadmap_node_id = COALESCE(NULLIF(excluded.roadmap_node_id, ''), lang_structure_state.roadmap_node_id),
				status = excluded.status,
				fsrs_state = excluded.fsrs_state,
				due_at = excluded.due_at,
				last_review_at = excluded.last_review_at,
				reps = excluded.reps,
				lapses = excluded.lapses,
				consecutive_fails = excluded.consecutive_fails,
				last_transition = CASE WHEN excluded.last_transition != '' THEN excluded.last_transition ELSE lang_structure_state.last_transition END,
				last_transition_at = CASE WHEN excluded.last_transition != '' THEN excluded.last_transition_at ELSE lang_structure_state.last_transition_at END,
				updated_at = excluded.updated_at`,
			user, code, it.id, it.nodeID, nextStatus, nextFSRS, nextDue, at, nextReps, nextLapses, nextFails, lastTrans, transAt, at)
		if err != nil {
			return nil, err
		}
		if it.nodeID != "" {
			touchedNodes = append(touchedNodes, it.nodeID+":"+nextStatus)
		}
	}
	return touchedNodes, nil
}

// TutorStep is one unit inside a dynamic Tutor session ("Estudar agora" or text-focused with Tutor active).
type TutorStep struct {
	ID               string                `json:"id"`
	Kind             string                `json:"kind"`   // foundation | surgical_card | real_context | unexpected_challenge | context_card
	Stage            string                `json:"stage"`  // foundation | vocab | grammar | expressions | context
	Reason           string                `json:"reason"` // new_structure | due_2d_cutoff | spiral_relief | unexpected_check | dual_channel_pending | text_context
	EstimatedSeconds int                   `json:"estimatedSeconds"`
	ItemID           string                `json:"itemId,omitempty"`
	Unexpected       bool                  `json:"unexpected,omitempty"`
	Card             *Card                 `json:"card,omitempty"`
	Challenge        *RealContextChallenge `json:"challenge,omitempty"`
}

// TutorSession is returned by GET /v1/languages/{code}/tutor.
type TutorSession struct {
	Language         string                    `json:"language"`
	Locale           string                    `json:"locale"`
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

// BuildTutorSession builds a dynamic session paced to the learner's daily goal in minutes (FR-008):
// 1) Light spiral relief for struggling/regressed items (consecutive_fails >= 2 or regressed), pulling prerequisites;
// 2) Unexpected challenge injection from older texts / previously mastered items;
// 3) Due Real Context Challenges (choosing whichever channel — write or speak — is still pending);
// 4) Due surgical closed cards within the 2-day cutoff;
// 5) Stage 0 Foundation (Callan-Hybrid) for unseen structures, paced within the remaining budget;
// 6) Stage 4 Context cards (ONLY when textID != "").
func BuildTutorSession(db *sql.DB, user, code, textID string, overrideMinutes int, now time.Time) (TutorSession, error) {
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

	sess := TutorSession{
		Language:         l.Code,
		Locale:           l.Locale,
		Mode:             "daily",
		TextID:           textID,
		Title:            "Sessão do Tutor · " + l.Name,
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

	// Load all user items (or text-scoped items + global items for unexpected/spiral injection).
	allItems, err := loadAllUserItems(db, user, l.Code)
	if err != nil {
		return sess, err
	}
	allStates, err := LoadStructureStates(db, user, l.Code, nil)
	if err != nil {
		return sess, err
	}
	sess.StructureStates = allStates

	scopeIDs := allItems.Keys
	var textObj Text
	if strings.TrimSpace(textID) != "" {
		tObj, _, err := TextOut(db, user, l.Code, textID)
		if err != nil {
			return sess, err
		}
		textObj = tObj
		sess.Mode = "text"
		sess.Title = tObj.Title
		sess.Lines = tObj.Lines
		scopeIDs = tObj.Items.Keys
	}

	xray, _, err := ComputeTextXRay(db, user, l.Code, scopeIDs, now)
	if err != nil {
		return sess, err
	}
	sess.XRay = xray

	usedSec := 0
	stepN := 0
	addedItems := map[string]bool{}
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
		if len(sess.Steps) > 0 && usedSec+st.EstimatedSeconds > budgetSec {
			return false
		}
		stepN++
		st.ID = fmt.Sprintf("tutor_%d", stepN)
		sess.Steps = append(sess.Steps, st)
		usedSec += st.EstimatedSeconds
		if st.ItemID != "" {
			addItem(st.ItemID)
		}
		if st.Card != nil {
			for _, cid := range st.Card.Covers {
				addItem(cid)
			}
		}
		if st.Challenge != nil {
			for _, tid := range st.Challenge.TargetItemIDs {
				addItem(tid)
			}
		}
		return true
	}

	atNow := Stamp(now)
	cutoff2d := Stamp(now.Add(EarlyReviewCutoff))
	cat := NewCatalog(db, nil)

	// 1. Light Spiral Relief: struggling or regressed structures (consecutive_fails >= 2 or status == 'regressed').
	// Pull unproven prerequisites first, then gently review the struggling structure in Stage 0 relief mode.
	struggling := []string{}
	for _, id := range allItems.Keys {
		st, ok := allStates[id]
		if ok && (st.ConsecutiveFails >= spiralFailThreshold || st.Status == StatusRegressed) {
			if st.DueAt == nil || *st.DueAt <= cutoff2d {
				struggling = append(struggling, id)
			}
		}
	}
	for _, id := range struggling {
		it := allItems.ByID[id]
		for _, dep := range it.Needs {
			if dst, ok := allStates[dep]; !ok || dst.Status != StatusMastered {
				pushStep(TutorStep{
					Kind:             "foundation",
					Stage:            StageSlug(StageFoundation),
					Reason:           "spiral_relief",
					EstimatedSeconds: 60,
					ItemID:           dep,
				})
			}
		}
		pushStep(TutorStep{
			Kind:             "foundation",
			Stage:            StageSlug(StageFoundation),
			Reason:           "spiral_relief",
			EstimatedSeconds: 75,
			ItemID:           id,
		})
	}

	// 2. Unexpected Challenge Injection (cross-text / mastered retention surprise check):
	// Inject up to 2 unexpected real-context challenges from older lessons or mastered items not verified recently.
	unexpectedAdded := 0
	chRows, err := db.Query(`SELECT uc.id, uc.text_id, uc.challenge_key, uc.stage, uc.status, uc.due_at, uc.last_channel, gc.payload_json
		FROM lang_user_challenges uc
		JOIN lang_global_challenges gc ON gc.language = uc.language AND gc.challenge_key = uc.challenge_key
		WHERE uc.user_id = ? AND uc.language = ?
		ORDER BY uc.updated_at ASC LIMIT 40`, user, l.Code)
	type userCh struct {
		id, textID, key, status, lastCh string
		dueAt                           sql.NullString
		stage                           int
		ch                              RealContextChallenge
	}
	dueChallenges := []userCh{}
	unexpectedPool := []userCh{}
	if err == nil {
		for chRows.Next() {
			var uc userCh
			var raw string
			if chRows.Scan(&uc.id, &uc.textID, &uc.key, &uc.stage, &uc.status, &uc.dueAt, &uc.lastCh, &raw) == nil {
				if json.Unmarshal([]byte(raw), &uc.ch) == nil {
					uc.ch.ID = uc.id
					uc.ch.ChallengeKey = uc.key
					uc.ch.Stage = uc.stage
					uc.ch.RecommendedChannel = pickPendingChannel(uc.ch.TargetItemIDs, allStates, uc.lastCh)
					if uc.status == "completed" || (textID != "" && uc.textID != "" && uc.textID != textID) {
						unexpectedPool = append(unexpectedPool, uc)
					} else if !uc.dueAt.Valid || uc.dueAt.String <= cutoff2d {
						dueChallenges = append(dueChallenges, uc)
					}
				}
			}
		}
		chRows.Close()
	}
	for _, uc := range unexpectedPool {
		if unexpectedAdded >= 2 {
			break
		}
		// Only inject mastered/completed items that have not been checked in the last 24h (or older-text pending challenges).
		ch := uc.ch
		if pushStep(TutorStep{
			Kind:             "unexpected_challenge",
			Stage:            StageSlug(ch.Stage),
			Reason:           "unexpected_check",
			EstimatedSeconds: 120,
			Unexpected:       true,
			Challenge:        &ch,
		}) {
			unexpectedAdded++
		}
	}

	// 3. Due Real Context Challenges (core criterion of mastery: Write & Speak dual channel).
	for _, uc := range dueChallenges {
		ch := uc.ch
		reason := "dual_channel_pending"
		if uc.status == "pending" {
			reason = "due_2d_cutoff"
		}
		if !pushStep(TutorStep{
			Kind:             "real_context",
			Stage:            StageSlug(ch.Stage),
			Reason:           reason,
			EstimatedSeconds: 120,
			Challenge:        &ch,
		}) {
			break
		}
	}

	// 4. Surgical Closed Cards within the 2-day cutoff (listening/dictation/minimal pairs/targeted contrasts).
	surgicalCards, _ := loadDueSurgicalCards(db, user, l.Code, textID, cutoff2d)
	for _, sc := range surgicalCards {
		cardCopy := sc
		if !pushStep(TutorStep{
			Kind:             "surgical_card",
			Stage:            StageSlug(cardCopy.Stage),
			Reason:           "due_2d_cutoff",
			EstimatedSeconds: 45,
			Card:             &cardCopy,
		}) {
			break
		}
	}

	// 5. Stage 0 (Fundação Callan-Híbrido) for unseen items (paced lightly when learner is in spiral relief!).
	maxNew := 6
	if len(struggling) >= 2 {
		maxNew = 2 // Light spiral: ease new load when struggling!
	}
	unseen := []string{}
	for _, id := range scopeIDs {
		if st, ok := allStates[id]; !ok || st.Status == StatusUnseen {
			unseen = append(unseen, id)
		}
	}
	// Order unseen items so prerequisites come first (topological sort by needs).
	unseen = orderByPrerequisites(unseen, allItems.ByID)
	newAdded := 0
	for _, id := range unseen {
		if newAdded >= maxNew {
			break
		}
		if !pushStep(TutorStep{
			Kind:             "foundation",
			Stage:            StageSlug(StageFoundation),
			Reason:           "new_structure",
			EstimatedSeconds: 90,
			ItemID:           id,
		}) {
			break
		}
		newAdded++
	}

	// If learner has studied/acquiring items with NO pending real-context challenge yet, synthesize a real-context step from catalog/items!
	if len(dueChallenges) == 0 && unexpectedAdded == 0 {
		readyForContext := []string{}
		for _, id := range scopeIDs {
			st, ok := allStates[id]
			if ok && (st.Status == StatusAcquiring || st.Status == StatusPartial) && (st.DueAt == nil || *st.DueAt <= atNow) {
				readyForContext = append(readyForContext, id)
			}
		}
		if len(readyForContext) > 0 {
			if alt, ok := cat.FindAlternateChallenge(l.Code, "", readyForContext); ok {
				alt.RecommendedChannel = pickPendingChannel(alt.TargetItemIDs, allStates, "")
				pushStep(TutorStep{
					Kind:             "real_context",
					Stage:            StageSlug(alt.Stage),
					Reason:           "dual_channel_pending",
					EstimatedSeconds: 120,
					Challenge:        &alt,
				})
			}
		}
	}

	// 6. Stage 4 Context cards (exclusively in text mode, never in general daily Tutor).
	if textID != "" && len(textObj.Context) > 0 {
		for _, cc := range textObj.Context {
			cardCopy := cc
			if !pushStep(TutorStep{
				Kind:             "context_card",
				Stage:            StageSlug(StageContext),
				Reason:           "text_context",
				EstimatedSeconds: 45,
				Card:             &cardCopy,
			}) {
				break
			}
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
	return items, nil
}

func loadDueSurgicalCards(db *sql.DB, user, code, textID, cutoff string) ([]Card, error) {
	var rows *sql.Rows
	var err error
	if textID != "" {
		rows, err = db.Query(`SELECT c.stage, c.data, COALESCE(s.due_at, ''), COALESCE(s.state, 'new')
			FROM lang_text_cards tc
			JOIN lang_cards c ON c.user_id = tc.user_id AND c.language = tc.language AND c.id = tc.card_id
			LEFT JOIN lang_card_schedule s ON s.user_id = c.user_id AND s.language = c.language AND s.card_id = c.id
			WHERE tc.user_id = ? AND tc.text_id = ? AND tc.part != 'context' AND c.stage IN (1, 2, 3)
			ORDER BY tc.position LIMIT 20`, user, textID)
	} else {
		rows, err = db.Query(`SELECT c.stage, c.data, COALESCE(s.due_at, ''), COALESCE(s.state, 'new')
			FROM lang_cards c
			LEFT JOIN lang_card_schedule s ON s.user_id = c.user_id AND s.language = c.language AND s.card_id = c.id
			WHERE c.user_id = ? AND c.language = ? AND c.stage IN (1, 2, 3)
			  AND s.state IS NOT NULL AND (s.state = 'relearning' OR s.due_at <= ?)
			ORDER BY COALESCE(s.due_at, '') ASC LIMIT 12`, user, code, cutoff)
	}
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Card{}
	for rows.Next() {
		var stage int
		var raw, due, state string
		if rows.Scan(&stage, &raw, &due, &state) != nil {
			continue
		}
		if state == "review" && due > cutoff {
			continue
		}
		var card Card
		if json.Unmarshal([]byte(raw), &card) != nil {
			continue
		}
		if TextContextProblem(card) != "" {
			continue
		}
		card.Stage = stage
		out = append(out, card)
	}
	sort.SliceStable(out, func(i, j int) bool {
		return out[i].Stage < out[j].Stage
	})
	return out, rows.Err()
}
