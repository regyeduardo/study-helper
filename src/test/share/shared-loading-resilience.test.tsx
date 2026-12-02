import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { render, screen, waitFor } from '@testing-library/react'
import { MemoryRouter, Route, Routes, useParams } from 'react-router-dom'

import App from '@/App'
import { sharedFetchTimeout } from '@/controllers/live-share.controller'
import { defaultIndex } from '@/lib/defaults'
import { env } from '@/lib/env'
import { SharedStatus, useSharedRoute } from '@/pages/shared'
import { LOCAL_ACCOUNT, useAccountStore } from '@/stores/account'
import { useLibraryStore } from '@/stores/library'
import { useServerAccount } from '@/stores/server-account'
import { useUiStore } from '@/stores/ui'

const API = 'https://api.test'
const FILES = 'https://files.test'
const SHARE_ID = 'LinkInfinitoTest00001'

function json(body: unknown, status = 200): Response {
  return new Response(JSON.stringify(body), { status, headers: { 'Content-Type': 'application/json' } })
}

function SharedTestView() {
  const { shareId = '' } = useParams()
  const route = useSharedRoute(shareId)
  const doc = useLibraryStore(state => (route.fileId ? state.opened[route.fileId] : null))
  if (route.view === 'shared') return <SharedStatus unavailable={Boolean(route.unavailable)} />
  return (
    <div>
      <h1>{doc?.sidecar.meta.name ?? route.view}</h1>
      <p>{doc?.content ?? ''}</p>
    </div>
  )
}

const originalTimeout = sharedFetchTimeout.ms
const originalConnect = useLibraryStore.getState().connect

beforeEach(() => {
  env.apiUrl = API
  env.sharedFilesUrl = FILES
  sharedFetchTimeout.ms = 80
  useAccountStore.setState({ accounts: [LOCAL_ACCOUNT], activeId: LOCAL_ACCOUNT.id, reconnectId: null })
  useServerAccount.setState({ me: null, status: 'signed-out', remembered: null })
  useLibraryStore.setState({
    repo: null,
    accountId: 'local',
    appOn: false,
    ready: true,
    loadError: null,
    folders: [],
    files: [],
    index: defaultIndex(),
    opened: {},
    openedAt: {},
    sizes: {},
    localMedia: [],
    sharedView: null,
    connect: originalConnect,
  })
  useUiStore.setState({ overlay: null, toasts: [], menu: null })
})

afterEach(() => {
  sharedFetchTimeout.ms = originalTimeout
  useLibraryStore.getState().leaveShared()
  useLibraryStore.setState({ connect: originalConnect, ready: true, loadError: null })
  vi.restoreAllMocks()
  vi.unstubAllGlobals()
})

