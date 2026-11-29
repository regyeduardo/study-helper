package generate

import (
	"context"
	"encoding/json"
	"fmt"
	"math/rand/v2"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/regyeduardo/study-helper/api/internal/prompts"
)

// The Prova of a note (src/lib/generation/questions.ts, exam-questions.ts, web-questions.ts).

// Question is a question as the AI writes it (RawQuestion).
type Question = map[string]any

// ExamRejection captures a rejected question stem and why it failed validation or review.
type ExamRejection struct {
	Stem   string `json:"enunciado"`
	Reason string `json:"motivo"`
}

const (
	shortExamRunes      = 10000
	longExamRunes       = 36000
	tinyExamRunes       = 600
	examPrepConcurrency = 4
	examReviewBatchSize = 5
	examReviewWorkers   = 3
	examReplenishRounds = 2
	examAttempts        = 3
	longReply           = 32768
	examMin, examMax    = 12, 15
	reforcoMin          = 4
	reforcoMax          = 8
	onlyAI              = "A prova saiu só com questões criadas pela IA."
)

const examReviewSourceAddendum = `

## CONFERÊNCIA CONTRA O MATERIAL DE ORIGEM
Você também recebe o material de origem (nota, aula ou ata) antes do JSON de questões.
Confira RIGOROSAMENTE cada questão contra esse material de origem:
- Todos os fatos, números, datas, nomes, responsáveis, prazos e decisões no enunciado, nas alternativas, no gabarito e na explicação batem com o material de origem?
- Se alguma afirmação contradizer o material, atribuir decisão ou tarefa à pessoa errada ou inventar dado ausente no material, use "corrige" (quando o conserto for direto e fiel ao material) ou "descarta" explicando exatamente a divergência no campo "motivo".
- Nunca aprove questão cujo gabarito ou justificativa não se sustente diretamente no material de origem.`

var (
	examLetters    = []string{"A", "B", "C", "D", "E"}
	questionKinds  = []string{"unica", "multipla", "certo_errado", "ordenar", "associar", "lacuna"}
	questionLevels = []string{"lembrar", "aplicar", "analisar"}
	internalFields = []string{"resposta_certa", "erro_de_cada_errada", "id"}
	webSource      = regexp.MustCompile(`^https?://\S+$`)
	noWebModel     = "Sem questões da web: nenhum modelo que pesquise na web em Configurações › Inteligência artificial › Padrões por uso › Questões da web. " + onlyAI
)

func contains(list []string, value any) bool {
	text, ok := value.(string)
	if !ok {
		return false
	}
	for _, item := range list {
		if item == text {
			return true
		}
	}
	return false
}

func filled(value any) bool {
	text, ok := value.(string)
	return ok && strings.TrimSpace(text) != ""
}

// sameValue is JavaScript's === between two JSON values (objects and arrays are never the same).
func sameValue(a, b any) bool {
	switch a.(type) {
	case nil, string, float64, bool:
		switch b.(type) {
		case nil, string, float64, bool:
			return a == b
		}
	}
	return false
}

func lettersOf(question Question, fewest int) []string {
	alternatives, ok := question["alternativas"].(map[string]any)
	if !ok {
		return nil
	}
	used := examLetters[:fewest]
	if filled(alternatives["E"]) {
		used = examLetters
	}
	for _, letter := range used {
		if !filled(alternatives[letter]) {
			return nil
		}
	}
	return used
}

