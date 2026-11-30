package generate

import (
	"context"
	"fmt"
	"math"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"github.com/regyeduardo/study-helper/api/internal/transcribe"
)

// The "Levantamento de tarefas" of the Ata (src/lib/generation/tasks.ts): candidates by piece of the meeting, merged and reviewed in a
// single deterministic pass (with conditional tie-break only on explicit ambiguity), verified against the speech, written one by one;
// what nobody owns and what was dropped in the meeting go apart.

const (
	taskWindow          = 420.0
	taskStep            = 360.0
	maxTaskChars        = 1300
	reviewVotes         = 1
	closingSecond       = 100.0
	shortAcceptWindowS  = 90.0
	minWindowSigTokens  = 4
	minWindowMatchRatio = 0.75
)

var lineTimestampRe = regexp.MustCompile(`(?:\[▸\s*)?(\d{1,3}):(\d{2})`)

// ParseTimestampSeconds extracts the first mm:ss or mmm:ss timestamp in line
// and returns total seconds for numeric chronological sorting (e.g. 99:50 = 5990 < 100:05 = 6005).
func ParseTimestampSeconds(line string) (int, bool) {
	found := lineTimestampRe.FindStringSubmatch(line)
	if found == nil {
		return 0, false
	}
	m, err1 := strconv.Atoi(found[1])
	s, err2 := strconv.Atoi(found[2])
	if err1 != nil || err2 != nil || s >= 60 {
		return 0, false
	}
	return m*60 + s, true
}

func sortSpeechLines(lines []string) {
	sort.SliceStable(lines, func(i, j int) bool {
		si, oki := ParseTimestampSeconds(lines[i])
		sj, okj := ParseTimestampSeconds(lines[j])
		if oki && okj {
			return si < sj
		}
		if oki != okj {
			return oki
		}
		return lines[i] < lines[j]
	})
}

// PrintRequest is a print of the screen a part asks for.
type PrintRequest struct {
	Name, Marcar, Legenda string
	At                    float64
}

func capFirst(s string) string {
	r := []rune(s)
	if len(r) == 0 {
		return s
	}
	return strings.ToUpper(string(r[0])) + string(r[1:])
}

var (
	anchorContractions = map[string][]string{
		"pra":  {"para"},
		"pras": {"para", "as"},
		"pro":  {"para", "o"},
		"pros": {"para", "os"},
		"ta":   {"esta"},
		"to":   {"estou"},
		"tava": {"estava"},
		"ce":   {"voce"},
		"vc":   {"voce"},
		"tb":   {"tambem"},
		"tbm":  {"tambem"},
		"pq":   {"porque"},
	}
	anchorNumbers = map[string]string{
		"zero":      "0",
		"um":        "1",
		"uma":       "1",
		"dois":      "2",
		"duas":      "2",
		"tres":      "3",
		"quatro":    "4",
		"cinco":     "5",
		"seis":      "6",
		"sete":      "7",
		"oito":      "8",
		"nove":      "9",
		"dez":       "10",
		"onze":      "11",
		"doze":      "12",
		"treze":     "13",
		"catorze":   "14",
		"quatorze":  "14",
		"quinze":    "15",
		"dezesseis": "16",
		"dezessete": "17",
		"dezoito":   "18",
		"dezenove":  "19",
		"vinte":     "20",
	}
	anchorFillers = map[string]bool{
		"ne":    true,
		"tipo":  true,
		"ai":    true,
		"entao": true,
		"assim": true,
	}
	anchorStopwords = map[string]bool{
		"a": true, "o": true, "as": true, "os": true,
		"de": true, "da": true, "do": true, "das": true, "dos": true,
		"e": true, "em": true, "na": true, "no": true, "nas": true, "nos": true,
		"para": true, "por": true, "com": true, "que": true, "se": true,
		"ao": true, "aos": true, "ou": true, "eu": true, "ele": true, "ela": true,
		"voce": true, "isso": true, "esse": true, "essa": true, "aqui": true,
		"ali": true, "la": true, "ja": true, "so": true, "mas": true, "mais": true,
	}
	shortCommitments = []string{
		"pode deixar comigo",
		"deixa comigo",
		"pode deixar",
		"estou nessa",
		"to nessa",
		"eu assumo",
		"eu resolvo",
		"vou fazer",
		"eu mando",
		"eu pego",
		"eu faco",
		"combinado",
		"fechado",
		"assumo",
		"comigo",
		"beleza",
		"feito",
		"faco",
	}
)

func normalizeAnchorTokens(text string, dropFillers bool) []string {
	fields := strings.Fields(plainOf(text))
	out := make([]string, 0, len(fields))
	for _, tok := range fields {
		if dropFillers && anchorFillers[tok] {
			continue
		}
		if expanded, ok := anchorContractions[tok]; ok {
			out = append(out, expanded...)
			continue
		}
		if digit, ok := anchorNumbers[tok]; ok {
			out = append(out, digit)
			continue
		}
		out = append(out, tok)
	}
	return out
}

func significantTokens(tokens []string) []string {
	out := make([]string, 0, len(tokens))
	for _, tok := range tokens {
		if anchorStopwords[tok] {
			continue
		}
		if len([]rune(tok)) <= 1 && (tok[0] < '0' || tok[0] > '9') {
			continue
		}
		out = append(out, tok)
	}
	return out
}

func slidingWindowMatch(needle, haystack []string) bool {
	if len(needle) < minWindowSigTokens || len(haystack) == 0 {
		return false
	}
	want := make(map[string]int, len(needle))
	for _, tok := range needle {
		want[tok]++
	}
	needed := int(math.Ceil(minWindowMatchRatio * float64(len(needle))))
	winSize := 2 * len(needle)
	have := make(map[string]int, len(want))
	matched := 0
	left := 0
	for right, tok := range haystack {
		if w := want[tok]; w > 0 {
			if have[tok] < w {
				matched++
			}
			have[tok]++
		}
		if right-left+1 > winSize {
			out := haystack[left]
			left++
			if w := want[out]; w > 0 {
				if have[out] <= w {
					matched--
				}
				have[out]--
			}
		}
		if matched >= needed {
			return true
		}
	}
	return false
}

