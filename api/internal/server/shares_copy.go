package server

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
)

// Spec 008 (FR-022, FR-023, SC-007): Copy-shares for Drive and Local items stored in R2 under u/<user>/shares/<shareId>/,
// accepting any deadline (1d, 3d, 7d, never) and counting toward the 10 GB account quota (user.shares_bytes).

type localShareSnapshot struct {
	Title     string         `json:"title"`
	Content   string         `json:"content"`
	Files     []any          `json:"files,omitempty"`
	Folders   []any          `json:"folders,omitempty"`
	Artifacts []any          `json:"artifacts,omitempty"`
	Extra     map[string]any `json:"extra,omitempty"`
}

func shareCopyPrefix(userID, shareID string) string {
	return fmt.Sprintf("u/%s/shares/%s/", userID, shareID)
}

func (srv *Server) createCopyShare(w http.ResponseWriter, r *http.Request, s *Session, itemID, itemKind, title, sourcePlace string, withExams bool, artifacts []string, expiresAt any, root *libraryRow, localSnap *localShareSnapshot, mediaUploadIDs []string) {
	ctx := r.Context()
	shareID := newID()
	prefix := shareCopyPrefix(s.User.ID, shareID)
	objects := map[string][]byte{}
	mimes := map[string]string{}
	var totalBytes int64

	now := ts(srv.now())
	if sourcePlace == "drive" && root != nil {
		refresh, err := srv.driveRefreshToken(s.User.ID)
		if err != nil {
			srv.writeDriveError(w, err)
			return
		}
		ref := parseDriveRef(root.DriveRef)
		var textContent string
		if ref.TextID != "" {
			if raw, err := srv.drive.ReadFile(ctx, s.User.ID, refresh, ref.TextID); err == nil {
				textContent = string(raw)
			}
		}
		var mediaInfo map[string]any
		if ref.MediaID != "" {
			rawMedia, err := srv.drive.ReadFile(ctx, s.User.ID, refresh, ref.MediaID)
			if err != nil {
				srv.writeDriveError(w, err)
				return
			}
			mKey := prefix + "media/" + root.ID
			objects[mKey] = rawMedia
			mimes[mKey] = ref.MediaMime
			totalBytes += int64(len(rawMedia))
			mediaInfo = map[string]any{"mime": ref.MediaMime, "bytes": len(rawMedia)}
		}
		manifest, _ := json.Marshal(map[string]any{
			"id":          shareID,
			"itemId":      root.ID,
			"kind":        itemKind,
			"title":       title,
			"live":        false,
			"sourcePlace": "drive",
			"withExams":   withExams,
			"artifacts":   artifacts,
			"createdAt":   now,
			"expiresAt":   expiresAt,
			"folders":     []any{},
			"files": []map[string]any{{
				"id":           root.ID,
				"noteType":     root.NoteType,
				"name":         title,
				"folderId":     nil,
				"parentFileId": nil,
				"position":     0,
				"meta":         root.Meta,
				"createdAt":    root.CreatedAt,
				"updatedAt":    root.UpdatedAt,
				"parts":        map[string]string{"text": textContent},
				"media":        mediaInfo,
			}},
		})
		objects[prefix+"manifest.json"] = manifest
		mimes[prefix+"manifest.json"] = "application/json"
		totalBytes += int64(len(manifest))
	} else if localSnap != nil {
		folders := localSnap.Folders
		if folders == nil {
			folders = []any{}
		}
		files := localSnap.Files
		if files == nil {
			files = []any{}
		}
		manifest, _ := json.Marshal(map[string]any{
			"id":          shareID,
			"itemId":      itemID,
			"kind":        itemKind,
			"title":       title,
			"live":        false,
			"sourcePlace": "local",
			"withExams":   withExams,
			"createdAt":   now,
			"expiresAt":   expiresAt,
			"content":     localSnap.Content,
			"files":       files,
			"folders":     folders,
			"artifacts":   localSnap.Artifacts,
		})
		objects[prefix+"manifest.json"] = manifest
		mimes[prefix+"manifest.json"] = "application/json"
		totalBytes += int64(len(manifest))
		for _, upID := range mediaUploadIDs {
			u, err := findUpload(srv.db, s.User.ID, upID)
			if err != nil || u == nil || u.Status != "completed" || u.Purpose != "share_copy" {
				continue
			}
			if rd, _, err := srv.cfg.Blobs.Get(ctx, u.Key, nil); err == nil {
				if raw, rErr := readAllLimit(rd, 512<<20); rErr == nil {
					mKey := prefix + "media/" + u.MediaID
					objects[mKey] = raw
					mimes[mKey] = u.Mime
					totalBytes += int64(len(raw))
				}
				rd.Close()
			}
		}
	}

	// Enforce 10 GB account quota BEFORE writing to R2 (FR-023)
	notes, media, reserved, err := srv.space(srv.db, s.User.ID)
	if err != nil {
		fail(w, http.StatusInternalServerError, "internal_error", nil)
		return
	}
	free := max(int64(0), spaceLimit-notes-media-reserved)
	if totalBytes > free {
		fail(w, http.StatusConflict, "quota_exceeded", map[string]any{
			"needed":  totalBytes,
			"free":    free,
			"message": "Não há espaço suficiente na sua cota de 10 GB para guardar a cópia compartilhada.",
		})
		return
	}

	written := []string{}
	for key, data := range objects {
		if err := srv.cfg.Blobs.Put(ctx, key, data, mimes[key], map[string]string{"user": s.User.ID, "part": "share_copy"}); err != nil {
			for _, wk := range written {
				_ = srv.cfg.Blobs.Delete(ctx, wk)
			}
			fail(w, http.StatusBadGateway, "storage_failed", nil)
			return
		}
		written = append(written, key)
	}

	chosen, _ := json.Marshal(artifacts)
	tx, err := srv.db.Begin()
	if err != nil {
		fail(w, http.StatusInternalServerError, "internal_error", nil)
		return
	}
	defer tx.Rollback()
	dbKind := itemKind
	if dbKind == "entrada" {
		dbKind = "file"
	}
	if _, err := tx.Exec(`INSERT INTO shared_links (id, user_id, item_id, item_kind, title, live, with_exams, artifacts, bytes, source_place, expires_at, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, 0, ?, ?, ?, ?, ?, ?, ?)`,
		shareID, s.User.ID, itemID, dbKind, title, boolInt(withExams), string(chosen), totalBytes, sourcePlace, expiresAt, now, now); err != nil {
		fail(w, http.StatusInternalServerError, "internal_error", nil)
		return
	}
	if _, err := tx.Exec(`UPDATE user SET shares_bytes = shares_bytes + ? WHERE id = ?`, totalBytes, s.User.ID); err != nil {
		fail(w, http.StatusInternalServerError, "internal_error", nil)
		return
	}
	if err := tx.Commit(); err != nil {
		fail(w, http.StatusInternalServerError, "internal_error", nil)
		return
	}

	link := &sharedLink{
		ID: shareID, UserID: s.User.ID, ItemID: itemID, ItemKind: dbKind,
		Live: false, SourcePlace: sourcePlace, Bytes: totalBytes,
		WithExams: withExams, Artifacts: artifacts, CreatedAt: now, UpdatedAt: now,
	}
	if val, ok := expiresAt.(string); ok {
		link.ExpiresAt = &val
	}
	srv.notifyShare(s.User.ID, link)
	srv.notifySpace(s.User.ID)
	writeJSON(w, http.StatusCreated, srv.linkOut(link, itemKind, title))
}

