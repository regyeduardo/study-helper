package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/regyeduardo/study-helper/api/internal/generate"
	"github.com/regyeduardo/study-helper/api/internal/prompts"
	"github.com/regyeduardo/study-helper/api/internal/transcribe"
)

// T207: the writing of a note in Go (src/stores/jobs.ts, runOnFile and writeDocument): the Aula and the Explicação by the lesson writer,
// the Ata in two passes; kept as the app keeps it (the text, the words and the reading time, the generation, "Pronta"), with the
// activity in the index and the tags suggested after.

var (
	agentUse     = map[string]string{"lesson": "aula", "explanation": "explicacao", "meeting": "ata", "reading": "estudo"}
	agentPrompt  = map[string]string{"lesson": "LESSON_PROMPT", "explanation": "EXPLANATION_PROMPT", "meeting": "MEETING_PROMPT"}
	agentLabel   = map[string]string{"lesson": "Aula", "explanation": "Explicação", "meeting": "Ata", "reading": "Leitura"}
	numberedName = regexp.MustCompile(`^(.*\S) \((\d+)\)$`)
)

const wordsPerMinute = 200

// genSession is the AI of one generation and what it took (GenerationSession: effective model, fallback, tokens, time).
type genSession struct {
	srv             *Server
	use, pick       string
	provider, model string
	fallbackFrom    string
	started         time.Time
	mu              sync.Mutex
	input, output   int
	calls           int
	estimated       bool
	cost            float64
}

