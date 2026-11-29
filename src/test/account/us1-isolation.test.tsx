import { render, screen } from '@testing-library/react'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import { SettingsDialog } from '@/components/dialogs/SettingsDialog'
import { aiFetch, followAppAi, useAppAiStore } from '@/lib/ai/app-ai'
import { aiConfigOf } from '@/lib/ai/config'
import { defaultSettings } from '@/lib/defaults'
import { isLegacyTempHost, LEGACY_TEMP_HOST_MESSAGE } from '@/lib/storage/source-storage'
import { useLibraryStore } from '@/stores/library'
import { useServerAccount } from '@/stores/server-account'

describe('Spec 008 US1 — Isolamento de rede e remoção de vazamentos no navegador', () => {
  beforeEach(() => {
    useAppAiStore.setState({ config: null, providers: [], capabilities: {}, structureOn: false })
    useLibraryStore.setState({ appOn: false })
    useServerAccount.setState({ me: null, status: 'signed-out' })
  })

  afterEach(() => {
    followAppAi(false)
    vi.restoreAllMocks()
  })

  it('FR-005: com estrutura ligada, aiFetch e aiConfigOf NUNCA caem para a IA pessoal nem chamam provedor externo antes da config chegar', async () => {
    const fetchSpy = vi.spyOn(globalThis, 'fetch').mockResolvedValue(new Response('{}', { status: 200 }))
    useLibraryStore.setState({ appOn: true })
    useAppAiStore.setState({ config: null, providers: [], capabilities: {}, structureOn: true })

    // Personal OpenAI key stored in user settings must NEVER be returned while structure is on
    const settings = defaultSettings()
    settings.aiConfig = {
      providers: [{ id: 'openai', type: 'openai', name: 'OpenAI', key: 'sk-personal-secret', base: '' }],
      models: [{ uid: 'p1', pid: 'openai', mid: 'gpt-4o', name: 'GPT-4o' }],
      defaults: { tutor: 'p1' },
      steps: {},
    }
    const resolved = aiConfigOf(settings)
    expect(resolved.providers.some(p => p.key === 'sk-personal-secret')).toBe(false)

    // Direct call to OpenAI while config is not loaded must throw instead of calling api.openai.com directly
    await expect(aiFetch('https://api.openai.com/v1/chat/completions', { method: 'POST' })).rejects.toThrow()
    expect(fetchSpy).not.toHaveBeenCalledWith(expect.stringContaining('api.openai.com'), expect.anything())
  })

  it('FR-006: com estrutura ligada, aba Links/YouTube some em Configurações preservando a chave salva', () => {
    const settings = defaultSettings()
    settings.youtube = { reader: 'gemini', geminiApiKey: 'AIza-personal-key' }
    useLibraryStore.setState({ appOn: true, index: { ...useLibraryStore.getState().index, settings } })
    useServerAccount.setState({
      status: 'signed-in',
      me: {
        user: {
          id: 'u1',
          email: 'ana@test.local',
          name: 'Ana',
          photoUrl: null,
          status: 'enabled',
          appEnabled: true,
          admin: false,
          deleteAt: null,
          hasPassword: true,
          hasGoogle: true,
        },
        requireCode: false,
        device: { id: 'd1', name: 'Chrome' },
        space: { notes: 0, media: 0, reserved: 0, limit: 10 << 30, warnAt: 0.9 },
      },
    })
    render(<SettingsDialog initial="links" />)
    expect(screen.queryByRole('button', { name: 'Links' })).toBeNull()
    expect(screen.queryByLabelText('Chave do Gemini')).toBeNull()
    // Saved key remains untouched in settings
    expect(useLibraryStore.getState().index.settings.youtube.geminiApiKey).toBe('AIza-personal-key')
  })

  it('FR-007: detecta hosts temporários legados sem fazer fetch externo', () => {
    expect(isLegacyTempHost('https://gofile.io/d/abc123')).toBe(true)
    expect(isLegacyTempHost('https://litter.catbox.moe/xyz.mp4')).toBe(true)
    expect(isLegacyTempHost('https://filebin.net/abc/video.mp4')).toBe(true)
    expect(isLegacyTempHost('https://tmpfiles.org/dl/123/a.mp3')).toBe(true)
    expect(isLegacyTempHost('https://onlyfiles.io/f/abc')).toBe(true)
    expect(isLegacyTempHost('https://api.study.ryns.me/v1/media/1/2')).toBe(false)
    expect(LEGACY_TEMP_HOST_MESSAGE).toMatch(/temporário/i)
  })
})