// said is the speech (plus secondary screen reading) a quote must be anchored in.
type said struct {
	spoken     string
	spokenNorm string
	spokenSig  []string
	screen     string
	screenNorm string
	screenSig  []string
	blocks     []Speech
}

func saidIn(speech []string) said {
	return saidInWithScreen(speech, "", nil)
}

func saidInMaterial(m Material) said {
	speech := make([]string, 0, len(m.Recording.Blocks)+len(m.Blocks))
	for _, b := range m.Recording.Blocks {
		speech = append(speech, b.Text)
	}
	if len(speech) == 0 {
		for _, b := range m.Blocks {
			speech = append(speech, b.Text)
		}
	}
	return saidInWithScreen(speech, m.Tela, m.Blocks)
}

func saidInWithScreen(speech []string, screenText string, blocks []Speech) said {
	joined := strings.Join(speech, " ")
	spokenNormToks := normalizeAnchorTokens(joined, true)
	screenNormToks := normalizeAnchorTokens(screenText, true)
	return said{
		spoken:     " " + plainOf(joined) + " ",
		spokenNorm: " " + strings.Join(spokenNormToks, " ") + " ",
		spokenSig:  significantTokens(spokenNormToks),
		screen:     " " + plainOf(screenText) + " ",
		screenNorm: " " + strings.Join(screenNormToks, " ") + " ",
		screenSig:  significantTokens(screenNormToks),
		blocks:     blocks,
	}
}

var ellipsis = regexp.MustCompile(`\.\.\.|…`)

func (s said) pieces(quote any) []string {
	out := []string{}
	for _, piece := range ellipsis.Split(jsText(quote), -1) {
		if p := plainOf(piece); len([]rune(p)) > 3 {
			out = append(out, p)
		}
	}
	return out
}

func matchInCorpus(piece string, rawCorpus, normCorpus string, sigCorpus []string, minWords int) bool {
	if rawCorpus == "  " && normCorpus == "  " {
		return false
	}
	rawToks := strings.Fields(piece)
	normToks := normalizeAnchorTokens(piece, true)
	if len(rawToks) >= minWords && strings.Contains(rawCorpus, " "+piece+" ") {
		return true
	}
	if len(normToks) >= minWords && strings.Contains(normCorpus, " "+strings.Join(normToks, " ")+" ") {
		return true
	}
	if sig := significantTokens(normToks); len(sig) >= minWindowSigTokens {
		if slidingWindowMatch(sig, sigCorpus) {
			return true
		}
	}
	return false
}

func (s said) someSpoken(quote any) bool {
	for _, piece := range s.pieces(quote) {
		if matchInCorpus(piece, s.spoken, s.spokenNorm, s.spokenSig, 3) {
			return true
		}
	}
	return false
}

func (s said) some(quote any) bool {
	for _, piece := range s.pieces(quote) {
		if matchInCorpus(piece, s.spoken, s.spokenNorm, s.spokenSig, 3) {
			return true
		}
		if matchInCorpus(piece, s.screen, s.screenNorm, s.screenSig, 3) {
			return true
		}
	}
	return false
}

func matchedShortCommitment(quote any) string {
	raw := " " + plainOf(jsText(quote)) + " "
	norm := " " + strings.Join(normalizeAnchorTokens(jsText(quote), true), " ") + " "
	for _, phrase := range shortCommitments {
		if strings.Contains(raw, " "+phrase+" ") || strings.Contains(norm, " "+phrase+" ") {
			return phrase
		}
	}
	return ""
}

func textContainsShortCommitment(text, phrase string) bool {
	raw := " " + plainOf(text) + " "
	if strings.Contains(raw, " "+phrase+" ") {
		return true
	}
	norm := " " + strings.Join(normalizeAnchorTokens(text, true), " ") + " "
	return strings.Contains(norm, " "+phrase+" ")
}

// accepts validates an aceite["citacao"] against spoken speech ONLY (never screen text),
// accepting full spoken quotes or legitimate short 1-2 word commitments ("combinado", "fechado", "eu faço", etc.).
func (s said) accepts(quote any) bool {
	if s.someSpoken(quote) {
		return true
	}
	phrase := matchedShortCommitment(quote)
	if phrase == "" {
		return false
	}
	return strings.Contains(s.spoken, " "+phrase+" ") || strings.Contains(s.spokenNorm, " "+phrase+" ")
}

// acceptsFor validates an aceite["citacao"] and, when speaker blocks are available, verifies that
// short 1-2 word commitments were actually spoken by the owner near the task timestamp (±90s).
func (s said) acceptsFor(quote, who, taskMinute, acceptMinute any) bool {
	if s.someSpoken(quote) {
		return true
	}
	phrase := matchedShortCommitment(quote)
	if phrase == "" {
		return false
	}
	if len(s.blocks) == 0 {
		return strings.Contains(s.spoken, " "+phrase+" ") || strings.Contains(s.spokenNorm, " "+phrase+" ")
	}
	ownerFirst := firstNameOf(who)
	refSec := secsOf(taskMinute)
	if math.IsNaN(refSec) {
		refSec = secsOf(acceptMinute)
	}
	for _, b := range s.blocks {
		if ownerFirst != "" && firstNameOf(b.Who) != ownerFirst {
			continue
		}
		if !math.IsNaN(refSec) && math.Abs(b.At-refSec) > shortAcceptWindowS {
			continue
		}
		if textContainsShortCommitment(b.Text, phrase) {
			return true
		}
	}
	return false
}

func (s said) all(quote any) bool {
	found := s.pieces(quote)
	if len(found) == 0 {
		return false
	}
	for _, piece := range found {
		normPiece := strings.Join(normalizeAnchorTokens(piece, true), " ")
		if strings.Contains(s.spoken, piece) || (normPiece != "" && strings.Contains(s.spokenNorm, " "+normPiece+" ")) {
			continue
		}
		if strings.Contains(s.screen, piece) || (normPiece != "" && strings.Contains(s.screenNorm, " "+normPiece+" ")) {
			continue
		}
		if sig := significantTokens(normalizeAnchorTokens(piece, true)); len(sig) >= minWindowSigTokens {
			if slidingWindowMatch(sig, s.spokenSig) || slidingWindowMatch(sig, s.screenSig) {
				continue
			}
		}
		if s.accepts(piece) {
			continue
		}
		return false
	}
	return true
}

