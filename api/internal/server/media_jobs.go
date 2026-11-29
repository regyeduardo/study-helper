package server

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"strings"
	"time"

	"github.com/regyeduardo/study-helper/api/internal/generate"
	"github.com/regyeduardo/study-helper/api/internal/prompts"
	"github.com/regyeduardo/study-helper/api/internal/transcribe"
)

// T207 ("a mídia direto à IA"; FR-046, FR-084): the media of a video straight to the writer, in Go. As the app does it (src/stores/jobs.ts:
// entryMedia, directMedia, hearsAudio; src/lib/generation/from-media.ts): of a video, "Só o vídeo" (or "Tudo numa chamada") and
// "Transcrição + vídeo" send the light audio of the media to the writer in ONE call, and fail before anything is spent when that cannot
// be done, saying why; a video without a choice whose media is kept goes that way when the writer hears audio, else by its transcription.
// The writer hears audio when the provider's own list of models says so (unknown is not enough). Regenerating a note never sends the
// media (regenerate, generatePending and generateSecondTab write from text in the app too).

// What the person reads when the media cannot go (the app's words).
const (
	notHeardText        = `O modelo escolhido não ouve a mídia: escolha um que ouça áudio, ou "Só a transcrição".`
	noMediaText         = `A mídia desta nota não está mais guardada: use "Só a transcrição".`
	mediaOutsideText    = `A mídia desta nota não está guardada no App, e o modelo só ouve a que está lá: guarde-a no App, ou use "Só a transcrição".`
	mediaGoingUpText    = `A mídia desta nota ainda está subindo: peça de novo quando o envio terminar.`
	noRoomText          = "O servidor está sem espaço em disco para abrir a mídia agora: tente de novo mais tarde."
	mediaWontGoText     = `Não deu para mandar a mídia ao modelo (longa demais ou sem áudio): use "Só a transcrição".`
	untranscribedText   = "Esta nota não tem transcrição, e a mídia não pôde ser transcrita."
	heardTranscriptHead = "# Transcrição da gravação\n\n"
	heardContentHead    = "# Conteúdo\n\n"
	// heardMaterial stands for the media in the first pass of a lesson written from it (generate.Content asks the material as text)
	heardMaterial = "\x00mídia\x00"
)

type declinedMedia struct{}

// withoutMedia is the plan of a generation as if the note's media were not at hand: a writer that does not hear it, without a choice,
// goes by the transcription.
func withoutMedia(ctx context.Context) context.Context {
	return context.WithValue(ctx, declinedMedia{}, true)
}

func mediaDeclined(ctx context.Context) bool {
	declined, _ := ctx.Value(declinedMedia{}).(bool)
	return declined
}

// heardAsk is a generation that may send the note's media to the writer (entryMedia): what the person chose of the video ("video",
// "ambos"; "" none: only tried with the media kept), the use and the model picked.
type heardAsk struct {
	userID, fileID string
	source         *libraryRow
	meta           map[string]any
	asked          string
	use, pick      string
	// unheard: the note has no transcription yet; first is the one to make before writing when the text is needed (nil: the server
	// cannot make it)
	unheard bool
	first   *goTranscription
}

func (a heardAsk) required() bool { return a.asked != "" }

// heardMedia is the light audio of the media for the writer, on disk, and the parts of its call: the audio and what to do with it.
type heardMedia struct {
	parts []transcribe.ContentPart
	dir   string
}

func (m *heardMedia) close() {
	if m != nil && m.dir != "" {
		_ = os.RemoveAll(m.dir)
	}
}

// withTranscript is "Transcrição + vídeo": the audio, what to do with both, and the transcription below.
func (m *heardMedia) withTranscript(transcript string) []transcribe.ContentPart {
	out := []transcribe.ContentPart{}
	for _, part := range m.parts {
		if part.Audio == nil && part.Text == generate.MediaText("OUVIR") {
			part.Text = generate.MediaText("OUVIR_E_LER")
		}
		out = append(out, part)
	}
	return append(out, transcribe.ContentPart{Text: heardTranscriptHead + transcript})
}

