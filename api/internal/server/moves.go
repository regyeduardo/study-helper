package server

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
)

// Spec 008 (FR-021, T038): POST /v1/moves executes Drive <-> App transfers directly on the Go server (0 bytes through browser).

type moveRequest struct {
	ItemIDs []string `json:"itemIds"`
	Target  string   `json:"target"` // "app" | "drive"
}

func (srv *Server) createMove(w http.ResponseWriter, r *http.Request, s *Session) {
	var req moveRequest
	if !readJSON(r, &req) || len(req.ItemIDs) == 0 || (req.Target != "app" && req.Target != "drive") {
		fail(w, http.StatusBadRequest, "invalid_body", nil)
		return
	}
	if _, err := srv.driveRefreshToken(s.User.ID); err != nil {
		srv.writeDriveError(w, err)
		return
	}
	// Pre-check 10 GB quota when moving into App
	if req.Target == "app" {
		var needed int64
		for _, id := range req.ItemIDs {
			row, err := findRow(srv.db, s.User.ID, id)
			if err != nil || row == nil || row.RemovedAt != nil {
				continue
			}
			ref := parseDriveRef(row.DriveRef)
			needed += ref.MediaBytes
			if row.Media != nil && ref.MediaBytes == 0 {
				needed += row.Media.Bytes
			}
		}
		notes, media, reserved, err := srv.space(srv.db, s.User.ID)
		if err == nil {
			free := max(int64(0), spaceLimit-notes-media-reserved)
			if needed > free {
				fail(w, http.StatusConflict, "quota_exceeded", map[string]any{"needed": needed, "free": free})
				return
			}
		}
	}

	title := "Levar para o App"
	if req.Target == "drive" {
		title = "Levar para o Google Drive"
	}
	argRaw, _ := json.Marshal(req)
	reqRaw, _ := json.Marshal(map[string]any{"call": "moveItems", "args": []json.RawMessage{argRaw}})
	id := newID()
	now := ts(srv.now())
	if _, err := srv.db.Exec(`INSERT INTO jobs (id, user_id, call, kind, title, request, state, created_at, updated_at) VALUES (?, ?, 'moveItems', 'move', ?, ?, 'queued', ?, ?)`,
		id, s.User.ID, title, string(reqRaw), now, now); err != nil {
		fail(w, http.StatusInternalServerError, "internal_error", nil)
		return
	}
	srv.notifyJob(s.User.ID, id)
	srv.wakeJobs()
	job, _ := srv.findJob(id, s.User.ID)
	writeJSON(w, http.StatusAccepted, srv.jobOut(job))
}

func (srv *Server) runMoveItems(ctx context.Context, start JobStart, userID string, rawArg json.RawMessage) error {
	var req moveRequest
	if json.Unmarshal(rawArg, &req) != nil || len(req.ItemIDs) == 0 {
		return srv.jobFailed(start, userID, unreadable)
	}
	refresh, err := srv.driveRefreshToken(userID)
	if err != nil {
		return srv.jobFailed(start, userID, "O acesso ao Google Drive expirou. Reconecte sua conta Google.")
	}
	moved := []string{}
	total := len(req.ItemIDs)
	for i, itemID := range req.ItemIDs {
		frac := float64(i) / float64(max(1, total))
		srv.jobSays(start.ID, userID, fmt.Sprintf("Copiando item %d de %d", i+1, total), &frac)
		row, err := findRow(srv.db, userID, itemID)
		if err != nil || row == nil || row.RemovedAt != nil {
			continue
		}
		if req.Target == "app" {
			if err := srv.moveItemDriveToApp(ctx, userID, refresh, row); err != nil {
				return srv.jobFailed(start, userID, "Falha ao mover para o App (origem preservada intacta): "+err.Error())
			}
		} else {
			if err := srv.moveItemAppToDrive(ctx, userID, refresh, row); err != nil {
				return srv.jobFailed(start, userID, "Falha ao mover para o Drive (origem preservada intacta): "+err.Error())
			}
		}
		moved = append(moved, itemID)
	}
	res, _ := json.Marshal(map[string]any{"movedIds": moved, "target": req.Target})
	srv.completeJob(start.ID, userID, res)
	return nil
}

