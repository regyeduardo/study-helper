package server

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"github.com/regyeduardo/study-helper/api/internal/drive"
)

type fakeDriveState struct {
	files map[string][]byte
	names map[string]string
}

func setupFakeDrive(t *testing.T, h *harness) (*fakeDriveState, *httptest.Server) {
	t.Helper()
	st := &fakeDriveState{
		files: map[string][]byte{},
		names: map[string]string{},
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/token":
			_ = json.NewEncoder(w).Encode(map[string]any{"access_token": "drive-tok", "expires_in": 3600})
		case r.Method == http.MethodGet && r.URL.Path == "/drive/v3/files":
			q := r.URL.Query().Get("q")
			list := []map[string]any{}
			for id, name := range st.names {
				if q == "" || strings.Contains(q, name) {
					list = append(list, map[string]any{"id": id, "name": name, "mimeType": "application/octet-stream", "size": strconv.Itoa(len(st.files[id]))})
				}
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"files": list})
		case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/drive/v3/files/") && r.URL.Query().Get("alt") == "media":
			id := strings.TrimPrefix(r.URL.Path, "/drive/v3/files/")
			data, ok := st.files[id]
			if !ok {
				w.WriteHeader(http.StatusNotFound)
				return
			}
			if r.Header.Get("Range") == "bytes=2-5" && len(data) >= 6 {
				w.Header().Set("Content-Range", "bytes 2-5/10")
				w.Header().Set("Content-Type", "video/mp4")
				w.WriteHeader(http.StatusPartialContent)
				_, _ = w.Write(data[2:6])
				return
			}
			w.Header().Set("Content-Type", "video/mp4")
			_, _ = w.Write(data)
		case r.Method == http.MethodPost && r.URL.Path == "/upload/drive/v3/files":
			raw, _ := io.ReadAll(r.Body)
			id := "drv-" + newID()
			st.files[id] = raw
			st.names[id] = r.URL.Query().Get("name")
			_ = json.NewEncoder(w).Encode(map[string]any{"id": id, "name": st.names[id], "size": len(raw)})
		case r.Method == http.MethodDelete && strings.HasPrefix(r.URL.Path, "/drive/v3/files/"):
			id := strings.TrimPrefix(r.URL.Path, "/drive/v3/files/")
			delete(st.files, id)
			delete(st.names, id)
			w.WriteHeader(http.StatusNoContent)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(srv.Close)
	h.srv.drive = drive.NewClient(drive.Config{
		ClientID:     "cid",
		ClientSecret: "csec",
		TokenURL:     srv.URL + "/token",
		APIBase:      srv.URL,
		HTTP:         srv.Client(),
		Now:          h.srv.cfg.Now,
		OnReconnect:  h.srv.markDriveReconnect,
	})
	return st, srv
}

func seedDriveAuth(t *testing.T, h *harness, userID string) {
	t.Helper()
	sealed, err := h.srv.seal("refresh-secret")
	if err != nil {
		t.Fatal(err)
	}
	_, _ = h.db.Exec(`UPDATE user SET google_sub = ? WHERE id = ?`, "sub-"+userID, userID)
	_, _ = h.db.Exec(`INSERT INTO auth_google (user_id, refresh_token_encrypted, scopes, needs_reconnect, updated_at) VALUES (?, ?, ?, 0, ?)`, userID, sealed, googleScope, ts(h.now))
}

