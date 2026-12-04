import { create } from 'zustand'

import { ApiError } from '@/controllers/api.controller'
import { type AccountJob, ackJob, cancelJob, createJob, dismissJob, getJob, listJobs, retryJob } from '@/controllers/jobs.controller'
import { OFFLINE_APP_ON_MESSAGE } from '@/lib/generation/account-routing'
import type { Wait } from '@/lib/wait'
import type { Job } from '@/stores/jobs'

/**
 * The jobs of generating in the account (spec 007, história 2), as this device sees them: the list for Gerações, kept up to date by
 * the live channel (and by asking the server while someone waits, in case the channel is down), and the wait of a call that went to
 * the account.
 */

const ENDED = new Set(['done', 'failed', 'cancelled', 'dismissed'])
const ACTIVE = new Set(['queued', 'running'])
/** While someone waits for a job, the server is asked this often (the live channel usually tells first). */
export const WAIT_POLL_MS = 3000
/** Safety reconciliation interval while any account job is queued/running (covers retry, reload, WS hiccups — Spec 012 FR-009). */
export const ACTIVE_SYNC_POLL_MS = 5000

interface AccountJobsState {
  jobs: AccountJob[]
  load(): Promise<void>
  apply(job: AccountJob): void
  /**
   * Resolves at the end of the job (done, failed or cancelled); `early`: also when the job gives its result while it goes on (the note a
   * call gives back at once and writes after, 25/11).
   */
  waitFor(id: string, early?: boolean): Promise<AccountJob>
  cancel(id: string): Promise<void>
  retry(id: string): Promise<void>
  dismiss(id: string): Promise<void>
}

const waiting = new Map<string, { resolve: (job: AccountJob) => void; early: boolean }[]>()
let activeSyncTimer: ReturnType<typeof setInterval> | null = null
let activeSyncInFlight = false

const givesEarly = (job: AccountJob) => job.state === 'running' && job.result !== null && job.result !== undefined
const isActiveJob = (job: AccountJob) => ACTIVE.has(job.state)

function stopActiveSync(): void {
  if (activeSyncTimer) {
    clearInterval(activeSyncTimer)
    activeSyncTimer = null
  }
}

function ensureActiveSync(jobs: AccountJob[]): void {
  if (!jobs.some(isActiveJob)) {
    stopActiveSync()
    return
  }
  if (activeSyncTimer) return
  activeSyncTimer = setInterval(() => {
    const state = useAccountJobsStore.getState()
    if (!state.jobs.some(isActiveJob)) {
      stopActiveSync()
      return
    }
    if (activeSyncInFlight) return
    activeSyncInFlight = true
    void state
      .load()
      .catch(() => undefined)
      .finally(() => {
        activeSyncInFlight = false
      })
  }, ACTIVE_SYNC_POLL_MS)
}

async function reconcileOrphanStreams(jobs: AccountJob[]): Promise<void> {
  const terminal = jobs.filter(job => job.state === 'done' || job.state === 'failed' || job.state === 'cancelled')
  if (!terminal.length) return
  try {
    const { useJobsStore } = await import('@/stores/jobs')
    const store = useJobsStore.getState()
    const hasActiveTranscript = new Set(jobs.filter(j => isActiveJob(j) && TRANSCRIBING.has(j.call) && j.fileId).map(j => j.fileId!))
    for (const job of terminal) {
      const endStatus: 'done' | 'failed' | 'cancelled' =
        job.state === 'done' ? 'done' : job.state === 'cancelled' ? 'cancelled' : 'failed'
      const reason = endStatus === 'done' ? undefined : (job.error ?? undefined)
      const fileIds = new Set<string>()
      if (job.fileId) fileIds.add(job.fileId)
      if (typeof job.result === 'string' && job.result) fileIds.add(job.result)
      for (const fid of fileIds) {
        const tSeq = store.liveTranscriptSeq[fid]
        if (tSeq && (tSeq.jobId === job.id || (TRANSCRIBING.has(job.call) && !hasActiveTranscript.has(fid)))) {
          store.endLiveTranscript(fid, tSeq.jobId || job.id, endStatus, reason)
        }
        const nSeq = store.liveSeq[fid]
        if (nSeq && nSeq.jobId === job.id) {
          store.endLiveStream(fid, job.id, endStatus, reason)
        }
      }
    }
  } catch {
    // ignore lazy store import failure
  }
}

