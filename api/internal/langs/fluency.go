package langs

import (
	"database/sql"
	"fmt"
	"math"
	"strings"
	"time"
)

const (
	// CriticalCoolingDelay enforces the 4-hour cooling floor (FR-008 / SC-002) for newly taught,
	// failed, or help-assisted structures before returning at #1 top of queue with a fresh stimulus.
	CriticalCoolingDelay = 4 * time.Hour

	// HighConsolidationDelay consolidates accurate-but-slow (mentally translated) responses (~24h).
	HighConsolidationDelay = 24 * time.Hour

	// Reflex latency thresholds distinguishing automatic fluency ("good") from mental translation ("hard").
	FastSpeakReflexMs = 4500
	FastWriteReflexMs = 14000

	// FSRS-6 target retention (92%) parameters.
	fsrsTargetRetention = 0.92
	fsrsMaxDays         = 365
)

// ItemFamilyKey groups sibling activities/senses of the same lexical/structural root so touching
// one item buries all siblings from the active session queue immediately (FR-008 / SC-002).
func ItemFamilyKey(id string, it Item) string {
	id = strings.ToLower(strings.TrimSpace(id))
	if it.Kind == "sense" && strings.TrimSpace(it.Word) != "" {
		return "word:" + strings.ToLower(strings.TrimSpace(it.Word))
	}
	if idx := strings.Index(id, "__"); idx > 0 {
		return id[:idx]
	}
	return id
}

func exampleTargetSentences(it Item) []string {
	out := []string{}
	seen := map[string]bool{}
	push := func(s string) {
		s = strings.TrimSpace(s)
		if idx := strings.Index(s, " = "); idx > 0 {
			s = strings.TrimSpace(s[:idx])
		}
		c := Clean(s)
		if c == "" || seen[c] {
			return
		}
		seen[c] = true
		out = append(out, s)
	}
	for _, ex := range it.Ex {
		push(ex)
	}
	if it.Mold != nil && it.Mold.Matrix != nil {
		push(it.Mold.Matrix.Affirmative)
		push(it.Mold.Matrix.Negative)
	}
	if strings.TrimSpace(it.Say) != "" && len(strings.Fields(it.Say)) >= 2 {
		push(it.Say)
	}
	return out
}