func problemOf(question Question, fewest int) string {
	kind, _ := question["tipo"].(string)
	if !contains(questionKinds, kind) {
		return "tipo desconhecido: " + jsText(question["tipo"])
	}
	if !filled(question["enunciado"]) {
		return "sem enunciado"
	}
	if !filled(question["explicacao"]) {
		return "sem explicação"
	}
	switch kind {
	case "unica":
		letters := lettersOf(question, fewest)
		if letters == nil {
			return fmt.Sprintf("não tem as %d alternativas", fewest)
		}
		if !contains(letters, question["correta"]) {
			return "sem letra correta válida"
		}
	case "multipla":
		used := lettersOf(question, fewest)
		if used == nil {
			return fmt.Sprintf("não tem as %d alternativas", fewest)
		}
		letters, ok := question["corretas"].([]any)
		distinct := map[any]bool{}
		every := ok
		for _, letter := range letters {
			if !contains(used, letter) {
				every = false
			}
			if sameValue(letter, letter) {
				distinct[letter] = true
			}
		}
		if !every || len(distinct) < 2 || len(distinct) > 4 {
			return "marque todas sem 2 a 4 letras corretas válidas"
		}
	case "certo_errado":
		if _, ok := question["certo"].(bool); !ok {
			return "certo/errado sem gabarito"
		}
	case "ordenar":
		steps, ok := question["passos"].([]any)
		if !ok || len(steps) < 3 {
			return "ordenar com menos de 3 passos"
		}
		seen := map[string]bool{}
		for _, step := range steps {
			if !filled(step) {
				return "ordenar com menos de 3 passos"
			}
			seen[step.(string)] = true
		}
		if len(seen) != len(steps) {
			return "ordenar com passo repetido"
		}
	case "associar":
		pairs, ok := question["pares"].([]any)
		if !ok || len(pairs) < 3 {
			return "associar com menos de 3 pares"
		}
		rights := map[string]bool{}
		for _, item := range pairs {
			pair, ok := item.(map[string]any)
			if !ok || !filled(pair["esquerda"]) || !filled(pair["direita"]) {
				return "associar com par incompleto"
			}
			rights[pair["direita"].(string)] = true
		}
		if len(rights) != len(pairs) {
			return "associar com definição repetida"
		}
	case "lacuna":
		gaps, ok := question["lacunas"].([]any)
		if !ok || len(gaps) == 0 {
			return "lacuna sem lacunas"
		}
		statement, _ := question["enunciado"].(string)
		for number := 1; number <= len(gaps); number++ {
			if !strings.Contains(statement, "[["+strconv.Itoa(number)+"]]") {
				return fmt.Sprintf("lacuna [[%d]] fora do enunciado", number)
			}
			gap, _ := gaps[number-1].(map[string]any)
			options, ok := gap["opcoes"].([]any)
			found := false
			for _, option := range options {
				if sameValue(option, gap["correta"]) {
					found = true
				}
			}
			if !ok || len(options) < 2 || !found {
				return fmt.Sprintf("lacuna %d sem a opção certa entre as opções", number)
			}
		}
	}
	return ""
}

func cleanQuestion(question Question) Question {
	out := Question{}
	for key, value := range question {
		if !contains(internalFields, key) {
			out[key] = value
		}
	}
	if !contains(questionLevels, out["nivel"]) {
		out["nivel"] = nil
	}
	wrong, isObject := out["explicacao_das_erradas"].(map[string]any)
	kind := question["tipo"]
	if (kind == "unica" || kind == "multipla") && isObject {
		right := map[string]bool{}
		if kind == "unica" {
			right[jsText(question["correta"])] = true
		} else {
			for _, letter := range question["corretas"].([]any) {
				right[jsText(letter)] = true
			}
		}
		kept := map[string]any{}
		for letter, value := range wrong {
			if filled(value) && contains(examLetters, letter) && !right[letter] {
				kept[letter] = strings.TrimSpace(value.(string))
			}
		}
		out["explicacao_das_erradas"] = kept
	} else {
		delete(out, "explicacao_das_erradas")
	}
	return out
}

// validateQuestionsDetailed keeps valid questions and returns structured rejection reasons for invalid ones.
func validateQuestionsDetailed(items []any, fewest int) ([]Question, []ExamRejection) {
	accepted := []Question{}
	rejections := []ExamRejection{}
	for _, item := range items {
		raw, ok := item.(map[string]any)
		if !ok {
			rejections = append(rejections, ExamRejection{Reason: "item não é um objeto de questão válido"})
			continue
		}
		question := Question{}
		for key, value := range raw {
			question[key] = value
		}
		if !truthy(raw["tipo"]) {
			question["tipo"] = "unica"
		}
		if problem := problemOf(question, fewest); problem != "" {
			rejections = append(rejections, ExamRejection{
				Stem:   strings.TrimSpace(jsText(question["enunciado"])),
				Reason: problem,
			})
			continue
		}
		accepted = append(accepted, cleanQuestion(question))
	}
	return accepted, rejections
}

// ValidateQuestions keeps the questions that can be answered and checked; `fewest` 4 keeps a question of four alternatives (the web's).
func ValidateQuestions(items []any, fewest int) []Question {
	accepted, _ := validateQuestionsDetailed(items, fewest)
	return accepted
}

// extractQuestions is the list `questions` of an answer (pipeline.ts).
func extractQuestions(raw string) []any {
	trimmed := strings.TrimSpace(raw)
	var payload map[string]any
	if json.Unmarshal([]byte(trimmed), &payload) != nil {
		payload = ExtractJSON(trimmed)
	}
	list, _ := payload["questions"].([]any)
	return list
}