describe('shared link never gets stuck in infinite loading', () => {
  it('opens /shared/:shareId immediately even while own library connect() is still pending', async () => {
    // Library connect never resolves (simulating slow/stalled Drive, IDB, or server session)
    useLibraryStore.setState({
      ready: false,
      connect: vi.fn(() => new Promise<void>(() => {})),
    })

    vi.stubGlobal(
      'fetch',
      vi.fn(async (input: string | URL) => {
        const url = String(input)
        if (url === `${API}/v1/shared/${SHARE_ID}`) {
          return json({
            id: SHARE_ID,
            itemId: 'n1',
            kind: 'file',
            title: 'Nota compartilhada rápida',
            live: true,
            withExams: false,
            artifacts: [],
            createdAt: '2026-12-01T10:00:00Z',
            owner: { name: 'Ana' },
            folders: [],
            files: [
              {
                id: 'n1',
                noteType: 'reading',
                name: 'Nota compartilhada rápida',
                folderId: null,
                parentFileId: null,
                position: 0,
                meta: { id: 'n1', name: 'Nota compartilhada rápida', type: 'reading', status: 'ready', tags: [] },
                createdAt: '2026-12-01T10:00:00Z',
                updatedAt: '2026-12-01T10:00:00Z',
                parts: { text: 'Conteúdo imediato sem esperar biblioteca.' },
                media: null,
              },
            ],
          })
        }
        return json({ error: 'not_found' }, 404)
      }),
    )

    render(
      <MemoryRouter initialEntries={[`/shared/${SHARE_ID}`]}>
        <Routes>
          <Route element={<App />}>
            <Route path="/shared/:shareId" element={<SharedTestView />} />
          </Route>
        </Routes>
      </MemoryRouter>,
    )

    expect(await screen.findByRole('heading', { level: 1, name: 'Nota compartilhada rápida' })).toBeInTheDocument()
    expect(screen.getByText('Conteúdo imediato sem esperar biblioteca.')).toBeInTheDocument()
    expect(screen.queryByText('Abrindo a sua biblioteca')).not.toBeInTheDocument()
  })

  it('transitions to unavailable instead of hanging forever when share manifest is malformed (missing folders)', async () => {
    vi.stubGlobal(
      'fetch',
      vi.fn(async (input: string | URL) => {
        const url = String(input)
        if (url === `${API}/v1/shared/${SHARE_ID}`) return json({ error: 'share_not_found' }, 404)
        if (url === `${FILES}/shared/${SHARE_ID}/share.json`) {
          // Malformed manifest: files is an array, folders is missing
          return json({ version: 2, id: SHARE_ID, kind: 'file', title: 'Quebrado', files: [{ id: 'f1', path: 'f1' }] })
        }
        return new Response(null, { status: 404 })
      }),
    )

    render(
      <MemoryRouter initialEntries={[`/shared/${SHARE_ID}`]}>
        <Routes>
          <Route path="/shared/:shareId" element={<SharedTestView />} />
        </Routes>
      </MemoryRouter>,
    )

    expect(await screen.findByText('Item indisponível')).toBeInTheDocument()
  })

  it('aborts and leaves loading state when fetch stalls past timeout', async () => {
    vi.stubGlobal(
      'fetch',
      vi.fn(
        (_input: string | URL, init?: RequestInit) =>
          new Promise<Response>((_resolve, reject) => {
            init?.signal?.addEventListener('abort', () => reject(new DOMException('Aborted', 'AbortError')))
          }),
      ),
    )

    render(
      <MemoryRouter initialEntries={[`/shared/${SHARE_ID}`]}>
        <Routes>
          <Route path="/shared/:shareId" element={<SharedTestView />} />
        </Routes>
      </MemoryRouter>,
    )

    expect(await screen.findByText('O link demorou demais para responder')).toBeInTheDocument()
    expect(screen.getByRole('button', { name: 'Tentar de novo' })).toBeInTheDocument()
  })

  it('skips share-worker fallback when env.sharedFilesUrl is empty', async () => {
    env.sharedFilesUrl = ''
    const fetchMock = vi.fn(async (input: string | URL) => {
      const url = String(input)
      if (url === `${API}/v1/shared/${SHARE_ID}`) return json({ error: 'share_not_found' }, 404)
      throw new Error(`Unexpected fallback fetch to ${url}`)
    })
    vi.stubGlobal('fetch', fetchMock)

    render(
      <MemoryRouter initialEntries={[`/shared/${SHARE_ID}`]}>
        <Routes>
          <Route path="/shared/:shareId" element={<SharedTestView />} />
        </Routes>
      </MemoryRouter>,
    )

    expect(await screen.findByText('Item indisponível')).toBeInTheDocument()
    expect(fetchMock).toHaveBeenCalledTimes(1)
  })

  it('opens a Drive/Local copy-share manifest (live: false, missing folders/meta/itemId) cleanly', async () => {
    vi.stubGlobal(
      'fetch',
      vi.fn(async (input: string | URL) => {
        const url = String(input)
        if (url === `${API}/v1/shared/${SHARE_ID}`) {
          // Exact legacy Drive copy-share shape written by shares_copy.go
          return json({
            id: SHARE_ID,
            kind: 'file',
            title: 'Aula do Drive',
            live: false,
            sourcePlace: 'drive',
            files: [
              {
                id: 'drv-1',
                name: 'Aula do Drive',
                parts: { text: '# Aula do Drive\n\nTexto da cópia.' },
                media: null,
              },
            ],
          })
        }
        return json({ error: 'not_found' }, 404)
      }),
    )

    render(
      <MemoryRouter initialEntries={[`/shared/${SHARE_ID}`]}>
        <Routes>
          <Route path="/shared/:shareId" element={<SharedTestView />} />
        </Routes>
      </MemoryRouter>,
    )

    expect(await screen.findByRole('heading', { level: 1, name: 'Aula do Drive' })).toBeInTheDocument()
    expect(screen.getByText(/Texto da cópia/)).toBeInTheDocument()
  })
})
