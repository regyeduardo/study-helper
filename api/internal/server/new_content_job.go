package server

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"sync"

	"github.com/regyeduardo/study-helper/api/internal/generate"
	"github.com/regyeduardo/study-helper/api/internal/sources"
)

// Spec 008 (FR-008, FR-009, FR-010, FR-012): startNewContent and auxiliary Go jobs run natively in the server.

type newContentRequest struct {
	Input       string `json:"input"` // link | url | youtube | text | topic | file
	URL         string `json:"url"`
	Text        string `json:"text"`
	Topic       string `json:"topic"`
	Title       string `json:"title"`
	UploadID    string `json:"uploadId"`
	FileName    string `json:"fileName"`
	Mime        string `json:"mime"`
	Storage     string `json:"storage"` // app | drive | none
	FolderID    string `json:"folderId"`
	Agent       string `json:"agent"`
	Instruction string `json:"instruction"`
	Model       string `json:"model"`
}

// parseNewContentRequest accepts both the flat contract shape (input: "text") and the frontend NewContentRequest shape (input: { kind: "text", text: "..." }, name, prompt).
func parseNewContentRequest(raw json.RawMessage) (newContentRequest, bool) {
	var flat newContentRequest
	if json.Unmarshal(raw, &flat) == nil && flat.Input != "" {
		return flat, true
	}
	var rich struct {
		Agent  string `json:"agent"`
		Name   string `json:"name"`
		Title  string `json:"title"`
		Prompt string `json:"prompt"`
		Input  struct {
			Kind  string `json:"kind"`
			URL   string `json:"url"`
			Text  string `json:"text"`
			Topic string `json:"topic"`
		} `json:"input"`
		FolderID    string `json:"folderId"`
		Storage     string `json:"storage"`
		UploadID    string `json:"uploadId"`
		FileName    string `json:"fileName"`
		Mime        string `json:"mime"`
		Instruction string `json:"instruction"`
		Model       string `json:"model"`
		Models      *struct {
			Write string `json:"write"`
		} `json:"models"`
	}
	if json.Unmarshal(raw, &rich) != nil || rich.Input.Kind == "" {
		return newContentRequest{}, false
	}
	title := strings.TrimSpace(rich.Title)
	if title == "" {
		title = strings.TrimSpace(rich.Name)
	}
	instruction := strings.TrimSpace(rich.Instruction)
	if instruction == "" {
		instruction = strings.TrimSpace(rich.Prompt)
	}
	model := strings.TrimSpace(rich.Model)
	if model == "" && rich.Models != nil {
		model = strings.TrimSpace(rich.Models.Write)
	}
	return newContentRequest{
		Input:       rich.Input.Kind,
		URL:         rich.Input.URL,
		Text:        rich.Input.Text,
		Topic:       rich.Input.Topic,
		Title:       title,
		UploadID:    rich.UploadID,
		FileName:    rich.FileName,
		Mime:        rich.Mime,
		Storage:     rich.Storage,
		FolderID:    rich.FolderID,
		Agent:       rich.Agent,
		Instruction: instruction,
		Model:       model,
	}, true
}

func (srv *Server) cleanupTempUpload(ctx context.Context, userID, uploadID string) {
	if uploadID == "" {
		return
	}
	u, err := findUpload(srv.db, userID, uploadID)
	if err != nil || u == nil {
		return
	}
	if u.Purpose != "temp" && u.Purpose != "local_job" {
		return
	}
	if srv.cfg.Blobs != nil {
		_ = srv.cfg.Blobs.Delete(ctx, u.Key)
	}
	_, _ = srv.db.Exec(`UPDATE uploads SET status = 'abandoned', updated_at = ? WHERE id = ?`, ts(srv.now()), u.ID)
}