func withDiagram(question Question) Question {
	out := Question{}
	for key, value := range question {
		out[key] = value
	}
	spec, ok := question["diagrama"].(map[string]any)
	if !ok {
		out["diagrama"] = nil
		return out
	}
	code, err := Diagram(jsText(spec["tipo"]), spec["dados"])
	if err != nil {
		if question["formato"] == "interpretar_dado" {
			return nil
		}
		out["diagrama"] = nil
		return out
	}
	out["diagrama"] = code
	return out
}

func shuffled(items []string, random func() float64) []string {
	out := append([]string(nil), items...)
	for index := len(out) - 1; index > 0; index-- {
		other := int(random() * float64(index+1))
		out[index], out[other] = out[other], out[index]
	}
	return out
}

func drawnLetter(question Question) bool {
	return question["tipo"] == "unica" && question["formato"] != "assercao_razao"
}

func presentLetters(question Question) []string {
	alternatives, _ := question["alternativas"].(map[string]any)
	out := []string{}
	for _, letter := range examLetters {
		if filled(alternatives[letter]) {
			out = append(out, letter)
		}
	}
	return out
}

func relabel(question Question, order []string) Question {
	newLetter := map[string]string{}
	for index, old := range order {
		newLetter[old] = examLetters[index]
	}
	out := Question{}
	for key, value := range question {
		out[key] = value
	}
	alternatives, _ := question["alternativas"].(map[string]any)
	moved := map[string]any{}
	for _, old := range order {
		moved[newLetter[old]] = alternatives[old]
	}
	out["alternativas"] = moved
	if question["tipo"] == "unica" {
		out["correta"] = newLetter[jsText(question["correta"])]
	} else {
		letters := []string{}
		for _, letter := range question["corretas"].([]any) {
			letters = append(letters, newLetter[jsText(letter)])
		}
		sort.Strings(letters)
		corretas := make([]any, len(letters))
		for i, letter := range letters {
			corretas[i] = letter
		}
		out["corretas"] = corretas
	}
	if wrong, ok := question["explicacao_das_erradas"].(map[string]any); ok {
		relabeled := map[string]any{}
		for letter, value := range wrong {
			relabeled[newLetter[letter]] = value
		}
		out["explicacao_das_erradas"] = relabeled
	}
	return out
}

// FinishQuestions draws the diagrams and moves the right letters so that each letter is right about as often (finishQuestions).
func FinishQuestions(questions []Question, random func() float64) []Question {
	if random == nil {
		random = rand.Float64
	}
	built := []Question{}
	drawn := 0
	for _, question := range questions {
		if done := withDiagram(question); done != nil {
			built = append(built, done)
			if drawnLetter(done) {
				drawn++
			}
		}
	}
	targets := []string{}
	for len(targets) < drawn {
		targets = append(targets, shuffled(examLetters, random)...)
	}
	targets = shuffled(targets[:drawn], random)
	out := make([]Question, len(built))
	for index, question := range built {
		switch {
		case drawnLetter(question):
			target := targets[len(targets)-1]
			targets = targets[:len(targets)-1]
			right := jsText(question["correta"])
			others := []string{}
			for _, letter := range presentLetters(question) {
				if letter != right {
					others = append(others, letter)
				}
			}
			others = shuffled(others, random)
			at := min(indexOf(examLetters, target), len(others))
			others = append(others[:at], append([]string{right}, others[at:]...)...)
			out[index] = relabel(question, others)
		case question["tipo"] == "multipla":
			out[index] = relabel(question, shuffled(presentLetters(question), random))
		default:
			out[index] = question
		}
	}
	return out
}

func indexOf(list []string, value string) int {
	for i, item := range list {
		if item == value {
			return i
		}
	}
	return -1
}

func examReviewPrompt(hasSource bool) string {
	base := prompts.Text("EXAM_REVIEW_PROMPT")
	if !hasSource {
		return base
	}
	return base + examReviewSourceAddendum
}

func splitReviewBatches(questions []Question, maxBatch int) [][]Question {
	n := len(questions)
	if n == 0 {
		return nil
	}
	if maxBatch <= 0 {
		maxBatch = examReviewBatchSize
	}
	numBatches := (n + maxBatch - 1) / maxBatch
	batches := make([][]Question, 0, numBatches)
	base := n / numBatches
	rem := n % numBatches
	start := 0
	for i := 0; i < numBatches; i++ {
		size := base
		if i < rem {
			size++
		}
		batches = append(batches, questions[start:start+size])
		start += size
	}
	return batches
}

