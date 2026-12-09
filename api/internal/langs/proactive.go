package langs

import (
	"context"
	"database/sql"
	"encoding/json"
	"strings"
	"time"
)

// EnsureProactiveCurriculum guarantees the Tutor proactively leads the learner along the Canonical A1->C2 Roadmap
// even when the learner has pasted 0 texts (FR-005 / SC-003).
// It reuses the Cross-User Global Catalog at 0 AI tokens whenever another learner already unlocked that node,
// or generates a lean micro-batch of 2 structures in 1 compact AI call.
func (g *Generator) EnsureProactiveCurriculum(ctx context.Context, user, code string, now time.Time) (int, error) {
	if g == nil || g.DB == nil || user == "" {
		return 0, nil
	}
	code = strings.ToLower(strings.TrimSpace(code))
	l, err := language(g.DB, user, code)
	if err != nil {
		return 0, err
	}

	allItems, err := loadAllUserItems(g.DB, user, l.Code)
	if err != nil {
		return 0, err
	}
	allStates, err := LoadStructureStates(g.DB, user, l.Code, nil)
	if err != nil {
		return 0, err
	}

	atNow := Stamp(now)
	actionable := 0
	itemsPerNode := map[string]int{}
	activeNodes := map[string]bool{}
	for _, id := range allItems.Keys {
		it := allItems.ByID[id]
		nodeID := it.RoadmapNodeID
		if nodeID == "" {
			nodeID = ResolveRoadmapNode(l.Code, it)
		}
		itemsPerNode[nodeID]++
		st, seen := allStates[id]
		if !seen || st.FoundationSeenAt == nil || st.Status == StatusUnseen {
			actionable++
			continue
		}
		activeNodes[nodeID] = true
		if st.DueAt == nil || *st.DueAt <= atNow {
			actionable++
		}
	}

	// If the learner already has enough due reviews or unseen lessons ready now, spend 0 tokens.
	if actionable >= 3 {
		return 0, nil
	}

	// Also consider Roadmap nodes recorded in lang_roadmap_state when checking prerequisite unlocking.
	rows, err := g.DB.Query(`SELECT node_id, status FROM lang_roadmap_state WHERE user_id = ? AND language = ?`, user, l.Code)
	if err == nil {
		for rows.Next() {
			var nid, st string
			if rows.Scan(&nid, &st) == nil && st != StatusUnseen {
				activeNodes[nid] = true
			}
		}
		rows.Close()
	}

	nodes := CanonicalRoadmap(l.Code)
	var targetNode *RoadmapNode
	for i := range nodes {
		n := &nodes[i]
		if itemsPerNode[n.ID] > 0 {
			continue
		}
		unlocked := true
		for _, pre := range n.Prerequisites {
			if !activeNodes[pre] && itemsPerNode[pre] == 0 {
				unlocked = false
				break
			}
		}
		if unlocked {
			targetNode = n
			break
		}
	}
	if targetNode == nil {
		return 0, nil
	}

	cat := g.catalog()
	// 1. Cross-User Global Catalog check first (0 AI calls, 0 tokens!).
	if cat != nil {
		reused := cat.ItemsForRoadmapNode(l.Code, targetNode.ID)
		if len(reused.Keys) > 0 {
			n, err := persistProactiveItems(g.DB, user, l.Code, targetNode.ID, reused, nil, now)
			return n, err
		}
	}

	// 2. Generate 1 lean micro-batch for this unlocked Roadmap node and persist globally for all future learners.
	if g.AI == nil || len(g.Models) == 0 {
		return 0, nil
	}
	graph, base, err := Base(g.DB, user, l.Code)
	if err != nil {
		return 0, err
	}
	existingEquiv, _ := Equivalences(g.DB, user, l.Code)
	prompt := ProactiveNodePrompt(l.Name, l.Code, *targetNode, base)
	got, model, err := g.ask(withLangMeta(ctx, user, "proactive_node"), SystemPrompt(), prompt, graph, existingEquiv)
	if err != nil {
		return 0, err
	}

	cleanItems := Items{ByID: map[string]Item{}}
	for _, id := range got.Items.Keys {
		it := NormalizeItemTaxonomy(got.Items.ByID[id])
		it.RoadmapNodeID = targetNode.ID
		it.Source = "proactive"
		it = EnsureItemFluencyDrills(l.Code, id, it)
		filteredTests := make([]Card, 0, len(it.Test))
		for _, tc := range it.Test {
			if !IsBannedClosedCardType(tc.Type) && !HasAnswerSpoiler(tc) {
				filteredTests = append(filteredTests, tc)
			}
		}
		it.Test = filteredTests
		cleanItems.Add(id, it)
		if cat != nil {
			_ = cat.PutItem(ctx, l.Code, id, it, model, now)
		}
		if g.Cache != nil {
			_ = g.Cache.Put(ctx, l.Code, CachedItem{ID: id, Item: it, Model: model, Version: 2, At: Stamp(now)})
		}
	}
	if cat != nil && len(got.Equivalences) > 0 {
		cat.PutEquivalences(l.Code, got.Equivalences, now)
	}
	return persistProactiveItems(g.DB, user, l.Code, targetNode.ID, cleanItems, got.Equivalences, now)
}