func (srv *Server) createNoteInApp(ctx context.Context, userID, folderID, title, noteType, content string, extra map[string]any) (string, error) {
	fileID := newID()
	now := ts(srv.now())
	stamp := srv.stamp()
	var folder any
	var folderVal any
	if strings.TrimSpace(folderID) != "" {
		folder = folderID
		folderVal = folderID
	}
	words := len(strings.Fields(content))
	meta := map[string]any{
		"id":             fileID,
		"name":           title,
		"type":           noteType,
		"folderId":       folderVal,
		"description":    "",
		"status":         "ready",
		"position":       0,
		"favorite":       false,
		"tags":           []any{},
		"parentFileId":   nil,
		"sourceExcerpt":  nil,
		"pendingExcerpt": nil,
		"origin":         nil,
		"generation":     nil,
		"created":        stamp,
		"updated":        stamp,
		"deletedAt":      nil,
		"words":          words,
		"readingMinutes": max(1, (words+199)/200),
		"mastery":        nil,
		"lastReviewedAt": nil,
		"questionCount":  0,
	}
	for k, v := range extra {
		meta[k] = v
	}
	metaRaw, _ := json.Marshal(meta)
	partVer := newID()
	key := partKey(userID, fileID, "text", partVer)
	body := []byte(content)
	if srv.cfg.Blobs != nil {
		if err := srv.cfg.Blobs.Put(ctx, key, body, "text/markdown; charset=utf-8", map[string]string{"user": userID, "item": fileID, "part": "text"}); err != nil {
			return "", err
		}
	}
	partsMap, _ := json.Marshal(map[string]string{"text": partVer})
	tx, err := srv.db.Begin()
	if err != nil {
		return "", err
	}
	defer tx.Rollback()
	seq, err := nextSeq(tx, userID)
	if err != nil {
		return "", err
	}
	if _, err := tx.Exec(`INSERT INTO library_items (user_id, id, item_kind, note_type, name, folder_id, place, meta, parts, note_bytes, created_at, updated_at, rev, seq)
		VALUES (?, ?, 'file', ?, ?, ?, 'app', ?, ?, ?, ?, ?, 1, ?)`,
		userID, fileID, noteType, title, folder, string(metaRaw), string(partsMap), len(body), now, now, seq); err != nil {
		return "", err
	}
	if _, err := tx.Exec(`UPDATE user SET notes_bytes = notes_bytes + ? WHERE id = ?`, len(body), userID); err != nil {
		return "", err
	}
	if err := tx.Commit(); err != nil {
		return "", err
	}
	srv.notifyMap(userID, seq)
	srv.notifySpace(userID)
	return fileID, nil
}

// streamNoteIntoApp pre-creates a note in "generating" status, streams token deltas live via note_stream,
// then persists the final markdown and marks it "ready" (Spec 010 US1).
func (srv *Server) streamNoteIntoApp(
	ctx context.Context,
	start JobStart,
	userID, folderID, title, noteType, streamKind, beatMsg string,
	extra map[string]any,
	write func(callCtx context.Context) (string, error),
) (string, string, error) {
	if extra == nil {
		extra = map[string]any{}
	}
	extra["status"] = "generating"
	fileID, err := srv.createNoteInApp(ctx, userID, folderID, title, noteType, "", extra)
	if err != nil {
		return "", "", err
	}
	emitSnap, _ := srv.newNoteStreamer(userID, fileID, start.ID, streamKind, beatMsg)
	var accMu sync.Mutex
	var acc strings.Builder
	callCtx := generate.WithCallProfile(ctx, generate.CallProfile{
		Stage: "stream_" + streamKind,
		OnDelta: func(delta string) {
			accMu.Lock()
			acc.WriteString(delta)
			cur := acc.String()
			accMu.Unlock()
			emitSnap("writing", cur, 0, 0)
		},
	})
	content, err := write(callCtx)
	if err != nil {
		endStatus := "failed"
		endReason := err.Error()
		if ctx.Err() != nil {
			endStatus = "cancelled"
			endReason = "Cancelado por você."
		}
		srv.live.endStreamWithReason(userID, fileID, start.ID, endStatus, endReason)
		_ = srv.changeNote(userID, fileID, func(row *libraryRow, meta map[string]any) (string, bool) {
			meta["status"] = "pending"
			return row.Name, true
		})
		return fileID, "", err
	}
	if _, err := srv.writePart(ctx, userID, fileID, "text", []byte(content)); err != nil {
		srv.live.endStreamWithReason(userID, fileID, start.ID, "failed", err.Error())
		return fileID, "", err
	}
	_ = srv.changeNote(userID, fileID, func(row *libraryRow, meta map[string]any) (string, bool) {
		meta["status"] = "ready"
		meta["words"] = wordCount(content)
		meta["readingMinutes"] = readingMinutes(content)
		meta["updated"] = srv.stamp()
		return row.Name, true
	})
	srv.live.endStreamWithReason(userID, fileID, start.ID, "done", "")
	return fileID, content, nil
}

