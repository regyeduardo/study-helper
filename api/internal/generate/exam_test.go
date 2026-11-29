package generate

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/regyeduardo/study-helper/api/internal/prompts"
)

// T207: the Prova as src/lib/generation/questions.ts makes it.

func unica(correct string) map[string]any {
	return map[string]any{"enunciado": "Quanto é 2+2?", "alternativas": map[string]any{"A": "1", "B": "2", "C": "3", "D": "4", "E": "5"}, "correta": correct, "explicacao": "Soma.", "nivel": "aplicar",
		"explicacao_das_erradas": map[string]any{"A": " Errada. ", "D": "é a certa", "Z": "x"}, "resposta_certa": "D", "id": 9}
}

func TestOnlyTheQuestionsThatCanBeCheckedAreKept(t *testing.T) {
	items := []any{
		unica("D"),
		map[string]any{"tipo": "unica", "enunciado": "x", "alternativas": map[string]any{"A": "1", "B": "2", "C": "3", "D": "4"}, "correta": "A", "explicacao": "e"},
		map[string]any{"tipo": "multipla", "enunciado": "x", "alternativas": map[string]any{"A": "1", "B": "2", "C": "3", "D": "4", "E": "5"}, "corretas": []any{"A"}, "explicacao": "e"},
		map[string]any{"tipo": "certo_errado", "enunciado": "x", "certo": false, "explicacao": "e", "nivel": "outro"},
		map[string]any{"tipo": "ordenar", "enunciado": "x", "passos": []any{"a", "b", "a"}, "explicacao": "e"},
		map[string]any{"tipo": "lacuna", "enunciado": "O [[1]] é azul", "lacunas": []any{map[string]any{"opcoes": []any{"céu", "mar"}, "correta": "céu"}}, "explicacao": "e"},
		"texto solto",
	}
	kept := ValidateQuestions(items, 5)
	if len(kept) != 3 {
		t.Fatalf("%d %v", len(kept), kept)
	}
	first := kept[0]
	wrong := first["explicacao_das_erradas"].(map[string]any)
	if first["tipo"] != "unica" || first["resposta_certa"] != nil || first["id"] != nil || len(wrong) != 1 || wrong["A"] != "Errada." {
		t.Fatalf("%v", first)
	}
	if kept[1]["nivel"] != nil || kept[1]["tipo"] != "certo_errado" {
		t.Fatalf("%v", kept[1])
	}
	// four alternatives only for the web's questions
	if len(ValidateQuestions(items[1:2], 4)) != 1 {
		t.Fatal("four alternatives")
	}
}

func TestTheRightLetterMovesAndTheExplanationsGoWithIt(t *testing.T) {
	question := ValidateQuestions([]any{unica("D")}, 5)[0]
	calls := 0
	random := func() float64 { calls++; return 0 }
	done := FinishQuestions([]Question{question}, random)[0]
	alternatives := done["alternativas"].(map[string]any)
	right := done["correta"].(string)
	if alternatives[right] != "4" || done["diagrama"] != nil {
		t.Fatalf("%v", done)
	}
	for letter, text := range done["explicacao_das_erradas"].(map[string]any) {
		if alternatives[letter] != "1" || text != "Errada." {
			t.Fatalf("%v", done)
		}
	}
	// a question that reads a diagram that cannot be drawn is dropped; any other keeps going without it
	drawn := FinishQuestions([]Question{{"tipo": "certo_errado", "formato": "interpretar_dado", "diagrama": map[string]any{"tipo": "pie", "dados": map[string]any{}}}, {"tipo": "certo_errado", "diagrama": map[string]any{"tipo": "pie", "dados": map[string]any{"data": []any{map[string]any{"label": "a(1)", "value": 2.5}}}}}}, random)
	if len(drawn) != 1 || drawn[0]["diagrama"] != "pie\n    \"a 1\" : 2.5" {
		t.Fatalf("%v", drawn)
	}
}

