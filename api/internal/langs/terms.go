package langs

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
)

var ErrInvalidTerms = errors.New("invalid_terms")

const MaxTermsPerBatch = 50

// AddedTerm summarizes one term or specific grammar topic added via AddTerms.
type AddedTerm struct {
	ID          string `json:"id"`
	Term        string `json:"term"`
	Meaning     string `json:"meaning"`
	Stage       int    `json:"stage"`
	Area        string `json:"area"`
	Kind        string `json:"kind"`
	Axis        string `json:"axis,omitempty"`
	Subcategory string `json:"subcategory,omitempty"`
	Reused      bool   `json:"reused"`
	CardCount   int    `json:"cardCount"`
}

// AddTermsResult is returned by POST /v1/languages/{code}/terms.
type AddTermsResult struct {
	Added     int         `json:"added"`
	Reused    int         `json:"reused"`
	Generated int         `json:"generated"`
	Items     []AddedTerm `json:"items"`
}

// StandaloneTerm is one user standalone word, expression or specific grammar topic listed on LanguagePage.
type StandaloneTerm struct {
	ID          string `json:"id"`
	Term        string `json:"term"`
	Meaning     string `json:"meaning"`
	Stage       int    `json:"stage"`
	Area        string `json:"area"`
	Kind        string `json:"kind"`
	Axis        string `json:"axis,omitempty"`
	Subcategory string `json:"subcategory,omitempty"`
	Status      string `json:"status,omitempty"`
	CardCount   int    `json:"cardCount"`
	Due         bool   `json:"due"`
	Known       bool   `json:"known"`
}

// AddTerms adds 1..50 standalone words or multi-word terms to a user's language.
// It queries the cross-user global catalog first (0 tokens for hits) and batches all
// genuinely new terms into ONE single compact AI call (Constitution Principle VI).
func (g *Generator) AddTerms(ctx context.Context, user, code string, rawTerms []string) (AddTermsResult, error) {
	code = strings.ToLower(strings.TrimSpace(code))
	l, err := language(g.DB, user, code)
	if err != nil {
		return AddTermsResult{}, err
	}

	cleaned := make([]string, 0, len(rawTerms))
	seen := map[string]bool{}
	for _, raw := range rawTerms {
		for _, line := range strings.Split(strings.ReplaceAll(raw, "\r\n", "\n"), "\n") {
			t := strings.Join(strings.Fields(strings.TrimSpace(line)), " ")
			if t == "" {
				continue
			}
			k := strings.ToLower(t)
			if seen[k] {
				continue
			}
			seen[k] = true
			cleaned = append(cleaned, t)
		}
	}
	if len(cleaned) == 0 || len(cleaned) > MaxTermsPerBatch {
		return AddTermsResult{}, ErrInvalidTerms
	}

	cat := g.catalog()
	reusedItems := Items{ByID: map[string]Item{}}
	missing := []string{}
	for _, term := range cleaned {
		if cat != nil {
			hit, err := cat.FindByTerm(ctx, code, term)
			if err == nil && hit.Found {
				it := hit.Item
				it.Stage = hit.Stage
				it.Source = "standalone"
				reusedItems.Add(hit.ItemID, it)
				continue
			}
		}
		missing = append(missing, term)
	}

	generatedItems := Items{ByID: map[string]Item{}}
	var generatedChallenges []RealContextChallenge
	var newEquiv [][]string
	if len(missing) > 0 {
		graph, base, err := Base(g.DB, user, code)
		if err != nil {
			return AddTermsResult{}, err
		}
		existingEquiv, _ := Equivalences(g.DB, user, code)
		prompt := TermsPrompt(l.Name, code, missing, base)
		got, model, err := g.ask(withLangMeta(ctx, user, "terms"), SystemPrompt(), prompt, graph, existingEquiv)
		if err != nil {
			return AddTermsResult{}, err
		}
		newEquiv = got.Equivalences
		generatedChallenges = got.Challenges
		now := g.now()
		for _, id := range got.Items.Keys {
			it := NormalizeItemTaxonomy(got.Items.ByID[id])
			it.RoadmapNodeID = ResolveRoadmapNode(code, it)
			it.Source = "standalone"
			for i := range it.Test {
				it.Test[i].Stage = it.Stage
				if len(it.Test[i].Covers) == 0 {
					it.Test[i].Covers = []string{id}
				}
			}
			generatedItems.Add(id, it)
			if cat != nil {
				_ = cat.PutItem(ctx, code, id, it, model, now)
			}
			if g.Cache != nil {
				_ = g.Cache.Put(ctx, code, CachedItem{ID: id, Item: it, Model: model, Version: 2, At: Stamp(now)})
			}
		}
		if cat != nil {
			for _, ch := range generatedChallenges {
				_, _ = cat.PutChallenge(ctx, code, ch, now)
			}
			if len(newEquiv) > 0 {
				cat.PutEquivalences(code, newEquiv, now)
			}
		}
	}

	// Persist both reused and newly generated items into the user's tables with source='standalone'.
	now := g.now()
	res, err := saveStandaloneItems(g.DB, user, code, reusedItems, generatedItems, generatedChallenges, newEquiv, now)
	if err != nil {
		return AddTermsResult{}, err
	}
	return res, nil
}