// heardWithInstruction is the call with the instruction of who asked as its last part (withInstruction); an empty one adds nothing.
func heardWithInstruction(parts []transcribe.ContentPart, instruction string) []transcribe.ContentPart {
	said := strings.TrimSpace(instruction)
	if said == "" {
		return parts
	}
	return append(append([]transcribe.ContentPart{}, parts...), transcribe.ContentPart{Text: generate.InstructionHead + "\n\n" + said})
}

// hearingModel is the provider and the model of the use (the one picked, when it is in the choice) when the server asks it and its
// provider's list says it hears audio (hearsAudio); "" when not.
func (srv *Server) hearingModel(ctx context.Context, use, pick string) (string, string) {
	choice := srv.aiChoice()
	uid := pick
	if provider, _ := choice.target(uid); provider == "" {
		uid = choice.uidFor(use, "estudo")
	}
	provider, model := choice.target(uid)
	cfg := srv.goAI()
	if provider == "" || cfg.Asks(provider) != nil || !cfg.HearsAudio(ctx, provider, model) {
		return "", ""
	}
	return provider, model
}

// whyNoMedia is why the note has no media in the App to send: still going up, kept elsewhere (the Drive, a host), or not kept anymore.
func whyNoMedia(row *libraryRow, meta map[string]any) string {
	if row.Media != nil && row.Media.Status == "uploading" {
		return mediaGoingUpText
	}
	origin, _ := meta["origin"].(map[string]any)
	file, _ := origin["storedFileId"].(string)
	url, _ := origin["storedUrl"].(string)
	removed, _ := origin["removedAt"].(string)
	if row.Media == nil && removed == "" && (file != "" || url != "") && !strings.HasPrefix(file, "app:") {
		return mediaOutsideText
	}
	return noMediaText
}

// heardChoice reads, before the job runs (no network: the list of models is read in the job), whether a generation of the note is one
// whose media may go to the writer; nil for any other (an audio, a text, "Só a transcrição", "Transcrição + quadros", a YouTube video).
// `needsBlocks`: the text this generation needs is the recording's (the Ata), not any text of the note.
func (srv *Server) heardChoice(ctx context.Context, userID, fileID, analyze, use, pick string, needsBlocks bool) *heardAsk {
	if mediaDeclined(ctx) {
		return nil
	}
	source, err := findRow(srv.db, userID, fileID)
	if err != nil || source == nil || source.RemovedAt != nil {
		return nil
	}
	var meta map[string]any
	_ = json.Unmarshal(source.Meta, &meta)
	if origin, _ := meta["origin"].(map[string]any); origin["input"] == "youtube" || mediaOf(meta) != "video" {
		return nil
	}
	inHand := source.Media != nil && source.Media.Status == "stored"
	if !(analyze == "video" || analyze == "ambos" || (analyze == "" && inHand)) {
		return nil
	}
	ask := &heardAsk{userID: userID, fileID: fileID, source: source, meta: meta, asked: analyze, use: use, pick: pick}
	if analyze == "video" || !inHand {
		return ask
	}
	// the text is needed ("Transcrição + vídeo"; without a choice, a writer that does not hear) and missing: transcribed first in Go, the
	// screen read when there is one (the app's transcribeNote with no screen chosen)
	recording, transcript := srv.readRecording(ctx, userID, source)
	unheard := recording == nil || len(recording.Blocks) == 0
	if !needsBlocks {
		unheard = unheard && (transcript == nil || strings.TrimSpace(*transcript) == "")
	}
	if unheard {
		ask.first = srv.goTranscriptionFor(userID, fileID, "", "", nil, "")
		ask.unheard = true
	}
	return ask
}

