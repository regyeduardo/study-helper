package generate

import (
	"context"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/regyeduardo/study-helper/api/internal/prompts"
)

// Spec 009 User Story 2: Lesson, Explanation & Meeting Markdown pipeline.
// Supports direct streaming Markdown with single-line <!-- diagram:N kind="..." hint="..." -->
// markers, balanced map-reduce outlining for long sources (>36k runes), parallel diagram
// resolution with zero TableFallback, and backward-compatible handling of legacy JSON elements.

const (
	phaseOneTries      = 5
	phaseTwoTries      = 2
	longLessonRunes    = 36000
	outlineConcurrency = 4
	diagramConcurrency = 3
	maxDirectDiagrams  = 5
)

var (
	elementTypes    = map[string]bool{"heading": true, "paragraph": true, "bulletedList": true, "orderedList": true, "checklist": true, "blockquote": true, "codeBlock": true, "table": true, "alert": true, "horizontalRule": true, "details": true, "diagram": true}
	alertStyles     = map[string]string{"note": "NOTE", "tip": "TIP", "important": "IMPORTANT", "warning": "WARNING", "caution": "CAUTION"}
	diagramTypes    = []string{"flowchart", "sequence", "class", "state", "er", "pie", "gantt", "mindmap", "timeline"}
	thinkBlockRe    = regexp.MustCompile(`(?is)<think>.*?</think>|<thinking>.*?</thinking>`)
	diagramMarkerRe = regexp.MustCompile(`(?i)<!--\s*diagram:\s*(\d+)([^>]*)-->`)
	diagramAttrRe   = regexp.MustCompile(`(?i)\b(kind|type|hint)\s*=\s*(?:"([^"]*)"|'([^']*)'|([^\s"'>]+))`)
	multiBlankRe    = regexp.MustCompile(`\n{3,}`)
)

// Element is an element of a lesson as the legacy JSON format writes it.
type Element = map[string]any

// DiagramSlot is a diagram the lesson asks for: its type and what it shows.
type DiagramSlot struct {
	Type string
	Hint string
}

type directDiagramSlot struct {
	Index   int
	Type    string
	Hint    string
	Context string
}

// LessonError is a lesson answer that does not hold (it goes back to the AI with the reason).
type LessonError struct{ reason string }

func (e *LessonError) Error() string { return e.reason }

func lessonError(format string, args ...any) error { return &LessonError{fmt.Sprintf(format, args...)} }

func filledText(value any) bool { return strings.TrimSpace(jsText(value)) != "" }

func nonEmpty(value any) bool {
	if list, ok := value.([]any); ok {
		return len(list) > 0
	}
	return truthy(value)
}

func integer(value any) (int, bool) {
	number, ok := value.(float64)
	if !ok || number != float64(int(number)) {
		return 0, false
	}
	return int(number), true
}

func jsonOf(value any) string {
	if value == nil {
		return "null"
	}
	raw, _ := marshalPlain(value)
	return raw
}

func validateElement(index int, element Element, diagrams []any) error {
	kind := jsText(element["type"])
	switch kind {
	case "heading":
		if !filledText(element["text"]) {
			return lessonError("elemento[%d] (heading) sem 'text'", index)
		}
		if level, ok := integer(element["level"]); !ok || level < 1 || level > 6 {
			return lessonError("elemento[%d] (heading) precisa de 'level' entre 1 e 6", index)
		}
	case "paragraph", "blockquote", "codeBlock":
		if !filledText(element["text"]) {
			return lessonError("elemento[%d] (%s) sem 'text'", index, kind)
		}
	case "bulletedList", "orderedList":
		if !nonEmpty(element["items"]) {
			return lessonError("elemento[%d] (%s) sem 'items'", index, kind)
		}
	case "checklist":
		if !nonEmpty(element["checkItems"]) {
			return lessonError("elemento[%d] (checklist) sem 'checkItems'", index)
		}
	case "table":
		if !nonEmpty(element["headers"]) {
			return lessonError("elemento[%d] (table) sem 'headers'", index)
		}
		if !nonEmpty(element["rows"]) {
			return lessonError("elemento[%d] (table) sem 'rows'", index)
		}
	case "alert":
		if !filledText(element["text"]) {
			return lessonError("elemento[%d] (alert) sem 'text'", index)
		}
	case "details":
		if !filledText(element["summary"]) {
			return lessonError("elemento[%d] (details) sem 'summary'", index)
		}
		if !filledText(element["text"]) {
			return lessonError("elemento[%d] (details) sem 'text'", index)
		}
	case "diagram":
		if at, ok := integer(element["diagramIndex"]); !ok || at < 0 || at >= len(diagrams) {
			return lessonError("elemento[%d] (diagram) tem diagramIndex fora dos limites: %s", index, jsonOf(element["diagramIndex"]))
		}
	}
	return nil
}

