package langs

import (
	"context"
	"crypto/sha1"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"strings"
	"time"

	"github.com/regyeduardo/study-helper/api/internal/blobs"
)

// Catalog is the cross-user global catalog backed by SQLite + R2.
// Every generated item (lang/items/<lang>/<id>.json) and every reusable card of stages 1..3
// (lang/cards/<lang>/<hash>.json) is persisted once and reused by ALL users with 0 AI tokens.
type Catalog struct {
	DB    *sql.DB
	Blobs blobs.Store
}

// NewCatalog creates a global catalog backed by DB and optional R2 blobs store.
func NewCatalog(db *sql.DB, store blobs.Store) *Catalog {
	return &Catalog{DB: db, Blobs: store}
}

// CatalogMatch represents a lookup hit in lang_global_items.
type CatalogMatch struct {
	Found  bool
	ItemID string
	Stage  int
	Item   Item
}

func globalItemKey(code, id string) string {
	return "lang/items/" + strings.ToLower(code) + "/" + id + ".json"
}

func globalCardKey(code, hash string) string {
	return "lang/cards/" + strings.ToLower(code) + "/" + hash + ".json"
}

func globalChallengeKey(code, hash string) string {
	return "lang/challenges/" + strings.ToLower(code) + "/" + hash + ".json"
}

// ChallengeGlobalKey computes a deterministic key for a reusable Real Context Challenge.
func ChallengeGlobalKey(code string, ch RealContextChallenge) string {
	targets := make([]string, 0, len(ch.TargetItemIDs))
	for _, t := range ch.TargetItemIDs {
		if s := strings.ToLower(strings.TrimSpace(t)); s != "" {
			targets = append(targets, s)
		}
	}
	variant := strings.ToLower(strings.TrimSpace(ch.VariantGroup))
	if variant == "" {
		variant = "v1"
	}
	raw := strings.ToLower(strings.TrimSpace(code)) + "|" + variant + "|" + strings.Join(targets, ",") + "|" + Clean(ch.PromptText+"|"+ch.SituationPt)
	sum := sha1.Sum([]byte(raw))
	return hex.EncodeToString(sum[:10])
}

// CardGlobalKey computes a deterministic SHA-1 key for a reusable card (stages 1..3).
func CardGlobalKey(code, itemID string, card Card) string {
	norm := Clean(reuseKey(card))
	raw := strings.ToLower(code) + "|" + strings.ToLower(itemID) + "|" + card.Skill + "|" + card.Type + "|" + norm
	sum := sha1.Sum([]byte(raw))
	return hex.EncodeToString(sum[:10])
}

func normTerm(s string) string {
	return strings.ToLower(strings.Join(strings.Fields(strings.TrimSpace(s)), " "))
}

// PutItem stores an item and all its test cards in the cross-user catalog (R2 + SQLite).
func (c *Catalog) PutItem(ctx context.Context, code, id string, item Item, model string, now time.Time) error {
	if c == nil || c.DB == nil || strings.TrimSpace(id) == "" {
		return nil
	}
	code = strings.ToLower(strings.TrimSpace(code))
	item = NormalizeItemTaxonomy(item)
	item.RoadmapNodeID = ResolveRoadmapNode(code, item)
	stage := item.Stage
	if stage < StageVocab || stage > StageExpressions {
		stage = StageOf(item.Area, item.Kind)
	}
	item.Stage = stage
	cleanTests := make([]Card, 0, len(item.Test))
	for _, tc := range item.Test {
		if TextContextProblem(tc) != "" {
			continue
		}
		tc.Stage = stage
		if len(tc.Covers) == 0 {
			tc.Covers = []string{id}
		}
		cleanTests = append(cleanTests, tc)
	}
	if len(cleanTests) == 0 && len(item.FoundationDrills) == 0 {
		return nil
	}
	item.Test = cleanTests
	stamp := Stamp(now)
	r2Key := globalItemKey(code, id)
	blobObj := CachedItem{ID: id, Item: item, Model: model, Version: 2, At: stamp}
	raw, err := json.Marshal(blobObj)
	if err != nil {
		return err
	}
	if c.Blobs != nil {
		_ = c.Blobs.Put(ctx, r2Key, raw, "application/json", nil)
	}
	term := normTerm(item.Label)
	if term == "" {
		term = normTerm(strings.ReplaceAll(id, "_", " "))
	}
	schemaVer := 1
	if len(item.FoundationDrills) > 0 {
		schemaVer = 2
	}
	_, err = c.DB.Exec(`INSERT INTO lang_global_items (language, item_id, stage, area, kind, axis, subcategory, roadmap_node_id, term, display_term, payload_json, r2_key, schema_version, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT (language, item_id) DO UPDATE SET
			stage = excluded.stage,
			area = excluded.area,
			kind = excluded.kind,
			axis = excluded.axis,
			subcategory = excluded.subcategory,
			roadmap_node_id = excluded.roadmap_node_id,
			term = excluded.term,
			display_term = excluded.display_term,
			payload_json = excluded.payload_json,
			r2_key = excluded.r2_key,
			schema_version = MAX(lang_global_items.schema_version, excluded.schema_version),
			updated_at = excluded.updated_at`,
		code, id, stage, item.Area, item.Kind, item.Axis, item.Subcategory, item.RoadmapNodeID, term, item.Label, string(raw), r2Key, schemaVer, stamp, stamp)
	if err != nil {
		return err
	}
	for _, card := range item.Test {
		if !IsBannedClosedCardType(card.Type) {
			_, _ = c.PutCard(ctx, code, id, stage, card, now)
		}
	}
	return nil
}