// prepareHeard is the media for ONE call to the writer (directMedia), made before anything is spent: nil with no error when it is not
// to go (no choice, and the writer does not hear it or the media does not open or fit: the transcription instead). What the person chose
// that cannot be met fails the job here, saying why.
func (srv *Server) prepareHeard(ctx context.Context, start JobStart, ask *heardAsk) (*heardMedia, error) {
	refuse := func(reason string) (*heardMedia, error) {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if !ask.required() {
			return nil, nil
		}
		return nil, srv.jobFailed(start, ask.userID, reason)
	}
	srv.jobSays(start.ID, ask.userID, "Preparando", nil)
	provider, _ := srv.hearingModel(ctx, ask.use, ask.pick)
	if provider == "" {
		return refuse(notHeardText)
	}
	row, err := findRow(srv.db, ask.userID, ask.fileID)
	if err != nil || row == nil {
		return refuse(noMediaText)
	}
	if row.Media == nil || row.Media.Status != "stored" {
		return refuse(whyNoMedia(row, ask.meta))
	}
	if free, ok := freeBytes(os.TempDir()); ok && free-row.Media.Bytes < thumbsDiskReserve {
		return refuse(noRoomText)
	}
	media, err := srv.mediaFile(ctx, row.Media.Key)
	if err != nil {
		return refuse(noMediaText)
	}
	defer os.Remove(media)
	dir, err := os.MkdirTemp("", "estudo-midia-leve-*")
	if err != nil {
		return refuse(noRoomText)
	}
	audio, err := transcribe.LightAudio(ctx, srv.ffmpegPath(), media, dir, provider, generate.MaxAudioBytes)
	if err != nil || audio == nil {
		_ = os.RemoveAll(dir)
		return refuse(mediaWontGoText)
	}
	return &heardMedia{dir: dir, parts: []transcribe.ContentPart{{Audio: audio}, {Text: generate.MediaText("OUVIR")}}}, nil
}

// transcribedFirst is the transcription made before writing, kept in the recording (transcribeNote); one the server cannot make fails
// the job saying why, before anything is spent.
func (srv *Server) transcribedFirst(ctx context.Context, start JobStart, ask *heardAsk) (*transcribe.Recording, error) {
	if ask.first == nil {
		return nil, srv.jobFailed(start, ask.userID, srv.whyNotTranscribed(ask.userID, ask.fileID, ""))
	}
	return srv.transcribeInGo(ctx, start, ask.first)
}

// chatHeard asks the session's model with the parts (the audio and the texts), counting what it took as the session's other calls.
func (s *genSession) chatHeard(ctx context.Context, cfg transcribe.Config, parts []transcribe.ContentPart, system string, maxTokens int) (string, error) {
	started := time.Now()
	text, usage, err := cfg.MeasuredParts(s.provider, s.model)(ctx, parts, system, transcribe.AskOptions{MaxTokens: maxTokens})
	usage.Provider = s.provider
	usage.Model = s.model
	if usage.DurationMs == 0 {
		usage.DurationMs = time.Since(started).Milliseconds()
	}
	if s.srv != nil {
		s.srv.metrics.RecordUsage(withStage(ctx, "write_heard"), usage, fallbackInfo{}, nil, err)
	}
	if err != nil {
		return "", err
	}
	s.mu.Lock()
	s.calls++
	s.input += usage.Input
	s.output += usage.Output
	s.estimated = s.estimated || usage.Estimated
	s.cost += usage.Cost
	s.mu.Unlock()
	return text, nil
}

// writeHeard writes the note straight from the media (writeDocument with media): one call hears it, like the text path's first pass;
// the diagrams after it, from text.
func (srv *Server) writeHeard(ctx context.Context, start JobStart, userID string, session *genSession, w writing) (string, error) {
	srv.jobSays(start.ID, userID, "Escrevendo direto da mídia", nil)
	system := w.system
	if system == "" {
		system = prompts.Text(agentPrompt[w.agent])
	}
	parts := heardWithInstruction(w.heard, w.instruction)
	cfg := srv.goAI()
	chat := func(ctx context.Context, user, system string, maxTokens int) (string, error) {
		if user == heardMaterial {
			return session.chatHeard(ctx, cfg, parts, system, maxTokens)
		}
		return session.chat(ctx, user, system, maxTokens)
	}
	return generate.Content(ctx, chat, heardMaterial, system)
}

// writeStage is the name of the stage of the writing (runOnFile: "Escrever direto da mídia" when the writer heard the media).
func writeStage(w writing) string {
	if w.heard != nil {
		return "Escrever direto da mídia"
	}
	return "Escrever"
}

