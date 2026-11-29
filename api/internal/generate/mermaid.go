package generate

import (
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"
)

// The diagrams of the app (src/lib/generation/mermaid.ts + Spec 009 fixes):
// the AI gives structured data, and valid Mermaid code is generated deterministically here.

var (
	flowchartShapes = map[string][2]string{"rounded": {"(", ")"}, "stadium": {"([", "])"}, "diam": {"{", "}"}, "circle": {"((", "))"}, "cyl": {"[(", ")]"}, "hex": {"{{", "}}"}, "parallelogram": {"[/", "/]"}}
	linkStyles      = map[string]string{"dotted": "-.->", "thick": "==>", "invisible": "~~~"}
	sequenceArrows  = map[string]string{"solid": "->>", "dashed": "-->>", "dotted": "-x", "async": "-)"}
	classRelations  = map[string]string{"inheritance": "--|>", "composition": "--*", "aggregation": "--o", "association": "-->"}
	erCardinalities = map[string]bool{
		"||--||": true, "||--o|": true, "||--|{": true, "||--o{": true,
		"|o--||": true, "|o--o|": true, "|o--|{": true, "|o--o{": true,
		"}|--||": true, "}|--o|": true, "}|--|{": true, "}|--o{": true,
		"}o--||": true, "}o--o|": true, "}o--|{": true, "}o--o{": true,
		"||..||": true, "||..o{": true, "}o..o{": true, "}|..|{": true,
	}
	mermaidReserved = map[string]bool{
		"end":       true,
		"subgraph":  true,
		"graph":     true,
		"flowchart": true,
		"class":     true,
		"state":     true,
		"click":     true,
		"style":     true,
		"direction": true,
		"linkstyle": true,
		"classdef":  true,
	}
	labelReplacer = strings.NewReplacer(
		"\r\n", " ",
		"\n", " ",
		"\r", " ",
		"[", " ",
		"]", " ",
		"{", " ",
		"}", " ",
		"|", " ",
		";", ",",
		`"`, "'",
		"(", " ",
		")", " ",
	)
)

// DiagramError is data the diagram cannot be drawn from.
type DiagramError struct{ reason string }

func (e *DiagramError) Error() string { return e.reason }

func diagramError(reason string) error { return &DiagramError{reason} }

// jsText is a value as JavaScript's String() writes it.
func jsText(value any) string {
	switch v := value.(type) {
	case nil:
		return ""
	case string:
		return v
	case bool:
		return strconv.FormatBool(v)
	case float64:
		if v == math.Trunc(v) && math.Abs(v) < 1e21 {
			return strconv.FormatFloat(v, 'f', -1, 64)
		}
		return strconv.FormatFloat(v, 'g', -1, 64)
	case []any:
		parts := make([]string, len(v))
		for i, item := range v {
			parts[i] = jsText(item)
		}
		return strings.Join(parts, ",")
	default:
		return "[object Object]"
	}
}

// truthy is JavaScript's truth of a JSON value.
func truthy(value any) bool {
	switch v := value.(type) {
	case nil:
		return false
	case string:
		return v != ""
	case bool:
		return v
	case float64:
		return v != 0 && !math.IsNaN(v)
	default:
		return true
	}
}

func or(value, fallback any) any {
	if truthy(value) {
		return value
	}
	return fallback
}

// dataList extracts only non-nil map objects from a JSON array, skipping non-object entries.
func dataList(value any) []map[string]any {
	list, _ := value.([]any)
	out := make([]map[string]any, 0, len(list))
	for _, item := range list {
		row, ok := item.(map[string]any)
		if !ok || row == nil {
			continue
		}
		out = append(out, row)
	}
	return out
}

func foldLatinRune(r rune) rune {
	switch r {
	case 'á', 'à', 'â', 'ã', 'ä', 'å':
		return 'a'
	case 'Á', 'À', 'Â', 'Ã', 'Ä', 'Å':
		return 'A'
	case 'é', 'è', 'ê', 'ë':
		return 'e'
	case 'É', 'È', 'Ê', 'Ë':
		return 'E'
	case 'í', 'ì', 'î', 'ï':
		return 'i'
	case 'Í', 'Ì', 'Î', 'Ï':
		return 'I'
	case 'ó', 'ò', 'ô', 'õ', 'ö', 'ø':
		return 'o'
	case 'Ó', 'Ò', 'Ô', 'Õ', 'Ö', 'Ø':
		return 'O'
	case 'ú', 'ù', 'û', 'ü':
		return 'u'
	case 'Ú', 'Ù', 'Û', 'Ü':
		return 'U'
	case 'ç':
		return 'c'
	case 'Ç':
		return 'C'
	case 'ñ':
		return 'n'
	case 'Ñ':
		return 'N'
	case 'ý', 'ÿ':
		return 'y'
	case 'Ý', 'Ÿ':
		return 'Y'
	default:
		return r
	}
}