// EnsureItemFluencyDrills guarantees every item (including upgraded schema_version=1 items)
// has concrete Gear 1 guided drills and at least 2 distinct Gear 2 spaced drills for rotation.
func EnsureItemFluencyDrills(code, id string, it Item) Item {
	sentences := exampleTargetSentences(it)
	gear1Count := 0
	gear2Count := 0
	existingTargets := map[string]bool{}

	for i := range it.FoundationDrills {
		d := &it.FoundationDrills[i]
		existingTargets[Clean(d.Target)] = true
		if d.StarterCue == "" && d.Cue != "" {
			d.StarterCue = d.Cue
		}
		if d.Gear == 0 {
			if d.Kind == "repeat" || gear1Count == 0 {
				d.Gear = 1
			} else {
				d.Gear = 2
			}
		}
		if d.StarterCue == "" && strings.TrimSpace(d.Target) != "" {
			fields := strings.Fields(d.Target)
			if len(fields) >= 2 {
				d.StarterCue = fields[0] + " " + fields[1] + "..."
			} else if len(fields) == 1 {
				d.StarterCue = fields[0] + "..."
			}
		}
		if d.DirectionPt == "" {
			lower := strings.ToLower(d.Target)
			switch {
			case strings.HasPrefix(lower, "no,") || strings.Contains(lower, "n't") || strings.Contains(lower, " not "):
				d.DirectionPt = "Negativa"
			case strings.HasPrefix(lower, "yes,"):
				d.DirectionPt = "Afirmativa"
			default:
				d.DirectionPt = "Frase completa"
			}
		}
		if d.PromptTarget == "" && d.Gear == 2 {
			if it.Mold != nil && it.Mold.Matrix != nil && strings.TrimSpace(it.Mold.Matrix.Question) != "" {
				d.PromptTarget = strings.TrimSpace(it.Mold.Matrix.Question)
			} else {
				d.PromptTarget = d.Target
			}
		}
		if d.Gear == 1 {
			gear1Count++
		} else {
			gear2Count++
		}
	}

	if gear1Count == 0 {
		first := strings.TrimSpace(it.Say)
		if len(sentences) > 0 {
			first = sentences[0]
		}
		if first == "" {
			first = strings.TrimSpace(it.Label)
		}
		it.FoundationDrills = append([]FoundationDrill{{
			Gear:       1,
			Kind:       "repeat",
			StarterCue: starterFromSentence(first),
			PromptPt:   "Ouça 2x e fale em voz alta para sentir a estrutura:",
			Target:     first,
		}}, it.FoundationDrills...)
	}

	// Synthesize distinct Gear 2 drills from examples/matrix if fewer than 2 exist.
	for _, s := range sentences {
		if gear2Count >= 2 {
			break
		}
		if existingTargets[Clean(s)] {
			continue
		}
		existingTargets[Clean(s)] = true
		promptQ := s
		if it.Mold != nil && it.Mold.Matrix != nil && strings.TrimSpace(it.Mold.Matrix.Question) != "" && gear2Count == 0 {
			promptQ = strings.TrimSpace(it.Mold.Matrix.Question)
		}
		it.FoundationDrills = append(it.FoundationDrills, FoundationDrill{
			Gear:         2,
			Kind:         "answer",
			DirectionPt:  fmt.Sprintf("Use %q (%s)", it.Label, it.Meaning),
			StarterCue:   starterFromSentence(s),
			PromptPt:     "Ouça 2x sem ler e responda em frase completa:",
			PromptTarget: promptQ,
			Target:       s,
		})
		gear2Count++
	}

	if gear2Count < 2 {
		// Ensure at least 2 distinct Gear 2 stimuli so rotation never serves the exact same string twice in a row.
		baseTarget := strings.TrimSpace(it.Say)
		if baseTarget == "" && len(sentences) > 0 {
			baseTarget = sentences[0]
		}
		if baseTarget == "" {
			baseTarget = strings.TrimSpace(it.Label)
		}
		if !existingTargets[Clean(baseTarget)] {
			it.FoundationDrills = append(it.FoundationDrills, FoundationDrill{
				Gear:         2,
				Kind:         "answer",
				DirectionPt:  fmt.Sprintf("Aplique %s", it.Label),
				StarterCue:   starterFromSentence(baseTarget),
				PromptPt:     "Ouça 2x e produza a frase natural:",
				PromptTarget: baseTarget,
				Target:       baseTarget,
			})
			gear2Count++
		}
		if gear2Count < 2 && it.Mold != nil && it.Mold.Matrix != nil {
			for _, cand := range []string{it.Mold.Matrix.Negative, it.Mold.Matrix.Question, it.Mold.Matrix.Affirmative} {
				cand = strings.TrimSpace(cand)
				if cand != "" && !existingTargets[Clean(cand)] {
					it.FoundationDrills = append(it.FoundationDrills, FoundationDrill{
						Gear:         2,
						Kind:         "answer",
						DirectionPt:  "Forma natural",
						StarterCue:   starterFromSentence(cand),
						PromptPt:     "Ouça 2x e responda sem traduzir:",
						PromptTarget: cand,
						Target:       cand,
					})
					gear2Count++
					if gear2Count >= 2 {
						break
					}
				}
			}
		}
	}
	return it
}

func starterFromSentence(s string) string {
	fields := strings.Fields(strings.TrimSpace(s))
	if len(fields) >= 2 {
		return fields[0] + " " + fields[1] + "..."
	}
	if len(fields) == 1 {
		return fields[0] + "..."
	}
	return ""
}

