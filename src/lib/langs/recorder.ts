/**
 * Microphone WAV 16 kHz mono recorder (spec 011 / US5):
 * - Captures raw PCM from AudioContext and downsamples cleanly to 16 kHz mono 16-bit WAV
 * - Reports live RMS volume (0..1) and elapsed ms
 * - Auto-stops at MAX_RECORD_MS (10 s)
 * - Maps real browser microphone errors into clear Brazilian Portuguese guidance
 */

export const MAX_RECORD_MS = 10_000
const TARGET_RATE = 16_000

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
      return 'Permissão do microfone bloqueada. Libere o microfone nas configurações do navegador e tente de novo.'
    case 'NotFoundError':
    case 'DevicesNotFoundError':
      return 'Nenhum microfone encontrado neste dispositivo. Conecte um microfone ou use "Pular (não conta)".'
    case 'NotReadableError':
    case 'TrackStartError':
      return 'O microfone está ocupado em outro aplicativo. Feche o outro app e tente de novo.'
    case 'SecurityError':
      return 'O microfone exige uma conexão segura (HTTPS ou localhost).'
    default:
      return 'Não foi possível acessar o microfone agora. Você pode tentar de novo ou clicar em "Pular (não conta)".'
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

/** Starts capturing live audio from the user's microphone, calling onLevel(0..1, elapsedMs) continuously. */
export async function startMicRecorder(options: { onLevel?: (level: number, elapsedMs: number) => void; onAutoStop?: (audio: RecordedAudio) => void } = {}): Promise<MicRecorderHandle> {
  if (typeof navigator === 'undefined' || !navigator.mediaDevices?.getUserMedia) {
    throw Object.assign(new Error('No mediaDevices'), { name: 'SecurityError' })
  }
  const stream = await navigator.mediaDevices.getUserMedia({ audio: { channelCount: 1, echoCancellation: true, noiseSuppression: true } })
  const AudioCtx = window.AudioContext || (window as unknown as { webkitAudioContext: typeof AudioContext }).webkitAudioContext
  const ctx = new AudioCtx()
  const source = ctx.createMediaStreamSource(stream)
  const processor = ctx.createScriptProcessor(4096, 1, 1)
  const chunks: Float32Array[] = []
  const startedAt = Date.now()
  let stopped = false

  const cleanup = () => {
    processor.disconnect()
    source.disconnect()
    for (const track of stream.getTracks()) track.stop()
    void ctx.close().catch(() => undefined)
  }

  const finish = async (): Promise<RecordedAudio> => {
    if (stopped) {
      return { wav: new Blob([], { type: 'audio/wav' }), url: '', durationMs: 0 }
    }
    stopped = true
    clearTimeout(timer)
    const durationMs = Date.now() - startedAt
    const sampleRate = ctx.sampleRate || 48_000
    cleanup()

    const total = chunks.reduce((sum, c) => sum + c.length, 0)
    const merged = new Float32Array(total)
    let pos = 0
    for (const c of chunks) {
      merged.set(c, pos)
      pos += c.length
    }
    const wavBytes = encodeWav16kMono(merged, sampleRate)
    const wav = new Blob([wavBytes.buffer as ArrayBuffer], { type: 'audio/wav' })
    const url = URL.createObjectURL(wav)
    return { wav, url, durationMs }
  }

  processor.onaudioprocess = event => {
    if (stopped) return
    const input = event.inputBuffer.getChannelData(0)
    chunks.push(new Float32Array(input))
    let sumSq = 0
    for (let i = 0; i < input.length; i++) sumSq += input[i] * input[i]
    const rms = Math.sqrt(sumSq / Math.max(1, input.length))
    const level = Math.min(1, rms * 6)
    options.onLevel?.(level, Date.now() - startedAt)
  }

  source.connect(processor)
  processor.connect(ctx.destination)

  const timer = setTimeout(() => {
    if (!stopped) {
      void finish().then(audio => options.onAutoStop?.(audio))
    }
  }, MAX_RECORD_MS)

  return {
    stop: finish,
    cancel: () => {
      if (stopped) return
      stopped = true
      clearTimeout(timer)
      cleanup()
    },
  }
}
