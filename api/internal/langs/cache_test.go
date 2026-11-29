package langs

import (
	"context"
	"fmt"
	"io"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/regyeduardo/study-helper/api/internal/ai"
	"github.com/regyeduardo/study-helper/api/internal/blobs"
)

// Owner, 23/11: every generation is kept in R2, for every account; the same word is never generated again. A reported card is made
// again another way (the other model, with the reason) and the new one replaces the old for everyone.

func TestTheSameWordIsNeverGeneratedAgain(t *testing.T) {
	db := newDB(t)
	cache := &ItemCache{Blobs: blobs.NewMemory()}
	ana, bia := person(t, db, "ana"), person(t, db, "bia")
	for _, user := range []string{ana, bia} {
		_, _ = AddLanguage(db, user, "en", "", "", day)
	}
	first := &fakeAI{answer: func(int, ai.Model, string) (string, error) { return okJSON(t), nil }}
	g := &Generator{DB: db, AI: first, Models: models, Now: func() time.Time { return day }, Cache: cache}
	anaText, _ := AddText(db, ana, "en", "Chuva", "I used to walk to school every day\nBut now I won't walk in the rain", day)
	if err := g.Run(context.Background(), ana, anaText); err != nil {
		t.Fatal(err)
	}
	stored, err := cache.Get(context.Background(), "en", "walk")
	if err != nil || stored.Item.Label != "walk" || stored.Version != 1 || stored.Model != "primeiro" || stored.Item.Test[0].ID != "walk__1" {
		t.Fatalf("kept in R2: %+v %v", stored, err)
	}

	// Bia's text has "walk": the AI is told it is ready and only says it reuses it
	reuse := `{"equivalences": [], "reuse": ["walk"], "items": {"rain": {"area": "lexico", "kind": "word", "label": "rain", "meaning": "chuva",
	  "test": [{"type": "listen_mc", "skill": "listen", "q": "Ouça:", "say": "It is going to rain", "opts": ["vai chover", "choveu", "está chovendo", "não chove", "chove muito"], "a": 0}]}},
	  "practice": [{"id": "p_dict", "type": "dictation", "skill": "listen", "q": "Ouça e escreva:", "say": "I walk in the rain", "covers": ["walk", "rain"]}], "context": []}`
	second := &fakeAI{answer: func(int, ai.Model, string) (string, error) { return reuse, nil }}
	g.AI = second
	biaText, _ := AddText(db, bia, "en", "Na chuva", "I walk in the rain", day)
	if err := g.Run(context.Background(), bia, biaText); err != nil {
		t.Fatal(err)
	}
	// only the ready items whose words are in the piece: walk (and its sense "walk_way"), never "used to"
	if !strings.Contains(second.prompts[0], "walk | walk | word") || strings.Contains(second.prompts[0], "used_to |") {
		t.Fatalf("only the ready items of this piece go to the AI: %s", second.prompts[0])
	}
	out, _, err := TextOut(db, bia, "en", biaText)
	if err != nil || len(out.Items.Keys) != 2 || out.Items.ByID["walk"].Test[0].ID != "walk__1" || out.Items.ByID["walk"].Meaning != "andar, caminhar" {
		t.Fatalf("walk came from R2: %+v %v", out.Items.Keys, err)
	}
	if rain, err := cache.Get(context.Background(), "en", "rain"); err != nil || rain.Item.Test[0].ID != "rain__1" {
		t.Fatalf("the new word is kept too: %+v %v", rain, err)
	}
}

