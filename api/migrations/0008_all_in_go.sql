-- Spec 008 (tudo passa pelo servidor do app): cota de cópias compartilhadas (shares_bytes), migração do índice do Google Drive
-- com backup/rollback (migration_backups), estado de reconexão do Google Drive (auth_google.needs_reconnect), uploads temporários
-- (uploads.purpose), trabalhos em notas Local com retenção de 7 dias + ack (jobs.scope/result_expires_at/result_acked_at) e origem/limpeza
-- de links-cópia (shared_links.source_place/cleaned_at). Cópia prévia do banco obrigatória antes de aplicar (007 FR-070).

ALTER TABLE user ADD COLUMN shares_bytes INTEGER NOT NULL DEFAULT 0 CHECK (shares_bytes >= 0);
ALTER TABLE user ADD COLUMN drive_index_migrated_at TEXT;

ALTER TABLE auth_google ADD COLUMN needs_reconnect INTEGER NOT NULL DEFAULT 0 CHECK (needs_reconnect IN (0, 1));
ALTER TABLE auth_google ADD COLUMN last_error TEXT;

CREATE TABLE IF NOT EXISTS migration_backups (
  id TEXT PRIMARY KEY,
  user_id TEXT NOT NULL REFERENCES user (id) ON DELETE CASCADE,
  kind TEXT NOT NULL CHECK (kind IN ('drive_index')),
  backup_object_key TEXT NOT NULL,
  previous_index_version TEXT,
  status TEXT NOT NULL CHECK (status IN ('created', 'committed', 'rolled_back', 'failed')),
  error TEXT,
  created_at TEXT NOT NULL,
  finished_at TEXT
);
CREATE INDEX IF NOT EXISTS migration_backups_by_user ON migration_backups (user_id, created_at);

ALTER TABLE uploads ADD COLUMN purpose TEXT NOT NULL DEFAULT 'media' CHECK (purpose IN ('media', 'temp', 'local_job', 'share_copy'));
ALTER TABLE uploads ADD COLUMN expires_at TEXT;

ALTER TABLE jobs ADD COLUMN scope TEXT NOT NULL DEFAULT 'account' CHECK (scope IN ('account', 'local'));
ALTER TABLE jobs ADD COLUMN temp_upload_id TEXT;
ALTER TABLE jobs ADD COLUMN result_expires_at TEXT;
ALTER TABLE jobs ADD COLUMN result_acked_at TEXT;
CREATE INDEX IF NOT EXISTS jobs_local_pending ON jobs (user_id, scope, result_acked_at) WHERE scope = 'local';

ALTER TABLE shared_links ADD COLUMN source_place TEXT NOT NULL DEFAULT 'app' CHECK (source_place IN ('app', 'drive', 'local'));
ALTER TABLE shared_links ADD COLUMN cleaned_at TEXT;
CREATE INDEX IF NOT EXISTS shared_links_copy_cleanup ON shared_links (live, cleaned_at, expires_at) WHERE live = 0 AND cleaned_at IS NULL;
