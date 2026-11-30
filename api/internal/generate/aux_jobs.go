package generate

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
)

// ProvisionalTitle suggests a short title for a mind map or flashcard deck (spec 008, FR-012; spec 009 FR-007/009).
func ProvisionalTitle(ctx context.Context, ask Chat, kind, content string) (string, error) {
	system := "Crie um título curto e claro em português (máximo 6 palavras) para este artefato de estudo. Responda em JSON: {\"title\": \"...\"}."
	callCtx := WithCallProfile(ctx, CallProfile{
		Stage:           "provisional_title",
		Temperature:     floatPtr(0.15),
		ReasoningEffort: "none",
		JSONMode:        true,
	})
	raw, err := ask(callCtx, fmt.Sprintf("Tipo: %s\n\nConteúdo:\n%s", kind, sampleBalanced(content, 8000)), system, 512)
	if err != nil {
		return "", err
	}
	if obj := ExtractJSON(raw); obj != nil {
		if t, ok := obj["title"].(string); ok && strings.TrimSpace(t) != "" {
			return strings.TrimSpace(t), nil
		}
	}
	return strings.Trim(strings.TrimSpace(raw), "\"'"), nil
}

// ExamDiagnosis analyzes wrong answers in a Prova and returns targeted diagnostic feedback (FR-012).
func ExamDiagnosis(ctx context.Context, ask Chat, noteContent string, answers any) (string, error) {
	system := "Analise os erros da prova em português brasileiro e aponte exatamente o que revisar e por quê."
	rawAns, _ := json.Marshal(answers)
	user := fmt.Sprintf("Conteúdo de referência:\n%s\n\nRespostas/erros:\n%s", head(noteContent, 24000), string(rawAns))
	raw, err := ask(ctx, user, system, 0)
	if err != nil {
		return "", err
	}
	if obj := ExtractJSON(raw); obj != nil {
		if d, ok := obj["diagnosis"].(string); ok && strings.TrimSpace(d) != "" {
			return strings.TrimSpace(d), nil
		}
	}
	return strings.TrimSpace(raw), nil
}

// GapQuestionDetail carries a wrong exam question with chosen answer, answer key, and rationale (Spec 010 FR-029).
type GapQuestionDetail struct {
	Question    string `json:"question"`
	Chosen      string `json:"chosen"`
	Correct     string `json:"correct"`
	Explanation string `json:"explanation"`
}

// ExplainGaps writes a clear markdown explanation focusing on the identified knowledge gaps (FR-012).
func ExplainGaps(ctx context.Context, ask Chat, noteContent string, gaps []string) (string, error) {
	return ExplainGapsDetailed(ctx, ask, noteContent, gaps, nil)
}

// ExplainGapsDetailed writes a grounded markdown explanation linking wrong questions, chosen answers,
// answer keys, and the exact matching passages from the source material (Spec 010 FR-029).
func ExplainGapsDetailed(ctx context.Context, ask Chat, noteContent string, gaps []string, details []GapQuestionDetail) (string, error) {
	system := "Escreva uma explicação clara, profunda e estruturada em Markdown (português brasileiro) cobrindo especificamente as lacunas indicadas e os erros cometidos na prova. Preserve literalmente os números, termos técnicos e regras do material base; se criar um exemplo didático novo, sinalize explicitamente com \"Exemplo ilustrativo:\"."
	var b strings.Builder
	if len(gaps) > 0 {
		b.WriteString("Lacunas identificadas:\n- ")
		b.WriteString(strings.Join(gaps, "\n- "))
		b.WriteString("\n\n")
	}
	if len(details) > 0 {
		b.WriteString("Questões erradas na prova (analise o porquê do erro e conecte ao material base):\n")
		for i, d := range details {
			fmt.Fprintf(&b, "%d. Pergunta: %s\n", i+1, strings.TrimSpace(d.Question))
			if strings.TrimSpace(d.Chosen) != "" {
				fmt.Fprintf(&b, "   - Resposta escolhida: %s\n", strings.TrimSpace(d.Chosen))
			}
			if strings.TrimSpace(d.Correct) != "" {
				fmt.Fprintf(&b, "   - Gabarito correto: %s\n", strings.TrimSpace(d.Correct))
			}
			if strings.TrimSpace(d.Explanation) != "" {
				fmt.Fprintf(&b, "   - Justificativa: %s\n", strings.TrimSpace(d.Explanation))
			}
		}
		b.WriteString("\n")
	}
	b.WriteString("Conteúdo base (fonte original):\n")
	b.WriteString(SelectRelevantContext(noteContent, strings.Join(gaps, " "), 36000))
	raw, err := ask(ctx, b.String(), system, 0)
	if err != nil {
		return "", err
	}
	if obj := ExtractJSON(raw); obj != nil {
		if c, ok := obj["content"].(string); ok && strings.TrimSpace(c) != "" {
			return strings.TrimSpace(c), nil
		}
	}
	return strings.TrimSpace(raw), nil
}

// ReadingExam generates reading comprehension questions from the note (FR-012).
func ReadingExam(ctx context.Context, ask Chat, noteContent string, options any) (any, error) {
	system := "Gere uma prova de leitura objetiva em JSON com campo \"questions\" (lista de perguntas com opções e resposta) em português brasileiro."
	rawOpts, _ := json.Marshal(options)
	user := fmt.Sprintf("Opções: %s\n\nTexto:\n%s", string(rawOpts), head(noteContent, 24000))
	raw, err := ask(ctx, user, system, 0)
	if err != nil {
		return nil, err
	}
	if obj := ExtractJSON(raw); obj != nil {
		return obj, nil
	}
	return map[string]any{"raw": strings.TrimSpace(raw)}, nil
}

// WriteSimpleNote generates a clean study note (explanation/lesson/meeting) from extracted source material (FR-008, FR-012).
func WriteSimpleNote(ctx context.Context, ask Chat, title, agent, sourceText, instruction string) (string, error) {
	var system string
	switch strings.ToLower(strings.TrimSpace(agent)) {
	case "lesson", "aula":
		system = "Escreva uma Aula completa, bem estruturada e fiel ao material em Markdown (português brasileiro)."
	case "meeting", "ata":
		system = "Escreva uma Ata de reunião completa, fiel ao material e bem estruturada em Markdown (português brasileiro), com resumo executivo, decisões tomadas, encaminhamentos/tarefas (com responsáveis e prazos quando mencionados) e pontos em aberto."
	default:
		system = "Escreva uma Explicação completa, bem estruturada e fiel ao material em Markdown (português brasileiro)."
	}
	if strings.TrimSpace(instruction) != "" {
		system += "\nInstrução adicional: " + strings.TrimSpace(instruction)
	}
	user := fmt.Sprintf("Título: %s\n\nMaterial:\n%s", strings.TrimSpace(title), head(sourceText, 48000))
	return ask(ctx, user, system, 0)
}