func firstNameOf(name any) string { return strings.Split(plainOf(jsText(name)), " ")[0] }

func copyJSON(in Json) Json {
	out := Json{}
	for k, v := range in {
		out[k] = v
	}
	return out
}

func asMap(value any) Json {
	m, _ := value.(map[string]any)
	return m
}

// enforce: the speech proves the task, "aceita" needs the owner's own words, the base only anchored quotes.
func enforce(task Json, s said) Json {
	if task["manter"] == false {
		return task
	}
	candidates := append([]Json{asMap(task["prova_fala"])}, listOfJSON(task["base"])...)
	var proof Json
	for _, item := range candidates {
		if item != nil && s.some(item["citacao"]) {
			proof = item
			break
		}
	}
	if proof == nil {
		out := copyJSON(task)
		out["manter"], out["motivo"] = false, "sem fala que prove a tarefa ("+orEmpty(task["motivo"])+")"
		return out
	}
	out := copyJSON(task)
	out["prova_fala"] = proof
	if out["situacao"] == "aceita" {
		accepted := asMap(out["aceite"])
		owners := strings.Split(plainOf(jsText(out["dono"])), " ")
		ownerSaid := false
		if accepted != nil {
			first := firstNameOf(accepted["quem"])
			for _, o := range owners {
				if o == first {
					ownerSaid = true
				}
			}
		}
		if accepted == nil || !ownerSaid || !s.acceptsFor(accepted["citacao"], accepted["quem"], proof["minuto"], accepted["minuto"]) {
			out["situacao"], out["situacao_detalhe"] = "pedida", "ninguém disse na gravação que faz"
		}
	}
	base := []any{}
	has := false
	for _, item := range listOfJSON(out["base"]) {
		if s.all(item["citacao"]) {
			base = append(base, item)
			if sameValue(item["minuto"], proof["minuto"]) {
				has = true
			}
		}
	}
	if !has {
		base = append([]any{proof}, base...)
	}
	out["base"] = base[:min(4, len(base))]
	return out
}

func clipQuote(quote any) string {
	text := strings.TrimSpace(jsText(quote))
	r := []rune(text)
	if len(r) <= 110 {
		return text
	}
	cut := string(r[:100])
	if i := strings.LastIndex(cut, " "); i >= 0 {
		cut = cut[:i]
	}
	return strings.TrimRight(cut, ",;:.") + "..."
}

func findCandidates(ctx context.Context, m Material, c Context, ai AtaAI) ([]Json, error) {
	end := math.Max(1, m.End)
	chunks := [][2]float64{}
	for i := 0; i < max(1, int(math.Ceil(m.End/taskStep))); i++ {
		if a := float64(i) * taskStep; a < end {
			chunks = append(chunks, [2]float64{a, a + taskWindow})
		}
	}
	shared := m.Dados + "\n\n" + c.Contexto
	got, err := pool(chunks, 6, func(chunk [2]float64, _ int) ([]Json, error) {
		a, z := chunk[0], chunk[1]
		screen := m.TelaEntre(a-60, z)
		if screen == "" {
			screen = "nada"
		}
		user := "FALAS DO TRECHO (" + mmss(a) + "–" + mmss(z) + "):\n" + m.FalasEntre(a, z) + "\n\nLEITURA DA TELA NO TRECHO:\n" + screen
		answer, err := ai.Text(ctx, "candidates", AtaPrompt("CANDIDATAS"), user, TextOptions{
			Max:          6000,
			JSON:         true,
			SharedPrefix: shared,
			CacheSystem:  true,
		})
		if err != nil {
			return nil, err
		}
		return listOfJSON(JSONIn(answer)["tarefas"]), nil
	})
	if err != nil {
		return nil, err
	}
	out := []Json{}
	for _, list := range got {
		for _, item := range list {
			candidate := Json{"id": fmt.Sprintf("c%d", len(out)+1)}
			for k, v := range item {
				candidate[k] = v
			}
			out = append(out, candidate)
		}
	}
	return out, nil
}

type taskPlan struct {
	tasks, dropped, reverted []Json
}

var ataReviewSchema = &transcribe.JSONSchemaSpec{
	Name: "ata_task_review",
	Schema: map[string]any{
		"type": "object",
		"properties": map[string]any{
			"decisoes": map[string]any{
				"type": "array",
				"items": map[string]any{
					"type": "object",
					"properties": map[string]any{
						"n":       map[string]any{"type": "integer"},
						"decisao": map[string]any{"type": "string", "enum": []string{"fica", "passo_de", "sai"}},
						"de":      map[string]any{"type": "integer"},
						"motivo":  map[string]any{"type": "string"},
						"incerto": map[string]any{"type": "boolean"},
					},
					"required": []string{"n", "decisao", "de", "motivo"},
				},
			},
		},
		"required": []string{"decisoes"},
	},
}

var commitWords = regexp.MustCompile(`(?i)\b(vou|eu fa[cç]o|deixa comigo|eu mando|pode deixar)\b`)

func numberOf(value any) float64 {
	switch v := value.(type) {
	case float64:
		return v
	case string:
		if n, err := strconv.ParseFloat(strings.TrimSpace(v), 64); err == nil {
			return n
		}
	case bool:
		if v {
			return 1
		}
		return 0
	case nil:
		return 0
	}
	return math.NaN()
}

func voteDecisions(votes [][]Json, count int) []Json {
	key := func(d Json) string {
		if d["decisao"] == "passo_de" {
			return "passo_de:" + strconv.FormatFloat(numberOf(d["de"]), 'f', -1, 64)
		}
		return jsText(d["decisao"])
	}
	out := make([]Json, count)
	for i := 0; i < count; i++ {
		order := []string{}
		groups := map[string][]Json{}
		for _, vote := range votes {
			for _, d := range vote {
				if numberOf(d["n"]) == float64(i+1) {
					k := key(d)
					if _, ok := groups[k]; !ok {
						order = append(order, k)
					}
					groups[k] = append(groups[k], d)
					break
				}
			}
		}
		sort.SliceStable(order, func(a, b int) bool { return len(groups[order[a]]) > len(groups[order[b]]) })
		if len(order) > 0 && float64(len(groups[order[0]])) > float64(len(votes))/2 {
			best := copyJSON(groups[order[0]][0])
			best["n"], best["votos"] = float64(i+1), float64(len(groups[order[0]]))
			out[i] = best
		} else {
			out[i] = Json{"n": float64(i + 1), "decisao": "fica", "de": float64(0), "motivo": "sem maioria", "votos": float64(0)}
		}
	}
	return out
}

