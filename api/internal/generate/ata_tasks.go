package generate

import (
	"context"
	"fmt"
	"math"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

// The "Levantamento de tarefas" of the Ata (src/lib/generation/tasks.ts): candidates by piece of the meeting, merged and reviewed by 5
// votes, verified against the speech, written one by one; what nobody owns and what was dropped in the meeting go apart.

const (
	taskWindow    = 420.0
	taskStep      = 360.0
	maxTaskChars  = 1300
	reviewVotes   = 5
	closingSecond = 100.0
)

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

// said is the speech a quote must have been said in.
type said struct{ spoken string }

func saidIn(speech []string) said { return said{" " + plainOf(strings.Join(speech, " ")) + " "} }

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

func (s said) some(quote any) bool {
	for _, piece := range s.pieces(quote) {
		if len(strings.Split(piece, " ")) >= 3 && strings.Contains(s.spoken, " "+piece+" ") {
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
		if !strings.Contains(s.spoken, piece) {
			return false
		}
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

// enforce: the speech proves the task, "aceita" needs the owner's own words, the base only literal quotes.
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
		if accepted == nil || !s.some(accepted["citacao"]) || !ownerSaid {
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
	got, err := pool(chunks, 6, func(chunk [2]float64, _ int) ([]Json, error) {
		a, z := chunk[0], chunk[1]
		screen := m.TelaEntre(a-60, z)
		if screen == "" {
			screen = "nada"
		}
		user := m.Dados + "\n\n" + c.Contexto + "\n\nFALAS DO TRECHO (" + mmss(a) + "–" + mmss(z) + "):\n" + m.FalasEntre(a, z) + "\n\nLEITURA DA TELA NO TRECHO:\n" + screen
		answer, err := ai.Text(ctx, "candidates", AtaPrompt("CANDIDATAS"), user, TextOptions{Max: 6000, JSON: true})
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
	answer, err := ai.Text(ctx, "candidates", AtaPrompt("JUNTAR"), m.Dados+"\n\n"+c.Contexto+"\n\nCANDIDATAS:\n"+strings.Join(lines, "\n"), TextOptions{Max: 5000, JSON: true})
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
	votes, err := pool(make([]int, reviewVotes), reviewVotes, func(_ int, _ int) ([]Json, error) {
		answer, err := ai.Text(ctx, "review", AtaPrompt("REVISAR"), review, TextOptions{Max: 3000, JSON: true, Temperature: &zero})
		if err != nil {
			if cancelled(ctx, err) {
				return nil, err
			}
			return []Json{}, nil
		}
		out := []Json{}
		for _, d := range listOfJSON(JSONIn(answer)["decisoes"]) {
			if valid(d) {
				out = append(out, d)
			}
		}
		return out, nil
	})
	if err != nil {
		return taskPlan{}, err
	}
	decisions := voteDecisions(votes, len(tarefas))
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
		sort.Strings(lines)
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
		answer, err := ai.Text(ctx, "write", AtaPrompt("ESCREVER_GERAL"), m.Dados+"\n\n"+c.ContextoGeral+"\n\nTAREFAS:\n"+lista, TextOptions{Max: 5000, JSON: true})
		geral, errs[1] = JSONIn(answer), err
	}()
	go func() {
		defer func() { done <- struct{}{} }()
		zero := 0.0
		answer, err := ai.Text(ctx, "pending", AtaPrompt("PENDENCIAS"), m.Dados+"\n\n"+c.ContextoCurto+"\n\nTAREFAS JÁ LEVANTADAS:\n"+strings.Join(minLines, "\n")+"\n\nFALAS:\n"+m.Falas, TextOptions{Max: 4000, JSON: true, Temperature: &zero})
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
	citedMinute  = regexp.MustCompile(`\[▸\s*(\d{1,2}:\d{2})`)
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
	speech := []string{}
	for _, b := range m.Recording.Blocks {
		speech = append(speech, b.Text)
	}
	s := saidIn(speech)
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
	for _, task := range verified {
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
	markdown, title, prints := assembleTasks(c, tasks, bodies, geral, unowned(pending, bodies, s), open, plan.reverted)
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
