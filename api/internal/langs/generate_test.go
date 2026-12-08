package langs

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/regyeduardo/study-helper/api/internal/ai"
)

// T023: the generation, with a fake AI. The text is sent whole; inside, the AI is called in pieces and the pieces become one text.

type fakeAI struct {
	mu      sync.Mutex
	prompts []string
	models  []string
	answer  func(n int, model ai.Model, prompt string) (string, error)
}

func (f *fakeAI) Chat(_ context.Context, model ai.Model, prompt string, asJSON bool) (string, error) {
	f.mu.Lock()
	n := len(f.prompts)
	f.prompts = append(f.prompts, prompt)
	f.models = append(f.models, model.ID)
	f.mu.Unlock()
	if !asJSON {
		return "", errors.New("the generation asks for JSON")
	}
	return f.answer(n, model, prompt)
}

func okJSON(t *testing.T) string {
	t.Helper()
	raw, err := os.ReadFile("testdata/ok.json")
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

var models = []ai.Model{{Provider: "deepinfra", ID: "primeiro"}, {Provider: "openrouter", ID: "segundo"}}

func generator(db any, fake *fakeAI) *Generator {
	return &Generator{AI: fake, Models: models, Now: func() time.Time { return day }, ChunkLines: 10}
}

func TestGenerateMakesTheTextReady(t *testing.T) {
	db := newDB(t)
	ana := person(t, db, "ana")
	_, _ = AddLanguage(db, ana, "en", "", "", day)
	_, _ = AddLanguage(db, ana, "es", "", "", day)
	// the Spanish base never goes to an English text
	spanish, _ := AddText(db, ana, "es", "Hola", "Hola amigo", day)
	_ = SaveContent(db, ana, "es", spanish, mustContent(t, strings.ReplaceAll(okJSON(t), `"walk_way"`, `"hola_saludo"`)), "m", day)
	english, _ := AddText(db, ana, "en", "Antes", "I walk", day)
	_ = SaveContent(db, ana, "en", english, mustContent(t, okJSON(t)), "m", day)

	id, _ := AddText(db, ana, "en", "Chuva", "I used to walk to school every day\nBut now I won't walk in the rain", day)
	fake := &fakeAI{answer: func(int, ai.Model, string) (string, error) { return okJSON(t), nil }}
	g := generator(db, fake)
	g.DB = db
	if err := g.Run(context.Background(), ana, id); err != nil {
		t.Fatal(err)
	}
	out, _, err := TextOut(db, ana, "en", id)
	if err != nil || len(out.Items.Keys) != 4 || len(out.Lines) != 2 {
		t.Fatalf("ready: %v %+v", err, out.Items.Keys)
	}
	prompt := fake.prompts[0]
	for _, want := range []string{"neg_will", "used_to", "I used to walk to school every day", "But now I won't walk in the rain", "Inglês"} {
		if !strings.Contains(prompt, want) {
			t.Fatalf("the prompt has %q (the base to reuse and the text): %s", want, prompt[:min(len(prompt), 400)])
		}
	}
	if strings.Contains(prompt, "hola_saludo") {
		t.Fatal("the Spanish base went to the English text")
	}
	var model string
	_ = db.QueryRow(`SELECT model FROM lang_texts WHERE id = ?`, id).Scan(&model)
	if model != "primeiro" {
		t.Fatalf("model kept: %q", model)
	}
}

func mustContent(t *testing.T, raw string) Content {
	t.Helper()
	var c Content
	if err := json.Unmarshal([]byte(raw), &c); err != nil {
		t.Fatal(err)
	}
	return c
}

func TestGeneratePromptRules(t *testing.T) {
	prompt := Prompt("Inglês", "en", []string{"Hello"}, nil, nil, 1, 1)
	for _, want := range []string{"foundationDrills", "BANNED TYPES", "NO ANSWER SPOILERS", "never", "rhyme", "verse", "chorus", "Portuguese", "JSON"} {
		if !strings.Contains(prompt, want) {
			t.Fatalf("the prompt says %q", want)
		}
	}
}

func TestGenerateBigTextInPiecesIsOneText(t *testing.T) {
	db := newDB(t)
	ana := person(t, db, "ana")
	_, _ = AddLanguage(db, ana, "en", "", "", day)
	lines := []string{}
	for n := 0; n < 25; n++ {
		lines = append(lines, fmt.Sprintf("Line number %d of the song", n))
	}
	id, _ := AddText(db, ana, "en", "Longa", strings.Join(lines, "\n"), day)
	fake := &fakeAI{answer: func(n int, _ ai.Model, _ string) (string, error) {
		// every piece brings the same items (as a song repeats) and one of its own
		own := fmt.Sprintf(`"piece_%d": {"area": "lexico", "kind": "word", "label": "p%d", "meaning": "pedaço", "test": [{"id": "t_piece_%d", "type": "tf", "skill": "read", "q": "Verdade?", "a": true}]},`, n, n, n)
		return strings.Replace(okJSON(t), `"items": {`, `"items": {`+own, 1), nil
	}}
	g := generator(db, fake)
	g.DB = db
	if err := g.Run(context.Background(), ana, id); err != nil {
		t.Fatal(err)
	}
	if len(fake.prompts) != 3 {
		t.Fatalf("25 lines in pieces of 10: 3 calls, got %d", len(fake.prompts))
	}
	// Each of the 3 pieces gets its own lines (order of calls may vary under parallel execution).
	pieceSeen := [3]bool{}
	for _, p := range fake.prompts {
		switch {
		case strings.Contains(p, "Line number 0 of the song") && !strings.Contains(p, "Line number 10 of the song"):
			pieceSeen[0] = true
		case strings.Contains(p, "Line number 10 of the song") && !strings.Contains(p, "Line number 9 of the song\n"):
			pieceSeen[1] = true
		case strings.Contains(p, "Line number 20 of the song") && !strings.Contains(p, "Line number 19 of the song\n"):
			pieceSeen[2] = true
		}
	}
	if !pieceSeen[0] || !pieceSeen[1] || !pieceSeen[2] {
		t.Fatalf("each piece gets its own lines: %v", pieceSeen)
	}
	out, _, err := TextOut(db, ana, "en", id)
	if err != nil {
		t.Fatal(err)
	}
	if len(out.Lines) != 25 {
		t.Fatalf("the text stays whole: %d lines", len(out.Lines))
	}
	if len(out.Items.Keys) != 7 {
		t.Fatalf("4 shared + 3 own, no item twice: %v", out.Items.Keys)
	}
	// every piece brings the same 9 practice cards (same kind, items and sentence): the same card is one (FR-039, 24/11)
	if len(out.Practice) != 9 {
		t.Fatalf("the practice of every piece, each card once: %d", len(out.Practice))
	}
	ids := map[string]bool{}
	all := append(append([]Card{}, out.Practice...), out.Context...)
	for _, key := range out.Items.Keys {
		all = append(all, out.Items.ByID[key].Test...)
	}
	for _, card := range all {
		if ids[card.ID] {
			t.Fatalf("card id twice: %s", card.ID)
		}
		ids[card.ID] = true
	}
	var count int
	_ = db.QueryRow(`SELECT COUNT(*) FROM lang_texts WHERE user_id = ?`, ana).Scan(&count)
	if count != 1 {
		t.Fatalf("one text: %d", count)
	}
}

func TestGenerateSendsTheProblemsBack(t *testing.T) {
	db := newDB(t)
	ana := person(t, db, "ana")
	_, _ = AddLanguage(db, ana, "en", "", "", day)
	id, _ := AddText(db, ana, "en", "Erro", "I walk", day)
	// nothing usable: every item without a valid test card (a bad card alone is dropped, not sent back)
	bad := strings.ReplaceAll(okJSON(t), `"skill": "read"`, `"skill": "speak"`)
	bad = strings.ReplaceAll(bad, `"skill": "listen"`, `"skill": "speak"`)
	fake := &fakeAI{answer: func(n int, _ ai.Model, _ string) (string, error) {
		if n == 0 {
			return bad, nil
		}
		if n == 1 {
			return "isto não é json", nil
		}
		return okJSON(t), nil
	}}
	g := generator(db, fake)
	g.DB = db
	if err := g.Run(context.Background(), ana, id); err != nil {
		t.Fatal(err)
	}
	if len(fake.prompts) != 3 || !strings.Contains(fake.prompts[1], "no valid item") || !strings.Contains(fake.prompts[1], bad[:40]) {
		t.Fatalf("the problems go back with the answer: %d calls", len(fake.prompts))
	}
	if _, status, err := TextOut(db, ana, "en", id); err != nil || status.Status != "ready" {
		t.Fatalf("fixed: %v %+v", err, status)
	}

	// still wrong after 2 more tries per model: tries every model in ladder and fails with invalid_content
	other, _ := AddText(db, ana, "en", "Sempre errado", "I walk", day)
	always := &fakeAI{answer: func(int, ai.Model, string) (string, error) { return bad, nil }}
	g = generator(db, always)
	g.DB = db
	if err := g.Run(context.Background(), ana, other); err == nil {
		t.Fatal("it never got right")
	}
	if len(always.prompts) != 3*len(models) {
		t.Fatalf("1 + 2 tries per model (%d models): got %d", len(models), len(always.prompts))
	}
	if _, status, _ := TextOut(db, ana, "en", other); status.Status != "failed" || status.Error != "invalid_content" {
		t.Fatalf("failed: %+v", status)
	}
}

func TestGenerateTriesTheNextModel(t *testing.T) {
	db := newDB(t)
	ana := person(t, db, "ana")
	_, _ = AddLanguage(db, ana, "en", "", "", day)
	id, _ := AddText(db, ana, "en", "Queda", "I walk", day)
	fake := &fakeAI{answer: func(_ int, model ai.Model, _ string) (string, error) {
		if model.ID == "primeiro" {
			return "", ai.ErrProviderDown
		}
		return okJSON(t), nil
	}}
	g := generator(db, fake)
	g.DB = db
	if err := g.Run(context.Background(), ana, id); err != nil {
		t.Fatal(err)
	}
	var model string
	_ = db.QueryRow(`SELECT model FROM lang_texts WHERE id = ?`, id).Scan(&model)
	if model != "segundo" {
		t.Fatalf("the second model made it: %q", model)
	}

	down, _ := AddText(db, ana, "en", "Tudo fora", "I walk", day)
	all := &fakeAI{answer: func(int, ai.Model, string) (string, error) { return "", ai.ErrProviderDown }}
	g = generator(db, all)
	g.DB = db
	_ = g.Run(context.Background(), ana, down)
	if _, status, _ := TextOut(db, ana, "en", down); status.Status != "failed" || status.Error != "provider_down" {
		t.Fatalf("every model down: %+v", status)
	}
}

func TestQueueOneAtATimePerAccount(t *testing.T) {
	db := newDB(t)
	ana := person(t, db, "ana")
	_, _ = AddLanguage(db, ana, "en", "", "", day)
	var mu sync.Mutex
	running, most := 0, 0
	fake := &fakeAI{answer: func(int, ai.Model, string) (string, error) {
		mu.Lock()
		running++
		if running > most {
			most = running
		}
		mu.Unlock()
		time.Sleep(20 * time.Millisecond)
		mu.Lock()
		running--
		mu.Unlock()
		return okJSON(t), nil
	}}
	g := generator(db, fake)
	g.DB = db
	ids := []string{}
	for n := 0; n < 3; n++ {
		id, _ := AddText(db, ana, "en", fmt.Sprintf("T%d", n), "I walk", day)
		ids = append(ids, id)
		g.Enqueue(ana, id)
	}
	g.Wait()
	if most != 1 {
		t.Fatalf("one at a time for the account: %d", most)
	}
	for _, id := range ids {
		if _, status, err := TextOut(db, ana, "en", id); err != nil {
			t.Fatalf("%s: %+v %v", id, status, err)
		}
	}
}

// Constituição IV (24/11, "estou igual trouxa esperando sem saber o que está acontecendo"): enquanto gera, o texto diz quantas partes
// já saíram de quantas, quando começou, quando saiu a última e por volta de quando termina; ao terminar, some.
func TestGenerationTellsHowFarItIs(t *testing.T) {
	db := newDB(t)
	ana := person(t, db, "ana")
	_, _ = AddLanguage(db, ana, "en", "", "", day)
	lines := []string{}
	for n := 0; n < 25; n++ {
		lines = append(lines, fmt.Sprintf("Line number %d of the song", n))
	}
	id, _ := AddText(db, ana, "en", "Longa", strings.Join(lines, "\n"), day)
	clock := day
	var g *Generator
	seen := []GenProgress{}
	fake := &fakeAI{answer: func(n int, _ ai.Model, _ string) (string, error) {
		if p := g.ProgressOf(id); p != nil {
			seen = append(seen, *p)
		}
		clock = clock.Add(2 * time.Minute) // each piece takes 2 minutes
		return okJSON(t), nil
	}}
	g = generator(db, fake)
	g.DB = db
	g.Concurrency = 1
	g.Now = func() time.Time { return clock }
	if g.ProgressOf(id) != nil {
		t.Fatal("nothing before it starts")
	}
	if err := g.Run(context.Background(), ana, id); err != nil {
		t.Fatal(err)
	}
	if len(seen) != 3 {
		t.Fatalf("one look per piece: %d", len(seen))
	}
	if seen[0].Done != 0 || seen[0].Total != 3 || seen[0].StartedAt != Stamp(day) || seen[0].EndsAt != "" {
		t.Fatalf("first piece: 0 of 3, started, no end guess yet: %+v", seen[0])
	}
	// after the first piece (2 min): 1 of 3, the last at 2 min, ends around 2 more pieces of 2 min
	if seen[1].Done != 1 || seen[1].LastAt != Stamp(day.Add(2*time.Minute)) || seen[1].EndsAt != Stamp(day.Add(6*time.Minute)) {
		t.Fatalf("second piece: %+v", seen[1])
	}
	if seen[2].Done != 2 {
		t.Fatalf("third piece: %+v", seen[2])
	}
	if g.ProgressOf(id) != nil {
		t.Fatal("gone when it ends")
	}
}

// T040 (Spec 009 US4): default chunking is 25 lines / 3500 chars while respecting explicit overrides.
func TestPiecesDefault25Lines3500Chars(t *testing.T) {
	lines := make([]string, 50)
	for i := range lines {
		lines[i] = fmt.Sprintf("Short line %d", i)
	}
	pieces := Pieces(lines, 0, 0)
	if len(pieces) != 2 || len(pieces[0]) != 25 || len(pieces[1]) != 25 {
		t.Fatalf("50 short lines should split into 2 pieces of 25, got %d pieces", len(pieces))
	}

	// Explicit override still works
	over := Pieces(lines, 10, 0)
	if len(over) != 5 {
		t.Fatalf("explicit maxLines=10 should produce 5 pieces, got %d", len(over))
	}

	// 3500-char default cap (not 1500)
	longLine := strings.Repeat("a", 1000)
	longLines := []string{longLine, longLine, longLine, longLine} // 4000 chars total
	charPieces := Pieces(longLines, 0, 0)
	if len(charPieces) != 2 || len(charPieces[0]) != 3 || len(charPieces[1]) != 1 {
		t.Fatalf("4x1000 char lines with default 3500c cap should split 3+1, got %d pieces (%v)", len(charPieces), charPieces)
	}
}

// T040 (Spec 009 US4): parallel chunk execution (bounded concurrency=4), atomic progress,
// deterministic merge order 0..len-1, and inPiece-filtered known items.
func TestGenerateParallelChunksDeterministicMerge(t *testing.T) {
	db := newDB(t)
	ana := person(t, db, "ana")
	_, _ = AddLanguage(db, ana, "en", "", "", day)

	// Seed a base item ("walk") that appears ONLY in piece 0, not in later pieces
	prev, _ := AddText(db, ana, "en", "Antes", "I walk", day)
	_ = SaveContent(db, ana, "en", prev, mustContent(t, okJSON(t)), "m", day)

	// 8 pieces of 5 lines each (ChunkLines: 5)
	var lines []string
	for p := 0; p < 8; p++ {
		for l := 0; l < 5; l++ {
			if p == 0 && l == 0 {
				lines = append(lines, "I walk on chunk0 line0")
			} else {
				lines = append(lines, fmt.Sprintf("Unique sentence chunk%d line%d", p, l))
			}
		}
	}
	id, _ := AddText(db, ana, "en", "Paralelo", strings.Join(lines, "\n"), day)

	var mu sync.Mutex
	inFlight, maxInFlight := 0, 0
	var chunkPrompts [8]string
	fake := &fakeAI{answer: func(_ int, _ ai.Model, prompt string) (string, error) {
		mu.Lock()
		inFlight++
		if inFlight > maxInFlight {
			maxInFlight = inFlight
		}
		mu.Unlock()

		// Identify which piece 0..7 this prompt is for
		idx := -1
		for p := 0; p < 8; p++ {
			if strings.Contains(prompt, fmt.Sprintf("chunk%d line0", p)) {
				idx = p
				break
			}
		}
		if idx < 0 {
			return "", errors.New("unknown chunk")
		}
		mu.Lock()
		chunkPrompts[idx] = prompt
		mu.Unlock()

		// Delay earlier pieces MORE than later pieces so they finish out of order
		time.Sleep(time.Duration(8-idx) * 15 * time.Millisecond)

		mu.Lock()
		inFlight--
		mu.Unlock()

		own := fmt.Sprintf(`"chunk_item_%d": {"area": "lexico", "kind": "word", "label": "word%d", "meaning": "palavra %d", "test": [{"id": "t_chunk_%d", "type": "tf", "skill": "read", "q": "Verdade %d?", "a": true}]},`, idx, idx, idx, idx, idx)
		return strings.Replace(okJSON(t), `"items": {`, `"items": {`+own, 1), nil
	}}

	g := &Generator{DB: db, AI: fake, Models: models, Now: func() time.Time { return day }, ChunkLines: 5}
	if err := g.Run(context.Background(), ana, id); err != nil {
		t.Fatal(err)
	}
	if maxInFlight < 2 || maxInFlight > 4 {
		t.Fatalf("expected bounded parallelism in [2..4], got maxInFlight=%d", maxInFlight)
	}

	// Base item "walk" should appear in piece 0 prompt (which contains "walk"), NOT in piece 5 prompt
	if !strings.Contains(chunkPrompts[0], "walk | walk | word") {
		t.Fatal("piece 0 should include matching base item walk")
	}
	if strings.Contains(chunkPrompts[5], "walk | walk | word") {
		t.Fatal("piece 5 should NOT include unrelated base item walk")
	}

	// Merged items must appear in deterministic piece order 0..7 despite out-of-order completion
	out, _, err := TextOut(db, ana, "en", id)
	if err != nil {
		t.Fatal(err)
	}
	pos := make(map[string]int, len(out.Items.Keys))
	for i, k := range out.Items.Keys {
		pos[k] = i
	}
	for p := 0; p < 7; p++ {
		a := fmt.Sprintf("chunk_item_%d", p)
		b := fmt.Sprintf("chunk_item_%d", p+1)
		if pos[a] >= pos[b] {
			t.Fatalf("expected deterministic merge order %s (%d) < %s (%d); keys=%v", a, pos[a], b, pos[b], out.Items.Keys)
		}
	}
}

// T040 (Spec 009 US4): <think>...</think> reasoning blocks and surrounding prose are cleanly stripped.
func TestGenerateStripsThinkBlocksAndProse(t *testing.T) {
	db := newDB(t)
	ana := person(t, db, "ana")
	_, _ = AddLanguage(db, ana, "en", "", "", day)
	id, _ := AddText(db, ana, "en", "Pensando", "I walk", day)
	wrapped := "<think>Vou analisar {isto nao e json} passo a passo...</think>\nAqui está o JSON pedido:\n```json\n" + okJSON(t) + "\n```\nBons estudos!"
	fake := &fakeAI{answer: func(int, ai.Model, string) (string, error) { return wrapped, nil }}
	g := generator(db, fake)
	g.DB = db
	if err := g.Run(context.Background(), ana, id); err != nil {
		t.Fatalf("expected <think> + prose wrapped JSON to succeed: %v", err)
	}
	out, _, err := TextOut(db, ana, "en", id)
	if err != nil || len(out.Items.Keys) != 4 {
		t.Fatalf("unexpected items: %v %v", err, out.Items.Keys)
	}
	// Key order from ok.json preserved
	if out.Items.Keys[0] != "walk" || out.Items.Keys[1] != "used_to" {
		t.Fatalf("expected key order preserved, got %v", out.Items.Keys)
	}
}

type fakeSystemAI struct {
	mu         sync.Mutex
	systems    []string
	users      []string
	chatCalled int
	answer     func(n int, model ai.Model, system, user string) (string, error)
}

func (f *fakeSystemAI) Chat(_ context.Context, _ ai.Model, _ string, _ bool) (string, error) {
	f.mu.Lock()
	f.chatCalled++
	f.mu.Unlock()
	return "", errors.New("expected ChatSystem, not Chat")
}

func (f *fakeSystemAI) ChatSystem(_ context.Context, model ai.Model, system, user string, asJSON bool) (string, error) {
	f.mu.Lock()
	n := len(f.users)
	f.systems = append(f.systems, system)
	f.users = append(f.users, user)
	f.mu.Unlock()
	if !asJSON {
		return "", errors.New("expected asJSON=true")
	}
	return f.answer(n, model, system, user)
}

// T040 (Spec 009 US4): SystemPrompt / UserPrompt separation and SystemChatter dispatch.
func TestGenerateSystemUserPromptSeparation(t *testing.T) {
	sys := SystemPrompt()
	usr := UserPrompt("Inglês", "en", []string{"Hello world"}, nil, nil, 1, 1)
	if !strings.Contains(sys, "foundationDrills") || !strings.Contains(sys, "NO ANSWER SPOILERS") {
		t.Fatalf("SystemPrompt missing static rules")
	}
	if strings.Contains(sys, "THE PIECE:") || strings.Contains(sys, "Hello world") {
		t.Fatalf("SystemPrompt must not contain dynamic piece data")
	}
	if !strings.Contains(usr, "THE PIECE:") || !strings.Contains(usr, "Hello world") {
		t.Fatalf("UserPrompt missing piece data")
	}
	if strings.Contains(usr, "STRICT VALIDATION RULES:") || strings.Contains(usr, "NO ANSWER SPOILERS:") {
		t.Fatalf("UserPrompt must not duplicate static rules")
	}

	db := newDB(t)
	ana := person(t, db, "ana")
	_, _ = AddLanguage(db, ana, "en", "", "", day)
	id, _ := AddText(db, ana, "en", "Sistema", "I walk", day)
	fake := &fakeSystemAI{answer: func(int, ai.Model, string, string) (string, error) { return okJSON(t), nil }}
	g := &Generator{DB: db, AI: fake, Models: models, Now: func() time.Time { return day }}
	if err := g.Run(context.Background(), ana, id); err != nil {
		t.Fatal(err)
	}
	if fake.chatCalled != 0 || len(fake.systems) != 1 {
		t.Fatalf("expected 1 ChatSystem call and 0 Chat calls, got chat=%d sys=%d", fake.chatCalled, len(fake.systems))
	}
	if fake.systems[0] != SystemPrompt() {
		t.Fatal("system message must equal SystemPrompt()")
	}
	if !strings.Contains(fake.users[0], "I walk") || strings.Contains(fake.users[0], "formIsTopic") {
		t.Fatalf("user message should contain only dynamic piece content: %s", fake.users[0])
	}
}

// T040 (Spec 009 US4): when the first model exhausts fixTries on errInvalidContent,
// ask() advances to the next model in g.Models instead of aborting early.
func TestGenerateModelLadderFallbackOnInvalidContent(t *testing.T) {
	db := newDB(t)
	ana := person(t, db, "ana")
	_, _ = AddLanguage(db, ana, "en", "", "", day)
	id, _ := AddText(db, ana, "en", "Escada", "I walk", day)

	bad := strings.ReplaceAll(okJSON(t), `"skill": "read"`, `"skill": "speak"`)
	bad = strings.ReplaceAll(bad, `"skill": "listen"`, `"skill": "speak"`)

	fake := &fakeAI{answer: func(_ int, model ai.Model, _ string) (string, error) {
		if model.ID == "primeiro" {
			return bad, nil // invalid content on all 1+fixTries attempts
		}
		return okJSON(t), nil // second model succeeds
	}}
	g := generator(db, fake)
	g.DB = db
	if err := g.Run(context.Background(), ana, id); err != nil {
		t.Fatalf("expected fallback to second model on invalid content, got error: %v", err)
	}
	if len(fake.models) != 4 || fake.models[0] != "primeiro" || fake.models[1] != "primeiro" || fake.models[2] != "primeiro" || fake.models[3] != "segundo" {
		t.Fatalf("expected 3 attempts on primeiro then 1 on segundo, got %v", fake.models)
	}
	var savedModel string
	_ = db.QueryRow(`SELECT model FROM lang_texts WHERE id = ?`, id).Scan(&savedModel)
	if savedModel != "segundo" {
		t.Fatalf("expected saved model to be segundo, got %q", savedModel)
	}
}