func idsOf(t Json) []string { return stringsIn(t["candidatas"]) }

func mergeAndReview(ctx context.Context, m Material, c Context, ai AtaAI, cands []Json, s said) (taskPlan, error) {
	byID := map[string]Json{}
	lines := []string{}
	for _, cand := range cands {
		byID[jsText(cand["id"])] = cand
		asked, owner, deadline := jsText(or(cand["pedida_por"], "?")), jsText(or(cand["dono"], "?")), jsText(or(cand["prazo"], "-"))
		lines = append(lines, fmt.Sprintf(`%s · %s · %s · pedida por %s · dono: %s · prazo: %s · %s · "%s" · %s · tela: %s`, jsText(cand["id"]), jsText(cand["minuto"]), jsText(cand["o_que"]), asked, owner, deadline, jsText(cand["situacao"]), jsText(cand["citacao"]), orEmpty(cand["detalhes"]), orEmpty(cand["tela"])))
	}
	answer, err := ai.Text(ctx, "candidates", AtaPrompt("JUNTAR"), "CANDIDATAS:\n"+strings.Join(lines, "\n"), TextOptions{
		Max:          5000,
		JSON:         true,
		SharedPrefix: m.Dados + "\n\n" + c.Contexto,
		CacheSystem:  true,
	})
	if err != nil {
		return taskPlan{}, err
	}
	merged := JSONIn(answer)
	if merged == nil {
		merged = Json{}
	}
	plan := taskPlan{dropped: listOfJSON(merged["descartadas"])}
	for _, r := range listOfJSON(merged["revertidas"]) {
		if oneLine(r["era"]) != "" && oneLine(r["ficou"]) != "" {
			plan.reverted = append(plan.reverted, r)
		}
	}
	tarefas := []Json{}
	for _, t := range listOfJSON(merged["tarefas"]) {
		ok := false
		for _, id := range idsOf(t) {
			if cand := byID[id]; cand != nil && s.some(cand["citacao"]) {
				ok = true
			}
		}
		if ok {
			tarefas = append(tarefas, t)
		} else {
			plan.dropped = append(plan.dropped, Json{"candidatas": t["candidatas"], "motivo": "sem fala: só na tela (" + orEmpty(t["titulo"]) + ")"})
		}
	}
	if len(tarefas) == 0 {
		return plan, nil
	}
	spokenOf := func(t Json) []Json {
		out := []Json{}
		for _, id := range idsOf(t) {
			if cand := byID[id]; cand != nil && s.some(cand["citacao"]) {
				out = append(out, cand)
			}
		}
		return out
	}
	items := []string{}
	for i, t := range tarefas {
		spoken := spokenOf(t)
		around := ""
		if len(spoken) > 0 {
			if first := secsOf(spoken[0]["minuto"]); !math.IsNaN(first) {
				around = short(strings.ReplaceAll(m.FalasEntre(first-10, first+15), "\n", " / "), 400)
			}
		}
		screens := []string{}
		seen := map[string]bool{}
		for _, id := range idsOf(t) {
			if tela := jsText(byID[id]["tela"]); tela != "" && !seen[tela] {
				seen[tela] = true
				screens = append(screens, tela)
			}
		}
		screen := strings.Join(screens, " / ")
		if screen == "" {
			screen = "?"
		}
		quotes := []string{}
		for _, cand := range spoken[:min(4, len(spoken))] {
			quotes = append(quotes, fmt.Sprintf(`%s %s: "%s"`, jsText(cand["minuto"]), jsText(or(cand["pedida_por"], "?")), short(cand["citacao"], 140)))
		}
		items = append(items, fmt.Sprintf("%d. %s\n   tela: %s\n   falas: %s\n   em volta: %s", i+1, jsText(t["titulo"]), screen, strings.Join(quotes, " | "), around))
	}
	review := c.ContextoCurto + "\n\nTAREFAS:\n" + strings.Join(items, "\n")
	count := float64(len(tarefas))
	valid := func(d Json) bool {
		n, de := numberOf(d["n"]), numberOf(d["de"])
		return n >= 1 && n <= count && (d["decisao"] == "fica" || d["decisao"] == "sai" || (d["decisao"] == "passo_de" && de >= 1 && de <= count && de != n))
	}
	zero := 0.0
	reviewSystem := ataReviewPrompt()
	parseReview := func(answer string) ([]Json, map[int]bool) {
		out := []Json{}
		byItem := map[int]string{}
		conflicted := map[int]bool{}
		for _, d := range listOfJSON(JSONIn(answer)["decisoes"]) {
			if !valid(d) {
				continue
			}
			n := int(numberOf(d["n"]))
			sig := jsText(d["decisao"]) + ":" + strconv.FormatFloat(numberOf(d["de"]), 'f', -1, 64)
			if prev, exists := byItem[n]; exists && prev != sig {
				conflicted[n] = true
			}
			byItem[n] = sig
			out = append(out, d)
		}
		return out, conflicted
	}
	votes, err := pool(make([]int, reviewVotes), reviewVotes, func(_ int, _ int) ([]Json, error) {
		answer, err := ai.Text(ctx, "review", reviewSystem, review, TextOptions{
			Max:         3000,
			JSON:        true,
			JSONSchema:  ataReviewSchema,
			Temperature: &zero,
			CacheSystem: true,
		})
		if err != nil {
			if cancelled(ctx, err) {
				return nil, err
			}
			return []Json{}, nil
		}
		parsed, conflicted := parseReview(answer)
		for _, d := range parsed {
			if conflicted[int(numberOf(d["n"]))] {
				d["incerto"] = true
			}
		}
		return parsed, nil
	})
	if err != nil {
		return taskPlan{}, err
	}
	decisions := voteDecisions(votes, len(tarefas))
	ambiguous := []int{}
	for i, d := range decisions {
		missing := numberOf(d["votos"]) == 0
		uncertain := d["incerto"] == true
		if missing || uncertain {
			ambiguous = append(ambiguous, i+1)
		}
	}
	if len(ambiguous) > 0 {
		nums := make([]string, len(ambiguous))
		for k, n := range ambiguous {
			nums[k] = strconv.Itoa(n)
		}
		tieBreakUser := review + "\n\nDESEMPATE OBRIGATÓRIO: reavalie com rigor os itens ambíguos ou ausentes [" + strings.Join(nums, ", ") + "] e devolva a decisão definitiva para eles (com incerto: false)."
		tieAnswer, tieErr := ai.Text(ctx, "review", reviewSystem, tieBreakUser, TextOptions{
			Max:         3000,
			JSON:        true,
			JSONSchema:  ataReviewSchema,
			Temperature: &zero,
			CacheSystem: true,
		})
		if tieErr != nil {
			if cancelled(ctx, tieErr) {
				return taskPlan{}, tieErr
			}
		} else {
			tieParsed, _ := parseReview(tieAnswer)
			ambSet := map[int]bool{}
			for _, n := range ambiguous {
				ambSet[n] = true
			}
			for _, d := range tieParsed {
				n := int(numberOf(d["n"]))
				if ambSet[n] && n >= 1 && n <= len(decisions) {
					resolved := copyJSON(d)
					resolved["n"], resolved["votos"] = float64(n), float64(1)
					decisions[n-1] = resolved
				}
			}
		}
	}
	committedTask := func(index int) bool {
		if index < 0 || index >= len(tarefas) {
			return false
		}
		for _, cand := range spokenOf(tarefas[index]) {
			if commitWords.MatchString(jsText(cand["citacao"])) {
				return true
			}
		}
		return false
	}
	for _, d := range decisions {
		if d["decisao"] == "passo_de" && committedTask(int(numberOf(d["n"]))-1) && !committedTask(int(numberOf(d["de"]))-1) {
			d["decisao"], d["de"], d["motivo"] = "fica", float64(0), "regra: tem aceite próprio ("+orEmpty(d["motivo"])+")"
		}
	}
	byN := map[int]Json{}
	for _, d := range decisions {
		byN[int(numberOf(d["n"]))] = d
	}
	var root func(n int, seen map[int]bool) int
	root = func(n int, seen map[int]bool) int {
		d := byN[n]
		if d == nil || d["decisao"] != "passo_de" || seen[n] {
			return n
		}
		seen[n] = true
		parent := int(numberOf(d["de"]))
		if parent >= 1 && parent <= len(tarefas) && parent != n {
			return root(parent, seen)
		}
		return n
	}
	kept := []Json{}
	for i, t := range tarefas {
		if d := byN[i+1]; d != nil && d["decisao"] == "sai" {
			plan.dropped = append(plan.dropped, Json{"candidatas": t["candidatas"], "motivo": "revisão: " + orEmpty(d["motivo"])})
			continue
		}
		if root(i+1, map[int]bool{}) == i+1 {
			item := copyJSON(t)
			item["_n0"], item["partes"] = i+1, []any{}
			kept = append(kept, item)
		}
	}
	for i, t := range tarefas {
		r := root(i+1, map[int]bool{})
		if r == i+1 || (byN[i+1] != nil && byN[i+1]["decisao"] == "sai") {
			continue
		}
		for _, parent := range kept {
			if parent["_n0"] == r {
				all := []any{}
				for _, id := range append(idsOf(parent), idsOf(t)...) {
					all = append(all, id)
				}
				parent["candidatas"] = all
				parent["momentos"] = append(anyList(parent["momentos"]), anyList(t["momentos"])...)
				parent["partes"] = append(anyList(parent["partes"]), t["titulo"])
			}
		}
	}
	for _, t := range kept {
		cands := []Json{}
		for _, id := range idsOf(t) {
			if cand := byID[id]; cand != nil {
				cands = append(cands, cand)
			}
		}
		t["_cands"] = cands
	}
	plan.tasks = kept
	return plan, nil
}

