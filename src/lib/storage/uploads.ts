import { ApiError } from '@/controllers/api.controller'
import { completeUpload, confirmUploadPart, DirectUploadFallbackError, presignUploadParts, putPresignedPart, putUploadPart, startUpload, type UploadPurpose } from '@/controllers/library-api.controller'
import { AppSpaceFullError } from '@/lib/storage/repository'

/**
 * Sending a file or media to the App (spec 003 FR-019/FR-044 + spec 010 direct R2 presigned parallel uploads):
 * splits into 10 MiB parts, uploads up to 4 parts in parallel directly to Cloudflare R2 via short-lived SigV4
 * presigned URLs (with automatic fallback to API proxy when direct upload is unavailable), and records every
 * finished part so a dropped connection resumes seamlessly where it stopped.
 */

export const DEFAULT_UPLOAD_CONCURRENCY = 4
const PRESIGN_BATCH_SIZE = 32

export interface UploadProgress {
  state: 'uploading' | 'stored'
  sentBytes: number
  totalBytes: number
}

export interface UploadOptions {
  onProgress?: (progress: UploadProgress) => void
  /** How many times a part that failed for the connection is sent again before stopping (default 3). */
  retries?: number
  /** The pause between tries; tests pass a no-op. */
  wait?: (ms: number) => Promise<void>
  /** How long one part may take before it is given up and sent again (3 min: the server gives up on the storage at 2). */
  partTimeout?: number
  /** Cancelar of the window it runs in: the parts going stop at once, and nothing more is sent. */
  signal?: AbortSignal
  /** Concurrent parts uploaded in parallel (default 4). */
  concurrency?: number
}

/**
 * The upload the person is waiting for in the window right now (23/11, the owner: "não tem um botão de cancelar"): Cancelar stops it
 * between parts, and the bar shows how much went. The parts already sent stay on the server, so sending again goes on from there.
 */
export const watchedUpload: { cancelled?: () => boolean; onProgress?: (progress: UploadProgress) => void } = {}

/** Cancelar in the window: nothing more is sent; what went stays for a next try. */
export class UploadCancelled extends Error {
  constructor() {
    super('Envio cancelado. O que já subiu fica guardado: mandar de novo continua de onde parou.')
  }
}

/** The connection fell and the tries ran out: the parts already sent stay on the server for the next try. */
export class UploadInterrupted extends Error {
  constructor(
    readonly upload: string,
    readonly sentBytes: number,
    readonly totalBytes: number,
  ) {
    super('A conexão caiu no meio do envio. Ele continua de onde parou quando a internet voltar.')
    this.name = 'UploadInterrupted'
  }
}

const sleep = (ms: number) => new Promise<void>(resolve => setTimeout(resolve, ms))
/** Worth trying again: no connection, or the server failing for a moment. */
const transient = (error: unknown) => error instanceof ApiError && (error.code === 'offline' || error.status >= 500)

const combineSignals = (signals: AbortSignal[]): AbortSignal => {
  if (signals.length === 1) return signals[0]
  if (typeof AbortSignal.any === 'function') return AbortSignal.any(signals)
  const controller = new AbortController()
  for (const s of signals) {
    if (s.aborted) {
      controller.abort(s.reason)
      break
    }
    s.addEventListener('abort', () => controller.abort(s.reason), { once: true })
  }
  return controller.signal
}