// ReviewQuestionsWithSource reviews questions in parallel batches of 4-5 against sourceMaterial,
// returning surviving/corrected questions in deterministic order alongside structured rejection reasons.
func ReviewQuestionsWithSource(ctx context.Context, chat Chat, sourceMaterial string, questions []Question) ([]Question, []ExamRejection, error) {
	if len(questions) == 0 {
		return questions, nil, nil
	}
	trimmedSource := strings.TrimSpace(sourceMaterial)
	system := examReviewPrompt(trimmedSource != "")
	batches := splitReviewBatches(questions, examReviewBatchSize)

	type batchResult struct {
		kept       []Question
		rejections []ExamRejection
	}

	results, err := runPool(ctx, batches, examReviewWorkers, func(pCtx context.Context, _ int, batch []Question) (batchResult, error) {
		numbered := make([]Question, len(batch))
		for index, question := range batch {
			copied := Question{}
			for key, value := range question {
				copied[key] = value
			}
			copied["id"] = index + 1
			numbered[index] = copied
		}
		request, _ := marshalPlain(map[string]any{"questions": numbered})
		callCtx := WithCallProfile(pCtx, CallProfile{
			Stage:        "exam_review",
			Temperature:  floatPtr(0.15),
			JSONMode:     true,
			SharedPrefix: trimmedSource,
			CacheSystem:  true,
		})
		raw, err := chat(callCtx, request, system, longReply)
		if err != nil {
			if cancelled(pCtx, err) {
				return batchResult{}, err
			}
			return batchResult{kept: batch}, nil
		}
		var payload map[string]any
		if json.Unmarshal([]byte(raw), &payload) != nil {
			payload = ExtractJSON(raw)
		}
		items, ok := payload["vereditos"].([]any)
		if !ok {
			return batchResult{kept: batch}, nil
		}
		verdicts := map[int]map[string]any{}
		for _, item := range items {
			verdict, ok := item.(map[string]any)
			id, isNumber := verdict["id"].(float64)
			if ok && isNumber && id == float64(int(id)) {
				verdicts[int(id)] = verdict
			}
		}
		kept := []Question{}
		rejections := []ExamRejection{}
		for index, question := range batch {
			verdict := verdicts[index+1]
			if verdict["veredito"] == "descarta" {
				reason := strings.TrimSpace(jsText(verdict["motivo"]))
				if reason == "" {
					reason = "descartada na revisão"
				}
				rejections = append(rejections, ExamRejection{
					Stem:   strings.TrimSpace(jsText(question["enunciado"])),
					Reason: reason,
				})
				continue
			}
			if fixed, ok := verdict["questao"].(map[string]any); verdict["veredito"] == "corrige" && ok {
				copied := Question{}
				for key, value := range fixed {
					copied[key] = value
				}
				if !truthy(fixed["tipo"]) {
					copied["tipo"] = question["tipo"]
				}
				kept = append(kept, copied)
				continue
			}
			kept = append(kept, question)
		}
		return batchResult{kept: kept, rejections: rejections}, nil
	})
	if err != nil {
		return nil, nil, err
	}

	kept := []Question{}
	rejections := []ExamRejection{}
	for _, res := range results {
		kept = append(kept, res.kept...)
		rejections = append(rejections, res.rejections...)
	}
	return kept, rejections, nil
}

// ReviewQuestions: the AI judges each question (keeps, fixes or drops it); the AI down keeps them as they were.
func ReviewQuestions(ctx context.Context, chat Chat, questions []Question) ([]Question, error) {
	kept, _, err := ReviewQuestionsWithSource(ctx, chat, "", questions)
	return kept, err
}

func prepPrompt(materialChars int) string {
	limit := max(prompts.Int("PREP_MIN_CHARS"), min(prompts.Int("PREP_MAX_CHARS"), materialChars/3))
	return strings.Replace(prompts.Text("QUESTIONS_PREP_PROMPT"), "{limite}", strconv.Itoa(limit), 1)
}

func prepPromptWithLimit(limit int) string {
	return strings.Replace(prompts.Text("QUESTIONS_PREP_PROMPT"), "{limite}", strconv.Itoa(limit), 1)
}