// heardHeldText is the text a note holds (generateFromNote): its recording's transcription, else its text, else its transcript.
func (srv *Server) heardHeldText(ctx context.Context, userID string, row *libraryRow) (*transcribe.Recording, string) {
	recording, transcript := srv.readRecording(ctx, userID, row)
	if recording != nil && len(recording.Blocks) > 0 {
		return recording, transcribe.TranscriptText(recording.Blocks, recording.Speakers)
	}
	if content := srv.readPart(ctx, userID, row, "text"); content != "" {
		return nil, content
	}
	if transcript != nil {
		return nil, *transcript
	}
	return nil, ""
}

// heardNotePlan is "Gerar desta nota" (generateFromNote) of a video whose media may go straight to the writer; nil for any other.
func (srv *Server) heardNotePlan(ctx context.Context, userID string, args []json.RawMessage) func(ctx context.Context, start JobStart) error {
	text := func(index int) string {
		var out string
		if index < len(args) {
			_ = json.Unmarshal(args[index], &out)
		}
		return out
	}
	fileID, agent, model, instruction, analyze := text(0), text(1), text(2), text(4), text(5)
	ask := srv.heardChoice(ctx, userID, fileID, analyze, agentUse[agent], model, false)
	if ask == nil {
		return nil
	}
	var place struct {
		FolderID *string `json:"folderId"`
		Replace  *string `json:"replace"`
	}
	home := len(args) < 4 || string(args[3]) == "null" || string(args[3]) == `"home"`
	if !home {
		_ = json.Unmarshal(args[3], &place)
	}
	source := ask.source
	return func(ctx context.Context, start JobStart) error {
		_, _ = srv.db.Exec(`UPDATE jobs SET device_id = ? WHERE id = ?`, serverDevice, start.ID)
		media, err := srv.prepareHeard(ctx, start, ask)
		if err != nil {
			return err
		}
		defer media.close()
		needsText := media == nil || ask.asked == "ambos"
		var recording *transcribe.Recording
		held := ""
		if needsText && ask.unheard {
			heard, err := srv.transcribedFirst(ctx, start, ask)
			if err != nil {
				return err
			}
			if len(heard.Blocks) > 0 {
				recording, held = heard, transcribe.TranscriptText(heard.Blocks, heard.Speakers)
			}
		} else if row, err := findRow(srv.db, userID, fileID); err == nil && row != nil {
			recording, held = srv.heardHeldText(ctx, userID, row)
		}
		if needsText && strings.TrimSpace(held) == "" {
			return srv.jobFailed(start, userID, untranscribedText)
		}
		material := heardContentHead + held
		var parts []transcribe.ContentPart
		if media != nil {
			parts = media.parts
			if ask.asked == "ambos" {
				parts = media.withTranscript(held)
			}
		}
		made := srv.choiceOf(agentUse[agent], model, instruction)
		if ask.asked != "" {
			made["analyze"] = ask.asked
		}
		plan := writing{agent: agent, content: material, label: agentLabel[agent], origin: source.Name, pick: model, instruction: instruction, recording: recording, made: made, heard: parts}
		if place.Replace != nil {
			replaced, err := findRow(srv.db, userID, *place.Replace)
			if err != nil || replaced == nil || replaced.RemovedAt != nil {
				srv.jobEnds(start.ID, userID, `state = 'done', result = 'null', fraction = 1, stage = ?, last_progress = ?, stalled_since = NULL`, "Pronto.", "Pronto.")
				return nil
			}
			srv.jobGives(start.ID, userID, replaced.ID)
			plan.keepName = true
			return srv.writeNote(ctx, start, userID, replaced.ID, plan)
		}
		folderID := place.FolderID
		if home {
			fresh, err := findRow(srv.db, userID, fileID)
			if err != nil || fresh == nil {
				return srv.jobFailed(start, userID, "A nota de origem não está mais lá.")
			}
			if folderID, err = srv.homeFolder(userID, fresh); err != nil {
				return srv.jobFailed(start, userID, "A pasta da nota não foi feita: "+err.Error())
			}
		}
		noteID, err := srv.newNote(ctx, userID, map[string]any{"name": agentLabel[agent] + ": " + source.Name, "type": fileTypeOf[agent], "description": "gerado de " + source.Name, "folderId": optional(folderID), "parentFileId": source.ID,
			"status": "generating", "origin": map[string]any{"input": "text", "name": source.Name, "storage": "none"}, "made": made}, sourceOf{PendingExcerpt: &material})
		if err != nil {
			return srv.jobFailed(start, userID, "A nota não foi criada: "+err.Error())
		}
		srv.jobGives(start.ID, userID, noteID)
		return srv.writeNote(ctx, start, userID, noteID, plan)
	}
}

