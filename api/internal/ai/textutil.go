package ai

import (
	"encoding/json"
	"regexp"
	"strings"
	"unicode"
)

var (
	reThinkClosed = regexp.MustCompile(`(?is)<think>.*?</think>|<thinking>.*?</thinking>`)
	reThinkOpen   = regexp.MustCompile(`(?is)<(?:think|thinking)>`)
	reFenceBlock  = regexp.MustCompile("(?s)```[a-zA-Z0-9_-]*\\s*\\n?(.*?)```")
)

// ExtractJSON finds and parses the first valid JSON object inside raw, stripping
// <think>/<thinking> blocks, markdown fences anywhere in the text, and tracking
// JSON string literals/escapes so unbalanced braces inside code or LaTeX never break parsing.
func ExtractJSON(raw string) map[string]any {
	return ExtractJSONWithSalvage(raw, false)
}

// ExtractJSONWithSalvage behaves like ExtractJSON and, when allowSalvage is true,
// attempts balanced closing of a truncated trailing JSON object if no complete object parses.
func ExtractJSONWithSalvage(raw string, allowSalvage bool) map[string]any {
	cleaned := stripReasoning(raw)
	if cleaned == "" {
		return nil
	}

	// 1. Try fenced blocks first (in order) because models often wrap valid JSON in ```json ... ```
	if matches := reFenceBlock.FindAllStringSubmatch(cleaned, -1); len(matches) > 0 {
		for _, m := range matches {
			if len(m) > 1 {
				if obj := scanJSONObjects(m[1]); obj != nil {
					return obj
				}
			}
		}
	}

	// 2. Scan the full cleaned string for any balanced valid JSON object
	if obj := scanJSONObjects(cleaned); obj != nil {
		return obj
	}

	// 3. Salvage truncated JSON when explicitly allowed
	if allowSalvage {
		if obj := salvageTruncatedJSON(cleaned); obj != nil {
			return obj
		}
	}
	return nil
}

// StripReasoning removes <think>...</think> and <thinking>...</thinking> blocks (closed or unclosed prefix).
func StripReasoning(raw string) string {
	return stripReasoning(raw)
}

func stripReasoning(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	s = reThinkClosed.ReplaceAllString(s, "")
	// Handle unclosed <think> or <thinking> tags: drop the tag prefix and keep any JSON/fence after it
	if loc := reThinkOpen.FindStringIndex(s); loc != nil {
		after := s[loc[1]:]
		// Look for a fence or line starting with '{' after the unclosed tag
		if f := strings.Index(after, "```"); f >= 0 {
			s = strings.TrimSpace(s[:loc[0]] + "\n" + after[f:])
		} else if nl := strings.Index(after, "\n{"); nl >= 0 {
			s = strings.TrimSpace(s[:loc[0]] + "\n" + after[nl+1:])
		} else {
			s = strings.TrimSpace(s[:loc[0]] + "\n" + after)
		}
	}
	return strings.TrimSpace(s)
}

// scanJSONObjects scans s using a string-and-escape-aware state machine.
// If an earlier balanced {...} fails json.Unmarshal (e.g. prose "{example}"),
// scanning continues to subsequent candidates instead of aborting early.
func scanJSONObjects(s string) map[string]any {
	n := len(s)
	for start := 0; start < n; start++ {
		if s[start] != '{' {
			continue
		}
		depth := 0
		inString := false
		escaped := false
		closed := false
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
					closed = true
					var out map[string]any
					if json.Unmarshal([]byte(s[start:i+1]), &out) == nil && out != nil {
						return out
					}
					// Failed to unmarshal this balanced span; advance past it
					start = i
					i = n
				}
			}
		}
		// If this looked like a real top-level JSON object (starts with {"...) that was truncated
		// before closing, do NOT descend into its inner child objects.
		if !closed && depth > 0 {
			rest := strings.TrimSpace(s[start+1:])
			if strings.HasPrefix(rest, "\"") {
				return nil
			}
		}
	}
	return nil
}