// ExamPrompt is the instruction of a Prova for the type of the note; `adaptive`: a Reforço of the questions the person got wrong.
func ExamPrompt(fileType string, adaptive bool) string {
	focus := prompts.Entry("FILE_TYPE_FOCUS", fileType)
	if focus == "" {
		focus = prompts.Entry("FILE_TYPE_FOCUS", "class")
	}
	schemas := []string{}
	for _, kind := range []string{"flowchart", "sequence", "state", "pie"} {
		schemas = append(schemas, prompts.Entry("DIAGRAM_SCHEMAS", kind))
	}
	parts := []string{prompts.Text("EXAM_PROMPT"), focus, prompts.Text("EXAM_FORMATS"), prompts.Text("ALTERNATIVE_RULES"), prompts.Text("WRONG_FROM_REAL_ERRORS"), prompts.Text("EXAM_DIAGRAMS"), strings.Join(schemas, "\n"), prompts.Text("EXAM_JSON"), prompts.Text("EXAM_SELF_CONTAINED")}
	if adaptive {
		parts = append(parts, prompts.Text("ADAPTIVE_FOCUS"))
	}
	return strings.Join(parts, "\n")
}

// prepareExamMaterial returns the factual source sheet for question generation:
// - short notes (<= 10k runes): skipped, returns original text directly;
// - medium notes (10k..36k runes): single low-temp compaction pass;
// - very long notes (> 36k runes): parallel section-aware compaction across all SplitNatural chunks (zero 40k cutoff).
func prepareExamMaterial(ctx context.Context, chat Chat, title, trimmed string) (string, error) {
	runeCount := len([]rune(trimmed))
	if runeCount <= shortExamRunes {
		return trimmed, nil
	}
	if runeCount <= longExamRunes {
		callCtx := WithCallProfile(ctx, CallProfile{
			Stage:           "exam_prep",
			Temperature:     floatPtr(0.2),
			ReasoningEffort: "none",
		})
		prep, err := chat(callCtx, "# "+title+"\n\n"+trimmed, prepPrompt(runeCount), 0)
		if err != nil {
			return "", err
		}
		if prep = strings.TrimSpace(prep); prep != "" {
			return prep, nil
		}
		return trimmed, nil
	}

	chunks := SplitNatural(trimmed, DefaultSplitOptions())
	total := len(chunks)
	totalChunkRunes := 0
	chunkRunes := make([]int, total)
	for i, c := range chunks {
		chunkRunes[i] = len([]rune(c))
		totalChunkRunes += chunkRunes[i]
	}
	if totalChunkRunes == 0 {
		return trimmed, nil
	}
	maxPrep := prompts.Int("PREP_MAX_CHARS")
	totalBudget := max(maxPrep, min(24000, runeCount/3))
	var doneCount atomic.Int32

	parts, err := runPool(ctx, chunks, examPrepConcurrency, func(pCtx context.Context, idx int, chunk string) (string, error) {
		limit := int(float64(totalBudget) * float64(chunkRunes[idx]) / float64(totalChunkRunes))
		limit = max(1500, min(maxPrep, limit))
		callCtx := WithCallProfile(pCtx, CallProfile{
			Stage:           "exam_prep_part",
			Temperature:     floatPtr(0.2),
			ReasoningEffort: "none",
			CacheSystem:     true,
		})
		user := fmt.Sprintf("# %s (parte %d de %d)\n\n%s", title, idx+1, total, chunk)
		res, err := chat(callCtx, user, prepPromptWithLimit(limit), 0)
		if err != nil {
			return "", err
		}
		d := int(doneCount.Add(1))
		reportProgress(pCtx, fmt.Sprintf("Analisando material para a prova (%d de %d)", d, total), d, total)
		res = strings.TrimSpace(res)
		if res == "" {
			r := []rune(chunk)
			if len(r) > limit {
				return strings.TrimSpace(string(r[:limit])), nil
			}
			return strings.TrimSpace(chunk), nil
		}
		return res, nil
	})
	if err != nil {
		return "", err
	}
	nonEmpty := make([]string, 0, len(parts))
	for _, p := range parts {
		if p = strings.TrimSpace(p); p != "" {
			nonEmpty = append(nonEmpty, p)
		}
	}
	if len(nonEmpty) == 0 {
		return trimmed, nil
	}
	return strings.Join(nonEmpty, "\n\n"), nil
}