func TestTheProvaIsPreparedWrittenReviewedAndFinished(t *testing.T) {
	asked := map[string]string{}
	chat := func(_ context.Context, user, system string, _ int) (string, error) {
		switch {
		case strings.HasPrefix(system, strings.Split(prompts.Text("QUESTIONS_PREP_PROMPT"), "{limite}")[0]):
			asked["prep"] = user
			return "Material preparado.", nil
		case strings.HasPrefix(system, prompts.Text("EXAM_REVIEW_PROMPT")):
			asked["review"] = user
			return `{"vereditos": [{"id": 1, "veredito": "mantem"}, {"id": 2, "veredito": "descarta", "motivo": "enunciado vago"}]}`, nil
		case strings.HasPrefix(system, prompts.Text("EXAM_PROMPT")):
			asked["exam"] = user
			return `{"questions": [` + mustJSON(unica("D")) + `, {"tipo": "certo_errado", "enunciado": "x", "certo": true, "explicacao": "e"}]}`, nil
		}
		return "", errors.New("instrução desconhecida")
	}
	questions, web, err := Questions(context.Background(), chat, "# Aula\n\nSomas.", "Aula de somas", "class", []Wrong{{Statement: "1+1?", Explanation: "2"}}, nil, "", "foco em somas")
	if err != nil || len(questions) != 1 || web.Found != 0 || !strings.HasPrefix(web.Note, "Sem questões da web: nenhum modelo") {
		t.Fatalf("%v %v %v", questions, web, err)
	}
	if asked["prep"] != "" {
		t.Fatalf("short note should skip prep, got %q", asked["prep"])
	}
	if !strings.Contains(asked["exam"], "# Aula de somas\n\n# Aula\n\nSomas.\n\n## Questões que a pessoa errou\n\n[{\"enunciado\":\"1+1?\",\"explicacao\":\"2\"}]") || !strings.HasSuffix(asked["exam"], "foco em somas") {
		t.Fatalf("%q", asked)
	}
	if !strings.Contains(ExamPrompt("class", true), prompts.Text("ADAPTIVE_FOCUS")) || ExamPrompt("nada", false) != ExamPrompt("class", false) {
		t.Fatal("prompt")
	}
}

func unicaWithStem(stem, correct string) map[string]any {
	q := unica(correct)
	q["enunciado"] = stem
	return q
}

func makeValidBatch(prefix string, count int) []any {
	out := make([]any, 0, count)
	letters := []string{"A", "B", "C", "D", "E"}
	for i := 1; i <= count; i++ {
		out = append(out, unicaWithStem(fmt.Sprintf("%s questão %d?", prefix, i), letters[(i-1)%len(letters)]))
	}
	return out
}

func keepAllVerdicts(raw string) string {
	var payload map[string]any
	_ = json.Unmarshal([]byte(raw), &payload)
	qs, _ := payload["questions"].([]any)
	verdicts := make([]map[string]any, 0, len(qs))
	for i := range qs {
		verdicts = append(verdicts, map[string]any{"id": i + 1, "veredito": "mantem", "motivo": "ok", "questao": nil})
	}
	return mustJSON(map[string]any{"vereditos": verdicts})
}

func TestExamShortNoteSkipsPrep(t *testing.T) {
	shortNote := "# Fotossíntese\n\n" + strings.Repeat("A clorofila absorve luz solar e converte CO2 e água em glicose. ", 30)
	if len([]rune(shortNote)) > 10000 {
		t.Fatalf("test fixture too long: %d", len([]rune(shortNote)))
	}

	var prepCalled atomic.Bool
	var mu sync.Mutex
	var examUser string
	var reviewPrefix string
	prepPrefix := strings.Split(prompts.Text("QUESTIONS_PREP_PROMPT"), "{limite}")[0]

	chat := func(ctx context.Context, user, system string, _ int) (string, error) {
		switch {
		case strings.HasPrefix(system, prepPrefix):
			prepCalled.Store(true)
			return "NÃO DEVERIA RODAR", nil
		case strings.HasPrefix(system, prompts.Text("EXAM_REVIEW_PROMPT")):
			if p, ok := CallProfileFromContext(ctx); ok {
				mu.Lock()
				reviewPrefix = p.SharedPrefix
				mu.Unlock()
			}
			return keepAllVerdicts(user), nil
		case strings.HasPrefix(system, prompts.Text("EXAM_PROMPT")):
			mu.Lock()
			examUser = user
			mu.Unlock()
			return mustJSON(map[string]any{"questions": makeValidBatch("Fotossíntese", 12)}), nil
		}
		return "", errors.New("unexpected prompt")
	}

	questions, _, err := Questions(context.Background(), chat, shortNote, "Biologia", "class", nil, nil, "", "")
	if err != nil {
		t.Fatalf("Questions error: %v", err)
	}
	if prepCalled.Load() {
		t.Fatal("expected prep prompt NOT to be called for short note <= 10000 runes")
	}
	if len(questions) != 12 {
		t.Fatalf("expected 12 questions, got %d", len(questions))
	}
	if !strings.Contains(examUser, "A clorofila absorve luz solar") {
		t.Fatalf("expected original note passed directly to exam prompt, got %q", examUser)
	}
	if !strings.Contains(reviewPrefix, "A clorofila absorve luz solar") {
		t.Fatalf("expected original note passed as SharedPrefix to reviewer, got %q", reviewPrefix)
	}
}