// NextCallanDrill picks a Gear 2 Callan drill strictly rotating past lastIdx so every return uses a fresh stimulus.
func NextCallanDrill(code, id string, it Item, lastIdx int) (FoundationDrill, int) {
	enriched := EnsureItemFluencyDrills(code, id, it)
	gear2Indices := []int{}
	for idx, d := range enriched.FoundationDrills {
		if d.Gear >= 2 {
			gear2Indices = append(gear2Indices, idx)
		}
	}
	if len(gear2Indices) == 0 {
		for idx := range enriched.FoundationDrills {
			gear2Indices = append(gear2Indices, idx)
		}
	}
	if len(gear2Indices) == 0 {
		return FoundationDrill{
			Gear:         2,
			Kind:         "answer",
			DirectionPt:  "Frase completa",
			PromptPt:     "Ouça 2x e produza:",
			PromptTarget: it.Label,
			Target:       it.Label,
		}, 0
	}
	pickPos := 0
	for pos, fullIdx := range gear2Indices {
		if fullIdx == lastIdx {
			pickPos = (pos + 1) % len(gear2Indices)
			break
		}
	}
	chosenIdx := gear2Indices[pickPos]
	return enriched.FoundationDrills[chosenIdx], chosenIdx
}

// BuildEarDrill extracts an Engine 2 (Ouvido Real) connected-speech dictation or surgical minimal-pair contrast.
func BuildEarDrill(code, id string, it Item) *EarDrill {
	for _, c := range it.Test {
		if c.Type == "dictation" && strings.TrimSpace(c.SayText()) != "" && !HasAnswerSpoiler(c) {
			note := strings.TrimSpace(c.Expl)
			if note == "" {
				note = connectedSpeechNote(c.SayText())
			}
			return &EarDrill{
				Kind:            "dictation",
				Say:             strings.TrimSpace(c.SayText()),
				Accept:          c.Accept,
				ConnectedNotePt: note,
			}
		}
		if c.Type == "minimal_pair" && len(c.Pair) == 2 {
			return &EarDrill{
				Kind:          "contrast",
				Say:           c.Pair[0],
				Pair:          c.Pair,
				TargetWord:    c.Pair[0],
				PhoneticTipPt: strings.TrimSpace(c.Expl),
			}
		}
	}
	sentences := exampleTargetSentences(it)
	if len(sentences) > 0 {
		s := sentences[len(sentences)-1]
		return &EarDrill{
			Kind:            "dictation",
			Say:             s,
			ConnectedNotePt: connectedSpeechNote(s),
		}
	}
	return nil
}

func connectedSpeechNote(sentence string) string {
	lower := strings.ToLower(sentence)
	switch {
	case strings.Contains(lower, "n't"):
		return "Repare na contração negativa: na fala conectada o 't' final quase não explode antes da próxima consoante."
	case strings.Contains(lower, "'re") || strings.Contains(lower, "'m") || strings.Contains(lower, "'s"):
		return "Repare na redução do verbo auxiliar colado ao sujeito no ritmo natural."
	case strings.Contains(lower, "gonna") || strings.Contains(lower, "going to"):
		return "Na fala cotidiana rápida, 'going to' conecta-se em um único bloco rítmico."
	default:
		return "Preste atenção às palavras funcionais átonas que se ligam às palavras de conteúdo."
	}
}

// computeFSRS6GoodInterval computes the next review interval in days at 92% desired retention.
func computeFSRS6GoodInterval(prevStability, prevDifficulty float64, prevDays, reps int) (stability, difficulty float64, days int) {
	difficulty = prevDifficulty
	if difficulty < 1 || difficulty > 10 {
		difficulty = 5.0
	}
	difficulty = math.Max(1.0, math.Min(10.0, difficulty-0.15))

	if prevStability < 1.0 || reps <= 1 {
		stability = 2.6
		days = 2
		return stability, difficulty, days
	}
	// FSRS-6 exponential memory stability gain modulated by difficulty & 92% target retention factor.
	growth := 2.35 - (difficulty-1.0)*0.08
	if growth < 1.55 {
		growth = 1.55
	}
	stability = math.Min(float64(fsrsMaxDays)/0.72, prevStability*growth)
	// Interval I(S, R=0.92) = S * (9/1) * (R^(-2) - 1) / (19/81 * 9) ~= S * 0.768
	rawDays := int(math.Round(stability * 0.77))
	if rawDays <= prevDays {
		rawDays = prevDays + 2
	}
	if rawDays < 2 {
		rawDays = 2
	}
	if rawDays > fsrsMaxDays {
		rawDays = fsrsMaxDays
	}
	return stability, difficulty, rawDays
}

