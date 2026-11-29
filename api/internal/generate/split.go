package generate

import "github.com/regyeduardo/study-helper/api/internal/ai"

// SplitOptions configures SplitNatural rune budgets.
type SplitOptions = ai.SplitOptions

// DefaultSplitOptions returns the Spec 009 default chunking parameters (20k target, 24k max, 600 overlap).
func DefaultSplitOptions() SplitOptions {
	return ai.DefaultSplitOptions()
}

// SplitNatural splits long text at natural boundaries (headings, speaker turns, paragraphs, sentences)
// without breaking code fences, LaTeX display blocks, or Markdown tables.
func SplitNatural(text string, opts SplitOptions) []string {
	return ai.SplitNatural(text, opts)
}
