// Spec 008 (T041, FR-022, FR-023, SC-007):
// Unified sharing via Go server when appOn === true (App, Drive and Local — zero share-worker/Turnstile),
// all 4 deadlines (including Permanente) with quota notice for Drive/Local copy-shares,
// and "Compartilhamentos" category + "Parar de compartilhar" in AccountSpace ("Liberar espaço").
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { MemoryRouter } from 'react-router-dom'

import type { FileMeta } from '@/types/domain'
import { AccountSpace } from '@/components/dialogs/AccountSpace'
import { ShareDialog } from '@/components/dialogs/ShareDialog'
import { defaultIndex, newFileMeta } from '@/lib/defaults'
import { env } from '@/lib/env'
import { LOCAL_ACCOUNT, useAccountStore } from '@/stores/account'
import { useLibraryStore } from '@/stores/library'
import { useUiStore } from '@/stores/ui'

const API = 'https://api.test'

function json(body: unknown, status = 200): Response {
  return new Response(JSON.stringify(body), { status, headers: { 'Content-Type': 'application/json' } })
}

const DRIVE_FILE: FileMeta = {
  ...newFileMeta({ name: 'Aula no Drive', type: 'reading', folderId: null }),
  id: 'drv-file-1',
  place: 'drive',
}

const LOCAL_FILE: FileMeta = {
  ...newFileMeta({ name: 'Anotação Local', type: 'reading', folderId: null }),
  id: 'loc-file-1',
  place: 'local',
}

let calls: { url: string; method: string; body: unknown }[]
let replies: Record<string, () => Response>

beforeEach(() => {
  env.apiUrl = API
  env.shareWorkerUrl = 'https://share.test'
  env.sharedFilesUrl = 'https://files.test'
  env.turnstileSiteKey = '1x00000000000000000000AA'
  calls = []
  replies = {}
  window.turnstile = { render: vi.fn((_el, opts) => (opts.callback('tok'), 'w1')), remove: vi.fn() }
  vi.stubGlobal(
    'fetch',
    vi.fn(async (input: string | URL, init: RequestInit = {}) => {
      const url = String(input)
      const method = (init.method ?? 'GET').toUpperCase()
      const body = typeof init.body === 'string' ? JSON.parse(init.body) : null
      calls.push({ url, method, body })
      return replies[`${method} ${url}`]?.() ?? json({ error: 'not_found' }, 404)
    }),
  )
  useAccountStore.setState({ accounts: [LOCAL_ACCOUNT], activeId: LOCAL_ACCOUNT.id })
  const openedLocal = {
    content: '# Conteúdo da nota local',
    sidecar: { meta: LOCAL_FILE, highlights: [], questions: [], attempts: [], artifacts: [] },
  }
  useLibraryStore.setState({
    appOn: true,
    ready: true,
    folders: [],
    files: [DRIVE_FILE, LOCAL_FILE],
    index: defaultIndex(),
    opened: { 'loc-file-1': openedLocal },
    openedAt: {},
    sizes: {},
    sharedView: null,
    localMedia: [],
    openFile: vi.fn(async (id: string) => (id === 'loc-file-1' ? openedLocal : null)) as never,
    saveShare: vi.fn(async () => undefined) as never,
    dropShare: vi.fn(async () => undefined) as never,
  })
  useUiStore.setState({ overlay: null, toasts: [], menu: null })
})

afterEach(() => {
  useLibraryStore.setState({ appOn: false })
  vi.restoreAllMocks()
  vi.unstubAllGlobals()
  delete window.turnstile
})