// ValidateLesson checks a legacy JSON lesson: its elements and the diagrams they point to.
func ValidateLesson(payload map[string]any) ([]Element, []DiagramSlot, error) {
	markdown, ok := payload["markdown"].(map[string]any)
	if !ok {
		return nil, nil, lessonError("resposta sem o objeto 'markdown'")
	}
	items, ok := markdown["elements"].([]any)
	if !ok || len(items) == 0 {
		return nil, nil, lessonError("'elements' vazio ou ausente")
	}
	diagrams := []any{}
	if raw, present := markdown["diagrams"]; present && raw != nil {
		list, ok := raw.([]any)
		if !ok {
			return nil, nil, lessonError("'diagrams' precisa ser uma lista")
		}
		diagrams = list
	}
	elements := make([]Element, len(items))
	for index, item := range items {
		element, ok := item.(map[string]any)
		if !ok {
			return nil, nil, lessonError("elemento[%d] não é um objeto", index)
		}
		if !elementTypes[jsText(element["type"])] {
			return nil, nil, lessonError("elemento[%d] tem tipo desconhecido: '%s'", index, jsText(element["type"]))
		}
		if err := validateElement(index, element, diagrams); err != nil {
			return nil, nil, err
		}
		elements[index] = element
	}
	slots := make([]DiagramSlot, len(diagrams))
	for index, item := range diagrams {
		slot, ok := item.(map[string]any)
		if !ok {
			return nil, nil, lessonError("diagrama[%d] não é um objeto", index)
		}
		if !contains(diagramTypes, jsText(slot["type"])) {
			return nil, nil, lessonError("diagrama[%d] tem tipo inválido: '%s'", index, jsText(slot["type"]))
		}
		if !filledText(slot["hint"]) {
			return nil, nil, lessonError("diagrama[%d] está sem 'hint'", index)
		}
		slots[index] = DiagramSlot{Type: jsText(slot["type"]), Hint: jsText(slot["hint"])}
	}
	return elements, slots, nil
}

func renderDiagram(element Element, resolved []string, placeholders bool) string {
	index, _ := integer(element["diagramIndex"])
	if placeholders || resolved == nil {
		return "<!-- diagram:" + strconv.Itoa(index) + " -->"
	}
	if index < 0 || index >= len(resolved) {
		return ""
	}
	content := strings.TrimSpace(resolved[index])
	if content == "" {
		return ""
	}
	return "```mermaid\n" + content + "\n```"
}

func quoted(value any) string {
	lines := strings.Split(jsText(value), "\n")
	for i, line := range lines {
		lines[i] = "> " + line
	}
	return strings.Join(lines, "\n")
}

func anyList(value any) []any {
	list, _ := value.([]any)
	return list
}

func renderTable(element Element) string {
	headers := []string{}
	for _, header := range anyList(element["headers"]) {
		headers = append(headers, jsText(header))
	}
	dashes := make([]string, len(headers))
	for i := range dashes {
		dashes[i] = "---"
	}
	lines := []string{"| " + strings.Join(headers, " | ") + " |", "|" + strings.Join(dashes, "|") + "|"}
	for _, row := range anyList(element["rows"]) {
		cells := []string{}
		for _, cell := range anyList(row) {
			cells = append(cells, jsText(cell))
		}
		for len(cells) < len(headers) {
			cells = append(cells, "")
		}
		lines = append(lines, "| "+strings.Join(cells[:len(headers)], " | ")+" |")
	}
	return strings.Join(lines, "\n")
}