// sanitizeID normalizes accents, spaces, and punctuation to [a-zA-Z0-9_] and prefixes
// reserved Mermaid keywords (end, subgraph, graph, flowchart, class, state, click, style, ...) with n_.
func sanitizeID(raw string) string {
	var b strings.Builder
	prevUnderscore := false
	for _, r := range strings.TrimSpace(raw) {
		r = foldLatinRune(r)
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
			prevUnderscore = false
		} else if b.Len() > 0 && !prevUnderscore {
			b.WriteByte('_')
			prevUnderscore = true
		}
	}
	out := strings.Trim(b.String(), "_")
	if out == "" {
		return ""
	}
	if mermaidReserved[strings.ToLower(out)] {
		return "n_" + out
	}
	return out
}

// cleanLabel removes/escapes characters that break Mermaid label parsing (\n, [, ], {, }, |, ;, ", (, )).
func cleanLabel(value any) string {
	replaced := labelReplacer.Replace(jsText(value))
	return strings.Join(strings.Fields(replaced), " ")
}

func oneOf(value string, allowed []string, fallback string) string {
	for _, item := range allowed {
		if value == item {
			return value
		}
	}
	return fallback
}

func flowchartNodeWithPrefix(node map[string]any, prefix string) (string, error) {
	rawID := strings.TrimSpace(jsText(node["id"]))
	cleanID := sanitizeID(rawID)
	if cleanID == "" {
		return "", diagramError("nó de flowchart sem id")
	}
	id := prefix + cleanID
	shape, ok := flowchartShapes[strings.ToLower(jsText(node["shape"]))]
	if !ok {
		shape = [2]string{"[", "]"}
	}
	return id + shape[0] + `"` + cleanLabel(or(node["text"], rawID)) + `"` + shape[1], nil
}

func flowchartLink(link map[string]any, prefix string) (string, error) {
	rawFrom := strings.TrimSpace(jsText(link["from"]))
	rawTo := strings.TrimSpace(jsText(link["to"]))
	fromID := sanitizeID(rawFrom)
	toID := sanitizeID(rawTo)
	if fromID == "" || toID == "" {
		return "", diagramError("ligação de flowchart sem origem ou destino")
	}
	source := prefix + fromID
	target := prefix + toID
	arrow := "-->"
	if strings.ToLower(jsText(link["head"])) == "none" {
		arrow = "---"
	} else if style, ok := linkStyles[strings.ToLower(jsText(link["shape"]))]; ok {
		arrow = style
	}
	if truthy(link["text"]) && arrow != "~~~" {
		return source + " " + arrow + "|" + cleanLabel(link["text"]) + "| " + target, nil
	}
	return source + " " + arrow + " " + target, nil
}

func hasSubgraphNodes(subgraphs []map[string]any) bool {
	for _, sg := range subgraphs {
		if len(dataList(sg["nodes"])) > 0 {
			return true
		}
		if hasSubgraphNodes(dataList(sg["children"])) {
			return true
		}
	}
	return false
}

func flowchartSubgraph(subgraph map[string]any, parentPrefix string) ([]string, error) {
	rawID := strings.TrimSpace(jsText(subgraph["id"]))
	sgID := sanitizeID(rawID)
	if sgID == "" {
		return nil, diagramError("subgraph sem id")
	}
	prefix := parentPrefix + sgID + "_"
	lines := []string{"subgraph " + sgID + `["` + cleanLabel(or(subgraph["title"], rawID)) + `"]`}
	for _, node := range dataList(subgraph["nodes"]) {
		line, err := flowchartNodeWithPrefix(node, prefix)
		if err != nil {
			return nil, err
		}
		lines = append(lines, line)
	}
	for _, link := range dataList(subgraph["links"]) {
		line, err := flowchartLink(link, prefix)
		if err != nil {
			return nil, err
		}
		lines = append(lines, line)
	}
	for _, child := range dataList(subgraph["children"]) {
		more, err := flowchartSubgraph(child, prefix)
		if err != nil {
			return nil, err
		}
		lines = append(lines, more...)
	}
	return append(lines, "end"), nil
}

