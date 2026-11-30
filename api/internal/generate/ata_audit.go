package generate

import (
	"fmt"
	"math"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"github.com/regyeduardo/study-helper/api/internal/transcribe"
)

// Spec 010 US2 (FR-024, FR-025, FR-027, FR-028): deterministic zero-AI factual quality engines for Ata.

// MeetingTrigger is a candidate operational moment detected directly from transcript speech.
type MeetingTrigger struct {
	Second  int
	Minute  string
	Kind    string // compromisso | reversao | bug | alerta | pedido | pendencia_anterior
	Speaker string
	Excerpt string
}

// ClosedItem represents an item explicitly decided/discarded/refused/validated during the meeting.
type ClosedItem struct {
	Summary string
	Reason  string // descartado | revertido | pedido_recusado | validacao_ok | vale_no_fim_false
	Minute  string
}

// MeetingWindow is a chronological slice of transcript blocks for map-reduce extraction on long meetings.
type MeetingWindow struct {
	Index    int
	StartSec float64
	EndSec   float64
	Blocks   []transcribe.Block
}

var (
	triggerPatterns = []struct {
		kind string
		re   *regexp.Regexp
	}{
		{"compromisso", regexp.MustCompile(`(?i)\b(vou\s+\w+|a gente vai|eu fa[cç]o|eu mando|eu pego|eu vejo|deixa comigo|pode deixar|tem que\s+\w+|precisa\s+\w+|combinado|fechado|vou come[cç]ar|confirmar com|recadastrar)\b`)},
		{"reversao", regexp.MustCompile(`(?i)\b(esquece|n[aã]o precisa|melhor n[aã]o|n[aã]o vou conseguir|deixa pra l[aá]|j[aá] est[aá] feito|j[aá] subiu|j[aá] corrigi|bateu|t[aá] certo|autorizado|n[aã]o faz sentido agora)\b`)},
		{"bug", regexp.MustCompile(`(?i)\b(erro|bug|estranho|zerad[oa]|n[aã]o aparece|n[aã]o atualiza|recusa|quebrou|n[aã]o salva|n[aã]o carrega|duplicad[oa]|s[oó] apareceu depois)\b`)},
		{"alerta", regexp.MustCompile(`(?i)\b(n[aã]o muda|me avisa antes|avisar antes|cuidado com|sen[aã]o fica|n[aã]o pode apagar|ficou top|adorei|elogio)\b`)},
		{"pedido", regexp.MustCompile(`(?i)\b(sugest[aã]o|queria que|seria bom|podia ter|faltou|daria pra|tem como)\b`)},
		{"pendencia_anterior", regexp.MustCompile(`(?i)\b(na [uú]ltima reuni[aã]o|reuni[aã]o passada|ficou pendente|da outra vez|j[aá] t[ií]nhamos falado)\b`)},
	}
	belezaRe      = regexp.MustCompile(`(?i)\b(beleza|fechado|combinado|show|perfeito|ok|t[aá] bom)\b`)
	citationTagRe = regexp.MustCompile(`\[(?:▸\s*)?(\d{1,3}):(\d{2})\]`)
	sectionHeadRe = regexp.MustCompile(`^#{1,4}\s+(.+)$`)
)

func formatClockMMSS(sec int) string {
	if sec < 0 {
		sec = 0
	}
	return fmt.Sprintf("%02d:%02d", sec/60, sec%60)
}

// ScanMeetingTriggers scans 100% of transcript blocks deterministically for commitments,
// reversals, bugs, alerts, loose requests, and prior-meeting pendencies (cost = 0).
func ScanMeetingTriggers(blocks []transcribe.Block, speakers map[string]string) []MeetingTrigger {
	out := []MeetingTrigger{}
	prevHadRequest := false
	for _, blk := range blocks {
		text := strings.TrimSpace(blk.Text)
		if text == "" {
			prevHadRequest = false
			continue
		}
		sec := int(math.Floor(blk.Start))
		spk := speakers[blk.Speaker]
		if spk == "" {
			spk = blk.Speaker
		}
		matchedKind := ""
		for _, p := range triggerPatterns {
			if p.re.MatchString(text) {
				matchedKind = p.kind
				break
			}
		}
		if matchedKind == "" && prevHadRequest && belezaRe.MatchString(text) {
			matchedKind = "compromisso"
		}
		if matchedKind != "" {
			excerpt := text
			if r := []rune(excerpt); len(r) > 160 {
				excerpt = strings.TrimSpace(string(r[:160])) + "…"
			}
			out = append(out, MeetingTrigger{
				Second:  sec,
				Minute:  formatClockMMSS(sec),
				Kind:    matchedKind,
				Speaker: spk,
				Excerpt: excerpt,
			})
		}
		prevHadRequest = strings.Contains(text, "?") || matchedKind == "pedido" || matchedKind == "compromisso"
	}
	return out
}

