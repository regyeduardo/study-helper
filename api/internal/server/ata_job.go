package server

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"regexp"
	"strconv"
	"sync"
	"time"

	"github.com/regyeduardo/study-helper/api/internal/generate"
	"github.com/regyeduardo/study-helper/api/internal/transcribe"
)

// T207: the Ata by steps in Go (src/stores/jobs.ts, generateAta): from the transcription, with the model of each step; saved as the
// app saves it (a note "Ata: <nome>", its document with the parts and how it was made). The media to the AI is in
// media_jobs.go, and the screen read by the frames in ata_screen_job.go.

// ataModels are the models picked for the steps of the Ata (AtaModels).
type ataModels struct {
	Model   string `json:"model"`
	Video   string `json:"video"`
	Context string `json:"context"`
	Write   string `json:"write"`
}

var passStep = map[string]string{"context": "contexto", "candidates": "tarefas", "review": "revisar", "pending": "semdono", "write": "escrever"}

const ataTemperature = 0.2

// serverAtaAI is the AI of the Ata on the server (appAi): each text pass with the model of its step, retried when it fails or answers
// empty.
type serverAtaAI struct {
	srv    *Server
	chosen ataModels
	mu     sync.Mutex
	used   map[string]string
	cost   float64
}

func (a *serverAtaAI) HasVision() bool { return false }

func (a *serverAtaAI) uidFor(pass string) string {
	choice := a.srv.aiChoice()
	picked := a.chosen.Write
	if pass == "context" {
		picked = a.chosen.Context
	}
	if provider, _ := choice.target(picked); provider != "" {
		return picked
	}
	if own := choice.Steps[passStep[pass]]; own != "" {
		if provider, _ := choice.target(own); provider != "" {
			return own
		}
	}
	if provider, _ := choice.target(a.chosen.Model); provider != "" {
		return a.chosen.Model
	}
	return choice.uidFor("ata", "estudo")
}

var (
	reasoning     = regexp.MustCompile(`(?i)flash|qwen|mimo|reason|think|r1|gpt-5|gpt-6|\bo[134](?:\b|-)|gemini-2\.5|gemini-3|deepseek-v4|sonnet-4|opus-4`)
	ataRetryDelay = 3 * time.Second
)

const (
	maxAtaTokens       = 65536
	maxAtaVisionTokens = 32768
)

func (a *serverAtaAI) Text(ctx context.Context, pass, system, user string, o generate.TextOptions) (string, error) {
	use := passStep[pass]
	if use == "" {
		use = "ata"
	}
	pick := a.uidFor(pass)
	chain := a.srv.ResolveFallbackChain(use, pick)
	if len(chain) == 0 {
		return "", errors.New("nenhum modelo de IA do servidor escreve a ata: escolha um em Configurações › Inteligência artificial")
	}
	maxTokens := o.Max
	if maxTokens <= 0 {
		maxTokens = 6000
	}
	if reasoning.MatchString(chain[0].Model) {
		maxTokens = min(maxAtaTokens, maxTokens*2)
	}
	temperature := ataTemperature
	if o.Temperature != nil {
		temperature = *o.Temperature
	}
	opts := transcribe.AskOptions{
		MaxTokens:       maxTokens,
		Temperature:     &temperature,
		JSONMode:        o.JSON,
		JSONSchema:      o.JSONSchema,
		CacheSystem:     o.CacheSystem || o.SharedPrefix != "",
		SharedPrefix:    o.SharedPrefix,
		ReasoningEffort: o.ReasoningEffort,
	}
	validate := func(text string, _ transcribe.Usage) error {
		if o.JSON && generate.JSONIn(text) == nil {
			return errors.New("A IA respondeu vazio ou sem JSON legível.")
		}
		return nil
	}
	// Single-layer HTTP retries + truncation doubling + hybrid fallback + metrics inside AskWithFallback (Spec 009 FR-025/026/028)
	text, usage, _, err := a.srv.AskWithFallback(withStage(ctx, "ata_"+pass), use, pick, user, system, opts, validate)
	if err != nil {
		return "", err
	}
	a.mu.Lock()
	a.used[pass] = usage.Model
	a.cost += usage.Cost
	a.mu.Unlock()
	return text, nil
}