// LookFn is the photo of the screen at a moment, for the vision model ("" when there is none).
type LookFn func(ctx context.Context, at float64) string

func withoutInternal(t Json) Json {
	out := Json{}
	for k, v := range t {
		if !strings.HasPrefix(k, "_") {
			out[k] = v
		}
	}
	return out
}

func verifyTasks(ctx context.Context, m Material, c Context, ai AtaAI, plan *taskPlan, look LookFn, s said) ([]Json, error) {
	titles := []string{}
	for i, t := range plan.tasks {
		titles = append(titles, fmt.Sprintf("%d. %s", i+1, jsText(t["titulo"])))
	}
	lista := strings.Join(titles, "\n")
	verified, err := pool(plan.tasks, 6, func(t Json, i int) (Json, error) {
		mine, _ := t["_cands"].([]Json)
		raw := append([]any{}, anyList(t["momentos"])...)
		for _, cand := range mine {
			raw = append(raw, cand["minuto"])
			raw = append(raw, anyList(cand["outros_minutos"])...)
		}
		moments := []float64{}
		seen := map[float64]bool{}
		for _, value := range raw {
			if at := secsOf(value); !math.IsNaN(at) && !seen[at] {
				seen[at] = true
				moments = append(moments, at)
			}
		}
		moments = sortedFloats(moments[:min(6, len(moments))])
		var main Json
		if len(mine) > 0 {
			main = mine[0]
		}
		looked := []any{}
		if look != nil {
			found, err := pool(moments[:min(3, len(moments))], 3, func(at float64, _ int) (Json, error) {
				image := look(ctx, at)
				if image == "" {
					return Json{"minuto": mmss(at), "visto": nil}, nil
				}
				prompt := strings.Replace(strings.Replace(strings.Replace(AtaPrompt("VER_TAREFA"), "{{minuto}}", mmss(at), 1), "{{titulo}}", orEmpty(t["titulo"]), 1), "{{citacao}}", short(main["citacao"], 200), 1)
				answer, err := ai.See(ctx, []string{image}, prompt, 1500)
				if err != nil && cancelled(ctx, err) {
					return nil, err
				}
				var seen any
				if err == nil {
					if parsed := JSONIn(answer); parsed != nil {
						seen = parsed
					}
				}
				return Json{"minuto": mmss(at), "visto": seen}, nil
			})
			if err != nil {
				return nil, err
			}
			for _, item := range found {
				looked = append(looked, item)
			}
		}
		windows := [][2]float64{}
		for _, at := range moments {
			windows = append(windows, [2]float64{at - 75, at + 45})
		}
		windows = append(windows, [2]float64{m.End - closingSecond, m.End})
		lineSet := map[string]bool{}
		lines := []string{}
		for _, w := range windows {
			for _, line := range strings.Split(m.FalasEntre(w[0], w[1]), "\n") {
				if line != "" && !lineSet[line] {
					lineSet[line] = true
					lines = append(lines, line)
				}
			}
		}
		sortSpeechLines(lines)
		header := fmt.Sprintf("TAREFA A VERIFICAR: %d. %s", i+1, jsText(t["titulo"]))
		if truthy(t["depende_de"]) {
			header += " (depende de: " + jsText(t["depende_de"]) + ")"
		}
		if parts := stringsIn(t["partes"]); len(parts) > 0 {
			header += "\nESTA TAREFA INCLUI, COMO PASSOS: " + strings.Join(parts, "; ")
		}
		mineJSON, _ := marshalPlain(mine)
		if mine == nil {
			mineJSON = "[]"
		}
		lookedJSON, _ := marshalPlain(looked)
		screen := m.TelaJanelas(moments)
		if screen == "" {
			screen = "nada"
		}
		catalog := m.catalogoCur
		if catalog == "" {
			catalog = "nenhum"
		}
		user := m.Dados + "\n\n" + c.ContextoCurto + "\n\nTODAS AS TAREFAS (número: título):\n" + lista + "\n\n" + header + "\nCANDIDATAS QUE A ORIGINARAM:\n" + mineJSON + "\n\nFALAS EM VOLTA DOS MOMENTOS:\n" + strings.Join(lines, "\n") + "\n\nLEITURA DA TELA NO TRECHO:\n" + screen + "\n\nO QUE SE VIU NA TELA NO SEGUNDO EXATO:\n" + lookedJSON + "\n\nCATÁLOGO DE TELAS DA REUNIÃO (para os prints):\n" + catalog
		answer, err := ai.Text(ctx, "write", AtaPrompt("VERIFICAR"), user, TextOptions{Max: 5000, JSON: true})
		if err != nil {
			return nil, err
		}
		v := JSONIn(answer)
		if v == nil {
			v = Json{"manter": false, "motivo": "sem JSON"}
		}
		v = copyJSON(v)
		momentsAny := make([]any, len(moments))
		for k, at := range moments {
			momentsAny[k] = at
		}
		v["_n"], v["_titulo"], v["_momentos"] = i+1, t["titulo"], momentsAny
		return enforce(v, s), nil
	})
	if err != nil {
		return nil, err
	}
	out := []Json{}
	for _, v := range verified {
		if r := asMap(v["revertida"]); v["manter"] == false && r != nil && oneLine(r["ficou"]) != "" {
			proposed := ""
			if moments := anyList(v["_momentos"]); len(moments) > 0 {
				proposed = mmss(numberOf(moments[0]))
			}
			era := oneLine(r["era"])
			if era == "" {
				era = oneLine(v["_titulo"])
			}
			list := []any{}
			for _, item := range []string{proposed, oneLine(r["minuto"])} {
				if item != "" {
					list = append(list, item)
				}
			}
			plan.reverted = append(plan.reverted, Json{"era": era, "ficou": r["ficou"], "momentos": list})
		}
		if v["manter"] != false && truthy(v["titulo"]) {
			out = append(out, v)
		}
	}
	return out, nil
}