func TestExamLongNoteRunsPrepAndWebQuestionsInParallel(t *testing.T) {
	longNote := "## Capítulo 1: Protocolo TCP\n\n" +
		strings.Repeat("O TCP garante entrega ordenada com handshake em três vias e controle de congestionamento. ", 160) +
		"\n\n## Capítulo 2: Protocolo UDP\n\n" +
		strings.Repeat("O UDP envia datagramas sem conexão prévia e com menor latência. ", 40)
	if r := len([]rune(longNote)); r <= 10000 || r > 36000 {
		t.Fatalf("expected 10k < runes <= 36k, got %d", r)
	}

	prepStarted := make(chan struct{})
	webStarted := make(chan struct{})
	prepPrefix := strings.Split(prompts.Text("QUESTIONS_PREP_PROMPT"), "{limite}")[0]

	var prepProfile CallProfile
	var webSubject string
	var mu sync.Mutex

	search := func(ctx context.Context, subject string) (string, error) {
		mu.Lock()
		webSubject = subject
		mu.Unlock()
		close(webStarted)
		select {
		case <-prepStarted:
		case <-time.After(2 * time.Second):
			return "", errors.New("timed out waiting for prep to run concurrently with WebQuestions")
		case <-ctx.Done():
			return "", ctx.Err()
		}
		return mustJSON(map[string]any{
			"questions": []any{
				map[string]any{
					"tipo": "unica", "enunciado": "Questão real da web sobre TCP?",
					"alternativas": map[string]any{"A": "1", "B": "2", "C": "3", "D": "4"},
					"correta":      "A", "explicacao": "Handshake.", "fonte": "https://exemplo.edu/redes",
				},
			},
		}), nil
	}

	chat := func(ctx context.Context, user, system string, _ int) (string, error) {
		switch {
		case strings.HasPrefix(system, prepPrefix):
			p, _ := CallProfileFromContext(ctx)
			mu.Lock()
			prepProfile = p
			mu.Unlock()
			close(prepStarted)
			select {
			case <-webStarted:
			case <-time.After(2 * time.Second):
				return "", errors.New("timed out waiting for WebQuestions to run concurrently with prep")
			case <-ctx.Done():
				return "", ctx.Err()
			}
			return "## TCP e UDP\n- Handshake em 3 vias.\n- UDP sem conexão.", nil
		case strings.HasPrefix(system, prompts.Text("EXAM_REVIEW_PROMPT")):
			return keepAllVerdicts(user), nil
		case strings.HasPrefix(system, prompts.Text("EXAM_PROMPT")):
			return mustJSON(map[string]any{"questions": makeValidBatch("Redes", 11)}), nil
		}
		return "", errors.New("unexpected prompt")
	}

	questions, web, err := Questions(context.Background(), chat, longNote, "Redes de Computadores", "class", nil, search, "", "")
	if err != nil {
		t.Fatalf("Questions error: %v", err)
	}
	if web.Found != 1 {
		t.Fatalf("expected 1 web question, got %+v", web)
	}
	if len(questions) != 12 {
		t.Fatalf("expected 12 total questions (1 web + 11 AI), got %d", len(questions))
	}
	if !strings.Contains(webSubject, "Redes de Computadores") || !strings.Contains(webSubject, "Capítulo 2: Protocolo UDP") {
		t.Fatalf("expected web search subject to include title and headings, got %q", webSubject)
	}
	if prepProfile.ReasoningEffort != "none" || prepProfile.Temperature == nil || *prepProfile.Temperature > 0.25 {
		t.Fatalf("expected prep low temp & reasoning=none, got %+v", prepProfile)
	}
}

