package generate

import (
	"context"
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/regyeduardo/study-helper/api/internal/transcribe"
)

// PartOrder is the order of the parts of the Ata; PartLabel their titles.
var (
	PartOrder = []string{"resumo", "tarefas", "perguntas", "linha", "um-a-um"}
	PartLabel = map[string]string{"resumo": "Resumo", "tarefas": "Levantamento de tarefas", "perguntas": "Perguntas em aberto", "linha": "Linha do tempo", "um-a-um": "1:1"}
	partNames = map[string]string{"resumo": "RESUMO", "perguntas": "PERGUNTAS", "linha": "LINHA_DO_TEMPO", "um-a-um": "UM_A_UM"}
)

const markBefore = 15.0

// ChosenParts are the parts checked, in the Ata's order.
func ChosenParts(parts []string) []string {
	out := []string{}
	for _, part := range PartOrder {
		for _, asked := range parts {
			if asked == part {
				out = append(out, part)
				break
			}
		}
	}
	return out
}

// documentNames: never "Você" or "Falante N" in a document.
func documentNames(rec transcribe.Recording) transcribe.Recording {
	speakers := make([]transcribe.Speaker, len(rec.Speakers))
	for i, s := range rec.Speakers {
		switch {
		case s.ID == microphoneID && s.Name == "Você":
			s.Name = "Quem gravou"
		case participantRe.MatchString(s.Name):
			s.Name = fmt.Sprintf("Participante %d", i+1)
		}
		speakers[i] = s
	}
	rec.Speakers = speakers
	return rec
}

var (
	codeFence     = regexp.MustCompile("(?m)^```(markdown)?\\s*$")
	fitLine       = regexp.MustCompile(`(?i)^>\s*Encaixe:`)
	headingLine   = regexp.MustCompile(`^(#{1,5})\s+(.*)$`)
	printMark     = regexp.MustCompile(`\{\{\s*print\s+(\d{1,3}):(\d{2})\s*\|\s*([^}]+?)\s*\}\}`)
	threeLines    = regexp.MustCompile(`\n{3,}`)
	modelFence    = regexp.MustCompile("(?m)^```(markdown|md)?\\s*$")
	modelMoment   = regexp.MustCompile(`\[▸\s*([^\]]*)\](\(#t=\d+\))?`)
	imageMark     = regexp.MustCompile(`[ \t]*\{\{img:([^}]+)\}\}[ \t]*`)
	titleLine     = regexp.MustCompile(`(?m)^#\s+(.+)$`)
	maxPartPrints = 5
)

// shapePart: "# T" becomes the title, "## X" becomes "### X", and the prints asked become "{{img:NAME}}" (summary.ts).
func shapePart(raw, part string) (string, string, []PrintRequest) {
	title := ""
	prints := []PrintRequest{}
	out := []string{}
	for _, line := range strings.Split(codeFence.ReplaceAllString(thinking.ReplaceAllString(raw, ""), ""), "\n") {
		if fitLine.MatchString(line) {
			continue
		}
		if heading := headingLine.FindStringSubmatch(line); heading != nil {
			if len(heading[1]) == 1 {
				if title == "" {
					title = strings.TrimSpace(heading[2])
				}
				continue
			}
			out = append(out, strings.Repeat("#", min(6, len(heading[1])+1))+" "+heading[2])
			continue
		}
		out = append(out, line)
	}
	body := printMark.ReplaceAllStringFunc(strings.Join(out, "\n"), func(all string) string {
		found := printMark.FindStringSubmatch(all)
		if len(prints) >= maxPartPrints {
			return ""
		}
		mm, _ := strconv.Atoi(found[1])
		ss, _ := strconv.Atoi(found[2])
		name := fmt.Sprintf("%s-%d.jpg", part, len(prints)+1)
		what := strings.TrimSpace(found[3])
		prints = append(prints, PrintRequest{Name: name, At: float64(mm*60 + ss), Marcar: what, Legenda: what})
		return "{{img:" + name + "}}"
	})
	body = strings.TrimSpace(threeLines.ReplaceAllString(body, "\n\n"))
	return body + "\n", title, prints
}

