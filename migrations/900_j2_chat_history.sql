-- J2Stream fork: per-overlay chat history for the monitor view's History panel.
-- Numbered 900 so upstream migrations (which count up from 001) never collide with it.
-- message-processor writes and prunes it (CHAT_HISTORY_RETENTION_DAYS, default 30);
-- api-gateway serves it to the overlay owner only.
CREATE TABLE IF NOT EXISTS j2_chat_history (
  overlay_id UUID NOT NULL REFERENCES overlays(id) ON DELETE CASCADE,
  message_id TEXT NOT NULL,
  platform TEXT NOT NULL,
  posted_at TIMESTAMPTZ NOT NULL,
  author TEXT NOT NULL DEFAULT '',
  body TEXT NOT NULL DEFAULT '',
  deleted BOOLEAN NOT NULL DEFAULT FALSE,
  payload JSONB NOT NULL,
  PRIMARY KEY (overlay_id, message_id)
);
CREATE INDEX IF NOT EXISTS j2_chat_history_overlay_time ON j2_chat_history (overlay_id, posted_at DESC, message_id DESC);
CREATE INDEX IF NOT EXISTS j2_chat_history_retention ON j2_chat_history (posted_at);
