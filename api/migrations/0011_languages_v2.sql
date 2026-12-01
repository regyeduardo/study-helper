-- Spec 011 (Idiomas v2): 4 study stages, cross-user global catalog (R2 + SQLite), standalone terms, and speech recordings.

-- 1. Cross-user global catalog tables (shared across all accounts, mirrored to R2)
CREATE TABLE IF NOT EXISTS lang_global_items (
  language TEXT NOT NULL,
  item_id TEXT NOT NULL,
  stage INTEGER NOT NULL CHECK (stage IN (1, 2, 3)),
  area TEXT NOT NULL,
  kind TEXT NOT NULL,
  term TEXT NOT NULL,
  display_term TEXT NOT NULL,
  payload_json TEXT NOT NULL,
  r2_key TEXT NOT NULL,
  created_at TEXT NOT NULL,
  updated_at TEXT NOT NULL,
  PRIMARY KEY (language, item_id)
);
CREATE INDEX IF NOT EXISTS idx_lang_global_items_term ON lang_global_items (language, term);
CREATE INDEX IF NOT EXISTS idx_lang_global_items_stage ON lang_global_items (language, stage);

CREATE TABLE IF NOT EXISTS lang_global_cards (
  language TEXT NOT NULL,
  global_key TEXT NOT NULL,
  item_id TEXT NOT NULL DEFAULT '',
  stage INTEGER NOT NULL CHECK (stage IN (1, 2, 3)),
  skill TEXT NOT NULL CHECK (skill IN ('read', 'listen', 'speak')),
  card_type TEXT NOT NULL,
  payload_json TEXT NOT NULL,
  r2_key TEXT NOT NULL,
  created_at TEXT NOT NULL,
  PRIMARY KEY (language, global_key)
);
CREATE INDEX IF NOT EXISTS idx_lang_global_cards_item ON lang_global_cards (language, item_id, stage);

