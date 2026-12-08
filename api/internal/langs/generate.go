package langs

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/regyeduardo/study-helper/api/internal/ai"
	"github.com/regyeduardo/study-helper/api/internal/blobs"
)

// T024: the generation of a text (one at a time per account). The text the person sent stays whole; inside, the AI gets it in pieces,
// each with the items the language already has (to reuse their ids), and the pieces become one text. What the validator refuses goes
// back to the AI up to 2 times; a provider that fails gives way to the next model of the use.

// Chatter is the AI that writes the cards (ai.Client in the server; a fake in the tests).
type Chatter interface {
	Chat(ctx context.Context, model ai.Model, prompt string, asJSON bool) (string, error)
}

// SystemChatter is an optional interface implemented by AI clients that support separate
// system and user messages so static rules can be cached across chunks.
type SystemChatter interface {
	ChatSystem(ctx context.Context, model ai.Model, system, user string, asJSON bool) (string, error)
}

// Generator turns texts into items and cards.
type Generator struct {
	DB     *sql.DB
	AI     Chatter
	Models []ai.Model
	Now    func() time.Time
	// ChunkLines and ChunkChars bound each piece sent to the AI (25 lines, 3.500 characters when zero)
	ChunkLines int
	ChunkChars int
	// Concurrency bounds parallel piece generation (4 when zero)
	Concurrency int
	// CallTimeout bounds one call to the AI (6 minutes when zero)
	CallTimeout time.Duration
	// Cache keeps every item for every account (R2); nil generates everything
	Cache *ItemCache
	// Catalog is the SQLite + R2 cross-user global catalog (spec 011) for items and reusable cards (stages 1..3)
	Catalog *Catalog

	mu       sync.Mutex
	queues   map[string][]string
	working  sync.WaitGroup
	progress map[string]GenProgress
}

func (g *Generator) catalog() *Catalog {
	if g.Catalog != nil {
		return g.Catalog
	}
	if g.DB != nil {
		var b blobs.Store
		if g.Cache != nil {
			b = g.Cache.Blobs
		}
		return NewCatalog(g.DB, b)
	}
	return nil
}

// GenProgress is how far the generation of a text is (constitution IV): parts done of how many, when it started, when the last part
// came out and around when it ends (the average of the parts done so far times the parts left).
type GenProgress struct {
	Done      int    `json:"done"`
	Total     int    `json:"total"`
	StartedAt string `json:"startedAt"`
	LastAt    string `json:"lastAt,omitempty"`
	EndsAt    string `json:"endsAt,omitempty"`
}

type (
	textKey struct{}
	userKey struct{}
)

// ContextMeta returns the userID and textID attached to a language generation context, if present.
func ContextMeta(ctx context.Context) (userID, textID string) {
	if ctx == nil {
		return "", ""
	}
	userID, _ = ctx.Value(userKey{}).(string)
	textID, _ = ctx.Value(textKey{}).(string)
	return userID, textID
}

func withLangMeta(ctx context.Context, userID, textID string) context.Context {
	ctx = context.WithValue(ctx, userKey{}, userID)
	return context.WithValue(ctx, textKey{}, textID)
}

// WithContextMeta attaches userID and operation label to ctx for AI usage metrics recording.
func WithContextMeta(ctx context.Context, userID, op string) context.Context {
	return withLangMeta(ctx, userID, op)
}

// ProgressOf is the generation of the text running now; nil when it did not start (waiting in the queue) or ended.
func (g *Generator) ProgressOf(textID string) *GenProgress {
	g.mu.Lock()
	defer g.mu.Unlock()
	p, ok := g.progress[textID]
	if !ok {
		return nil
	}
	return &p
}