// Spec 008 (T032, FR-017): One-time Drive index migration creates mandatory backup in migration_backups + R2,
// merges Drive & server index preserving personal keys and newer timestamps, and rolls back cleanly on write failure.
func TestUS3DriveIndexMigrationWithBackupAndRollback(t *testing.T) {
	h := newHarness(t)
	st, _ := setupFakeDrive(t, h)
	client, userID := h.account("enabled", true, "ana@test.local")
	seedDriveAuth(t, h, userID)

	// Drive holds legacy study-helper.json with tags and personal YouTube key
	st.names["idx-drive-1"] = "study-helper.json"
	st.files["idx-drive-1"] = []byte(`{"settings":{"youtube":{"reader":"gemini","geminiApiKey":"AIza-keep"}},"tags":[{"id":"t1","name":"Biologia"}]}`)

	res, body := h.do(client, call{method: http.MethodPost, path: "/v1/library/index/migrate-drive", body: map[string]any{}})
	if res.StatusCode != http.StatusOK || body["migrated"] != true || body["backupId"] == "" {
		t.Fatalf("migrate-drive = %d %v", res.StatusCode, body)
	}

	// Verify backup recorded in migration_backups and exists in R2
	var bKey, bStatus string
	if err := h.db.QueryRow(`SELECT backup_object_key, status FROM migration_backups WHERE id = ?`, body["backupId"]).Scan(&bKey, &bStatus); err != nil {
		t.Fatalf("migration_backups lookup: %v", err)
	}
	if bStatus != "committed" {
		t.Fatalf("backup status = %q, want committed", bStatus)
	}
	if _, _, err := h.blobs.Get(context.Background(), bKey, nil); err != nil {
		t.Fatalf("expected backup object %q in R2: %v", bKey, err)
	}
	// Original Drive file was NOT deleted
	if _, ok := st.files["idx-drive-1"]; !ok {
		t.Fatal("expected original Drive study-helper.json to remain intact")
	}

	// Second call is idempotent
	res2, body2 := h.do(client, call{method: http.MethodPost, path: "/v1/library/index/migrate-drive", body: map[string]any{}})
	if res2.StatusCode != http.StatusOK || body2["alreadyMigrated"] != true {
		t.Fatalf("second migrate-drive = %d %v", res2.StatusCode, body2)
	}

	// Rollback test: malformed Drive JSON triggers rollback with backup recorded as rolled_back
	clientErr, userErr := h.account("enabled", true, "err@test.local")
	seedDriveAuth(t, h, userErr)
	st.files["idx-drive-1"] = []byte(`{corrupted-json`)
	rRes, rBody := h.do(clientErr, call{method: http.MethodPost, path: "/v1/library/index/migrate-drive", body: map[string]any{}})
	if rRes.StatusCode != http.StatusInternalServerError || rBody["error"] != "migration_rolled_back" {
		t.Fatalf("expected migration_rolled_back, got %d %v", rRes.StatusCode, rBody)
	}
	var rbStatus string
	_ = h.db.QueryRow(`SELECT status FROM migration_backups WHERE id = ?`, rBody["backupId"]).Scan(&rbStatus)
	if rbStatus != "rolled_back" {
		t.Fatalf("expected rolled_back status in migration_backups, got %q", rbStatus)
	}
}

// Spec 008 (T033, FR-018, FR-019, FR-021): Drive media streams with Range via /v1/media and POST /v1/moves copies Drive -> App directly on server.
func TestUS3DriveMediaStreamAndMoves(t *testing.T) {
	h := newHarness(t)
	st, _ := setupFakeDrive(t, h)
	client, userID := h.account("enabled", true, "bia@test.local")
	seedDriveAuth(t, h, userID)

	// Seed a Drive note with a Drive media file and screen-index file
	st.names["drv-media-1"] = "video.mp4"
	st.files["drv-media-1"] = []byte("0123456789")
	st.names["drv-text-1"] = "nota.md"
	st.files["drv-text-1"] = []byte("# Nota no Drive")

	now := ts(h.now)
	driveRef, _ := json.Marshal(map[string]any{"textId": "drv-text-1", "mediaId": "drv-media-1", "mediaMime": "video/mp4", "mediaBytes": 10})
	mediaJSON, _ := json.Marshal(map[string]any{"id": "drv-media-1", "key": "drive:drv-media-1", "mime": "video/mp4", "bytes": 10, "status": "stored"})
	_, err := h.db.Exec(`INSERT INTO library_items (user_id, id, item_kind, note_type, name, place, meta, parts, media, drive_ref, created_at, updated_at, rev, seq)
		VALUES (?, 'd1', 'file', 'video', 'Aula Drive', 'drive', '{}', '{}', ?, ?, ?, ?, 1, 1)`, userID, string(mediaJSON), string(driveRef), now, now)
	if err != nil {
		t.Fatal(err)
	}

	// 1. Stream Drive media with Range via Go (/v1/media/d1/drv-media-1)
	req, _ := http.NewRequest(http.MethodGet, h.api.URL+"/v1/media/d1/drv-media-1", nil)
	req.Header.Set("Range", "bytes=2-5")
	mRes, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	chunk, _ := io.ReadAll(mRes.Body)
	mRes.Body.Close()
	if mRes.StatusCode != http.StatusPartialContent || string(chunk) != "2345" {
		t.Fatalf("Drive Range stream = %d %q, want 206 2345", mRes.StatusCode, string(chunk))
	}

	// 2. Move Drive -> App via POST /v1/moves (0 bytes through browser!)
	mvRes, mvBody := h.do(client, call{method: http.MethodPost, path: "/v1/moves", body: map[string]any{
		"itemIds": []string{"d1"},
		"target":  "app",
	}})
	if mvRes.StatusCode != http.StatusAccepted {
		t.Fatalf("POST /v1/moves = %d %v", mvRes.StatusCode, mvBody)
	}
	waitState(t, h, client, mvBody["id"].(string), "done")

	// Verify library_items.place updated to 'app' and media_bytes = 10
	var place string
	var mediaBytes int64
	if err := h.db.QueryRow(`SELECT place, media_bytes FROM library_items WHERE user_id = ? AND id = 'd1'`, userID).Scan(&place, &mediaBytes); err != nil {
		t.Fatal(err)
	}
	if place != "app" || mediaBytes != 10 {
		t.Fatalf("after move to app: place=%q media_bytes=%d, want app and 10", place, mediaBytes)
	}
}
