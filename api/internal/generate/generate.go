// Package generate makes, in Go, what the app's generations make in the browser (src/lib/generation/): the same instructions to the AI
// (the JSON embedded from prompts.data.ts) and the same answers read the same way, so a note made in the account is the note the
// browser would make (T207, FR-084: no Chromium in the server).
package generate

import (
	"context"
	"strings"
)

// Chat asks the AI: the user's text, the instruction, a limit of tokens for the answer (0: the model's own).
type Chat func(ctx context.Context, user, system string, maxTokens int) (string, error)

// chunkChars is kept for head/tag budgeting; SplitNatural defaults to 20k runes.
const chunkChars = 12000

// head is the start of a text, at most n bytes, never cutting a letter in two.
func head(text string, n int) string {
	if len(text) <= n {
		return text
	}
	return strings.ToValidUTF8(text[:n], "")
}