func writePart(ctx context.Context, part string, m Material, c Context, ai AtaAI) (string, string, []PrintRequest, error) {
	dur := 0.0
	if n := len(m.Recording.Blocks); n > 0 {
		dur = m.Recording.Blocks[n-1].End
	}
	sys := ataPartSystemFor(part, dur)
	contexto := strings.TrimSpace(c.ContextoGeral)
	if contexto == "" {
		contexto = "Escreva esta parte da ata conforme as instruções."
	}
	user := "ETAPA 2 — REDAÇÃO DA ATA.\n\n" + sys + "\n\n--- CONTEXTO E ESTADO FINAL RESOLVIDO ---\n" + contexto
	raw, err := ai.Text(ctx, "write", ataSharedSystem, user, TextOptions{
		Max:             6000,
		SharedPrefix:    m.SharedContext(),
		CacheSystem:     true,
		ReasoningEffort: "low",
	})
	if err != nil {
		return "", "", nil, err
	}
	markdown, title, prints := shapePart(raw, part)
	return markdown, title, prints, nil
}

// modelDocument is the model's answer without thinking or fences; the minutes as the method writes them, "[mm:ss]".
func modelDocument(raw string) string {
	out := modelFence.ReplaceAllString(thinking.ReplaceAllString(raw, ""), "")
	out = modelMoment.ReplaceAllString(out, "[$1]")
	return strings.TrimSpace(threeLines.ReplaceAllString(out, "\n\n")) + "\n"
}

// MarkedMoment is a mark of the recording (`recording.marks`).
type MarkedMoment struct {
	ID   string  `json:"id"`
	At   float64 `json:"at"`
	Kind string  `json:"kind"`
	Text string  `json:"text"`
}

func marksBlock(marks []MarkedMoment, blocks []Speech, seen map[string]string) string {
	if len(marks) == 0 {
		return ""
	}
	sorted := append([]MarkedMoment(nil), marks...)
	sort.SliceStable(sorted, func(i, j int) bool { return sorted[i].At < sorted[j].At })
	lines := []string{}
	for _, mark := range sorted {
		near := []string{}
		for _, b := range blocks {
			if b.End >= mark.At-markBefore && b.At <= mark.At+3 {
				near = append(near, b.Who+`: "`+short(b.Text, 160)+`"`)
			}
		}
		near = near[max(0, len(near)-2):]
		note := oneLine(mark.Text)
		head := "- [▸ " + mmss(mark.At) + "] Marcação sem nota"
		if note != "" {
			head = "- [▸ " + mmss(mark.At) + "] **" + note + "**"
		}
		items := []string{head}
		if screen, ok := seen[mark.ID]; ok {
			items = append(items, "Na tela: "+screen)
		}
		if len(near) > 0 {
			items = append(items, "Falando: "+strings.Join(near, " "))
		}
		lines = append(lines, strings.Join(items, " · "))
	}
	return "## Marcados durante a gravação\n\n" + strings.Join(lines, "\n") + "\n"
}

// AtaRequest is what the Ata is made of.
type AtaRequest struct {
	Recording   transcribe.Recording
	Marks       []MarkedMoment
	Parts       []string
	Model       string
	StartedAt   time.Time
	Instruction string
	Progress    func(string)
	// ExactTerms are the terms read on the screen with certainty (the OCR of the recording).
	ExactTerms []string
	// Screen: the screen read by its kept stills ("Transcrição + quadros do vídeo", ata_screen.go); nil, from the transcription alone.
	Screen *AtaScreen
	// OnStream, when set, receives progressive markdown snapshots while writing the Ata (Spec 010 US1).
	OnStream func(phase, markdown string, doneParts, totalParts int)
}

