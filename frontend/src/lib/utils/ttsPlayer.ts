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

/**
 * ttsPlayer.ts
 *
 * Client-side Text-to-Speech pipeline for chat messages.
 * Implements decisions D-24..D-42 from Phase 13 context.
 *
 * Features:
 *  - Queue with FIFO ordering and priority-event eviction (D-33, D-34)
 *  - Content formatting: username prefix, platform prefix, emote stripping,
 *    URL → "link" replacement, event-specific prefixes (D-25..D-31)
 *  - Per-user cooldown (D-35) — priority bypasses
 *  - Token-bucket rate limiter (D-36) — priority bypasses
 *  - Staleness check at dequeue (D-37)
 *  - Session-wide remote (Azure/ElevenLabs) → Web Speech fallback on any error (D-38)
 *  - J2Stream: sampling decided by the message id, so every page reading the
 *    same overlay picks the same messages (and the server cache then serves
 *    them one provider request each)
 *  - Web Speech voice-URI persistence with console.warn fallback (D-28)
 */

import type { ChatMessage, EventType } from '@/lib/types/message'

export interface TTSSettings {
  enabled: boolean
  provider: 'browser' | 'elevenlabs' | 'azure'
  volume: number
  voice_uri?: string
  rate: number
  pitch: number
  filter_mode: 'all' | 'sample' | 'priority_only'
  sample_rate: number
  max_queue: number
  messages_per_minute: number
  user_cooldown_seconds: number
  staleness_seconds: number
  priority_events: boolean
  priority_bits_min: number
  read_username: boolean
  read_platform: boolean
  max_message_chars: number
  skip_emote_only: boolean
  skip_links: boolean
  /**
   * J2Stream: skip text All-Chat itself just posted in chat (command replies,
   * timers, the streamer's send box), tagged `metadata.allchat_sent` by the
   * message-processor, and chat commands a viewer types ("!meta"). Undefined counts as on.
   */
  skip_allchat_sent?: boolean
  enabled_platforms: string[]
  // Remote voice runtime (provider 'azure' or 'elevenlabs'). ttsEndpoint is
  // the speak endpoint; ttsToken is the OBS URL's tts_token, absent when the
  // request rides the owner's session cookie (monitor view, editor preview).
  ttsEndpoint?: string
  ttsToken?: string
}

export interface TTSPlayer {
  speak(message: ChatMessage): void
  /**
   * Call from a click or tap. iOS Safari only lets an <audio> element play
   * when it was first played inside a user gesture; this plays a moment of
   * silence on the element every remote message reuses.
   */
  unlock(): void
  updateSettings(settings: TTSSettings): void
  destroy(): void
}

/**
 * PRIORITY_EVENTS — the 11 event types that bypass sampling, cooldown,
 * and rate limiting (D-31). TikTok `like_aggregate` is explicitly NOT in
 * this set and is always excluded separately (D-32).
 */
export const PRIORITY_EVENTS: ReadonlySet<string> = new Set<string>([
  'subscription',
  'resubscription',
  'gift_subscription',
  'mystery_gift',
  'bits',
  'raid',
  'super_chat',
  'super_sticker',
  'kick_subscription',
  'kick_gift_subscription',
  'kick_donation',
])

const URL_REGEX = /https?:\/\/\S+/gi

/** How long to wait for asynchronously loaded Web Speech voices. */
const VOICE_LOAD_WAIT_MS = 1_500

/** How long the browser voice stands in after a remote voice failed. */
const REMOTE_RETRY_MS = 60_000

const ARABIC_SCRIPT_LANGS = ['fa', 'ar', 'ur', 'ps', 'ckb', 'sd', 'ug']

type Script = 'arabic' | 'latin'

/** The dominant writing system of the text, or null when it has no letters of either. */
export function textScript(text: string): Script | null {
  const arabic = (text.match(/\p{Script=Arabic}/gu) ?? []).length
  const latin = (text.match(/\p{Script=Latin}/gu) ?? []).length
  if (arabic === 0 && latin === 0) return null
  return arabic > latin ? 'arabic' : 'latin'
}