func (s *genSession) chat(ctx context.Context, user, system string, maxTokens int) (string, error) {
	opts := transcribe.AskOptions{MaxTokens: maxTokens}
	var onDelta func(string)
	callCtx := ctx
	if p, ok := generate.CallProfileFromContext(ctx); ok {
		opts.Temperature = p.Temperature
		opts.ReasoningEffort = p.ReasoningEffort
		opts.JSONMode = p.JSONMode
		opts.JSONSchema = p.JSONSchema
		opts.CacheSystem = p.CacheSystem
		opts.SharedPrefix = p.SharedPrefix
		onDelta = p.OnDelta
		if p.Stage != "" {
			callCtx = withStage(callCtx, p.Stage)
		}
	}
	var (
		text  string
		usage transcribe.Usage
		fb    fallbackInfo
		err   error
	)
	if onDelta != nil {
		text, usage, fb, err = s.srv.StreamWithFallback(callCtx, s.use, s.pick, user, system, opts, onDelta, nil)
	} else {
		text, usage, fb, err = s.srv.AskWithFallback(callCtx, s.use, s.pick, user, system, opts, nil)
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
	if usage.Provider != "" {
		s.provider = usage.Provider
	}
	if usage.Model != "" {
		s.model = usage.Model
	}
	if fb.used && fb.fromModel != "" {
		s.fallbackFrom = fb.fromModel
	}
	s.mu.Unlock()
	return text, nil
}

// meta is the generation as the note keeps it (generationMeta).
func (s *genSession) meta(now time.Time, stages []transcribe.Stage) map[string]any {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := map[string]any{"provider": s.provider, "model": s.model, "startedAt": isoNow(s.started), "durationMs": now.Sub(s.started).Milliseconds(), "inputTokens": s.input, "outputTokens": s.output, "estimatedTokens": s.estimated}
	if s.fallbackFrom != "" {
		out["fallbackFrom"] = s.fallbackFrom
	}
	if len(stages) > 0 {
		out["stages"] = stages
	}
	return out
}

// session is the AI of a use: the model picked at the time, else the default/fallback chain of the use; nil when none is configured.
func (srv *Server) session(pick, use string) *genSession {
	chain := srv.ResolveFallbackChain(use, pick)
	if len(chain) == 0 {
		return nil
	}
	return &genSession{
		srv:      srv,
		use:      normalizeAIUse(use),
		pick:     pick,
		provider: chain[0].Provider,
		model:    chain[0].Model,
		started:  srv.now(),
	}
}

// choiceOf is what a note keeps of its generation: the model picked, else the default of that moment; the instruction; when.
func (srv *Server) choiceOf(use, pick, instruction string) map[string]any {
	made := map[string]any{"at": isoNow(srv.now())}
	choice := srv.aiChoice()
	if uid := pick; uid != "" {
		made["model"] = uid
	} else if uid := choice.uidFor(use, "estudo"); uid != "" {
		made["model"] = uid
	}
	if said := strings.TrimSpace(instruction); said != "" {
		made["instruction"] = said
	}
	return made
}

func wordCount(text string) int { return len(strings.Fields(text)) }

func readingMinutes(text string) int {
	words := wordCount(text)
	if words == 0 {
		return 0
	}
	return max(1, (words+wordsPerMinute-1)/wordsPerMinute)
}

func (srv *Server) stamp() map[string]any {
	return map[string]any{"at": isoNow(srv.now()), "deviceId": serverDevice, "deviceName": "Servidor"}
}

// sourceOf is the part `source` of a note: the excerpt it came from, the material still to write, the text of its source.
type sourceOf struct {
	SourceExcerpt  *string `json:"sourceExcerpt"`
	PendingExcerpt *string `json:"pendingExcerpt"`
	SourceText     *string `json:"sourceText"`
}

func (srv *Server) sourcePart(ctx context.Context, userID string, row *libraryRow) sourceOf {
	var kept sourceOf
	_ = json.Unmarshal([]byte(srv.readPart(ctx, userID, row, "source")), &kept)
	return kept
}

// renamed tries a name; one another note of the folder has becomes "Nome (2)", as the app's freeName does.
func nextName(name string) string {
	clean := strings.TrimSpace(name)
	if found := numberedName.FindStringSubmatch(clean); found != nil {
		number, _ := strconv.Atoi(found[2])
		return fmt.Sprintf("%s (%d)", found[1], number+1)
	}
	return clean + " (2)"
}

// changeNoteNamed is changeNote that, when the name it gives is taken in the folder, takes the next free one.
func (srv *Server) changeNoteNamed(userID, fileID string, change func(row *libraryRow, meta map[string]any) (string, bool)) error {
	tried := ""
	for round := 0; round < 50; round++ {
		err := srv.changeNote(userID, fileID, func(row *libraryRow, meta map[string]any) (string, bool) {
			name, ok := change(row, meta)
			if tried != "" {
				name = tried
			}
			if name != row.Name {
				meta["name"] = name
			}
			tried = name
			return name, ok
		})
		var taken *rowError
		if errors.As(err, &taken) && taken.code == "name_taken" {
			tried = nextName(tried)
			continue
		}
		return err
	}
	return errors.New("nenhum nome livre na pasta")
}

func destinationOf(folders map[string]*libraryRow, folderID *string) string {
	if folderID != nil {
		if folder, ok := folders[*folderID]; ok {
			return `pasta "` + folder.Name + `"`
		}
	}
	return "Biblioteca (raiz)"
}

// library is the account's folders and notes, by id, for the course and the destination of a note.
type library struct {
	folders map[string]*libraryRow
	files   []*libraryRow
}

func (srv *Server) libraryOf(userID string) library {
	out := library{folders: map[string]*libraryRow{}}
	rows, err := srv.read.Query(`SELECT `+rowColumns+` FROM library_items WHERE user_id = ? AND removed_at IS NULL`, userID)
	if err != nil {
		return out
	}
	defer rows.Close()
	for rows.Next() {
		row, err := scanRow(rows)
		if err != nil {
			continue
		}
		if row.ItemKind == "folder" {
			out.folders[row.ID] = row
		} else {
			out.files = append(out.files, row)
		}
	}
	return out
}

func live(row *libraryRow) bool { return row.TrashedAt == nil && row.RemovedAt == nil }

func (lib library) isCourse(folderID string) bool {
	for _, folder := range lib.folders {
		if folder.FolderID != nil && *folder.FolderID == folderID && live(folder) {
			return true
		}
	}
	return false
}

// courseOf is the course a note is in (a folder with folders inside, going up), or nil.
func (lib library) courseOf(folderID *string) *libraryRow {
	seen := map[string]bool{}
	for current := folderID; current != nil && !seen[*current]; {
		seen[*current] = true
		folder, ok := lib.folders[*current]
		if !ok {
			return nil
		}
		if lib.isCourse(folder.ID) {
			return folder
		}
		current = folder.FolderID
	}
	return nil
}

func (lib library) outline(courseID string) string {
	lines := []string{}
	var walk func(folderID string, depth int)
	walk = func(folderID string, depth int) {
		files := []*libraryRow{}
		for _, file := range lib.files {
			if file.FolderID != nil && *file.FolderID == folderID && live(file) {
				files = append(files, file)
			}
		}
		sort.SliceStable(files, func(i, j int) bool { return files[i].Position < files[j].Position })
		for _, file := range files {
			lines = append(lines, strings.Repeat("  ", depth)+"- "+file.Name)
		}
		folders := []*libraryRow{}
		for _, folder := range lib.folders {
			if folder.FolderID != nil && *folder.FolderID == folderID && live(folder) {
				folders = append(folders, folder)
			}
		}
		sort.SliceStable(folders, func(i, j int) bool {
			if folders[i].Position != folders[j].Position {
				return folders[i].Position < folders[j].Position
			}
			return folders[i].ID < folders[j].ID
		})
		for _, folder := range folders {
			lines = append(lines, strings.Repeat("  ", depth)+"- "+folder.Name)
			walk(folder.ID, depth+1)
		}
	}
	walk(courseID, 0)
	return strings.Join(lines[:min(len(lines), 80)], "\n")
}

// courseLessonInput is what a lesson of a course is written from (src/lib/generation/course-lesson.ts).
func (srv *Server) courseLessonInput(ctx context.Context, userID string, lib library, row *libraryRow, meta map[string]any, pending string) string {
	course := lib.courseOf(row.FolderID)
	var kept struct {
		Description *string `json:"courseDescription"`
		Material    *string `json:"courseMaterial"`
	}
	if course != nil {
		_ = json.Unmarshal([]byte(srv.readPart(ctx, userID, course, "course")), &kept)
	}
	excerpt := pending
	if excerpt == "" && kept.Material != nil {
		excerpt = *kept.Material
	}
	parts := []string{"# " + row.Name}
	if description, _ := meta["description"].(string); description != "" {
		parts = append(parts, "Esta aula precisa cobrir: "+description)
	}
	if course != nil {
		parts = append(parts, "## Onde esta aula se encaixa\nCurso: "+course.Name)
		if kept.Description != nil && *kept.Description != "" {
			parts = append(parts, *kept.Description)
		}
		if structure := lib.outline(course.ID); structure != "" {
			parts = append(parts, "Estrutura do curso:\n"+structure)
		}
		parts = append(parts, "Escreva SÓ esta aula. Não repita o que pertence às outras aulas da lista acima.")
	}
	parts = append(parts, "## Material desta aula\n"+excerpt)
	return strings.Join(parts, "\n\n")
}

// writing is one note to write (the arguments of runOnFile).
type writing struct {
	agent, content, label, origin, system, pick, instruction string
	keepName                                                 bool
	// made: what the note keeps of this generation, written when it starts (nil: as it was)
	made map[string]any
	// noteType: the type the note becomes (the second tab: a recording that becomes an Ata or an Aula)
	noteType string
	// inside: one note of a job that writes many ("Gerar as aulas que faltam"): the job is ended by its caller
	inside bool
	// recording: the recording the note is written from (an Ata of another note); nil: the note's own
	recording *transcribe.Recording
	// look: the screen of the video read before writing, added to the material ("Transcrição + quadros do vídeo", ata_screen_job.go)
	look func(ctx context.Context, say func(string)) (string, error)
	// heard: the media the writer hears in ONE call, in place of the material (media_jobs.go); nil: the material
	heard []transcribe.ContentPart
	// read: the material read from the note's source when the writing starts (its link, sources_jobs.go); nil: `content` as it is
	read func(ctx context.Context, start JobStart) (string, error)
}

// newNoteStreamer creates a throttled note_stream publisher with 3s jobHeartbeat for the 4 main types (Spec 010 US1).
func (srv *Server) newNoteStreamer(userID, fileID, jobID, kind, beatMessage string) (emit func(phase, md string, doneParts, totalParts int), isActive func() bool) {
	var (
		mu         sync.Mutex
		active     bool
		lastSentAt time.Time
		lastSentLn int
		lastPhase  string
		lastDone   int
		lastBeatAt = time.Now()
	)
	emit = func(phase, md string, doneParts, totalParts int) {
		now := time.Now()
		mu.Lock()
		active = true
		phaseChanged := phase != lastPhase || doneParts != lastDone
		charDelta := len(md) - lastSentLn
		shouldSend := lastSentAt.IsZero() || phaseChanged || now.Sub(lastSentAt) >= 150*time.Millisecond || charDelta >= 120
		shouldBeat := now.Sub(lastBeatAt) >= 3*time.Second
		if shouldSend {
			lastSentAt = now
			lastSentLn = len(md)
			lastPhase = phase
			lastDone = doneParts
		}
		if shouldBeat {
			lastBeatAt = now
		}
		mu.Unlock()
		if shouldSend {
			srv.live.publishStreamDetailed(userID, fileID, jobID, kind, phase, md, doneParts, totalParts)
		}
		if shouldBeat && beatMessage != "" {
			srv.jobHeartbeat(jobID, userID, beatMessage)
		}
	}
	isActive = func() bool {
		mu.Lock()
		defer mu.Unlock()
		return active
	}
	return emit, isActive
}

// writeNote writes the note and keeps it; a failure leaves it "Pendente" with its material, saying why (runOnFile).
func (srv *Server) writeNote(ctx context.Context, start JobStart, userID, fileID string, w writing) error {
	_, _ = srv.db.Exec(`UPDATE jobs SET device_id = ? WHERE id = ?`, serverDevice, start.ID)
	row, err := findRow(srv.db, userID, fileID)
	if err != nil || row == nil || row.RemovedAt != nil {
		if w.inside {
			return errors.New("A nota não está mais lá.")
		}
		return srv.jobFailed(start, userID, "A nota não está mais lá.")
	}
	if w.read != nil {
		material, err := w.read(ctx, start)
		if err != nil && w.inside {
			return errors.New(notStartedText + upper(err))
		}
		if err != nil {
			return srv.notStarted(ctx, start, userID, err)
		}
		w.content = material
	}
	activity := srv.startActivity(ctx, userID, map[string]any{"kind": w.agent, "label": w.label + ": " + row.Name, "origin": w.origin, "destination": srv.folderNameOf(userID, row.FolderID), "fileId": fileID})
	kept := srv.sourcePart(ctx, userID, row)
	_ = srv.changeNote(userID, fileID, func(row *libraryRow, meta map[string]any) (string, bool) {
		meta["status"] = "generating"
		if w.made != nil {
			meta["made"] = w.made
		}
		if w.noteType != "" {
			kind := w.noteType
			row.NoteType = &kind
			meta["type"] = kind
		}
		return row.Name, true
	})
	streamActive := false
	fail := func(reason string) error {
		if streamActive {
			endStatus := "failed"
			endReason := reason
			if ctx.Err() != nil {
				endStatus = "cancelled"
				endReason = "Cancelado por você."
			}
			srv.live.endStreamWithReason(userID, fileID, start.ID, endStatus, endReason)
		}
		after := context.WithoutCancel(ctx)
		pending := w.content
		if kept.PendingExcerpt != nil {
			pending = *kept.PendingExcerpt
		}
		kept.PendingExcerpt = &pending
		if body, err := json.Marshal(kept); err == nil {
			_, _ = srv.writePart(after, userID, fileID, "source", body)
		}
		_ = srv.changeNote(userID, fileID, func(row *libraryRow, meta map[string]any) (string, bool) {
			meta["status"] = "pending"
			return row.Name, true
		})
		if ctx.Err() != nil {
			srv.finishActivity(after, userID, activity, "cancelled", "Cancelado por você.")
			return ctx.Err()
		}
		srv.finishActivity(after, userID, activity, "error", reason)
		if w.inside {
			return errors.New(reason)
		}
		return srv.jobFailed(start, userID, reason)
	}
	session := srv.session(w.pick, agentUse[w.agent])
	if session == nil {
		return fail("Nenhum modelo de IA do servidor escreve " + strings.ToLower(agentLabel[w.agent]) + ": escolha um em Configurações › Inteligência artificial.")
	}
	recording := w.recording
	if recording == nil && row.Parts["transcript"] != "" {
		recording, _ = srv.readRecording(ctx, userID, row)
	}
	content, looked := w.content, []transcribe.Stage{}
	if w.look != nil {
		lookedAt := time.Now()
		seen, err := w.look(ctx, func(message string) { srv.jobSays(start.ID, userID, message, nil) })
		if err != nil {
			return fail(err.Error())
		}
		looked = append(looked, transcribe.Stage{Name: "Ler a tela do vídeo", MS: time.Since(lookedAt).Milliseconds()})
		if seen != "" {
			content += "\n\n" + seen
		}
	} else if recording != nil && len(recording.ScreenSummary) > 0 {
		// Unified Leitura de tela: automatically reuse cached OCR/vision screen summary at $0 / 0s.
		var sb strings.Builder
		sb.WriteString(screenReadHead)
		for _, item := range recording.ScreenSummary {
			if strings.TrimSpace(item.Text) != "" {
				fmt.Fprintf(&sb, "%02d:%02d | %s\n", int(item.At)/60, int(item.At)%60, item.Text)
			}
		}
		if s := strings.TrimSpace(sb.String()); s != strings.TrimSpace(screenReadHead) {
			content += "\n\n" + s
		}
	}
	writingAt := time.Now()
	markdown, name := "", ""
	if w.heard != nil {
		written, err := srv.writeHeard(ctx, start, userID, session, w)
		if err != nil {
			return fail(upper(err))
		}
		markdown = written
	} else if w.agent == "meeting" && w.system == "" {
		says := "Escrevendo a ata (duas passadas)"
		srv.jobSays(start.ID, userID, says, nil)
		streamActive = true
		emitSnap, _ := srv.newNoteStreamer(userID, fileID, start.ID, "ata", says)
		streamCtx := generate.WithStreamSnapshot(ctx, emitSnap)
		written, subject, err := generate.Minutes(streamCtx, session.chat, content, recording, w.instruction)
		if err != nil {
			return fail(upper(err))
		}
		markdown, name = written, generate.MinutesFileName(subject, srv.now().In(brazil))
	} else if (w.agent == "lesson" || w.agent == "explanation") && w.system == "" {
		says := "Escrevendo a explicação"
		if w.agent == "lesson" {
			says = "Escrevendo a aula"
		}
		srv.jobSays(start.ID, userID, says, nil)
		streamActive = true
		emitSnap, _ := srv.newNoteStreamer(userID, fileID, start.ID, w.agent, says)
		onSnapshot := func(phase, md string) {
			emitSnap(phase, md, 0, 0)
		}
		written, err := generate.ContentDirect(ctx, session.chat, content, w.agent, w.instruction, onSnapshot)
		if err != nil {
			return fail(upper(err))
		}
		markdown = written
	} else {
		says := "Escrevendo a explicação"
		if w.agent == "lesson" {
			says = "Escrevendo a aula"
		} else if w.agent == "meeting" {
			says = "Escrevendo a ata"
		}
		srv.jobSays(start.ID, userID, says, nil)
		system := w.system
		if system == "" {
			system = prompts.Text(agentPrompt[w.agent])
		}
		callCtx := ctx
		if w.agent == "lesson" || w.agent == "explanation" || w.agent == "meeting" {
			streamActive = true
			kind := w.agent
			if kind == "meeting" {
				kind = "ata"
			}
			emitSnap, _ := srv.newNoteStreamer(userID, fileID, start.ID, kind, says)
			var accMu sync.Mutex
			var acc strings.Builder
			callCtx = generate.WithCallProfile(ctx, generate.CallProfile{
				Stage: "write_" + w.agent,
				OnDelta: func(delta string) {
					accMu.Lock()
					acc.WriteString(delta)
					cur := acc.String()
					accMu.Unlock()
					emitSnap("writing", cur, 0, 0)
				},
			})
		}
		written, err := generate.Content(callCtx, session.chat, generate.WithInstruction(content, w.instruction), system)
		if err != nil {
			return fail(upper(err))
		}
		markdown = written
	}
	stages := append(looked, transcribe.Stage{Name: writeStage(w), MS: time.Since(writingAt).Milliseconds()})
	srv.jobSays(start.ID, userID, "Salvando", nil)
	if _, err := srv.writePart(ctx, userID, fileID, "text", []byte(markdown)); err != nil {
		return fail("A nota não foi guardada: " + err.Error())
	}
	kept.PendingExcerpt = nil
	if body, err := json.Marshal(kept); err == nil {
		_, _ = srv.writePart(ctx, userID, fileID, "source", body)
	}
	if err := srv.changeNoteNamed(userID, fileID, func(row *libraryRow, meta map[string]any) (string, bool) {
		meta["status"], meta["generation"], meta["words"], meta["readingMinutes"], meta["updated"] = "ready", session.meta(srv.now(), stages), wordCount(markdown), readingMinutes(markdown), srv.stamp()
		if made, ok := meta["made"].(map[string]any); ok {
			session.mu.Lock()
			if session.fallbackFrom != "" {
				made["model"] = session.model
				made["provider"] = session.provider
				made["fallbackFrom"] = session.fallbackFrom
			}
			session.mu.Unlock()
		}
		if name != "" && !w.keepName {
			return name, true
		}
		return row.Name, true
	}); err != nil {
		return fail("A nota não foi guardada: " + err.Error())
	}
	if streamActive {
		srv.live.endStream(userID, fileID, start.ID, "done")
	}
	srv.finishActivity(ctx, userID, activity, "done", "Pronta e salva na Biblioteca.")
	srv.logf("jobs: %s %s no Go: %.1f s, US$ %.4f", start.ID, w.label, time.Since(session.started).Seconds(), session.cost)
	if !w.inside {
		srv.jobEnds(start.ID, userID, `state = 'done', fraction = 1, stage = ?, last_progress = ?, stalled_since = NULL`, "Pronta e salva na Biblioteca.", "Pronta e salva na Biblioteca.")
	}
	// Run tag suggestion asynchronously so it does not hold the job slot or delay completion (Spec 009 FR-001/FR-007)
	tagCtx := withMetricScope(context.Background(), MetricScope{UserID: userID, JobKind: "etiquetas", UseName: "titulo", Stage: "tags"})
	go srv.suggestTagsOf(tagCtx, userID, fileID)
	return nil
}

// suggestTagsOf keeps up to 4 tags the note does not have yet as suggestions (suggestTagsFor); a failure changes nothing.
func (srv *Server) suggestTagsOf(ctx context.Context, userID, fileID string) {
	row, err := findRow(srv.db, userID, fileID)
	if err != nil || row == nil {
		return
	}
	chat := srv.chatFor("titulo", "estudo", nil)
	if chat == nil {
		return
	}
	suggested, err := generate.Tags(ctx, chat, srv.noteText(ctx, userID, row), srv.knownTags(userID))
	if err != nil || len(suggested) == 0 {
		return
	}
	_ = srv.changeNote(userID, fileID, func(row *libraryRow, meta map[string]any) (string, bool) {
		has := map[string]bool{}
		for _, tag := range stringsOf(meta["tags"]) {
			has[tag] = true
		}
		fresh := []string{}
		for _, tag := range suggested {
			if !has[tag] {
				fresh = append(fresh, tag)
			}
		}
		if len(fresh) == 0 {
			return row.Name, false
		}
		meta["suggestedTags"] = fresh
		return row.Name, true
	})
}

// pendingPlan is "Gerar agora" of a note (pendingOf): its agent, what it is written from; nil when it needs what only the app reads
// (a link of its source).
func (srv *Server) pendingPlan(ctx context.Context, userID, fileID, pick string, instruction *string) *writing {
	return srv.pendingPlanWithLib(ctx, userID, fileID, pick, instruction, nil)
}

func (srv *Server) pendingPlanWithLib(ctx context.Context, userID, fileID, pick string, instruction *string, preloaded *library) *writing {
	row, err := findRow(srv.db, userID, fileID)
	if err != nil || row == nil || row.RemovedAt != nil {
		return nil
	}
	var meta map[string]any
	_ = json.Unmarshal(row.Meta, &meta)
	var lib library
	if preloaded != nil {
		lib = *preloaded
	} else {
		lib = srv.libraryOf(userID)
	}
	course := lib.courseOf(row.FolderID) != nil
	agent := "lesson"
	if !course && row.NoteType != nil {
		switch *row.NoteType {
		case "explanation":
			agent = "explanation"
		case "meeting":
			agent = "meeting"
		}
	}
	said := ""
	if instruction != nil {
		said = *instruction
	} else if made, ok := meta["made"].(map[string]any); ok {
		said, _ = made["instruction"].(string)
	}
	plan := &writing{agent: agent, pick: pick, instruction: said, made: srv.choiceOf(agentUse[agent], pick, said)}
	kept := srv.sourcePart(ctx, userID, row)
	pending := ""
	if kept.PendingExcerpt != nil {
		pending = *kept.PendingExcerpt
	}
	if course {
		name, _ := meta["description"].(string)
		if name == "" {
			name = row.Name
		}
		plan.content, plan.label, plan.origin = srv.courseLessonInput(ctx, userID, lib, row, meta, pending), "Aula", name
		return plan
	}
	origin, _ := meta["origin"].(map[string]any)
	plan.label = "Nova tentativa"
	plan.origin = row.Name
	if url, _ := origin["url"].(string); url != "" {
		plan.origin = url
	} else if name, _ := origin["name"].(string); name != "" {
		plan.origin = name
	}
	if kept.PendingExcerpt != nil {
		plan.content = pending
		return plan
	}
	source, hasSource := meta["source"].(map[string]any)
	if !hasSource {
		plan.content = "# " + row.Name
		return plan
	}
	text := ""
	if kept.SourceText != nil {
		text = *kept.SourceText
	} else {
		text, _ = source["text"].(string)
	}
	switch source["kind"] {
	case "text":
		if strings.TrimSpace(text) != "" {
			plan.content = "# Conteúdo\n\n" + strings.TrimSpace(text)
			return plan
		}
	case "topic":
		if strings.TrimSpace(text) != "" {
			plan.content = strings.TrimSpace(text)
			return plan
		}
	}
	plan.read = srv.noteSourceReader(userID, fileID, source, plan.made)
	return plan
}

// regeneratePlan is "Regenerar" of a written note (Spec 009 FR-016):
// ALWAYS returns to the parent note's original material (or preserved source) and original instruction,
// avoiding cumulative degradation from rewriting over previously generated text, and routes meeting notes to Ata.
func (srv *Server) regeneratePlan(ctx context.Context, userID, fileID string) (*writing, bool) {
	row, err := findRow(srv.db, userID, fileID)
	if err != nil || row == nil || row.RemovedAt != nil {
		return nil, false
	}
	var meta map[string]any
	_ = json.Unmarshal(row.Meta, &meta)
	kept := srv.sourcePart(ctx, userID, row)
	_, hasOrigin := meta["origin"].(map[string]any)
	if (kept.PendingExcerpt != nil && *kept.PendingExcerpt != "") || (meta["status"] == "pending" && !hasOrigin) {
		return nil, true
	}

	kind := ""
	if row.NoteType != nil {
		kind = *row.NoteType
	}
	agent := "lesson"
	switch kind {
	case "explanation":
		agent = "explanation"
	case "meeting":
		agent = "meeting"
	}

	// Recover original instruction, mode, excerpt, and parentFileId from meta.made + kept
	made, _ := meta["made"].(map[string]any)
	instruction, _ := made["instruction"].(string)
	mode, _ := made["mode"].(string)
	excerpt := ""
	if kept.SourceExcerpt != nil && strings.TrimSpace(*kept.SourceExcerpt) != "" {
		excerpt = *kept.SourceExcerpt
	} else if s, _ := made["sourceExcerpt"].(string); strings.TrimSpace(s) != "" {
		excerpt = s
	}
	parentID := ""
	if row.ParentFileID != nil && *row.ParentFileID != "" {
		parentID = *row.ParentFileID
	} else if s, _ := made["parentFileId"].(string); s != "" {
		parentID = s
	}

	// 1. Primary path: regenerate from parent note's original material (FR-016)
	if parentID != "" {
		if parent, pErr := findRow(srv.db, userID, parentID); pErr == nil && parent != nil && parent.RemovedAt == nil {
			parentText := srv.noteText(ctx, userID, parent)
			var parentRec *transcribe.Recording
			if agent == "meeting" && parent.Parts["transcript"] != "" {
				parentRec, _ = srv.readRecording(ctx, userID, parent)
			}
			if strings.TrimSpace(parentText) != "" || parentRec != nil {
				content := "# " + parent.Name + "\n\n" + parentText
				if excerpt != "" {
					if mode == "" {
						if row.FolderID == nil {
							mode = "concept"
						} else {
							mode = "context"
						}
					}
					content = selectionInput(parent, parentText, srv.libraryOf(userID), excerpt, instruction, mode)
				}
				return &writing{
					agent:       agent,
					content:     content,
					instruction: instruction,
					label:       "Nova versão",
					origin:      parent.Name,
					recording:   parentRec,
					keepName:    true,
					made:        made,
				}, false
			}
		}
	}

	// 2. Fallback path: preserved source text (e.g. parent note deleted)
	if kept.SourceText != nil && strings.TrimSpace(*kept.SourceText) != "" {
		return &writing{
			agent:       agent,
			content:     "# " + row.Name + "\n\n" + strings.TrimSpace(*kept.SourceText),
			instruction: instruction,
			label:       "Nova versão",
			origin:      row.Name,
			keepName:    true,
			made:        made,
		}, false
	}
	if src, ok := meta["source"].(map[string]any); ok {
		if text, _ := src["text"].(string); strings.TrimSpace(text) != "" {
			return &writing{
				agent:       agent,
				content:     "# " + row.Name + "\n\n" + strings.TrimSpace(text),
				instruction: instruction,
				label:       "Nova versão",
				origin:      row.Name,
				keepName:    true,
				made:        made,
			}, false
		}
	}

	// 3. Standalone note with no parent or preserved source (Edge Case): use current content transparently
	return &writing{
		agent:       agent,
		content:     "# " + row.Name + "\n\n" + srv.noteText(ctx, userID, row),
		instruction: instruction,
		label:       "Nova versão",
		origin:      row.Name,
		keepName:    true,
		made:        made,
	}, false
}

var fileTypeOf = map[string]string{"lesson": "class", "explanation": "explanation", "meeting": "meeting", "reading": "reading"}

// secondTabPlan: a recording that becomes an Ata or an Aula (generateSecondTab), written from its transcription.
func (srv *Server) secondTabPlan(ctx context.Context, userID, fileID, agent, pick, instruction string) *writing {
	row, err := findRow(srv.db, userID, fileID)
	if err != nil || row == nil || row.RemovedAt != nil || agentLabel[agent] == "" {
		return nil
	}
	var transcript struct {
		Recording *transcribe.Recording
	}
	if transcript.Recording, _ = srv.readRecording(ctx, userID, row); transcript.Recording == nil {
		return nil
	}
	var meta map[string]any
	_ = json.Unmarshal(row.Meta, &meta)
	origin := row.Name
	if from, ok := meta["origin"].(map[string]any); ok {
		if name, _ := from["name"].(string); name != "" {
			origin = name
		}
	}
	return &writing{agent: agent, content: "# Conteúdo\n\n" + transcribe.TranscriptText(transcript.Recording.Blocks, transcript.Recording.Speakers), label: agentLabel[agent], origin: origin, pick: pick, instruction: instruction,
		made: srv.choiceOf(agentUse[agent], pick, instruction), noteType: fileTypeOf[agent]}
}

// runRedo: "Refazer a transcrição" (redoTranscript): the corrections in the transcription; a note read as its transcription gets the
// new text.
func (srv *Server) runRedo(ctx context.Context, start JobStart, userID, fileID, instruction, pick string) error {
	_, _ = srv.db.Exec(`UPDATE jobs SET device_id = ? WHERE id = ?`, serverDevice, start.ID)
	row, err := findRow(srv.db, userID, fileID)
	if err != nil || row == nil || row.RemovedAt != nil {
		return srv.jobFailed(start, userID, "A nota não está mais lá.")
	}
	var transcript map[string]json.RawMessage
	var kept struct {
		Recording *transcribe.Recording `json:"recording"`
	}
	raw := srv.readPart(ctx, userID, row, "transcript")
	if json.Unmarshal([]byte(raw), &transcript) != nil || json.Unmarshal([]byte(raw), &kept) != nil || kept.Recording == nil {
		srv.jobEnds(start.ID, userID, `state = 'done', fraction = 1, stage = ?, last_progress = ?, stalled_since = NULL`, "Pronto.", "Pronto.")
		return nil
	}
	srv.jobSays(start.ID, userID, "Refazendo a transcrição", nil)
	session := srv.session(pick, "estudo")
	if session == nil {
		return srv.jobFailed(start, userID, "Nenhum modelo de IA do servidor refaz a transcrição: escolha um em Configurações › Inteligência artificial.")
	}
	_, terms := srv.accountSettings(ctx, userID)
	chat := func(ctx context.Context, user, system string) (string, error) {
		return session.chat(ctx, user, system, 0)
	}
	redone, err := transcribe.RedoTranscript(ctx, *kept.Recording, instruction, chat, terms)
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return srv.jobFailed(start, userID, upper(err))
	}
	// the recording changes and everything else of the part stays as it was
	var recording map[string]json.RawMessage
	_ = json.Unmarshal(transcript["recording"], &recording)
	blocks, _ := json.Marshal(redone.Blocks)
	speakers, _ := json.Marshal(redone.Speakers)
	recording["blocks"], recording["speakers"] = blocks, speakers
	transcript["recording"], _ = json.Marshal(recording)
	body, _ := json.Marshal(transcript)
	if _, err := srv.writePart(ctx, userID, fileID, "transcript", body); err != nil {
		return srv.jobFailed(start, userID, "A transcrição refeita não foi guardada: "+err.Error())
	}
	var meta map[string]any
	_ = json.Unmarshal(row.Meta, &meta)
	origin, _ := meta["origin"].(map[string]any)
	input, _ := origin["input"].(string)
	mime, _ := origin["mime"].(string)
	kind := ""
	if row.NoteType != nil {
		kind = *row.NoteType
	}
	// readsAsTranscript: a Leitura, or a note of media (Vídeo, Áudio; an old entrada of a recording or of a media file)
	media := kind == "audio" || kind == "video" || (meta["role"] == "entrada" && (input == "recording" || strings.HasPrefix(mime, "audio/") || strings.HasPrefix(mime, "video/")))
	if kind == "reading" || media {
		text := strings.TrimSpace(transcribe.TranscriptText(redone.Blocks, redone.Speakers))
		if _, err := srv.writePart(ctx, userID, fileID, "text", []byte(text)); err != nil {
			return srv.jobFailed(start, userID, "O texto refeito não foi guardado: "+err.Error())
		}
		_ = srv.changeNote(userID, fileID, func(row *libraryRow, meta map[string]any) (string, bool) {
			meta["words"], meta["readingMinutes"], meta["updated"] = wordCount(text), readingMinutes(text), srv.stamp()
			return row.Name, true
		})
	}
	srv.jobEnds(start.ID, userID, `state = 'done', fraction = 1, stage = ?, last_progress = ?, stalled_since = NULL`, "Transcrição refeita.", "Transcrição refeita.")
	return nil
}

