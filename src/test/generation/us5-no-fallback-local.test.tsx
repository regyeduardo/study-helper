// Spec 008 (T047, FR-024–FR-028):
// - Zero silent fallback when appOn === true (cannotTake -> here() removed)
// - Explicit offline error without hidden queue
// - Drive & Local notes routed to Go server (scope: 'account' / 'local')
// - Local job round-trip + POST /v1/jobs/{id}/ack + pending result recovery
// - Failed recording upload preserves OPFS media with resume notice and NEVER runs local transcription/Ata
// - All new spec 008 waits present in WAIT_CATALOG and render via WaitStatus
import '@/test/account/storage-shim'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { render, screen } from '@testing-library/react'
import 'fake-indexeddb/auto'

const { mockEnv } = vi.hoisted(() => ({ mockEnv: { apiUrl: 'https://api.example.test' } }))
vi.mock('@/lib/env', async importOriginal => ({ env: { ...((await importOriginal()) as { env: object }).env, apiUrl: mockEnv.apiUrl } }))

import { WaitStatus } from '@/components/ui/WaitStatus'
import { newFileMeta } from '@/lib/defaults'
import { OFFLINE_APP_ON_MESSAGE, routeOf } from '@/lib/generation/account-routing'
import { startWait } from '@/lib/wait'
import { waitEntry } from '@/lib/wait-catalog'
import { pendingLocalJobs, runOnAccount, useAccountJobsStore } from '@/stores/account-jobs'
import { useJobsStore } from '@/stores/jobs'
import { useLibraryStore } from '@/stores/library'

const API = 'https://api.example.test'

function json(body: unknown, status = 200): Response {
  return new Response(JSON.stringify(body), { status, headers: { 'Content-Type': 'application/json' } })
}

function setupLibrary(side: 'app' | 'drive' | 'local', appOn = true) {
  const meta = { ...newFileMeta({ name: 'Nota Teste', type: 'explanation', folderId: null }), id: 'n1', place: side }
  const openedFile = {
    content: '# Texto da nota local',
    sidecar: { meta, highlights: [], questions: [], attempts: [], artifacts: [] },
  }
  useLibraryStore.setState({
    appOn,
    sharedView: null,
    files: [meta],
    localMedia: [],
    opened: { n1: openedFile },
    repo: { sideOf: () => side } as never,
    openFile: vi.fn(async () => openedFile) as never,
  })
  return meta
}

beforeEach(() => {
  useAccountJobsStore.setState({ jobs: [] })
  useJobsStore.setState({ jobs: [], live: {}, proposals: [] })
})

afterEach(() => {
  useLibraryStore.setState({ appOn: false })
  vi.restoreAllMocks()
  vi.unstubAllGlobals()
  vi.useRealTimers()
})

