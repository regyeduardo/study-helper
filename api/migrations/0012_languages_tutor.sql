-- Spec 013 (Idiomas — Tutor Dinâmico para Fluência e Confiança):
-- 2-level taxonomy + class-specific molds, Stage 0 Callan-Hybrid drills, Real Context Challenges,
-- dual-channel mastery state (written + spoken), Canonical A1-C2 Roadmap state, and Tutor preferences.

-- 1. Extend lang_items and lang_global_items with 2-level taxonomy, roadmap link, and molds
ALTER TABLE lang_items ADD COLUMN axis TEXT NOT NULL DEFAULT '';
ALTER TABLE lang_items ADD COLUMN subcategory TEXT NOT NULL DEFAULT '';
ALTER TABLE lang_items ADD COLUMN roadmap_node_id TEXT NOT NULL DEFAULT '';
ALTER TABLE lang_items ADD COLUMN mold_json TEXT NOT NULL DEFAULT '{}';
ALTER TABLE lang_items ADD COLUMN drills_json TEXT NOT NULL DEFAULT '[]';

ALTER TABLE lang_global_items ADD COLUMN axis TEXT NOT NULL DEFAULT '';
ALTER TABLE lang_global_items ADD COLUMN subcategory TEXT NOT NULL DEFAULT '';
ALTER TABLE lang_global_items ADD COLUMN roadmap_node_id TEXT NOT NULL DEFAULT '';

CREATE INDEX IF NOT EXISTS idx_lang_items_axis ON lang_items (user_id, language, axis, subcategory);
CREATE INDEX IF NOT EXISTS idx_lang_items_roadmap ON lang_items (user_id, language, roadmap_node_id);
CREATE INDEX IF NOT EXISTS idx_lang_global_items_axis ON lang_global_items (language, axis, subcategory);

-- 2. Personal Tutor preferences (Configurações › Idiomas)
CREATE TABLE IF NOT EXISTS lang_user_prefs (
  user_id TEXT NOT NULL REFERENCES user (id) ON DELETE CASCADE,
  language TEXT NOT NULL DEFAULT '*',
  daily_goal_minutes INTEGER NOT NULL DEFAULT 15 CHECK (daily_goal_minutes BETWEEN 5 AND 120),
  foundation_pace TEXT NOT NULL DEFAULT 'normal' CHECK (foundation_pace IN ('normal', 'fast_2x')),
  foundation_mode TEXT NOT NULL DEFAULT 'mixed' CHECK (foundation_mode IN ('mixed', 'oral_only')),
  updated_at TEXT NOT NULL,
  PRIMARY KEY (user_id, language)
);

-- 3. Honest dual-channel mastery & Tutor state per linguistic structure
CREATE TABLE IF NOT EXISTS lang_structure_state (
  user_id TEXT NOT NULL REFERENCES user (id) ON DELETE CASCADE,
  language TEXT NOT NULL,
  item_id TEXT NOT NULL,
  roadmap_node_id TEXT NOT NULL DEFAULT '',
  status TEXT NOT NULL DEFAULT 'unseen' CHECK (status IN ('unseen', 'acquiring', 'partial', 'mastered', 'regressed')),
  foundation_seen_at TEXT,
  written_proven INTEGER NOT NULL DEFAULT 0 CHECK (written_proven IN (0, 1)),
  written_proven_at TEXT,
  spoken_proven INTEGER NOT NULL DEFAULT 0 CHECK (spoken_proven IN (0, 1)),
  spoken_proven_at TEXT,
  fsrs_state TEXT NOT NULL DEFAULT 'new' CHECK (fsrs_state IN ('new', 'learning', 'review', 'relearning')),
  stability REAL NOT NULL DEFAULT 0,
  difficulty REAL NOT NULL DEFAULT 5,
  due_at TEXT,
  last_review_at TEXT,
  scheduled_days INTEGER NOT NULL DEFAULT 0,
  reps INTEGER NOT NULL DEFAULT 0,
  lapses INTEGER NOT NULL DEFAULT 0,
  consecutive_fails INTEGER NOT NULL DEFAULT 0,
  last_unexpected_at TEXT,
  last_transition TEXT NOT NULL DEFAULT '',
  last_transition_at TEXT,
  updated_at TEXT NOT NULL,
  PRIMARY KEY (user_id, language, item_id)
);
CREATE INDEX IF NOT EXISTS idx_lang_structure_due ON lang_structure_state (user_id, language, due_at);
CREATE INDEX IF NOT EXISTS idx_lang_structure_node ON lang_structure_state (user_id, language, roadmap_node_id);
CREATE INDEX IF NOT EXISTS idx_lang_structure_status ON lang_structure_state (user_id, language, status);

