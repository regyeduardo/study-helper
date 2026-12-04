import { env } from '@/lib/env'

/**
 * The live channel of the App (spec 003/007/009/010): the server says when the map changed, pushes jobs,
 * progressive streams (note_stream for Aula/Explicação/Ata and transcript_stream for Transcrição),
 * and background YouTube caption delegation requests (yt_fetch_request).
 * Without the channel, the app asks every 15 s and keeps trying to open it again.
 */

export interface LiveTranscriptBlock {
  speaker: string
  start: number
  end: number
  text: string
}

export interface LiveTranscriptSpeaker {
  id: string
  name: string
}

export interface LiveNoteStreamMsg {
  fileId: string
  jobId: string
  kind?: string
  seq: number
  phase: string
  doneParts?: number
  totalParts?: number
  markdown: string
}

export interface LiveStreamEndMsg {
  fileId: string
  jobId: string
  status: string
  reason?: string
}

export interface LiveTranscriptStreamMsg {
  fileId: string
  jobId: string
  seq: number
  phase: string
  doneParts: number
  totalParts: number
  speakers: Record<string, LiveTranscriptSpeaker>
  blocks: LiveTranscriptBlock[]
}

export interface LiveYoutubeFetchRequest {
  reqId: string
  videoId: string
  url: string
  language: string
  timeoutMs: number
}

export interface LiveCapabilities {
  youtubeExtension: boolean
  clientKind?: string
}

export interface LiveHandlers {
  /** What this device already has: the server answers "map" at once when it has more. */
  seq: () => number
  onMap: () => void
  onSpace?: (space: { notes: number; media: number; reserved: number }) => void
  onAccess?: (access: { status: string; deleteAt?: string }) => void
  /** A job of generating in the account changed (spec 007, história 2). */
  onJob?: (job: unknown) => void
  /** Spec 009/010: progressive markdown chunk while an Aula/Explicação/Ata is being written on the server. */
  onNoteStream?: (msg: LiveNoteStreamMsg) => void
  onNoteStreamEnd?: (msg: LiveStreamEndMsg) => void
  /** Spec 010 (US1): progressive transcript blocks while a Transcrição is running on the server. */
  onTranscriptStream?: (msg: LiveTranscriptStreamMsg) => void
  onTranscriptStreamEnd?: (msg: LiveStreamEndMsg) => void
  /** Spec 010 (US3): silent background YouTube caption request delegated by the server. */
  onYoutubeFetchRequest?: (req: LiveYoutubeFetchRequest) => void
  /** Optional capabilities announced in hello (e.g. YouTube companion extension available). */
  capabilities?: () => LiveCapabilities | undefined
  /** Optional short-lived WebSocket auth ticket provider (Spec 010 US4 iOS ITP fallback). */
  ticket?: () => Promise<string | null>
  /** Optional callback when tab becomes visible again (re-hydrate streams after iOS suspension). */
  onResume?: () => void
  /** Optional callback on WebSocket open/reconnect or fallback poll tick to reconcile account jobs (Spec 012 FR-009). */
  onReconnect?: () => void
}

const POLL_MS = 15_000
const RETRY_MS = [2_000, 5_000, 15_000, 30_000]