// cleanupShareCopy deletes all R2 objects for a copy-share and immediately releases user.shares_bytes (FR-023, SC-007).
func (srv *Server) cleanupShareCopy(ctx context.Context, userID, shareID string) {
	var live int
	var size int64
	var cleaned *string
	if srv.db.QueryRow(`SELECT live, bytes, cleaned_at FROM shared_links WHERE id = ? AND user_id = ?`, shareID, userID).Scan(&live, &size, &cleaned) != nil {
		return
	}
	if live != 0 || cleaned != nil {
		return
	}
	if srv.cfg.Blobs != nil {
		if objs, err := srv.cfg.Blobs.List(ctx, shareCopyPrefix(userID, shareID)); err == nil {
			for _, obj := range objs {
				_ = srv.cfg.Blobs.Delete(ctx, obj.Key)
			}
		}
	}
	now := ts(srv.now())
	tx, err := srv.db.Begin()
	if err != nil {
		return
	}
	defer tx.Rollback()
	res, err := tx.Exec(`UPDATE shared_links SET cleaned_at = ?, updated_at = ? WHERE id = ? AND user_id = ? AND cleaned_at IS NULL`, now, now, shareID, userID)
	if err != nil {
		return
	}
	if changed, _ := res.RowsAffected(); changed > 0 && size > 0 {
		_, _ = tx.Exec(`UPDATE user SET shares_bytes = MAX(0, shares_bytes - ?) WHERE id = ?`, size, userID)
	}
	if tx.Commit() == nil {
		srv.notifySpace(userID)
	}
}