-- 4. Cross-user global catalog of Real Context Challenges (mirrored in R2)
CREATE TABLE IF NOT EXISTS lang_global_challenges (
  language TEXT NOT NULL,
  challenge_key TEXT NOT NULL,
  variant_group TEXT NOT NULL DEFAULT 'v1',
  stage INTEGER NOT NULL CHECK (stage IN (1, 2, 3)),
  cefr TEXT NOT NULL DEFAULT 'A2',
  target_items_json TEXT NOT NULL,
  payload_json TEXT NOT NULL,
  r2_key TEXT NOT NULL,
  created_at TEXT NOT NULL,
  PRIMARY KEY (language, challenge_key)
);
CREATE INDEX IF NOT EXISTS idx_lang_global_challenges_stage ON lang_global_challenges (language, stage, variant_group);

-- 5. Per-user Real Context Challenge assignments and history (supports unexpected cross-text injection)
CREATE TABLE IF NOT EXISTS lang_user_challenges (
  id TEXT PRIMARY KEY,
  user_id TEXT NOT NULL REFERENCES user (id) ON DELETE CASCADE,
  language TEXT NOT NULL,
  text_id TEXT NOT NULL DEFAULT '',
  challenge_key TEXT NOT NULL,
  stage INTEGER NOT NULL CHECK (stage IN (1, 2, 3)),
  status TEXT NOT NULL DEFAULT 'pending' CHECK (status IN ('pending', 'written_done', 'spoken_done', 'completed', 'deferred')),
  due_at TEXT,
  attempts INTEGER NOT NULL DEFAULT 0,
  last_channel TEXT NOT NULL DEFAULT '',
  last_response TEXT NOT NULL DEFAULT '',
  last_feedback_json TEXT NOT NULL DEFAULT '{}',
  created_at TEXT NOT NULL,
  updated_at TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_lang_user_challenges_due ON lang_user_challenges (user_id, language, status, due_at);
CREATE INDEX IF NOT EXISTS idx_lang_user_challenges_text ON lang_user_challenges (user_id, text_id);

-- 6. Canonical A1-C2 Roadmap state per user (tracks automatic calibration, progressions & regressions)
CREATE TABLE IF NOT EXISTS lang_roadmap_state (
  user_id TEXT NOT NULL REFERENCES user (id) ON DELETE CASCADE,
  language TEXT NOT NULL,
  node_id TEXT NOT NULL,
  status TEXT NOT NULL DEFAULT 'unseen' CHECK (status IN ('unseen', 'acquiring', 'partial', 'mastered', 'regressed')),
  evidence_count INTEGER NOT NULL DEFAULT 0,
  last_delta TEXT NOT NULL DEFAULT '',
  last_delta_at TEXT,
  updated_at TEXT NOT NULL,
  PRIMARY KEY (user_id, language, node_id)
);
CREATE INDEX IF NOT EXISTS idx_lang_roadmap_user ON lang_roadmap_state (user_id, language, status);

-- 7. Expand lang_answers to allow stage='foundation'|'tutor' and dont_know flag
CREATE TABLE lang_answers_v3 (
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  user_id TEXT NOT NULL REFERENCES user (id) ON DELETE CASCADE,
  text_id TEXT NOT NULL,
  card_id TEXT NOT NULL,
  stage TEXT NOT NULL CHECK (stage IN ('foundation', 'vocab', 'grammar', 'expressions', 'context', 'review', 'tutor', 'test', 'practice')),
  prompt_lang TEXT NOT NULL CHECK (prompt_lang IN ('native', 'target')),
  answer TEXT,
  ok INTEGER CHECK (ok IN (0, 1)),
  retry INTEGER NOT NULL DEFAULT 0 CHECK (retry IN (0, 1)),
  dont_know INTEGER NOT NULL DEFAULT 0 CHECK (dont_know IN (0, 1)),
  recording_key TEXT,
  proofs TEXT,
  created_at TEXT NOT NULL,
  language TEXT NOT NULL DEFAULT '',
  rating INTEGER CHECK (rating IN (1, 2, 3))
);
INSERT INTO lang_answers_v3 (id, user_id, text_id, card_id, stage, prompt_lang, answer, ok, retry, dont_know, recording_key, proofs, created_at, language, rating)
SELECT id, user_id, text_id, card_id, stage, prompt_lang, answer, ok, retry, 0, recording_key, proofs, created_at, language, rating FROM lang_answers;
DROP TABLE lang_answers;
ALTER TABLE lang_answers_v3 RENAME TO lang_answers;
CREATE INDEX IF NOT EXISTS lang_answers_by_text ON lang_answers (user_id, text_id, created_at);
CREATE INDEX IF NOT EXISTS lang_answers_by_card ON lang_answers (user_id, language, card_id, created_at);