func (srv *Server) runStartNewContent(ctx context.Context, start JobStart, userID string, rawArg json.RawMessage) error {
	req, ok := parseNewContentRequest(rawArg)
	if !ok {
		return srv.jobFailed(start, userID, unreadable)
	}
	// Always delete temporary upload ("temp" / "local_job") when job finishes, fails or is cancelled (FR-009).
	if req.UploadID != "" {
		defer srv.cleanupTempUpload(context.Background(), userID, req.UploadID)
	}

	srv.jobSays(start.ID, userID, "Lendo a fonte", nil)
	title := strings.TrimSpace(req.Title)
	var sourceText string
	var err error

	switch req.Input {
	case "link", "url", "youtube":
		if strings.TrimSpace(req.URL) == "" {
			return srv.jobFailed(start, userID, "Informe um link para gerar o conteúdo.")
		}
		resolved, readErr := srv.readLink(ctx, start, userID, req.URL)
		if readErr != nil {
			return srv.jobFailed(start, userID, readErr.Error())
		}
		sourceText = resolved.Content
		if title == "" {
			title = resolved.Title
		}
	case "text":
		sourceText = strings.TrimSpace(req.Text)
		if sourceText == "" {
			return srv.jobFailed(start, userID, "Informe o texto para gerar o conteúdo.")
		}
	case "topic":
		sourceText = strings.TrimSpace(req.Topic)
		if title == "" {
			title = sourceText
		}
		if sourceText == "" {
			return srv.jobFailed(start, userID, "Informe o tema para gerar o conteúdo.")
		}
	case "file":
		if req.UploadID == "" {
			return srv.jobFailed(start, userID, "Arquivo não enviado ao servidor.")
		}
		u, uErr := findUpload(srv.db, userID, req.UploadID)
		if uErr != nil || u == nil || u.Status != "completed" {
			return srv.jobFailed(start, userID, "O envio do arquivo não terminou; tente novamente.")
		}
		name := req.FileName
		if name == "" {
			name = u.FileName
		}
		if title == "" {
			title = strings.TrimSuffix(name, "."+strings.ToLower(strings.TrimPrefix(name[max(0, strings.LastIndex(name, ".")):], ".")))
		}
		reader, _, bErr := srv.cfg.Blobs.Get(ctx, u.Key, nil)
		if bErr != nil {
			return srv.jobFailed(start, userID, "Não foi possível ler o arquivo enviado.")
		}
		rawBytes, rErr := io.ReadAll(io.LimitReader(reader, maxSourceFile))
		reader.Close()
		if rErr != nil {
			return srv.jobFailed(start, userID, "Não foi possível ler o arquivo enviado.")
		}
		kind := sources.DetectKind(name, rawBytes)
		if kind == "media" {
			sourceText = fmt.Sprintf("Arquivo de mídia enviado: %s (%d bytes)", name, len(rawBytes))
		} else {
			sourceText, err = sources.FileText(ctx, name, bytes.NewReader(rawBytes), int64(len(rawBytes)))
			if err != nil {
				return srv.jobFailed(start, userID, err.Error())
			}
		}
	default:
		return srv.jobFailed(start, userID, "Tipo de entrada desconhecido: "+req.Input)
	}

	if title == "" {
		title = "Nova nota"
	}
	var noteContent string
	noteType := "explanation"
	streamKind := "explanation"
	use := "explicacao"
	beatMsg := "Escrevendo a explicação"
	switch strings.ToLower(strings.TrimSpace(req.Agent)) {
	case "lesson", "aula":
		noteType = "class"
		streamKind = "lesson"
		use = "aula"
		beatMsg = "Escrevendo a aula"
	case "meeting", "ata":
		noteType = "meeting"
		streamKind = "ata"
		use = "ata"
		beatMsg = "Escrevendo a ata"
	case "reading":
		noteType = "reading"
	}
	originInput := req.Input
	if originInput == "link" {
		originInput = "url"
	}
	if noteType == "reading" {
		// "Só guardar para ler": saves the source text directly without calling AI.
		noteContent = sourceText
	} else {
		srv.jobSays(start.ID, userID, beatMsg, nil)
		spend := &jobSpending{}
		ask := srv.chatPicked(req.Model, use, "estudo", spend.add)
		if ask == nil {
			return srv.jobFailed(start, userID, "A IA do app não está configurada para Escrita. Avise o administrador.")
		}
		if !srv.isLocalJob(start.ID) {
			extra := map[string]any{
				"origin": map[string]any{"input": originInput, "url": req.URL, "name": req.FileName, "storage": req.Storage},
				"status": "generating",
			}
			fileID, createErr := srv.createNoteInApp(ctx, userID, req.FolderID, title, noteType, "", extra)
			if createErr != nil {
				return srv.jobFailed(start, userID, "Não deu para salvar a nota: "+createErr.Error())
			}
			// Hand back the note id right away so the client closes the dialog and opens the streaming note.
			srv.jobGives(start.ID, userID, map[string]any{"fileId": fileID, "title": title, "noteType": noteType, "place": "app"})
			emitSnap, _ := srv.newNoteStreamer(userID, fileID, start.ID, streamKind, beatMsg)
			var accMu sync.Mutex
			var acc strings.Builder
			callCtx := generate.WithCallProfile(ctx, generate.CallProfile{
				Stage: "stream_" + streamKind,
				OnDelta: func(delta string) {
					accMu.Lock()
					acc.WriteString(delta)
					cur := acc.String()
					accMu.Unlock()
					emitSnap("writing", cur, 0, 0)
				},
			})
			content, streamErr := generate.WriteSimpleNote(callCtx, ask, title, req.Agent, sourceText, req.Instruction)
			if streamErr != nil {
				endStatus := "failed"
				endReason := streamErr.Error()
				if ctx.Err() != nil {
					endStatus = "cancelled"
					endReason = "Cancelado por você."
				}
				srv.live.endStreamWithReason(userID, fileID, start.ID, endStatus, endReason)
				_ = srv.changeNote(userID, fileID, func(row *libraryRow, meta map[string]any) (string, bool) {
					meta["status"] = "pending"
					return row.Name, true
				})
				return srv.jobFailed(start, userID, "A IA não conseguiu escrever a nota: "+streamErr.Error())
			}
			if _, wErr := srv.writePart(ctx, userID, fileID, "text", []byte(content)); wErr != nil {
				srv.live.endStreamWithReason(userID, fileID, start.ID, "failed", wErr.Error())
				return srv.jobFailed(start, userID, "Não deu para salvar a nota: "+wErr.Error())
			}
			_ = srv.changeNote(userID, fileID, func(row *libraryRow, meta map[string]any) (string, bool) {
				meta["status"] = "ready"
				meta["words"] = wordCount(content)
				meta["readingMinutes"] = readingMinutes(content)
				meta["updated"] = srv.stamp()
				return row.Name, true
			})
			srv.live.endStreamWithReason(userID, fileID, start.ID, "done", "")
			if req.UploadID != "" {
				srv.cleanupTempUpload(context.Background(), userID, req.UploadID)
			}
			result, _ := json.Marshal(map[string]any{"fileId": fileID, "title": title, "noteType": noteType, "place": "app"})
			srv.completeJob(start.ID, userID, result)
			return nil
		}
		noteContent, err = generate.WriteSimpleNote(ctx, ask, title, req.Agent, sourceText, req.Instruction)
		if err != nil {
			return srv.jobFailed(start, userID, "A IA não conseguiu escrever a nota: "+err.Error())
		}
	}

	// If this job was requested for a Local note, return the generated note inline (FR-027) without persisting in App library.
	if srv.isLocalJob(start.ID) {
		if req.UploadID != "" {
			srv.cleanupTempUpload(context.Background(), userID, req.UploadID)
		}
		result, _ := json.Marshal(map[string]any{
			"title":    title,
			"noteType": noteType,
			"content":  noteContent,
			"place":    "local",
		})
		return srv.finishLocalOrAccountJob(start, userID, result)
	}

	srv.jobSays(start.ID, userID, "Salvando na biblioteca", nil)
	fileID, err := srv.createNoteInApp(ctx, userID, req.FolderID, title, noteType, noteContent, map[string]any{
		"origin": map[string]any{"input": originInput, "url": req.URL, "name": req.FileName, "storage": req.Storage},
	})
	if err != nil {
		return srv.jobFailed(start, userID, "Não deu para salvar a nota: "+err.Error())
	}
	if req.UploadID != "" {
		srv.cleanupTempUpload(context.Background(), userID, req.UploadID)
	}
	result, _ := json.Marshal(map[string]any{"fileId": fileID, "title": title, "noteType": noteType, "place": "app"})
	srv.completeJob(start.ID, userID, result)
	return nil
}

