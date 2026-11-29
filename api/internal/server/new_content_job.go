package server

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/regyeduardo/study-helper/api/internal/generate"
	"github.com/regyeduardo/study-helper/api/internal/sources"
)

// Spec 008 (FR-008, FR-009, FR-010, FR-012): startNewContent and auxiliary Go jobs run natively in the server.

type newContentRequest struct {
	Input       string `json:"input"` // url | youtube | text | topic | file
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

func (srv *Server) runStartNewContent(ctx context.Context, start JobStart, userID string, rawArg json.RawMessage) error {
	req, ok := parseNewContentRequest(rawArg)
	if !ok {
		return srv.jobFailed(start, userID, unreadable)
	}
	// Always delete temporary upload ("Não guardar" / local_job) when job finishes, fails or is cancelled (FR-009).
	if req.UploadID != "" && (req.Storage == "" || req.Storage == "none") {
		defer srv.cleanupTempUpload(context.Background(), userID, req.UploadID)
	}

	srv.jobSays(start.ID, userID, "Lendo a fonte", floatPtr(0.15))
	title := strings.TrimSpace(req.Title)
	var sourceText string
	var err error

	switch req.Input {
	case "url", "youtube":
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
	if req.Agent == "reading" {
		// "Só guardar para ler": saves the source text directly without calling AI.
		noteType = "reading"
		noteContent = sourceText
	} else {
		srv.jobSays(start.ID, userID, "Escrevendo a nota", floatPtr(0.55))
		spend := &jobSpending{}
		ask := srv.chatFor("escrita", "tutor", spend.add)
		if ask == nil {
			return srv.jobFailed(start, userID, "A IA do app não está configurada para Escrita. Avise o administrador.")
		}
		noteContent, err = generate.WriteSimpleNote(ctx, ask, title, req.Agent, sourceText, req.Instruction)
		if err != nil {
			return srv.jobFailed(start, userID, "A IA não conseguiu escrever a nota: "+err.Error())
		}
		srv.countAIUse(userID, &aiTokens{input: int64(len(sourceText) / 4), output: int64(len(noteContent) / 4)})
		if req.Agent == "lesson" || req.Agent == "aula" {
			noteType = "lesson"
		}
	}

	// If this job was requested for a Local note, return the generated note inline (FR-027) without persisting in App library.
	if srv.isLocalJob(start.ID) {
		result, _ := json.Marshal(map[string]any{
			"title":    title,
			"noteType": noteType,
			"content":  noteContent,
			"place":    "local",
		})
		return srv.finishLocalOrAccountJob(start, userID, result)
	}

	srv.jobSays(start.ID, userID, "Salvando na biblioteca", floatPtr(0.9))
	fileID, err := srv.createNoteInApp(ctx, userID, req.FolderID, title, noteType, noteContent, map[string]any{
		"origin": map[string]any{"input": req.Input, "url": req.URL, "name": req.FileName, "storage": req.Storage},
	})
	if err != nil {
		return srv.jobFailed(start, userID, "Não deu para salvar a nota: "+err.Error())
	}
	result, _ := json.Marshal(map[string]any{"fileId": fileID, "title": title, "noteType": noteType, "place": "app"})
	srv.completeJob(start.ID, userID, result)
	return nil
}

// runAuxiliaryJob runs provisionalTitle, examDiagnosis, explainGaps, readingExam, acceptCourse and rejectCourse in Go (FR-012).
func (srv *Server) runAuxiliaryJob(ctx context.Context, start JobStart, userID, call string, rawArg json.RawMessage) error {
	var payload struct {
		FileID       string   `json:"fileId"`
		ArtifactKind string   `json:"artifactKind"`
		Answers      any      `json:"answers"`
		Gaps         []string `json:"gaps"`
		Options      any      `json:"options"`
		Plan         struct {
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
	use := "escrita"
	if call == "examDiagnosis" || call == "readingExam" {
		use = "prova"
	} else if call == "provisionalTitle" {
		use = "artefato"
	}
	ask := srv.chatFor(use, "tutor", spend.add)
	if ask == nil {
		return srv.jobFailed(start, userID, "A IA do app não está configurada para este uso. Avise o administrador.")
	}

	srv.jobSays(start.ID, userID, "Processando no servidor", floatPtr(0.4))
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
		content, e := generate.ExplainGaps(ctx, ask, noteBody, payload.Gaps)
		if e == nil {
			if srv.isLocalJob(start.ID) {
				out = map[string]any{"content": content}
			} else {
				fid, ce := srv.createNoteInApp(ctx, userID, "", "Lacunas · "+noteTitle, "explanation", content, nil)
				out, err = map[string]any{"fileId": fid, "content": content}, ce
			}
		} else {
			err = e
		}
	case "readingExam":
		exam, e := generate.ReadingExam(ctx, ask, noteBody, payload.Options)
		out, err = map[string]any{"exam": exam}, e
	case "acceptCourse":
		lessonIDs := []string{}
		for _, mod := range payload.Plan.Modules {
			for _, lesson := range mod.Lessons {
				content, e := generate.WriteSimpleNote(ctx, ask, lesson.Title, "lesson", noteBody, "Módulo: "+mod.Title)
				if e != nil {
					err = e
					break
				}
				if !srv.isLocalJob(start.ID) {
					fid, ce := srv.createNoteInApp(ctx, userID, "", lesson.Title, "lesson", content, nil)
					if ce != nil {
						err = ce
						break
					}
					lessonIDs = append(lessonIDs, fid)
				}
			}
			if err != nil {
				break
			}
		}
		out = map[string]any{"title": payload.Plan.Title, "lessonIds": lessonIDs}
	case "rejectCourse":
		content, e := generate.WriteSimpleNote(ctx, ask, noteTitle, "explanation", noteBody, "")
		if e == nil {
			if srv.isLocalJob(start.ID) {
				out = map[string]any{"content": content}
			} else {
				fid, ce := srv.createNoteInApp(ctx, userID, "", noteTitle, "explanation", content, nil)
				out, err = map[string]any{"fileId": fid, "content": content}, ce
			}
		} else {
			err = e
		}
	default:
		err = errors.New("chamada auxiliar desconhecida")
	}
	if err != nil {
		return srv.jobFailed(start, userID, err.Error())
	}
	srv.countAIUse(userID, &aiTokens{input: int64(len(noteBody) / 4), output: 100})
	rawOut, _ := json.Marshal(out)
	return srv.finishLocalOrAccountJob(start, userID, rawOut)
}

func floatPtr(v float64) *float64 { return &v }