func flowchart(data map[string]any) (string, error) {
	nodes := dataList(data["nodes"])
	subgraphs := dataList(data["subgraphs"])
	if len(nodes) == 0 && !hasSubgraphNodes(subgraphs) {
		return "", diagramError("flowchart sem nós")
	}
	direction := oneOf(strings.ToUpper(jsText(or(data["direction"], "TD"))), []string{"TD", "TB", "LR", "RL", "BT"}, "TD")
	lines := []string{"flowchart " + direction}
	for _, node := range nodes {
		line, err := flowchartNodeWithPrefix(node, "")
		if err != nil {
			return "", err
		}
		lines = append(lines, line)
	}
	for _, link := range dataList(data["links"]) {
		line, err := flowchartLink(link, "")
		if err != nil {
			return "", err
		}
		lines = append(lines, line)
	}
	for _, subgraph := range subgraphs {
		more, err := flowchartSubgraph(subgraph, "")
		if err != nil {
			return "", err
		}
		lines = append(lines, more...)
	}
	return strings.Join(lines, "\n"), nil
}

func sequence(data map[string]any) (string, error) {
	actors := dataList(data["actors"])
	if len(actors) == 0 {
		return "", diagramError("sequence sem atores")
	}
	lines := []string{"sequenceDiagram"}
	if truthy(data["autonumber"]) {
		lines = append(lines, "    autonumber")
	}
	for _, actor := range actors {
		rawID := strings.TrimSpace(jsText(actor["id"]))
		id := sanitizeID(rawID)
		if id == "" {
			return "", diagramError("ator de sequence sem id")
		}
		keyword := "participant"
		if strings.ToLower(jsText(actor["type"])) == "actor" {
			keyword = "actor"
		}
		if name := actor["name"]; truthy(name) && jsText(name) != id {
			lines = append(lines, "    "+keyword+" "+id+" as "+cleanLabel(name))
		} else if rawID != id {
			lines = append(lines, "    "+keyword+" "+id+" as "+cleanLabel(rawID))
		} else {
			lines = append(lines, "    "+keyword+" "+id)
		}
	}
	for _, message := range dataList(data["messages"]) {
		source := sanitizeID(strings.TrimSpace(jsText(message["from"])))
		target := sanitizeID(strings.TrimSpace(jsText(message["to"])))
		if source == "" || target == "" {
			return "", diagramError("mensagem de sequence sem origem ou destino")
		}
		arrow, ok := sequenceArrows[strings.ToLower(jsText(message["type"]))]
		if !ok {
			arrow = "->>"
		}
		lines = append(lines, "    "+source+arrow+target+": "+cleanLabel(message["text"]))
	}
	return strings.Join(lines, "\n"), nil
}

func classDiagram(data map[string]any) (string, error) {
	classes := dataList(data["classes"])
	if len(classes) == 0 {
		return "", diagramError("class diagram sem classes")
	}
	direction := oneOf(strings.ToUpper(jsText(or(data["direction"], "TB"))), []string{"TB", "LR", "RL", "BT"}, "TB")
	lines := []string{"classDiagram", "direction " + direction}
	for _, item := range classes {
		name := sanitizeID(strings.TrimSpace(jsText(item["name"])))
		if name == "" {
			return "", diagramError("classe sem nome")
		}
		body := []string{}
		for _, member := range dataList(item["members"]) {
			visibility := jsText(or(jsText(member["visibility"]), "+"))
			body = append(body, strings.TrimRight("    "+visibility+cleanLabel(member["type"])+" "+cleanLabel(member["name"]), " \t\n"))
		}
		for _, method := range dataList(item["methods"]) {
			visibility := jsText(or(jsText(method["visibility"]), "+"))
			params := []string{}
			for _, param := range dataList(method["parameters"]) {
				params = append(params, strings.TrimSpace(cleanLabel(param["type"])+" "+cleanLabel(param["name"])))
			}
			returns := cleanLabel(method["return_type"])
			if returns != "" {
				returns = " " + returns
			}
			body = append(body, "    "+visibility+cleanLabel(method["name"])+"("+strings.Join(params, ", ")+")"+returns)
		}
		if len(body) > 0 {
			lines = append(append(append(lines, "class "+name+" {"), body...), "}")
		} else {
			lines = append(lines, "class "+name)
		}
	}
	for _, relation := range dataList(data["relations"]) {
		source := sanitizeID(strings.TrimSpace(jsText(relation["from"])))
		target := sanitizeID(strings.TrimSpace(jsText(relation["to"])))
		if source == "" || target == "" {
			return "", diagramError("relação de classe sem origem ou destino")
		}
		arrow, ok := classRelations[strings.ToLower(jsText(relation["type"]))]
		if !ok {
			arrow = "-->"
		}
		if truthy(relation["label"]) {
			lines = append(lines, source+" "+arrow+" "+target+" : "+cleanLabel(relation["label"]))
		} else {
			lines = append(lines, source+" "+arrow+" "+target)
		}
	}
	return strings.Join(lines, "\n"), nil
}