func renderElement(element Element) string {
	switch jsText(element["type"]) {
	case "heading":
		level, _ := integer(element["level"])
		return strings.Repeat("#", level) + " " + jsText(element["text"])
	case "paragraph":
		return jsText(element["text"])
	case "bulletedList":
		lines := []string{}
		for _, item := range anyList(element["items"]) {
			lines = append(lines, "- "+jsText(item))
		}
		return strings.Join(lines, "\n")
	case "orderedList":
		lines := []string{}
		for position, item := range anyList(element["items"]) {
			lines = append(lines, strconv.Itoa(position+1)+". "+jsText(item))
		}
		return strings.Join(lines, "\n")
	case "checklist":
		lines := []string{}
		for _, raw := range anyList(element["checkItems"]) {
			item, _ := raw.(map[string]any)
			mark := " "
			if truthy(item["checked"]) {
				mark = "x"
			}
			lines = append(lines, "- ["+mark+"] "+jsText(item["text"]))
		}
		return strings.Join(lines, "\n")
	case "blockquote":
		return quoted(element["text"])
	case "codeBlock":
		return "```" + jsText(element["language"]) + "\n" + jsText(element["text"]) + "\n```"
	case "table":
		return renderTable(element)
	case "alert":
		style, ok := alertStyles[strings.ToLower(jsText(or(element["style"], "note")))]
		if !ok {
			style = "NOTE"
		}
		return "> [!" + style + "]\n" + quoted(element["text"])
	case "horizontalRule":
		return "---"
	case "details":
		return "<details><summary>" + jsText(element["summary"]) + "</summary>\n\n" + jsText(element["text"]) + "\n\n</details>"
	}
	return ""
}

// BuildMarkdown writes a legacy JSON lesson; `placeholders`: the diagrams still to come as marks.
func BuildMarkdown(elements []Element, resolved []string, placeholders bool) string {
	blocks := []string{}
	for _, element := range elements {
		block := ""
		if element["type"] == "diagram" {
			block = renderDiagram(element, resolved, placeholders)
		} else {
			block = renderElement(element)
		}
		if block != "" {
			blocks = append(blocks, block)
		}
	}
	return StripExternalLinks(strings.TrimSpace(strings.Join(blocks, "\n\n")) + "\n")
}

var (
	fenced       = regexp.MustCompile("(```[\\s\\S]*?```|~~~[\\s\\S]*?~~~|`[^`\\n]*`)")
	markdownLink = regexp.MustCompile(`\[([^\]\n]*)\]\(\s*([^)\s]+)[^)]*\)`)
	angleURL     = regexp.MustCompile(`<\s*(https?://[^>\s]+)\s*>`)
	bareURL      = regexp.MustCompile(`(?:https?://|www\.)[^\s<>)\]]+`)
	externalLink = regexp.MustCompile(`(?i)^(https?://|www\.|//)`)
	manySpaces   = regexp.MustCompile(`[ \t]{2,}`)
	spaceBefore  = regexp.MustCompile(` +([,.;:!?])`)
)

