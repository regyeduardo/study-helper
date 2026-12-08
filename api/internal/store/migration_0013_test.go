package store

import (
	"database/sql"
	"io/fs"
	"path/filepath"
	"sort"
	"testing"
	"time"

	"github.com/regyeduardo/study-helper/api/migrations"
)

func applyMigrationsUpTo0012(t *testing.T, path string) *sql.DB {
	t.Helper()
	dsn := "file:" + path + "?_pragma=journal_mode(WAL)&_pragma=foreign_keys(1)&_pragma=busy_timeout(5000)"
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	if _, err := db.Exec(`CREATE TABLE IF NOT EXISTS schema_migrations (name TEXT PRIMARY KEY, applied_at TEXT NOT NULL)`); err != nil {
		t.Fatalf("create schema_migrations: %v", err)
	}
	names, err := fs.Glob(migrations.Files, "*.sql")
	if err != nil {
		t.Fatalf("glob migrations: %v", err)
	}
	sort.Strings(names)
	for _, name := range names {
		if name >= "0013_" {
			continue
		}
		body, err := migrations.Files.ReadFile(name)
		if err != nil {
			t.Fatalf("read %s: %v", name, err)
		}
		if _, err := db.Exec(string(body)); err != nil {
			t.Fatalf("exec %s: %v", name, err)
		}
		if _, err := db.Exec(`INSERT INTO schema_migrations (name, applied_at) VALUES (?, ?)`, name, time.Now().UTC().Format(time.RFC3339Nano)); err != nil {
			t.Fatalf("mark %s: %v", name, err)
		}
	}
	return db
}