// StreamText streams an Ata pass progressively via StreamWithFallback (Spec 010 US1).
func (a *serverAtaAI) StreamText(ctx context.Context, pass, system, user string, o generate.TextOptions, onDelta func(string)) (string, error) {
	use := passStep[pass]
	if use == "" {
		use = "ata"
	}
	pick := a.uidFor(pass)
	chain := a.srv.ResolveFallbackChain(use, pick)
	if len(chain) == 0 {
		return "", errors.New("nenhum modelo de IA do servidor escreve a ata: escolha um em Configurações › Inteligência artificial")
	}
	maxTokens := o.Max
	if maxTokens <= 0 {
		maxTokens = 6000
	}
	if reasoning.MatchString(chain[0].Model) {
		maxTokens = min(maxAtaTokens, maxTokens*2)
	}
	temperature := ataTemperature
	if o.Temperature != nil {
		temperature = *o.Temperature
	}
	opts := transcribe.AskOptions{
		MaxTokens:       maxTokens,
		Temperature:     &temperature,
		JSONMode:        o.JSON,
		JSONSchema:      o.JSONSchema,
		CacheSystem:     o.CacheSystem || o.SharedPrefix != "",
		SharedPrefix:    o.SharedPrefix,
		ReasoningEffort: o.ReasoningEffort,
	}
	text, usage, _, err := a.srv.StreamWithFallback(withStage(ctx, "ata_"+pass), use, pick, user, system, opts, onDelta, nil)
	if err != nil {
		return "", err
	}
	a.mu.Lock()
	a.used[pass] = usage.Model
	a.cost += usage.Cost
	a.mu.Unlock()
	return text, nil
}

func (a *serverAtaAI) See(context.Context, []string, string, int) (string, error) {
	return "", errors.New("sem leitura da tela nesta ata")
}

func (a *serverAtaAI) Models() map[string]string {
	a.mu.Lock()
	defer a.mu.Unlock()
	out := map[string]string{}
	for k, v := range a.used {
		out[k] = v
	}
	return out
}

func (a *serverAtaAI) Cost() *float64 {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.cost <= 0 {
		return nil
	}
	value := math.Round(a.cost*10000) / 10000
	return &value
}

var meetingName = regexp.MustCompile(`(\d{2})-(\d{2})-(\d{4}),?\s+(\d{2})-(\d{2})`)

// meetingStart is when the meeting started: from the recording's name, else the note's creation minus its length.
func meetingStart(row *libraryRow, meta map[string]any) time.Time {
	origin, _ := meta["origin"].(map[string]any)
	name, _ := origin["name"].(string)
	if name == "" {
		name = row.Name
	}
	if found := meetingName.FindStringSubmatch(name); found != nil {
		day, _ := strconv.Atoi(found[1])
		month, _ := strconv.Atoi(found[2])
		year, _ := strconv.Atoi(found[3])
		hour, _ := strconv.Atoi(found[4])
		minute, _ := strconv.Atoi(found[5])
		return time.Date(year, time.Month(month), day, hour, minute, 0, 0, brazil)
	}
	created, err := time.Parse(time.RFC3339Nano, row.CreatedAt)
	if err != nil {
		created = time.Now()
	}
	seconds, _ := origin["durationSeconds"].(float64)
	return created.Add(-time.Duration(seconds * float64(time.Second))).In(brazil)
}

