package transcribe

import (
	"testing"
)

func TestPartialBlocksOrderedChronologically(t *testing.T) {
	parts := []Part{
		{Start: 0, End: 180},
		{Start: 180, End: 360},
		{Start: 360, End: 540},
	}
	// Simulate part 2 finishing before part 0 (out-of-order parallel completion)
	results := make([]heardPart, 3)
	results[2] = heardPart{
		times: []Word{{Text: "Terceira", Start: 361, End: 362}, {Text: "parte", Start: 362, End: 363}},
		text:  "Terceira parte concluída.",
	}
	blocks, speakers := buildPartialFromHeard(results, parts)
	if len(blocks) != 1 {
		t.Fatalf("expected 1 partial block, got %d", len(blocks))
	}
	if blocks[0].Start < 360 {
		t.Fatalf("expected block start >= 360, got %.1f", blocks[0].Start)
	}
	if len(speakers) == 0 {
		t.Fatalf("expected default speaker map to be populated")
	}

	// Now part 0 finishes — blocks must remain strictly sorted by Start ascending
	results[0] = heardPart{
		times: []Word{{Text: "Primeira", Start: 1, End: 2}, {Text: "parte", Start: 2, End: 3}},
		text:  "Primeira parte concluída.",
	}
	blocks, _ = buildPartialFromHeard(results, parts)
	if len(blocks) != 2 {
		t.Fatalf("expected 2 partial blocks, got %d", len(blocks))
	}
	if !(blocks[0].Start < blocks[1].Start) {
		t.Fatalf("expected chronological order: %.1f < %.1f", blocks[0].Start, blocks[1].Start)
	}
	if blocks[0].Text != "Primeira parte concluída." || blocks[1].Text != "Terceira parte concluída." {
		t.Fatalf("unexpected texts: %+v", blocks)
	}
}

func TestConfigHasOnPartialCallback(t *testing.T) {
	var called int
	cfg := Config{
		OnPartial: func(phase string, blocks []Block, speakers map[string]Speaker, doneParts, totalParts int) {
			called++
		},
	}
	cfg.emitPartial("transcribing", []Block{{Speaker: "s1", Start: 0, End: 5, Text: "Oi"}}, map[string]Speaker{"s1": {ID: "s1", Name: "Falante"}}, 1, 3)
	if called != 1 {
		t.Fatalf("expected OnPartial to be called once, got %d", called)
	}
}