// runAuxiliaryJob runs provisionalTitle, examDiagnosis, explainGaps, readingExam, acceptCourse and rejectCourse in Go (FR-012).
func (srv *Server) runAuxiliaryJob(ctx context.Context, start JobStart, userID, call string, rawArg json.RawMessage) error {
	var payload struct {
		FileID         string                       `json:"fileId"`
		ArtifactKind   string                       `json:"artifactKind"`
		Answers        any                          `json:"answers"`
		Gaps           []string                     `json:"gaps"`
		WrongQuestions []generate.GapQuestionDetail `json:"wrongQuestions"`
		Options        any                          `json:"options"`
		Plan           struct {
			Title   string `json:"title"`
			Modules []struct {
				Title   string `json:"title"`
				Lessons []struct {
					Title string `json:"title"`
				} `json:"lessons"`
			} `json:"modules"`
		} `json:"plan"`
		LocalNote *struct {
			Name    string `json:"name"`
			Content string `json:"content"`
		} `json:"localNote"`
	}
	_ = json.Unmarshal(rawArg, &payload)

	var noteTitle, noteBody string
	if payload.LocalNote != nil {
		noteTitle = payload.LocalNote.Name
		noteBody = payload.LocalNote.Content
	} else if payload.FileID != "" {
		row, err := findRow(srv.db, userID, payload.FileID)
		if err != nil || row == nil || row.RemovedAt != nil {
			return srv.jobFailed(start, userID, noteGone)
		}
		noteTitle = row.Name
		noteBody = srv.noteText(ctx, userID, row)
	}

	spend := &jobSpending{}
	use := "aula"
	if call == "examDiagnosis" || call == "readingExam" {
		use = "prova"
	} else if call == "provisionalTitle" {
		use = "titulo"
	}
	ask := srv.chatFor(use, "estudo", spend.add)
	if ask == nil {
		return srv.jobFailed(start, userID, "A IA do app não está configurada para este uso. Avise o administrador.")
	}

	srv.jobSays(start.ID, userID, "Processando no servidor", nil)
	var out any
	var err error
	switch call {
	case "provisionalTitle":
		title, e := generate.ProvisionalTitle(ctx, ask, payload.ArtifactKind, noteBody)
		out, err = map[string]any{"title": title}, e
	case "examDiagnosis":
		diag, e := generate.ExamDiagnosis(ctx, ask, noteBody, payload.Answers)
		out, err = map[string]any{"diagnosis": diag}, e
	case "explainGaps":
		if srv.isLocalJob(start.ID) {
			content, e := generate.ExplainGapsDetailed(ctx, ask, noteBody, payload.Gaps, payload.WrongQuestions)
			out, err = map[string]any{"content": content}, e
		} else {
			fid, content, e := srv.streamNoteIntoApp(ctx, start, userID, "", "Lacunas · "+noteTitle, "explanation", "explanation", "Escrevendo a explicação", map[string]any{"parentFileId": optional(strPtrIfNonEmpty(payload.FileID))}, func(callCtx context.Context) (string, error) {
				return generate.ExplainGapsDetailed(callCtx, ask, noteBody, payload.Gaps, payload.WrongQuestions)
			})
			out, err = map[string]any{"fileId": fid, "content": content}, e
		}
	case "readingExam":
		exam, e := generate.ReadingExam(ctx, ask, noteBody, payload.Options)
		out, err = map[string]any{"exam": exam}, e
	case "acceptCourse":
		lessonIDs := []string{}
		priorSummaries := []string{}
		for _, mod := range payload.Plan.Modules {
			for _, lesson := range mod.Lessons {
				instr := "Módulo: " + mod.Title
				if len(priorSummaries) > 0 {
					instr += "\nAulas já geradas neste curso (evite repetir os mesmos tópicos; apenas conecte se necessário):\n- " + strings.Join(priorSummaries, "\n- ")
				}
				if srv.isLocalJob(start.ID) {
					content, e := generate.WriteSimpleNote(ctx, ask, lesson.Title, "lesson", noteBody, instr)
					if e != nil {
						err = e
						break
					}
					priorSummaries = append(priorSummaries, lesson.Title+": "+firstSentenceOf(content))
					continue
				}
				fid, content, ce := srv.streamNoteIntoApp(ctx, start, userID, "", lesson.Title, "lesson", "lesson", "Escrevendo a aula: "+lesson.Title, map[string]any{"parentFileId": optional(strPtrIfNonEmpty(payload.FileID))}, func(callCtx context.Context) (string, error) {
					return generate.WriteSimpleNote(callCtx, ask, lesson.Title, "lesson", noteBody, instr)
				})
				if ce != nil {
					err = ce
					break
				}
				priorSummaries = append(priorSummaries, lesson.Title+": "+firstSentenceOf(content))
				lessonIDs = append(lessonIDs, fid)
			}
			if err != nil {
				break
			}
		}
		out = map[string]any{"title": payload.Plan.Title, "lessonIds": lessonIDs}
	case "rejectCourse":
		if srv.isLocalJob(start.ID) {
			content, e := generate.WriteSimpleNote(ctx, ask, noteTitle, "explanation", noteBody, "")
			out, err = map[string]any{"content": content}, e
		} else {
			fid, content, e := srv.streamNoteIntoApp(ctx, start, userID, "", noteTitle, "explanation", "explanation", "Escrevendo a explicação", map[string]any{"parentFileId": optional(strPtrIfNonEmpty(payload.FileID))}, func(callCtx context.Context) (string, error) {
				return generate.WriteSimpleNote(callCtx, ask, noteTitle, "explanation", noteBody, "")
			})
			out, err = map[string]any{"fileId": fid, "content": content}, e
		}
	default:
		err = errors.New("chamada auxiliar desconhecida")
	}
	if err != nil {
		return srv.jobFailed(start, userID, err.Error())
	}
	rawOut, _ := json.Marshal(out)
	return srv.finishLocalOrAccountJob(start, userID, rawOut)
}

func floatPtr(v float64) *float64 { return &v }

func strPtrIfNonEmpty(s string) *string {
	s = strings.TrimSpace(s)
	if s == "" {
		return nil
	}
	return &s
}

func firstSentenceOf(markdown string) string {
	for _, line := range strings.Split(markdown, "\n") {
		t := strings.TrimSpace(strings.TrimLeft(line, "#-* "))
		if len([]rune(t)) < 12 {
			continue
		}
		if r := []rune(t); len(r) > 160 {
			return strings.TrimSpace(string(r[:160])) + "…"
		}
		return t
	}
	return ""
}
