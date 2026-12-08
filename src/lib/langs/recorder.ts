/**
 * Microphone WAV 16 kHz mono recorder (Spec 011 + Spec 014 Zero-Delay WarmMicSession):
 * - WarmMicSession keeps MediaStream + AudioContext warm across a speaking study session
 *   with a 250 ms circular pre-roll ring buffer (< 10 ms capture start, zero cut first syllable)
 * - Supports short reflex utterances (10 s) and continuous discourse speech up to 60 s
 * - Optional VAD silence auto-stop for Hands-Free ("Mãos-livres") mode
 * - Synchronous cancel safety preventing stuck recordings on quick tap-release
 */

export const PRE_ROLL_MS = 250
export const MAX_RECORD_MS = 10_000
export const MAX_LONG_RECORD_MS = 60_000
const TARGET_RATE = 16_000
const VAD_SPEECH_ONSET_RMS = 0.018
const VAD_SILENCE_RMS = 0.011
const DEFAULT_VAD_SILENCE_MS = 1_300

/** Downsample float32 mono PCM to 16 kHz and wrap in a standard 44-byte RIFF/WAVE 16-bit PCM container. */
export function encodeWav16kMono(samples: Float32Array, inputSampleRate: number): Uint8Array {
  const ratio = inputSampleRate > 0 ? inputSampleRate / TARGET_RATE : 1
  const outLength = Math.max(1, Math.round(samples.length / ratio))
  const buffer = new ArrayBuffer(44 + outLength * 2)
  const view = new DataView(buffer)

  const writeStr = (offset: number, s: string) => {
    for (let i = 0; i < s.length; i++) view.setUint8(offset + i, s.charCodeAt(i))
  }
  writeStr(0, 'RIFF')
  view.setUint32(4, 36 + outLength * 2, true)
  writeStr(8, 'WAVE')
  writeStr(12, 'fmt ')
  view.setUint32(16, 16, true) // PCM fmt chunk size
  view.setUint16(20, 1, true) // PCM format
  view.setUint16(22, 1, true) // mono
  view.setUint32(24, TARGET_RATE, true)
  view.setUint32(28, TARGET_RATE * 2, true) // byte rate
  view.setUint16(32, 2, true) // block align
  view.setUint16(34, 16, true) // bits per sample
  writeStr(36, 'data')
  view.setUint32(40, outLength * 2, true)

  let offset = 44
  for (let i = 0; i < outLength; i++) {
    const start = Math.floor(i * ratio)
    const end = Math.min(samples.length, Math.max(start + 1, Math.floor((i + 1) * ratio)))
    let sum = 0
    for (let j = start; j < end; j++) sum += samples[j]
    const clamped = Math.max(-1, Math.min(1, sum / Math.max(1, end - start)))
    view.setInt16(offset, clamped < 0 ? clamped * 0x8000 : clamped * 0x7fff, true)
    offset += 2
  }
  return new Uint8Array(buffer)
}

/** Real Portuguese guidance for browser getUserMedia errors. */
export function micErrorMessage(error: unknown): string {
  const name = (error as { name?: string } | null)?.name ?? ''
  switch (name) {
    case 'NotAllowedError':
    case 'PermissionDeniedError':
      return 'Permissão do microfone bloqueada. Libere o microfone nas configurações do navegador ou alterne para o teclado.'
    case 'NotFoundError':
    case 'DevicesNotFoundError':
      return 'Nenhum microfone encontrado neste dispositivo. Conecte um microfone ou use o modo teclado.'
    case 'NotReadableError':
    case 'TrackStartError':
      return 'O microfone está ocupado em outro aplicativo. Feche o outro app e tente de novo.'
    case 'SecurityError':
      return 'O microfone exige uma conexão segura (HTTPS ou localhost).'
    default:
      return 'Não foi possível acessar o microfone agora. Você pode tentar de novo ou usar o teclado.'
  }
}

