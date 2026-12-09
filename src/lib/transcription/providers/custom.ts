import { postAudioController, type ServiceName, TranscriptionError } from '@/controllers/transcription.controller'
import { partName, partStart, type ProviderJob, type ProviderResult, sendParts, type SpeakerTurn, withTerms, type Word } from '@/lib/transcription/types'

const ENDPOINT = '/audio/transcriptions'
const CUSTOM: ServiceName = { the: 'O provedor personalizado', of: 'do provedor personalizado' }

type Row = Record<string, unknown>

function rows(value: unknown): Row[] {
  return Array.isArray(value) ? value.filter((row): row is Row => typeof row === 'object' && row !== null) : []
}

function timed(row: Row, text: unknown, offset: number): Word | null {
  const start = Number(row.start)
  const end = Number(row.end)
  const clean = typeof text === 'string' ? text.trim() : ''
  if (!clean || !Number.isFinite(start)) return null
  return { start: start + offset, end: (Number.isFinite(end) ? end : start) + offset, text: clean }
}

const HALLUCINATION_PHRASES = [
  'thank you for watching',
  'thanks for watching',
  'thank you very much for watching',
  'please subscribe',
  'like and subscribe',
  "don't forget to subscribe",
  'subtitles by',
  'captions by',
  'amara.org',
  'legendas pela comunidade',
  'inscreva-se no canal',
  'obrigado por assistir',
  'curta e compartilhe',
]

export function cleanWhisperHallucination(raw: string): string {
  const trimmed = raw.trim()
  if (!trimmed) return ''
  const norm = trimmed.replace(/^[ .,!?;:"'()[\]\-—…♪]+|[ .,!?;:"'()[\]\-—…♪]+$/g, '').toLowerCase()
  for (const phrase of HALLUCINATION_PHRASES) {
    if (norm === phrase || norm.includes('amara.org') || norm.startsWith('legendas pela comunidade') || norm.startsWith('subtitles by')) {
      return ''
    }
  }
  return trimmed
}

function isBadWhisperSegment(row: Row): boolean {
  const text = typeof row.text === 'string' ? row.text : ''
  if (!cleanWhisperHallucination(text)) return true
  const noSpeech = Number(row.no_speech_prob ?? 0)
  const avgLogprob = Number(row.avg_logprob ?? 0)
  const compRatio = Number(row.compression_ratio ?? 0)
  if (Number.isFinite(compRatio) && compRatio > 2.4) return true
  if (Number.isFinite(avgLogprob) && avgLogprob !== 0 && avgLogprob < -1.1) return true
  if (Number.isFinite(noSpeech) && Number.isFinite(avgLogprob) && noSpeech > 0.6 && avgLogprob < -0.8) return true
  if (Number.isFinite(noSpeech) && Number.isFinite(avgLogprob) && noSpeech > 0.88 && avgLogprob <= -0.45) return true
  return false
}

export function timedWords(body: Row, offset: number): Word[] {
  const rawSegs = rows(body.segments)
  const badSpans: Array<{ start: number; end: number }> = []
  let keptSegCount = 0
  for (const seg of rawSegs) {
    if (isBadWhisperSegment(seg)) {
      const s = Number(seg.start)
      const e = Number(seg.end)
      if (Number.isFinite(s)) {
        badSpans.push({ start: s - 0.05, end: (Number.isFinite(e) && e >= s ? e : s + 0.1) + 0.05 })
      }
    } else {
      keptSegCount++
    }
  }
  if (rawSegs.length > 0 && keptSegCount === 0) return []

  const inBadSpan = (w: Word) => {
    const relMid = (w.start + w.end) / 2 - offset
    return badSpans.some(b => relMid >= b.start && relMid <= b.end)
  }

  const words = rows(body.words)
    .map(row => timed(row, row.word ?? row.text, offset))
    .filter((w): w is Word => w !== null && !inBadSpan(w))

  const found = words.length
    ? words
    : rawSegs
        .filter(seg => !isBadWhisperSegment(seg))
        .map(row => timed(row, row.text, offset))
        .filter((w): w is Word => w !== null)

  if (found.length) return found
  const text = typeof body.text === 'string' ? cleanWhisperHallucination(body.text) : ''
  return text ? [{ start: offset, end: offset, text }] : []
}

export function turnsOf(value: unknown, offset = 0): SpeakerTurn[] {
  return rows(value)
    .filter(row => row.speaker !== undefined && row.speaker !== null && row.speaker !== '' && Number.isFinite(Number(row.start)))
    .map(row => ({ start: Number(row.start) + offset, end: (Number.isFinite(Number(row.end)) ? Number(row.end) : Number(row.start)) + offset, speaker: String(row.speaker) }))
}

function extraOptions(extra: string): [string, string][] {
  if (!extra.trim()) return []
  let parsed: unknown
  try {
    parsed = JSON.parse(extra)
  } catch {
    parsed = null
  }
  if (typeof parsed !== 'object' || parsed === null || Array.isArray(parsed)) throw new TranscriptionError('As opções extras do provedor personalizado não são um JSON válido.')
  const plain = (value: unknown) => (typeof value === 'object' && value !== null ? JSON.stringify(value) : String(value))
  return Object.entries(parsed).flatMap(([key, value]): [string, string][] => (Array.isArray(value) ? value.map(item => [`${key}[]`, plain(item)]) : [[key, value === null ? '' : plain(value)]]))
}

function endpointOf(baseUrl: string): string {
  const base = baseUrl.trim().replace(/\/+$/, '')
  return base.endsWith(ENDPOINT) ? base : `${base}${ENDPOINT}`
}

export async function transcribeWithCustom(job: ProviderJob): Promise<ProviderResult> {
  if (!job.credential.baseUrl.trim()) throw new TranscriptionError('Falta o endereço do provedor personalizado nas Configurações.')
  if (!job.credential.model.trim()) throw new TranscriptionError('Falta o modelo do provedor personalizado nas Configurações.')
  const extra = extraOptions(job.credential.extra)
  const replaced = new Set(extra.map(([key]) => key.replace(/\[\]$/, '')))
  const heard = await sendParts(job, 'Transcrevendo pelo provedor personalizado', async (part, index, signal) => {
    const form = new FormData()
    form.append('file', part, partName(part))
    form.append('model', job.credential.model.trim())
    if (job.language && !replaced.has('language')) form.append('language', job.language)
    if (!replaced.has('response_format')) form.append('response_format', 'verbose_json')
    for (const [key, value] of extra) if (value !== '') form.append(key, value)
    if (!replaced.has('prompt')) withTerms(form, job)
    const body = await postAudioController(endpointOf(job.credential.baseUrl), job.credential.apiKey, form, CUSTOM, signal ?? job.signal)
    const offset = partStart(job, index)
    const found = [body.speaker_segments, body.segments, body.words].map(list => turnsOf(list, offset)).find(list => list.length)
    return { words: timedWords(body, offset), turns: found ?? [] }
  })
  return { words: heard.flatMap(part => part.words), turns: heard.flatMap(part => part.turns) }
}