// PutCard stores a single reusable card (stages 1..3) in R2 (lang/cards/<lang>/<hash>.json) and lang_global_cards.
// Stage 4 (context) or text-context-bound cards are never stored globally and return ("", nil).
func (c *Catalog) PutCard(ctx context.Context, code, itemID string, stage int, card Card, now time.Time) (string, error) {
	if c == nil || c.DB == nil {
		return "", nil
	}
	if stage < StageVocab || stage > StageExpressions || TextContextProblem(card) != "" {
		return "", nil
	}
	code = strings.ToLower(strings.TrimSpace(code))
	card.Stage = stage
	gKey := CardGlobalKey(code, itemID, card)
	card.GlobalKey = gKey
	r2Key := globalCardKey(code, gKey)
	raw, err := json.Marshal(card)
	if err != nil {
		return "", err
	}
	if c.Blobs != nil {
		_ = c.Blobs.Put(ctx, r2Key, raw, "application/json", nil)
	}
	stamp := Stamp(now)
	_, err = c.DB.Exec(`INSERT INTO lang_global_cards (language, global_key, item_id, stage, skill, card_type, payload_json, r2_key, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT (language, global_key) DO UPDATE SET
			item_id = COALESCE(NULLIF(excluded.item_id, ''), lang_global_cards.item_id),
			stage = excluded.stage,
			payload_json = excluded.payload_json`,
		code, gKey, itemID, stage, card.Skill, card.Type, string(raw), r2Key, stamp)
	if err != nil {
		return "", err
	}
	return gKey, nil
}

// PutEquivalences stores equivalence pairs in the cross-user global table.
func (c *Catalog) PutEquivalences(code string, groups [][]string, now time.Time) {
	if c == nil || c.DB == nil || len(groups) == 0 {
		return
	}
	code = strings.ToLower(strings.TrimSpace(code))
	stamp := Stamp(now)
	for _, g := range groups {
		for i := 0; i < len(g); i++ {
			a := normTerm(g[i])
			if a == "" {
				continue
			}
			for j := i + 1; j < len(g); j++ {
				b := normTerm(g[j])
				if b == "" || a == b {
					continue
				}
				if b < a {
					a, b = b, a
				}
				_, _ = c.DB.Exec(`INSERT OR IGNORE INTO lang_global_equivalences (language, a_form, b_form, created_at) VALUES (?, ?, ?, ?)`, code, a, b, stamp)
			}
		}
	}
}

// ReadyItems returns lightweight descriptors of all global items for a language (SQL-indexed, no index.json download).
func (c *Catalog) ReadyItems(code string) []ReadyItem {
	if c == nil || c.DB == nil {
		return nil
	}
	rows, err := c.DB.Query(`SELECT item_id, display_term, kind FROM lang_global_items WHERE language = ? ORDER BY item_id`, strings.ToLower(code))
	if err != nil {
		return nil
	}
	defer rows.Close()
	out := []ReadyItem{}
	for rows.Next() {
		var r ReadyItem
		if rows.Scan(&r.ID, &r.Label, &r.Kind) == nil {
			out = append(out, r)
		}
	}
	return out
}