func (srv *Server) moveItemDriveToApp(ctx context.Context, userID, refresh string, row *libraryRow) error {
	ref := parseDriveRef(row.DriveRef)
	var copiedKeys []string
	cleanup := func() {
		for _, k := range copiedKeys {
			_ = srv.cfg.Blobs.Delete(ctx, k)
		}
	}

	var noteBytes, mediaBytes int64
	partsMap := map[string]any{}
	if ref.TextID != "" {
		rawText, err := srv.drive.ReadFile(ctx, userID, refresh, ref.TextID)
		if err != nil {
			return err
		}
		ver := newID()
		key := fmt.Sprintf("u/%s/i/%s/p/text/%s", userID, row.ID, ver)
		if err := srv.cfg.Blobs.Put(ctx, key, rawText, "text/markdown; charset=utf-8", map[string]string{"user": userID, "item": row.ID, "part": "text"}); err != nil {
			return err
		}
		copiedKeys = append(copiedKeys, key)
		noteBytes += int64(len(rawText))
		partsMap["text"] = map[string]any{"version": ver, "bytes": len(rawText), "key": key}
	}

	// Copy screen-index along with the note if present (clarification Q2 / FR-021)
	if ref.ScreenIndexID != "" {
		if rawIdx, err := srv.drive.ReadFile(ctx, userID, refresh, ref.ScreenIndexID); err == nil {
			ver := newID()
			key := fmt.Sprintf("u/%s/i/%s/p/screen-index/%s", userID, row.ID, ver)
			if err := srv.cfg.Blobs.Put(ctx, key, rawIdx, "application/json", map[string]string{"user": userID, "item": row.ID, "part": "screen-index"}); err == nil {
				copiedKeys = append(copiedKeys, key)
				noteBytes += int64(len(rawIdx))
				partsMap["screen-index"] = map[string]any{"version": ver, "bytes": len(rawIdx), "key": key}
			}
		}
	}

	var newMedia *mediaRef
	if ref.MediaID != "" {
		rawMedia, err := srv.drive.ReadFile(ctx, userID, refresh, ref.MediaID)
		if err != nil {
			cleanup()
			return err
		}
		mediaID := newID()
		key := fmt.Sprintf("u/%s/i/%s/media/%s", userID, row.ID, mediaID)
		mime := ref.MediaMime
		if mime == "" && row.Media != nil {
			mime = row.Media.Mime
		}
		if err := srv.cfg.Blobs.Put(ctx, key, rawMedia, mime, map[string]string{"user": userID, "item": row.ID, "part": "media"}); err != nil {
			cleanup()
			return err
		}
		copiedKeys = append(copiedKeys, key)
		mediaBytes = int64(len(rawMedia))
		newMedia = &mediaRef{ID: mediaID, Key: key, Mime: mime, Bytes: mediaBytes, Status: "stored"}
	}

	// Atomic DB switch — only after destination write succeeded
	tx, err := srv.db.Begin()
	if err != nil {
		cleanup()
		return err
	}
	defer tx.Rollback()
	seq, err := nextSeq(tx, userID)
	if err != nil {
		cleanup()
		return err
	}
	partsJSON, _ := json.Marshal(partsMap)
	var mediaJSON any
	if newMedia != nil {
		b, _ := json.Marshal(newMedia)
		mediaJSON = string(b)
	}
	if _, err := tx.Exec(`UPDATE library_items SET place = 'app', parts = ?, media = ?, note_bytes = ?, media_bytes = ?, drive_ref = NULL, rev = rev + 1, seq = ?, updated_at = ? WHERE user_id = ? AND id = ?`,
		string(partsJSON), mediaJSON, noteBytes, mediaBytes, seq, ts(srv.now()), userID, row.ID); err != nil {
		cleanup()
		return err
	}
	if _, err := tx.Exec(`UPDATE user SET notes_bytes = notes_bytes + ?, media_bytes = media_bytes + ? WHERE id = ?`, noteBytes, mediaBytes, userID); err != nil {
		cleanup()
		return err
	}
	if err := tx.Commit(); err != nil {
		cleanup()
		return err
	}
	// Remove Drive originals only AFTER App commit succeeded
	if ref.TextID != "" {
		_ = srv.drive.DeleteFile(ctx, userID, refresh, ref.TextID)
	}
	if ref.MediaID != "" {
		_ = srv.drive.DeleteFile(ctx, userID, refresh, ref.MediaID)
	}
	if ref.ScreenIndexID != "" {
		_ = srv.drive.DeleteFile(ctx, userID, refresh, ref.ScreenIndexID)
	}
	srv.notifyMap(userID, seq)
	srv.notifySpace(userID)
	return nil
}

func (srv *Server) moveItemAppToDrive(ctx context.Context, userID, refresh string, row *libraryRow) error {
	ref := driveRefInfo{}
	if text := srv.readPart(ctx, userID, row, "text"); text != "" {
		id, err := srv.drive.UploadBytes(ctx, userID, refresh, "", row.ID+".md", "text/markdown", []byte(text))
		if err != nil {
			return err
		}
		ref.TextID = id
	}
	if idx := srv.readPart(ctx, userID, row, screenIndexPart); idx != "" {
		if id, err := srv.drive.SaveScreenIndex(ctx, userID, refresh, row.ID, []byte(idx)); err == nil {
			ref.ScreenIndexID = id
		}
	}
	var newMedia *mediaRef
	if row.Media != nil && row.Media.Status == "stored" && srv.cfg.Blobs != nil {
		rd, _, err := srv.cfg.Blobs.Get(ctx, row.Media.Key, nil)
		if err != nil {
			return err
		}
		raw, rErr := readAllLimit(rd, 512<<20)
		rd.Close()
		if rErr != nil {
			return rErr
		}
		id, err := srv.drive.UploadBytes(ctx, userID, refresh, "", row.Media.ID, row.Media.Mime, raw)
		if err != nil {
			return err
		}
		ref.MediaID = id
		ref.MediaMime = row.Media.Mime
		ref.MediaBytes = int64(len(raw))
		newMedia = &mediaRef{ID: id, Key: "drive:" + id, Mime: row.Media.Mime, Bytes: int64(len(raw)), Status: "stored"}
	}
	tx, err := srv.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	seq, err := nextSeq(tx, userID)
	if err != nil {
		return err
	}
	refJSON, _ := json.Marshal(ref)
	var mediaJSON any
	if newMedia != nil {
		b, _ := json.Marshal(newMedia)
		mediaJSON = string(b)
	}
	if _, err := tx.Exec(`UPDATE library_items SET place = 'drive', parts = '{}', media = ?, note_bytes = 0, media_bytes = 0, drive_ref = ?, rev = rev + 1, seq = ?, updated_at = ? WHERE user_id = ? AND id = ?`,
		mediaJSON, string(refJSON), seq, ts(srv.now()), userID, row.ID); err != nil {
		return err
	}
	if _, err := tx.Exec(`UPDATE user SET notes_bytes = MAX(0, notes_bytes - ?), media_bytes = MAX(0, media_bytes - ?) WHERE id = ?`, row.NoteBytes, row.MediaBytes, userID); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	srv.notifyMap(userID, seq)
	srv.notifySpace(userID)
	return nil
}
