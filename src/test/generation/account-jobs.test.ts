// Spec 007, história 2 (research R10b; T064, T066, T081, T083): com a estrutura ligada e a nota no App, a geração vai para a conta (o
// próprio app num Chromium no servidor) e quem pediu recebe o mesmo valor de antes; senão, roda neste aparelho como sempre.
import '@/test/account/storage-shim'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import 'fake-indexeddb/auto'

const { mockEnv } = vi.hoisted(() => ({ mockEnv: { apiUrl: 'https://api.example.test' } }))
vi.mock('@/lib/env', async importOriginal => ({ env: { ...((await importOriginal()) as { env: object }).env, apiUrl: mockEnv.apiUrl } }))

import type { FileMeta } from '@/types/domain'
import { type AccountJob, createJob, listJobs } from '@/controllers/jobs.controller'
import { newFileMeta } from '@/lib/defaults'
import { routeOf } from '@/lib/generation/account-routing'
import { packArgs, runOnAccount, unpackArgs, useAccountJobsStore, WAIT_POLL_MS } from '@/stores/account-jobs'
import { useJobsStore } from '@/stores/jobs'
import { useLibraryStore } from '@/stores/library'
import { useSyncStore } from '@/stores/sync'
import { FakeAppServer } from '@/test/storage/fake-app-server'

let server: FakeAppServer

function library(note: Partial<FileMeta>, side: 'app' | 'drive' | 'local', appOn = true) {
  const meta = { ...newFileMeta({ name: 'Reunião de teste', type: 'explanation', folderId: null }), id: 'n1', ...note }
  useLibraryStore.setState({ appOn, sharedView: null, files: [meta], localMedia: [], repo: { sideOf: () => side } as never })
  return meta
}

beforeEach(() => {
  server = new FakeAppServer()
  vi.stubGlobal('fetch', (input: string | URL | Request, init?: RequestInit) => server.fetch(input, init))
  useAccountJobsStore.setState({ jobs: [] })
})
afterEach(() => {
  vi.unstubAllGlobals()
  vi.useRealTimers()
})

describe('controlador', () => {
  it('cria e lista; a mesma chamada da mesma nota devolve o trabalho que já existe', async () => {
    const job = await createJob({ call: 'generateFromNote', args: ['n1', 'explanation'], fileId: 'n1', title: 'Gerando · Reunião' })
    expect(job.state).toBe('queued')
    const again = await createJob({ call: 'generateFromNote', args: ['n1', 'explanation'], fileId: 'n1', title: 'Gerando · Reunião' })
    expect(again.id).toBe(job.id)
    expect((await listJobs()).map(item => item.id)).toEqual([job.id])
  })

  it('sem a estrutura, a conta recusa', async () => {
    server.appEnabled = false
    await expect(createJob({ call: 'generateFromNote', args: [], fileId: null, title: 'x' })).rejects.toMatchObject({ code: 'structure_off' })
  })
})

describe('quando vai para a conta', () => {
  it('estrutura ligada, nota no App, Drive ou Local: vai para o servidor Go com scope adequado', () => {
    library({}, 'app')
    expect(routeOf('generateFromNote', ['n1', 'explanation'])).toEqual({ fileId: 'n1', title: 'Gerando · Reunião de teste', scope: 'account' })
    expect(routeOf('generateArtifact', [{ fileId: 'n1', kind: 'mapa' }])?.fileId).toBe('n1')
    library({}, 'drive')
    expect(routeOf('generateFromNote', ['n1'])).toEqual({ fileId: 'n1', title: 'Gerando · Reunião de teste', scope: 'account' })
    library({}, 'local')
    expect(routeOf('generateFromNote', ['n1'])).toEqual({ fileId: 'n1', title: 'Gerando · Reunião de teste', scope: 'local' })
  })

  it('sem a estrutura roda aqui; com a estrutura ligada e offline retorna offline=true sem fallback silencioso (spec 008)', () => {
    library({}, 'app', false)
    expect(routeOf('generateFromNote', ['n1'])).toBeNull()
    library({}, 'app', true)
    const online = vi.spyOn(navigator, 'onLine', 'get').mockReturnValue(false)
    expect(routeOf('generateFromNote', ['n1'])).toMatchObject({ fileId: 'n1', offline: true })
    online.mockRestore()
  })

  it('a gravação que subiu para o App vai, mesmo com a cópia guardada neste navegador (FR-031)', () => {
    library({ origin: { input: 'recording', name: 'r.webm', mime: 'audio/webm', storage: 'drive', storedFileId: 'app:n1/m1' } }, 'app')
    useLibraryStore.setState({ localMedia: [{ storedName: 'r', fileIds: ['n1'] } as never] })
    expect(routeOf('transcribeNote', ['n1', undefined, null])?.fileId).toBe('n1')
  })

  it('uma chamada que não está na lista nunca vai', () => {
    library({}, 'app')
    expect(routeOf('saveRecording', ['n1'])).toBeNull()
    expect(routeOf('startNewContent', [{}])).toEqual({ fileId: null, title: 'Novo conteúdo', scope: 'account' })
  })
})