func TestExamVeryLongNoteCompactsInParallelWithoutTailCutoff(t *testing.T) {
	// > 45k runes with distinct facts in beginning, middle, and final third (past 40k runes)
	part1 := "## Abertura da Ata\nDecisão INICIO_DECISAO_ALPHA: orçamento de R$ 100 mil aprovado.\n\n" + strings.Repeat("Discussão inicial sobre arquitetura e metas do trimestre. ", 330)
	part2 := "\n\n## Revisão Intermediária\nDecisão MEIO_DECISAO_BETA: migração para PostgreSQL 17 em abril.\n\n" + strings.Repeat("Análise técnica de índices, replicação e janelas de manutenção. ", 330)
	part3 := "\n\n## Encerramento e Prazos Finais\nDecisão FINAL_TERCO_OMEGA: Carla assume entrega do módulo fiscal até 30/11.\n\n" + strings.Repeat("Encaminhamentos finais da diretoria e plano de contingência. ", 180)
	veryLongNote := part1 + part2 + part3
	if len([]rune(veryLongNote)) <= 45000 {
		t.Fatalf("expected > 45000 runes, got %d", len([]rune(veryLongNote)))
	}

	prepPrefix := strings.Split(prompts.Text("QUESTIONS_PREP_PROMPT"), "{limite}")[0]
	var mu sync.Mutex
	prepCalls := 0
	inFlight := 0
	maxInFlight := 0
	var examInput string
	var reviewPrefix string

	chat := func(ctx context.Context, user, system string, _ int) (string, error) {
		switch {
		case strings.HasPrefix(system, prepPrefix):
			p, ok := CallProfileFromContext(ctx)
			if !ok || p.ReasoningEffort != "none" || p.Temperature == nil || *p.Temperature > 0.25 {
				t.Errorf("expected parallel prep profile temp<=0.25 reasoning=none, got %+v", p)
			}
			mu.Lock()
			prepCalls++
			inFlight++
			if inFlight > maxInFlight {
				maxInFlight = inFlight
			}
			mu.Unlock()
			time.Sleep(25 * time.Millisecond)
			mu.Lock()
			inFlight--
			mu.Unlock()

			var out []string
			for _, marker := range []string{"INICIO_DECISAO_ALPHA", "MEIO_DECISAO_BETA", "FINAL_TERCO_OMEGA"} {
				if strings.Contains(user, marker) {
					out = append(out, "## Fato "+marker+"\n- Registro fiel: "+marker)
				}
			}
			if len(out) == 0 {
				return "## Seção compactada\n- Resumo da parte.", nil
			}
			return strings.Join(out, "\n"), nil

		case strings.HasPrefix(system, prompts.Text("EXAM_REVIEW_PROMPT")):
			if p, ok := CallProfileFromContext(ctx); ok {
				mu.Lock()
				reviewPrefix = p.SharedPrefix
				mu.Unlock()
			}
			return keepAllVerdicts(user), nil

		case strings.HasPrefix(system, prompts.Text("EXAM_PROMPT")):
			mu.Lock()
			examInput = user
			mu.Unlock()
			return mustJSON(map[string]any{"questions": makeValidBatch("Ata longa", 12)}), nil
		}
		return "", errors.New("unexpected prompt")
	}

	questions, _, err := Questions(context.Background(), chat, veryLongNote, "Ata Trimestral", "meeting", nil, nil, "", "")
	if err != nil {
		t.Fatalf("Questions error: %v", err)
	}
	if len(questions) != 12 {
		t.Fatalf("expected 12 questions, got %d", len(questions))
	}
	if prepCalls < 2 {
		t.Fatalf("expected multi-chunk parallel prep (>=2 calls), got %d", prepCalls)
	}
	if maxInFlight < 2 {
		t.Fatalf("expected concurrent prep workers (maxInFlight >= 2), got %d", maxInFlight)
	}
	for _, marker := range []string{"INICIO_DECISAO_ALPHA", "MEIO_DECISAO_BETA", "FINAL_TERCO_OMEGA"} {
		if !strings.Contains(examInput, marker) {
			t.Errorf("expected exam input to include %s (zero 40k cutoff), got %q", marker, examInput)
		}
		if !strings.Contains(reviewPrefix, marker) {
			t.Errorf("expected reviewer SharedPrefix to include %s, got %q", marker, reviewPrefix)
		}
	}
}