export interface RecordedAudio {
  wav: Blob
  url: string
  durationMs: number
}

export interface MicRecorderHandle {
  stop: () => Promise<RecordedAudio>
  cancel: () => void
}

export interface WarmCaptureOptions {
  maxDurationMs?: number
  vadAutoStop?: boolean
  vadSilenceMs?: number
  onLevel?: (level: number, elapsedMs: number) => void
  onAutoStop?: (audio: RecordedAudio) => void
}

export interface WarmMicSession {
  readonly isWarm: boolean
  startCapture: (options?: WarmCaptureOptions) => MicRecorderHandle
  release: () => void
}

function getAudioContextCtor(): typeof AudioContext {
  return window.AudioContext || (window as unknown as { webkitAudioContext: typeof AudioContext }).webkitAudioContext
}

/**
 * Acquires and pre-warms a live microphone stream + AudioContext with a 250 ms circular pre-roll ring buffer.
 * Subsequent `startCapture()` calls execute synchronously in < 1 ms without re-opening getUserMedia.
 */
export async function acquireWarmMic(): Promise<WarmMicSession> {
  if (typeof navigator === 'undefined' || !navigator.mediaDevices?.getUserMedia) {
    throw Object.assign(new Error('No mediaDevices'), { name: 'SecurityError' })
  }
  const stream = await navigator.mediaDevices.getUserMedia({
    audio: { channelCount: 1, echoCancellation: true, noiseSuppression: true },
  })
  const AudioCtx = getAudioContextCtor()
  const ctx = new AudioCtx()
  if (ctx.state === 'suspended' && typeof ctx.resume === 'function') {
    await ctx.resume().catch(() => undefined)
  }
  const sampleRate = ctx.sampleRate || 48_000
  const maxPreRollSamples = Math.max(1, Math.round((sampleRate * PRE_ROLL_MS) / 1000))
  const source = ctx.createMediaStreamSource(stream)
  const processor = ctx.createScriptProcessor(2048, 1, 1)

  let released = false
  let preRollChunks: Float32Array[] = []
  let preRollCount = 0

  interface ActiveCapture {
    chunks: Float32Array[]
    startedAt: number
    stopped: boolean
    timer: ReturnType<typeof setTimeout>
    options: WarmCaptureOptions
    heardSpeech: boolean
    silenceSince: number | null
    finish: () => Promise<RecordedAudio>
  }
  let active: ActiveCapture | null = null

  const pushPreRoll = (frame: Float32Array) => {
    const copy = new Float32Array(frame)
    preRollChunks.push(copy)
    preRollCount += copy.length
    while (preRollCount > maxPreRollSamples && preRollChunks.length > 0) {
      const head = preRollChunks[0]
      const excess = preRollCount - maxPreRollSamples
      if (excess >= head.length) {
        preRollChunks.shift()
        preRollCount -= head.length
      } else {
        preRollChunks[0] = head.subarray(excess)
        preRollCount -= excess
      }
    }
  }

  const drainPreRoll = (): Float32Array[] => {
    const out = preRollChunks
    preRollChunks = []
    preRollCount = 0
    return out
  }

  processor.onaudioprocess = event => {
    if (released) return
    const input = event.inputBuffer.getChannelData(0)
    if (!active || active.stopped) {
      pushPreRoll(input)
      return
    }
    const copy = new Float32Array(input)
    active.chunks.push(copy)

    let sumSq = 0
    for (let i = 0; i < copy.length; i++) sumSq += copy[i] * copy[i]
    const rms = Math.sqrt(sumSq / Math.max(1, copy.length))
    const level = Math.min(1, rms * 6)
    const now = Date.now()
    const elapsed = now - active.startedAt
    active.options.onLevel?.(level, elapsed)

    if (active.options.vadAutoStop) {
      const silenceLimit = active.options.vadSilenceMs ?? DEFAULT_VAD_SILENCE_MS
      if (rms >= VAD_SPEECH_ONSET_RMS) {
        active.heardSpeech = true
        active.silenceSince = null
      } else if (active.heardSpeech && rms < VAD_SILENCE_RMS) {
        if (active.silenceSince === null) {
          active.silenceSince = now
        } else if (now - active.silenceSince >= silenceLimit && !active.stopped) {
          const finishing = active
          void finishing.finish().then(audio => finishing.options.onAutoStop?.(audio))
        }
      }
    }
  }

  source.connect(processor)
  processor.connect(ctx.destination)

  return {
    get isWarm() {
      return !released
    },
    startCapture(options: WarmCaptureOptions = {}): MicRecorderHandle {
      if (active && !active.stopped) {
        active.stopped = true
        clearTimeout(active.timer)
        active = null
      }
      if (ctx.state === 'suspended' && typeof ctx.resume === 'function') {
        void ctx.resume().catch(() => undefined)
      }
      const maxDuration = Math.max(1_000, Math.min(options.maxDurationMs ?? MAX_RECORD_MS, MAX_LONG_RECORD_MS))
      const initialChunks = drainPreRoll()
      const startedAt = Date.now()

      const cap: ActiveCapture = {
        chunks: initialChunks,
        startedAt,
        stopped: false,
        options,
        heardSpeech: false,
        silenceSince: null,
        timer: setTimeout(() => {
          if (!cap.stopped) {
            void cap.finish().then(audio => options.onAutoStop?.(audio))
          }
        }, maxDuration),
        finish: async (): Promise<RecordedAudio> => {
          if (cap.stopped) {
            return { wav: new Blob([], { type: 'audio/wav' }), url: '', durationMs: 0 }
          }
          cap.stopped = true
          clearTimeout(cap.timer)
          if (active === cap) active = null
          const durationMs = Math.max(PRE_ROLL_MS, Date.now() - startedAt)
          const total = cap.chunks.reduce((sum, c) => sum + c.length, 0)
          const merged = new Float32Array(total)
          let pos = 0
          for (const c of cap.chunks) {
            merged.set(c, pos)
            pos += c.length
          }
          const wavBytes = encodeWav16kMono(merged, sampleRate)
          const wav = new Blob([wavBytes.buffer as ArrayBuffer], { type: 'audio/wav' })
          const url = typeof URL.createObjectURL === 'function' ? URL.createObjectURL(wav) : ''
          return { wav, url, durationMs }
        },
      }
      active = cap

      return {
        stop: cap.finish,
        cancel: () => {
          if (cap.stopped) return
          cap.stopped = true
          clearTimeout(cap.timer)
          if (active === cap) active = null
        },
      }
    },
    release() {
      if (released) return
      released = true
      if (active) {
        active.stopped = true
        clearTimeout(active.timer)
        active = null
      }
      preRollChunks = []
      preRollCount = 0
      processor.disconnect()
      source.disconnect()
      for (const track of stream.getTracks()) track.stop()
      void ctx.close().catch(() => undefined)
    },
  }
}

/** Cold single-shot recorder kept for backward compatibility with standalone components/tests. */
export async function startMicRecorder(
  options: { maxDurationMs?: number; onLevel?: (level: number, elapsedMs: number) => void; onAutoStop?: (audio: RecordedAudio) => void } = {},
): Promise<MicRecorderHandle> {
  const warm = await acquireWarmMic()
  const handle = warm.startCapture({
    maxDurationMs: options.maxDurationMs ?? MAX_RECORD_MS,
    onLevel: options.onLevel,
    onAutoStop: audio => {
      warm.release()
      options.onAutoStop?.(audio)
    },
  })
  return {
    stop: async () => {
      try {
        return await handle.stop()
      } finally {
        warm.release()
      }
    },
    cancel: () => {
      handle.cancel()
      warm.release()
    },
  }
}