func stateEndpoint(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "[*]" {
		return "[*]"
	}
	return sanitizeID(trimmed)
}

func stateDiagram(data map[string]any) (string, error) {
	states := dataList(data["states"])
	if len(states) == 0 {
		return "", diagramError("state diagram sem estados")
	}
	lines := []string{"stateDiagram-v2"}
	known := map[string]bool{}
	for _, state := range states {
		rawID := strings.TrimSpace(jsText(state["id"]))
		if rawID == "[*]" {
			continue
		}
		id := sanitizeID(rawID)
		if id == "" {
			return "", diagramError("estado sem id")
		}
		known[id] = true
		if truthy(state["description"]) {
			lines = append(lines, "    "+id+" : "+cleanLabel(state["description"]))
		} else if rawID != id {
			lines = append(lines, "    "+id+" : "+cleanLabel(rawID))
		} else {
			lines = append(lines, "    "+id)
		}
	}
	if len(known) == 0 {
		return "", diagramError("state diagram sem estados válidos")
	}
	for _, transition := range dataList(data["transitions"]) {
		source := stateEndpoint(jsText(transition["from"]))
		target := stateEndpoint(jsText(transition["to"]))
		if source == "" || target == "" {
			continue
		}
		if source == "[*]" && target == "[*]" {
			continue
		}
		if (source != "[*]" && !known[source]) || (target != "[*]" && !known[target]) {
			continue
		}
		if truthy(transition["description"]) {
			lines = append(lines, "    "+source+" --> "+target+" : "+cleanLabel(transition["description"]))
		} else {
			lines = append(lines, "    "+source+" --> "+target)
		}
	}
	return strings.Join(lines, "\n"), nil
}

func erDiagram(data map[string]any) (string, error) {
	entities := dataList(data["entities"])
	relations := dataList(data["relations"])
	if len(entities) == 0 && len(relations) == 0 {
		return "", diagramError("er diagram sem entidades nem relações")
	}
	lines := []string{"erDiagram"}
	for _, entity := range entities {
		name := sanitizeID(strings.TrimSpace(jsText(entity["name"])))
		if name == "" {
			return "", diagramError("entidade de er sem nome")
		}
		attrs := dataList(entity["attributes"])
		if len(attrs) == 0 {
			lines = append(lines, "    "+name)
			continue
		}
		lines = append(lines, "    "+name+" {")
		for _, attr := range attrs {
			aType := sanitizeID(jsText(or(attr["type"], "string")))
			aName := sanitizeID(jsText(attr["name"]))
			if aName == "" {
				continue
			}
			line := "        " + aType + " " + aName
			key := strings.ToUpper(strings.TrimSpace(jsText(attr["key"])))
			if key == "PK" || key == "FK" || key == "UK" {
				line += " " + key
			}
			lines = append(lines, line)
		}
		lines = append(lines, "    }")
	}
	for _, rel := range relations {
		source := sanitizeID(strings.TrimSpace(jsText(rel["from"])))
		target := sanitizeID(strings.TrimSpace(jsText(rel["to"])))
		if source == "" || target == "" {
			return "", diagramError("relação de er sem origem ou destino")
		}
		card := strings.TrimSpace(jsText(rel["cardinality"]))
		if !erCardinalities[card] {
			card = "||--o{"
		}
		label := cleanLabel(or(rel["label"], "relaciona"))
		lines = append(lines, "    "+source+" "+card+" "+target+` : "`+label+`"`)
	}
	return strings.Join(lines, "\n"), nil
}

