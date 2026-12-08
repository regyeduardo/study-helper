package main

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/regyeduardo/study-helper/api/internal/store"
)

func TestResetLanguagesCreatesVerifiedBackupAndPreservesLibrary(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "estudo.db")
	db, err := store.Open(dbPath)
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	now := "2026-12-08T00:00:00.000Z"
	// Seed user + library item (must be preserved) + legacy language data (must be cleared)
	if _, err := db.Exec(`INSERT INTO user (id, google_sub, email, name, created_at, updated_at) VALUES ('u1', 'sub1', 'u@test.dev', 'Edu', ?, ?)`, now, now); err != nil {
		t.Fatalf("seed user: %v", err)
	}
	if _, err := db.Exec(`INSERT INTO library_items (user_id, id, item_kind, note_type, name, place, meta, created_at, updated_at, seq) VALUES ('u1', 'note1', 'file', 'note', 'Minha Nota', 'app', '{}', ?, ?, 1)`, now, now); err != nil {
		t.Fatalf("seed library: %v", err)
	}
	if _, err := db.Exec(`INSERT INTO lang_languages (user_id, code, name, locale, created_at) VALUES ('u1', 'en', 'Inglês', 'en-US', ?)`, now); err != nil {
		t.Fatalf("seed lang: %v", err)
	}
	if _, err := db.Exec(`INSERT INTO lang_texts (user_id, id, language, title, body, status, created_at) VALUES ('u1', 't1', 'en', 'Mad', 'She is staring', 'ready', ?)`, now); err != nil {
		t.Fatalf("seed lang_texts: %v", err)
	}
	_ = db.Close()

	backup, cleared, err := ResetLanguages(dbPath, filepath.Join(dir, "copias"), time.Date(2026, 12, 8, 1, 0, 0, 0, time.UTC))
	if err != nil {
		t.Fatalf("ResetLanguages: %v", err)
	}
	if cleared < 10 {
		t.Fatalf("expected >= 10 lang tables cleared, got %d", cleared)
	}
	if _, err := os.Stat(backup); err != nil {
		t.Fatalf("backup file missing: %v", err)
	}

	// Re-open DB: library_items and user MUST remain intact; lang_texts MUST be empty.
	db2, err := store.Open(dbPath)
	if err != nil {
		t.Fatalf("reopen db: %v", err)
	}
	defer db2.Close()
	var notesCount, textsCount int
	if err := db2.QueryRow(`SELECT COUNT(*) FROM library_items WHERE id = 'note1'`).Scan(&notesCount); err != nil || notesCount != 1 {
		t.Fatalf("library_items was NOT preserved! count=%d err=%v", notesCount, err)
	}
	if err := db2.QueryRow(`SELECT COUNT(*) FROM lang_texts`).Scan(&textsCount); err != nil || textsCount != 0 {
		t.Fatalf("lang_texts should be empty after reset! count=%d err=%v", textsCount, err)
	}
}
