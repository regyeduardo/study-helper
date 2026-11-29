package generate

import "github.com/regyeduardo/study-helper/api/internal/ai"

// ExtractJSON is the unified, string-aware JSON object extractor (strips <think>/<thinking>
// blocks, handles unbalanced braces inside code/LaTeX, scans multiple candidates).
func ExtractJSON(raw string) map[string]any {
	return ai.ExtractJSON(raw)
}

// ExtractJSONWithSalvage is like ExtractJSON and optionally salvages truncated trailing JSON.
func ExtractJSONWithSalvage(raw string, allowSalvage bool) map[string]any {
	return ai.ExtractJSONWithSalvage(raw, allowSalvage)
}