export const useAccountJobsStore = create<AccountJobsState>((set, get) => ({
  jobs: [],

  load: async () => {
    const jobs = await listJobs()
    set({ jobs })
    for (const job of jobs) if (ENDED.has(job.state) || givesEarly(job)) settle(job)
    ensureActiveSync(jobs)
    await reconcileOrphanStreams(jobs)
  },

  apply: job => {
    set(state => ({ jobs: state.jobs.some(item => item.id === job.id) ? state.jobs.map(item => (item.id === job.id ? job : item)) : [job, ...state.jobs] }))
    if (ENDED.has(job.state) || givesEarly(job)) settle(job)
    const all = get().jobs
    ensureActiveSync(all)
    if (ENDED.has(job.state)) void reconcileOrphanStreams(all)
  },

  waitFor: (id, early = false) => {
    const known = get().jobs.find(job => job.id === id)
    if (known && (ENDED.has(known.state) || (early && givesEarly(known)))) return Promise.resolve(known)
    return new Promise(resolve => {
      waiting.set(id, [...(waiting.get(id) ?? []), { resolve, early }])
      const poll = setInterval(() => {
        if (!waiting.has(id)) return clearInterval(poll)
        void getJob(id).then(job => get().apply(job), () => undefined)
      }, WAIT_POLL_MS)
    })
  },

  cancel: async id => get().apply(await cancelJob(id)),
  retry: async id => {
    try {
      const retried = await retryJob(id)
      get().apply(retried)
      ensureActiveSync(get().jobs)
    } catch (error) {
      if (error instanceof ApiError && error.code === 'already_running') {
        if (error.data.job) get().apply(error.data.job as AccountJob)
        await import('@/stores/ui')
          .then(({ useUiStore }) => useUiStore.getState().toast('Já há um trabalho em andamento nesta nota. Aguarde terminar ou cancele antes de tentar de novo.'))
          .catch(() => undefined)
        return
      }
      throw error
    }
  },
  dismiss: async id => get().apply(await dismissJob(id)),
}))

/** The waits this state of the job ends: all at the end; at a result given while it goes on, only the ones that take it early. */
function settle(job: AccountJob) {
  const waits = waiting.get(job.id)
  if (!waits) return
  const ending = ENDED.has(job.state)
  const now = waits.filter(wait => ending || wait.early)
  const later = waits.filter(wait => !now.includes(wait))
  if (later.length) waiting.set(job.id, later)
  else waiting.delete(job.id)
  for (const wait of now) wait.resolve(job)
}

// a job that ends in the account changed notes there: this device reads the library again, so what it wrote shows (the note, the mark of
// an explained passage) even if the live channel missed the change (25/11: "Explicação: handshake" pronta em Gerações, não escrita na nota)
useAccountJobsStore.subscribe((state, before) => {
  if (!state.jobs.some(isActiveJob)) stopActiveSync()
  const ended = state.jobs.some(job => job.state === 'done' && before.jobs.some(item => item.id === job.id && item.state !== 'done'))
  if (ended) void import('@/stores/sync').then(({ useSyncStore }) => useSyncStore.getState().syncNow()).catch(() => undefined)
})

/** The calls that transcribe a note: their job in the account shows on the note's page as a transcription made here does (24/11). */
export const TRANSCRIBING = new Set(['transcribeNote', 'redoTranscript'])

/** The account job of these calls on a note, as its page shows it: the one waiting or running, else the last one that failed. */
export function noteAccountJob(jobs: AccountJob[], fileId: string, calls: Set<string>): AccountJob | null {
  const mine = jobs.filter(job => job.fileId === fileId && calls.has(job.call))
  return mine.find(job => job.state === 'queued' || job.state === 'running') ?? mine.find(job => job.state === 'failed') ?? null
}