func TestReviewQuestionsWithSourceRunsParallelBatchesAndReturnsRejections(t *testing.T) {
	source := "# Ata de Lançamento\n\nPrazo confirmado: 15 de maio. Responsável: Marina."
	input := make([]Question, 12)
	for i := 0; i < 12; i++ {
		input[i] = unicaWithStem(fmt.Sprintf("Pergunta %d sobre o lançamento?", i+1), "D")
	}

	var mu sync.Mutex
	batchSizes := []int{}
	inFlight := 0
	maxInFlight := 0
	var seenProfiles []CallProfile
	var seenSystem string

	chat := func(ctx context.Context, user, system string, _ int) (string, error) {
		p, ok := CallProfileFromContext(ctx)
		if !ok {
			t.Errorf("expected CallProfile in review context")
		}
		var payload map[string]any
		if err := json.Unmarshal([]byte(user), &payload); err != nil {
			return "", err
		}
		qs, _ := payload["questions"].([]any)

		mu.Lock()
		batchSizes = append(batchSizes, len(qs))
		seenProfiles = append(seenProfiles, p)
		seenSystem = system
		inFlight++
		if inFlight > maxInFlight {
			maxInFlight = inFlight
		}
		mu.Unlock()

		time.Sleep(25 * time.Millisecond)

		mu.Lock()
		inFlight--
		mu.Unlock()

		verdicts := make([]map[string]any, 0, len(qs))
		for idx, item := range qs {
			q := item.(map[string]any)
			stem := q["enunciado"].(string)
			switch stem {
			case "Pergunta 2 sobre o lançamento?":
				verdicts = append(verdicts, map[string]any{
					"id": idx + 1, "veredito": "descarta",
					"motivo": "data errada: o material diz 15 de maio", "questao": nil,
				})
			case "Pergunta 7 sobre o lançamento?":
				fixed := unicaWithStem("Pergunta 7 corrigida sobre Marina?", "B")
				verdicts = append(verdicts, map[string]any{
					"id": idx + 1, "veredito": "corrige",
					"motivo": "ajustado nome da responsável para Marina", "questao": fixed,
				})
			case "Pergunta 11 sobre o lançamento?":
				verdicts = append(verdicts, map[string]any{
					"id": idx + 1, "veredito": "descarta",
					"motivo": "fato inventado ausente na ata", "questao": nil,
				})
			default:
				verdicts = append(verdicts, map[string]any{
					"id": idx + 1, "veredito": "mantem", "motivo": "ok", "questao": nil,
				})
			}
		}
		return mustJSON(map[string]any{"vereditos": verdicts}), nil
	}

	kept, rejections, err := ReviewQuestionsWithSource(context.Background(), chat, source, input)
	if err != nil {
		t.Fatalf("ReviewQuestionsWithSource error: %v", err)
	}
	if len(batchSizes) != 3 {
		t.Fatalf("expected 3 parallel batches for 12 questions, got %v", batchSizes)
	}
	for _, sz := range batchSizes {
		if sz < 4 || sz > 5 {
			t.Fatalf("expected batch sizes of 4-5, got %v", batchSizes)
		}
	}
	if maxInFlight < 2 {
		t.Fatalf("expected parallel review batches (maxInFlight >= 2), got %d", maxInFlight)
	}
	if !strings.HasPrefix(seenSystem, prompts.Text("EXAM_REVIEW_PROMPT")) || !strings.Contains(seenSystem, "material de origem") {
		t.Fatalf("expected source-aware review system prompt, got %q", seenSystem)
	}
	for _, p := range seenProfiles {
		if p.Stage != "exam_review" || p.Temperature == nil || *p.Temperature != 0.15 || !p.JSONMode || !p.CacheSystem || p.SharedPrefix != source {
			t.Fatalf("unexpected review CallProfile: %+v", p)
		}
	}
	if len(kept) != 10 {
		t.Fatalf("expected 10 surviving questions, got %d", len(kept))
	}
	if kept[5]["enunciado"] != "Pergunta 7 corrigida sobre Marina?" {
		t.Fatalf("expected deterministic order with corrected Q7 at index 5, got %v", kept[5]["enunciado"])
	}
	if len(rejections) != 2 {
		t.Fatalf("expected 2 structured rejections, got %+v", rejections)
	}
	if rejections[0].Stem != "Pergunta 2 sobre o lançamento?" || !strings.Contains(rejections[0].Reason, "15 de maio") {
		t.Fatalf("unexpected first rejection: %+v", rejections[0])
	}
	if rejections[1].Stem != "Pergunta 11 sobre o lançamento?" || !strings.Contains(rejections[1].Reason, "fato inventado") {
		t.Fatalf("unexpected second rejection: %+v", rejections[1])
	}

	// Backward-compatible ReviewQuestions still works
	legacyKept, err := ReviewQuestions(context.Background(), func(_ context.Context, user, system string, _ int) (string, error) {
		if system != prompts.Text("EXAM_REVIEW_PROMPT") {
			t.Errorf("legacy ReviewQuestions should use base prompt when source is empty")
		}
		return keepAllVerdicts(user), nil
	}, input[:3])
	if err != nil || len(legacyKept) != 3 {
		t.Fatalf("legacy ReviewQuestions failed: %d %v", len(legacyKept), err)
	}
}

