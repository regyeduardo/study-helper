package generate

import (
	"context"
	"fmt"
	"sort"
	"strings"
)

// ChatMessage represents a single turn in Tutor or Map mental chat (spec 008 FR-011, spec 010 FR-030).
type ChatMessage struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

const (
	chatFullContextRunes = 100000
	chatBudgetRunes      = 100000
)

const deepTutorSystem = `Você é um analista e tutor de alta profundidade em português brasileiro.
Antes de responder, examine EXAUSTIVAMENTE todo o contexto fornecido (nota atual, nota mãe, transcrição completa, leituras de tela, marcações, notas filhas e destaques).

Regras obrigatórias de qualidade:
1. Precisão factual e completude: traga números exatos, nomes de portais, ambientes, empresas, telas, decisões vigentes vs. itens descartados/revertidos e conexões entre trechos distantes do material.
2. Citações verificáveis: sempre que houver transcrição com minutos no contexto, cite os momentos exatos no formato [▸ mm:ss] (ex.: [▸ 82:15]).
3. Separação cristalina (quando houver nuances ou lacunas):
   - **Comprovado no material**: fatos, falas, telas e números literais com [▸ mm:ss].
   - **Não respondido ou ambíguo no material**: aponte explicitamente se algo perguntado não foi fechado, ficou sem dono ou teve contradição.
   - **Análise e conexões**: interpretações, causas prováveis ou recomendações práticas (sempre rotuladas como análise, nunca como fato dito na fonte).
4. Nunca dê respostas rasas de 2 linhas quando o material contém detalhes operacionais, contradições ou desdobramentos relevantes.`

const deepMapChatSystem = `Você é um analista e tutor de alta profundidade ajudando a explorar, questionar e expandir um mapa mental em português brasileiro.
Examine integralmente o mapa mental, a nota de origem, a nota mãe (incluindo transcrição, leituras de tela e marcações quando presentes) e os destaques.
- Cite momentos exatos [▸ mm:ss] sempre que houver transcrição no contexto.
- Traga números, termos técnicos, decisões vigentes vs. descartes e aponte claramente o que está comprovado no material vs. o que é análise ou expansão didática.`

// SelectRelevantContext preserves 100% of fullContext up to budgetRunes; above that,
// replaces blind head-truncation with hybrid retention: 15% head + 20% tail + top-K
// chronologically ordered lexical windows (±3 lines) matching the user's query (FR-030, cost = 0).
func SelectRelevantContext(fullContext, query string, budgetRunes int) string {
	trimmed := strings.TrimSpace(fullContext)
	if trimmed == "" {
		return ""
	}
	if budgetRunes <= 0 {
		budgetRunes = chatBudgetRunes
	}
	runes := []rune(trimmed)
	if len(runes) <= budgetRunes {
		return trimmed
	}

	lines := strings.Split(trimmed, "\n")
	if len(lines) <= 12 {
		headLen := (budgetRunes * 45) / 100
		tailLen := budgetRunes - headLen
		return string(runes[:headLen]) + "\n\n[… trecho intermediário omitido por limite de janela …]\n\n" + string(runes[len(runes)-tailLen:])
	}

	headBudget := (budgetRunes * 15) / 100
	tailBudget := (budgetRunes * 20) / 100
	midBudget := budgetRunes - headBudget - tailBudget

	// 1. Keep head (15%)
	headEnd := 0
	usedHead := 0
	for headEnd < len(lines) && usedHead < headBudget {
		usedHead += len([]rune(lines[headEnd])) + 1
		headEnd++
	}
	// 2. Keep tail (20%)
	tailStart := len(lines)
	usedTail := 0
	for tailStart > headEnd && usedTail < tailBudget {
		tailStart--
		usedTail += len([]rune(lines[tailStart])) + 1
	}

	// 3. Score middle lines against query tokens (+ numeric/acronym boost)
	qToks := tokenSet(query)
	type scoredLine struct {
		idx   int
		score float64
	}
	var scored []scoredLine
	for i := headEnd; i < tailStart; i++ {
		if len(qToks) == 0 {
			break
		}
		lToks := tokenSet(lines[i])
		if len(lToks) == 0 {
			continue
		}
		common, ratio := overlapRatio(qToks, lToks)
		if common == 0 {
			continue
		}
		score := float64(common)*2.0 + ratio*3.0
		// Boost matches on numbers/currency/acronyms (e.g., 6300, 2027, dre, f&i)
		for tok := range qToks {
			if lToks[tok] && len(tok) > 0 && tok[0] >= '0' && tok[0] <= '9' {
				score += 2.5
			}
		}
		scored = append(scored, scoredLine{idx: i, score: score})
	}
	sort.SliceStable(scored, func(i, j int) bool {
		if scored[i].score != scored[j].score {
			return scored[i].score > scored[j].score
		}
		return scored[i].idx < scored[j].idx
	})

	// Pick ±3 line windows around top-K matches up to midBudget
	selectedMid := map[int]bool{}
	usedMid := 0
	for _, s := range scored {
		if usedMid >= midBudget {
			break
		}
		lo := max(headEnd, s.idx-3)
		hi := min(tailStart-1, s.idx+3)
		for j := lo; j <= hi; j++ {
			if selectedMid[j] {
				continue
			}
			lineLen := len([]rune(lines[j])) + 1
			if usedMid+lineLen > midBudget {
				break
			}
			selectedMid[j] = true
			usedMid += lineLen
		}
	}

	// Fallback if query had no lexical overlap: sample evenly across middle
	if len(selectedMid) == 0 && tailStart > headEnd {
		span := tailStart - headEnd
		step := max(1, span/40)
		for j := headEnd; j < tailStart && usedMid < midBudget; j += step {
			lineLen := len([]rune(lines[j])) + 1
			if usedMid+lineLen > midBudget {
				break
			}
			selectedMid[j] = true
			usedMid += lineLen
		}
	}

	var out strings.Builder
	out.WriteString(strings.Join(lines[:headEnd], "\n"))
	if len(selectedMid) > 0 {
		indices := make([]int, 0, len(selectedMid))
		for idx := range selectedMid {
			indices = append(indices, idx)
		}
		sort.Ints(indices)
		prev := headEnd - 1
		for _, idx := range indices {
			if idx > prev+1 {
				out.WriteString("\n\n[… trecho relevante recuperado …]\n")
			} else {
				out.WriteString("\n")
			}
			out.WriteString(lines[idx])
			prev = idx
		}
	}
	if tailStart < len(lines) {
		out.WriteString("\n\n[… fechamento do material …]\n")
		out.WriteString(strings.Join(lines[tailStart:], "\n"))
	}
	return out.String()
}