function voiceScript(voice: { lang: string }): Script {
  const lang = voice.lang.toLowerCase()
  return ARABIC_SCRIPT_LANGS.some((l) => lang === l || lang.startsWith(l + '-'))
    ? 'arabic'
    : 'latin'
}

/** Languages to try for Arabic-script text: Persian first when it uses Persian-only letters. */
function arabicScriptLangs(text: string): string[] {
  return /[پچژگ]/.test(text) ? ['fa', 'ar', 'ur'] : ['ar', 'fa', 'ur']
}

/**
 * A stable number in [0, 1) for a message, so every page that samples the
 * same chat (OBS overlay, monitor view) keeps the same messages. FNV-1a over
 * the message id; messages without one fall back to Math.random().
 */
export function sampleValue(message: ChatMessage): number {
  const id = message.id
  if (!id) return Math.random()
  let h = 0x811c9dc5
  for (let i = 0; i < id.length; i++) {
    h ^= id.charCodeAt(i)
    h = Math.imul(h, 0x01000193) >>> 0
  }
  return h / 0x1_0000_0000
}

/** A 50 ms silent WAV, played inside a user gesture to unlock <audio> on iOS. */
function silentWavUrl(): string {
  const samples = 400 // 8 kHz, 8-bit mono
  const bytes = new Uint8Array(44 + samples)
  const view = new DataView(bytes.buffer)
  const ascii = (off: number, str: string): void => {
    for (let i = 0; i < str.length; i++) bytes[off + i] = str.charCodeAt(i)
  }
  ascii(0, 'RIFF')
  view.setUint32(4, 36 + samples, true)
  ascii(8, 'WAVE')
  ascii(12, 'fmt ')
  view.setUint32(16, 16, true)
  view.setUint16(20, 1, true)
  view.setUint16(22, 1, true)
  view.setUint32(24, 8000, true)
  view.setUint32(28, 8000, true)
  view.setUint16(32, 1, true)
  view.setUint16(34, 8, true)
  ascii(36, 'data')
  view.setUint32(40, samples, true)
  bytes.fill(128, 44)
  let bin = ''
  for (const b of bytes) bin += String.fromCharCode(b)
  return `data:audio/wav;base64,${btoa(bin)}`
}

interface QueueItem {
  message: ChatMessage
  priority: boolean
  enqueuedAt: number
}

function capitalizePlatform(p: string): string {
  if (!p) return p
  return p.charAt(0).toUpperCase() + p.slice(1)
}

/**
 * Safe accessor for event metadata numbers (bits, viewers, etc.) which
 * live in ChatMessage.event.metadata (Record<string, unknown>).
 */
function eventNumber(msg: ChatMessage, key: string): number {
  return toFiniteNumber(msg.event?.metadata?.[key]) ?? 0
}

function toFiniteNumber(raw: unknown): number | null {
  if (typeof raw === 'number' && Number.isFinite(raw)) return raw
  if (typeof raw === 'string') {
    const parsed = Number(raw)
    if (Number.isFinite(parsed)) return parsed
  }
  return null
}

/**
 * The viewer count of a raid, from whichever key the producer used.
 *
 * Twitch listeners put it in `metadata.viewer_count`; the message-processor
 * normalizer also copies it into `event.value.amount`. `metadata.viewers` is
 * the legacy key and is still read so replayed older events are not silently
 * announced as zero.
 */
function raidViewers(msg: ChatMessage): number {
  const metadata = msg.event?.metadata
  return (
    toFiniteNumber(metadata?.viewer_count) ??
    toFiniteNumber(msg.event?.value?.amount) ??
    toFiniteNumber(metadata?.viewers) ??
    0
  )
}

/**
 * createTTSPlayer constructs a TTSPlayer with the given initial settings.
 *
 * @param initialSettings - initial TTSSettings (usually loaded from display_settings)
 * @param onFallback - called once per session when the remote voice first fails (D-38)
 * @param onBlocked - J2Stream: called when the browser refuses to play the remote
 *   voice until the page is tapped (autoplay policy, e.g. after a reload)
 */