// FormatTriggerIndex builds a compact chronological index of trigger moments for ESTADO_FINAL.
func FormatTriggerIndex(triggers []MeetingTrigger) string {
	if len(triggers) == 0 {
		return ""
	}
	limit := min(len(triggers), 120)
	var b strings.Builder
	b.WriteString("ÍNDICE DE GATILHOS DETECTADOS NA TRANSCRIÇÃO (confira todos antes de encerrar; cada um deve virar tarefa/bug/decisão, descartado ou pedido sem decisão):\n")
	for _, t := range triggers[:limit] {
		if t.Speaker != "" {
			fmt.Fprintf(&b, "- [%s] (%s) %s: %s\n", t.Minute, t.Kind, t.Speaker, t.Excerpt)
		} else {
			fmt.Fprintf(&b, "- [%s] (%s) %s\n", t.Minute, t.Kind, t.Excerpt)
		}
	}
	return b.String()
}

// AtaWordBudget scales target word count dynamically by meeting duration (FR-024)
// so dense 60-90 min meetings are never strangled by a rigid 450-word cap.
func AtaWordBudget(durationSec float64) int {
	mins := durationSec / 60.0
	switch {
	case mins <= 20:
		return 500
	case mins <= 50:
		return 850
	case mins <= 95:
		return 1400
	default:
		return 1800
	}
}

// SliceMeetingWindows slices blocks into overlapping chronological windows (e.g. 18 min with 2 min overlap).
func SliceMeetingWindows(blocks []transcribe.Block, windowSec, overlapSec float64) []MeetingWindow {
	if len(blocks) == 0 || windowSec <= 0 {
		return nil
	}
	if overlapSec < 0 || overlapSec >= windowSec {
		overlapSec = 0
	}
	step := windowSec - overlapSec
	first := blocks[0].Start
	last := blocks[len(blocks)-1].End
	if last < first {
		last = blocks[len(blocks)-1].Start
	}
	var out []MeetingWindow
	idx := 0
	for start := first; start <= last || idx == 0; start += step {
		end := start + windowSec
		var slice []transcribe.Block
		for _, blk := range blocks {
			if blk.End >= start && blk.Start <= end {
				slice = append(slice, blk)
			}
		}
		if len(slice) > 0 {
			out = append(out, MeetingWindow{
				Index:    idx,
				StartSec: start,
				EndSec:   end,
				Blocks:   slice,
			})
			idx++
		}
		if end >= last {
			break
		}
	}
	return out
}

func tokenSet(text string) map[string]bool {
	toks := significantTokens(normalizeAnchorTokens(text, true))
	set := make(map[string]bool, len(toks))
	for _, tok := range toks {
		if len([]rune(tok)) >= 3 || (len(tok) > 0 && tok[0] >= '0' && tok[0] <= '9') {
			set[tok] = true
		}
	}
	return set
}

func overlapRatio(a, b map[string]bool) (common int, ratio float64) {
	if len(a) == 0 || len(b) == 0 {
		return 0, 0
	}
	small, large := a, b
	if len(small) > len(large) {
		small, large = large, small
	}
	for k := range small {
		if large[k] {
			common++
		}
	}
	return common, float64(common) / float64(len(small))
}

// ExtractClosedItems collects every discarded, reversed, refused, or already-validated item from ESTADO_FINAL.
func ExtractClosedItems(timeline Json) []ClosedItem {
	if timeline == nil {
		return nil
	}
	var closed []ClosedItem
	for _, item := range listOfJSON(timeline["encerrados_e_descartados"]) {
		summary := oneLine(coalesce(item["o_que"], item["assunto"], item["resumo"]))
		if summary != "" {
			closed = append(closed, ClosedItem{
				Summary: summary,
				Reason:  oneLine(coalesce(item["motivo"], "descartado")),
				Minute:  oneLine(coalesce(item["minuto"], item["minuto_encerramento"])),
			})
		}
	}
	for _, subj := range listOfJSON(timeline["assuntos"]) {
		for _, drop := range anyList(subj["descartado"]) {
			if txt := oneLine(jsText(drop)); txt != "" {
				closed = append(closed, ClosedItem{
					Summary: txt,
					Reason:  "descartado",
				})
			}
		}
	}
	for _, c := range listOfJSON(timeline["compromissos"]) {
		if c["vale_no_fim"] == false {
			closed = append(closed, ClosedItem{
				Summary: oneLine(c["o_que"]),
				Reason:  "vale_no_fim_false",
				Minute:  oneLine(c["minuto"]),
			})
		}
	}
	for _, p := range listOfJSON(timeline["pedidos_sem_aceite"]) {
		if txt := oneLine(p["o_que"]); txt != "" {
			closed = append(closed, ClosedItem{
				Summary: txt,
				Reason:  "pedido_recusado",
				Minute:  oneLine(p["minuto"]),
			})
		}
	}
	return closed
}