// ataPlan is generateAta in Go when it is written from the transcription (made first when it is missing), with the screen when the person
// chose it ("quadros"); what cannot be made fails saying why.
func (srv *Server) ataPlan(ctx context.Context, userID string, args []json.RawMessage) func(ctx context.Context, start JobStart) error {
	arg := func(index int, into any) {
		if index < len(args) {
			_ = json.Unmarshal(args[index], into)
		}
	}
	var fileID, model, instruction, analyze string
	var parts []string
	var chosen ataModels
	arg(0, &fileID)
	arg(1, &parts)
	arg(2, &model)
	arg(3, &chosen)
	arg(5, &instruction)
	arg(7, &analyze)
	if model == "" && len(generate.ChosenParts(parts)) == 0 {
		return srv.refused(userID, nothingChosen)
	}
	if model != "" {
		if _, _, ok := generate.AtaModel(model); !ok {
			return srv.refused(userID, unknownAtaModel(model))
		}
	}
	source, err := findRow(srv.db, userID, fileID)
	if err != nil || source == nil || source.RemovedAt != nil {
		return srv.refused(userID, noteGone)
	}
	var meta map[string]any
	_ = json.Unmarshal(source.Meta, &meta)
	kind := mediaOf(meta)
	asked := ""
	switch kind {
	case "audio":
		asked = "transcricao"
	case "video":
		asked = analyze
	}
	// T207: the media itself to the writer ("Só o vídeo", "Transcrição + vídeo", a kept video without a choice): media_jobs.go
	if run := srv.heardAtaPlan(ctx, userID, args); run != nil {
		return run
	}
	inHand := kind != "text" && source.Media != nil && source.Media.Status == "stored" && !mediaDeclined(ctx)
	// "quadros": the transcription and the screen read by its kept stills (ata_screen_job.go)
	if !(asked == "quadros" || asked == "transcricao" || (asked == "" && !inHand)) {
		return srv.refused(userID, unknownAnalysis(asked))
	}
	var transcript struct {
		Recording *transcribe.Recording
	}
	transcript.Recording, _ = srv.readRecording(ctx, userID, source)
	// T207: a recording not yet transcribed is transcribed in Go first, in this job, as the app's transcribeNote does before the Ata
	// ("Só a transcrição": the screen not read; "quadros": read by the model of the Vídeo step, or nothing is spent)
	var first *goTranscription
	if transcript.Recording == nil || len(transcript.Recording.Blocks) == 0 {
		if (asked != "transcricao" && asked != "quadros") || !inHand {
			return srv.refused(userID, ataWithoutTranscript(kind))
		}
		read, vision := asked == "quadros", ""
		if read {
			vision = chosen.Video
		}
		if first = srv.goTranscriptionFor(userID, fileID, "", "", &read, vision); first == nil {
			return srv.refused(userID, srv.whyNotTranscribed(userID, fileID, ""))
		}
		transcript.Recording = &transcribe.Recording{}
	}
	recording := *transcript.Recording
	home := len(args) < 5 || string(args[4]) == "null" || string(args[4]) == `"home"`
	var place struct {
		FolderID *string `json:"folderId"`
		Replace  *string `json:"replace"`
	}
	if !home {
		_ = json.Unmarshal(args[4], &place)
	}
	return func(ctx context.Context, start JobStart) error {
		_, _ = srv.db.Exec(`UPDATE jobs SET device_id = ? WHERE id = ?`, serverDevice, start.ID)
		if first != nil {
			heard, err := srv.transcribeInGo(ctx, start, first)
			if err != nil {
				return err
			}
			if len(heard.Blocks) == 0 {
				return srv.jobFailed(start, userID, "Esta nota não tem transcrição, e a mídia não pôde ser transcrita.")
			}
			recording = *heard
		}
		var marks []generate.MarkedMoment
		_ = json.Unmarshal(recording.Marks, &marks)
		var replaced *libraryRow
		if place.Replace != nil {
			if row, err := findRow(srv.db, userID, *place.Replace); err == nil && row != nil && row.RemovedAt == nil {
				replaced = row
			}
		}
		at := fileID
		destination := "nota nova"
		if replaced != nil {
			at, destination = replaced.ID, `nota "`+replaced.Name+`"`
		}
		origin := source.Name
		if from, ok := meta["origin"].(map[string]any); ok {
			if name, _ := from["name"].(string); name != "" {
				origin = name
			}
		}
		activity := srv.startActivity(ctx, userID, map[string]any{"kind": "meeting", "label": "Ata: " + source.Name, "origin": origin, "destination": destination, "fileId": at})
		noteID := ""
		var isStreamActive func() bool
		fail := func(reason string) error {
			after := context.WithoutCancel(ctx)
			endStatus := "failed"
			endReason := reason
			if ctx.Err() != nil {
				endStatus = "cancelled"
				endReason = "Cancelado por você."
			}
			if noteID != "" && isStreamActive != nil && isStreamActive() {
				srv.live.endStreamWithReason(userID, noteID, start.ID, endStatus, endReason)
			}
			if noteID != "" {
				_ = srv.changeNote(userID, noteID, func(row *libraryRow, meta map[string]any) (string, bool) {
					meta["status"] = "pending"
					return row.Name, true
				})
			}
			if ctx.Err() != nil {
				srv.finishActivity(after, userID, activity, "cancelled", "Cancelado por você.")
				return ctx.Err()
			}
			srv.finishActivity(after, userID, activity, "error", reason)
			return srv.jobFailed(start, userID, reason)
		}
		ai := &serverAtaAI{srv: srv, chosen: chosen, used: map[string]string{}}
		var exact []string
		exact = recording.ScreenTerms
		// "quadros": the screen, checked before anything is written; a video without a choice, the screen when it can be read
		screen, writer, err := srv.screenOfAta(ctx, userID, fileID, kind, asked, recording, ai, func(message string) { srv.jobSays(start.ID, userID, message, nil) })
		if err != nil {
			return fail(err.Error())
		}
		// Spec 010 US1: create or mark destination Ata note as "generating" before BuildAta so the reader can follow the live stream immediately.
		if replaced != nil {
			noteID = replaced.ID
			_ = srv.changeNote(userID, noteID, func(row *libraryRow, meta map[string]any) (string, bool) {
				meta["status"] = "generating"
				return row.Name, true
			})
		} else {
			fresh, err := findRow(srv.db, userID, fileID)
			if err != nil || fresh == nil {
				return fail("A nota de origem não está mais lá.")
			}
			folderID := place.FolderID
			if home {
				if folderID, err = srv.homeFolder(userID, fresh); err != nil {
					return fail("A pasta da nota não foi feita: " + err.Error())
				}
			}
			noteID, err = srv.newNote(ctx, userID, map[string]any{"name": "Ata: " + fresh.Name, "type": "meeting", "description": "gerado de " + fresh.Name, "folderId": optional(folderID), "parentFileId": fileID, "status": "generating",
				"origin": map[string]any{"input": "text", "name": fresh.Name, "storage": "none"}}, sourceOf{})
			if err != nil {
				return fail("A ata não foi criada: " + err.Error())
			}
		}
		emitSnap, checkActive := srv.newNoteStreamer(userID, noteID, start.ID, "ata", "Escrevendo a ata")
		isStreamActive = checkActive
		done, err := generate.BuildAta(ctx, generate.AtaRequest{
			Recording:   recording,
			Marks:       marks,
			Parts:       parts,
			Model:       model,
			StartedAt:   meetingStart(source, meta),
			Instruction: instruction,
			ExactTerms:  exact,
			Screen:      screen,
			Progress:    func(message string) { srv.jobSays(start.ID, userID, message, nil) },
			OnStream:    emitSnap,
		}, writer)
		if err != nil {
			return fail(ataFailure(err))
		}
		if done.Renamed {
			if err := srv.keepTileNames(ctx, userID, fileID, done.Recording.Speakers); err != nil {
				return fail("Os nomes de quem fala não foram guardados na gravação: " + err.Error() + ".")
			}
		}
		if done.ScreenVisionDone {
			if err := srv.keepScreenReading(ctx, userID, fileID, done.ScreenSummary, done.ScreenTerms, true); err != nil {
				srv.logf("telas: %s: cache de leitura de tela não salvo: %v", fileID, err)
			}
		}
		srv.jobSays(start.ID, userID, "Salvando", nil)
		document := map[string]any{"id": generate.NewID(), "kind": "ata", "parts": []string{}, "markdown": done.Markdown, "images": done.Images, "createdAt": isoNow(srv.now()), "models": ai.Models(), "stages": done.Stages}
		madeRest := map[string]any{}
		if model != "" {
			name, _, _ := generate.AtaModel(model)
			document["ataModel"] = map[string]any{"id": model, "name": name}
			madeRest["ataModel"] = model
		} else {
			document["parts"] = generate.ChosenParts(parts)
			madeRest["parts"] = generate.ChosenParts(parts)
		}
		if cost := ai.Cost(); cost != nil {
			document["costUsd"] = *cost
		}
		made := srv.choiceOf("ata", chosen.Model, instruction)
		for k, v := range madeRest {
			made[k] = v
		}
		if kind == "video" && asked != "" {
			made["analyze"] = asked
		}
		if kind == "video" && asked != "transcricao" {
			made["steps"] = srv.stepsOf(chosen)
		}
		// the note is the Ata; its document keeps how it was made (the old map and deck of the note stay as they were)
		note, _ := findRow(srv.db, userID, noteID)
		documents := map[string]any{"documents": []any{document}, "cards": nil, "mindmap": nil}
		if note != nil {
			var kept map[string]json.RawMessage
			if json.Unmarshal([]byte(srv.readPart(ctx, userID, note, "documents")), &kept) == nil {
				if raw, ok := kept["cards"]; ok {
					documents["cards"] = raw
				}
				if raw, ok := kept["mindmap"]; ok {
					documents["mindmap"] = raw
				}
			}
		}
		body, _ := json.Marshal(documents)
		if _, err := srv.writePart(ctx, userID, noteID, "documents", body); err != nil {
			return fail("A ata não foi guardada: " + err.Error())
		}
		if _, err := srv.writePart(ctx, userID, noteID, "text", []byte(done.Markdown)); err != nil {
			return fail("A ata não foi guardada: " + err.Error())
		}
		if err := srv.changeNote(userID, noteID, func(row *libraryRow, meta map[string]any) (string, bool) {
			meta["status"], meta["made"], meta["words"], meta["readingMinutes"], meta["updated"] = "ready", made, wordCount(done.Markdown), readingMinutes(done.Markdown), srv.stamp()
			return row.Name, true
		}); err != nil {
			return fail("A ata não foi guardada: " + err.Error())
		}
		if isStreamActive != nil && isStreamActive() {
			srv.live.endStreamWithReason(userID, noteID, start.ID, "done", "")
		}
		srv.finishActivity(ctx, userID, activity, "done", "Ata pronta.")
		result, _ := json.Marshal(noteID)
		srv.logf("jobs: %s Ata no Go: %v", start.ID, ai.Models())
		srv.jobEnds(start.ID, userID, `state = 'done', result = ?, fraction = 1, stage = ?, last_progress = ?, stalled_since = NULL`, string(result), "Pronta e salva na Biblioteca.", "Pronta e salva na Biblioteca.")
		return nil
	}
}