var meetingWeekdays = []string{"domingo", "segunda-feira", "terça-feira", "quarta-feira", "quinta-feira", "sexta-feira", "sábado"}

// heardMeetingFacts are the date and length the audio does not say (a model left alone invents them), as the app writes them
// (toLocaleString('pt-BR', weekday long, dd/mm/yyyy, hh:mm)).
func heardMeetingFacts(started time.Time, meta map[string]any) string {
	facts := fmt.Sprintf("Dados da reunião: %s, %02d/%02d/%d, %02d:%02d", meetingWeekdays[started.Weekday()], started.Day(), int(started.Month()), started.Year(), started.Hour(), started.Minute())
	origin, _ := meta["origin"].(map[string]any)
	if seconds, _ := origin["durationSeconds"].(float64); seconds > 0 {
		facts += fmt.Sprintf(", %d min", int(math.Floor(seconds/60+0.5)))
	}
	return facts + "."
}

// heardAtaPlan is generateAta of a video whose media may go straight to the writer: the Ata in ONE call from the media; without a choice
// and with a writer that does not hear, the Ata from the transcription (ataPlan, as if the media were not at hand). Nil for any other.
func (srv *Server) heardAtaPlan(ctx context.Context, userID string, args []json.RawMessage) func(ctx context.Context, start JobStart) error {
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
		return nil
	}
	if _, _, ok := generate.AtaModel(model); model != "" && !ok {
		return nil
	}
	ask := srv.heardChoice(ctx, userID, fileID, analyze, "ata", chosen.Model, true)
	if ask == nil {
		return nil
	}
	home := len(args) < 5 || string(args[4]) == "null" || string(args[4]) == `"home"`
	var place struct {
		FolderID *string `json:"folderId"`
		Replace  *string `json:"replace"`
	}
	if !home {
		_ = json.Unmarshal(args[4], &place)
	}
	source, meta := ask.source, ask.meta
	return func(ctx context.Context, start JobStart) error {
		_, _ = srv.db.Exec(`UPDATE jobs SET device_id = ? WHERE id = ?`, serverDevice, start.ID)
		media, err := srv.prepareHeard(ctx, start, ask)
		if err != nil {
			return err
		}
		defer media.close()
		var heard *transcribe.Recording
		if media == nil || ask.asked == "ambos" {
			if ask.unheard {
				if heard, err = srv.transcribedFirst(ctx, start, ask); err != nil {
					return err
				}
			} else if row, err := findRow(srv.db, userID, fileID); err == nil && row != nil {
				heard, _ = srv.readRecording(ctx, userID, row)
			}
			if heard == nil || len(heard.Blocks) == 0 {
				return srv.jobFailed(start, userID, untranscribedText)
			}
		}
		if media == nil {
			// without a choice, a writer that does not hear: the Ata from the transcription, now made
			run := srv.ataPlan(withoutMedia(context.WithoutCancel(ctx)), userID, args)
			if run == nil {
				return srv.jobFailed(start, userID, untranscribedText)
			}
			return run(ctx, start)
		}
		var replaced *libraryRow
		if place.Replace != nil {
			if row, err := findRow(srv.db, userID, *place.Replace); err == nil && row != nil && row.RemovedAt == nil {
				replaced = row
			}
		}
		at, destination := fileID, "nota nova"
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
		fail := func(reason string) error {
			after := context.WithoutCancel(ctx)
			if ctx.Err() != nil {
				srv.finishActivity(after, userID, activity, "cancelled", "Cancelado por você.")
				return ctx.Err()
			}
			srv.finishActivity(after, userID, activity, "error", reason)
			return srv.jobFailed(start, userID, reason)
		}
		session := srv.session(chosen.Model, "ata")
		if session == nil {
			return fail("Nenhum modelo de IA do servidor escreve a ata: escolha um em Configurações › Inteligência artificial.")
		}
		srv.jobSays(start.ID, userID, "Escrevendo a ata direto da mídia", nil)
		sent := media.parts
		if ask.asked == "ambos" {
			sent = media.withTranscript(transcribe.TranscriptText(heard.Blocks, heard.Speakers))
		}
		sent = append(append([]transcribe.ContentPart{}, sent...), transcribe.ContentPart{Text: heardMeetingFacts(meetingStart(source, meta), meta)})
		began := time.Now()
		raw, err := session.chatHeard(ctx, srv.goAI(), sent, generate.AtaFromMediaPrompt(model, parts, instruction), 0)
		if err != nil {
			return fail(upper(err))
		}
		if strings.TrimSpace(raw) == "" {
			return fail("A IA respondeu vazio.")
		}
		stages := []transcribe.Stage{{Name: "Ata direto da mídia", MS: time.Since(began).Milliseconds()}}
		markdown := generate.AtaFromMediaDocument(raw, model)
		srv.jobSays(start.ID, userID, "Salvando", nil)
		document := map[string]any{"id": generate.NewID(), "kind": "ata", "parts": []string{}, "markdown": markdown, "images": []any{}, "createdAt": isoNow(srv.now()), "models": map[string]string{"write": session.model}, "stages": stages}
		made := srv.choiceOf("ata", chosen.Model, instruction)
		if model != "" {
			name, _, _ := generate.AtaModel(model)
			document["ataModel"] = map[string]any{"id": model, "name": name}
			made["ataModel"] = model
		} else {
			document["parts"] = generate.ChosenParts(parts)
			made["parts"] = generate.ChosenParts(parts)
		}
		if ask.asked != "" {
			made["analyze"] = ask.asked
		}
		noteID := ""
		if replaced != nil {
			noteID = replaced.ID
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
			noteID, err = srv.newNote(ctx, userID, map[string]any{"name": "Ata: " + fresh.Name, "type": "meeting", "description": "gerado de " + fresh.Name, "folderId": optional(folderID), "parentFileId": fileID, "status": "ready",
				"origin": map[string]any{"input": "text", "name": fresh.Name, "storage": "none"}}, sourceOf{})
			if err != nil {
				return fail("A ata não foi criada: " + err.Error())
			}
		}
		if err := srv.keepHeardAta(ctx, userID, noteID, document, markdown, made); err != nil {
			return fail("A ata não foi guardada: " + err.Error())
		}
		srv.finishActivity(ctx, userID, activity, "done", "Ata pronta.")
		result, _ := json.Marshal(noteID)
		srv.logf("jobs: %s Ata direto da mídia no Go: %.1f s, US$ %.4f", start.ID, time.Since(began).Seconds(), session.cost)
		srv.jobEnds(start.ID, userID, `state = 'done', result = ?, fraction = 1, stage = ?, last_progress = ?, stalled_since = NULL`, string(result), "Pronta e salva na Biblioteca.", "Pronta e salva na Biblioteca.")
		return nil
	}
}

// keepHeardAta keeps the Ata as the app's saveAta does: the note's document (the old map and deck of the note stay as they were),
// its text, and how it was made.
func (srv *Server) keepHeardAta(ctx context.Context, userID, noteID string, document map[string]any, markdown string, made map[string]any) error {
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
		return err
	}
	if _, err := srv.writePart(ctx, userID, noteID, "text", []byte(markdown)); err != nil {
		return err
	}
	return srv.changeNote(userID, noteID, func(row *libraryRow, meta map[string]any) (string, bool) {
		meta["made"], meta["words"], meta["readingMinutes"], meta["updated"] = made, wordCount(markdown), readingMinutes(markdown), srv.stamp()
		return row.Name, true
	})
}