func saveStandaloneItems(db *sql.DB, user, code string, reusedItems, generatedItems Items, challenges []RealContextChallenge, equiv [][]string, now time.Time) (AddTermsResult, error) {
	tx, err := db.Begin()
	if err != nil {
		return AddTermsResult{}, err
	}
	defer tx.Rollback()
	at := Stamp(now)
	out := AddTermsResult{Items: []AddedTerm{}}

	saveOne := func(id string, it Item, reused bool) error {
		it = NormalizeItemTaxonomy(it)
		it.RoadmapNodeID = ResolveRoadmapNode(code, it)
		stage := it.Stage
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
		if _, err := tx.Exec(`INSERT INTO lang_items (user_id, language, id, area, kind, axis, subcategory, roadmap_node_id, label, meaning, word, pattern, core, data, mold_json, drills_json, stage, source, created_at, updated_at)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 'standalone', ?, ?)
			ON CONFLICT (user_id, language, id) DO UPDATE SET
				area = excluded.area, kind = excluded.kind, axis = excluded.axis, subcategory = excluded.subcategory, roadmap_node_id = excluded.roadmap_node_id,
				label = excluded.label, meaning = excluded.meaning, word = excluded.word, pattern = excluded.pattern, core = excluded.core,
				data = excluded.data, mold_json = excluded.mold_json, drills_json = excluded.drills_json, stage = excluded.stage, source = 'standalone', updated_at = excluded.updated_at`,
			user, code, id, it.Area, it.Kind, it.Axis, it.Subcategory, it.RoadmapNodeID, it.Label, it.Meaning, nullable(it.Word), nullable(it.Pattern), nullable(it.Core), string(data), moldRaw, drillsRaw, stage, at, at); err != nil {
			return err
		}
		if _, err := tx.Exec(`DELETE FROM lang_item_needs WHERE user_id = ? AND language = ? AND item_id = ?`, user, code, id); err != nil {
			return err
		}
		for _, need := range it.Needs {
			var exists int
			if tx.QueryRow(`SELECT 1 FROM lang_items WHERE user_id = ? AND language = ? AND id = ?`, user, code, need).Scan(&exists) == nil {
				_, _ = tx.Exec(`INSERT OR IGNORE INTO lang_item_needs (user_id, language, item_id, needs_id) VALUES (?, ?, ?, ?)`, user, code, id, need)
			}
		}
		cardCount := 0
		for idx, card := range it.Test {
			card.Stage = stage
			if card.ID == "" {
				card.ID = fmt.Sprintf("%s__%d", id, idx+1)
			}
			if len(card.Covers) == 0 {
				card.Covers = []string{id}
			}
			gKey := CardGlobalKey(code, id, card)
			card.GlobalKey = gKey
			rawCard, err := json.Marshal(card)
			if err != nil {
				return err
			}
			if _, err := tx.Exec(`INSERT INTO lang_cards (user_id, language, id, item_id, type, skill, stage, global_key, data, created_at)
				VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
				ON CONFLICT (user_id, language, id) DO UPDATE SET item_id = excluded.item_id, type = excluded.type, skill = excluded.skill, stage = excluded.stage, global_key = excluded.global_key, data = excluded.data`,
				user, code, card.ID, id, card.Type, card.Skill, stage, gKey, string(rawCard), at); err != nil {
				return err
			}
			for role, list := range map[string][]string{"covers": card.Covers, "needs": card.Needs} {
				for _, ref := range list {
					_, _ = tx.Exec(`INSERT OR IGNORE INTO lang_card_items (user_id, language, card_id, item_id, role) VALUES (?, ?, ?, ?, ?)`, user, code, card.ID, ref, role)
				}
			}
			cardCount++
		}
		out.Added++
		if reused {
			out.Reused++
		} else {
			out.Generated++
		}
		out.Items = append(out.Items, AddedTerm{
			ID:          id,
			Term:        it.Label,
			Meaning:     it.Meaning,
			Stage:       stage,
			Area:        it.Area,
			Kind:        it.Kind,
			Axis:        it.Axis,
			Subcategory: it.Subcategory,
			Reused:      reused,
			CardCount:   cardCount,
		})
		return nil
	}

	for _, id := range reusedItems.Keys {
		if err := saveOne(id, reusedItems.ByID[id], true); err != nil {
			return AddTermsResult{}, err
		}
	}
	for _, id := range generatedItems.Keys {
		if err := saveOne(id, generatedItems.ByID[id], false); err != nil {
			return AddTermsResult{}, err
		}
	}
	for _, ch := range challenges {
		if strings.TrimSpace(ch.SituationPt) == "" || len(ch.TargetItemIDs) == 0 {
			continue
		}
		if ch.Stage < StageVocab || ch.Stage > StageExpressions {
			ch.Stage = StageGrammar
		}
		if ch.VariantGroup == "" {
			ch.VariantGroup = "v1"
		}
		if ch.CEFR == "" {
			ch.CEFR = "A2"
		}
		key := ChallengeGlobalKey(code, ch)
		ch.ChallengeKey = key
		raw, err := json.Marshal(ch)
		if err != nil {
			continue
		}
		targetsJSON, _ := json.Marshal(ch.TargetItemIDs)
		_, _ = tx.Exec(`INSERT INTO lang_global_challenges (language, challenge_key, variant_group, stage, cefr, target_items_json, payload_json, r2_key, created_at)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?) ON CONFLICT (language, challenge_key) DO NOTHING`,
			code, key, ch.VariantGroup, ch.Stage, ch.CEFR, string(targetsJSON), string(raw), globalChallengeKey(code, key), at)
		_, _ = tx.Exec(`INSERT INTO lang_user_challenges (id, user_id, language, text_id, challenge_key, stage, status, due_at, created_at, updated_at)
			VALUES (?, ?, ?, '', ?, ?, 'pending', ?, ?, ?)`,
			newTextID(), user, code, key, ch.Stage, at, at, at)
	}
	if len(equiv) > 0 {
		if err := mergeEquivalences(tx, user, code, equiv); err != nil {
			return AddTermsResult{}, err
		}
	}
	if err := tx.Commit(); err != nil {
		return AddTermsResult{}, err
	}
	return out, nil
}