func wordByte(b byte) bool {
	return b == '_' || (b >= '0' && b <= '9') || (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z')
}

func cleanLinks(text string) string {
	text = markdownLink.ReplaceAllStringFunc(text, func(whole string) string {
		parts := markdownLink.FindStringSubmatch(whole)
		if externalLink.MatchString(parts[2]) {
			return parts[1]
		}
		return whole
	})
	text = angleURL.ReplaceAllString(text, "")
	// a bare address not right after a letter, a digit, "_" or "(" (JavaScript's lookbehind, which Go's regexp does not have)
	var out strings.Builder
	last := 0
	for _, at := range bareURL.FindAllStringIndex(text, -1) {
		if at[0] > 0 && (wordByte(text[at[0]-1]) || text[at[0]-1] == '(') {
			continue
		}
		out.WriteString(text[last:at[0]])
		last = at[1]
	}
	out.WriteString(text[last:])
	text = manySpaces.ReplaceAllString(out.String(), " ")
	return spaceBefore.ReplaceAllString(text, "$1")
}

// StripExternalLinks takes the outside addresses out of the text, never out of code (links.ts).
func StripExternalLinks(markdown string) string {
	var out strings.Builder
	last := 0
	for _, at := range fenced.FindAllStringIndex(markdown, -1) {
		out.WriteString(cleanLinks(markdown[last:at[0]]))
		out.WriteString(markdown[at[0]:at[1]])
		last = at[1]
	}
	out.WriteString(cleanLinks(markdown[last:]))
	return out.String()
}

var textTypes = map[string]bool{"paragraph": true, "heading": true, "bulletedList": true, "orderedList": true}

func elementText(element Element) string {
	kind := jsText(element["type"])
	if !textTypes[kind] {
		return ""
	}
	if kind == "bulletedList" || kind == "orderedList" {
		items := []string{}
		for _, item := range anyList(element["items"]) {
			items = append(items, jsText(item))
		}
		return strings.Join(items, "\n")
	}
	return jsText(element["text"])
}

func buildContext(elements []Element, at int) string {
	before, after := []string{}, []string{}
	for index := at - 1; index >= 0 && len(before) < 3; index-- {
		if value := elementText(elements[index]); value != "" {
			before = append([]string{value}, before...)
		}
	}
	for index := at + 1; index < len(elements) && len(after) < 3; index++ {
		if value := elementText(elements[index]); value != "" {
			after = append(after, value)
		}
	}
	return strings.Join(append(before, after...), "\n\n")
}

func diagramPrompt(kind, hint, context, previousError string) string {
	parts := []string{}
	if previousError != "" {
		parts = append(parts, "[Auto-Correção]\nErro na tentativa anterior: "+previousError+"\n")
	}
	parts = append(parts, ServerDiagramSchema(kind), "\nO diagrama deve mostrar: "+hint+"\n", "Contexto do conteúdo:\n"+context+"\n", "Retorne apenas o objeto JSON de dados, sem cercas de markdown e sem campos extras.")
	return strings.Join(parts, "\n")
}

func withStageProfile(ctx context.Context, p CallProfile) context.Context {
	if prev, ok := CallProfileFromContext(ctx); ok && p.OnEvent == nil {
		p.OnEvent = prev.OnEvent
	}
	return WithCallProfile(ctx, p)
}

func resolveSingleDiagram(ctx context.Context, chat Chat, kind, hint, localCtx string, cacheSystem bool) (string, error) {
	diagCtx := withStageProfile(ctx, CallProfile{
		Stage:           "diagram",
		Temperature:     floatPtr(0.15),
		ReasoningEffort: "none",
		JSONMode:        true,
		CacheSystem:     cacheSystem,
	})
	previous := ""
	for attempt := 0; attempt < phaseTwoTries; attempt++ {
		raw, err := chat(diagCtx, diagramPrompt(kind, hint, localCtx, previous), prompts.Text("DIAGRAM_PROMPT"), 0)
		if err != nil {
			if cancelled(ctx, err) {
				return "", err
			}
			previous = err.Error()
			continue
		}
		data := ExtractJSON(raw)
		if data == nil {
			previous = "resposta sem JSON válido para o diagrama " + kind
			continue
		}
		code, err := Diagram(kind, data)
		if err == nil {
			return code, nil
		}
		previous = err.Error()
	}
	emitDegradation(diagCtx, "diagram_omitted")
	return "", nil
}

func resolveDiagram(ctx context.Context, chat Chat, elements []Element, slots []DiagramSlot, slot int) (string, error) {
	at := -1
	for index, element := range elements {
		if element["type"] == "diagram" {
			if number, ok := integer(element["diagramIndex"]); ok && number == slot {
				at = index
				break
			}
		}
	}
	localCtx := buildContext(elements, at)
	return resolveSingleDiagram(ctx, chat, slots[slot].Type, slots[slot].Hint, localCtx, len(slots) > 1)
}

func stripThinkBlocks(text string) string {
	var out strings.Builder
	last := 0
	for _, at := range fenced.FindAllStringIndex(text, -1) {
		out.WriteString(thinkBlockRe.ReplaceAllString(text[last:at[0]], ""))
		out.WriteString(text[at[0]:at[1]])
		last = at[1]
	}
	out.WriteString(thinkBlockRe.ReplaceAllString(text[last:], ""))
	return out.String()
}

func fenceDelimiter(line string) (byte, int) {
	trimmed := strings.TrimLeft(line, " \t")
	if len(trimmed) < 3 {
		return 0, 0
	}
	ch := trimmed[0]
	if ch != '`' && ch != '~' {
		return 0, 0
	}
	n := 0
	for n < len(trimmed) && trimmed[n] == ch {
		n++
	}
	if n < 3 {
		return 0, 0
	}
	return ch, n
}

func closeUnclosedFences(md string) string {
	lines := strings.Split(md, "\n")
	var openChar byte
	var openLen int
	for _, line := range lines {
		ch, n := fenceDelimiter(line)
		if ch == 0 {
			continue
		}
		if openChar == 0 {
			openChar, openLen = ch, n
		} else if ch == openChar && n >= openLen {
			rest := strings.TrimSpace(strings.TrimLeft(line, " \t")[n:])
			if rest == "" {
				openChar, openLen = 0, 0
			}
		}
	}
	if openChar != 0 {
		closing := strings.Repeat(string(openChar), openLen)
		if strings.HasSuffix(md, "\n") {
			return md + closing + "\n"
		}
		return md + "\n" + closing
	}
	return md
}

func unwrapMarkdownWrapper(md string) string {
	trimmed := strings.TrimSpace(md)
	lines := strings.Split(trimmed, "\n")
	if len(lines) < 3 {
		return trimmed
	}
	first := strings.TrimSpace(lines[0])
	last := strings.TrimSpace(lines[len(lines)-1])
	lowerFirst := strings.ToLower(first)
	if (lowerFirst != "```markdown" && lowerFirst != "```md") || last != "```" {
		return trimmed
	}
	inner := strings.Join(lines[1:len(lines)-1], "\n")
	// Only unwrap if inner fences are balanced (avoid breaking if closing ``` belonged to an inner block).
	if closeUnclosedFences(inner) != inner {
		return trimmed
	}
	return strings.TrimSpace(inner)
}

func cleanBlankLines(md string) string {
	cleaned := multiBlankRe.ReplaceAllString(strings.TrimSpace(md), "\n\n")
	if cleaned == "" {
		return ""
	}
	return cleaned + "\n"
}

func isLegacyLessonJSON(raw string) (map[string]any, bool) {
	cleaned := strings.TrimSpace(stripThinkBlocks(raw))
	if strings.HasPrefix(cleaned, "```") && strings.HasSuffix(cleaned, "```") {
		if nl := strings.IndexByte(cleaned, '\n'); nl > 0 {
			cleaned = strings.TrimSpace(cleaned[nl+1 : len(cleaned)-3])
		}
	}
	if !strings.HasPrefix(cleaned, "{") || !strings.HasSuffix(cleaned, "}") {
		return nil, false
	}
	payload := ExtractJSON(raw)
	if payload == nil {
		return nil, false
	}
	if _, hasMD := payload["markdown"]; hasMD {
		return payload, true
	}
	return nil, false
}

func extractLocalContext(md string, start, end int) string {
	beforeRunes := []rune(md[:start])
	if len(beforeRunes) > 1200 {
		beforeRunes = beforeRunes[len(beforeRunes)-1200:]
	}
	afterRunes := []rune(md[end:])
	if len(afterRunes) > 800 {
		afterRunes = afterRunes[:800]
	}
	combined := string(beforeRunes) + "\n\n" + string(afterRunes)
	combined = diagramMarkerRe.ReplaceAllString(combined, "")
	return strings.TrimSpace(combined)
}

func parseDirectDiagrams(md string) (string, []directDiagramSlot) {
	// Skip fenced code ranges so literal examples of diagram comments inside code blocks stay untouched.
	fencedRanges := fenced.FindAllStringIndex(md, -1)
	inFenced := func(pos int) bool {
		for _, r := range fencedRanges {
			if pos >= r[0] && pos < r[1] {
				return true
			}
		}
		return false
	}

	matches := diagramMarkerRe.FindAllStringSubmatchIndex(md, -1)
	if len(matches) == 0 {
		return md, nil
	}

	var out strings.Builder
	var slots []directDiagramSlot
	last := 0
	for _, m := range matches {
		if inFenced(m[0]) {
			continue
		}
		out.WriteString(md[last:m[0]])
		last = m[1]

		attrsText := md[m[4]:m[5]]
		kind := ""
		hint := ""
		for _, am := range diagramAttrRe.FindAllStringSubmatch(attrsText, -1) {
			key := strings.ToLower(am[1])
			val := am[2]
			if val == "" {
				val = am[3]
			}
			if val == "" {
				val = am[4]
			}
			val = strings.TrimSpace(val)
			switch key {
			case "kind", "type":
				kind = strings.ToLower(val)
			case "hint":
				hint = val
			}
		}
		if hint == "" || len(slots) >= maxDirectDiagrams {
			continue
		}
		if _, ok := generators[kind]; !ok {
			kind = "flowchart"
		}
		idx := len(slots)
		slots = append(slots, directDiagramSlot{
			Index:   idx,
			Type:    kind,
			Hint:    hint,
			Context: extractLocalContext(md, m[0], m[1]),
		})
		out.WriteString("<!-- diagram:" + strconv.Itoa(idx) + " -->")
	}
	out.WriteString(md[last:])
	return out.String(), slots
}

func buildLongSourceOutline(ctx context.Context, chat Chat, content, instruction string) (string, error) {
	parts := SplitNatural(strings.TrimSpace(content), DefaultSplitOptions())
	total := len(parts)
	var doneCount atomic.Int32

	outlines, err := runPool(ctx, parts, outlineConcurrency, func(pCtx context.Context, idx int, piece string) (string, error) {
		callCtx := withStageProfile(pCtx, CallProfile{
			Stage:           "lesson_outline",
			Temperature:     floatPtr(0.2),
			ReasoningEffort: "none",
			CacheSystem:     total > 1,
		})
		user := fmt.Sprintf("Parte %d de %d do material original:\n\n%s", idx+1, total, piece)
		if strings.TrimSpace(instruction) != "" {
			user = WithInstruction(user, instruction)
		}
		raw, err := chat(callCtx, user, ServerOutlinePrompt, 0)
		if err != nil {
			return "", err
		}
		d := int(doneCount.Add(1))
		reportProgress(pCtx, fmt.Sprintf("Analisando o material (%d de %d)", d, total), d, total)
		return strings.TrimSpace(stripThinkBlocks(raw)), nil
	})
	if err != nil {
		return "", err
	}

	var b strings.Builder
	b.WriteString("Mapa estruturado de cobertura do material completo (início, meio e fim). ")
	b.WriteString("Cubra TODAS as partes abaixo de forma equilibrada, sem omitir o meio nem o final:\n\n")
	for i, partOutline := range outlines {
		if partOutline == "" {
			continue
		}
		fmt.Fprintf(&b, "### Parte %d de %d\n\n%s\n\n", i+1, total, partOutline)
	}
	return strings.TrimSpace(b.String()), nil
}

func stageForKind(kind string) string {
	switch strings.ToLower(strings.TrimSpace(kind)) {
	case "explanation":
		return "write_explanation"
	case "meeting":
		return "write_meeting"
	default:
		return "write_lesson"
	}
}

func upgradeSystemPrompt(system string) (upgraded string, stage string, isServerPrompt bool) {
	switch system {
	case prompts.Text("LESSON_PROMPT"), ServerLessonPrompt:
		return ServerLessonPrompt, "write_lesson", true
	case prompts.Text("EXPLANATION_PROMPT"), ServerExplanationPrompt:
		return ServerExplanationPrompt, "write_explanation", true
	case prompts.Text("MEETING_PROMPT"), ServerMeetingPrompt:
		return ServerMeetingPrompt, "write_meeting", true
	default:
		return system, "write_lesson", false
	}
}

func contentRun(ctx context.Context, chat Chat, input, system, stage string, onSnapshot func(phase, md string)) (string, error) {
	var (
		legacyElements []Element
		legacySlots    []DiagramSlot
		directMD       string
		last           string
	)

	for attempt := 0; attempt < phaseOneTries; attempt++ {
		prompt := system
		if last != "" {
			prompt = "[Auto-Correção]\nErro na tentativa anterior: " + last + "\n--- PROMPT ORIGINAL (não modificar) ---\n" + system
		}

		var (
			bufMu sync.Mutex
			buf   strings.Builder
		)
		var onDelta func(string)
		if onSnapshot != nil {
			onDelta = func(delta string) {
				bufMu.Lock()
				buf.WriteString(delta)
				snap := stripThinkBlocks(buf.String())
				bufMu.Unlock()
				onSnapshot("writing", snap)
			}
		}

		callCtx := withStageProfile(ctx, CallProfile{
			Stage:       stage,
			Temperature: floatPtr(0.65),
			OnDelta:     onDelta,
		})
		raw, err := chat(callCtx, input, prompt, 0)
		if err != nil {
			return "", err
		}
		if raw == "" {
			bufMu.Lock()
			raw = buf.String()
			bufMu.Unlock()
		}

		if payload, isLegacy := isLegacyLessonJSON(raw); isLegacy {
			found, diagrams, err := ValidateLesson(payload)
			if err != nil {
				last = err.Error()
				continue
			}
			legacyElements, legacySlots = found, diagrams
			break
		}

		cleaned := closeUnclosedFences(unwrapMarkdownWrapper(stripThinkBlocks(raw)))
		if strings.TrimSpace(cleaned) == "" {
			last = "resposta vazia da IA"
			continue
		}
		directMD = cleaned
		break
	}

	// Legacy JSON path (backward-compatible, with zero TableFallback).
	if legacyElements != nil {
		indices := make([]int, len(legacySlots))
		for i := range indices {
			indices[i] = i
		}
		resolved, err := runPool(ctx, indices, diagramConcurrency, func(pCtx context.Context, _ int, slot int) (string, error) {
			return resolveDiagram(pCtx, chat, legacyElements, legacySlots, slot)
		})
		if err != nil {
			return "", err
		}
		return BuildMarkdown(legacyElements, resolved, false), nil
	}

	if directMD == "" {
		return "", fmt.Errorf("Geração falhou após %d tentativas: %s", phaseOneTries, last)
	}

	// Direct Markdown path (Spec 009).
	mdWithPlaceholders, slots := parseDirectDiagrams(directMD)
	if len(slots) == 0 {
		return StripExternalLinks(cleanBlankLines(mdWithPlaceholders)), nil
	}

	if onSnapshot != nil {
		onSnapshot("diagrams", StripExternalLinks(mdWithPlaceholders))
	}

	var (
		mdMu      sync.Mutex
		currentMD = mdWithPlaceholders
		doneCount atomic.Int32
		total     = len(slots)
	)

	_, err := runPool(ctx, slots, diagramConcurrency, func(pCtx context.Context, _ int, slot directDiagramSlot) (struct{}, error) {
		code, err := resolveSingleDiagram(pCtx, chat, slot.Type, slot.Hint, slot.Context, total > 1)
		if err != nil {
			return struct{}{}, err
		}
		placeholder := "<!-- diagram:" + strconv.Itoa(slot.Index) + " -->"
		replacement := ""
		if strings.TrimSpace(code) != "" {
			replacement = "```mermaid\n" + code + "\n```"
		}

		mdMu.Lock()
		currentMD = strings.Replace(currentMD, placeholder, replacement, 1)
		snap := StripExternalLinks(cleanBlankLines(currentMD))
		mdMu.Unlock()

		d := int(doneCount.Add(1))
		reportProgress(pCtx, fmt.Sprintf("Desenhando os diagramas (%d de %d)", d, total), d, total)
		if onSnapshot != nil {
			onSnapshot("diagrams", snap)
		}
		return struct{}{}, nil
	})
	if err != nil {
		return "", err
	}

	return StripExternalLinks(cleanBlankLines(currentMD)), nil
}

// ValidateLessonMarkdown performs zero-AI post-generation structural validation on generated Aula/Explicação Markdown (Spec 010 FR-029).
// Returns an empty slice when valid; otherwise returns concrete defects (unbalanced code fences, unbalanced $$ math blocks, unresolved diagram markers).
func ValidateLessonMarkdown(markdown, source string) []string {
	var issues []string
	// 1. Balanced fenced code blocks (```)
	fenceCount := 0
	for _, line := range strings.Split(markdown, "\n") {
		if strings.HasPrefix(strings.TrimSpace(line), "```") {
			fenceCount++
		}
	}
	if fenceCount%2 != 0 {
		issues = append(issues, "cerca de código (```) não fechada")
	}
	// 2. Balanced display math blocks ($$) outside fenced code
	mathCount := 0
	inCode := false
	for _, line := range strings.Split(markdown, "\n") {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "```") {
			inCode = !inCode
			continue
		}
		if !inCode {
			mathCount += strings.Count(line, "$$")
		}
	}
	if mathCount%2 != 0 {
		issues = append(issues, "bloco matemático ($$) desbalanceado")
	}
	// 3. Unresolved diagram markers outside fenced code blocks
	inCode = false
	for _, line := range strings.Split(markdown, "\n") {
		if strings.HasPrefix(strings.TrimSpace(line), "```") {
			inCode = !inCode
			continue
		}
		if !inCode && diagramMarkerRe.MatchString(line) {
			issues = append(issues, "marcador de diagrama <!-- diagram:N --> residual não resolvido")
			break
		}
	}
	_ = source
	return issues
}