// FilterClosedFromPending deterministically blocks discarded/refused/validated items from leaking into pending tasks (FR-025).
func FilterClosedFromPending(candidates []string, closed []ClosedItem) (kept []string, blocked []string) {
	if len(closed) == 0 {
		return append([]string(nil), candidates...), nil
	}
	type closedMeta struct {
		item   ClosedItem
		tokens map[string]bool
		sec    int
		hasSec bool
	}
	metas := make([]closedMeta, 0, len(closed))
	for _, cl := range closed {
		toks := tokenSet(cl.Summary)
		if len(toks) == 0 {
			continue
		}
		sec, ok := ParseTimestampSeconds(cl.Minute)
		metas = append(metas, closedMeta{item: cl, tokens: toks, sec: sec, hasSec: ok})
	}
	for _, cand := range candidates {
		cToks := tokenSet(cand)
		cSec, cHasSec := ParseTimestampSeconds(cand)
		isBlocked := false
		for _, cm := range metas {
			common, ratio := overlapRatio(cToks, cm.tokens)
			sameWindow := cHasSec && cm.hasSec && absInt(cSec-cm.sec) <= 90
			if (ratio >= 0.60 && common >= 2) || (sameWindow && ratio >= 0.40 && common >= 2) {
				isBlocked = true
				break
			}
		}
		if isBlocked {
			blocked = append(blocked, cand)
		} else {
			kept = append(kept, cand)
		}
	}
	return kept, blocked
}

func absInt(v int) int {
	if v < 0 {
		return -v
	}
	return v
}

// FilterClosedBulletsInMarkdown strips bullets matching closed/discarded items from pending-action sections
// while preserving them untouched inside "Descartado" / "Resolvido" / "Decisões" sections.
func FilterClosedBulletsInMarkdown(markdown string, closed []ClosedItem) string {
	if len(closed) == 0 || strings.TrimSpace(markdown) == "" {
		return markdown
	}
	lines := strings.Split(markdown, "\n")
	out := make([]string, 0, len(lines))
	inPendingSection := false
	for _, line := range lines {
		if m := sectionHeadRe.FindStringSubmatch(strings.TrimSpace(line)); m != nil {
			headPlain := plainOf(m[1])
			isDiscardedSec := strings.Contains(headPlain, "descart") || strings.Contains(headPlain, "resolvid") || strings.Contains(headPlain, "recusad") || strings.Contains(headPlain, "sem decis")
			isPendingSec := strings.Contains(headPlain, "proximos passos") || strings.Contains(headPlain, "tarefas") || strings.Contains(headPlain, "pendencias") || strings.Contains(headPlain, "acoes") || strings.Contains(headPlain, "action items") || strings.Contains(headPlain, "em aberto")
			inPendingSection = isPendingSec && !isDiscardedSec
			out = append(out, line)
			continue
		}
		trimmed := strings.TrimSpace(line)
		if inPendingSection && (strings.HasPrefix(trimmed, "- ") || strings.HasPrefix(trimmed, "* ")) {
			kept, _ := FilterClosedFromPending([]string{trimmed}, closed)
			if len(kept) == 0 {
				continue
			}
		}
		out = append(out, line)
	}
	return strings.Join(out, "\n")
}

