-- Spec 009 (qualidade e velocidade da geração no servidor):
-- fila explícita texto vs. mídia em jobs (lane), tabela generation_metrics para observabilidade contínua
-- e ampliação de ai_usage com cached_input_tokens e cost_usd.
-- Cópia prévia do banco obrigatória antes de aplicar em produção (CLAUDE.md / 007 FR-070).

ALTER TABLE jobs ADD COLUMN lane TEXT NOT NULL DEFAULT 'text' CHECK (lane IN ('text', 'media'));
CREATE INDEX IF NOT EXISTS jobs_dispatch_lane ON jobs (state, lane, created_at);

CREATE TABLE IF NOT EXISTS generation_metrics (
  id TEXT PRIMARY KEY,
  job_id TEXT REFERENCES jobs (id) ON DELETE SET NULL,
  user_id TEXT NOT NULL REFERENCES user (id) ON DELETE CASCADE,
  job_kind TEXT NOT NULL,
  use_name TEXT NOT NULL,
  stage TEXT NOT NULL,
  provider TEXT NOT NULL,
  model TEXT NOT NULL,
  is_fallback INTEGER NOT NULL DEFAULT 0 CHECK (is_fallback IN (0, 1)),
  fallback_from_model TEXT,
  fallback_reason TEXT,
  status TEXT NOT NULL CHECK (status IN ('ok', 'degraded', 'failed')),
  finish_reason TEXT,
  attempts INTEGER NOT NULL DEFAULT 1 CHECK (attempts >= 1),
  duration_ms INTEGER NOT NULL DEFAULT 0 CHECK (duration_ms >= 0),
  ttft_ms INTEGER CHECK (ttft_ms IS NULL OR ttft_ms >= 0),
  input_tokens INTEGER NOT NULL DEFAULT 0 CHECK (input_tokens >= 0),
  output_tokens INTEGER NOT NULL DEFAULT 0 CHECK (output_tokens >= 0),
  cached_input_tokens INTEGER NOT NULL DEFAULT 0 CHECK (cached_input_tokens >= 0),
  cache_write_tokens INTEGER NOT NULL DEFAULT 0 CHECK (cache_write_tokens >= 0),
  reasoning_tokens INTEGER NOT NULL DEFAULT 0 CHECK (reasoning_tokens >= 0),
  cost_usd REAL CHECK (cost_usd IS NULL OR cost_usd >= 0),
  cost_estimated INTEGER NOT NULL DEFAULT 0 CHECK (cost_estimated IN (0, 1)),
  degradation_events TEXT,
  error_code TEXT,
  error_message TEXT,
  created_at TEXT NOT NULL
);

CREATE INDEX IF NOT EXISTS generation_metrics_by_time ON generation_metrics (created_at DESC);
CREATE INDEX IF NOT EXISTS generation_metrics_by_job ON generation_metrics (job_id, created_at ASC) WHERE job_id IS NOT NULL;
CREATE INDEX IF NOT EXISTS generation_metrics_by_user_time ON generation_metrics (user_id, created_at DESC);
CREATE INDEX IF NOT EXISTS generation_metrics_by_kind_stage ON generation_metrics (job_kind, stage, created_at DESC);
CREATE INDEX IF NOT EXISTS generation_metrics_by_model ON generation_metrics (provider, model, created_at DESC);

ALTER TABLE ai_usage ADD COLUMN cached_input_tokens INTEGER NOT NULL DEFAULT 0 CHECK (cached_input_tokens >= 0);
ALTER TABLE ai_usage ADD COLUMN cost_usd REAL NOT NULL DEFAULT 0 CHECK (cost_usd >= 0);