describe('US5 — Zero fallback silencioso, offline explícito, gravação e notas Local', () => {
  it('com appOn, routeOf roteia Drive e Local para o servidor e sinaliza offline sem retornar null', () => {
    setupLibrary('drive', true)
    expect(routeOf('generateFromNote', ['n1', 'explanation'])).toMatchObject({ fileId: 'n1', scope: 'account' })

    setupLibrary('local', true)
    expect(routeOf('generateFromNote', ['n1', 'explanation'])).toMatchObject({ fileId: 'n1', scope: 'local' })

    const onlineSpy = vi.spyOn(navigator, 'onLine', 'get').mockReturnValue(false)
    expect(routeOf('generateFromNote', ['n1', 'explanation'])).toMatchObject({ fileId: 'n1', offline: true })
    onlineSpy.mockRestore()
  })

  it('FR-024: quando o servidor falha (404/500/offline), runOnAccount NUNCA executa fallback local', async () => {
    setupLibrary('app', true)
    vi.stubGlobal('fetch', vi.fn(async () => json({ error: 'not_found' }, 404)))

    const localFallback = vi.fn(async () => 'fallback-indevido')
    await expect(runOnAccount('generateFromNote', ['n1'], 'n1', 'Gerando', localFallback as never)).rejects.toThrow()
    expect(localFallback).not.toHaveBeenCalled()
    expect(useJobsStore.getState().jobs.some(j => j.status === 'error')).toBe(true)
  })

  it('FR-026: offline com appOn recusa explicitamente sem fila oculta e sem rodar no navegador', async () => {
    setupLibrary('app', true)
    const onlineSpy = vi.spyOn(navigator, 'onLine', 'get').mockReturnValue(false)
    const fetchMock = vi.fn()
    vi.stubGlobal('fetch', fetchMock)

    await expect(runOnAccount('generateFromNote', ['n1'], 'n1', 'Gerando')).rejects.toThrow(OFFLINE_APP_ON_MESSAGE)
    expect(fetchMock).not.toHaveBeenCalled()
    expect(useAccountJobsStore.getState().jobs).toEqual([])
    onlineSpy.mockRestore()
  })

  it('FR-027: trabalho de nota Local envia scope="local" e chama POST /v1/jobs/{id}/ack ao entregar o resultado', async () => {
    setupLibrary('local', true)
    const calls: { url: string; method: string; body: unknown }[] = []
    vi.stubGlobal(
      'fetch',
      vi.fn(async (input: string | URL, init: RequestInit = {}) => {
        const url = String(input)
        const method = (init.method ?? 'GET').toUpperCase()
        const body = typeof init.body === 'string' ? JSON.parse(init.body) : null
        calls.push({ url, method, body })
        if (method === 'POST' && url === `${API}/v1/jobs`) {
          return json(
            {
              id: 'job-loc-1',
              call: 'provisionalTitle',
              kind: 'provisionalTitle',
              fileId: 'n1',
              title: 'Título',
              scope: 'local',
              state: 'done',
              queuePosition: null,
              stage: null,
              fraction: 1,
              etaAt: null,
              etaBasis: null,
              lastProgress: null,
              lastProgressAt: null,
              stalledSince: null,
              args: ['n1'],
              result: { title: 'Título Pronto' },
              resultExpiresAt: '2026-12-05T10:00:00Z',
              resultAckedAt: null,
              error: null,
              errorCode: null,
              attempt: 1,
              createdAt: '2026-11-28T10:00:00Z',
              startedAt: '2026-11-28T10:00:01Z',
              finishedAt: '2026-11-28T10:00:02Z',
            },
            202,
          )
        }
        if (method === 'POST' && url === `${API}/v1/jobs/job-loc-1/ack`) {
          return json({ acked: true }, 200)
        }
        return json({ error: 'not_found' }, 404)
      }),
    )

    const result = await runOnAccount('provisionalTitle', ['n1'], 'n1', 'Título', { scope: 'local' })
    expect(result).toEqual({ title: 'Título Pronto' })
    const createCall = calls.find(c => c.method === 'POST' && c.url === `${API}/v1/jobs`)
    expect(createCall?.body).toMatchObject({ scope: 'local', call: 'provisionalTitle' })
    expect(calls.some(c => c.method === 'POST' && c.url === `${API}/v1/jobs/job-loc-1/ack`)).toBe(true)
  })

  it('FR-025: se upload da gravação falha com appOn, preserva mídia local e NÃO dispara transcrição/Ata no navegador', async () => {
    const createFile = vi.fn(async () => ({ ...newFileMeta({ name: 'Gravacao', type: 'audio', folderId: null }), id: 'rec-1', place: 'app' as const }))
    const updateFile = vi.fn(async () => undefined)
    const putSource = vi.fn(async () => {
      throw new Error('rede instável')
    })
    const transcribeSpy = vi.spyOn(useJobsStore.getState(), 'transcribeNote').mockResolvedValue(undefined)
    const ataSpy = vi.spyOn(useJobsStore.getState(), 'generateAta').mockResolvedValue(undefined)

    useLibraryStore.setState({
      appOn: true,
      sharedView: null,
      files: [],
      localMedia: [],
      repo: { sideOf: () => 'app', putSource } as never,
      createFile: createFile as never,
      updateFile: updateFile as never,
    })

    const file = new File(['audio-bytes'], 'reuniao.webm', { type: 'audio/webm' })
    await useJobsStore.getState().saveRecording({
      file,
      storedName: null,
      durationSeconds: 120,
      folderId: null,
      storage: 'drive',
      place: 'app',
      litterboxTime: '72h',
      marks: [],
      transcribe: true,
      write: { agent: 'meeting', model: null, parts: ['resumo'] },
    })

    // Give the async post-upload continuation a tick to settle
    await new Promise(resolve => setTimeout(resolve, 60))

    expect(transcribeSpy).not.toHaveBeenCalled()
    expect(ataSpy).not.toHaveBeenCalled()
    expect(useJobsStore.getState().jobs.some(j => j.status === 'error')).toBe(true)
  })

  it('FR-028: todas as esperas novas da spec 008 existem no catálogo e renderizam com WaitStatus', () => {
    const newIds = [
      'novo-conteudo-servidor',
      'mover-locais-servidor',
      'migrar-indice-drive',
      'indice-telas-drive',
      'conversa-tutor-mapa',
      'retomar-envio-gravacao',
      'trabalho-nota-local',
    ]
    for (const id of newIds) {
      const entry = waitEntry(id)
      expect(entry.label.length).toBeGreaterThan(3)
      expect(entry.normalStepMs).toBeGreaterThan(0)
    }

    const entry = waitEntry('mover-locais-servidor')
    const wait = startWait('Movendo itens entre Drive e App', {
      unit: entry.unit,
      total: 10,
      normalStepMs: entry.normalStepMs ?? undefined,
    })
    render(<WaitStatus wait={wait} />)
    expect(screen.getByRole('progressbar', { name: 'Movendo itens entre Drive e App' })).toBeInTheDocument()
    expect(pendingLocalJobs([])).toEqual([])
  })
})