describe('o valor volta para quem pediu', () => {
  it('argumentos ausentes continuam ausentes na volta', () => {
    expect(unpackArgs(JSON.parse(JSON.stringify(packArgs(['n1', undefined, null, 'x']))))).toEqual(['n1', undefined, null, 'x'])
  })

  it('espera o fim pela conta e devolve o resultado; a falha volta com o motivo', async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true })
    const running = runOnAccount('generateFromNote', ['n1', 'explanation'], 'n1', 'Gerando · Reunião')
    await vi.waitFor(() => expect(server.jobs.size).toBe(1))
    const job = [...server.jobs.values()][0]
    Object.assign(job, { state: 'done', result: 'nota-nova' })
    await vi.advanceTimersByTimeAsync(WAIT_POLL_MS + 10)
    await expect(running).resolves.toBe('nota-nova')
    const failing = runOnAccount('createQuestions', ['n2'], 'n2', 'Prova · Outra')
    const failed = expect(failing).rejects.toThrow('A IA do app está fora do ar agora.')
    await vi.waitFor(() => expect(server.jobs.size).toBe(2))
    Object.assign([...server.jobs.values()][1], { state: 'failed', error: 'A IA do app está fora do ar agora.' })
    await vi.advanceTimersByTimeAsync(WAIT_POLL_MS + 10)
    await failed
  })

  it('o evento do canal ao vivo encerra a espera sem perguntar ao servidor', async () => {
    const running = runOnAccount('generateFromNote', ['n1'], 'n1', 'Gerando')
    await vi.waitFor(() => expect(server.jobs.size).toBe(1))
    const job = [...server.jobs.values()][0]
    useAccountJobsStore.getState().apply({ ...job, state: 'done', result: { id: 'mapa-1' } })
    await expect(running).resolves.toEqual({ id: 'mapa-1' })
  })
})