// Spec 014 (T001 / FR-010): opening a populated pre-0013 DB creates a verified VACUUM INTO backup first,
// wipes legacy personal language history & banned closed cards, and preserves 100% of library_items,
// lang_languages, paid TTS audio (lang_global_audio), and versioned global items (lang_global_items).
func TestMigration0013CreatesVerifiedBackupAndPreservesPaidAssets(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "estudo.db")
	db := applyMigrationsUpTo0012(t, dbPath)

	now := "2026-12-08T14:00:00Z"
	mustExec := func(q string, args ...any) {
		t.Helper()
		if _, err := db.Exec(q, args...); err != nil {
			t.Fatalf("seed %q: %v", q, err)
		}
	}

	mustExec(`INSERT INTO user (id, email, name, created_at, updated_at) VALUES ('u1', 'edu@test.local', 'Edu', ?, ?)`, now, now)
	mustExec(`INSERT INTO library_items (user_id, id, item_kind, note_type, name, place, meta, created_at, updated_at, seq) VALUES ('u1', 'note1', 'file', 'note', 'Minha Nota Importante', 'app', '{}', ?, ?, 1)`, now, now)
	mustExec(`INSERT INTO lang_languages (user_id, code, name, locale, created_at) VALUES ('u1', 'en', 'Inglês', 'en-US', ?)`, now)
	mustExec(`INSERT INTO lang_texts (user_id, id, language, title, body, status, created_at) VALUES ('u1', 't_mad', 'en', 'Mad', 'I dont know your name', 'ready', ?)`, now)
	mustExec(`INSERT INTO lang_items (user_id, language, id, area, kind, label, meaning, data, stage, source, created_at, updated_at) VALUES ('u1', 'en', 'know', 'lexico', 'word', 'know', 'saber', '{}', 1, 'text', ?, ?)`, now, now)
	mustExec(`INSERT INTO lang_cards (user_id, language, id, item_id, type, skill, stage, global_key, data, created_at) VALUES ('u1', 'en', 'c_spoiler', 'know', 'order', 'read', 2, 'gk1', '{"qEn":"Arrange: I dont know"}', ?)`, now)

	// Paid global assets that MUST survive 100%:
	mustExec(`INSERT INTO lang_global_audio (hash, language, voice, text_preview, r2_key, bytes, created_at) VALUES ('h1', 'en', 'af_heart', 'Hello there', 'lang/tts/h1.mp3', 4096, ?)`, now)
	mustExec(`INSERT INTO lang_global_items (language, item_id, stage, area, kind, term, display_term, payload_json, r2_key, created_at, updated_at) VALUES ('en', 'take_off', 3, 'lexico', 'phrasal_verb', 'take off', 'take off', '{"label":"take off","meaning":"decolar"}', 'lang/items/en/take_off.json', ?, ?)`, now, now)
	mustExec(`INSERT INTO lang_global_equivalences (language, a_form, b_form, created_at) VALUES ('en', 'won''t', 'will not', ?)`, now)

	// Banned closed global cards that MUST be wiped:
	mustExec(`INSERT INTO lang_global_cards (language, global_key, item_id, stage, skill, card_type, payload_json, r2_key, created_at) VALUES ('en', 'gk_bad', 'take_off', 3, 'read', 'mc', '{}', 'lang/cards/en/gk_bad.json', ?)`, now)
	_ = db.Close()

	// Now open with store.Open -> triggers verified backup + migration 0013!
	migrated, err := Open(dbPath)
	if err != nil {
		t.Fatalf("Open with 0013: %v", err)
	}
	defer migrated.Close()

	// 1. Verify pre-0013 backup file exists in <dir>/copias/, passes integrity_check, and still holds 't_mad'
	backups, err := filepath.Glob(filepath.Join(dir, "copias", "estudo-pre-0013-*.db"))
	if err != nil || len(backups) != 1 {
		t.Fatalf("expected 1 pre-0013 verified backup in copias/, got %v (err=%v)", backups, err)
	}
	bdb, err := sql.Open("sqlite", backups[0])
	if err != nil {
		t.Fatalf("open backup: %v", err)
	}
	defer bdb.Close()
	var integrity string
	if err := bdb.QueryRow(`PRAGMA integrity_check`).Scan(&integrity); err != nil || integrity != "ok" {
		t.Fatalf("backup integrity_check = %q, err=%v", integrity, err)
	}
	var backupTexts int
	if err := bdb.QueryRow(`SELECT COUNT(*) FROM lang_texts WHERE id = 't_mad'`).Scan(&backupTexts); err != nil || backupTexts != 1 {
		t.Fatalf("backup must contain pre-reset lang_texts row, got %d err=%v", backupTexts, err)
	}

	// 2. Verify migrated DB preserved Library, user language, paid TTS audio, and versioned global items
	countOf := func(table string) int {
		t.Helper()
		var n int
		if err := migrated.QueryRow(`SELECT COUNT(*) FROM ` + table).Scan(&n); err != nil {
			t.Fatalf("count %s: %v", table, err)
		}
		return n
	}
	if countOf("library_items") != 1 {
		t.Fatalf("library_items was NOT preserved!")
	}
	if countOf("lang_languages") != 1 {
		t.Fatalf("lang_languages should remain intact so user keeps active language")
	}
	if countOf("lang_global_audio") != 1 {
		t.Fatalf("paid lang_global_audio was NOT preserved!")
	}
	if countOf("lang_global_items") != 1 {
		t.Fatalf("paid lang_global_items was NOT preserved!")
	}
	if countOf("lang_global_equivalences") != 1 {
		t.Fatalf("lang_global_equivalences was NOT preserved!")
	}

	// 3. Verify legacy personal data & banned closed cards were wiped clean
	for _, wiped := range []string{"lang_texts", "lang_items", "lang_cards", "lang_global_cards"} {
		if got := countOf(wiped); got != 0 {
			t.Fatalf("expected %s to be wiped to 0, got %d", wiped, got)
		}
	}

	// 4. Verify new Spec 014 columns & tables constraints
	var schemaVer int
	if err := migrated.QueryRow(`SELECT schema_version FROM lang_global_items WHERE item_id = 'take_off'`).Scan(&schemaVer); err != nil || schemaVer != 1 {
		t.Fatalf("expected schema_version=1 on legacy global item, got %d err=%v", schemaVer, err)
	}
	if _, err := migrated.Exec(`INSERT INTO lang_structure_state (user_id, language, item_id, status, priority, updated_at) VALUES ('u1', 'en', 'be', 'acquiring', 'critical', ?)`, now); err != nil {
		t.Fatalf("insert critical priority in lang_structure_state: %v", err)
	}
	if _, err := migrated.Exec(`INSERT INTO lang_conversations (id, user_id, language, cefr, scenario_pt, max_turns, status, created_at, updated_at) VALUES ('conv1', 'u1', 'en', 'A2', 'No café', 6, 'active', ?, ?)`, now, now); err != nil {
		t.Fatalf("insert lang_conversations: %v", err)
	}
}