export async function uploadMedia(job: { purpose?: UploadPurpose; item: string; media: string; file: Blob; name: string; mime?: string }, options: UploadOptions = {}): Promise<{ upload: string; key: string; bytes: number; mime: string }> {
  const { onProgress, retries = 3, wait = sleep, partTimeout = 180_000, signal, concurrency = DEFAULT_UPLOAD_CONCURRENCY } = options
  const totalBytes = job.file.size
  const mime = job.mime || job.file.type || 'application/octet-stream'
  let start
  try {
    start = await startUpload({ purpose: job.purpose, item: job.item, media: job.media, name: job.name, mime, bytes: totalBytes })
  } catch (error) {
    if (error instanceof ApiError && error.code === 'no_space') throw new AppSpaceFullError(totalBytes, Number(error.data.missing) || totalBytes)
    throw error
  }
  // spec 007 (FR-051): from 9 GB, sending to the App says how much is left
  void warnNearLimit()
  const size = start.partSize
  const count = Math.max(1, Math.ceil(totalBytes / size))
  const done = new Set(start.parts.map(part => part.n))
  const sizeOf = (n: number) => Math.min(n * size, totalBytes) - (n - 1) * size
  let completedBytes = [...done].reduce((sum, n) => sum + sizeOf(n), 0)
  const inFlight = new Map<number, number>()
  const tell = (progress: UploadProgress) => {
    onProgress?.(progress)
    watchedUpload.onProgress?.(progress)
  }
  const emitProgress = () => {
    let active = 0
    for (const bytes of inFlight.values()) active += bytes
    tell({ state: 'uploading', sentBytes: Math.min(totalBytes, completedBytes + active), totalBytes })
  }
  tell({ state: 'uploading', sentBytes: completedBytes, totalBytes })

  const pending: number[] = []
  for (let n = 1; n <= count; n++) {
    if (!done.has(n)) pending.push(n)
  }

  let directMode = Boolean(start.direct)
  const presignedUrls = new Map<number, string>()
  let presignPromise: Promise<void> | null = null

  const ensurePresignedUrl = async (partNumber: number, forceRefresh = false): Promise<string | null> => {
    if (!directMode) return null
    if (!forceRefresh && presignedUrls.has(partNumber)) return presignedUrls.get(partNumber)!
    if (forceRefresh) presignedUrls.delete(partNumber)
    if (!presignPromise) {
      const batch = forceRefresh
        ? [partNumber]
        : pending.filter(n => !done.has(n) && !presignedUrls.has(n)).slice(0, PRESIGN_BATCH_SIZE)
      if (!batch.includes(partNumber)) batch.unshift(partNumber)
      presignPromise = presignUploadParts(start.upload, batch.slice(0, PRESIGN_BATCH_SIZE))
        .then(res => {
          for (const [k, url] of Object.entries(res.urls)) presignedUrls.set(Number(k), url)
        })
        .catch(error => {
          if (error instanceof ApiError && (error.status === 501 || error.code === 'direct_unsupported')) {
            directMode = false
          } else {
            throw error
          }
        })
        .finally(() => {
          presignPromise = null
        })
    }
    await presignPromise
    return directMode ? (presignedUrls.get(partNumber) ?? null) : null
  }

  const groupAbort = new AbortController()
  const onExternalAbort = () => groupAbort.abort()
  signal?.addEventListener('abort', onExternalAbort, { once: true })
  if (signal?.aborted) groupAbort.abort()

  let cursor = 0
  let firstError: unknown = null

  const uploadOne = async (n: number): Promise<void> => {
    const blob = job.file.slice((n - 1) * size, Math.min(n * size, totalBytes))
    let refreshedUrl = false
    for (let attempt = 0; ; attempt++) {
      if (watchedUpload.cancelled?.() || signal?.aborted) throw new UploadCancelled()
      if (groupAbort.signal.aborted) return
      inFlight.set(n, 0)
      const partSignal = combineSignals([AbortSignal.timeout(partTimeout), groupAbort.signal])
      try {
        const directUrl = directMode ? await ensurePresignedUrl(n, refreshedUrl) : null
        if (directUrl && directMode) {
          try {
            const { etag } = await putPresignedPart(directUrl, blob, partSignal, sent => {
              inFlight.set(n, sent)
              emitProgress()
            })
            await confirmUploadPart(start.upload, n, etag, blob.size)
            break
          } catch (directError) {
            if (signal?.aborted || watchedUpload.cancelled?.()) throw new UploadCancelled()
            if (directError instanceof DirectUploadFallbackError) {
              // R2 CORS not configured or ETag not exposed: seamlessly fall back to proxy upload for this and remaining parts.
              directMode = false
              inFlight.set(n, 0)
              await putUploadPart(start.upload, n, blob, partSignal, sent => {
                inFlight.set(n, sent)
                emitProgress()
              })
              break
            }
            if (directError instanceof ApiError && directError.status === 403 && !refreshedUrl) {
              refreshedUrl = true
              continue
            }
            throw directError
          }
        } else {
          await putUploadPart(start.upload, n, blob, partSignal, sent => {
            inFlight.set(n, sent)
            emitProgress()
          })
          break
        }
      } catch (error) {
        inFlight.delete(n)
        if (error instanceof UploadCancelled || signal?.aborted || watchedUpload.cancelled?.()) throw new UploadCancelled()
        if (groupAbort.signal.aborted) return
        if (!transient(error)) throw error
        if (attempt >= retries) throw new UploadInterrupted(start.upload, completedBytes, totalBytes)
        await wait(1000 * 2 ** attempt)
      }
    }
    inFlight.delete(n)
    done.add(n)
    completedBytes += blob.size
    emitProgress()
  }

  const workerCount = Math.max(1, Math.min(concurrency, pending.length))
  const worker = async () => {
    while (!firstError && !groupAbort.signal.aborted) {
      if (watchedUpload.cancelled?.() || signal?.aborted) {
        firstError = new UploadCancelled()
        groupAbort.abort()
        return
      }
      const idx = cursor++
      if (idx >= pending.length) return
      const n = pending[idx]
      try {
        await uploadOne(n)
      } catch (error) {
        if (!firstError) firstError = error
        groupAbort.abort()
        return
      }
    }
  }

  try {
    await Promise.all(Array.from({ length: workerCount }, () => worker()))
  } finally {
    signal?.removeEventListener('abort', onExternalAbort)
  }
  if (firstError) throw firstError

  const result = await completeUpload(start.upload)
  tell({ state: 'stored', sentBytes: totalBytes, totalBytes })
  return { upload: start.upload, ...result }
}