var noOwner = regexp.MustCompile(`(?i)^(|a confirmar|sem responsável|sem dono|ninguém|\?)$`)

func committedTask(task Json) bool {
	return task["situacao"] == "aceita" && !noOwner.MatchString(strings.TrimSpace(oneLine(task["dono"])))
}

func minuteOfTask(task Json) string {
	if accepted := asMap(task["aceite"]); accepted != nil && accepted["minuto"] != nil {
		return oneLine(accepted["minuto"])
	}
	if proof := asMap(task["prova_fala"]); proof != nil && proof["minuto"] != nil {
		return oneLine(proof["minuto"])
	}
	if base := listOfJSON(task["base"]); len(base) > 0 {
		return oneLine(base[0]["minuto"])
	}
	return ""
}

func writeTasks(ctx context.Context, m Material, c Context, ai AtaAI, tasks, open []Json) ([]string, Json, Json, error) {
	listLines := []string{}
	for i, t := range tasks {
		listLines = append(listLines, fmt.Sprintf("%d. %s · %s · %s", i+1, jsText(t["titulo"]), jsText(t["dono"]), jsText(t["prazo"])))
	}
	lista := strings.Join(listLines, "\n")
	minLines := []string{}
	for i, t := range append(append([]Json{}, tasks...), open...) {
		minutes := []string{}
		for _, b := range listOfJSON(t["base"]) {
			minutes = append(minutes, jsText(b["minuto"]))
		}
		minLines = append(minLines, fmt.Sprintf("%d. %s · onde: %s · falas: %s", i+1, jsText(t["titulo"]), short(t["onde"], 160), strings.Join(minutes, ", ")))
	}
	hidden := map[string]bool{"prints": true, "prova_fala": true, "aceite": true, "manter": true, "motivo": true}
	var bodies []string
	var geral, pending Json
	errs := make([]error, 3)
	done := make(chan struct{}, 3)
	go func() {
		defer func() { done <- struct{}{} }()
		bodies, errs[0] = pool(tasks, 6, func(t Json, i int) (string, error) {
			clean := Json{}
			for k, v := range t {
				if !strings.HasPrefix(k, "_") && !hidden[k] {
					clean[k] = v
				}
			}
			base := []any{}
			for _, b := range listOfJSON(t["base"]) {
				if len(base) >= 3 {
					break
				}
				item := copyJSON(b)
				item["citacao"] = clipQuote(b["citacao"])
				base = append(base, item)
			}
			clean["base"] = base
			raw, _ := marshalIndent(clean)
			body, err := ai.Text(ctx, "write", AtaPrompt("ESCREVER_TAREFA"), "GLOSSÁRIO:\n"+c.Glossario+"\n\nTODAS AS TAREFAS:\n"+lista+"\n\nTAREFA "+strconv.Itoa(i+1)+" (verificada):\n"+raw, TextOptions{Max: 3000})
			if err != nil {
				return "", err
			}
			if len([]rune(body)) > maxTaskChars {
				shorter, err := ai.Text(ctx, "write", strings.Replace(AtaPrompt("ENCURTAR"), "{{max}}", strconv.Itoa(maxTaskChars-200), 1), body, TextOptions{Max: 3000})
				if err != nil && cancelled(ctx, err) {
					return "", err
				}
				if err == nil && strings.Contains(shorter, "**Dono:**") && len([]rune(shorter)) < len([]rune(body)) {
					body = shorter
				}
			}
			return body, nil
		})
	}()
	go func() {
		defer func() { done <- struct{}{} }()
		answer, err := ai.Text(ctx, "write", AtaPrompt("ESCREVER_GERAL"), "TAREFAS:\n"+lista, TextOptions{
			Max:          5000,
			JSON:         true,
			SharedPrefix: m.Dados + "\n\n" + c.ContextoGeral,
			CacheSystem:  true,
		})
		geral, errs[1] = JSONIn(answer), err
	}()
	go func() {
		defer func() { done <- struct{}{} }()
		zero := 0.0
		user := c.ContextoCurto + "\n\nTAREFAS JÁ LEVANTADAS:\n" + strings.Join(minLines, "\n")
		answer, err := ai.Text(ctx, "pending", AtaPrompt("PENDENCIAS"), user, TextOptions{
			Max:          4000,
			JSON:         true,
			Temperature:  &zero,
			SharedPrefix: m.SharedContext(),
			CacheSystem:  true,
		})
		if err != nil {
			if cancelled(ctx, err) {
				errs[2] = err
			}
			return
		}
		pending = JSONIn(answer)
	}()
	for i := 0; i < 3; i++ {
		<-done
	}
	for _, err := range errs {
		if err != nil {
			return nil, nil, nil, err
		}
	}
	return bodies, geral, pending, nil
}