// remainingIn are the lessons still pending in a folder and the folders inside it.
func (lib library) remainingIn(folderID string) []*libraryRow {
	ids := map[string]bool{folderID: true}
	for grew := true; grew; {
		grew = false
		for _, folder := range lib.folders {
			if folder.FolderID != nil && ids[*folder.FolderID] && !ids[folder.ID] {
				ids[folder.ID], grew = true, true
			}
		}
	}
	out := []*libraryRow{}
	for _, file := range lib.files {
		var meta map[string]any
		_ = json.Unmarshal(file.Meta, &meta)
		if file.FolderID != nil && ids[*file.FolderID] && meta["status"] == "pending" && live(file) {
			out = append(out, file)
		}
	}
	return out
}

// runRemaining: "Gerar as aulas que faltam" (generateRemaining): every pending lesson of the course, at once; the job ends when all
// were written, failing with the reasons of the ones that were not.
func (srv *Server) runRemaining(ctx context.Context, start JobStart, userID string, plans map[string]writing) error {
	_, _ = srv.db.Exec(`UPDATE jobs SET device_id = ? WHERE id = ?`, serverDevice, start.ID)
	srv.jobSays(start.ID, userID, fmt.Sprintf("Gerando as aulas que faltam · %d", len(plans)), nil)
	var mu sync.Mutex
	failed := []string{}
	var wg sync.WaitGroup
	for fileID, plan := range plans {
		wg.Add(1)
		go func(fileID string, plan writing) {
			defer wg.Done()
			plan.inside = true
			if err := srv.writeNote(ctx, start, userID, fileID, plan); err != nil && ctx.Err() == nil {
				mu.Lock()
				failed = append(failed, err.Error())
				mu.Unlock()
			}
		}(fileID, plan)
	}
	wg.Wait()
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if len(failed) > 0 {
		return srv.jobFailed(start, userID, fmt.Sprintf("%d de %d aulas não saíram: %s", len(failed), len(plans), failed[0]))
	}
	srv.jobEnds(start.ID, userID, `state = 'done', fraction = 1, stage = ?, last_progress = ?, stalled_since = NULL`, "Pronta e salva na Biblioteca.", "Pronta e salva na Biblioteca.")
	return nil
}
