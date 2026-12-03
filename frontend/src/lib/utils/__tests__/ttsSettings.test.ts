import { describe, expect, it } from 'vitest'
import { overlaySpeakAccess, overlayTtsSettings, ownerSpeakAccess } from '@/lib/utils/ttsSettings'

describe('overlayTtsSettings', () => {
  it('applies the OBS overlay defaults', () => {
    const s = overlayTtsSettings({}, true)
    expect(s.enabled).toBe(true)
    expect(s.provider).toBe('browser')
    expect(s.filter_mode).toBe('sample')
    expect(s.sample_rate).toBe(0.25)
    expect(s.user_cooldown_seconds).toBe(30)
    expect(s.enabled_platforms).toContain('kick')
    expect(s.ttsEndpoint).toBeUndefined()
  })

  it('takes the overlay settings over the defaults', () => {
    const s = overlayTtsSettings(
      {
        tts_filter_mode: 'all',
        tts_user_cooldown_seconds: 0,
        tts_voice_uri: 'Microsoft Farid Online',
        tts_enabled_platforms: ['youtube', 3],
      },
      false
    )
    expect(s.enabled).toBe(false)
    expect(s.filter_mode).toBe('all')
    expect(s.user_cooldown_seconds).toBe(0)
    expect(s.voice_uri).toBe('Microsoft Farid Online')
    expect(s.enabled_platforms).toEqual(['youtube'])
  })

  it('keeps the overlay provider and wires the remote endpoint', () => {
    const owner = overlayTtsSettings({ tts_provider: 'azure' }, true, ownerSpeakAccess('ov-1'))
    expect(owner.provider).toBe('azure')
    expect(owner.ttsEndpoint).toBe('/api/v1/overlays/ov-1/tts/speak-owner')
    expect(owner.ttsToken).toBeUndefined()

    const obs = overlayTtsSettings(
      { tts_provider: 'elevenlabs' },
      true,
      overlaySpeakAccess('ov-1', 'jwt')
    )
    expect(obs.provider).toBe('elevenlabs')
    expect(obs.ttsEndpoint).toBe('/api/v1/overlays/ov-1/tts/speak')
    expect(obs.ttsToken).toBe('jwt')
  })

  it('treats an unknown provider as the browser voice', () => {
    const s = overlayTtsSettings({ tts_provider: 'polly' }, true, ownerSpeakAccess('ov-1'))
    expect(s.provider).toBe('browser')
    expect(s.ttsEndpoint).toBeUndefined()
  })
})