func TestReportMakesTheWordAgainForEveryone(t *testing.T) {
	db := newDB(t)
	cache := &ItemCache{Blobs: blobs.NewMemory()}
	ana, bia := person(t, db, "ana"), person(t, db, "bia")
	texts := map[string]string{}
	g := &Generator{DB: db, AI: &fakeAI{answer: func(int, ai.Model, string) (string, error) { return okJSON(t), nil }}, Models: models, Now: func() time.Time { return day }, Cache: cache}
	for _, user := range []string{ana, bia} {
		_, _ = AddLanguage(db, user, "en", "", "", day)
		texts[user], _ = AddText(db, user, "en", "Chuva", "I walk", day)
		if err := g.Run(context.Background(), user, texts[user]); err != nil {
			t.Fatal(err)
		}
	}
	remade := `{"test": [
	  {"type": "listen_mc", "skill": "listen", "q": "Ouça e escolha o sentido:", "say": "We walk home", "opts": ["andamos para casa", "corremos para casa", "voltamos de carro", "ficamos em casa", "andamos pela casa"], "a": 0},
	  {"type": "mc", "skill": "read", "q": "\"walk\" quer dizer:", "opts": ["correr", "andar", "saltar", "parar", "nadar"], "a": 1}]}`
	fixer := &fakeAI{answer: func(int, ai.Model, string) (string, error) { return remade, nil }}
	g.AI = fixer
	if err := g.ReportNow(context.Background(), ana, "en", texts[ana], "walk__1", "two_right", "duas opções servem"); err != nil {
		t.Fatal(err)
	}
	if fixer.models[0] != "segundo" {
		t.Fatalf("another way: the other model first, got %v", fixer.models)
	}
	prompt := fixer.prompts[0]
	for _, want := range []string{"Duas opções estão certas", "duas opções servem", "Eu ando até a escola", "DIFFERENT"} {
		if !strings.Contains(prompt, want) {
			t.Fatalf("the prompt has %q: %s", want, prompt)
		}
	}
	stored, _ := cache.Get(context.Background(), "en", "walk")
	if stored.Version != 2 || stored.Model != "segundo" || len(stored.Reports) != 1 || stored.Reports[0].Reason != "two_right" {
		t.Fatalf("R2 has the new version and the report: %+v", stored)
	}
	for _, user := range []string{ana, bia} {
		out, _, _ := TextOut(db, user, "en", texts[user])
		tests := out.Items.ByID["walk"].Test
		if len(tests) != 2 || tests[0].Q != "Ouça e escolha o sentido:" || tests[0].ID != "walk__1" {
			t.Fatalf("%s sees the new cards: %+v", user, tests)
		}
	}

	// a card of the text itself is made again only in that text
	card := `{"card": {"type": "dictation", "skill": "listen", "q": "Ouça e escreva a frase:", "say": "I walk to school", "covers": ["walk"]}}`
	g.AI = &fakeAI{answer: func(int, ai.Model, string) (string, error) { return card, nil }}
	if err := g.ReportNow(context.Background(), ana, "en", texts[ana], texts[ana]+".p_order", "confusing", ""); err != nil {
		t.Fatal(err)
	}
	anaOut, _, _ := TextOut(db, ana, "en", texts[ana])
	biaOut, _, _ := TextOut(db, bia, "en", texts[bia])
	if anaOut.Practice[0].ID != texts[ana]+".p_order" || anaOut.Practice[0].Type != "dictation" || biaOut.Practice[0].Type != "order" {
		t.Fatalf("only Ana's text card changed: %+v / %+v", anaOut.Practice[0], biaOut.Practice[0])
	}
	if err := g.ReportNow(context.Background(), ana, "en", texts[ana], "nope", "other", ""); err != ErrNotFound {
		t.Fatalf("unknown card: %v", err)
	}
}

// countingStore wraps blobs.Store to count Get/Put calls per key and observe concurrency.
type countingStore struct {
	blobs.Store
	mu          sync.Mutex
	puts        map[string]int
	gets        map[string]int
	delay       time.Duration
	inFlight    int
	maxInFlight int
}

func newCountingStore(delay time.Duration) *countingStore {
	return &countingStore{
		Store: blobs.NewMemory(),
		puts:  map[string]int{},
		gets:  map[string]int{},
		delay: delay,
	}
}