// salvageTruncatedJSON attempts safe balanced closure of the last JSON object starting at '{'.
func salvageTruncatedJSON(s string) map[string]any {
	start := strings.IndexByte(s, '{')
	if start < 0 {
		return nil
	}
	frag := strings.TrimSpace(s[start:])
	// Remove trailing markdown fence if present
	if idx := strings.LastIndex(frag, "```"); idx > 0 {
		frag = strings.TrimSpace(frag[:idx])
	}
	if frag == "" {
		return nil
	}

	// Walk tracking open containers and string state
	var stack []byte
	inString := false
	escaped := false
	for i := 0; i < len(frag); i++ {
		c := frag[i]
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
			stack = append(stack, '}')
		case '[':
			stack = append(stack, ']')
		case '}', ']':
			if len(stack) > 0 && stack[len(stack)-1] == c {
				stack = stack[:len(stack)-1]
			}
		}
	}

	// Build progressively trimmed attempts if the truncation happened mid-key or mid-value
	tryClose := func(prefix string) map[string]any {
		var st []byte
		inStr := false
		esc := false
		for i := 0; i < len(prefix); i++ {
			c := prefix[i]
			if inStr {
				if esc {
					esc = false
					continue
				}
				if c == '\\' {
					esc = true
					continue
				}
				if c == '"' {
					inStr = false
				}
				continue
			}
			switch c {
			case '"':
				inStr = true
			case '{':
				st = append(st, '}')
			case '[':
				st = append(st, ']')
			case '}', ']':
				if len(st) > 0 && st[len(st)-1] == c {
					st = st[:len(st)-1]
				}
			}
		}
		var b strings.Builder
		b.WriteString(prefix)
		if inStr {
			if esc {
				b.WriteByte('\\')
			}
			b.WriteByte('"')
		}
		// Clean trailing comma or colon outside string
		built := strings.TrimRightFunc(b.String(), unicode.IsSpace)
		for strings.HasSuffix(built, ",") || strings.HasSuffix(built, ":") {
			built = strings.TrimRightFunc(built[:len(built)-1], unicode.IsSpace)
		}
		var closing strings.Builder
		closing.WriteString(built)
		for i := len(st) - 1; i >= 0; i-- {
			closing.WriteByte(st[i])
		}
		var out map[string]any
		if json.Unmarshal([]byte(closing.String()), &out) == nil && out != nil {
			return out
		}
		return nil
	}

	if out := tryClose(frag); out != nil {
		return out
	}
	// Backtrack to last comma or closing brace/bracket to salvage preceding complete elements
	for cut := len(frag) - 1; cut > 1; cut-- {
		if frag[cut] == ',' || frag[cut] == '}' || frag[cut] == ']' {
			end := cut
			if frag[cut] != ',' {
				end = cut + 1
			}
			if out := tryClose(frag[:end]); out != nil {
				return out
			}
		}
	}
	return nil
}

// SplitOptions configures SplitNatural rune budgets.
type SplitOptions struct {
	TargetRunes  int
	MaxRunes     int
	OverlapRunes int
}

// DefaultSplitOptions returns the Spec 009 defaults (20k target, 24k max, 600 overlap).
func DefaultSplitOptions() SplitOptions {
	return SplitOptions{
		TargetRunes:  20000,
		MaxRunes:     24000,
		OverlapRunes: 600,
	}
}

var (
	reHeadingLine = regexp.MustCompile(`^#{1,3}\s+\S`)
	reTurnLine    = regexp.MustCompile(`^(\[\d{1,3}:\d{2}(?::\d{2})?\]|\d{1,3}:\d{2}\s+|[^\n:]{1,32}:\s+\S)`)
)