func recentChatQuery(messages []ChatMessage) string {
	var parts []string
	for i := len(messages) - 1; i >= 0 && len(parts) < 2; i-- {
		if !strings.EqualFold(messages[i].Role, "assistant") {
			if txt := strings.TrimSpace(messages[i].Content); txt != "" {
				parts = append(parts, txt)
			}
		}
	}
	return strings.Join(parts, " ")
}

func formatChatTurns(messages []ChatMessage) string {
	var b strings.Builder
	b.WriteString("Conversa:\n")
	for _, m := range messages {
		role := "Pessoa"
		if strings.EqualFold(m.Role, "assistant") {
			role = "Assistente"
		}
		fmt.Fprintf(&b, "%s: %s\n", role, strings.TrimSpace(m.Content))
	}
	return b.String()
}

// TutorReply answers a question grounded deeply in the note family's full context with prompt caching (FR-011, FR-030).
func TutorReply(ctx context.Context, ask Chat, noteTitle, noteBody string, messages []ChatMessage) (string, error) {
	query := recentChatQuery(messages)
	selected := SelectRelevantContext(noteBody, query, chatFullContextRunes)
	prefix := ""
	if selected != "" {
		prefix = fmt.Sprintf("Contexto completo (%s):\n%s", strings.TrimSpace(noteTitle), selected)
	}
	callCtx := WithCallProfile(ctx, CallProfile{
		Stage:        "tutor_reply",
		SharedPrefix: prefix,
		CacheSystem:  true,
	})
	user := formatChatTurns(messages)
	if prefix != "" {
		user = prefix + "\n\n---\n\n" + user
	}
	return ask(callCtx, user, deepTutorSystem, 0)
}

// MapChatReply answers a question grounded deeply in a mind map and its parent note family with prompt caching (FR-011, FR-030).
func MapChatReply(ctx context.Context, ask Chat, noteTitle, noteBody, mapSource string, messages []ChatMessage) (string, error) {
	query := recentChatQuery(messages)
	var combined strings.Builder
	if ms := strings.TrimSpace(mapSource); ms != "" {
		combined.WriteString("## Mapa mental atual\n")
		combined.WriteString(ms)
		combined.WriteString("\n\n")
	}
	if nb := strings.TrimSpace(noteBody); nb != "" {
		combined.WriteString("## Contexto da nota e família\n")
		combined.WriteString(SelectRelevantContext(nb, query, chatFullContextRunes))
	}
	prefix := ""
	if c := strings.TrimSpace(combined.String()); c != "" {
		prefix = fmt.Sprintf("Contexto (%s):\n%s", strings.TrimSpace(noteTitle), c)
	}
	callCtx := WithCallProfile(ctx, CallProfile{
		Stage:        "map_chat_reply",
		SharedPrefix: prefix,
		CacheSystem:  true,
	})
	user := formatChatTurns(messages)
	if prefix != "" {
		user = prefix + "\n\n---\n\n" + user
	}
	return ask(callCtx, user, deepMapChatSystem, 0)
}