func (g *Generator) mark(ctx context.Context, done, total int) {
	id, _ := ctx.Value(textKey{}).(string)
	if id == "" {
		return
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.progress == nil {
		g.progress = map[string]GenProgress{}
	}
	now := g.now()
	p, ok := g.progress[id]
	if !ok || done == 0 {
		p = GenProgress{StartedAt: Stamp(now)}
	} else if done < p.Done {
		return
	}
	p.Done, p.Total = done, total
	if done > 0 {
		p.LastAt = Stamp(now)
		if started, err := time.Parse("2006-01-02T15:04:05.000Z", p.StartedAt); err == nil && done < total {
			each := now.Sub(started) / time.Duration(done)
			p.EndsAt = Stamp(now.Add(each * time.Duration(total-done)))
		} else {
			p.EndsAt = ""
		}
	}
	g.progress[id] = p
}

func (g *Generator) unmark(textID string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	delete(g.progress, textID)
}

const fixTries = 2

var errInvalidContent = errors.New("invalid_content")

// Enqueue puts a text in the account's queue; the account's texts are generated one at a time, in order.
func (g *Generator) Enqueue(user, textID string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.queues == nil {
		g.queues = map[string][]string{}
	}
	queue, busy := g.queues[user]
	for _, id := range queue {
		if id == textID {
			return
		}
	}
	g.queues[user] = append(queue, textID)
	if busy {
		return
	}
	g.working.Add(1)
	go g.drain(user)
}

func (g *Generator) drain(user string) {
	defer g.working.Done()
	for {
		g.mu.Lock()
		queue := g.queues[user]
		if len(queue) == 0 {
			delete(g.queues, user)
			g.mu.Unlock()
			return
		}
		id := queue[0]
		g.mu.Unlock()
		if err := g.Run(context.Background(), user, id); err != nil {
			log.Printf("langs: text %s not generated: %v", id, err)
		}
		g.mu.Lock()
		g.queues[user] = g.queues[user][1:]
		g.mu.Unlock()
	}
}

// Wait is for the tests and the shutdown: every queue empty.
func (g *Generator) Wait() { g.working.Wait() }

func (g *Generator) now() time.Time {
	if g.Now != nil {
		return g.Now()
	}
	return time.Now()
}

const (
	defaultMaxLines    = 25
	defaultMaxChars    = 3500
	defaultConcurrency = 4
)

// Pieces are the text's lines in groups for the AI.
func Pieces(lines []string, maxLines, maxChars int) [][]string {
	if maxLines <= 0 {
		maxLines = defaultMaxLines
	}
	if maxChars <= 0 {
		maxChars = defaultMaxChars
	}
	out := [][]string{}
	var piece []string
	size := 0
	for _, line := range lines {
		length := utf8.RuneCountInString(line)
		if len(piece) > 0 && (len(piece) >= maxLines || size+length > maxChars) {
			out = append(out, piece)
			piece, size = nil, 0
		}
		piece = append(piece, line)
		size += length
	}
	if len(piece) > 0 {
		out = append(out, piece)
	}
	return out
}

// Run generates one text now and keeps the result (ready, or failed with the reason).
func (g *Generator) Run(ctx context.Context, user, textID string) error {
	code, name, body, err := Body(g.DB, user, textID)
	if err != nil {
		return err
	}
	defer g.unmark(textID)
	content, model, err := g.generate(withLangMeta(ctx, user, textID), user, code, name, Lines(body))
	if err != nil {
		reason := "provider_down"
		switch {
		case errors.Is(err, errInvalidContent):
			reason = "invalid_content"
		case errors.Is(err, ai.ErrNoKey):
			reason = "ai_not_configured"
		}
		if failErr := FailText(g.DB, user, textID, reason); failErr != nil {
			return failErr
		}
		return err
	}
	return SaveContent(g.DB, user, code, textID, content, model, g.now())
}

func (g *Generator) generate(ctx context.Context, user, code, name string, lines []string) (Content, string, error) {
	graph, base, err := Base(g.DB, user, code)
	if err != nil {
		return Content{}, "", err
	}
	merged := Content{Lines: lines, Equivalences: [][]string{}, Items: Items{ByID: map[string]Item{}}, Practice: []Card{}, Context: []Card{}}
	existingEquiv := [][]string{}
	if existing, err := Equivalences(g.DB, user, code); err == nil {
		merged.Equivalences = existing
		existingEquiv = existing
	}
	cat := g.catalog()
	index := g.Cache.Index(ctx, code)
	if cat != nil {
		seenReady := map[string]bool{}
		for _, r := range index {
			seenReady[r.ID] = true
		}
		for _, r := range cat.ReadyItems(code) {
			if !seenReady[r.ID] {
				seenReady[r.ID] = true
				index = append(index, r)
			}
		}
	}
	mine := make([]ReadyItem, 0, len(base))
	for _, item := range base {
		mine = append(mine, ReadyItem{ID: item.ID, Label: item.Label, Kind: item.Kind})
	}
	pieces := Pieces(lines, g.ChunkLines, g.ChunkChars)
	g.mark(ctx, 0, len(pieces))

	type pieceResult struct {
		content Content
		model   string
		ready   []ReadyItem
		err     error
	}
	results := make([]pieceResult, len(pieces))

	concurrency := g.Concurrency
	if concurrency <= 0 {
		concurrency = defaultConcurrency
	}
	workers := min(concurrency, len(pieces))
	if workers < 1 {
		workers = 1
	}

	workCtx, cancelWork := context.WithCancel(ctx)
	defer cancelWork()

	jobs := make(chan int, len(pieces))
	for n := range pieces {
		jobs <- n
	}
	close(jobs)

	systemPrompt := SystemPrompt()
	var doneCount atomic.Int64
	var wg sync.WaitGroup
	wg.Add(workers)
	for w := 0; w < workers; w++ {
		go func() {
			defer wg.Done()
			for n := range jobs {
				if workCtx.Err() != nil {
					results[n] = pieceResult{err: workCtx.Err()}
					continue
				}
				piece := pieces[n]
				// Only the person's own items and ready shared items whose words appear in this piece.
				known := make([]BaseItem, 0)
				for _, item := range inPiece(mine, piece) {
					known = append(known, BaseItem{ID: item.ID, Label: item.Label, Kind: item.Kind, Needs: graph[item.ID]})
				}
				ready := inPiece(index, piece)
				knownGraph := make(map[string][]string, len(graph)+len(ready))
				for id, needs := range graph {
					knownGraph[id] = needs
				}
				for _, item := range ready {
					if _, ok := knownGraph[item.ID]; !ok {
						knownGraph[item.ID] = nil
					}
				}
				userPrompt := UserPrompt(name, code, piece, known, ready, n+1, len(pieces))
				got, model, err := g.ask(workCtx, systemPrompt, userPrompt, knownGraph, existingEquiv)
				if err != nil {
					results[n] = pieceResult{err: err}
					cancelWork()
					return
				}
				results[n] = pieceResult{content: got, model: model, ready: ready}
				done := int(doneCount.Add(1))
				g.mark(ctx, done, len(pieces))
			}
		}()
	}
	wg.Wait()

	for _, res := range results {
		if res.err != nil {
			return Content{}, "", res.err
		}
	}

	// Fetch all reused ready items concurrently in one batch via GetMany.
	needCache := []string{}
	needSeen := map[string]bool{}
	for _, res := range results {
		for _, item := range res.ready {
			if needSeen[item.ID] {
				continue
			}
			_, wrote := res.content.Items.ByID[item.ID]
			if !wrote && !contains(res.content.Reuse, item.ID) && !covered(res.content, item.ID) {
				continue
			}
			needSeen[item.ID] = true
			needCache = append(needCache, item.ID)
		}
	}
	cachedItems := map[string]CachedItem{}
	if cat != nil && len(needCache) > 0 {
		for k, v := range cat.GetItems(code, needCache) {
			cachedItems[k] = v
		}
	}
	missingCache := []string{}
	for _, id := range needCache {
		if _, ok := cachedItems[id]; !ok {
			missingCache = append(missingCache, id)
		}
	}
	if len(missingCache) > 0 {
		if fromBlobs, err := g.Cache.GetMany(ctx, code, missingCache); err == nil {
			for k, v := range fromBlobs {
				cachedItems[k] = v
			}
		}
	}

	// Merge chunk results in deterministic index order 0..len(pieces)-1.
	fromCache := map[string]bool{}
	used := ""
	for n := range results {
		res := &results[n]
		used = res.model
		for _, item := range res.ready {
			_, wrote := res.content.Items.ByID[item.ID]
			if !wrote && !contains(res.content.Reuse, item.ID) && !covered(res.content, item.ID) {
				continue
			}
			if stored, ok := cachedItems[item.ID]; ok {
				res.content.Items.Add(item.ID, stored.Item)
				fromCache[item.ID] = true
			}
		}
		merge(&merged, res.content, n)
	}

	Repair(&merged, graph)
	if problems := Validate(merged, graph); len(problems) > 0 || len(merged.Items.Keys) == 0 {
		return Content{}, "", fmt.Errorf("%w: %s", errInvalidContent, strings.Join(problems[:min(len(problems), 5)], "; "))
	}

	// Assign deterministic stages (1..4) and persist new items + reusable cards (stages 1..3) to cross-user catalog (R2 + SQLite).
	now := g.now()
	stamp := Stamp(now)
	for _, id := range merged.Items.Keys {
		it := merged.Items.ByID[id]
		it.Stage = StageOf(it.Area, it.Kind)
		for i := range it.Test {
			it.Test[i].Stage = it.Stage
		}
		merged.Items.ByID[id] = it
	}
	for i := range merged.Practice {
		merged.Practice[i].Stage = CardStage(merged.Practice[i], merged.Items.ByID, "practice")
	}
	for i := range merged.Context {
		merged.Context[i].Stage = StageContext
	}
	if cat != nil {
		for _, id := range merged.Items.Keys {
			if !fromCache[id] {
				_ = cat.PutItem(ctx, code, id, merged.Items.ByID[id], used, now)
			}
		}
		for _, card := range merged.Practice {
			itemID := ""
			if len(card.Covers) == 1 {
				itemID = card.Covers[0]
			}
			_, _ = cat.PutCard(ctx, code, itemID, card.Stage, card, now)
		}
		cat.PutEquivalences(code, merged.Equivalences, now)
	}
	if g.Cache != nil {
		toCache := make([]CachedItem, 0, len(merged.Items.Keys))
		for _, id := range merged.Items.Keys {
			if fromCache[id] {
				continue
			}
			toCache = append(toCache, CachedItem{
				ID:      id,
				Item:    merged.Items.ByID[id],
				Model:   used,
				Version: 1,
				At:      stamp,
			})
		}
		_ = g.Cache.PutMany(ctx, code, toCache)
	}
	return merged, used, nil
}

func contains(list []string, id string) bool {
	for _, item := range list {
		if item == id {
			return true
		}
	}
	return false
}

// covered says whether a card of the piece covers the item.
func covered(c Content, id string) bool {
	for _, list := range [][]Card{c.Practice, c.Context} {
		for _, card := range list {
			if contains(card.Covers, id) {
				return true
			}
		}
	}
	return false
}

// ask gets one valid piece: the first model that answers, its answer fixed up to 2 times.
// When a model exhausts fixTries on invalid content, ask advances to the next model in g.Models.
func (g *Generator) ask(ctx context.Context, system, user string, known map[string][]string, groups [][]string) (Content, string, error) {
	var lastErr error = ai.ErrProviderDown
	_, usesSystem := g.AI.(SystemChatter)
	fullPrompt := user + system
	for _, model := range g.Models {
		if ctx.Err() != nil {
			return Content{}, "", ctx.Err()
		}
		question := user
		if !usesSystem || system == "" {
			question = fullPrompt
		}
		for try := 0; try <= fixTries; try++ {
			if ctx.Err() != nil {
				return Content{}, "", ctx.Err()
			}
			var (
				answer string
				err    error
			)
			if usesSystem && system != "" {
				answer, err = g.callSystem(ctx, model, system, question)
			} else {
				answer, err = g.call(ctx, model, question)
			}
			if err != nil {
				lastErr = err
				break // this model does not answer: try the next one
			}
			var piece Content
			problems := []string{}
			if err := extractJSONObject(answer, &piece); err != nil {
				problems = append(problems, "the answer is not the JSON object asked: "+err.Error())
			} else {
				piece.Lines = []string{"-"}
				piece.Equivalences = append(append([][]string{}, groups...), piece.Equivalences...)
				if dropped := Repair(&piece, known); len(dropped) > 0 {
					log.Printf("langs: %s dropped %d bad parts: %s", model.ID, len(dropped), strings.Join(dropped[:min(len(dropped), 5)], "; "))
				}
				problems = Validate(piece, known)
				if len(piece.Items.Keys) == 0 {
					problems = append(problems, "no valid item: every item needs label, meaning and 2 or 3 valid test cards")
				}
			}
			if len(problems) == 0 {
				return piece, model.ID, nil
			}
			lastErr = fmt.Errorf("%w: %s", errInvalidContent, strings.Join(problems[:min(len(problems), 5)], "; "))
			if usesSystem && system != "" {
				question = user + fixRequest(answer, problems)
			} else {
				question = fullPrompt + fixRequest(answer, problems)
			}
		}
	}
	return Content{}, "", lastErr
}

func (g *Generator) call(ctx context.Context, model ai.Model, prompt string) (string, error) {
	limit := g.CallTimeout
	if limit <= 0 {
		limit = 6 * time.Minute
	}
	ctx, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	return g.AI.Chat(ctx, model, prompt, true)
}

func (g *Generator) callSystem(ctx context.Context, model ai.Model, system, user string) (string, error) {
	limit := g.CallTimeout
	if limit <= 0 {
		limit = 6 * time.Minute
	}
	ctx, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	if sc, ok := g.AI.(SystemChatter); ok {
		return sc.ChatSystem(ctx, model, system, user, true)
	}
	return g.AI.Chat(ctx, model, user+system, true)
}

// extractJSONString strips <think>/<thinking> blocks and surrounding prose/fences,
// returning the first valid JSON object string (preserving raw key order whenever possible).
func extractJSONString(answer string) (string, bool) {
	cleaned := ai.StripReasoning(answer)
	if cleaned == "" {
		return "", false
	}
	if strings.HasPrefix(cleaned, "{") && json.Valid([]byte(cleaned)) {
		return cleaned, true
	}
	if raw, ok := findRawJSONObject(cleaned); ok {
		return raw, true
	}
	if obj := ai.ExtractJSON(answer); obj != nil {
		if raw, err := json.Marshal(obj); err == nil {
			return string(raw), true
		}
	}
	return "", false
}

// extractJSONObject extracts and unmarshals the first valid JSON object from answer into dst.
func extractJSONObject(answer string, dst any) error {
	raw, ok := extractJSONString(answer)
	if !ok {
		return errors.New("no valid JSON object found")
	}
	return json.Unmarshal([]byte(raw), dst)
}

// findRawJSONObject scans s with JSON string/escape awareness to find the first balanced valid JSON object.
func findRawJSONObject(s string) (string, bool) {
	n := len(s)
	for start := 0; start < n; start++ {
		if s[start] != '{' {
			continue
		}
		depth := 0
		inString := false
		escaped := false
		for i := start; i < n; i++ {
			c := s[i]
			if inString {
				if escaped {
					escaped = false
					continue
				}
				if c == '\\' {
					escaped = true
					continue
				}
				if c == '"' {
					inString = false
				}
				continue
			}
			switch c {
			case '"':
				inString = true
			case '{':
				depth++
			case '}':
				depth--
				if depth == 0 {
					cand := s[start : i+1]
					if json.Valid([]byte(cand)) {
						return cand, true
					}
					i = n // move on to next '{'
				}
			}
		}
	}
	return "", false
}

func fixRequest(answer string, problems []string) string {
	if len(problems) > 40 {
		problems = append(problems[:40], fmt.Sprintf("… and %d more", len(problems)-40))
	}
	return "\n\nYOUR PREVIOUS ANSWER (below) HAS PROBLEMS. Answer again with the whole JSON object fixed.\nProblems:\n- " +
		strings.Join(problems, "\n- ") + "\n\nPrevious answer:\n" + answer
}

// merge adds a piece to the text: an item already there stays as it came first; a card id already used gets the piece's number.
func merge(into *Content, piece Content, n int) {
	ids := map[string]bool{}
	for _, card := range into.Practice {
		ids[card.ID] = true
	}
	for _, card := range into.Context {
		ids[card.ID] = true
	}
	for _, key := range into.Items.Keys {
		for _, card := range into.Items.ByID[key].Test {
			ids[card.ID] = true
		}
	}
	fresh := func(card Card) Card {
		id := card.ID
		for k := n + 1; ids[id]; k++ {
			id = fmt.Sprintf("%s_%d", card.ID, k)
		}
		card.ID = id
		ids[id] = true
		return card
	}
	for _, key := range piece.Items.Keys {
		if _, seen := into.Items.ByID[key]; seen {
			continue
		}
		it := piece.Items.ByID[key]
		tests := make([]Card, 0, len(it.Test))
		for _, card := range it.Test {
			tests = append(tests, fresh(card))
		}
		it.Test = tests
		into.Items.Add(key, it)
	}
	for _, card := range piece.Practice {
		into.Practice = append(into.Practice, fresh(card))
	}
	for _, card := range piece.Context {
		into.Context = append(into.Context, fresh(card))
	}
	seenCh := map[string]bool{}
	for _, ch := range into.Challenges {
		seenCh[Clean(ch.PromptText+"|"+ch.SituationPt)] = true
	}
	for _, ch := range piece.Challenges {
		sig := Clean(ch.PromptText + "|" + ch.SituationPt)
		if sig != "" && !seenCh[sig] && len(ch.TargetItemIDs) > 0 {
			seenCh[sig] = true
			into.Challenges = append(into.Challenges, ch)
		}
	}
	seen := map[string]bool{}
	for _, group := range into.Equivalences {
		seen[strings.Join(group, "|")] = true
	}
	for _, group := range piece.Equivalences {
		if !seen[strings.Join(group, "|")] {
			into.Equivalences = append(into.Equivalences, group)
			seen[strings.Join(group, "|")] = true
		}
	}
}