var (
	pendingKinds = []string{"divergencias", "cobrancas_de_fora", "vai_ter", "perguntas_abertas"}
	citedMinute  = regexp.MustCompile(`\[▸\s*(\d{1,3}:\d{2})`)
)

func padMinute(s string) string {
	for len(s) < 5 {
		s = "0" + s
	}
	return s
}

func unowned(pending Json, bodies []string, s said) []Json {
	cited := map[string]bool{}
	for _, body := range bodies {
		for _, found := range citedMinute.FindAllStringSubmatch(body, -1) {
			cited[padMinute(found[1])] = true
		}
	}
	items := []Json{}
	if list, ok := pending["sem_dono"].([]any); ok {
		items = itemsOf(list)
	} else {
		for _, kind := range pendingKinds {
			items = append(items, listOfJSON(pending[kind])...)
		}
	}
	kept := []Json{}
	for _, item := range items {
		if n := numberOf(item["igual_a_tarefa"]); n != 0 && !math.IsNaN(n) {
			continue
		}
		if len(kept)+0 >= 5 {
			break
		}
		kept = append(kept, item)
	}
	out := []Json{}
	for _, item := range kept {
		copied := copyJSON(item)
		base := []any{}
		fresh := false
		for _, b := range listOfJSON(item["base"]) {
			if s.all(b["citacao"]) {
				base = append(base, b)
				if !cited[padMinute(jsText(b["minuto"]))] {
					fresh = true
				}
			}
		}
		copied["base"] = base
		if len(base) > 0 && fresh {
			out = append(out, copied)
		}
	}
	return out
}

var (
	headingLines = regexp.MustCompile(`(?m)^#+.*\n`)
	fixWords     = regexp.MustCompile(`(?i)transcri[cç][aã]o escreve`)
	termEdge     = regexp.MustCompile(`[/(]`)
)