describe('US4 — Compartilhamento unificado pelo servidor Go (Drive e Local)', () => {
  it('item do Google Drive com appOn usa LiveShareDialog sem share-worker/Turnstile, oferece Permanente e avisa da cota', async () => {
    replies[`POST ${API}/v1/shares`] = () =>
      json(
        {
          id: 'shr-drv-1',
          itemId: 'drv-file-1',
          kind: 'file',
          title: 'Aula no Drive',
          live: false,
          sourcePlace: 'drive',
          bytes: 4096,
          withExams: false,
          artifacts: ['mapa'],
          expiresIn: 'never',
          expiresAt: null,
          expired: false,
          createdAt: '2026-11-28T10:00:00Z',
          url: `${API}/s/shr-drv-1`,
        },
        201,
      )

    render(
      <MemoryRouter>
        <ShareDialog target="file" id="drv-file-1" />
      </MemoryRouter>,
    )

    const shareBtn = await screen.findByRole('button', { name: 'Compartilhar' })
    expect(window.turnstile!.render).not.toHaveBeenCalled()
    expect(screen.getByRole('radio', { name: 'Permanente' })).toBeInTheDocument()
    expect(screen.getByText(/cota de 10 GB/i)).toBeInTheDocument()

    fireEvent.click(shareBtn)
    const linkInput = (await screen.findByLabelText('Link público, só para leitura')) as HTMLInputElement
    expect(linkInput.value).toBe(`${API}/s/shr-drv-1`)
    expect(calls.filter(c => c.url.includes('share.test') || c.url.includes('files.test'))).toEqual([])
    expect(calls.find(c => c.method === 'POST' && c.url === `${API}/v1/shares`)).toBeTruthy()
  })

  it('item Local com appOn envia localSnapshot para POST /v1/shares sem share-worker/Turnstile', async () => {
    replies[`POST ${API}/v1/shares`] = () =>
      json(
        {
          id: 'shr-loc-1',
          itemId: 'loc-file-1',
          kind: 'file',
          title: 'Anotação Local',
          live: false,
          sourcePlace: 'local',
          bytes: 512,
          withExams: false,
          artifacts: ['mapa'],
          expiresIn: 'never',
          expiresAt: null,
          expired: false,
          createdAt: '2026-11-28T10:00:00Z',
          url: `${API}/s/shr-loc-1`,
        },
        201,
      )

    render(
      <MemoryRouter>
        <ShareDialog target="file" id="loc-file-1" />
      </MemoryRouter>,
    )

    const shareBtn = await screen.findByRole('button', { name: 'Compartilhar' })
    expect(window.turnstile!.render).not.toHaveBeenCalled()
    fireEvent.click(shareBtn)
    await screen.findByLabelText('Link público, só para leitura')

    const postCall = calls.find(c => c.method === 'POST' && c.url === `${API}/v1/shares`)
    expect(postCall?.body).toMatchObject({
      item: 'loc-file-1',
      kind: 'file',
      expiresIn: 'never',
      localSnapshot: expect.objectContaining({
        title: 'Anotação Local',
        content: '# Conteúdo da nota local',
      }),
    })
    expect(calls.filter(c => c.url.includes('share.test'))).toEqual([])
  })

  it('AccountSpace exibe categoria "Compartilhamentos" e permite "Parar de compartilhar" em Liberar espaço', async () => {
    let stopped = false
    replies[`GET ${API}/v1/space`] = () =>
      json({
        notes: 1024 * 1024,
        media: 2 * 1024 * 1024,
        shares: stopped ? 0 : 5 * 1024 * 1024,
        trash: 0,
        reserved: 0,
        used: stopped ? 3 * 1024 * 1024 : 8 * 1024 * 1024,
        limit: 10 * 1024 * 1024 * 1024,
        free: 10 * 1024 * 1024 * 1024 - (stopped ? 3 * 1024 * 1024 : 8 * 1024 * 1024),
        warnAt: 9 * 1024 * 1024 * 1024,
        checkedAt: null,
      })
    replies[`GET ${API}/v1/space/largest`] = () =>
      json({
        items: stopped
          ? []
          : [
              {
                id: 'shr-drv-1',
                shareId: 'shr-drv-1',
                itemId: 'drv-file-1',
                name: 'Aula no Drive (cópia compartilhada)',
                kind: 'share_copy',
                sourcePlace: 'drive',
                noteType: null,
                noteBytes: 0,
                mediaBytes: 0,
                bytes: 5 * 1024 * 1024,
                trashed: false,
                folderPath: 'Compartilhamentos',
              },
            ],
      })
    replies[`DELETE ${API}/v1/shares/shr-drv-1`] = () => {
      stopped = true
      return json({ ok: true })
    }

    render(<AccountSpace onMove={vi.fn()} />)

    // Legend shows "Compartilhamentos"
    expect(await screen.findByText(/Compartilhamentos/)).toBeInTheDocument()

    // Open "Liberar espaço"
    fireEvent.click(screen.getByRole('button', { name: /Liberar espaço/i }))
    expect(await screen.findByText('Aula no Drive (cópia compartilhada)')).toBeInTheDocument()

    // Click "Parar de compartilhar" and confirm
    const stopBtn = screen.getByRole('button', { name: 'Parar de compartilhar' })
    fireEvent.click(stopBtn)
    const confirmDialog = await screen.findByRole('alertdialog')
    fireEvent.click(within(confirmDialog).getByRole('button', { name: 'Parar de compartilhar' }))

    await waitFor(() => {
      expect(calls.some(c => c.method === 'DELETE' && c.url === `${API}/v1/shares/shr-drv-1`)).toBe(true)
    })
  })
})