/** Opens the channel; returns the function that closes it for good. */
export function openLive(handlers: LiveHandlers): () => void {
  let socket: WebSocket | null = null
  let poll: ReturnType<typeof setInterval> | null = null
  let retry: ReturnType<typeof setTimeout> | null = null
  let tries = 0
  let stopped = false
  let connecting = false
  const baseUrl = `${env.apiUrl.replace(/^http/, 'ws')}/v1/live`

  const startPolling = () => {
    if (poll) return
    handlers.onMap()
    handlers.onReconnect?.()
    poll = setInterval(() => {
      handlers.onMap()
      handlers.onReconnect?.()
    }, POLL_MS)
  }
  const stopPolling = () => {
    if (poll) clearInterval(poll)
    poll = null
  }

  const sendHello = () => {
    if (!socket) return
    if (typeof socket.readyState === 'number' && socket.readyState !== 1) return
    const caps = handlers.capabilities?.()
    socket.send(JSON.stringify({ type: 'hello', seq: handlers.seq(), ...(caps ? { capabilities: caps } : {}) }))
  }

  const connect = async () => {
    if (stopped || connecting) return
    connecting = true
    let url = baseUrl
    try {
      const ticket = handlers.ticket ? await handlers.ticket().catch(() => null) : null
      if (stopped) {
        connecting = false
        return
      }
      if (ticket) url = `${baseUrl}?ticket=${encodeURIComponent(ticket)}`
      socket = new WebSocket(url)
    } catch {
      connecting = false
      startPolling()
      return scheduleRetry()
    }
    connecting = false
    socket.onopen = () => {
      tries = 0
      stopPolling()
      sendHello()
      handlers.onReconnect?.()
    }
    socket.onmessage = event => {
      let message: { type?: string; [field: string]: unknown }
      try {
        message = JSON.parse(String(event.data))
      } catch {
        return
      }
      if (message.type === 'map') handlers.onMap()
      else if (message.type === 'space') handlers.onSpace?.({ notes: Number(message.notes) || 0, media: Number(message.media) || 0, reserved: Number(message.reserved) || 0 })
      else if (message.type === 'access') handlers.onAccess?.({ status: String(message.status), ...(message.deleteAt ? { deleteAt: String(message.deleteAt) } : {}) })
      else if (message.type === 'job' && message.job) handlers.onJob?.(message.job)
      else if (message.type === 'note_stream' && typeof message.fileId === 'string' && typeof message.markdown === 'string') {
        handlers.onNoteStream?.({
          fileId: message.fileId,
          jobId: String(message.jobId ?? ''),
          ...(typeof message.kind === 'string' ? { kind: message.kind } : {}),
          seq: Number(message.seq) || 0,
          phase: String(message.phase ?? 'writing'),
          ...(typeof message.doneParts === 'number' ? { doneParts: message.doneParts } : {}),
          ...(typeof message.totalParts === 'number' ? { totalParts: message.totalParts } : {}),
          markdown: message.markdown,
        })
      } else if (message.type === 'note_stream_end' && typeof message.fileId === 'string') {
        handlers.onNoteStreamEnd?.({
          fileId: message.fileId,
          jobId: String(message.jobId ?? ''),
          status: String(message.status ?? 'done'),
          ...(typeof message.reason === 'string' && message.reason ? { reason: message.reason } : {}),
        })
      } else if (message.type === 'transcript_stream' && typeof message.fileId === 'string' && Array.isArray(message.blocks)) {
        handlers.onTranscriptStream?.({
          fileId: message.fileId,
          jobId: String(message.jobId ?? ''),
          seq: Number(message.seq) || 0,
          phase: String(message.phase ?? 'transcribing'),
          doneParts: Number(message.doneParts) || 0,
          totalParts: Number(message.totalParts) || 0,
          speakers: (message.speakers as Record<string, LiveTranscriptSpeaker>) ?? {},
          blocks: message.blocks as LiveTranscriptBlock[],
        })
      } else if (message.type === 'transcript_stream_end' && typeof message.fileId === 'string') {
        handlers.onTranscriptStreamEnd?.({
          fileId: message.fileId,
          jobId: String(message.jobId ?? ''),
          status: String(message.status ?? 'done'),
          ...(typeof message.reason === 'string' && message.reason ? { reason: message.reason } : {}),
        })
      } else if (message.type === 'yt_fetch_request' && typeof message.reqId === 'string' && typeof message.videoId === 'string') {
        handlers.onYoutubeFetchRequest?.({
          reqId: message.reqId,
          videoId: message.videoId,
          url: String(message.url ?? `https://www.youtube.com/watch?v=${message.videoId}`),
          language: String(message.language ?? ''),
          timeoutMs: Number(message.timeoutMs) || 12_000,
        })
      }
    }
    socket.onclose = () => {
      socket = null
      if (stopped) return
      startPolling()
      scheduleRetry()
    }
  }

  const scheduleRetry = () => {
    if (stopped || retry) return
    retry = setTimeout(() => {
      retry = null
      tries += 1
      void connect()
    }, RETRY_MS[Math.min(tries, RETRY_MS.length - 1)])
  }

  const onVisibility = () => {
    if (stopped || typeof document === 'undefined' || document.visibilityState !== 'visible') return
    handlers.onResume?.()
    if (!socket || socket.readyState === WebSocket.CLOSED || socket.readyState === WebSocket.CLOSING) {
      if (retry) {
        clearTimeout(retry)
        retry = null
      }
      tries = 0
      void connect()
    } else if (socket.readyState === WebSocket.OPEN) {
      sendHello()
    }
  }

  if (typeof document !== 'undefined') {
    document.addEventListener('visibilitychange', onVisibility)
  }

  void connect()
  return () => {
    stopped = true
    if (typeof document !== 'undefined') {
      document.removeEventListener('visibilitychange', onVisibility)
    }
    stopPolling()
    if (retry) clearTimeout(retry)
    retry = null
    socket?.close()
    socket = null
  }
}