export function createTTSPlayer(
  initialSettings: TTSSettings,
  onFallback?: () => void,
  onBlocked?: () => void
): TTSPlayer {
  let settings: TTSSettings = { ...initialSettings }
  const queue: QueueItem[] = []
  const cooldowns = new Map<string, number>()
  let bucketTokens = settings.messages_per_minute
  let bucketLastRefill = Date.now()
  let sessionFallback = false
  let fallbackUntil = 0
  let speaking = false

  const synth =
    typeof window !== 'undefined' && window.speechSynthesis ? window.speechSynthesis : null

  function isPriority(msg: ChatMessage): boolean {
    if (!settings.priority_events) return false
    const t = msg.event?.type
    if (!t) return false
    if (!PRIORITY_EVENTS.has(t as string)) return false
    if (t === 'bits') {
      const n = eventNumber(msg, 'bits')
      if (n < settings.priority_bits_min) return false
    }
    return true
  }

  function refillBucket(): void {
    const now = Date.now()
    if (now - bucketLastRefill >= 60_000) {
      bucketTokens = settings.messages_per_minute
      bucketLastRefill = now
    }
  }

  /**
   * Strip all emote positions from the message text. Returns the stripped
   * text plus the ratio of emote-tokens to total whitespace-delimited tokens
   * in the ORIGINAL message text (for emote-heavy skip detection).
   */
  function stripEmotes(msg: ChatMessage): { text: string; emoteRatio: number } {
    const text = msg.message?.text ?? ''
    const emotes = msg.message?.emotes ?? []
    if (emotes.length === 0) {
      return { text, emoteRatio: 0 }
    }
    const ranges: Array<[number, number]> = []
    for (const e of emotes) {
      for (const pos of e.positions ?? []) {
        if (
          Array.isArray(pos) &&
          pos.length === 2 &&
          typeof pos[0] === 'number' &&
          typeof pos[1] === 'number'
        ) {
          ranges.push([pos[0], pos[1]])
        }
      }
    }
    if (ranges.length === 0) {
      return { text, emoteRatio: 0 }
    }
    ranges.sort((a, b) => a[0] - b[0])
    let out = ''
    let cursor = 0
    for (const [start, end] of ranges) {
      if (start > cursor) out += text.slice(cursor, start)
      cursor = end + 1
    }
    if (cursor < text.length) out += text.slice(cursor)

    const origTokenCount = (text.match(/\S+/g) ?? []).length || 1
    const emoteTokenCount = ranges.length
    return { text: out, emoteRatio: emoteTokenCount / origTokenCount }
  }

  /**
   * Format the message into its spoken text, or return null to skip.
   * Applies D-25/26 prefixes, D-29 emote stripping, D-30 URL replacement,
   * D-31 event-specific prefixes, and the max_message_chars cap.
   */
  function formatContent(msg: ChatMessage): string | null {
    const eventType = msg.event?.type as EventType | undefined
    const display = msg.user?.display_name || msg.user?.username || 'Someone'
    const platformPrefix = settings.read_platform ? `${capitalizePlatform(msg.platform)}: ` : ''
    const rawText = msg.message?.text ?? ''

    if (eventType && PRIORITY_EVENTS.has(eventType)) {
      switch (eventType) {
        case 'subscription':
        case 'kick_subscription':
          return `${platformPrefix}New subscription from ${display}`
        case 'resubscription':
          return `${platformPrefix}${display} resubscribed`
        case 'gift_subscription':
        case 'kick_gift_subscription':
        case 'mystery_gift':
          return `${platformPrefix}${display} gifted a subscription`
        case 'bits': {
          const bits = eventNumber(msg, 'bits')
          return `${platformPrefix}${display} cheered ${bits} bits${rawText ? `: ${rawText}` : ''}`
        }
        case 'raid': {
          const viewers = raidViewers(msg)
          return `${platformPrefix}${display} raided with ${viewers} viewers`
        }
        case 'super_chat':
        case 'super_sticker':
          return `${platformPrefix}Super chat from ${display}${rawText ? `: ${rawText}` : ''}`
        case 'kick_donation':
          return `${platformPrefix}Donation from ${display}${rawText ? `: ${rawText}` : ''}`
      }
    }

    // Regular chat message
    const stripped = stripEmotes(msg)
    let text = stripped.text

    // D-29 emote-heavy skip
    if (settings.skip_emote_only && stripped.emoteRatio > 0.5) {
      return null
    }

    // D-30 URL handling: replace URLs with literal "link".
    // skip_links applies when the message, after removing URLs entirely, is
    // only whitespace/punctuation (i.e. the message had no meaningful content
    // besides the URL). In that case we skip rather than say "link" alone.
    const hasUrl = URL_REGEX.test(text)
    URL_REGEX.lastIndex = 0 // reset stateful regex
    if (settings.skip_links && hasUrl) {
      const withoutUrls = text.replace(URL_REGEX, '')
      const onlyPunctOrWhitespace = /^[\s\p{P}]*$/u.test(withoutUrls)
      if (onlyPunctOrWhitespace) {
        return null
      }
    }
    text = text.replace(URL_REGEX, 'link')
    // Skip if nothing meaningful remains (e.g. pure-whitespace message)
    if (text.trim() === '') return null

    // Length cap (D-24 max_message_chars)
    if (text.length > settings.max_message_chars) {
      text = text.slice(0, settings.max_message_chars)
    }

    // D-25 username prefix / D-26 platform prefix
    const prefix = settings.read_username ? `${display} says: ` : ''
    return `${platformPrefix}${prefix}${text}`
  }

  function speak(message: ChatMessage): void {
    if (!settings.enabled) return
    if (!settings.enabled_platforms.includes(message.platform)) return
    if (message.event?.type === 'like_aggregate') return // D-32 always exclude
    if (
      settings.skip_allchat_sent !== false &&
      (message.metadata?.allchat_sent === true ||
        (message.message?.text ?? '').trimStart().startsWith('!'))
    )
      return

    const priority = isPriority(message)

    // D-31 sampling / priority gating
    if (!priority) {
      if (settings.filter_mode === 'priority_only') return
      if (settings.filter_mode === 'sample' && sampleValue(message) >= settings.sample_rate) return
    }

    const uname = (message.user?.username ?? '').toLowerCase()

    // D-35 per-user cooldown (priority bypasses)
    if (!priority) {
      const last = cooldowns.get(uname) ?? 0
      if (Date.now() - last < settings.user_cooldown_seconds * 1000) return
    }

    // D-36 token bucket (priority bypasses)
    refillBucket()
    if (!priority) {
      if (bucketTokens <= 0) return
      bucketTokens--
    }

    cooldowns.set(uname, Date.now())

    // D-33 queue management
    if (queue.length >= settings.max_queue) {
      if (priority) {
        const idx = queue.findIndex((q) => !q.priority)
        if (idx >= 0) {
          queue.splice(idx, 1)
        } else {
          return // all priority already — no room
        }
      } else {
        return // non-priority full: drop
      }
    }

    queue.push({ message, priority, enqueuedAt: Date.now() })
    void pump()
  }

  async function pump(): Promise<void> {
    if (speaking) return
    const item = queue.shift()
    if (!item) return

    // D-37 staleness check at dequeue
    const ts =
      typeof item.message.timestamp === 'string'
        ? Date.parse(item.message.timestamp)
        : Number(item.message.timestamp)
    if (Number.isFinite(ts) && Date.now() - ts > settings.staleness_seconds * 1000) {
      void pump()
      return
    }

    const text = formatContent(item.message)
    if (!text) {
      void pump()
      return
    }

    speaking = true
    try {
      if (Date.now() < fallbackUntil || settings.provider === 'browser') {
        await speakBrowser(text)
      } else {
        await speakRemote(text)
      }
    } catch (err) {
      // J2Stream: the browser wants a tap before it plays audio (autoplay
      // policy after a reload). Reading with the browser voice instead would
      // be English for Persian chat, so skip this message and ask for a tap.
      if ((err as { name?: unknown } | null)?.name === 'NotAllowedError') {
        unlocked = false
        try {
          onBlocked?.()
        } catch {
          /* swallow */
        }
        return
      }
      // D-38: remote voice failure → Web Speech. J2Stream: only for a minute,
      // then the remote voice is tried again; a phone browser often has no
      // voice for the chat's language, so a permanent switch would leave it
      // reading Persian with an English voice until reload.
      fallbackUntil = Date.now() + REMOTE_RETRY_MS
      if (!sessionFallback) {
        sessionFallback = true
        try {
          onFallback?.()
        } catch {
          /* swallow */
        }
      }
      try {
        await speakBrowser(text)
      } catch {
        /* swallow */
      }
    } finally {
      speaking = false
      void pump()
    }
  }

  // Chrome and Edge lose `onend` when nothing references the utterance any
  // more (it is garbage collected mid-speech), can stay paused, and can drop
  // an utterance spoken right after cancel(). Each of these left `speaking`
  // true forever, so TTS fell silent until the page was reloaded. Keep a
  // reference, cancel only when something is actually queued, resume first,
  // and never wait longer than the text could take to say.
  let currentUtterance: SpeechSynthesisUtterance | null = null

  function speakBrowser(text: string): Promise<void> {
    return new Promise((resolve) => {
      if (!synth || typeof SpeechSynthesisUtterance === 'undefined') {
        resolve()
        return
      }
      const engine = synth
      let done = false
      let watchdog: ReturnType<typeof setTimeout> | undefined
      const finish = (): void => {
        if (done) return
        done = true
        if (watchdog !== undefined) clearTimeout(watchdog)
        currentUtterance = null
        resolve()
      }

      const run = (voices: SpeechSynthesisVoice[]): void => {
        // No overlap (Pitfall 10); a needless cancel() can drop the next utterance.
        if (currentUtterance || engine.speaking || engine.pending) engine.cancel()
        try {
          engine.resume?.()
        } catch {
          /* swallow */
        }
        const u = new SpeechSynthesisUtterance(text)
        u.volume = settings.volume
        u.rate = settings.rate
        u.pitch = settings.pitch
        const voice = pickVoice(text, voices)
        if (voice) {
          u.voice = voice
          u.lang = voice.lang
        } else if (settings.voice_uri) {
          console.warn(
            `[TTS] Voice '${settings.voice_uri}' not available in this browser — using default (D-28)`
          )
        }
        u.onend = finish
        u.onerror = finish
        currentUtterance = u
        const rate = settings.rate > 0.1 ? settings.rate : 0.1
        const limitMs = Math.min(60_000, 4_000 + (text.length * 150) / rate)
        watchdog = setTimeout(() => {
          if (done) return
          console.warn('[TTS] Speech did not finish in time — skipping to the next message')
          try {
            engine.cancel()
          } catch {
            /* swallow */
          }
          finish()
        }, limitMs)
        engine.speak(u)
      }

      const voices = engine.getVoices() ?? []
      if (voices.length > 0 || !settings.voice_uri) {
        run(voices)
        return
      }
      // Voices load asynchronously (Edge's online voices especially); the
      // first messages after a page load would otherwise use the default voice.
      let waited = false
      const onVoices = (): void => {
        if (waited) return
        waited = true
        engine.removeEventListener?.('voiceschanged', onVoices)
        run(engine.getVoices() ?? [])
      }
      engine.addEventListener?.('voiceschanged', onVoices)
      setTimeout(onVoices, VOICE_LOAD_WAIT_MS)
    })
  }

  /**
   * The configured voice, or — when the message is written in a script that
   * voice cannot read (a Persian voice and an English message, or the other
   * way round) — a voice for the message's script. A fallback prefers the
   * configured voice's kind (Edge "Online" voices) and otherwise the first
   * match. Without a configured voice the browser default is used.
   */
  function pickVoice(
    text: string,
    voices: SpeechSynthesisVoice[]
  ): SpeechSynthesisVoice | undefined {
    const configured = settings.voice_uri
      ? voices.find((v) => v.voiceURI === settings.voice_uri)
      : undefined
    if (!configured) return undefined
    const script = textScript(text)
    if (script === null || voiceScript(configured) === script) return configured
    const wanted = script === 'arabic' ? arabicScriptLangs(text) : ['en']
    const candidates = voices.filter((v) => wanted.some((l) => v.lang.toLowerCase().startsWith(l)))
    if (candidates.length === 0) return configured
    const online = /online|natural/i.test(configured.name)
    return candidates.find((v) => online === /online|natural/i.test(v.name)) ?? candidates[0]
  }

  // One <audio> element for every remote message, so the iOS unlock (a
  // play() inside a tap) keeps applying to later messages.
  let remoteAudio: HTMLAudioElement | null = null
  function audioElement(): HTMLAudioElement | null {
    if (typeof Audio === 'undefined') return null
    if (!remoteAudio) remoteAudio = new Audio()
    return remoteAudio
  }

  let unlocked = false
  function unlock(): void {
    const audio = audioElement()
    if (unlocked || !audio || !audio.paused) return
    try {
      audio.src = silentWavUrl()
      void audio
        .play()
        .then(() => {
          unlocked = true
        })
        .catch(() => {})
    } catch {
      /* swallow */
    }
    try {
      synth?.resume?.()
    } catch {
      /* swallow */
    }
  }

  async function speakRemote(text: string): Promise<void> {
    if (!settings.ttsEndpoint) {
      throw new Error('remote voice endpoint not configured')
    }
    const headers: Record<string, string> = { 'Content-Type': 'application/json' }
    // SECURITY (audit M17): the tts_token travels in the Authorization header.
    if (settings.ttsToken) headers.Authorization = `Bearer ${settings.ttsToken}`
    const resp = await fetch(settings.ttsEndpoint, {
      method: 'POST',
      headers,
      credentials: 'same-origin',
      body: JSON.stringify({
        text,
        provider: settings.provider,
        rate: settings.rate,
        pitch: settings.pitch,
      }),
    })
    if (!resp.ok) {
      throw new Error(`TTS speak ${resp.status}`)
    }
    const blob = await resp.blob()
    const audio = audioElement()
    if (!audio) return
    const url = URL.createObjectURL(blob)
    audio.src = url
    audio.volume = settings.volume
    await new Promise<void>((resolve, reject) => {
      // Never wait longer than the clip could take; a stalled element must
      // not silence TTS until reload.
      const watchdog = setTimeout(() => done(), Math.min(60_000, 6_000 + text.length * 200))
      const done = (err?: unknown): void => {
        clearTimeout(watchdog)
        audio.onended = null
        audio.onerror = null
        try {
          URL.revokeObjectURL(url)
        } catch {
          /* swallow */
        }
        if (err) reject(err)
        else resolve()
      }
      audio.onended = () => done()
      audio.onerror = () => done(new Error('audio playback failed'))
      // A refused play() (no user gesture yet) falls back to the browser voice.
      audio.play().catch((e: unknown) => done(e))
    })
  }

  function updateSettings(newSettings: TTSSettings): void {
    const oldPerMinute = settings.messages_per_minute
    settings = { ...newSettings }
    // Clamp bucket to new capacity so a shrunk bucket doesn't overflow.
    if (settings.messages_per_minute !== oldPerMinute) {
      bucketTokens = Math.min(bucketTokens, settings.messages_per_minute)
    }
  }

  function destroy(): void {
    try {
      synth?.cancel()
    } catch {
      /* swallow */
    }
    try {
      remoteAudio?.pause()
    } catch {
      /* swallow */
    }
    remoteAudio = null
    queue.length = 0
    cooldowns.clear()
    currentUtterance = null
    speaking = false
  }

  return { speak, unlock, updateSettings, destroy }
}