/** The calls that write the note they start from; the others make a new note and give it back as their result. */
const WRITES_ITSELF = new Set(['generatePending', 'regenerate', 'generateSecondTab'])

/**
 * The account's job writing this note, waiting or running (25/11: the note said "ainda não foi escrita" while the account wrote it): on
 * the note itself ("Gerar agora", "Gerar de novo"), or the note a call gave back at once and writes after ("Explicar", "Gerar desta nota").
 */
export function writingJob(jobs: AccountJob[], fileId: string): AccountJob | null {
  return jobs.find(job => (job.state === 'queued' || job.state === 'running') && ((WRITES_ITSELF.has(job.call) && job.fileId === fileId) || job.result === fileId)) ?? null
}

/** An account job in the shape of a job made here, preserving full Constitution IV wait metadata. */
export function asNoteJob(job: AccountJob, kind: Job['kind']): Job {
  const queued = job.state === 'queued'
  return {
    id: job.id,
    kind,
    title: job.title,
    fileId: job.fileId,
    status: job.state === 'failed' ? 'error' : 'running',
    message: queued ? (job.queuePosition ? `Na fila da conta (${job.queuePosition}º)` : 'Na fila da conta') : (job.stage ?? 'Começando na conta'),
    fraction: queued ? null : job.fraction,
    error: job.state === 'failed' ? (job.error ?? 'Não terminou na conta.') : null,
    startedAt: Date.parse(job.startedAt ?? job.createdAt),
    etaAt: queued ? null : job.etaAt,
    etaBasis: queued ? null : job.etaBasis,
    lastProgress: queued ? null : job.lastProgress,
    lastProgressAt: queued ? null : job.lastProgressAt,
    stalledSince: queued ? null : job.stalledSince,
  }
}

/** Converts a note Job (local or server-backed) into a Constitution IV Wait object for <WaitStatus>. */
export function waitOfNoteJob(job: Job): Wait {
  const startedAt = Number.isFinite(job.startedAt) ? job.startedAt : Date.now()
  const percent = job.fraction === null ? undefined : Math.round(job.fraction * 100)
  const lastAt = job.lastProgressAt ? Date.parse(job.lastProgressAt) : undefined
  const etaAt = job.etaAt ? Date.parse(job.etaAt) : undefined
  const stalledSince = job.stalledSince ? Date.parse(job.stalledSince) : undefined
  return {
    what: job.message || job.title,
    unit: percent === undefined ? undefined : '%',
    ...(percent === undefined ? {} : { total: 100, done: percent }),
    startedAt,
    lastProgressAt: lastAt && Number.isFinite(lastAt) ? lastAt : startedAt,
    lastProgress: job.lastProgress ?? undefined,
    normalStepMs: 3 * 60_000,
    paces: [],
    ...(etaAt && Number.isFinite(etaAt) ? { etaAt, etaBasis: job.etaBasis ?? 'parts' } : {}),
    ...(stalledSince && Number.isFinite(stalledSince) ? { stalledSince } : {}),
  }
}

/** `undefined` survives the trip to the server and back (JSON has no `undefined`): an optional argument stays absent. */
export function packArgs(args: unknown[]): unknown[] {
  return args.map(arg => (arg === undefined ? { $indefinido: true } : arg))
}

export function unpackArgs(args: unknown[]): unknown[] {
  return args.map(arg => (arg && typeof arg === 'object' && (arg as { $indefinido?: boolean }).$indefinido === true ? undefined : arg))
}

export interface RunOnAccountOptions {
  scope?: 'account' | 'local'
  offline?: boolean
  tempUploadId?: string
  /** Called as soon as POST /v1/jobs accepts the server job (Spec 012 FR-013). */
  onCreated?: (job: AccountJob) => void
}

const createdListeners = new Set<(job: AccountJob) => void>()