// 25/11 ("Explicação: handshake" pronta em Gerações e "ainda não foi escrita" na nota): a conta manda a nota que a chamada devolveu
// assim que ela existe, e segue escrevendo; quem pediu recebe a nota nessa hora, como quando roda aqui. Quando o trabalho acaba, este
// aparelho lê a biblioteca de novo, para o que foi escrito aparecer mesmo se o canal ao vivo perdeu a mudança.
describe('a nota que a conta devolve antes de acabar de escrever', () => {
  it('quem pediu recebe a nota quando ela chega no andamento, sem esperar a escrita', async () => {
    const running = runOnAccount('explainSelection', ['n1', 'handshake'], 'n1', 'Explicação · Aula')
    await vi.waitFor(() => expect(server.jobs.size).toBe(1))
    const job = [...server.jobs.values()][0]
    let got: unknown = 'nada'
    void running.then(value => (got = value))
    useAccountJobsStore.getState().apply({ ...job, state: 'running', stage: 'Lendo a Aula' })
    await Promise.resolve()
    expect(got).toBe('nada')
    useAccountJobsStore.getState().apply({ ...job, state: 'running', stage: 'Escrevendo', result: 'explicacao-1' })
    await expect(running).resolves.toBe('explicacao-1')
  })

  it('quando um trabalho acaba na conta, a biblioteca é lida de novo; um que já tinha acabado, não', async () => {
    const syncNow = vi.fn(async () => undefined)
    const realSync = useSyncStore.getState().syncNow
    useSyncStore.setState({ syncNow })
    try {
      const job: AccountJob = { id: 'j1', call: 'explainSelection', kind: 'generation', fileId: 'n1', title: 'Explicação · Aula', state: 'running', queuePosition: null, stage: 'Escrevendo', fraction: 0.5, etaAt: null, etaBasis: null,
        lastProgress: null, lastProgressAt: null, stalledSince: null, args: [], result: 'explicacao-1', error: null, errorCode: null, attempt: 1, createdAt: '2026-11-25T22:52:16Z', startedAt: '2026-11-25T22:52:16Z', finishedAt: null }
      useAccountJobsStore.setState({ jobs: [{ ...job, id: 'velho', state: 'done' }] })
      useAccountJobsStore.getState().apply({ ...job })
      expect(syncNow).not.toHaveBeenCalled()
      useAccountJobsStore.getState().apply({ ...job, state: 'done', finishedAt: '2026-11-25T22:53:00Z' })
      await vi.waitFor(() => expect(syncNow).toHaveBeenCalledTimes(1))
    } finally {
      useSyncStore.setState({ syncNow: realSync })
    }
  })
})

describe('a store de gerações', () => {
  it('com a nota no App, a chamada vai para a conta e não roda nada aqui', async () => {
    library({}, 'app')
    const result = useJobsStore.getState().createQuestions('n1')
    await vi.waitFor(() => expect(server.jobs.size).toBe(1))
    const job = [...server.jobs.values()][0]
    expect(job.call).toBe('createQuestions')
    expect(useJobsStore.getState().jobs).toEqual([])
    useAccountJobsStore.getState().apply({ ...job, state: 'done', result: { count: 12, web: null } })
    await expect(result).resolves.toEqual({ count: 12, web: null })
  })
})

// Spec 008 (FR-024): ZERO fallback silencioso quando a estrutura está ligada — toda recusa ou indisponibilidade do servidor aparece como falha clara.
describe('quando a conta não recebe o trabalho (zero fallback silencioso — spec 008 FR-024)', () => {
  it('qualquer falha do servidor (404, 500, offline ou structure_off) aparece como erro explícito sem executar no navegador', async () => {
    vi.stubGlobal('fetch', async () => new Response(JSON.stringify({ error: 'not_found' }), { status: 404, headers: { 'Content-Type': 'application/json' } }))
    await expect(runOnAccount('transcribeNote', ['n1'], 'n1', 'Transcrição · Reunião')).rejects.toThrow()

    vi.stubGlobal('fetch', async () => {
      throw new TypeError('Failed to fetch')
    })
    await expect(runOnAccount('transcribeNote', ['n1'], 'n1', 'Transcrição · Offline')).rejects.toThrow()

    vi.stubGlobal('fetch', async () => new Response(JSON.stringify({ error: 'internal_error' }), { status: 500, headers: { 'Content-Type': 'application/json' } }))
    await expect(runOnAccount('transcribeNote', ['n1'], 'n1', 'Transcrição · Erro 500')).rejects.toThrow()
    const failed = useJobsStore.getState().jobs.find(job => job.fileId === 'n1' && job.status === 'error')
    expect(failed?.error).toMatch(/conta/)
  })
})