// AtaResult is the Ata written.
type AtaResult struct {
	Markdown string
	Title    string
	Stages   []transcribe.Stage
	// With the screen: the recording with newly named voices, plus unified screen summaries to cache on the media note.
	Images           []AtaImage
	Recording        transcribe.Recording
	Renamed          bool
	ScreenSummary    []transcribe.ScreenSummaryItem
	ScreenTerms      []string
	ScreenVisionDone bool
}

type partResult struct {
	markdown, title string
	prints          []PrintRequest
}

// BuildAta writes the Ata (buildAta) from the transcription: the context and glossary, then each part checked at once (a part that
// fails says so in its place and never takes the others down), or ONE document in the skeleton of a "Modelo da ata".
func BuildAta(ctx context.Context, request AtaRequest, ai AtaAI) (AtaResult, error) {
	parts := []string{}
	if request.Model == "" {
		parts = ChosenParts(request.Parts)
		if len(parts) == 0 {
			return AtaResult{}, fmt.Errorf("Marque ao menos uma parte da ata.")
		}
	}
	progress := request.Progress
	if progress == nil {
		progress = func(string) {}
	}
	stages := []transcribe.Stage{}
	var stageMu sync.Mutex
	run := func(name string, work func() error) error {
		started := time.Now()
		err := work()
		stageMu.Lock()
		stages = append(stages, transcribe.Stage{Name: name, MS: time.Since(started).Milliseconds()})
		stageMu.Unlock()
		return err
	}
	// the screen chosen: the voices by the tiles, the screen read, or (strict) nothing written (ata_screen.go)
	seen := ataScreenRead{ai: ai, recording: request.Recording, reading: screenReading{exact: request.ExactTerms, marked: map[string]string{}}}
	if request.Screen != nil {
		var err error
		if seen, err = readAtaScreen(ctx, request, ai, progress, run); err != nil {
			return AtaResult{}, err
		}
		ai = seen.ai
	}
	voices := documentNames(seen.recording)
	// Spec 010 US2 (FR-023): deterministic vocative/response speaker verification (cost = 0)
	voices, speakerNotes := ResolveSpeakersByVocatives(voices, personNames(seen.reading.exact))
	speech := []string{}
	for _, b := range voices.Blocks {
		speech = append(speech, b.Text)
	}
	durationSec := 0.0
	if n := len(voices.Blocks); n > 0 {
		durationSec = voices.Blocks[n-1].End
	}
	heard := MeetingMaterial(voices, request.StartedAt, seen.reading.groups, termsForGlossary(seen.reading.exact, strings.Join(speech, "\n")))
	material := heard
	if len(speakerNotes) > 0 {
		material.Dados += "\n\nAVISOS DE IDENTIFICAÇÃO DE FALANTES (conferência por vocativos):\n- " + strings.Join(speakerNotes, "\n- ")
	}
	material.Dados = WithInstruction(material.Dados, request.Instruction)
	progress("Entendendo a reunião: contexto e glossário")
	var c Context
	if err := run("Contexto e glossário", func() (err error) { c, err = UnderstandMeeting(ctx, material, ai); return }); err != nil {
		return AtaResult{}, err
	}
	names := append([]string{}, material.People...)
	for _, p := range listOfJSON(c.Brief["pessoas"]) {
		names = append(names, jsText(coalesce(p["nome"], "")))
	}
	names = append(names, personNames(seen.reading.exact)...)
	marked := LinkMoments(marksBlock(request.Marks, material.Blocks, seen.reading.marked))
	if request.Model != "" {
		name, prompt, ok := AtaModel(request.Model)
		if !ok {
			return AtaResult{}, fmt.Errorf("modelo da ata desconhecido: %s", request.Model)
		}
		progress("Escrevendo a ata no modelo " + name)
		contexto := strings.TrimSpace(c.ContextoGeral)
		if contexto == "" {
			contexto = "Escreva a ata completa conforme as instruções."
		}
		var raw string
		if err := run("Modelo: "+name, func() (err error) {
			sys := ataModelSystemFor(prompt, durationSec)
			user := "ETAPA 2 — REDAÇÃO DA ATA.\n\n" + sys + "\n\n--- CONTEXTO E ESTADO FINAL RESOLVIDO ---\n" + contexto
			opts := TextOptions{
				Max:             8000,
				SharedPrefix:    material.SharedContext(),
				CacheSystem:     true,
				ReasoningEffort: "low",
			}
			if streamer, ok := ai.(StreamingAtaAI); ok && request.OnStream != nil {
				var acc strings.Builder
				raw, err = streamer.StreamText(ctx, "write", ataSharedSystem, user, opts, func(delta string) {
					acc.WriteString(delta)
					request.OnStream("writing", modelDocument(acc.String()), 0, 1)
				})
				return
			}
			raw, err = ai.Text(ctx, "write", ataSharedSystem, user, opts)
			return
		}); err != nil {
			return AtaResult{}, err
		}
		doc := modelDocument(raw)
		// Spec 010 US2: deterministic hard exclusion of closed/discarded items from pending sections,
		// citation alignment verification, and zero-omission coverage check (max 1 surgical supplement).
		closedItems := ExtractClosedItems(c.Timeline)
		doc = FilterClosedBulletsInMarkdown(doc, closedItems)
		doc = VerifyAtaCitations(doc, voices)
		if missing := AuditCoverage(c.Timeline, doc); len(missing) > 0 {
			supPrompt := "A ata abaixo omitiu os seguintes itens críticos confirmados no ESTADO FINAL:\n- " + strings.Join(missing, "\n- ") + "\n\nDevolva SOMENTE os bullets adicionais prontos em Markdown para anexar na seção apropriada, preservando [mm:ss] e sem repetir o que já está na ata."
			if extra, supErr := ai.Text(ctx, "write", "Você complementa uma ata de reunião apenas com os itens críticos omitidos, em português brasileiro, sem reescrever o restante.", supPrompt, TextOptions{Max: 1500}); supErr == nil {
				extraClean := strings.TrimSpace(modelDocument(extra))
				if extraClean != "" {
					doc = strings.TrimSpace(doc) + "\n\n## Itens adicionais confirmados\n\n" + VerifyAtaCitations(extraClean, voices) + "\n"
				}
			}
		}
		if marked != "" {
			doc += "\n" + marked
		}
		markdown := AccentNames(doc, names)
		title := ""
		if found := titleLine.FindStringSubmatch(markdown); found != nil {
			title = strings.TrimSpace(found[1])
		}
		if title == "" {
			title = orEmpty(c.Brief["assunto"])
		}
		if title == "" {
			title = "Reunião"
		}
		return AtaResult{
			Markdown:         markdown,
			Title:            title,
			Stages:           stages,
			Images:           []AtaImage{},
			Recording:        seen.recording,
			Renamed:          seen.renamed,
			ScreenSummary:    seen.summary,
			ScreenTerms:      seen.reading.exact,
			ScreenVisionDone: seen.visionDone,
		}, nil
	}
	written := map[string]partResult{}
	var mu sync.Mutex
	errs := make([]error, len(parts))
	var wg sync.WaitGroup
	for index, part := range parts {
		wg.Add(1)
		go func(index int, part string) {
			defer wg.Done()
			var result partResult
			err := run(PartLabel[part], func() error {
				if part == "tarefas" {
					markdown, title, prints, err := BuildTasks(ctx, material, c, ai, seen.look, progress)
					result = partResult{markdown, title, prints}
					return err
				}
				progress("Escrevendo: " + PartLabel[part])
				markdown, title, prints, err := writePart(ctx, part, material, c, ai)
				result = partResult{markdown, title, prints}
				return err
			})
			if err != nil {
				if cancelled(ctx, err) {
					errs[index] = err
					return
				}
				why := strings.TrimSuffix(err.Error(), ".") + "."
				result = partResult{markdown: "> Esta parte não saiu: " + why + ` Use "Refazer a Ata" para tentar de novo.` + "\n"}
			}
			mu.Lock()
			written[part] = result
			if request.OnStream != nil {
				doneCount := len(written)
				previewTitle := written["tarefas"].title
				if previewTitle == "" {
					previewTitle = written["resumo"].title
				}
				if previewTitle == "" {
					previewTitle = orEmpty(c.Brief["assunto"])
				}
				if previewTitle == "" {
					previewTitle = "Reunião"
				}
				pHeader := material.Participants
				if pHeader == "" {
					pHeader = "não identificados"
				}
				previewLines := []string{"> Participantes: " + pHeader + ".", "", "# " + previewTitle, ""}
				for _, p := range parts {
					if r, ready := written[p]; ready {
						body := strings.TrimSpace(r.markdown)
						if body == "" {
							body = "Não apareceu na reunião."
						}
						previewLines = append(previewLines, "## "+PartLabel[p], "", body, "")
					} else {
						previewLines = append(previewLines, "## "+PartLabel[p], "", "_Escrevendo "+PartLabel[p]+"…_", "")
					}
				}
				request.OnStream("writing", strings.TrimSpace(strings.Join(previewLines, "\n"))+"\n", doneCount, len(parts))
			}
			mu.Unlock()
		}(index, part)
	}
	wg.Wait()
	for _, err := range errs {
		if err != nil {
			return AtaResult{}, err
		}
	}
	title := written["tarefas"].title
	if title == "" {
		title = written["resumo"].title
	}
	if title == "" {
		title = orEmpty(c.Brief["assunto"])
	}
	if title == "" {
		title = "Reunião"
	}
	participants := material.Participants
	if participants == "" {
		participants = "não identificados"
	}
	out := []string{"> Participantes: " + participants + ".", "", "# " + title, ""}
	for _, part := range parts {
		body := strings.TrimSpace(written[part].markdown)
		if _, ok := written[part]; !ok {
			body = "Não apareceu na reunião."
		}
		out = append(out, "## "+PartLabel[part], "", body, "")
	}
	if marked != "" {
		out = append(out, marked)
	}
	// Automatic marked prints (MARCAR) are disabled to keep Ata fast and budgeted; strip any residual print markers.
	requests := []PrintRequest{}
	for _, part := range parts {
		requests = append(requests, written[part].prints...)
	}
	images := map[string]AtaImage{}
	markdown := threeLines.ReplaceAllString(placePrints(strings.Join(out, "\n"), requests, images), "\n\n")
	markdown = FilterClosedBulletsInMarkdown(markdown, ExtractClosedItems(c.Timeline))
	markdown = VerifyAtaCitations(markdown, voices)
	markdown = AccentNames(LinkMoments(markdown), names)
	return AtaResult{
		Markdown:         strings.TrimSpace(markdown) + "\n",
		Title:            title,
		Stages:           stages,
		Images:           []AtaImage{},
		Recording:        seen.recording,
		Renamed:          seen.renamed,
		ScreenSummary:    seen.summary,
		ScreenTerms:      seen.reading.exact,
		ScreenVisionDone: seen.visionDone,
	}, nil
}

func termsForGlossary(exact []string, speech string) string {
	return transcribe.TermsForGlossary(exact, speech)
}

var personWord = regexp.MustCompile(`^\p{Lu}\p{Ll}+$`)

// personNames are the exact terms that look like a person's name ("Natália Lenza"): they fix the accents in the Ata.
func personNames(exact []string) []string {
	out := []string{}
	for _, term := range exact {
		words := strings.Split(term, " ")
		if len(words) < 2 || len(words) > 4 {
			continue
		}
		ok := true
		for _, word := range words {
			if !personWord.MatchString(word) && !nameConnectors[word] {
				ok = false
			}
		}
		if ok {
			out = append(out, term)
		}
	}
	return out
}

var nameConnectors = map[string]bool{"de": true, "da": true, "do": true, "dos": true, "das": true, "e": true, "a": true}