func persistProactiveItems(db *sql.DB, user, code, nodeID string, items Items, equiv [][]string, now time.Time) (int, error) {
	if len(items.Keys) == 0 {
		return 0, nil
	}
	tx, err := db.Begin()
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	at := Stamp(now)
	added := 0

	for _, id := range items.Keys {
		it := NormalizeItemTaxonomy(items.ByID[id])
		if it.RoadmapNodeID == "" {
			it.RoadmapNodeID = nodeID
		}
		it = EnsureItemFluencyDrills(code, id, it)
		data, _ := json.Marshal(storedItem{Say: it.Say, Expl: it.Expl, Ex: it.Ex, Facets: it.Facets})
		moldRaw := "{}"
		if it.Mold != nil {
			if b, err := json.Marshal(it.Mold); err == nil {
				moldRaw = string(b)
			}
		}
		drillsRaw := "[]"
		if len(it.FoundationDrills) > 0 {
			if b, err := json.Marshal(it.FoundationDrills); err == nil {
				drillsRaw = string(b)
			}
		}
		if _, err := tx.Exec(`INSERT INTO lang_items
			(user_id, language, id, area, kind, axis, subcategory, roadmap_node_id, label, meaning, word, pattern, core, data, mold_json, drills_json, stage, source, created_at, updated_at)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 'proactive', ?, ?)
			ON CONFLICT (user_id, language, id) DO NOTHING`,
			user, code, id, it.Area, it.Kind, it.Axis, it.Subcategory, it.RoadmapNodeID,
			it.Label, it.Meaning, nullable(it.Word), nullable(it.Pattern), nullable(it.Core),
			string(data), moldRaw, drillsRaw, it.Stage, at, at); err != nil {
			return 0, err
		}
		added++
	}
	for _, id := range items.Keys {
		it := items.ByID[id]
		for _, need := range it.Needs {
			var exists int
			if tx.QueryRow(`SELECT 1 FROM lang_items WHERE user_id = ? AND language = ? AND id = ?`, user, code, need).Scan(&exists) == nil {
				_, _ = tx.Exec(`INSERT OR IGNORE INTO lang_item_needs (user_id, language, item_id, needs_id) VALUES (?, ?, ?, ?)`, user, code, id, need)
			}
		}
	}
	if len(equiv) > 0 {
		if err := mergeEquivalences(tx, user, code, equiv); err != nil {
			return 0, err
		}
	}
	if err := tx.Commit(); err != nil {
		return 0, err
	}
	return added, nil
}

// BuildProactiveTutorSession ensures proactive A1->C2 Roadmap material exists when needed, then builds the Tutor session.
func (g *Generator) BuildProactiveTutorSession(ctx context.Context, user, code, textID string, overrideMinutes int, now time.Time) (TutorSession, error) {
	return g.BuildProactiveTutorSessionWithFocus(ctx, user, code, TutorFocus{TextID: textID}, overrideMinutes, now)
}

// BuildProactiveTutorSessionWithFocus ensures proactive Roadmap material exists when unscoped, then builds a focused Single-Flow session.
func (g *Generator) BuildProactiveTutorSessionWithFocus(ctx context.Context, user, code string, focus TutorFocus, overrideMinutes int, now time.Time) (TutorSession, error) {
	if strings.TrimSpace(focus.TextID) == "" && strings.TrimSpace(focus.Source) == "" && g != nil {
		_, _ = g.EnsureProactiveCurriculum(ctx, user, code, now)
	}
	return BuildTutorSessionWithFocus(g.DB, user, code, "", overrideMinutes, focus, now)
}
