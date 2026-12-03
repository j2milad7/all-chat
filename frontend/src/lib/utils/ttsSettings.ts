/**
 * This file is part of All-Chat.
 * Copyright (C) 2026 caesarakalaeii
 *
 * This program is free software: you can redistribute it and/or modify
 * it under the terms of the GNU Affero General Public License as published by
 * the Free Software Foundation, either version 3 of the License, or
 * (at your option) any later version.
 *
 * This program is distributed in the hope that it will be useful,
 * but WITHOUT ANY WARRANTY; without even the implied warranty of
 * MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE. See the
 * GNU Affero General Public License for more details.
 *
 * You should have received a copy of the GNU Affero General Public License
 * along with this program. If not, see <https://www.gnu.org/licenses/>.
 */

import type { TTSSettings } from '@/lib/utils/ttsPlayer'

const ALL_PLATFORMS = [
  'twitch',
  'youtube',
  'kick',
  'tiktok',
  'owncast',
  'goodgame',
  'picarto',
  'facebook',
  'instagram',
  'altstream',
  'discord',
]

/** Where a remote voice (Azure, ElevenLabs) is fetched from. */
export interface RemoteTtsAccess {
  /** POST endpoint returning audio/mpeg. */
  endpoint: string
  /** The OBS URL's tts_token. Omitted when the request rides the owner's session cookie. */
  token?: string
}

/** The OBS overlay's speak endpoint (authorised by the OBS URL's tts_token). */
export function overlaySpeakAccess(overlayId: string, token: string | undefined): RemoteTtsAccess {
  return { endpoint: `/api/v1/overlays/${overlayId}/tts/speak`, token }
}

/** The signed-in owner's speak endpoint (monitor view, editor preview). */
export function ownerSpeakAccess(overlayId: string): RemoteTtsAccess {
  return { endpoint: `/api/v1/overlays/${overlayId}/tts/speak-owner` }
}

/**
 * J2Stream: the overlay's Text-to-Speech settings, read from its
 * display_settings with the same defaults everywhere. The OBS overlay, the
 * monitor view (/overlay/{id}/view) and the editor preview all build their
 * player from this, so they speak with the same provider (browser, Azure or
 * ElevenLabs), voice and filters. Only where the remote audio comes from
 * differs (`remote`): the OBS overlay uses its tts_token, the owner's pages
 * use their session. Both hit the same server cache, so one message costs
 * one provider request however many pages read it.
 */
export function overlayTtsSettings(
  display: Record<string, unknown>,
  enabled: boolean,
  remote?: RemoteTtsAccess
): TTSSettings {
  const num = (key: string, fallback: number) =>
    typeof display[key] === 'number' ? (display[key] as number) : fallback
  const mode = display.tts_filter_mode
  const provider =
    display.tts_provider === 'azure' || display.tts_provider === 'elevenlabs'
      ? display.tts_provider
      : 'browser'
  return {
    enabled,
    provider,
    volume: num('tts_volume', 0.8),
    voice_uri: typeof display.tts_voice_uri === 'string' ? display.tts_voice_uri : undefined,
    rate: num('tts_rate', 1.0),
    pitch: num('tts_pitch', 1.0),
    filter_mode: mode === 'all' || mode === 'priority_only' ? mode : 'sample',
    sample_rate: num('tts_sample_rate', 0.25),
    max_queue: num('tts_max_queue', 5),
    messages_per_minute: num('tts_messages_per_minute', 8),
    user_cooldown_seconds: num('tts_user_cooldown_seconds', 30),
    staleness_seconds: num('tts_staleness_seconds', 15),
    priority_events: display.tts_priority_events !== false,
    priority_bits_min: num('tts_priority_bits_min', 0),
    read_username: display.tts_read_username !== false,
    read_platform: display.tts_read_platform === true,
    max_message_chars: num('tts_max_message_chars', 200),
    skip_emote_only: display.tts_skip_emote_only !== false,
    skip_links: display.tts_skip_links !== false,
    skip_allchat_sent: display.tts_skip_allchat_sent !== false,
    enabled_platforms: Array.isArray(display.tts_enabled_platforms)
      ? display.tts_enabled_platforms.filter((p: unknown): p is string => typeof p === 'string')
      : ALL_PLATFORMS,
    ttsEndpoint: provider === 'browser' ? undefined : remote?.endpoint,
    ttsToken: provider === 'browser' ? undefined : remote?.token,
  }
}
