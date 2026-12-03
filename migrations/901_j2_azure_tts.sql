-- J2Stream fork: Azure Speech as a third Text-to-Speech provider.
-- Numbered 9xx so upstream migrations (which count up from 001) never collide with it.
--
-- j2_azure_tts_keys holds ONE Azure Speech key per account (not per overlay):
-- every overlay of the account speaks with it. encrypted_key is the
-- shared/encryption ciphertext of the key, the same scheme as
-- overlay_tts_configs.encrypted_api_key.
CREATE TABLE IF NOT EXISTS j2_azure_tts_keys (
  user_id UUID PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE,
  encrypted_key BYTEA NOT NULL,
  region TEXT NOT NULL,
  voice TEXT NOT NULL,
  updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

-- j2_overlay_tts_secrets signs the overlay's tts_token (the OBS URL's TTS
-- credential) when the overlay has no ElevenLabs row in overlay_tts_configs.
-- Rotating it invalidates every OBS URL minted from it.
CREATE TABLE IF NOT EXISTS j2_overlay_tts_secrets (
  overlay_id UUID PRIMARY KEY REFERENCES overlays(id) ON DELETE CASCADE,
  signing_secret BYTEA NOT NULL,
  created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);