describe('Spec 012 — reconciliação resiliente de jobs ativos, retry e streams órfãos', () => {
  it('FR-009: retry() aciona reconciliação automática até o término mesmo sem evento de WebSocket', async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true })
    const failedJob: AccountJob = {
      id: 'j-retry', call: 'transcribeNote', kind: 'transcribeNote', fileId: 'n1', title: 'Transcrição · Reunião',
      state: 'failed', queuePosition: null, stage: null, fraction: null, etaAt: null, etaBasis: null,
      lastProgress: null, lastProgressAt: null, stalledSince: null, args: [], result: null,
      error: 'Erro temporário', errorCode: 'internal', attempt: 1,
      createdAt: '2026-12-04T12:00:00Z', startedAt: '2026-12-04T12:00:01Z', finishedAt: '2026-12-04T12:00:10Z',
    }
    server.jobs.set('j-retry', { ...failedJob })
    useAccountJobsStore.setState({ jobs: [failedJob] })

    await useAccountJobsStore.getState().retry('j-retry')
    expect(useAccountJobsStore.getState().jobs.find(j => j.id === 'j-retry')?.state).toBe('queued')

    // Server completes the retried job while WS is silent
    Object.assign(server.jobs.get('j-retry'), { state: 'done', finishedAt: '2026-12-04T12:01:00Z' })
    await vi.advanceTimersByTimeAsync(6000)
    await vi.waitFor(() => expect(useAccountJobsStore.getState().jobs.find(j => j.id === 'j-retry')?.state).toBe('done'))
  })

  it('FR-010: load()/apply() encerra liveTranscript e live órfãos quando o job deixou de rodar', async () => {
    useJobsStore.getState().setLiveTranscript('n1', 'j-tr', 1, {
      phase: 'transcribing', doneParts: 1, totalParts: 3, speakers: {}, blocks: [{ speaker: 's1', start: 0, end: 5, text: 'Olá' }],
    })
    useJobsStore.getState().setLiveStream('n2', 'j-ata', 1, '# Ata parcial')
    expect(useJobsStore.getState().liveTranscript.n1).toBeTruthy()
    expect(useJobsStore.getState().live.n2).toBeTruthy()

    const doneTr: AccountJob = {
      id: 'j-tr', call: 'transcribeNote', kind: 'transcribeNote', fileId: 'n1', title: 'Transcrição',
      state: 'done', queuePosition: null, stage: 'Pronta', fraction: 1, etaAt: null, etaBasis: null,
      lastProgress: null, lastProgressAt: null, stalledSince: null, args: [], result: null,
      error: null, errorCode: null, attempt: 1, createdAt: '2026-12-04T12:00:00Z', startedAt: '2026-12-04T12:00:01Z', finishedAt: '2026-12-04T12:01:00Z',
    }
    const failedAta: AccountJob = {
      ...doneTr, id: 'j-ata', call: 'generateAta', kind: 'generateAta', fileId: 'n2', state: 'failed', error: 'Falhou no servidor',
    }
    server.jobs.set('j-tr', doneTr)
    server.jobs.set('j-ata', failedAta)

    await useAccountJobsStore.getState().load()
    expect(useJobsStore.getState().liveTranscript.n1).toBeUndefined()
    expect(useJobsStore.getState().live.n2).toBeUndefined()
    expect(useJobsStore.getState().streamEnded.n2).toMatchObject({ status: 'failed', reason: 'Falhou no servidor' })
  })

  it('FR-002: retry() que recebe 409 already_running aplica o job ativo e avisa o usuário via toast', async () => {
    const activeJob: AccountJob = {
      id: 'j-active', call: 'generateAta', kind: 'generateAta', fileId: 'n1', title: 'Ata · Reunião',
      state: 'running', queuePosition: null, stage: 'Escrevendo a ata', fraction: 0.5, etaAt: null, etaBasis: null,
      lastProgress: 'Escrevendo a ata', lastProgressAt: '2026-12-04T12:00:05Z', stalledSince: null, args: [], result: null,
      error: null, errorCode: null, attempt: 1, createdAt: '2026-12-04T12:00:00Z', startedAt: '2026-12-04T12:00:01Z', finishedAt: null,
    }
    vi.stubGlobal('fetch', async () =>
      new Response(JSON.stringify({ error: 'already_running', job: activeJob }), { status: 409, headers: { 'Content-Type': 'application/json' } }),
    )
    const { useUiStore } = await import('@/stores/ui')
    useUiStore.setState({ toasts: [] })
    await useAccountJobsStore.getState().retry('j-failed')
    expect(useAccountJobsStore.getState().jobs.find(j => j.id === 'j-active')?.state).toBe('running')
    expect(useUiStore.getState().toasts.some(t => t.text.includes('Já há um trabalho em andamento nesta nota'))).toBe(true)
  })
})