// SplitNatural divides long text into UTF-8-safe rune slices preferring natural document
// boundaries (headings, speaker turns, paragraphs, sentence ends) while keeping fenced
// code blocks, LaTeX $$ blocks, and Markdown tables intact whenever possible.
func SplitNatural(text string, opts SplitOptions) []string {
	if opts.TargetRunes <= 0 {
		opts.TargetRunes = 20000
	}
	if opts.MaxRunes < opts.TargetRunes {
		opts.MaxRunes = opts.TargetRunes + opts.TargetRunes/5
	}
	if opts.OverlapRunes < 0 {
		opts.OverlapRunes = 0
	}
	if opts.OverlapRunes >= opts.TargetRunes/2 {
		opts.OverlapRunes = opts.TargetRunes / 4
	}

	totalRunes := len([]rune(text))
	if totalRunes <= opts.MaxRunes {
		return []string{text}
	}

	type lineInfo struct {
		text       string
		runeStart  int
		runeEnd    int
		atomic     bool // inside code fence, math block, or markdown table
		isHeading  bool
		isTurn     bool
		isBlank    bool
		endsPeriod bool
	}

	rawLines := strings.SplitAfter(text, "\n")
	lines := make([]lineInfo, 0, len(rawLines))
	inFence := false
	fenceMarker := ""
	inMath := false
	pos := 0

	for _, raw := range rawLines {
		rLen := len([]rune(raw))
		trimmed := strings.TrimSpace(raw)
		wasAtomic := inFence || inMath

		if !inMath && (strings.HasPrefix(trimmed, "```") || strings.HasPrefix(trimmed, "~~~")) {
			marker := trimmed[:3]
			if !inFence {
				inFence = true
				fenceMarker = marker
			} else if marker == fenceMarker {
				inFence = false
				fenceMarker = ""
			}
		} else if !inFence && strings.HasPrefix(trimmed, "$$") {
			// Single-line $$...$$ does not toggle block state
			if strings.Count(trimmed, "$$") == 1 {
				inMath = !inMath
			}
		}

		isTable := !inFence && !inMath && strings.HasPrefix(trimmed, "|") && strings.Contains(trimmed[1:], "|")
		atomic := wasAtomic || inFence || inMath || isTable

		lines = append(lines, lineInfo{
			text:       raw,
			runeStart:  pos,
			runeEnd:    pos + rLen,
			atomic:     atomic,
			isHeading:  !atomic && reHeadingLine.MatchString(trimmed),
			isTurn:     !atomic && reTurnLine.MatchString(trimmed),
			isBlank:    !atomic && trimmed == "",
			endsPeriod: !atomic && (strings.HasSuffix(trimmed, ".") || strings.HasSuffix(trimmed, "?") || strings.HasSuffix(trimmed, "!")),
		})
		pos += rLen
	}

	// Helper: join lines[from:to]
	joinLines := func(from, to int) string {
		var b strings.Builder
		for i := from; i < to; i++ {
			b.WriteString(lines[i].text)
		}
		return b.String()
	}

	var parts []string
	startIdx := 0
	nLines := len(lines)

	for startIdx < nLines {
		startRune := lines[startIdx].runeStart
		if totalRunes-startRune <= opts.MaxRunes {
			parts = append(parts, joinLines(startIdx, nLines))
			break
		}

		minRune := startRune + (opts.TargetRunes*65)/100
		targetRune := startRune + opts.TargetRunes
		maxRune := startRune + opts.MaxRunes

		// Find endIdx candidate with best boundary score near targetRune
		bestIdx := -1
		bestPriority := 99
		bestDist := 1 << 30
		fallbackIdx := -1

		for i := startIdx + 1; i < nLines; i++ {
			endRune := lines[i].runeStart // splitting BEFORE line i
			if endRune > maxRune {
				break
			}
			fallbackIdx = i
			if endRune < minRune {
				continue
			}
			// Never cut inside an atomic block (prev line atomic AND current line atomic)
			if lines[i-1].atomic && lines[i].atomic {
				continue
			}
			// Also avoid cutting immediately after a fence opener or inside open table
			prio := 5
			switch {
			case lines[i].isHeading:
				prio = 1
			case lines[i].isTurn:
				prio = 2
			case lines[i-1].isBlank:
				prio = 3
			case lines[i-1].endsPeriod:
				prio = 4
			default:
				prio = 5
			}
			dist := endRune - targetRune
			if dist < 0 {
				dist = -dist
			}
			if prio < bestPriority || (prio == bestPriority && dist < bestDist) {
				bestPriority = prio
				bestDist = dist
				bestIdx = i
			}
		}

		if bestIdx <= startIdx {
			// If an atomic block spans past maxRune, try extending right past the atomic block if reasonable
			if fallbackIdx > startIdx && fallbackIdx < nLines && lines[fallbackIdx-1].atomic && lines[fallbackIdx].atomic {
				ext := fallbackIdx
				for ext < nLines && lines[ext].atomic && lines[ext].runeEnd-startRune <= opts.MaxRunes*3/2 {
					ext++
				}
				if ext < nLines && !lines[ext].atomic {
					bestIdx = ext
				}
			}
		}

		if bestIdx <= startIdx {
			if fallbackIdx > startIdx {
				bestIdx = fallbackIdx
			} else {
				// Single giant line exceeding MaxRunes: hard rune-slice at word boundary
				r := []rune(lines[startIdx].text)
				for off := 0; off < len(r); {
					end := min(off+opts.TargetRunes, len(r))
					if end < len(r) {
						for back := end; back > off+opts.TargetRunes/2; back-- {
							if unicode.IsSpace(r[back]) {
								end = back + 1
								break
							}
						}
					}
					parts = append(parts, string(r[off:end]))
					if end == len(r) {
						break
					}
					next := end - opts.OverlapRunes
					if next <= off {
						next = end
					}
					off = next
				}
				startIdx++
				continue
			}
		}

		parts = append(parts, joinLines(startIdx, bestIdx))
		if bestIdx >= nLines {
			break
		}

		// Compute next startIdx with clean overlap (never starting inside an atomic block)
		nextIdx := bestIdx
		if opts.OverlapRunes > 0 {
			overlapLimit := lines[bestIdx].runeStart - opts.OverlapRunes
			cand := bestIdx
			for cand > startIdx+1 && lines[cand-1].runeStart >= overlapLimit {
				if lines[cand-1].atomic {
					break
				}
				cand--
			}
			if cand < bestIdx && !lines[cand].atomic {
				nextIdx = cand
			}
		}
		if nextIdx <= startIdx {
			nextIdx = bestIdx
		}
		startIdx = nextIdx
	}

	return parts
}
