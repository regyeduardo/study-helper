package store

import (
	"path/filepath"
	"testing"
)

func TestMigration0011LanguagesV2TablesAndBackfill(t *testing.T) {
	db, err := Open(filepath.Join(t.TempDir(), "estudo.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer db.Close()

	// Verify global catalog tables exist and enforce constraints.
	if _, err := db.Exec(`INSERT INTO lang_global_items (language, item_id, stage, area, kind, term, display_term, payload_json, r2_key, created_at, updated_at)
		VALUES ('en', 'take_off', 3, 'lexico', 'phrasal_verb', 'take off', 'take off', '{}', 'lang/items/en/take_off.json', '2026-11-30T00:00:00.000Z', '2026-11-30T00:00:00.000Z')`); err != nil {
		t.Fatalf("insert lang_global_items: %v", err)
	}
	if _, err := db.Exec(`INSERT INTO lang_global_items (language, item_id, stage, area, kind, term, display_term, payload_json, r2_key, created_at, updated_at)
		VALUES ('en', 'bad_stage', 4, 'lexico', 'word', 'x', 'x', '{}', 'lang/items/en/x.json', '2026-11-30T00:00:00.000Z', '2026-11-30T00:00:00.000Z')`); err == nil {
		t.Fatalf("expected stage=4 in lang_global_items to fail CHECK constraint")
	}

	if _, err := db.Exec(`INSERT INTO lang_global_cards (language, global_key, item_id, stage, skill, card_type, payload_json, r2_key, created_at)
		VALUES ('en', 'gk_1', 'take_off', 3, 'listen', 'listen_mc', '{}', 'lang/cards/en/gk_1.json', '2026-11-30T00:00:00.000Z')`); err != nil {
		t.Fatalf("insert lang_global_cards: %v", err)
	}
	if _, err := db.Exec(`INSERT INTO lang_global_cards (language, global_key, item_id, stage, skill, card_type, payload_json, r2_key, created_at)
		VALUES ('en', 'gk_bad', 'take_off', 4, 'read', 'mc', '{}', 'lang/cards/en/gk_bad.json', '2026-11-30T00:00:00.000Z')`); err == nil {
		t.Fatalf("expected stage=4 in lang_global_cards to fail CHECK constraint")
	}

	if _, err := db.Exec(`INSERT INTO lang_global_audio (hash, language, voice, text_preview, r2_key, bytes, created_at)
		VALUES ('abc123', 'en', 'af_heart', 'Take off your shoes', 'lang/tts/abc123.mp3', 1024, '2026-11-30T00:00:00.000Z')`); err != nil {
		t.Fatalf("insert lang_global_audio: %v", err)
	}

	if _, err := db.Exec(`INSERT INTO lang_global_equivalences (language, a_form, b_form, created_at)
		VALUES ('en', 'won''t', 'will not', '2026-11-30T00:00:00.000Z')`); err != nil {
		t.Fatalf("insert lang_global_equivalences: %v", err)
	}

	// Verify user + recordings + extended lang_items / lang_cards / lang_text_cards / lang_answers.
	now := "2026-11-30T00:00:00.000Z"
	if _, err := db.Exec(`INSERT INTO user (id, email, name, status, app_enabled, created_at, updated_at) VALUES ('u1', 'u1@example.com', 'U1', 'enabled', 1, ?, ?)`, now, now); err != nil {
		t.Fatalf("insert user: %v", err)
	}
	if _, err := db.Exec(`INSERT INTO lang_languages (user_id, code, name, locale, created_at) VALUES ('u1', 'en', 'Inglês', 'en-US', ?)`, now); err != nil {
		t.Fatalf("insert language: %v", err)
	}
	if _, err := db.Exec(`INSERT INTO lang_items (user_id, language, id, area, kind, label, meaning, stage, source, created_at, updated_at)
		VALUES ('u1', 'en', 'take_off', 'lexico', 'phrasal_verb', 'take off', 'decolar', 3, 'standalone', ?, ?)`, now, now); err != nil {
		t.Fatalf("insert lang_items with stage/source: %v", err)
	}
	if _, err := db.Exec(`INSERT INTO lang_cards (user_id, language, id, item_id, type, skill, stage, global_key, data, created_at)
		VALUES ('u1', 'en', 'c1', 'take_off', 'speak', 'speak', 3, 'gk_1', '{}', ?)`, now); err != nil {
		t.Fatalf("insert lang_cards with stage/global_key: %v", err)
	}
	if _, err := db.Exec(`INSERT INTO lang_answers (user_id, language, text_id, card_id, stage, prompt_lang, ok, created_at)
		VALUES ('u1', 'en', '', 'c1', 'expressions', 'target', 1, ?)`, now); err != nil {
		t.Fatalf("insert lang_answers with expressions stage: %v", err)
	}
	if _, err := db.Exec(`INSERT INTO lang_recordings (id, user_id, language, card_id, r2_key, bytes, duration_ms, created_at, expires_at)
		VALUES ('rec1', 'u1', 'en', 'c1', 'lang/recordings/u1/rec1.wav', 32000, 1000, ?, '2026-12-30T00:00:00.000Z')`, now); err != nil {
		t.Fatalf("insert lang_recordings: %v", err)
	}

	// Idempotent re-migrate
	if err := Migrate(db); err != nil {
		t.Fatalf("re-Migrate: %v", err)
	}
}