func TestExamReplenishmentEnforcesMinCountWithRejectionFeedback(t *testing.T) {
	note := "# Direito Administrativo\n\n" + strings.Repeat("Os princípios da administração pública são legalidade, impessoalidade, moralidade, publicidade e eficiência (LIMPE). ", 12)
	if len([]rune(note)) < 600 || len([]rune(note)) > 10000 {
		t.Fatalf("unexpected note length: %d", len([]rune(note)))
	}

	var mu sync.Mutex
	examCalls := 0
	var examPrompts []string
	var examSystems []string

	chat := func(_ context.Context, user, system string, _ int) (string, error) {
		switch {
		case strings.HasPrefix(system, prompts.Text("EXAM_REVIEW_PROMPT")):
			var payload map[string]any
			_ = json.Unmarshal([]byte(user), &payload)
			qs, _ := payload["questions"].([]any)
			verdicts := make([]map[string]any, 0, len(qs))
			for idx, item := range qs {
				q := item.(map[string]any)
				stem := q["enunciado"].(string)
				if strings.Contains(stem, "Rejeitada na revisão") {
					verdicts = append(verdicts, map[string]any{
						"id": idx + 1, "veredito": "descarta",
						"motivo": "gabarito contradiz o princípio da impessoalidade no texto", "questao": nil,
					})
				} else {
					verdicts = append(verdicts, map[string]any{
						"id": idx + 1, "veredito": "mantem", "motivo": "ok", "questao": nil,
					})
				}
			}
			return mustJSON(map[string]any{"vereditos": verdicts}), nil

		case strings.HasPrefix(system, prompts.Text("EXAM_PROMPT")):
			mu.Lock()
			examCalls++
			call := examCalls
			examPrompts = append(examPrompts, user)
			examSystems = append(examSystems, system)
			mu.Unlock()

			switch call {
			case 1:
				// 6 valid + 2 structurally invalid (problemOf) + 2 rejected by reviewer -> 6 survive
				items := makeValidBatch("Inicial", 6)
				items = append(items,
					map[string]any{"tipo": "unica", "enunciado": "Inválida sem gabarito?", "alternativas": map[string]any{"A": "1", "B": "2", "C": "3", "D": "4", "E": "5"}, "correta": "Z", "explicacao": "e"},
					map[string]any{"tipo": "ordenar", "enunciado": "Ordem quebrada?", "passos": []any{"passo A", "passo B", "passo A"}, "explicacao": "e"},
					unicaWithStem("Rejeitada na revisão 1?", "A"),
					unicaWithStem("Rejeitada na revisão 2?", "B"),
				)
				return mustJSON(map[string]any{"questions": items}), nil
			case 2:
				// Replenishment round 1: returns 1 duplicate stem + 4 new valid -> total 10 (< 12)
				items := []any{unicaWithStem("Inicial questão 1?", "A")}
				items = append(items, makeValidBatch("Reposição R1", 4)...)
				return mustJSON(map[string]any{"questions": items}), nil
			default:
				// Replenishment round 2: returns 2 new valid -> total 12
				return mustJSON(map[string]any{"questions": makeValidBatch("Reposição R2", 2)}), nil
			}
		}
		return "", errors.New("unexpected prompt")
	}

	questions, _, err := Questions(context.Background(), chat, note, "Direito Adm", "class", nil, nil, "", "")
	if err != nil {
		t.Fatalf("Questions error: %v", err)
	}
	if len(questions) != 12 {
		t.Fatalf("expected minCount=12 valid questions after replenishment, got %d", len(questions))
	}
	if examCalls != 3 {
		t.Fatalf("expected 1 initial + 2 replenishment calls, got %d", examCalls)
	}
	// Check replenishment round 1 received accepted stems + problemOf + reviewer motivo
	r1User := examPrompts[1]
	r1Sys := examSystems[1]
	if !strings.Contains(r1Sys, "6 questões") {
		t.Errorf("expected round 1 system prompt to request 6 missing questions, got %q", r1Sys)
	}
	if !strings.Contains(r1User, "Inicial questão 1?") || !strings.Contains(r1User, "Inicial questão 6?") {
		t.Errorf("expected round 1 prompt to list already accepted stems, got %q", r1User)
	}
	if !strings.Contains(r1User, "sem letra correta válida") || !strings.Contains(r1User, "ordenar com passo repetido") {
		t.Errorf("expected round 1 prompt to include problemOf rejection reasons, got %q", r1User)
	}
	if !strings.Contains(r1User, "gabarito contradiz o princípio da impessoalidade no texto") {
		t.Errorf("expected round 1 prompt to include reviewer motivo, got %q", r1User)
	}
	// Ensure no duplicate stems in final exam
	seen := map[string]bool{}
	for _, q := range questions {
		stem := q["enunciado"].(string)
		if seen[stem] {
			t.Fatalf("duplicate stem in final exam: %q", stem)
		}
		seen[stem] = true
	}
}