func (s *countingStore) Put(ctx context.Context, key string, data []byte, contentType string, meta map[string]string) error {
	s.mu.Lock()
	s.inFlight++
	if s.inFlight > s.maxInFlight {
		s.maxInFlight = s.inFlight
	}
	s.puts[key]++
	s.mu.Unlock()
	if s.delay > 0 {
		time.Sleep(s.delay)
	}
	err := s.Store.Put(ctx, key, data, contentType, meta)
	s.mu.Lock()
	s.inFlight--
	s.mu.Unlock()
	return err
}

func (s *countingStore) Get(ctx context.Context, key string, r *blobs.Range) (io.ReadCloser, blobs.Info, error) {
	s.mu.Lock()
	s.inFlight++
	if s.inFlight > s.maxInFlight {
		s.maxInFlight = s.inFlight
	}
	s.gets[key]++
	s.mu.Unlock()
	if s.delay > 0 {
		time.Sleep(s.delay)
	}
	rc, info, err := s.Store.Get(ctx, key, r)
	s.mu.Lock()
	s.inFlight--
	s.mu.Unlock()
	return rc, info, err
}

func (s *countingStore) resetCounts() {
	s.mu.Lock()
	s.puts = map[string]int{}
	s.gets = map[string]int{}
	s.maxInFlight = 0
	s.mu.Unlock()
}

// T040 (Spec 009 US4): GetMany and PutMany run concurrently (concurrency=6),
// skip already-indexed items without per-item Get, and commit index.json once.
func TestCacheGetManyAndPutManySingleIndexWrite(t *testing.T) {
	ctx := context.Background()
	store := newCountingStore(15 * time.Millisecond)
	cache := &ItemCache{Blobs: store}

	batch := make([]CachedItem, 12)
	for i := range batch {
		id := fmt.Sprintf("item_%02d", i)
		batch[i] = CachedItem{
			ID:      id,
			Item:    Item{Area: "lexico", Kind: "word", Label: id, Meaning: "significado " + id},
			Model:   "m1",
			Version: 1,
			At:      Stamp(day),
		}
	}
	if err := cache.PutMany(ctx, "en", batch); err != nil {
		t.Fatal(err)
	}
	// Single index.json write, zero per-item Gets, parallel item uploads
	if got := store.puts[indexKey("en")]; got != 1 {
		t.Fatalf("expected exactly 1 index.json Put, got %d", got)
	}
	for _, it := range batch {
		if got := store.gets[itemKey("en", it.ID)]; got != 0 {
			t.Fatalf("expected 0 per-item Get for %s during PutMany, got %d", it.ID, got)
		}
		if got := store.puts[itemKey("en", it.ID)]; got != 1 {
			t.Fatalf("expected 1 Put for %s, got %d", it.ID, got)
		}
	}
	if store.maxInFlight < 2 || store.maxInFlight > 6 {
		t.Fatalf("expected parallel PutMany in [2..6], got maxInFlight=%d", store.maxInFlight)
	}
	if idx := cache.Index(ctx, "en"); len(idx) != 12 {
		t.Fatalf("expected 12 items in index, got %d", len(idx))
	}

	// Second PutMany with 6 existing + 4 new: skips existing without Get or Put, writes only 4 blobs + 1 index.json
	store.resetCounts()
	mixed := append([]CachedItem{}, batch[:6]...)
	for i := 12; i < 16; i++ {
		id := fmt.Sprintf("item_%02d", i)
		mixed = append(mixed, CachedItem{
			ID:      id,
			Item:    Item{Area: "lexico", Kind: "word", Label: id, Meaning: "significado " + id},
			Model:   "m1",
			Version: 1,
			At:      Stamp(day),
		})
	}
	if err := cache.PutMany(ctx, "en", mixed); err != nil {
		t.Fatal(err)
	}
	if got := store.puts[indexKey("en")]; got != 1 {
		t.Fatalf("expected 1 index.json Put on mixed batch, got %d", got)
	}
	for i := 0; i < 6; i++ {
		id := fmt.Sprintf("item_%02d", i)
		if store.puts[itemKey("en", id)] != 0 || store.gets[itemKey("en", id)] != 0 {
			t.Fatalf("already-indexed %s should not be Put or Get", id)
		}
	}
	for i := 12; i < 16; i++ {
		id := fmt.Sprintf("item_%02d", i)
		if store.puts[itemKey("en", id)] != 1 {
			t.Fatalf("new item %s should be Put once, got %d", id, store.puts[itemKey("en", id)])
		}
	}

	// GetMany fetches existing items in parallel and ignores missing IDs
	store.resetCounts()
	wantIDs := []string{"item_00", "item_01", "item_02", "item_03", "item_04", "item_05", "item_06", "item_07", "item_15", "missing_a", "missing_b"}
	found, err := cache.GetMany(ctx, "en", wantIDs)
	if err != nil {
		t.Fatal(err)
	}
	if len(found) != 9 {
		t.Fatalf("expected 9 found items, got %d", len(found))
	}
	if found["item_15"].Item.Meaning != "significado item_15" {
		t.Fatalf("unexpected cached item: %+v", found["item_15"])
	}
	if store.maxInFlight < 2 || store.maxInFlight > 6 {
		t.Fatalf("expected parallel GetMany in [2..6], got maxInFlight=%d", store.maxInFlight)
	}
}

