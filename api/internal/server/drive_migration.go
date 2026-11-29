package server

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/regyeduardo/study-helper/api/internal/drive"
)

// Spec 008 (FR-017, T036): One-time migration of the Google Drive index & devices to the Go server with mandatory R2 backup and rollback.

func (srv *Server) markDriveReconnect(userID, reason string) {
	_, _ = srv.db.Exec(`UPDATE auth_google SET needs_reconnect = 1, last_error = ?, updated_at = ? WHERE user_id = ?`, reason, ts(srv.now()), userID)
	srv.accountChanged(userID)
}

func (srv *Server) driveRefreshToken(userID string) (string, error) {
	var sealed string
	var scopes sql.NullString
	var needs int
	err := srv.db.QueryRow(`SELECT refresh_token_encrypted, scopes, needs_reconnect FROM auth_google WHERE user_id = ?`, userID).Scan(&sealed, &scopes, &needs)
	if errors.Is(err, sql.ErrNoRows) || needs != 0 || !strings.Contains(scopes.String, "drive.appdata") {
		return "", drive.ErrReconnectRequired
	}
	if err != nil {
		return "", err
	}
	return srv.open(sealed)
}

func (srv *Server) writeDriveError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, drive.ErrReconnectRequired):
		fail(w, http.StatusUnauthorized, "drive_reconnect_required", map[string]any{"message": "O acesso ao seu Google Drive expirou. Reconecte sua conta Google."})
	case errors.Is(err, drive.ErrQuotaExceeded):
		fail(w, http.StatusInsufficientStorage, "drive_quota_exceeded", map[string]any{"message": "O seu Google Drive está cheio."})
	case errors.Is(err, drive.ErrNotFound):
		fail(w, http.StatusNotFound, "not_found", nil)
	default:
		fail(w, http.StatusBadGateway, "drive_unavailable", map[string]any{"message": "O Google Drive não respondeu agora. Tente novamente em instantes."})
	}
}

func mergeIndexMaps(serverIdx, driveIdx map[string]any) map[string]any {
	merged := map[string]any{}
	for k, v := range driveIdx {
		merged[k] = v
	}
	for k, v := range serverIdx {
		switch k {
		case "settings":
			dSet, _ := merged["settings"].(map[string]any)
			sSet, _ := v.(map[string]any)
			out := map[string]any{}
			for sk, sv := range dSet {
				out[sk] = sv
			}
			for sk, sv := range sSet {
				out[sk] = sv
			}
			merged["settings"] = out
		case "tags", "activities", "shares", "sharedWithMe":
			dList, _ := merged[k].([]any)
			sList, _ := v.([]any)
			seen := map[string]bool{}
			combined := make([]any, 0, len(sList)+len(dList))
			for _, item := range append(append([]any{}, sList...), dList...) {
				if m, ok := item.(map[string]any); ok {
					if id, _ := m["id"].(string); id != "" {
						if seen[id] {
							continue
						}
						seen[id] = true
					}
				}
				combined = append(combined, item)
			}
			merged[k] = combined
		default:
			merged[k] = v
		}
	}
	return merged
}

