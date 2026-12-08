-- Spec 014 (Idiomas — Tutor Proativo de Fluência Real & UX Zero-Delay):
-- 1. Surgical auto-clean of legacy personal language history & banned closed multiple-choice cards,
--    preserving 100% of Library/Notes, user active languages (lang_languages), preferences (lang_user_prefs),
--    paid TTS audio (lang_global_audio / R2), and versioned global items (lang_global_items / lang_global_equivalences).
--    (store.Open automatically creates and verifies a VACUUM INTO backup in copias/ before running this migration on populated DBs.)

DELETE FROM lang_answers;
DELETE FROM lang_card_schedule;
DELETE FROM lang_card_items;
DELETE FROM lang_text_cards;
DELETE FROM lang_text_items;
DELETE FROM lang_progress;
DELETE FROM lang_cards;
DELETE FROM lang_item_needs;
DELETE FROM lang_items;
DELETE FROM lang_equivalences;
DELETE FROM lang_texts;
DELETE FROM lang_recordings;
DELETE FROM lang_structure_state;
DELETE FROM lang_user_challenges;
DELETE FROM lang_roadmap_state;
DELETE FROM lang_global_cards;
DELETE FROM lang_global_challenges;

-- 2. Expand lang_items.source to distinguish user thematic priority ('text', 'standalone') from 'proactive' A1-C2 curriculum
DROP TABLE lang_items;
CREATE TABLE lang_items (
  user_id TEXT NOT NULL REFERENCES user (id) ON DELETE CASCADE,
  language TEXT NOT NULL,
  id TEXT NOT NULL,
  area TEXT NOT NULL CHECK (area IN ('lexico', 'gramatica', 'semantica', 'fonologia', 'ortografia', 'registro', 'pragmatica')),
  kind TEXT NOT NULL,
  label TEXT NOT NULL,
  meaning TEXT NOT NULL,
  word TEXT,
  pattern TEXT,
  core TEXT,
  data TEXT NOT NULL DEFAULT '{}',
  created_at TEXT NOT NULL,
  updated_at TEXT NOT NULL,
  stage INTEGER NOT NULL DEFAULT 1 CHECK (stage IN (1, 2, 3)),
  source TEXT NOT NULL DEFAULT 'text' CHECK (source IN ('text', 'standalone', 'proactive')),
  axis TEXT NOT NULL DEFAULT '',
  subcategory TEXT NOT NULL DEFAULT '',
  roadmap_node_id TEXT NOT NULL DEFAULT '',
  mold_json TEXT NOT NULL DEFAULT '{}',
  drills_json TEXT NOT NULL DEFAULT '[]',
  PRIMARY KEY (user_id, language, id),
  FOREIGN KEY (user_id, language) REFERENCES lang_languages (user_id, code) ON DELETE CASCADE
);
CREATE INDEX IF NOT EXISTS idx_lang_items_axis ON lang_items (user_id, language, axis, subcategory);
CREATE INDEX IF NOT EXISTS idx_lang_items_roadmap ON lang_items (user_id, language, roadmap_node_id);

-- 3. Version existing global items so paid lexical cores are preserved and upgraded seamlessly to Schema v2 on reuse
ALTER TABLE lang_global_items ADD COLUMN schema_version INTEGER NOT NULL DEFAULT 1;
CREATE INDEX IF NOT EXISTS idx_lang_global_items_roadmap ON lang_global_items (language, roadmap_node_id, schema_version);

-- 3. Add hands-free toggle to Tutor preferences
ALTER TABLE lang_user_prefs ADD COLUMN hands_free INTEGER NOT NULL DEFAULT 0 CHECK (hands_free IN (0, 1));

-- 4. Extend lang_structure_state with Critical Priority (4h floor), reaction speed, pillar proofs, and drill rotation index
ALTER TABLE lang_structure_state ADD COLUMN priority TEXT NOT NULL DEFAULT 'normal' CHECK (priority IN ('normal', 'high', 'critical'));
ALTER TABLE lang_structure_state ADD COLUMN last_reaction_ms INTEGER NOT NULL DEFAULT 0;
ALTER TABLE lang_structure_state ADD COLUMN callan_m2_proven INTEGER NOT NULL DEFAULT 0 CHECK (callan_m2_proven IN (0, 1));
ALTER TABLE lang_structure_state ADD COLUMN ear_proven INTEGER NOT NULL DEFAULT 0 CHECK (ear_proven IN (0, 1));
ALTER TABLE lang_structure_state ADD COLUMN discourse_proven INTEGER NOT NULL DEFAULT 0 CHECK (discourse_proven IN (0, 1));
ALTER TABLE lang_structure_state ADD COLUMN last_drill_idx INTEGER NOT NULL DEFAULT -1;

CREATE INDEX IF NOT EXISTS idx_lang_structure_priority ON lang_structure_state (user_id, language, priority, due_at);

-- 5. Live Multi-Turn Tutor Conversations (4-8 turns, up to 60s spoken audio or written text per turn)
CREATE TABLE IF NOT EXISTS lang_conversations (
  id TEXT PRIMARY KEY,
  user_id TEXT NOT NULL REFERENCES user (id) ON DELETE CASCADE,
  language TEXT NOT NULL,
  cefr TEXT NOT NULL DEFAULT 'A1',
  scenario_pt TEXT NOT NULL,
  target_items_json TEXT NOT NULL DEFAULT '[]',
  turns_json TEXT NOT NULL DEFAULT '[]',
  max_turns INTEGER NOT NULL DEFAULT 6 CHECK (max_turns BETWEEN 4 AND 8),
  turn_count INTEGER NOT NULL DEFAULT 0,
  status TEXT NOT NULL DEFAULT 'active' CHECK (status IN ('active', 'completed')),
  summary_json TEXT NOT NULL DEFAULT '{}',
  created_at TEXT NOT NULL,
  updated_at TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_lang_conversations_user ON lang_conversations (user_id, language, status, updated_at);

-- 6. Cross-user global catalog of i+1 Comprehensible Input dialogues/stories + 45s->30s fluency prompts
CREATE TABLE IF NOT EXISTS lang_global_immersions (
  language TEXT NOT NULL,
  immersion_key TEXT NOT NULL,
  cefr TEXT NOT NULL DEFAULT 'A1',
  focus_items_json TEXT NOT NULL DEFAULT '[]',
  payload_json TEXT NOT NULL,
  created_at TEXT NOT NULL,
  PRIMARY KEY (language, immersion_key)
);
CREATE INDEX IF NOT EXISTS idx_lang_global_immersions_cefr ON lang_global_immersions (language, cefr);
