package generate

import (
	"context"
	"fmt"
	"strings"
	"sync/atomic"
	"time"

	"github.com/regyeduardo/study-helper/api/internal/prompts"
	"github.com/regyeduardo/study-helper/api/internal/transcribe"
)

const (
	mostCards        = 60
	cardsConcurrency = 4
)

// Card is a memorization card (StudyCard): new ones are in box 0, due today.
type Card struct {
	ID    string `json:"id"`
	Front string `json:"front"`
	Back  string `json:"back"`
	Box   int    `json:"box"`
	Due   string `json:"due"`
}

// Today is the day as the app writes it (src/lib/generation/cards.ts, today: the UTC date).
func Today(now time.Time) string { return now.UTC().Format("2006-01-02") }

func cardsOf(list any, day string) []Card {
	items, _ := list.([]any)
	out := []Card{}
	for _, item := range items {
		row, _ := item.(map[string]any)
		front, _ := row["frente"].(string)
		back, _ := row["verso"].(string)
		if front, back = strings.TrimSpace(front), strings.TrimSpace(back); front != "" && back != "" {
			out = append(out, Card{ID: NewID(), Front: front, Back: back, Box: 0, Due: day})
		}
	}
	return out
}

// spread takes up to `most` cards one from each part in turn, so the end of a long note is not left out; the note's order kept.
func spread(parts [][]Card, most int) []Card {
	taken := make([]int, len(parts))
	left := most
	for left > 0 {
		moved := false
		for index, part := range parts {
			if left > 0 && taken[index] < len(part) {
				taken[index]++
				left--
				moved = true
			}
		}
		if !moved {
			break
		}
	}
	out := []Card{}
	for index, part := range parts {
		out = append(out, part[:taken[index]]...)
	}
	return out
}

// Cards generates flashcards across the WHOLE note in parallel natural-boundary chunks,
// retrying failed parts (never silently dropping chunks) and naming the deck without
// unnecessary sequential latency.
func Cards(ctx context.Context, chat Chat, content, instruction, day string) ([]Card, string, error) {
	trimmed := strings.TrimSpace(content)
	if trimmed == "" {
		return []Card{}, "", nil
	}
	pieces := Chunks(trimmed)
	total := len(pieces)
	var doneCount atomic.Int32

	type partResult struct {
		cards      []Card
		inlineName string
	}

	// For single-chunk notes, allow inline "nome" if the model supplies it; otherwise NameArtifact runs.
	// For multi-chunk notes, start naming in parallel from an early summary sample while chunks execute.
	var nameCh chan string
	if total > 1 {
		nameCh = make(chan string, 1)
		sample := sampleBalanced(trimmed, 8000)
		go func() {
			n, _ := NameArtifact(ctx, chat, sample, "cartoes", instruction)
			nameCh <- n
		}()
	}

	results, err := runPool(ctx, pieces, cardsConcurrency, func(pCtx context.Context, idx int, piece string) (partResult, error) {
		callCtx := WithCallProfile(pCtx, CallProfile{
			Stage:       "cards_part",
			Temperature: floatPtr(0.2),
			JSONMode:    true,
			CacheSystem: total > 1,
		})
		system := prompts.Text("CARDS_PROMPT")
		user := WithInstruction(piece, instruction)

		var parsed map[string]any
		var cards []Card
		for try := 0; try < 2; try++ {
			askUser := user
			if try > 0 {
				emitDegradation(pCtx, "part_retried")
				askUser = user + "\n\nAtenção: a resposta anterior não pôde ser lida como JSON válido. Responda estritamente com um objeto JSON contendo {\"cartoes\": [{\"frente\": \"...\", \"verso\": \"...\"}]}."
			}
			answer, err := chat(callCtx, askUser, system, 0)
			if err != nil {
				return partResult{}, err
			}
			parsed = ExtractJSON(answer)
			if parsed != nil {
				cards = cardsOf(parsed["cartoes"], day)
				if len(cards) > 0 {
					break
				}
				// If the JSON explicitly returned an empty array on a tiny piece, accept it on 2nd try
				if _, hasKey := parsed["cartoes"]; hasKey && try == 1 {
					break
				}
			}
		}
		if parsed == nil || (len(cards) == 0 && len([]rune(strings.TrimSpace(piece))) > 80) {
			return partResult{}, fmt.Errorf("não foi possível gerar os cartões da parte %d de %d da nota", idx+1, total)
		}
		d := int(doneCount.Add(1))
		reportProgress(pCtx, fmt.Sprintf("Gerando cartões (%d de %d)", d, total), d, total)
		inlineName := ""
		if total == 1 {
			inlineName = transcribe.CleanTitle(parsed["nome"])
		}
		return partResult{cards: cards, inlineName: inlineName}, nil
	})
	if err != nil {
		return nil, "", err
	}

	parts := make([][]Card, len(results))
	for i, r := range results {
		parts[i] = r.cards
	}
	cards := spread(parts, mostCards)
	if len(cards) == 0 {
		return cards, "", nil
	}

	if total == 1 && results[0].inlineName != "" {
		return cards, results[0].inlineName, nil
	}
	if nameCh != nil {
		if name := <-nameCh; name != "" {
			return cards, name, nil
		}
	}

	fronts := make([]string, len(cards))
	for i, card := range cards {
		fronts[i] = card.Front
	}
	name, err := NameArtifact(ctx, chat, strings.Join(fronts, "\n"), "cartoes", instruction)
	return cards, name, err
}

// sampleBalanced extracts a head + middle + tail rune sample up to maxRunes for long notes.
func sampleBalanced(text string, maxRunes int) string {
	r := []rune(strings.TrimSpace(text))
	if len(r) <= maxRunes {
		return string(r)
	}
	seg := maxRunes / 3
	midStart := (len(r) - seg) / 2
	tailStart := len(r) - seg
	return string(r[:seg]) + "\n\n[...]\n\n" + string(r[midStart:midStart+seg]) + "\n\n[...]\n\n" + string(r[tailStart:])
}