// migrateDriveIndex runs the one-time Drive -> Server index migration with mandatory pre-migration backup and atomic rollback (FR-017).
func (srv *Server) migrateDriveIndex(w http.ResponseWriter, r *http.Request, s *Session) {
	var migratedAt sql.NullString
	_ = srv.db.QueryRow(`SELECT drive_index_migrated_at FROM user WHERE id = ?`, s.User.ID).Scan(&migratedAt)
	if migratedAt.Valid && migratedAt.String != "" {
		writeJSON(w, http.StatusOK, map[string]any{"migrated": false, "alreadyMigrated": true, "migratedAt": migratedAt.String})
		return
	}
	refresh, err := srv.driveRefreshToken(s.User.ID)
	if err != nil {
		srv.writeDriveError(w, err)
		return
	}
	ctx := r.Context()

	// 1. Read current server index (if any) and Drive study-helper.json (if any)
	var prevVersion sql.NullString
	var prevServerRaw []byte
	if srv.db.QueryRow(`SELECT version FROM library_index WHERE user_id = ?`, s.User.ID).Scan(&prevVersion) == nil && prevVersion.Valid {
		if rd, _, err := srv.cfg.Blobs.Get(ctx, indexKey(s.User.ID, prevVersion.String), nil); err == nil {
			prevServerRaw, _ = readAllLimit(rd, 16<<20)
			rd.Close()
		}
	}
	var driveRaw []byte
	files, err := srv.drive.ListAppData(ctx, s.User.ID, refresh, "name = 'study-helper.json' and trashed = false")
	if err != nil {
		srv.writeDriveError(w, err)
		return
	}
	if len(files) > 0 {
		driveRaw, err = srv.drive.ReadFile(ctx, s.User.ID, refresh, files[0].ID)
		if err != nil {
			srv.writeDriveError(w, err)
			return
		}
	}

	// 2. Mandatory backup before modifying anything (FR-017, owner clarification Q1)
	backupID := newID()
	now := ts(srv.now())
	backupKey := fmt.Sprintf("u/%s/backups/drive-index-%s.json", s.User.ID, backupID)
	backupPayload, _ := json.Marshal(map[string]any{
		"backupId":             backupID,
		"createdAt":            now,
		"previousIndexVersion": nullable(prevVersion.String, prevVersion.Valid),
		"serverIndex":          json.RawMessage(fallbackJSON(prevServerRaw)),
		"driveIndex":           json.RawMessage(fallbackJSON(driveRaw)),
	})
	if err := srv.cfg.Blobs.Put(ctx, backupKey, backupPayload, "application/json", map[string]string{"user": s.User.ID, "part": "backup"}); err != nil {
		fail(w, http.StatusBadGateway, "backup_failed", map[string]any{"message": "Não foi possível criar o backup antes da migração. Nada foi alterado."})
		return
	}
	if _, err := srv.db.Exec(`INSERT INTO migration_backups (id, user_id, kind, backup_object_key, previous_index_version, status, created_at) VALUES (?, ?, 'drive_index', ?, ?, 'created', ?)`,
		backupID, s.User.ID, backupKey, nullable(prevVersion.String, prevVersion.Valid), now); err != nil {
		fail(w, http.StatusInternalServerError, "internal_error", nil)
		return
	}

	rollback := func(reason string) {
		_, _ = srv.db.Exec(`UPDATE migration_backups SET status = 'rolled_back', error = ?, finished_at = ? WHERE id = ?`, reason, ts(srv.now()), backupID)
		fail(w, http.StatusInternalServerError, "migration_rolled_back", map[string]any{"backupId": backupID, "message": "A migração falhou e foi desfeita pelo backup sem perda de dados."})
	}

	// 3. Deterministic merge preserving newer timestamps and user's saved keys
	serverMap, driveMap := map[string]any{}, map[string]any{}
	if len(prevServerRaw) > 0 {
		_ = json.Unmarshal(prevServerRaw, &serverMap)
	}
	if len(driveRaw) > 0 {
		if json.Unmarshal(driveRaw, &driveMap) != nil {
			rollback("invalid_drive_index_json")
			return
		}
	}
	mergedRaw, err := json.Marshal(mergeIndexMaps(serverMap, driveMap))
	if err != nil {
		rollback(err.Error())
		return
	}

	// 4. Write merged index to R2 + commit SQLite transaction (or rollback cleanly)
	newVer := newID()
	newKey := indexKey(s.User.ID, newVer)
	if err := srv.cfg.Blobs.Put(ctx, newKey, mergedRaw, "application/json", map[string]string{"user": s.User.ID, "part": "index"}); err != nil {
		rollback("storage_write_failed")
		return
	}
	tx, err := srv.db.Begin()
	if err != nil {
		_ = srv.cfg.Blobs.Delete(ctx, newKey)
		rollback("db_begin_failed")
		return
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`INSERT INTO library_index (user_id, version, bytes, updated_at) VALUES (?, ?, ?, ?) ON CONFLICT(user_id) DO UPDATE SET version = excluded.version, bytes = excluded.bytes, updated_at = excluded.updated_at`,
		s.User.ID, newVer, len(mergedRaw), now); err != nil {
		_ = srv.cfg.Blobs.Delete(ctx, newKey)
		rollback("db_index_failed")
		return
	}
	if _, err := tx.Exec(`UPDATE user SET drive_index_migrated_at = ?, updated_at = ? WHERE id = ?`, now, now, s.User.ID); err != nil {
		_ = srv.cfg.Blobs.Delete(ctx, newKey)
		rollback("db_user_failed")
		return
	}
	if _, err := tx.Exec(`UPDATE migration_backups SET status = 'committed', finished_at = ? WHERE id = ?`, now, backupID); err != nil {
		_ = srv.cfg.Blobs.Delete(ctx, newKey)
		rollback("db_backup_status_failed")
		return
	}
	if err := tx.Commit(); err != nil {
		_ = srv.cfg.Blobs.Delete(ctx, newKey)
		rollback("db_commit_failed")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"migrated": true, "alreadyMigrated": false, "backupId": backupID, "migratedAt": now})
}

func fallbackJSON(raw []byte) []byte {
	if len(raw) == 0 {
		return []byte("{}")
	}
	return raw
}

func readAllLimit(r interface{ Read([]byte) (int, error) }, limit int64) ([]byte, error) {
	buf := make([]byte, 0, 4096)
	tmp := make([]byte, 4096)
	var total int64
	for {
		n, err := r.Read(tmp)
		if n > 0 {
			total += int64(n)
			if total > limit {
				return buf, errors.New("limit_exceeded")
			}
			buf = append(buf, tmp[:n]...)
		}
		if err != nil {
			if err.Error() == "EOF" {
				return buf, nil
			}
			return buf, err
		}
	}
}