// cleanExpiredShareCopies removes R2 objects and releases quota for every expired copy-share (FR-023, SC-007).
func (srv *Server) cleanExpiredShareCopies(ctx context.Context) {
	now := ts(srv.now())
	rows, err := srv.db.QueryContext(ctx, `SELECT id, user_id FROM shared_links WHERE live = 0 AND cleaned_at IS NULL AND expires_at IS NOT NULL AND expires_at <= ?`, now)
	if err != nil {
		return
	}
	var pairs [][2]string
	for rows.Next() {
		var id, uid string
		if rows.Scan(&id, &uid) == nil {
			pairs = append(pairs, [2]string{id, uid})
		}
	}
	rows.Close()
	for _, p := range pairs {
		srv.cleanupShareCopy(ctx, p[1], p[0])
	}
}

func (srv *Server) loadCopyShareBody(ctx context.Context, link *sharedLink) (map[string]any, error) {
	key := shareCopyPrefix(link.UserID, link.ID) + "manifest.json"
	rd, _, err := srv.cfg.Blobs.Get(ctx, key, nil)
	if err != nil {
		return nil, err
	}
	defer rd.Close()
	raw, err := readAllLimit(rd, 16<<20)
	if err != nil {
		return nil, err
	}
	var body map[string]any
	if err := json.Unmarshal(raw, &body); err != nil {
		return nil, err
	}
	if body == nil {
		body = map[string]any{}
	}
	if _, ok := body["id"]; !ok || body["id"] == "" {
		body["id"] = link.ID
	}
	if _, ok := body["itemId"]; !ok || body["itemId"] == "" {
		body["itemId"] = link.ItemID
	}
	if _, ok := body["kind"]; !ok || body["kind"] == "" {
		body["kind"] = link.ItemKind
	}
	if _, ok := body["title"]; !ok || body["title"] == "" {
		body["title"] = link.Title
	}
	body["live"] = false
	if _, ok := body["sourcePlace"]; !ok || body["sourcePlace"] == "" {
		body["sourcePlace"] = link.SourcePlace
	}
	if _, ok := body["withExams"]; !ok {
		body["withExams"] = link.WithExams
	}
	if _, ok := body["artifacts"]; !ok || body["artifacts"] == nil {
		artifacts := link.Artifacts
		if artifacts == nil {
			artifacts = []string{}
		}
		body["artifacts"] = artifacts
	}
	if _, ok := body["createdAt"]; !ok || body["createdAt"] == "" {
		body["createdAt"] = link.CreatedAt
	}
	body["expiresAt"] = link.ExpiresAt
	if _, ok := body["owner"]; !ok {
		var owner sql.NullString
		_ = srv.db.QueryRow(`SELECT name FROM user WHERE id = ?`, link.UserID).Scan(&owner)
		body["owner"] = map[string]any{"name": owner.String}
	}
	if _, ok := body["folders"]; !ok || body["folders"] == nil {
		body["folders"] = []any{}
	}
	if _, ok := body["files"]; !ok || body["files"] == nil {
		if text, ok := body["content"].(string); ok && text != "" {
			body["files"] = []map[string]any{{
				"id":    link.ItemID,
				"name":  body["title"],
				"parts": map[string]string{"text": text},
			}}
		} else {
			body["files"] = []any{}
		}
	}
	return body, nil
}

func (srv *Server) serveCopyShareContent(w http.ResponseWriter, r *http.Request, link *sharedLink) {
	body, err := srv.loadCopyShareBody(r.Context(), link)
	if err != nil {
		fail(w, http.StatusGone, "share_not_found", nil)
		return
	}
	writeJSON(w, http.StatusOK, body)
}

