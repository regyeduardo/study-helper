package store

import (
	"path/filepath"
	"testing"
)

func TestMigration0010YoutubeCacheAndAuthTables(t *testing.T) {
	db, err := Open(filepath.Join(t.TempDir(), "estudo.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer db.Close()

	// 1. youtube_transcript_cache accepts valid rows and enforces constraints
	if _, err := db.Exec(`INSERT INTO youtube_transcript_cache (video_id, lang_key, title, language, auto_generated, content, source_route, fetched_at, expires_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		"dQw4w9WgXcQ", "pt", "Aula", "pt", 0, "Texto válido", "innertube", "2026-11-29T00:00:00Z", "2026-12-29T00:00:00Z"); err != nil {
		t.Fatalf("insert youtube_transcript_cache: %v", err)
	}
	if _, err := db.Exec(`INSERT INTO youtube_transcript_cache (video_id, lang_key, title, language, auto_generated, content, source_route, fetched_at, expires_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		"dQw4w9WgXcQ", "en", "Aula", "en", 0, "   ", "supadata", "2026-11-29T00:00:00Z", "2026-12-29T00:00:00Z"); err == nil {
		t.Fatalf("expected empty content to violate CHECK constraint")
	}
	if _, err := db.Exec(`INSERT INTO youtube_transcript_cache (video_id, lang_key, title, language, auto_generated, content, source_route, fetched_at, expires_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		"dQw4w9WgXcQ", "es", "Aula", "es", 0, "ok", "invalid_route", "2026-11-29T00:00:00Z", "2026-12-29T00:00:00Z"); err == nil {
		t.Fatalf("expected invalid source_route to violate CHECK constraint")
	}

	// 2. oauth_states enforces client_mode enum
	if _, err := db.Exec(`INSERT INTO oauth_states (state, verifier, return_to, client_mode, expires_at) VALUES (?, ?, ?, ?, ?)`,
		"st-1", "ver-1", "/biblioteca", "standalone", "2026-11-29T01:00:00Z"); err != nil {
		t.Fatalf("insert oauth_states: %v", err)
	}
	if _, err := db.Exec(`INSERT INTO oauth_states (state, verifier, return_to, client_mode, expires_at) VALUES (?, ?, ?, ?, ?)`,
		"st-2", "ver-2", "/", "desktop_invalid", "2026-11-29T01:00:00Z"); err == nil {
		t.Fatalf("expected invalid client_mode to violate CHECK constraint")
	}

	// 3. auth_exchange_codes accepts valid rows
	if _, err := db.Exec(`INSERT INTO auth_exchange_codes (code_hash, user_id, device_id, session_token, expires_at) VALUES (?, ?, ?, ?, ?)`,
		"hash-1", "u-1", "d-1", "enc-tok", "2026-11-29T00:02:00Z"); err != nil {
		t.Fatalf("insert auth_exchange_codes: %v", err)
	}

	// Idempotent re-migrate
	if err := Migrate(db); err != nil {
		t.Fatalf("re-Migrate: %v", err)
	}
}
