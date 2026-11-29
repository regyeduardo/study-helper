package store

import (
	"database/sql"
	"path/filepath"
	"testing"
)

// Spec 008 (T004, data-model.md): migration 0008_all_in_go.sql extends user, auth_google, uploads, jobs and shared_links
// and adds migration_backups with all CHECK constraints intact and idempotent re-application.
func TestMigration0008AllInGo(t *testing.T) {
	path := filepath.Join(t.TempDir(), "estudo.db")
	db, err := Open(path)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer db.Close()

	// idempotent re-run
	if err := Migrate(db); err != nil {
		t.Fatalf("re-migrate: %v", err)
	}

	now := "2026-11-28T22:00:00Z"
	// 1. user: shares_bytes >= 0 and drive_index_migrated_at
	if _, err := db.Exec(`INSERT INTO user (id, email, shares_bytes, drive_index_migrated_at, created_at, updated_at) VALUES ('u1', 'a@test.local', 1024, ?, ?, ?)`, now, now, now); err != nil {
		t.Fatalf("insert user with shares_bytes: %v", err)
	}
	if _, err := db.Exec(`UPDATE user SET shares_bytes = -1 WHERE id = 'u1'`); err == nil {
		t.Fatal("expected CHECK constraint failure for negative shares_bytes")
	}

	// 2. auth_google: needs_reconnect IN (0, 1) and last_error
	if _, err := db.Exec(`INSERT INTO auth_google (user_id, refresh_token_encrypted, scopes, needs_reconnect, last_error, updated_at) VALUES ('u1', 'enc', 'drive.appdata', 1, 'invalid_grant', ?)`, now); err != nil {
		t.Fatalf("insert auth_google: %v", err)
	}
	if _, err := db.Exec(`UPDATE auth_google SET needs_reconnect = 2 WHERE user_id = 'u1'`); err == nil {
		t.Fatal("expected CHECK constraint failure for needs_reconnect = 2")
	}

	// 3. migration_backups: kind IN ('drive_index') and status IN ('created','committed','rolled_back','failed')
	if _, err := db.Exec(`INSERT INTO migration_backups (id, user_id, kind, backup_object_key, previous_index_version, status, created_at) VALUES ('m1', 'u1', 'drive_index', 'u/u1/backups/m1.json', 'v1', 'created', ?)`, now); err != nil {
		t.Fatalf("insert migration_backups: %v", err)
	}
	if _, err := db.Exec(`INSERT INTO migration_backups (id, user_id, kind, backup_object_key, status, created_at) VALUES ('m2', 'u1', 'other', 'k', 'created', ?)`, now); err == nil {
		t.Fatal("expected CHECK failure for invalid migration_backups.kind")
	}
	if _, err := db.Exec(`INSERT INTO migration_backups (id, user_id, kind, backup_object_key, status, created_at) VALUES ('m3', 'u1', 'drive_index', 'k', 'unknown', ?)`, now); err == nil {
		t.Fatal("expected CHECK failure for invalid migration_backups.status")
	}

	// 4. uploads: purpose IN ('media','temp','local_job','share_copy') and expires_at
	for _, purpose := range []string{"media", "temp", "local_job", "share_copy"} {
		if _, err := db.Exec(`INSERT INTO uploads (id, user_id, item_id, media_id, object_key, file_name, mime, declared_bytes, purpose, expires_at, created_at, updated_at) VALUES (?, 'u1', '', ?, 'k', 'f.docx', 'application/pdf', 10, ?, ?, ?, ?)`,
			"up-"+purpose, "m-"+purpose, purpose, now, now, now); err != nil {
			t.Fatalf("insert upload purpose=%s: %v", purpose, err)
		}
	}
	if _, err := db.Exec(`INSERT INTO uploads (id, user_id, item_id, media_id, object_key, file_name, mime, declared_bytes, purpose, created_at, updated_at) VALUES ('up-bad', 'u1', '', 'm-bad', 'k', 'f', 'application/pdf', 10, 'bogus', ?, ?)`, now, now); err == nil {
		t.Fatal("expected CHECK failure for invalid uploads.purpose")
	}

	// 5. jobs: scope IN ('account','local'), temp_upload_id, result_expires_at, result_acked_at
	if _, err := db.Exec(`INSERT INTO jobs (id, user_id, call, kind, title, request, state, scope, temp_upload_id, result_expires_at, result_acked_at, created_at, updated_at) VALUES ('j1', 'u1', 'startNewContent', 'new', 'T', '{}', 'queued', 'local', 'up-local_job', ?, NULL, ?, ?)`, now, now, now); err != nil {
		t.Fatalf("insert local job: %v", err)
	}
	if _, err := db.Exec(`INSERT INTO jobs (id, user_id, call, kind, title, request, state, scope, created_at, updated_at) VALUES ('j2', 'u1', 'startNewContent', 'new', 'T', '{}', 'queued', 'remote', ?, ?)`, now, now); err == nil {
		t.Fatal("expected CHECK failure for invalid jobs.scope")
	}

	// 6. shared_links: source_place IN ('app','drive','local') and cleaned_at
	if _, err := db.Exec(`INSERT INTO shared_links (id, user_id, item_id, item_kind, title, live, bytes, source_place, cleaned_at, created_at, updated_at) VALUES ('s1', 'u1', 'i1', 'file', 'Nota', 0, 500, 'drive', NULL, ?, ?)`, now, now); err != nil {
		t.Fatalf("insert shared_links: %v", err)
	}
	if _, err := db.Exec(`INSERT INTO shared_links (id, user_id, item_id, item_kind, title, live, bytes, source_place, created_at, updated_at) VALUES ('s2', 'u1', 'i1', 'file', 'Nota', 0, 500, 'cloud', ?, ?)`, now, now); err == nil {
		t.Fatal("expected CHECK failure for invalid shared_links.source_place")
	}

	// Verify index shared_links_copy_cleanup exists
	var idxName sql.NullString
	if err := db.QueryRow(`SELECT name FROM sqlite_master WHERE type = 'index' AND name = 'shared_links_copy_cleanup'`).Scan(&idxName); err != nil || !idxName.Valid {
		t.Fatalf("expected index shared_links_copy_cleanup to exist, got err=%v", err)
	}
}
