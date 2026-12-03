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

import React, { useState } from 'react'
import { toastManager } from '@/lib/toast'
import { Input } from '@/components/ui/input'
import { Button } from '@/components/ui/button'
import { useTranslations } from '@/lib/i18n'
import type { AzureTTSState, AzureVoice } from '@/lib/api/overlays'

/**
 * J2Stream fork: the Azure Speech block of the TTS settings, shown when the
 * provider is "Azure". One key per account (every overlay uses it); the
 * voice list comes from Azure itself, with the Persian voices first.
 */
export interface AzureTTSPanelProps {
  state: AzureTTSState | null
  disabled: boolean
  onSave: (key: string, region: string, voice: string) => Promise<void>
  onRemove: () => Promise<void>
  onFetchVoices: (key?: string, region?: string) => Promise<AzureVoice[]>
}

const PREFERRED_LOCALES = ['fa-IR', 'en-US', 'en-GB']

/** Persian voices first, then English, then the rest by locale and name. */
export function sortAzureVoices(voices: AzureVoice[]): AzureVoice[] {
  const rank = (v: AzureVoice): number => {
    const i = PREFERRED_LOCALES.indexOf(v.locale)
    return i === -1 ? PREFERRED_LOCALES.length : i
  }
  return [...voices].sort(
    (a, b) => rank(a) - rank(b) || a.locale.localeCompare(b.locale) || a.name.localeCompare(b.name)
  )
}

export function AzureTTSPanel({
  state,
  disabled,
  onSave,
  onRemove,
  onFetchVoices,
}: AzureTTSPanelProps): React.ReactElement {
  const t = useTranslations()
  const configured = state?.configured === true
  const [key, setKey] = useState('')
  const [regionInput, setRegionInput] = useState<string | null>(null)
  const [voicePick, setVoicePick] = useState<string | null>(null)
  const [voices, setVoices] = useState<AzureVoice[] | null>(null)
  const [loading, setLoading] = useState(false)
  const [loadError, setLoadError] = useState(false)
  const [saving, setSaving] = useState(false)

  // Typed values win; otherwise show what is saved.
  const region = regionInput ?? state?.region ?? ''
  const voice = voicePick ?? state?.voice ?? ''

  async function loadVoices(): Promise<void> {
    setLoading(true)
    setLoadError(false)
    try {
      const list = sortAzureVoices(await onFetchVoices(key.trim() || undefined, region.trim()))
      setVoices(list)
      if (!voice && list.length > 0) setVoicePick(list[0].name)
    } catch {
      setLoadError(true)
      setVoices(null)
    } finally {
      setLoading(false)
    }
  }

  async function save(): Promise<void> {
    setSaving(true)
    try {
      await onSave(key.trim(), region.trim().toLowerCase(), voice)
      setKey('')
      setRegionInput(null)
      setVoicePick(null)
      toastManager.add({ title: t('overlayEditor.tts.azureSavedToast'), type: 'success' })
    } catch (e) {
      toastManager.add({
        title: t('overlayEditor.tts.azureSaveFailedToast'),
        description: e instanceof Error ? e.message : t('overlayEditor.tts.networkErrorDetail'),
        type: 'error',
      })
    } finally {
      setSaving(false)
    }
  }

  async function remove(): Promise<void> {
    try {
      await onRemove()
      setVoices(null)
      setVoicePick(null)
      setRegionInput(null)
      toastManager.add({ title: t('overlayEditor.tts.azureRemovedToast'), type: 'success' })
    } catch (e) {
      toastManager.add({
        title: t('overlayEditor.tts.azureSaveFailedToast'),
        description: e instanceof Error ? e.message : t('overlayEditor.tts.networkErrorDetail'),
        type: 'error',
      })
    }
  }

  const canLoad = !disabled && region.trim() !== '' && (configured || key.trim() !== '')
  const canSave =
    !disabled &&
    !saving &&
    region.trim() !== '' &&
    voice !== '' &&
    (configured || key.trim() !== '')

  return (
    <div className="space-y-3">
      <p className="text-xs text-text-dim">{t('overlayEditor.tts.azureNote')}</p>
      {configured && state?.voice && state?.region && (
        <p className="text-sm text-text-sub">
          {t('overlayEditor.tts.azureStatus', { voice: state.voice, region: state.region })}
        </p>
      )}

      <div>
        <label htmlFor="tts-azure-key" className="mb-1 block text-sm text-text-sub">
          {t('overlayEditor.tts.azureKey')}
        </label>
        <Input
          id="tts-azure-key"
          type="password"
          autoComplete="off"
          value={key}
          onChange={(e) => setKey(e.target.value)}
          placeholder={configured ? t('overlayEditor.tts.azureKeySavedPlaceholder') : ''}
          disabled={disabled}
        />
      </div>

      <div>
        <label htmlFor="tts-azure-region" className="mb-1 block text-sm text-text-sub">
          {t('overlayEditor.tts.azureRegion')}
        </label>
        <Input
          id="tts-azure-region"
          type="text"
          value={region}
          onChange={(e) => setRegionInput(e.target.value)}
          placeholder="westeurope"
          disabled={disabled}
        />
        <p className="mt-1 text-xs text-text-dim">{t('overlayEditor.tts.azureRegionNote')}</p>
      </div>

      <div>
        <label htmlFor="tts-azure-voice" className="mb-1 block text-sm text-text-sub">
          {t('overlayEditor.tts.azureVoice')}
        </label>
        <div className="flex gap-2">
          <select
            id="tts-azure-voice"
            value={voice}
            onChange={(e) => setVoicePick(e.target.value)}
            disabled={disabled || voices === null}
            className="w-full rounded-lg border border-border bg-surface px-3 py-1.5 text-sm text-text disabled:cursor-not-allowed disabled:opacity-50"
          >
            {voices === null && (
              <option value={voice}>
                {loading
                  ? t('overlayEditor.tts.azureLoadingVoices')
                  : voice || t('overlayEditor.tts.azureVoicesNeedKey')}
              </option>
            )}
            {voices?.map((v) => (
              <option key={v.name} value={v.name}>
                {v.display_name} ({v.locale}, {v.gender})
              </option>
            ))}
          </select>
          <Button
            type="button"
            variant="outline"
            size="sm"
            disabled={!canLoad || loading}
            onClick={() => void loadVoices()}
          >
            {t('overlayEditor.tts.azureLoadVoices')}
          </Button>
        </div>
        {loadError && (
          <p className="mt-1 text-xs text-destructive">{t('overlayEditor.tts.azureVoicesError')}</p>
        )}
      </div>

      <div className="flex gap-2">
        <Button type="button" size="sm" disabled={!canSave} onClick={() => void save()}>
          {saving ? t('overlayEditor.tts.azureSaving') : t('overlayEditor.tts.azureSave')}
        </Button>
        {configured && (
          <Button
            type="button"
            variant="outline"
            size="sm"
            disabled={disabled}
            onClick={() => void remove()}
          >
            {t('overlayEditor.tts.azureRemove')}
          </Button>
        )}
      </div>
    </div>
  )
}
