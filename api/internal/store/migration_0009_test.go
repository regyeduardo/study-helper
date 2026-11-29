package store

import (
	"database/sql"
	"path/filepath"
	"testing"
)

// Spec 009 (T002/T003, data-model.md): migration 0009_generation_metrics.sql adds jobs.lane,
// creates generation_metrics with all CHECK constraints and indexes, and extends ai_usage
// with cached_input_tokens and cost_usd.
func TestMigration0009GenerationMetrics(t *testing.T) {
	path := filepath.Join(t.TempDir(), "estudo.db")
	db, err := Open(path)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer db.Close()

	// Idempotent re-run
	if err := Migrate(db); err != nil {
		t.Fatalf("re-migrate: %v", err)
	}

	now := "2026-11-29T05:00:00Z"
	if _, err := db.Exec(`INSERT INTO user (id, email, created_at, updated_at) VALUES ('u1', 'u1@test.local', ?, ?)`, now, now); err != nil {
		t.Fatalf("insert user: %v", err)
	}

	// 1. jobs.lane defaults to 'text', accepts 'media', rejects others
	if _, err := db.Exec(`INSERT INTO jobs (id, user_id, call, kind, title, request, state, created_at, updated_at) VALUES ('j1', 'u1', 'generateArtifact', 'cards', 'T', '{}', 'queued', ?, ?)`, now, now); err != nil {
		t.Fatalf("insert default lane job: %v", err)
	}
	var lane string
	if err := db.QueryRow(`SELECT lane FROM jobs WHERE id = 'j1'`).Scan(&lane); err != nil || lane != "text" {
		t.Fatalf("expected default lane='text', got %q err=%v", lane, err)
	}
	if _, err := db.Exec(`INSERT INTO jobs (id, user_id, call, kind, title, request, state, lane, created_at, updated_at) VALUES ('j2', 'u1', 'transcribeNote', 'transcribe', 'T', '{}', 'queued', 'media', ?, ?)`, now, now); err != nil {
		t.Fatalf("insert media lane job: %v", err)
	}
	if _, err := db.Exec(`INSERT INTO jobs (id, user_id, call, kind, title, request, state, lane, created_at, updated_at) VALUES ('j3', 'u1', 'transcribeNote', 'transcribe', 'T', '{}', 'queued', 'invalid', ?, ?)`, now, now); err == nil {
		t.Fatal("expected CHECK constraint failure for invalid jobs.lane")
	}

	// 2. generation_metrics inserts and CHECK constraints
	if _, err := db.Exec(`
		INSERT INTO generation_metrics (
			id, job_id, user_id, job_kind, use_name, stage, provider, model,
			is_fallback, fallback_from_model, fallback_reason, status, finish_reason,
			attempts, duration_ms, ttft_ms, input_tokens, output_tokens,
			cached_input_tokens, cache_write_tokens, reasoning_tokens,
			cost_usd, cost_estimated, degradation_events, created_at
		) VALUES (
			'm1', 'j1', 'u1', 'aula', 'aula', 'write_lesson', 'deepinfra', 'deepseek-v4',
			0, NULL, NULL, 'ok', 'stop',
			1, 4200, 1200, 1000, 500,
			200, 0, 0,
			0.002, 1, '[]', ?
		)`, now); err != nil {
		t.Fatalf("insert generation_metrics: %v", err)
	}
	if _, err := db.Exec(`INSERT INTO generation_metrics (id, user_id, job_kind, use_name, stage, provider, model, status, attempts, duration_ms, created_at) VALUES ('m-bad-status', 'u1', 'aula', 'aula', 's', 'p', 'm', 'unknown', 1, 0, ?)`, now); err == nil {
		t.Fatal("expected CHECK failure for invalid status")
	}
	if _, err := db.Exec(`INSERT INTO generation_metrics (id, user_id, job_kind, use_name, stage, provider, model, status, attempts, duration_ms, created_at) VALUES ('m-bad-att', 'u1', 'aula', 'aula', 's', 'p', 'm', 'ok', 0, 0, ?)`, now); err == nil {
		t.Fatal("expected CHECK failure for attempts = 0")
	}
	if _, err := db.Exec(`INSERT INTO generation_metrics (id, user_id, job_kind, use_name, stage, provider, model, status, attempts, duration_ms, cost_usd, created_at) VALUES ('m-bad-cost', 'u1', 'aula', 'aula', 's', 'p', 'm', 'ok', 1, 10, -0.5, ?)`, now); err == nil {
		t.Fatal("expected CHECK failure for negative cost_usd")
	}
	if _, err := db.Exec(`INSERT INTO generation_metrics (id, user_id, job_kind, use_name, stage, provider, model, is_fallback, status, attempts, duration_ms, created_at) VALUES ('m-bad-fb', 'u1', 'aula', 'aula', 's', 'p', 'm', 2, 'ok', 1, 10, ?)`, now); err == nil {
		t.Fatal("expected CHECK failure for is_fallback = 2")
	}

	// ON DELETE SET NULL on job_id preserves metrics when job deleted
	if _, err := db.Exec(`DELETE FROM jobs WHERE id = 'j1'`); err != nil {
		t.Fatalf("delete job: %v", err)
	}
	var jobID sql.NullString
	if err := db.QueryRow(`SELECT job_id FROM generation_metrics WHERE id = 'm1'`).Scan(&jobID); err != nil || jobID.Valid {
		t.Fatalf("expected job_id NULL after job delete, got %+v err=%v", jobID, err)
	}

	// 3. ai_usage extended with cached_input_tokens and cost_usd
	if _, err := db.Exec(`INSERT INTO ai_usage (user_id, day, calls, input_tokens, output_tokens, cached_input_tokens, cost_usd) VALUES ('u1', '2026-11-29', 3, 1000, 500, 250, 0.015)`); err != nil {
		t.Fatalf("insert ai_usage extended: %v", err)
	}
	if _, err := db.Exec(`UPDATE ai_usage SET cost_usd = -1 WHERE user_id = 'u1'`); err == nil {
		t.Fatal("expected CHECK failure for negative ai_usage.cost_usd")
	}

	// 4. Verify indexes exist
	for _, idx := range []string{
		"jobs_dispatch_lane",
		"generation_metrics_by_time",
		"generation_metrics_by_job",
		"generation_metrics_by_user_time",
		"generation_metrics_by_kind_stage",
		"generation_metrics_by_model",
	} {
		var name sql.NullString
		if err := db.QueryRow(`SELECT name FROM sqlite_master WHERE type = 'index' AND name = ?`, idx).Scan(&name); err != nil || !name.Valid {
			t.Fatalf("expected index %s to exist, err=%v", idx, err)
		}
	}
}