/** Fires as soon as `POST /v1/jobs` accepts the job (before waiting for completion), so dependent jobs can be queued strictly after it. */
export function waitForJobCreated(call: string, fileId: string | null, run: () => Promise<unknown>): Promise<void> {
  return new Promise(resolve => {
    let settled = false
    const finish = () => {
      if (settled) return
      settled = true
      createdListeners.delete(onJob)
      resolve()
    }
    const onJob = (job: AccountJob) => {
      if (job.call === call && job.fileId === fileId) finish()
    }
    createdListeners.add(onJob)
    void run().then(finish, finish)
  })
}

/** Spec 008 (FR-027): returns completed Local-note jobs whose result has not yet been acknowledged by this browser. */
export function pendingLocalJobs(jobs = useAccountJobsStore.getState().jobs): AccountJob[] {
  return jobs.filter(job => job.scope === 'local' && job.state === 'done' && job.result !== null && job.result !== undefined && !job.resultAckedAt)
}

/**
 * Spec 008 (FR-024, FR-026, FR-027):
 * Runs a generation call 100% on the Go server. NEVER falls back silently to browser execution.
 * - Offline: immediately rejects with OFFLINE_APP_ON_MESSAGE (no hidden offline queue).
 * - Server failure: records an explicit failed task with clear reason and rejects.
 * - Local scope: sends `scope: 'local'` + local note text payload and calls `POST /v1/jobs/{id}/ack` on delivery.
 */
export async function runOnAccount(call: string, args: unknown[], fileId: string | null, title: string, options?: RunOnAccountOptions): Promise<unknown> {
  const opts: RunOnAccountOptions = options && typeof options === 'object' ? options : {}
  if (opts.offline || (typeof navigator !== 'undefined' && navigator.onLine === false)) {
    const { useJobsStore } = await import('@/stores/jobs')
    useJobsStore.getState().trackTask(title, fileId).fail(OFFLINE_APP_ON_MESSAGE)
    throw new Error(OFFLINE_APP_ON_MESSAGE)
  }
  const scope: 'account' | 'local' = opts.scope ?? 'account'
  let localPayload: unknown
  if (scope === 'local' && fileId) {
    try {
      const { useLibraryStore } = await import('@/stores/library')
      const opened = await useLibraryStore.getState().openFile(fileId)
      if (opened) {
        localPayload = { id: fileId, title: opened.sidecar.meta.name, content: opened.content }
      }
    } catch {
      // ignore read failure; server will validate args
    }
  }
  let job: AccountJob
  try {
    job = await createJob({
      call,
      args: packArgs(args),
      fileId,
      title,
      ...(scope === 'local' ? { scope: 'local' } : {}),
      ...(opts.tempUploadId ? { tempUploadId: opts.tempUploadId } : {}),
      ...(localPayload !== undefined ? { localPayload } : {}),
    })
  } catch (error) {
    const { useJobsStore } = await import('@/stores/jobs')
    useJobsStore.getState().trackTask(title, fileId).fail(`Não deu para pedir à conta: ${error instanceof Error ? error.message : String(error)}.`)
    throw error
  }
  useAccountJobsStore.getState().apply(job)
  opts.onCreated?.(job)
  for (const listener of [...createdListeners]) listener(job)
  const end = await useAccountJobsStore.getState().waitFor(job.id, true)
  if (end.state === 'done' || givesEarly(end)) {
    if (scope === 'local' && end.state === 'done') {
      await ackJob(end.id).catch(() => undefined)
    }
    if (call === 'startNewContent' && end.result && typeof end.result === 'object' && 'fileId' in end.result && typeof (end.result as { fileId?: unknown }).fileId === 'string') {
      await import('@/stores/sync').then(({ useSyncStore }) => useSyncStore.getState().syncNow()).catch(() => undefined)
      return (end.result as { fileId: string }).fileId
    }
    return end.result
  }
  if (end.state === 'cancelled') throw new Error('A geração foi cancelada.')
  throw new Error(end.error ?? 'A geração falhou na conta.')
}