// GetItems loads multiple items by ID from lang_global_items in one SQL query.
func (c *Catalog) GetItems(code string, ids []string) map[string]CachedItem {
	out := map[string]CachedItem{}
	if c == nil || c.DB == nil || len(ids) == 0 {
		return out
	}
	code = strings.ToLower(code)
	for start := 0; start < len(ids); start += 400 {
		end := min(start+400, len(ids))
		args := make([]any, 0, end-start+1)
		args = append(args, code)
		marks := make([]string, 0, end-start)
		for _, id := range ids[start:end] {
			args = append(args, id)
			marks = append(marks, "?")
		}
		rows, err := c.DB.Query(`SELECT item_id, stage, payload_json FROM lang_global_items WHERE language = ? AND item_id IN (`+strings.Join(marks, ",")+`)`, args...)
		if err != nil {
			continue
		}
		for rows.Next() {
			var id, raw string
			var stage int
			if rows.Scan(&id, &stage, &raw) != nil {
				continue
			}
			var ci CachedItem
			if json.Unmarshal([]byte(raw), &ci) == nil && ci.ID != "" {
				ci.Item.Stage = stage
				ci.Item.Test = filterReusableCards(ci.Item.Test)
				if len(ci.Item.Test) > 0 || len(ci.Item.FoundationDrills) > 0 {
					out[id] = ci
				}
			}
		}
		rows.Close()
	}
	return out
}

// FindByTerm searches lang_global_items by normalized term or item_id (used for instant 0-token standalone term reuse).
func (c *Catalog) FindByTerm(ctx context.Context, code, term string) (CatalogMatch, error) {
	if c == nil || c.DB == nil {
		return CatalogMatch{}, nil
	}
	code = strings.ToLower(strings.TrimSpace(code))
	norm := normTerm(term)
	if norm == "" {
		return CatalogMatch{}, nil
	}
	slug := strings.ReplaceAll(norm, " ", "_")
	var id, raw string
	var stage int
	err := c.DB.QueryRowContext(ctx, `SELECT item_id, stage, payload_json FROM lang_global_items
		WHERE language = ? AND (term = ? OR item_id = ?) LIMIT 1`, code, norm, slug).Scan(&id, &stage, &raw)
	if err == sql.ErrNoRows {
		return CatalogMatch{}, nil
	}
	if err != nil {
		return CatalogMatch{}, err
	}
	var ci CachedItem
	if err := json.Unmarshal([]byte(raw), &ci); err != nil {
		return CatalogMatch{}, err
	}
	ci.Item.Stage = stage
	ci.Item.Test = filterReusableCards(ci.Item.Test)
	if len(ci.Item.Test) == 0 && len(ci.Item.FoundationDrills) == 0 {
		return CatalogMatch{}, nil
	}
	return CatalogMatch{Found: true, ItemID: id, Stage: stage, Item: ci.Item}, nil
}

// ItemsForRoadmapNode loads reusable Schema v2 items already generated for a canonical Roadmap node (0 AI tokens for all subsequent users).
func (c *Catalog) ItemsForRoadmapNode(code, nodeID string) Items {
	out := Items{ByID: map[string]Item{}}
	if c == nil || c.DB == nil || strings.TrimSpace(nodeID) == "" {
		return out
	}
	rows, err := c.DB.Query(`SELECT item_id, stage, payload_json FROM lang_global_items
		WHERE language = ? AND roadmap_node_id = ? AND schema_version >= 2
		ORDER BY created_at ASC, item_id ASC LIMIT 6`, strings.ToLower(strings.TrimSpace(code)), strings.TrimSpace(nodeID))
	if err != nil {
		return out
	}
	defer rows.Close()
	for rows.Next() {
		var id, raw string
		var stage int
		if rows.Scan(&id, &stage, &raw) != nil {
			continue
		}
		var ci CachedItem
		if json.Unmarshal([]byte(raw), &ci) == nil && ci.ID != "" {
			ci.Item.Stage = stage
			ci.Item.RoadmapNodeID = nodeID
			out.Add(id, ci.Item)
		}
	}
	return out
}

func filterReusableCards(cards []Card) []Card {
	out := make([]Card, 0, len(cards))
	for _, card := range cards {
		if TextContextProblem(card) != "" {
			continue
		}
		out = append(out, card)
	}
	return out
}