// VerifyAtaCitations validates every [mm:ss] / [▸ mm:ss] citation in the Ata against rec.Blocks
// within ±45 s; when a timestamp is misaligned, re-anchors it deterministically to the real block (FR-028, cost = 0).
func VerifyAtaCitations(markdown string, rec transcribe.Recording) string {
	if strings.TrimSpace(markdown) == "" || len(rec.Blocks) == 0 {
		return markdown
	}
	type blockEntry struct {
		sec    int
		tokens map[string]bool
	}
	entries := make([]blockEntry, 0, len(rec.Blocks))
	for _, blk := range rec.Blocks {
		entries = append(entries, blockEntry{
			sec:    int(math.Floor(blk.Start)),
			tokens: tokenSet(blk.Text),
		})
	}
	windowTokens := func(centerSec int) map[string]bool {
		merged := map[string]bool{}
		for _, e := range entries {
			if absInt(e.sec-centerSec) <= 45 {
				for k := range e.tokens {
					merged[k] = true
				}
			}
		}
		return merged
	}
	bestBlockFor := func(lineToks map[string]bool) (bestSec int, bestCommon int, bestRatio float64) {
		bestSec = -1
		for i := range entries {
			// Score a local ±20s cluster around entry i
			cluster := map[string]bool{}
			for j := max(0, i-1); j <= min(len(entries)-1, i+1); j++ {
				if absInt(entries[j].sec-entries[i].sec) <= 30 {
					for k := range entries[j].tokens {
						cluster[k] = true
					}
				}
			}
			common, ratio := overlapRatio(lineToks, cluster)
			if common > bestCommon || (common == bestCommon && ratio > bestRatio) {
				bestCommon = common
				bestRatio = ratio
				bestSec = entries[i].sec
			}
		}
		return
	}

	lines := strings.Split(markdown, "\n")
	for i, line := range lines {
		matches := citationTagRe.FindAllStringSubmatchIndex(line, -1)
		if len(matches) == 0 {
			continue
		}
		lineWithoutTags := citationTagRe.ReplaceAllString(line, " ")
		lineToks := tokenSet(lineWithoutTags)
		if len(lineToks) < 2 {
			continue
		}
		updated := line
		// Process matches right-to-left to preserve indices
		for k := len(matches) - 1; k >= 0; k-- {
			m := matches[k]
			fullTag := line[m[0]:m[1]]
			minStr := line[m[2]:m[3]]
			secStr := line[m[4]:m[5]]
			mm, err1 := strconv.Atoi(minStr)
			ss, err2 := strconv.Atoi(secStr)
			if err1 != nil || err2 != nil || ss >= 60 {
				continue
			}
			citedSec := mm*60 + ss
			winToks := windowTokens(citedSec)
			winCommon, winRatio := overlapRatio(lineToks, winToks)
			if winCommon >= 2 || winRatio >= 0.35 {
				continue // Citation aligns with transcript window
			}
			bestSec, bestCommon, bestRatio := bestBlockFor(lineToks)
			if bestSec >= 0 && bestCommon >= 2 && (bestCommon > winCommon+1 || bestRatio >= winRatio+0.25) && absInt(bestSec-citedSec) > 45 {
				hasPlay := strings.Contains(fullTag, "▸")
				newClock := formatClockMMSS(bestSec)
				newTag := "[" + newClock + "]"
				if hasPlay {
					newTag = "[▸ " + newClock + "]"
				}
				updated = updated[:m[0]] + newTag + updated[m[1]:]
			}
		}
		lines[i] = updated
	}
	return strings.Join(lines, "\n")
}

// AuditCoverage checks whether every valid commitment, open bug, and critical restriction
// from ESTADO_FINAL is reflected in the drafted Ata markdown (FR-024, cost = 0).
func AuditCoverage(timeline Json, markdown string) []string {
	if timeline == nil {
		return nil
	}
	docTokens := tokenSet(markdown)
	var missing []string
	checkItem := func(label, minute string) {
		label = strings.TrimSpace(label)
		if label == "" {
			return
		}
		if minute != "" && strings.Contains(markdown, minute) {
			return
		}
		itemToks := tokenSet(label)
		if len(itemToks) == 0 {
			return
		}
		common, ratio := overlapRatio(itemToks, docTokens)
		if ratio >= 0.50 || common >= 4 {
			return
		}
		entry := label
		if minute != "" {
			entry += " [" + minute + "]"
		}
		missing = append(missing, entry)
	}

	for _, c := range listOfJSON(timeline["compromissos"]) {
		if c["vale_no_fim"] == false {
			continue
		}
		who := oneLine(c["quem"])
		what := oneLine(c["o_que"])
		min := oneLine(c["minuto"])
		if what != "" {
			if who != "" {
				checkItem(who+": "+what, min)
			} else {
				checkItem(what, min)
			}
		}
	}
	for _, r := range anyList(timeline["restricoes_e_alertas"]) {
		checkItem(oneLine(jsText(r)), "")
	}
	sort.Strings(missing)
	return missing
}