func webSearchSubject(title, markdown string) string {
	var headings []string
	headingRunes := 0
	for _, line := range strings.Split(markdown, "\n") {
		t := strings.TrimSpace(line)
		if strings.HasPrefix(t, "#") {
			r := len([]rune(t))
			if headingRunes+r > 2000 {
				break
			}
			headings = append(headings, t)
			headingRunes += r + 1
		}
	}
	runes := []rune(markdown)
	excerpt := markdown
	if len(runes) > 2500 {
		excerpt = strings.TrimSpace(string(runes[:2500]))
	}
	var b strings.Builder
	b.WriteString("# ")
	b.WriteString(title)
	if len(headings) > 0 {
		b.WriteString("\n\n## Tópicos do material\n")
		b.WriteString(strings.Join(headings, "\n"))
	}
	if excerpt != "" {
		b.WriteString("\n\n")
		b.WriteString(excerpt)
	}
	return b.String()
}

func examMinCount(sourceRunes int, adaptive bool) int {
	base := examMin
	if adaptive {
		base = reforcoMin
	}
	if sourceRunes < tinyExamRunes {
		return max(1, (base*sourceRunes)/tinyExamRunes)
	}
	return base
}

func checkDiagramValid(question Question) string {
	spec, ok := question["diagrama"].(map[string]any)
	if !ok {
		return ""
	}
	if _, err := Diagram(jsText(spec["tipo"]), spec["dados"]); err != nil {
		if question["formato"] == "interpretar_dado" {
			return "diagrama inválido para questão interpretar_dado: " + err.Error()
		}
	}
	return ""
}

func normalizeStem(stem string) string {
	return strings.ToLower(strings.Join(strings.Fields(strings.TrimSpace(stem)), " "))
}

func formatRejections(rejections []ExamRejection) string {
	if len(rejections) == 0 {
		return ""
	}
	start := 0
	if len(rejections) > 20 {
		start = len(rejections) - 20
	}
	var lines []string
	for _, r := range rejections[start:] {
		reason := strings.TrimSpace(r.Reason)
		if reason == "" {
			continue
		}
		if stem := strings.TrimSpace(r.Stem); stem != "" {
			lines = append(lines, fmt.Sprintf("- [%s]: %s", stem, reason))
		} else {
			lines = append(lines, "- "+reason)
		}
	}
	return strings.Join(lines, "\n")
}

func askForQuestions(ctx context.Context, chat Chat, content, system string) ([]Question, []ExamRejection, error) {
	allRejections := []ExamRejection{}
	callCtx := WithCallProfile(ctx, CallProfile{
		Stage:       "exam_generate",
		JSONMode:    true,
		CacheSystem: true,
	})
	for attempt := 1; attempt <= examAttempts; attempt++ {
		askContent := content
		if attempt > 1 && len(allRejections) > 0 {
			askContent = content + "\n\n## Erros de validação da tentativa anterior (corrija)\n\n" + formatRejections(allRejections)
		}
		raw, err := chat(callCtx, askContent, system, longReply)
		if err != nil {
			return nil, allRejections, err
		}
		questions, rejections := validateQuestionsDetailed(extractQuestions(raw), 5)
		allRejections = append(allRejections, rejections...)
		if len(questions) > 0 {
			return questions, allRejections, nil
		}
	}
	return []Question{}, allRejections, nil
}

func replenishRoom(missing int) string {
	return fmt.Sprintf("\n## REPOSIÇÃO DE QUESTÕES FALTANTES\nA prova precisa de mais %d %s válidas para atingir o mínimo necessário. Crie %d %s NOVAS (no lugar da faixa anterior), sem repetir nem parafrasear os enunciados já aprovados listados no conteúdo e corrigindo rigorosamente os problemas apontados na lista de rejeições anteriores.", missing, questionsWord(missing), missing, questionsWord(missing))
}

func buildReplenishContent(baseContent string, acceptedStems []string, rejections []ExamRejection) string {
	var b strings.Builder
	b.WriteString(baseContent)
	if len(acceptedStems) > 0 {
		b.WriteString("\n\n## Enunciados já aprovados (NÃO repita nem parafraseie)\n\n")
		for _, stem := range acceptedStems {
			b.WriteString("- ")
			b.WriteString(stem)
			b.WriteByte('\n')
		}
	}
	if formatted := formatRejections(rejections); formatted != "" {
		b.WriteString("\n\n## Motivos de rejeição anteriores (corrija estes defeitos nas novas questões)\n\n")
		b.WriteString(formatted)
	}
	return b.String()
}

func questionsWord(count int) string {
	if count == 1 {
		return "questão"
	}
	return "questões"
}

