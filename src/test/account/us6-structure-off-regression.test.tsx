// Spec 008 (T052, FR-029, SC-009):
// When appOn === false (without app structure), 100% of browser AI, personal YouTube key, Links tab,
// direct Drive/Local flows, and ShareDialog (WorkerShareDialog) remain intact.
// Toggling structure on -> off restores personal AI and YouTube keys untouched.
import '@/test/account/storage-shim'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { render, screen } from '@testing-library/react'
import { MemoryRouter } from 'react-router-dom'

import { SettingsDialog } from '@/components/dialogs/SettingsDialog'
import { ShareDialog } from '@/components/dialogs/ShareDialog'
import { isAppAiActive, useAppAiStore } from '@/lib/ai/app-ai'
import { aiConfigOf } from '@/lib/ai/config'
import { defaultIndex, newFileMeta } from '@/lib/defaults'
import { env } from '@/lib/env'
import { routeOf } from '@/lib/generation/account-routing'
import { LOCAL_ACCOUNT, useAccountStore } from '@/stores/account'
import { useLibraryStore } from '@/stores/library'
import { useServerAccount } from '@/stores/server-account'
import { useUiStore } from '@/stores/ui'

beforeEach(() => {
  env.apiUrl = 'https://api.test'
  env.shareWorkerUrl = 'https://share.test'
  env.turnstileSiteKey = '1x00000000000000000000AA'
  window.turnstile = { render: vi.fn((_el, opts) => (opts.callback('tok'), 'w1')), remove: vi.fn() }

  const personalIndex = defaultIndex()
  personalIndex.settings.aiConfig = {
    providers: [{ id: 'p-personal', type: 'openai', name: 'Minha OpenAI', key: 'sk-personal-secret-123', base: '' }],
    models: [{ uid: 'm-personal', pid: 'p-personal', mid: 'gpt-4o-mini', name: 'GPT-4o mini' }],
    defaults: { ...personalIndex.settings.aiConfig?.defaults, estudo: 'm-personal' },
    steps: {},
  }
  personalIndex.settings.youtube = { reader: 'gemini', geminiApiKey: 'yt-personal-secret-456' }

  const note = { ...newFileMeta({ name: 'Nota Local Pessoal', type: 'reading', folderId: null }), id: 'n-local', place: 'local' as const }

  useAppAiStore.setState({ structureOn: false, config: null, capabilities: {} })
  useServerAccount.setState({ me: null, status: 'signed-out' })
  useAccountStore.setState({ accounts: [LOCAL_ACCOUNT], activeId: LOCAL_ACCOUNT.id })
  useLibraryStore.setState({
    appOn: false,
    ready: true,
    sharedView: null,
    folders: [],
    files: [note],
    index: personalIndex,
    opened: {},
    openedAt: {},
    sizes: {},
    localMedia: [],
    repo: { sideOf: () => 'local' } as never,
  })
  useUiStore.setState({ overlay: null, toasts: [], menu: null })
})

afterEach(() => {
  useAppAiStore.setState({ structureOn: false, config: null, capabilities: {} })
  useServerAccount.setState({ me: null, status: 'signed-out' })
  useLibraryStore.setState({ appOn: false })
  delete window.turnstile
  vi.restoreAllMocks()
})

describe('US6 — Funcionamento inalterado sem a estrutura do app (appOn === false)', () => {
  it('com appOn === false, IA pessoal e aba Links ficam disponíveis e routeOf retorna null (executa no navegador)', () => {
    expect(isAppAiActive()).toBe(false)
    expect(routeOf('generateFromNote', ['n-local', 'explanation'])).toBeNull()
    expect(routeOf('transcribeNote', ['n-local'])).toBeNull()

    const cfg = aiConfigOf(useLibraryStore.getState().index.settings)
    expect(cfg.providers.find(p => p.id === 'p-personal')?.key).toBe('sk-personal-secret-123')

    render(
      <MemoryRouter>
        <SettingsDialog initial="ai" />
      </MemoryRouter>,
    )
    expect(screen.getByRole('button', { name: 'Inteligência artificial' })).toBeInTheDocument()
    expect(screen.getByRole('button', { name: 'Links' })).toBeInTheDocument()
  })

  it('ligar a estrutura e depois desligar preserva 100% das chaves pessoais de IA e YouTube intactas', () => {
    // Turn structure ON
    useServerAccount.setState({ status: 'signed-in', me: { user: { id: 'u1', email: 'ana@test.local', name: 'Ana', role: 'user', status: 'enabled', appEnabled: true } } as never })
    useLibraryStore.setState({ appOn: true })
    expect(isAppAiActive()).toBe(true)

    const { rerender } = render(
      <MemoryRouter>
        <SettingsDialog initial="general" />
      </MemoryRouter>,
    )
    expect(screen.queryByRole('button', { name: 'Inteligência artificial' })).not.toBeInTheDocument()
    expect(screen.queryByRole('button', { name: 'Links' })).not.toBeInTheDocument()

    // Turn structure OFF again
    useServerAccount.setState({ status: 'signed-in', me: { user: { id: 'u1', email: 'ana@test.local', name: 'Ana', role: 'user', status: 'enabled', appEnabled: false } } as never })
    useLibraryStore.setState({ appOn: false })
    expect(isAppAiActive()).toBe(false)

    // Personal AI and YouTube keys are 100% preserved!
    const settings = useLibraryStore.getState().index.settings
    expect(settings.aiConfig?.providers.find(p => p.id === 'p-personal')?.key).toBe('sk-personal-secret-123')
    expect(settings.youtube.geminiApiKey).toBe('yt-personal-secret-456')

    rerender(
      <MemoryRouter>
        <SettingsDialog initial="general" />
      </MemoryRouter>,
    )
    expect(screen.getByRole('button', { name: 'Inteligência artificial' })).toBeInTheDocument()
    expect(screen.getByRole('button', { name: 'Links' })).toBeInTheDocument()
  })

  it('com appOn === false, ShareDialog preserva o caminho anterior (WorkerShareDialog)', async () => {
    render(
      <MemoryRouter>
        <ShareDialog target="file" id="n-local" />
      </MemoryRouter>,
    )
    // WorkerShareDialog asks Google sign-in for local account (whereas LiveShareDialog calls /v1/shares)
    expect(await screen.findByText(/Entre com o Google para compartilhar/i)).toBeInTheDocument()
  })
})