func assembleTasks(c Context, tasks []Json, bodies []string, geral Json, semDono, open, reverted []Json) (string, string, []PrintRequest) {
	title := oneLine(coalesce(geral["titulo"], c.Brief["assunto"], ""))
	parts := []string{}
	contexto := []string{}
	if list, ok := geral["contexto"].([]any); ok {
		for _, item := range list {
			if line := oneLine(item); line != "" {
				contexto = append(contexto, line)
			}
		}
	} else if line := oneLine(orEmpty(c.Brief["contexto"])); line != "" {
		contexto = append(contexto, line)
	}
	parts = append(parts, strings.Join(contexto, "\n"), "", "### Lista", "")
	if len(tasks) == 0 {
		parts = append(parts, "Nenhuma tarefa apareceu na reunião.")
	}
	at := func(t Json) string {
		if minute := minuteOfTask(t); minute != "" {
			return " · [▸ " + minute + "]"
		}
		return ""
	}
	for i, t := range tasks {
		owner, deadline := oneLine(t["dono"]), oneLine(t["prazo"])
		if owner == "" {
			owner = "sem responsável"
		}
		if deadline == "" {
			deadline = "sem prazo"
		}
		parts = append(parts, fmt.Sprintf("- [ ] [%s](#t%d) · %s · %s%s", capFirst(oneLine(t["titulo"])), i+1, owner, deadline, at(t)))
	}
	parts = append(parts, "")
	prints := []PrintRequest{}
	for i, t := range tasks {
		body := ""
		if i < len(bodies) {
			body = strings.TrimSpace(headingLines.ReplaceAllString(bodies[i], ""))
		}
		parts = append(parts, fmt.Sprintf(`<a id="t%d"></a>`, i+1), fmt.Sprintf("#### %d. %s", i+1, capFirst(oneLine(t["titulo"]))), "", body, "")
		asked := listOfJSON(t["prints"])
		for k, p := range asked[:min(2, len(asked))] {
			when := secsOf(p["minuto"])
			if math.IsNaN(when) {
				continue
			}
			name := fmt.Sprintf("t%d-%d.jpg", i+1, k+1)
			legend := oneLine(or(p["legenda"], p["marcar"]))
			prints = append(prints, PrintRequest{Name: name, At: when, Marcar: oneLine(p["marcar"]), Legenda: legend})
			parts = append(parts, "{{img:"+name+"}}")
		}
		if len(asked) > 0 {
			parts = append(parts, "")
		}
	}
	if len(semDono) > 0 || len(open) > 0 {
		parts = append(parts, "### Em aberto", "")
		for _, t := range open {
			owner := oneLine(t["dono"]) + ", sem aceite"
			if noOwner.MatchString(strings.TrimSpace(oneLine(t["dono"]))) {
				owner = "sem responsável"
			}
			deadline := oneLine(t["prazo"])
			if deadline == "" {
				deadline = "sem prazo"
			}
			minute := ""
			if m := minuteOfTask(t); m != "" {
				minute = " [▸ " + m + "]"
			}
			parts = append(parts, "- **"+strings.TrimSuffix(capFirst(oneLine(t["titulo"])), ".")+".** "+owner+" · "+deadline+minute)
		}
		for _, s := range semDono {
			quotes := []string{}
			for _, b := range listOfJSON(s["base"]) {
				quotes = append(quotes, `[▸ `+oneLine(b["minuto"])+`] "`+oneLine(b["citacao"])+`"`)
			}
			subject := strings.TrimSuffix(strings.ReplaceAll(oneLine(s["assunto"]), "*", ""), ".")
			parts = append(parts, strings.TrimSpace("- **"+subject+".** "+oneLine(s["texto"])+" "+strings.Join(quotes, " · ")))
		}
		parts = append(parts, "")
	}
	seen := map[string]bool{}
	dropped := []Json{}
	for _, r := range reverted {
		key := plainOf(oneLine(r["era"]))
		if !seen[key] {
			seen[key] = true
			dropped = append(dropped, r)
		}
	}
	if len(dropped) > 0 {
		parts = append(parts, "### Descartado na reunião", "")
		for _, r := range dropped {
			moments := []string{}
			for _, m := range anyList(r["momentos"]) {
				if line := oneLine(m); line != "" && len(moments) < 2 {
					moments = append(moments, "[▸ "+line+"]")
				}
			}
			line := "- " + capFirst(oneLine(r["era"])) + " → " + strings.TrimSuffix(oneLine(r["ficou"]), ".") + "."
			if len(moments) > 0 {
				line += " " + strings.Join(moments, " → ")
			}
			parts = append(parts, line)
		}
		parts = append(parts, "")
	}
	titles := []string{}
	for _, t := range tasks {
		titles = append(titles, jsText(t["titulo"]))
	}
	taskText := " " + plainOf(strings.Join(bodies, " ")+" "+strings.Join(titles, " ")) + " "
	isFix := func(g Json) bool { return fixWords.MatchString(jsText(g["significado"])) }
	used := func(g Json) bool {
		term := plainOf(termEdge.Split(jsText(g["termo"]), 2)[0])
		return len([]rune(term)) > 1 && strings.Contains(taskText, " "+term+" ")
	}
	all := listOfJSON(geral["glossario"])
	fixes := 0
	for _, g := range all {
		if isFix(g) {
			fixes++
		}
	}
	room := max(0, 18-fixes)
	extra := map[int]bool{}
	for i, g := range all {
		if len(extra) >= room {
			break
		}
		if !isFix(g) && used(g) {
			extra[i] = true
		}
	}
	gloss := []string{}
	for i, g := range all {
		if isFix(g) || extra[i] {
			gloss = append(gloss, "- **"+oneLine(g["termo"])+":** "+oneLine(g["significado"]))
		}
	}
	if len(gloss) > 0 {
		parts = append(parts, "### Glossário", "")
		parts = append(parts, gloss...)
		parts = append(parts, "")
	}
	return strings.TrimSpace(strings.Join(parts, "\n")) + "\n", title, prints
}

// BuildTasks is the "Levantamento de tarefas" (buildTasks).
func BuildTasks(ctx context.Context, m Material, c Context, ai AtaAI, look LookFn, progress func(string)) (string, string, []PrintRequest, error) {
	s := saidInMaterial(m)
	progress("Tarefas: achando as candidatas trecho a trecho")
	cands, err := findCandidates(ctx, m, c, ai)
	if err != nil {
		return "", "", nil, err
	}
	progress(fmt.Sprintf("Tarefas: juntando e revisando %d candidatas", len(cands)))
	plan, err := mergeAndReview(ctx, m, c, ai, cands, s)
	if err != nil {
		return "", "", nil, err
	}
	progress(fmt.Sprintf("Tarefas: conferindo %d tarefas com as falas e a tela", len(plan.tasks)))
	verified, err := verifyTasks(ctx, m, c, ai, &plan, look, s)
	if err != nil {
		return "", "", nil, err
	}
	tasks, open := []Json{}, []Json{}
	closedItems := ExtractClosedItems(c.Timeline)
	isClosedTask := func(task Json) bool {
		if len(closedItems) == 0 {
			return false
		}
		summary := strings.TrimSpace(oneLine(task["titulo"]) + " " + oneLine(task["o_que"]) + " " + oneLine(task["minuto"]))
		kept, _ := FilterClosedFromPending([]string{summary}, closedItems)
		return len(kept) == 0
	}
	for _, task := range verified {
		if isClosedTask(task) {
			continue
		}
		if committedTask(task) {
			tasks = append(tasks, task)
		} else {
			open = append(open, task)
		}
	}
	progress(fmt.Sprintf("Tarefas: escrevendo %d tarefas e o que ficou em aberto", len(tasks)))
	bodies, geral, pending, err := writeTasks(ctx, m, c, ai, tasks, open)
	if err != nil {
		return "", "", nil, err
	}
	semDono := unowned(pending, bodies, s)
	if len(closedItems) > 0 && len(semDono) > 0 {
		filtered := make([]Json, 0, len(semDono))
		for _, p := range semDono {
			line := strings.TrimSpace(oneLine(coalesce(p["o_que"], p["titulo"], p["pendencia"])) + " " + oneLine(p["minuto"]))
			if kept, _ := FilterClosedFromPending([]string{line}, closedItems); len(kept) > 0 {
				filtered = append(filtered, p)
			}
		}
		semDono = filtered
	}
	markdown, title, prints := assembleTasks(c, tasks, bodies, geral, semDono, open, plan.reverted)
	markdown = VerifyAtaCitations(markdown, m.Recording)
	return markdown, title, prints, nil
}

// coalesce is JavaScript's `a ?? b ?? c`: the first value that is not null.
func coalesce(values ...any) any {
	for _, value := range values {
		if value != nil {
			return value
		}
	}
	return nil
}
