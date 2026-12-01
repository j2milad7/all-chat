import { describe, expect, it } from 'vitest'
import { browserTtsSettings } from '@/lib/utils/ttsSettings'

describe('browserTtsSettings', () => {
  it('applies the OBS overlay defaults and always uses the browser voice', () => {
    const s = browserTtsSettings({ tts_provider: 'elevenlabs' }, true)
    expect(s.enabled).toBe(true)
    expect(s.provider).toBe('browser')
    expect(s.filter_mode).toBe('sample')
    expect(s.sample_rate).toBe(0.25)
    expect(s.user_cooldown_seconds).toBe(30)
    expect(s.enabled_platforms).toContain('kick')
  })

  it('takes the overlay settings over the defaults', () => {
    const s = browserTtsSettings(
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
})