func timelineDiagram(data map[string]any) (string, error) {
	sections := dataList(data["sections"])
	topEvents := dataList(data["events"])
	if len(sections) == 0 && len(topEvents) == 0 {
		return "", diagramError("timeline sem seções nem eventos")
	}
	lines := []string{"timeline"}
	if truthy(data["title"]) {
		lines = append(lines, "    title "+cleanLabel(data["title"]))
	}
	appendEvent := func(indent string, ev map[string]any) bool {
		period := cleanLabel(ev["period"])
		if period == "" {
			return false
		}
		items := []string{}
		if rawItems, ok := ev["items"].([]any); ok {
			for _, it := range rawItems {
				if cleaned := cleanLabel(it); cleaned != "" {
					items = append(items, cleaned)
				}
			}
		} else if truthy(ev["text"]) {
			if cleaned := cleanLabel(ev["text"]); cleaned != "" {
				items = append(items, cleaned)
			}
		}
		if len(items) == 0 {
			lines = append(lines, indent+period)
		} else {
			lines = append(lines, indent+period+" : "+strings.Join(items, " : "))
		}
		return true
	}
	eventCount := 0
	for _, ev := range topEvents {
		if appendEvent("    ", ev) {
			eventCount++
		}
	}
	for _, sec := range sections {
		secName := cleanLabel(sec["name"])
		if secName != "" {
			lines = append(lines, "    section "+secName)
		}
		for _, ev := range dataList(sec["events"]) {
			if appendEvent("        ", ev) {
				eventCount++
			}
		}
	}
	if eventCount == 0 {
		return "", diagramError("timeline sem eventos válidos")
	}
	return strings.Join(lines, "\n"), nil
}

func pie(data map[string]any) (string, error) {
	entries := dataList(data["data"])
	if len(entries) == 0 {
		return "", diagramError("pie sem dados")
	}
	lines := []string{"pie"}
	if truthy(data["title"]) {
		lines[0] = "pie title " + cleanLabel(data["title"])
	}
	for _, entry := range entries {
		value, ok := entry["value"].(float64)
		if !ok {
			return "", diagramError("valor de pie precisa ser numérico")
		}
		lines = append(lines, `    "`+cleanLabel(entry["label"])+`" : `+jsText(value))
	}
	return strings.Join(lines, "\n"), nil
}

func gantt(data map[string]any) (string, error) {
	sections := dataList(data["sections"])
	if len(sections) == 0 {
		return "", diagramError("gantt sem seções")
	}
	lines := []string{"gantt"}
	if truthy(data["title"]) {
		lines = append(lines, "    title "+cleanLabel(data["title"]))
	}
	format := jsText(data["dateLine"])
	if format == "" {
		format = "YYYY-MM-DD"
	}
	lines = append(lines, "    dateFormat "+format)
	for _, section := range sections {
		lines = append(lines, "    section "+cleanLabel(section["name"]))
		for _, task := range dataList(section["tasks"]) {
			status := strings.ToLower(jsText(task["status"]))
			prefix := ""
			if oneOf(status, []string{"done", "active", "crit", "milestone"}, "") != "" {
				prefix = status + ", "
			}
			start, end := jsText(task["start"]), jsText(task["end"])
			if end == "" {
				end = "1d"
			}
			description := cleanLabel(task["desc"])
			if id := sanitizeID(jsText(task["id"])); id != "" {
				lines = append(lines, "    "+description+" : "+prefix+id+", "+start+", "+end)
			} else {
				lines = append(lines, "    "+description+" : "+prefix+start+", "+end)
			}
		}
	}
	return strings.Join(lines, "\n"), nil
}

func mindmap(data map[string]any) (string, error) {
	root := strings.TrimSpace(jsText(data["root"]))
	if root == "" {
		return "", diagramError("mindmap sem raiz")
	}
	lines := []string{"mindmap", "\troot((" + cleanLabel(root) + "))"}
	for _, node := range dataList(data["nodes"]) {
		level, ok := node["level"].(float64)
		if !ok || level != math.Trunc(level) || level < 1 {
			return "", diagramError("nó de mindmap precisa de level inteiro >= 1")
		}
		lines = append(lines, strings.Repeat("\t", int(level)+1)+cleanLabel(node["text"]))
	}
	return strings.Join(lines, "\n"), nil
}

var generators = map[string]func(map[string]any) (string, error){
	"flowchart": flowchart,
	"sequence":  sequence,
	"class":     classDiagram,
	"state":     stateDiagram,
	"er":        erDiagram,
	"pie":       pie,
	"gantt":     gantt,
	"mindmap":   mindmap,
	"timeline":  timelineDiagram,
}

// Diagram writes the Mermaid code of a diagram from its type and data (generateDiagram).
func Diagram(kind string, data any) (code string, err error) {
	generator, ok := generators[strings.ToLower(jsText(kind))]
	if !ok {
		return "", diagramError("tipo de diagrama não suportado: " + kind)
	}
	record, ok := data.(map[string]any)
	if !ok {
		return "", diagramError("dados do diagrama precisam ser um objeto JSON")
	}
	defer func() {
		if r := recover(); r != nil {
			code, err = "", errors.New(fmt.Sprint(r))
		}
	}()
	return generator(record)
}