export interface UploadJob {
  item: string
  media: string
  name: string
  mime: string
  bytes: number
}

/**
 * The uploads that have not finished, per account, kept in this browser so they survive a reload; `resumeAll` (and the browser
 * coming back online, with `listen`) sends them again, and the server takes only the missing parts.
 */
export class UploadQueue {
  private readonly key: string

  constructor(
    accountId: string,
    private readonly blobOf: (item: string, media: string) => Promise<Blob | null>,
    private readonly options: UploadOptions = {},
  ) {
    this.key = `estudo-uploads-${accountId}`
  }

  pending(): UploadJob[] {
    try {
      return JSON.parse(localStorage.getItem(this.key) ?? '[]') as UploadJob[]
    } catch {
      return []
    }
  }

  private keep(jobs: UploadJob[]): void {
    try {
      localStorage.setItem(this.key, JSON.stringify(jobs))
    } catch {
      // private window or full storage: the upload still runs, it just does not survive a reload
    }
  }

  private drop(job: UploadJob): void {
    this.keep(this.pending().filter(other => other.item !== job.item || other.media !== job.media))
  }

  /** Queues and sends; a dropped connection leaves it queued (no error), a refusal (no space, wrong type) takes it out and throws. */
  async add(job: UploadJob): Promise<void> {
    this.keep([...this.pending().filter(other => other.item !== job.item || other.media !== job.media), job])
    await this.run(job)
  }

  async resumeAll(): Promise<void> {
    for (const job of this.pending()) await this.run(job)
  }

  /** Resumes when the browser comes back online; returns the function that stops listening. */
  listen(): () => void {
    const resume = () => void this.resumeAll().catch(() => {})
    window.addEventListener('online', resume)
    return () => window.removeEventListener('online', resume)
  }

  private async run(job: UploadJob): Promise<void> {
    const file = await this.blobOf(job.item, job.media)
    if (!file) return this.drop(job)
    try {
      await uploadMedia({ ...job, file }, this.options)
      this.drop(job)
    } catch (error) {
      if (error instanceof UploadInterrupted) return
      this.drop(job)
      throw error
    }
  }
}

/** "O App está quase cheio: faltam …", once per sending, when the account passed 9 GB (spec 007, FR-051). */
export async function warnNearLimit(): Promise<void> {
  try {
    const { getSpace } = await import('@/controllers/space.controller')
    const space = await getSpace()
    if (space.used < space.warnAt) return
    const { useUiStore } = await import('@/stores/ui')
    const { formatBytes } = await import('@/utils/format')
    useUiStore.getState().toast(space.free > 0 ? `O App da sua conta está quase cheio: faltam ${formatBytes(space.free)}.` : 'O App da sua conta está cheio.')
  } catch {
    // the warning never stops the sending
  }
}