func webRoom(found int) string {
	most := examMax - found
	least := max(1, examMin-found)
	span := fmt.Sprintf("de %d a %d", least, most)
	if least == most {
		span = strconv.Itoa(most)
	}
	real := "questões reais tiradas"
	if found == 1 {
		real = "questão real tirada"
	}
	return fmt.Sprintf("\n## QUESTÕES DA WEB\nA prova já tem %d %s da web (listadas no fim do conteúdo). Crie só as que faltam: %s %s, no lugar de \"de %d a %d\", variando os formatos sem precisar usar todos. Não repita o que as da web já perguntam.", found, real, span, questionsWord(most), examMin, examMax)
}

// WebOutcome is what the web gave the Prova: how many questions and the line that tells the person.
type WebOutcome struct {
	Found int    `json:"found"`
	Note  string `json:"note"`
}

// WebSearch asks the Questões da web model; nil: none can search.
type WebSearch func(ctx context.Context, subject string) (string, error)

// WebQuestions are the real exam questions the web model found, each with its source; it never fails the Prova (only a cancel).
func WebQuestions(ctx context.Context, search WebSearch, cannot, subject string) ([]Question, WebOutcome, error) {
	none := func(note string) ([]Question, WebOutcome, error) {
		return []Question{}, WebOutcome{Found: 0, Note: note}, nil
	}
	if cannot != "" {
		return none(cannot)
	}
	if search == nil {
		return none(noWebModel)
	}
	raw, err := search(ctx, subject)
	if err != nil {
		if cancelled(ctx, err) {
			return nil, WebOutcome{}, err
		}
		return none("Sem questões da web: a pesquisa falhou (" + strings.TrimSuffix(strings.TrimSpace(err.Error()), ".") + "). " + onlyAI)
	}
	sourced := []any{}
	for _, item := range extractQuestions(raw) {
		row, ok := item.(map[string]any)
		source, isText := row["fonte"].(string)
		if !ok || !isText || !webSource.MatchString(strings.TrimSpace(source)) {
			continue
		}
		copied := map[string]any{}
		for key, value := range row {
			copied[key] = value
		}
		copied["fonte"] = strings.TrimSpace(source)
		sourced = append(sourced, copied)
	}
	questions := ValidateQuestions(sourced, 4)
	if len(questions) == 0 {
		return none("Sem questões da web: a pesquisa não achou questões reais sobre o assunto. " + onlyAI)
	}
	came := "questões vieram"
	if len(questions) == 1 {
		came = "questão veio"
	}
	return questions, WebOutcome{Found: len(questions), Note: fmt.Sprintf("%d %s da web, cada uma com a fonte.", len(questions), came)}, nil
}

// Wrong is a question the person got wrong (WrongQuestion).
type Wrong struct {
	Statement   string `json:"enunciado"`
	Explanation string `json:"explicacao"`
}