// repairLessonMarkdown fixes deterministic structural defects cleanly (cost = 0 for trivial closures).
func repairLessonMarkdown(markdown string) string {
	lines := strings.Split(markdown, "\n")
	inCode := false
	for i, line := range lines {
		if strings.HasPrefix(strings.TrimSpace(line), "```") {
			inCode = !inCode
			continue
		}
		if !inCode {
			lines[i] = diagramMarkerRe.ReplaceAllString(line, "")
		}
	}
	out := strings.Join(lines, "\n")
	fenceCount := 0
	for _, line := range strings.Split(out, "\n") {
		if strings.HasPrefix(strings.TrimSpace(line), "```") {
			fenceCount++
		}
	}
	if fenceCount%2 != 0 {
		out = strings.TrimRight(out, "\n") + "\n```\n"
	}
	mathCount := 0
	inCode = false
	for _, line := range strings.Split(out, "\n") {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "```") {
			inCode = !inCode
			continue
		}
		if !inCode {
			mathCount += strings.Count(line, "$$")
		}
	}
	if mathCount%2 != 0 {
		out = strings.TrimRight(out, "\n") + "\n$$\n"
	}
	return cleanBlankLines(out)
}

// ContentDirect writes a lesson, explanation, or text-mode meeting in direct streaming Markdown,
// running balanced map-reduce outlining for >36k rune sources and resolving diagrams in parallel
// without TableFallback.
func ContentDirect(ctx context.Context, chat Chat, content, kind, instruction string, onSnapshot func(phase, md string)) (string, error) {
	system := ServerPromptForKind(kind)
	stage := stageForKind(kind)

	trimmed := strings.TrimSpace(content)
	input := WithInstruction(content, instruction)
	if len([]rune(trimmed)) > longLessonRunes {
		outline, err := buildLongSourceOutline(ctx, chat, trimmed, instruction)
		if err != nil {
			return "", err
		}
		input = WithInstruction(outline, instruction)
	}
	md, err := contentRun(ctx, chat, input, system, stage, onSnapshot)
	if err != nil {
		return "", err
	}
	if issues := ValidateLessonMarkdown(md, trimmed); len(issues) > 0 {
		md = repairLessonMarkdown(md)
	}
	return md, nil
}

// Content writes a lesson, explanation, or meeting note. Backward-compatible with existing callers:
// upgrades legacy browser prompt constants to server direct-Markdown prompts while transparently
// supporting both direct Markdown and legacy JSON element responses (never emitting TableFallback).
func Content(ctx context.Context, chat Chat, content, system string) (string, error) {
	upgraded, stage, isServer := upgradeSystemPrompt(system)
	input := content
	if isServer && len([]rune(strings.TrimSpace(content))) > longLessonRunes {
		outline, err := buildLongSourceOutline(ctx, chat, strings.TrimSpace(content), "")
		if err != nil {
			return "", err
		}
		input = outline
	}
	return contentRun(ctx, chat, input, upgraded, stage, nil)
}