func (srv *Server) serveCopyShareMedia(w http.ResponseWriter, r *http.Request, link *sharedLink, itemID string) {
	key := shareCopyPrefix(link.UserID, link.ID) + "media/" + itemID
	rd, info, err := srv.cfg.Blobs.Get(r.Context(), key, nil)
	if err != nil {
		fail(w, http.StatusNotFound, "not_found", nil)
		return
	}
	defer rd.Close()
	if info.ContentType != "" {
		w.Header().Set("Content-Type", info.ContentType)
	}
	w.WriteHeader(http.StatusOK)
	_, _ = io.Copy(w, rd)
}

// updateLink (PUT /v1/shares/{id}): updates a copy-share's snapshot while keeping the same URL and adjusting shares_bytes delta.
func (srv *Server) updateLink(w http.ResponseWriter, r *http.Request, s *Session) {
	link, err := scanLink(srv.db.QueryRow(`SELECT `+linkColumns+` FROM shared_links WHERE id = ? AND user_id = ?`, r.PathValue("id"), s.User.ID))
	if errors.Is(err, sql.ErrNoRows) {
		fail(w, http.StatusNotFound, "not_found", nil)
		return
	}
	if err != nil {
		fail(w, http.StatusInternalServerError, "internal_error", nil)
		return
	}
	if link.Live {
		fail(w, http.StatusConflict, "live_share_auto_updates", nil)
		return
	}
	if link.Stopped || link.CleanedAt != nil {
		fail(w, http.StatusConflict, "share_copy_cleaned", nil)
		return
	}
	var body struct {
		LocalSnapshot *localShareSnapshot `json:"localSnapshot"`
	}
	if !readJSON(r, &body) || body.LocalSnapshot == nil {
		fail(w, http.StatusBadRequest, "invalid_body", nil)
		return
	}
	title := body.LocalSnapshot.Title
	if title == "" {
		title = link.Title
	}
	folders := body.LocalSnapshot.Folders
	if folders == nil {
		folders = []any{}
	}
	files := body.LocalSnapshot.Files
	if files == nil {
		files = []any{}
	}
	manifest, _ := json.Marshal(map[string]any{
		"id":          link.ID,
		"itemId":      link.ItemID,
		"kind":        link.ItemKind,
		"title":       title,
		"live":        false,
		"sourcePlace": link.SourcePlace,
		"withExams":   link.WithExams,
		"createdAt":   link.CreatedAt,
		"expiresAt":   link.ExpiresAt,
		"content":     body.LocalSnapshot.Content,
		"files":       files,
		"folders":     folders,
		"artifacts":   body.LocalSnapshot.Artifacts,
	})
	newBytes := int64(len(manifest))
	delta := newBytes - link.Bytes
	if delta > 0 {
		notes, media, reserved, err := srv.space(srv.db, s.User.ID)
		if err != nil {
			fail(w, http.StatusInternalServerError, "internal_error", nil)
			return
		}
		free := max(int64(0), spaceLimit-notes-media-reserved)
		if delta > free {
			fail(w, http.StatusConflict, "quota_exceeded", map[string]any{"needed": delta, "free": free})
			return
		}
	}
	key := shareCopyPrefix(s.User.ID, link.ID) + "manifest.json"
	if err := srv.cfg.Blobs.Put(r.Context(), key, manifest, "application/json", map[string]string{"user": s.User.ID, "part": "share_copy"}); err != nil {
		fail(w, http.StatusBadGateway, "storage_failed", nil)
		return
	}
	now := ts(srv.now())
	tx, err := srv.db.Begin()
	if err != nil {
		fail(w, http.StatusInternalServerError, "internal_error", nil)
		return
	}
	defer tx.Rollback()
	_, _ = tx.Exec(`UPDATE shared_links SET title = ?, bytes = ?, updated_at = ? WHERE id = ?`, title, newBytes, now, link.ID)
	_, _ = tx.Exec(`UPDATE user SET shares_bytes = MAX(0, shares_bytes + ?) WHERE id = ?`, delta, s.User.ID)
	if err := tx.Commit(); err != nil {
		fail(w, http.StatusInternalServerError, "internal_error", nil)
		return
	}
	link.Title, link.Bytes, link.UpdatedAt = title, newBytes, now
	srv.notifyShare(s.User.ID, link)
	srv.notifySpace(s.User.ID)
	writeJSON(w, http.StatusOK, srv.linkOut(link, link.ItemKind, title))
}
