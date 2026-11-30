-- Spec 010: YouTube transcript shared cache, server-side OAuth states, and one-time auth exchange codes for iOS/PWA.

CREATE TABLE IF NOT EXISTS youtube_transcript_cache (
    video_id       TEXT NOT NULL,
    lang_key       TEXT NOT NULL,
    title          TEXT NOT NULL DEFAULT '',
    language       TEXT NOT NULL DEFAULT '',
    auto_generated INTEGER NOT NULL DEFAULT 0 CHECK (auto_generated IN (0, 1)),
    content        TEXT NOT NULL CHECK (length(trim(content)) > 0),
    source_route   TEXT NOT NULL CHECK (source_route IN ('extension', 'supadata', 'transcriptapi', 'innertube', 'watch', 'ytdlp', 'browser', 'youtube-transcript')),
    fetched_at     TEXT NOT NULL,
    expires_at     TEXT NOT NULL,
    PRIMARY KEY (video_id, lang_key)
);

CREATE INDEX IF NOT EXISTS idx_yt_cache_expires ON youtube_transcript_cache (expires_at);

CREATE TABLE IF NOT EXISTS oauth_states (
    state       TEXT PRIMARY KEY,
    verifier    TEXT NOT NULL,
    return_to   TEXT NOT NULL,
    client_mode TEXT NOT NULL DEFAULT 'browser' CHECK (client_mode IN ('browser', 'standalone')),
    expires_at  TEXT NOT NULL
);

CREATE INDEX IF NOT EXISTS idx_oauth_states_expires ON oauth_states (expires_at);

CREATE TABLE IF NOT EXISTS auth_exchange_codes (
    code_hash     TEXT PRIMARY KEY,
    user_id       TEXT NOT NULL,
    device_id     TEXT NOT NULL,
    session_token TEXT NOT NULL,
    expires_at    TEXT NOT NULL
);

CREATE INDEX IF NOT EXISTS idx_auth_exchange_expires ON auth_exchange_codes (expires_at);