// CallanAttemptRequest grades one Callan Gear 2 response with measured reaction latency.
type CallanAttemptRequest struct {
	ItemID     string `json:"itemId"`
	DrillIdx   int    `json:"drillIdx"`
	Channel    string `json:"channel"` // speak | write
	Response   string `json:"response"`
	ReactionMs int    `json:"reactionMs"`
	UsedHelp   bool   `json:"usedHelp"`
}

// CallanAttemptResponse returns the speed-aware FSRS verdict and immediate Callan correction payload.
type CallanAttemptResponse struct {
	Pass                 bool           `json:"pass"`
	Rating               string         `json:"rating"` // again | hard | good
	Channel              string         `json:"channel"`
	Transcript           string         `json:"transcript"`
	NeedsImmediateRepeat bool           `json:"needsImmediateRepeat"`
	ModelSentence        string         `json:"modelSentence"`
	FeedbackPt           string         `json:"feedbackPt"`
	ReactionMs           int            `json:"reactionMs"`
	State                StructureState `json:"state"`
}

// RecordCallanAttempt grades a Callan Gear 2 drill deterministically ($0 AI tokens),
// enforces Callan instant correction on mistakes, and applies speed-aware FSRS-6 (92% retention) + 4h Critical Cooling.
func RecordCallanAttempt(db *sql.DB, user, code string, req CallanAttemptRequest, now time.Time) (CallanAttemptResponse, error) {
	code = strings.ToLower(strings.TrimSpace(code))
	itemID := strings.TrimSpace(req.ItemID)
	if itemID == "" {
		return CallanAttemptResponse{}, ErrInvalidAnswer
	}
	channel := strings.ToLower(strings.TrimSpace(req.Channel))
	if channel == "" {
		channel = "speak"
	}
	if channel != "speak" && channel != "write" {
		return CallanAttemptResponse{}, ErrInvalidChannel
	}

	allItems, err := loadAllUserItems(db, user, code)
	if err != nil {
		return CallanAttemptResponse{}, err
	}
	it, ok := allItems.ByID[itemID]
	if !ok {
		return CallanAttemptResponse{}, ErrNotFound
	}
	it = EnsureItemFluencyDrills(code, itemID, it)
	if len(it.FoundationDrills) == 0 {
		return CallanAttemptResponse{}, ErrInvalidAnswer
	}
	drillIdx := req.DrillIdx
	if drillIdx < 0 || drillIdx >= len(it.FoundationDrills) {
		drillIdx = len(it.FoundationDrills) - 1
	}
	drill := it.FoundationDrills[drillIdx]

	equiv, _ := Equivalences(db, user, code)
	respText := strings.TrimSpace(req.Response)
	accurate := false
	if respText != "" {
		if Same(respText, drill.Target, equiv) {
			accurate = true
		} else {
			for _, acc := range drill.Accept {
				if Same(respText, acc, equiv) {
					accurate = true
					break
				}
			}
		}
	}

	states, err := LoadStructureStates(db, user, code, []string{itemID})
	if err != nil {
		return CallanAttemptResponse{}, err
	}
	cur := states[itemID]
	nodeID := cur.RoadmapNodeID
	if nodeID == "" {
		nodeID = ResolveRoadmapNode(code, it)
	}

	at := Stamp(now)
	nextStatus := cur.Status
	if nextStatus == "" || nextStatus == StatusUnseen {
		nextStatus = StatusAcquiring
	}
	stability := cur.Stability
	difficulty := cur.Difficulty
	if difficulty <= 0 {
		difficulty = 5.0
	}
	schedDays := cur.ScheduledDays
	reps := cur.Reps + 1
	lapses := cur.Lapses
	fails := cur.ConsecutiveFails
	callanProven := cur.CallanM2Proven

	var (
		rating      string
		priority    string
		fsrsState   string
		nextDue     string
		feedbackPt  string
		needsRepeat bool
		pass        bool
	)

	thresholdMs := FastSpeakReflexMs
	if channel == "write" {
		thresholdMs = FastWriteReflexMs
	}

	switch {
	case !accurate || req.UsedHelp:
		pass = false
		rating = "again"
		priority = "critical"
		fsrsState = "relearning"
		needsRepeat = true
		fails++
		lapses++
		difficulty = math.Min(10.0, difficulty+0.4)
		stability = math.Max(0.5, stability*0.5)
		schedDays = 0
		nextDue = Stamp(now.Add(CriticalCoolingDelay))
		if req.UsedHelp && accurate {
			feedbackPt = "Você chegou na frase com o botão de socorro. Repita a frase natural uma vez agora; ela voltará em prioridade crítica após 4 horas com uma frase nova."
		} else {
			feedbackPt = "Ouça a forma natural exata e repita uma vez antes de seguir. Ela volta no topo da sua fila após 4 horas em nova frase."
		}
	case req.ReactionMs > thresholdMs:
		pass = true
		rating = "hard"
		priority = "high"
		fsrsState = "learning"
		fails = 0
		callanProven = true
		stability = math.Max(1.2, stability*1.2)
		schedDays = 1
		nextDue = Stamp(now.Add(HighConsolidationDelay))
		feedbackPt = "Estrutura certa, mas o tempo de resposta indicou tradução mental. Agendada em prioridade alta (~24 h) para ganhar reflexo automático."
	default:
		pass = true
		rating = "good"
		priority = "normal"
		fsrsState = "review"
		fails = 0
		callanProven = true
		stability, difficulty, schedDays = computeFSRS6GoodInterval(stability, difficulty, schedDays, reps)
		nextDue = Stamp(now.Add(time.Duration(schedDays) * 24 * time.Hour))
		feedbackPt = fmt.Sprintf("Reflexo rápido e natural! Próxima revisão desta estrutura em %d dias.", schedDays)
	}

	callanInt := 0
	if callanProven {
		callanInt = 1
	}
	_, err = db.Exec(`INSERT INTO lang_structure_state
		(user_id, language, item_id, roadmap_node_id, status, foundation_seen_at, priority, last_reaction_ms,
		 callan_m2_proven, last_drill_idx, fsrs_state, stability, difficulty, due_at, last_review_at,
		 scheduled_days, reps, lapses, consecutive_fails, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT (user_id, language, item_id) DO UPDATE SET
			roadmap_node_id = COALESCE(NULLIF(excluded.roadmap_node_id, ''), lang_structure_state.roadmap_node_id),
			status = CASE WHEN lang_structure_state.status IN ('partial', 'mastered') THEN lang_structure_state.status ELSE excluded.status END,
			foundation_seen_at = COALESCE(lang_structure_state.foundation_seen_at, excluded.foundation_seen_at),
			priority = excluded.priority,
			last_reaction_ms = excluded.last_reaction_ms,
			callan_m2_proven = MAX(lang_structure_state.callan_m2_proven, excluded.callan_m2_proven),
			last_drill_idx = excluded.last_drill_idx,
			fsrs_state = excluded.fsrs_state,
			stability = excluded.stability,
			difficulty = excluded.difficulty,
			due_at = excluded.due_at,
			last_review_at = excluded.last_review_at,
			scheduled_days = excluded.scheduled_days,
			reps = excluded.reps,
			lapses = excluded.lapses,
			consecutive_fails = excluded.consecutive_fails,
			updated_at = excluded.updated_at`,
		user, code, itemID, nodeID, nextStatus, at, priority, req.ReactionMs,
		callanInt, drillIdx, fsrsState, stability, difficulty, nextDue, at,
		schedDays, reps, lapses, fails, at)
	if err != nil {
		return CallanAttemptResponse{}, err
	}

	updated, err := LoadStructureStates(db, user, code, []string{itemID})
	if err != nil {
		return CallanAttemptResponse{}, err
	}
	return CallanAttemptResponse{
		Pass:                 pass,
		Rating:               rating,
		Channel:              channel,
		Transcript:           respText,
		NeedsImmediateRepeat: needsRepeat,
		ModelSentence:        drill.Target,
		FeedbackPt:           feedbackPt,
		ReactionMs:           req.ReactionMs,
		State:                updated[itemID],
	}, nil
}