// CardsForItem returns all global reusable cards (stages 1..3) associated with an item.
func (c *Catalog) CardsForItem(ctx context.Context, code, itemID string) ([]Card, error) {
	if c == nil || c.DB == nil {
		return nil, nil
	}
	rows, err := c.DB.QueryContext(ctx, `SELECT stage, global_key, payload_json FROM lang_global_cards
		WHERE language = ? AND item_id = ? ORDER BY created_at, global_key`, strings.ToLower(code), itemID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Card{}
	for rows.Next() {
		var stage int
		var gk, raw string
		if err := rows.Scan(&stage, &gk, &raw); err != nil {
			return nil, err
		}
		var card Card
		if json.Unmarshal([]byte(raw), &card) == nil {
			if stage < StageVocab || stage > StageExpressions || TextContextProblem(card) != "" {
				continue
			}
			card.Stage = stage
			card.GlobalKey = gk
			out = append(out, card)
		}
	}
	return out, rows.Err()
}

// PutChallenge stores a reusable Real Context Challenge (stages 1..3) in R2 and lang_global_challenges.
func (c *Catalog) PutChallenge(ctx context.Context, code string, ch RealContextChallenge, now time.Time) (string, error) {
	if c == nil || c.DB == nil || strings.TrimSpace(ch.SituationPt) == "" || len(ch.TargetItemIDs) == 0 {
		return "", nil
	}
	code = strings.ToLower(strings.TrimSpace(code))
	if ch.Stage < StageVocab || ch.Stage > StageExpressions {
		ch.Stage = StageGrammar
	}
	if strings.TrimSpace(ch.VariantGroup) == "" {
		ch.VariantGroup = "v1"
	}
	if strings.TrimSpace(ch.CEFR) == "" {
		ch.CEFR = "A2"
	}
	key := ChallengeGlobalKey(code, ch)
	ch.ChallengeKey = key
	r2Key := globalChallengeKey(code, key)
	raw, err := json.Marshal(ch)
	if err != nil {
		return "", err
	}
	targetsJSON, _ := json.Marshal(ch.TargetItemIDs)
	if c.Blobs != nil {
		_ = c.Blobs.Put(ctx, r2Key, raw, "application/json", nil)
	}
	stamp := Stamp(now)
	_, err = c.DB.Exec(`INSERT INTO lang_global_challenges (language, challenge_key, variant_group, stage, cefr, target_items_json, payload_json, r2_key, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT (language, challenge_key) DO UPDATE SET
			stage = excluded.stage,
			cefr = excluded.cefr,
			target_items_json = excluded.target_items_json,
			payload_json = excluded.payload_json`,
		code, key, ch.VariantGroup, ch.Stage, ch.CEFR, string(targetsJSON), string(raw), r2Key, stamp)
	if err != nil {
		return "", err
	}
	return key, nil
}

// GetChallenge loads a single global Real Context Challenge by key.
func (c *Catalog) GetChallenge(code, key string) (RealContextChallenge, bool) {
	if c == nil || c.DB == nil || strings.TrimSpace(key) == "" {
		return RealContextChallenge{}, false
	}
	var raw string
	err := c.DB.QueryRow(`SELECT payload_json FROM lang_global_challenges WHERE language = ? AND challenge_key = ?`, strings.ToLower(code), key).Scan(&raw)
	if err != nil {
		return RealContextChallenge{}, false
	}
	var ch RealContextChallenge
	if json.Unmarshal([]byte(raw), &ch) != nil {
		return RealContextChallenge{}, false
	}
	ch.ChallengeKey = key
	return ch, true
}

// FindAlternateChallenge returns a different Real Context Challenge covering any of targetIDs (used after a failure so the learner gets a fresh scenario > 30 min later).
func (c *Catalog) FindAlternateChallenge(code, excludeKey string, targetIDs []string) (RealContextChallenge, bool) {
	if c == nil || c.DB == nil || len(targetIDs) == 0 {
		return RealContextChallenge{}, false
	}
	want := map[string]bool{}
	for _, id := range targetIDs {
		want[id] = true
	}
	rows, err := c.DB.Query(`SELECT challenge_key, payload_json FROM lang_global_challenges WHERE language = ? AND challenge_key != ? ORDER BY created_at DESC LIMIT 80`, strings.ToLower(code), excludeKey)
	if err != nil {
		return RealContextChallenge{}, false
	}
	defer rows.Close()
	for rows.Next() {
		var key, raw string
		if rows.Scan(&key, &raw) != nil {
			continue
		}
		var ch RealContextChallenge
		if json.Unmarshal([]byte(raw), &ch) != nil {
			continue
		}
		for _, tid := range ch.TargetItemIDs {
			if want[tid] {
				ch.ChallengeKey = key
				return ch, true
			}
		}
	}
	return RealContextChallenge{}, false
}
