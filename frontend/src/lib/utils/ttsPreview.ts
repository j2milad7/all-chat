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

import { ownerSpeakAccess } from '@/lib/utils/ttsSettings'

/** The sample phrase of the editor's Test button. */
export const TTS_PREVIEW_TEXT = 'Hello, this is how your chat will sound.'

/**
 * J2Stream: play the editor's sample phrase with a remote voice (Azure or
 * ElevenLabs) through the owner's speak endpoint, the same path the monitor
 * view uses. Called from the Test button's click, so playback is allowed.
 */
export async function previewRemoteVoice(
  overlayId: string,
  opts: { provider: 'azure' | 'elevenlabs'; rate: number; pitch: number; volume: number }
): Promise<void> {
  const resp = await fetch(ownerSpeakAccess(overlayId).endpoint, {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    credentials: 'same-origin',
    body: JSON.stringify({
      text: TTS_PREVIEW_TEXT,
      provider: opts.provider,
      rate: opts.rate,
      pitch: opts.pitch,
    }),
  })
  if (!resp.ok) {
    let msg = `HTTP ${resp.status}`
    try {
      const body = (await resp.json()) as { error?: string }
      if (body.error) msg = body.error
    } catch {
      /* not JSON */
    }
    throw new Error(msg)
  }
  const url = URL.createObjectURL(await resp.blob())
  const audio = new Audio(url)
  audio.volume = opts.volume
  audio.onended = () => URL.revokeObjectURL(url)
  await audio.play()
}