// Questions are the questions of a Prova of the note (generateQuestions): the material prepared (skipped for short notes,
// parallelized across all sections for very long notes), the web's real questions first (in parallel with prep when applicable),
// the AI writing the rest, reviewed in parallel batches against the source material, replenished if below minCount, and finished.
func Questions(ctx context.Context, chat Chat, markdown, title, fileType string, wrong []Wrong, search WebSearch, cannotSearch, instruction string) ([]Question, WebOutcome, error) {
	trimmed := strings.TrimSpace(markdown)
	sourceRunes := len([]rune(trimmed))
	needsPrep := sourceRunes > shortExamRunes
	adaptive := len(wrong) > 0

	var (
		prep    string
		prepErr error
		found   []Question
		outcome WebOutcome
		webErr  error
	)

	if needsPrep && search != nil && cannotSearch == "" && !adaptive {
		parCtx, cancel := context.WithCancel(ctx)
		defer cancel()
		var wg sync.WaitGroup
		wg.Add(2)
		go func() {
			defer wg.Done()
			prep, prepErr = prepareExamMaterial(parCtx, chat, title, trimmed)
			if prepErr != nil {
				cancel()
			}
		}()
		go func() {
			defer wg.Done()
			found, outcome, webErr = WebQuestions(parCtx, search, cannotSearch, webSearchSubject(title, trimmed))
		}()
		wg.Wait()
		if prepErr != nil {
			return nil, WebOutcome{}, prepErr
		}
		if webErr != nil {
			return nil, outcome, webErr
		}
	} else {
		prep, prepErr = prepareExamMaterial(ctx, chat, title, trimmed)
		if prepErr != nil {
			return nil, WebOutcome{}, prepErr
		}
		found, outcome, webErr = WebQuestions(ctx, search, cannotSearch, "# "+title+"\n\n"+prep)
		if webErr != nil {
			return nil, outcome, webErr
		}
	}

	if len(found) >= examMax {
		return FinishQuestions(found, nil), outcome, nil
	}

	subject := "# " + title + "\n\n" + prep
	baseContent := subject
	if adaptive {
		raw, _ := marshalPlain(wrong)
		baseContent += "\n\n## Questões que a pessoa errou\n\n" + raw
	}

	content := baseContent
	baseSystem := ExamPrompt(fileType, adaptive)
	system := baseSystem
	if len(found) > 0 {
		statements := []any{}
		for _, question := range found {
			statements = append(statements, question["enunciado"])
		}
		raw, _ := marshalPlain(statements)
		content += "\n\n## Questões da web que já estão na prova\n\n" + raw
		system += webRoom(len(found))
	}

	seenStems := map[string]bool{}
	acceptedStems := []string{}
	recordStem := func(q Question) {
		stem := strings.TrimSpace(jsText(q["enunciado"]))
		if norm := normalizeStem(stem); norm != "" {
			seenStems[norm] = true
			acceptedStems = append(acceptedStems, stem)
		}
	}
	for _, q := range found {
		recordStem(q)
	}

	validAI := []Question{}
	rejections := []ExamRejection{}

	reviewAndAccept := func(candidates []Question, maxAdd int, dedupe bool) error {
		if len(candidates) == 0 {
			return nil
		}
		reviewed, reviewRejs, err := ReviewQuestionsWithSource(ctx, chat, subject, candidates)
		if err != nil {
			return err
		}
		rejections = append(rejections, reviewRejs...)

		items := make([]any, len(reviewed))
		for i, question := range reviewed {
			items[i] = question
		}
		checked, postRejs := validateQuestionsDetailed(items, 5)
		rejections = append(rejections, postRejs...)

		added := 0
		for _, question := range checked {
			if diagErr := checkDiagramValid(question); diagErr != "" {
				rejections = append(rejections, ExamRejection{
					Stem:   strings.TrimSpace(jsText(question["enunciado"])),
					Reason: diagErr,
				})
				continue
			}
			stem := strings.TrimSpace(jsText(question["enunciado"]))
			norm := normalizeStem(stem)
			if dedupe && norm != "" && seenStems[norm] {
				rejections = append(rejections, ExamRejection{
					Stem:   stem,
					Reason: "enunciado repetido de questão já aprovada",
				})
				continue
			}
			delete(question, "fonte")
			if maxAdd > 0 && added >= maxAdd {
				break
			}
			validAI = append(validAI, question)
			recordStem(question)
			added++
		}
		return nil
	}

	asked, askRejs, err := askForQuestions(ctx, chat, WithInstruction(content, instruction), system)
	if err != nil {
		return nil, outcome, err
	}
	rejections = append(rejections, askRejs...)
	if err := reviewAndAccept(asked, 0, false); err != nil {
		return nil, outcome, err
	}

	minCount := examMinCount(sourceRunes, adaptive)
	maxTotal := examMax
	if adaptive {
		maxTotal = reforcoMax
	}
	if maxTotal < minCount {
		maxTotal = minCount
	}

	for round := 1; round <= examReplenishRounds && len(found)+len(validAI) < minCount; round++ {
		missing := minCount - (len(found) + len(validAI))
		repContent := WithInstruction(buildReplenishContent(baseContent, acceptedStems, rejections), instruction)
		repSystem := baseSystem + replenishRoom(missing)
		repCtx := WithCallProfile(ctx, CallProfile{
			Stage:       "exam_replenish",
			JSONMode:    true,
			CacheSystem: true,
		})
		raw, err := chat(repCtx, repContent, repSystem, longReply)
		if err != nil {
			return nil, outcome, err
		}
		candidates, valRejs := validateQuestionsDetailed(extractQuestions(raw), 5)
		rejections = append(rejections, valRejs...)

		fresh := make([]Question, 0, len(candidates))
		for _, q := range candidates {
			stem := strings.TrimSpace(jsText(q["enunciado"]))
			if norm := normalizeStem(stem); norm != "" && seenStems[norm] {
				rejections = append(rejections, ExamRejection{
					Stem:   stem,
					Reason: "enunciado repetido de questão já aprovada",
				})
				continue
			}
			fresh = append(fresh, q)
		}
		roomLeft := max(missing, maxTotal-(len(found)+len(validAI)))
		if err := reviewAndAccept(fresh, roomLeft, true); err != nil {
			return nil, outcome, err
		}
	}

	return FinishQuestions(append(found, validAI...), nil), outcome, nil
}