CREATE TABLE IF NOT EXISTS lang_global_audio (
  hash TEXT PRIMARY KEY,
  language TEXT NOT NULL,
  voice TEXT NOT NULL,
  text_preview TEXT NOT NULL DEFAULT '',
  r2_key TEXT NOT NULL,
  bytes INTEGER NOT NULL DEFAULT 0,
  created_at TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_lang_global_audio_lang ON lang_global_audio (language);

CREATE TABLE IF NOT EXISTS lang_global_equivalences (
  language TEXT NOT NULL,
  a_form TEXT NOT NULL,
  b_form TEXT NOT NULL,
  created_at TEXT NOT NULL,
  PRIMARY KEY (language, a_form, b_form)
);

-- 2. Private speech recordings with 30-day expiry
CREATE TABLE IF NOT EXISTS lang_recordings (
  id TEXT PRIMARY KEY,
  user_id TEXT NOT NULL REFERENCES user (id) ON DELETE CASCADE,
  language TEXT NOT NULL,
  card_id TEXT NOT NULL DEFAULT '',
  r2_key TEXT NOT NULL,
  bytes INTEGER NOT NULL DEFAULT 0,
  duration_ms INTEGER NOT NULL DEFAULT 0,
  created_at TEXT NOT NULL,
  expires_at TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_lang_recordings_user ON lang_recordings (user_id, created_at DESC);
CREATE INDEX IF NOT EXISTS idx_lang_recordings_expires ON lang_recordings (expires_at);

-- 3. Extend user tables retrocompatibly with stage, source, and global_key
ALTER TABLE lang_items ADD COLUMN stage INTEGER NOT NULL DEFAULT 1 CHECK (stage IN (1, 2, 3));
ALTER TABLE lang_items ADD COLUMN source TEXT NOT NULL DEFAULT 'text' CHECK (source IN ('text', 'standalone'));

UPDATE lang_items SET stage = CASE
  WHEN kind IN ('phrasal_verb', 'collocation', 'idiom', 'fixed_expression', 'sense', 'function', 'discourse')
    OR area IN ('semantica', 'pragmatica') THEN 3
  WHEN area IN ('gramatica', 'fonologia', 'ortografia', 'registro')
    OR kind IN ('structure', 'contraction', 'spoken_form', 'sound', 'stress', 'linking', 'spelling', 'register') THEN 2
  ELSE 1
END;

ALTER TABLE lang_cards ADD COLUMN stage INTEGER NOT NULL DEFAULT 1 CHECK (stage IN (1, 2, 3, 4));
ALTER TABLE lang_cards ADD COLUMN global_key TEXT NOT NULL DEFAULT '';

UPDATE lang_cards SET stage = CASE
  WHEN EXISTS (
    SELECT 1 FROM lang_text_cards tc
    WHERE tc.user_id = lang_cards.user_id AND tc.language = lang_cards.language AND tc.card_id = lang_cards.id AND tc.part = 'context'
  ) THEN 4
  WHEN item_id IS NOT NULL AND item_id != '' THEN COALESCE(
    (SELECT i.stage FROM lang_items i WHERE i.user_id = lang_cards.user_id AND i.language = lang_cards.language AND i.id = lang_cards.item_id),
    1
  )
  ELSE COALESCE(
    (SELECT MAX(i.stage) FROM lang_card_items ci
     JOIN lang_items i ON i.user_id = ci.user_id AND i.language = ci.language AND i.id = ci.item_id
     WHERE ci.user_id = lang_cards.user_id AND ci.language = lang_cards.language AND ci.card_id = lang_cards.id AND ci.role = 'covers'),
    1
  )
END;

-- 4. Expand lang_text_cards.part CHECK constraint to accept the 4 stage names + legacy parts
CREATE TABLE lang_text_cards_v2 (
  user_id TEXT NOT NULL,
  text_id TEXT NOT NULL,
  language TEXT NOT NULL,
  card_id TEXT NOT NULL,
  part TEXT NOT NULL CHECK (part IN ('vocab', 'grammar', 'expressions', 'context', 'test', 'practice')),
  position INTEGER NOT NULL,
  PRIMARY KEY (user_id, text_id, card_id),
  FOREIGN KEY (user_id, text_id) REFERENCES lang_texts (user_id, id) ON DELETE CASCADE,
  FOREIGN KEY (user_id, language, card_id) REFERENCES lang_cards (user_id, language, id) ON DELETE CASCADE
);
INSERT INTO lang_text_cards_v2 (user_id, text_id, language, card_id, part, position)
SELECT user_id, text_id, language, card_id, part, position FROM lang_text_cards;
DROP TABLE lang_text_cards;
ALTER TABLE lang_text_cards_v2 RENAME TO lang_text_cards;
CREATE INDEX IF NOT EXISTS lang_text_cards_by_card ON lang_text_cards (user_id, language, card_id);

-- 5. Expand lang_answers.stage CHECK constraint to accept the 4 stage names + review + legacy stages
CREATE TABLE lang_answers_v2 (
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  user_id TEXT NOT NULL REFERENCES user (id) ON DELETE CASCADE,
  text_id TEXT NOT NULL,
  card_id TEXT NOT NULL,
  stage TEXT NOT NULL CHECK (stage IN ('vocab', 'grammar', 'expressions', 'context', 'review', 'test', 'practice')),
  prompt_lang TEXT NOT NULL CHECK (prompt_lang IN ('native', 'target')),
  answer TEXT,
  ok INTEGER CHECK (ok IN (0, 1)),
  retry INTEGER NOT NULL DEFAULT 0 CHECK (retry IN (0, 1)),
  recording_key TEXT,
  proofs TEXT,
  created_at TEXT NOT NULL,
  language TEXT NOT NULL DEFAULT '',
  rating INTEGER CHECK (rating IN (1, 2, 3))
);
INSERT INTO lang_answers_v2 (id, user_id, text_id, card_id, stage, prompt_lang, answer, ok, retry, recording_key, proofs, created_at, language, rating)
SELECT id, user_id, text_id, card_id, stage, prompt_lang, answer, ok, retry, recording_key, proofs, created_at, language, rating FROM lang_answers;
DROP TABLE lang_answers;
ALTER TABLE lang_answers_v2 RENAME TO lang_answers;
CREATE INDEX IF NOT EXISTS lang_answers_by_text ON lang_answers (user_id, text_id, created_at);
CREATE INDEX IF NOT EXISTS lang_answers_by_card ON lang_answers (user_id, language, card_id, created_at);

CREATE INDEX IF NOT EXISTS idx_lang_items_stage ON lang_items (user_id, language, stage, source);
CREATE INDEX IF NOT EXISTS idx_lang_cards_stage ON lang_cards (user_id, language, stage);