// EarAttemptRequest grades an Engine 2 (Ouvido Real) connected-speech dictation or surgical sound contrast.
type EarAttemptRequest struct {
	ItemID   string   `json:"itemId"`
	Kind     string   `json:"kind"` // dictation | contrast
	Expected string   `json:"expected"`
	Accept   []string `json:"accept,omitempty"`
	Response string   `json:"response"`
	UsedHelp bool     `json:"usedHelp"`
}

// EarAttemptResponse returns word-by-word connected-speech diff and updated FSRS-6 state.
type EarAttemptResponse struct {
	Pass            bool           `json:"pass"`
	Expected        string         `json:"expected"`
	WordDiff        []EarWordDiff  `json:"wordDiff"`
	ConnectedNotePt string         `json:"connectedNotePt"`
	FeedbackPt      string         `json:"feedbackPt"`
	State           StructureState `json:"state"`
}

// RecordEarAttempt grades connected-speech dictation or minimal-pair contrast ($0 AI tokens).
func RecordEarAttempt(db *sql.DB, user, code string, req EarAttemptRequest, now time.Time) (EarAttemptResponse, error) {
	code = strings.ToLower(strings.TrimSpace(code))
	itemID := strings.TrimSpace(req.ItemID)
	expected := strings.TrimSpace(req.Expected)
	if itemID == "" || expected == "" {
		return EarAttemptResponse{}, ErrInvalidAnswer
	}
	allItems, err := loadAllUserItems(db, user, code)
	if err != nil {
		return EarAttemptResponse{}, err
	}
	it, ok := allItems.ByID[itemID]
	if !ok {
		return EarAttemptResponse{}, ErrNotFound
	}
	equiv, _ := Equivalences(db, user, code)
	resp := strings.TrimSpace(req.Response)

	accurate := false
	if resp != "" && !req.UsedHelp {
		if Same(resp, expected, equiv) {
			accurate = true
		} else {
			for _, acc := range req.Accept {
				if Same(resp, acc, equiv) {
					accurate = true
					break
				}
			}
		}
	}

	wordDiff := buildEarWordDiff(expected, resp)
	note := connectedSpeechNote(expected)
	if ed := BuildEarDrill(code, itemID, it); ed != nil && ed.ConnectedNotePt != "" {
		note = ed.ConnectedNotePt
	}

	states, err := LoadStructureStates(db, user, code, []string{itemID})
	if err != nil {
		return EarAttemptResponse{}, err
	}
	cur := states[itemID]
	nodeID := cur.RoadmapNodeID
	if nodeID == "" {
		nodeID = ResolveRoadmapNode(code, it)
	}
	at := Stamp(now)
	stability := cur.Stability
	difficulty := cur.Difficulty
	if difficulty <= 0 {
		difficulty = 5.0
	}
	schedDays := cur.ScheduledDays
	reps := cur.Reps + 1
	lapses := cur.Lapses
	fails := cur.ConsecutiveFails
	earProven := cur.EarProven
	priority := "critical"
	fsrsState := "relearning"
	nextDue := Stamp(now.Add(CriticalCoolingDelay))
	feedbackPt := "Compare palavra por palavra onde a fala rápida juntou os sons. Volta em prioridade crítica após 4 horas."

	if accurate {
		earProven = true
		priority = "normal"
		fsrsState = "review"
		fails = 0
		stability, difficulty, schedDays = computeFSRS6GoodInterval(stability, difficulty, schedDays, reps)
		nextDue = Stamp(now.Add(time.Duration(schedDays) * 24 * time.Hour))
		feedbackPt = fmt.Sprintf("Ouvido afiado! Você decodificou a fala conectada com precisão (próxima revisão em %d dias).", schedDays)
	} else {
		fails++
		lapses++
		difficulty = math.Min(10.0, difficulty+0.35)
		stability = math.Max(0.5, stability*0.55)
		schedDays = 0
	}

	earInt := 0
	if earProven {
		earInt = 1
	}
	nextStatus := cur.Status
	if nextStatus == "" || nextStatus == StatusUnseen {
		nextStatus = StatusAcquiring
	}
	_, err = db.Exec(`INSERT INTO lang_structure_state
		(user_id, language, item_id, roadmap_node_id, status, foundation_seen_at, priority, ear_proven,
		 fsrs_state, stability, difficulty, due_at, last_review_at, scheduled_days, reps, lapses, consecutive_fails, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT (user_id, language, item_id) DO UPDATE SET
			roadmap_node_id = COALESCE(NULLIF(excluded.roadmap_node_id, ''), lang_structure_state.roadmap_node_id),
			status = CASE WHEN lang_structure_state.status IN ('partial', 'mastered') THEN lang_structure_state.status ELSE excluded.status END,
			foundation_seen_at = COALESCE(lang_structure_state.foundation_seen_at, excluded.foundation_seen_at),
			priority = excluded.priority,
			ear_proven = MAX(lang_structure_state.ear_proven, excluded.ear_proven),
			fsrs_state = excluded.fsrs_state,
			stability = excluded.stability,
			difficulty = excluded.difficulty,
			due_at = excluded.due_at,
			last_review_at = excluded.last_review_at,
			scheduled_days = excluded.scheduled_days,
			reps = excluded.reps,
			lapses = excluded.lapses,
			consecutive_fails = excluded.consecutive_fails,
			updated_at = excluded.updated_at`,
		user, code, itemID, nodeID, nextStatus, at, priority, earInt,
		fsrsState, stability, difficulty, nextDue, at, schedDays, reps, lapses, fails, at)
	if err != nil {
		return EarAttemptResponse{}, err
	}

	updated, err := LoadStructureStates(db, user, code, []string{itemID})
	if err != nil {
		return EarAttemptResponse{}, err
	}
	return EarAttemptResponse{
		Pass:            accurate,
		Expected:        expected,
		WordDiff:        wordDiff,
		ConnectedNotePt: note,
		FeedbackPt:      feedbackPt,
		State:           updated[itemID],
	}, nil
}

func buildEarWordDiff(expected, heard string) []EarWordDiff {
	expRaw := strings.Fields(expected)
	heardRaw := strings.Fields(heard)
	diff := make([]EarWordDiff, 0, max(len(expRaw), len(heardRaw)))
	for i, ew := range expRaw {
		if i >= len(heardRaw) {
			diff = append(diff, EarWordDiff{Word: "", Expected: ew, Status: "missing"})
			continue
		}
		hw := heardRaw[i]
		if Clean(ew) == Clean(hw) {
			diff = append(diff, EarWordDiff{Word: hw, Expected: ew, Status: "ok"})
		} else {
			diff = append(diff, EarWordDiff{Word: hw, Expected: ew, Status: "wrong"})
		}
	}
	for i := len(expRaw); i < len(heardRaw); i++ {
		diff = append(diff, EarWordDiff{Word: heardRaw[i], Status: "extra"})
	}
	return diff
}