// T040 (Spec 009 US4): Generator.Run uses PutMany so saving a text's items writes index.json once, not once per item.
func TestGeneratorRunWritesIndexOnce(t *testing.T) {
	db := newDB(t)
	store := newCountingStore(0)
	cache := &ItemCache{Blobs: store}
	ana := person(t, db, "ana")
	_, _ = AddLanguage(db, ana, "en", "", "", day)
	fake := &fakeAI{answer: func(int, ai.Model, string) (string, error) { return okJSON(t), nil }}
	g := &Generator{DB: db, AI: fake, Models: models, Now: func() time.Time { return day }, Cache: cache}
	textID, _ := AddText(db, ana, "en", "Chuva", "I used to walk to school every day\nBut now I won't walk in the rain", day)
	if err := g.Run(context.Background(), ana, textID); err != nil {
		t.Fatal(err)
	}
	if got := store.puts[indexKey("en")]; got != 1 {
		t.Fatalf("expected 1 index.json Put for 4 items, got %d", got)
	}
}

// T040 (Spec 009 US4): ReportNow strips <think>...</think> blocks around JSON.
func TestReportNowStripsThinkBlocks(t *testing.T) {
	db := newDB(t)
	cache := &ItemCache{Blobs: blobs.NewMemory()}
	ana := person(t, db, "ana")
	_, _ = AddLanguage(db, ana, "en", "", "", day)
	g := &Generator{DB: db, AI: &fakeAI{answer: func(int, ai.Model, string) (string, error) { return okJSON(t), nil }}, Models: models, Now: func() time.Time { return day }, Cache: cache}
	textID, _ := AddText(db, ana, "en", "Chuva", "I walk", day)
	if err := g.Run(context.Background(), ana, textID); err != nil {
		t.Fatal(err)
	}
	remade := "<think>Thinking about a better card {draft}</think>\n```json\n" + `{"test": [
	  {"type": "listen_mc", "skill": "listen", "q": "Ouça e escolha o sentido:", "say": "We walk home", "opts": ["andamos para casa", "corremos para casa", "voltamos de carro", "ficamos em casa", "andamos pela casa"], "a": 0},
	  {"type": "mc", "skill": "read", "q": "\"walk\" quer dizer:", "opts": ["correr", "andar", "saltar", "parar", "nadar"], "a": 1}]}` + "\n```"
	g.AI = &fakeAI{answer: func(int, ai.Model, string) (string, error) { return remade, nil }}
	if err := g.ReportNow(context.Background(), ana, "en", textID, "walk__1", "two_right", ""); err != nil {
		t.Fatalf("ReportNow with <think> failed: %v", err)
	}
}