// ListStandaloneTerms lists all standalone words, expressions and specific grammar topics for a user's language.
func ListStandaloneTerms(db *sql.DB, user, code string, now time.Time) ([]StandaloneTerm, error) {
	code = strings.ToLower(strings.TrimSpace(code))
	if _, err := language(db, user, code); err != nil {
		return nil, err
	}
	states, err := itemStates(db, user, code, now)
	if err != nil {
		return nil, err
	}
	structStates, _ := LoadStructureStates(db, user, code, nil)
	rows, err := db.Query(`SELECT i.id, i.label, i.meaning, i.stage, i.area, i.kind, COALESCE(i.axis, ''), COALESCE(i.subcategory, ''),
		(SELECT COUNT(*) FROM lang_cards c WHERE c.user_id = i.user_id AND c.language = i.language AND c.item_id = i.id)
		FROM lang_items i
		WHERE i.user_id = ? AND i.language = ? AND i.source = 'standalone'
		ORDER BY i.created_at DESC, i.id`, user, code)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []StandaloneTerm{}
	for rows.Next() {
		var t StandaloneTerm
		if err := rows.Scan(&t.ID, &t.Term, &t.Meaning, &t.Stage, &t.Area, &t.Kind, &t.Axis, &t.Subcategory, &t.CardCount); err != nil {
			return nil, err
		}
		norm := NormalizeItemTaxonomy(Item{Area: t.Area, Kind: t.Kind, Axis: t.Axis, Subcategory: t.Subcategory, Label: t.Term})
		t.Axis = norm.Axis
		t.Subcategory = norm.Subcategory
		t.Status = StatusUnseen
		if ss, ok := structStates[t.ID]; ok {
			t.Status = ss.Status
			t.Known = ss.Status == StatusMastered
			t.Due = ss.Status == StatusRegressed || (ss.DueAt != nil && *ss.DueAt <= Stamp(now))
		} else if skills, seen := states[t.ID]; seen {
			t.Due = dueItem(skills)
			t.Known = !t.Due
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

// DeleteStandaloneTerm removes an item from the user's standalone list without deleting the global catalog or answer history.
func DeleteStandaloneTerm(db *sql.DB, user, code, itemID string) error {
	code = strings.ToLower(strings.TrimSpace(code))
	res, err := db.Exec(`UPDATE lang_items SET source = 'text' WHERE user_id = ? AND language = ? AND id = ? AND source = 'standalone'`, user, code, itemID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}