func TestExamReforcoEnforcesMinCount4(t *testing.T) {
	note := "# Cálculo I\n\n" + strings.Repeat("A derivada mede a taxa de variação instantânea de uma função contínua em um ponto. ", 15)
	calls := 0
	chat := func(_ context.Context, user, system string, _ int) (string, error) {
		switch {
		case strings.HasPrefix(system, prompts.Text("EXAM_REVIEW_PROMPT")):
			return keepAllVerdicts(user), nil
		case strings.HasPrefix(system, prompts.Text("EXAM_PROMPT")):
			calls++
			if calls == 1 {
				return mustJSON(map[string]any{"questions": makeValidBatch("Reforço init", 2)}), nil
			}
			return mustJSON(map[string]any{"questions": makeValidBatch("Reforço rep", 2)}), nil
		}
		return "", errors.New("unexpected prompt")
	}
	questions, _, err := Questions(context.Background(), chat, note, "Cálculo I", "class", []Wrong{{Statement: "Derivada de x^2?", Explanation: "2x"}}, nil, "", "")
	if err != nil {
		t.Fatalf("Questions error: %v", err)
	}
	if len(questions) != 4 || calls != 2 {
		t.Fatalf("expected 4 Reforço questions in 2 calls, got len=%d calls=%d", len(questions), calls)
	}
}

func TestTheWebQuestionsComeWithTheirSourceOrSayWhyNot(t *testing.T) {
	search := func(context.Context, string) (string, error) {
		return `{"questions": [{"tipo": "unica", "enunciado": "x", "alternativas": {"A": "1", "B": "2", "C": "3", "D": "4"}, "correta": "B", "explicacao": "e", "fonte": " https://exemplo.com/prova "}, {"tipo": "certo_errado", "enunciado": "y", "certo": true, "explicacao": "e"}]}`, nil
	}
	found, outcome, _ := WebQuestions(context.Background(), search, "", "assunto")
	if len(found) != 1 || found[0]["fonte"] != "https://exemplo.com/prova" || outcome.Note != "1 questão veio da web, cada uma com a fonte." {
		t.Fatalf("%v %v", found, outcome)
	}
	_, outcome, _ = WebQuestions(context.Background(), func(context.Context, string) (string, error) { return "", errors.New("fora do ar.") }, "", "assunto")
	if outcome.Note != "Sem questões da web: a pesquisa falhou (fora do ar). "+onlyAI {
		t.Fatalf("%q", outcome.Note)
	}
}

func mustJSON(value any) string {
	raw, _ := marshalPlain(value)
	return raw
}
