import type { Settings, SourceMeta } from '@/types/domain'
import {
  fetchWebPageController,
  fetchYoutubeTranscriptController,
  fetchYoutubeWithGeminiController,
  isWebUrl,
  SourceError,
  youtubeId,
} from '@/controllers/sources.controller'
import { transcriptionOf } from '@/lib/ai/config'
import { docxText } from '@/lib/imports/docx'
import { pdfText } from '@/lib/imports/pdf'
import { decodeText, detectKind, extensionOf, subtitleToText } from '@/lib/generation/uploads'
import { transcribe, type TranscriptionOutcome } from '@/lib/transcription'
import type { Progress } from '@/lib/transcription/types'

export type ContentInput =
  | { kind: 'link'; url: string }
  | { kind: 'file'; file: File }
  | { kind: 'recording'; file: File }
  | { kind: 'text'; text: string }
  | { kind: 'topic'; topic: string }

export interface ResolvedInput {
  content: string
  title: string
  description: string
  origin: SourceMeta
  transcription: TranscriptionOutcome | null
}

const TITLE_CHARS = 60

export const MEDIA_DURATION_TIMEOUT_MS = 4_000

const VIDEO_EXTS = new Set(['mp4', 'webm', 'avi', 'mkv', 'mov', 'wmv', 'flv', 'mpeg', 'mpg', 'm4v', '3gp'])

export function mediaDuration(file: File): Promise<number | undefined> {
  if (typeof document === 'undefined' || typeof URL === 'undefined' || typeof URL.createObjectURL !== 'function') {
    return Promise.resolve(undefined)
  }
  return new Promise(resolve => {
    const isVideo = file.type.startsWith('video') || VIDEO_EXTS.has(extensionOf(file.name))
    const element = document.createElement(isVideo ? 'video' : 'audio')
    const url = URL.createObjectURL(file)
    let settled = false
    const finish = (value: number | undefined) => {
      if (settled) return
      settled = true
      clearTimeout(timer)
      element.onloadedmetadata = null
      element.onerror = null
      element.removeAttribute('src')
      URL.revokeObjectURL?.(url)
      resolve(value)
    }
    const timer = setTimeout(() => finish(undefined), MEDIA_DURATION_TIMEOUT_MS)
    element.preload = 'metadata'
    element.onloadedmetadata = () => finish(Number.isFinite(element.duration) ? element.duration : undefined)
    element.onerror = () => finish(undefined)
    element.src = url
    element.load?.()
  })
}

async function readUpload(file: File, settings: Settings, progress: Progress, signal?: AbortSignal, transcriptionModel?: string | null): Promise<{ text: string; transcription: TranscriptionOutcome | null }> {
  const bytes = new Uint8Array(await file.arrayBuffer())
  const kind = detectKind(file.name, bytes)
  if (kind === 'pdf') return { text: await pdfText(bytes.buffer), transcription: null }
  if (kind === 'docx') return { text: await docxText(bytes.buffer), transcription: null }
  if (kind === 'doc_legacy') throw new SourceError('Formato .doc antigo não é suportado — salve como .docx e envie de novo.')
  if (kind === 'subtitle') return { text: subtitleToText(decodeText(bytes)), transcription: null }
  if (kind === 'media') {
    const transcription = await transcribe(file, transcriptionOf(settings, transcriptionModel), progress, signal)
    return { text: transcription.text, transcription }
  }
  return { text: decodeText(bytes).trim(), transcription: null }
}

/** `transcriptionModel`: the Transcrição model picked at generation time (else the default). */
export async function resolveInput(input: ContentInput, settings: Settings, prompt: string, progress: Progress, signal?: AbortSignal, transcriptionModel?: string | null): Promise<ResolvedInput> {
  if (input.kind === 'topic') {
    const topic = input.topic.trim()
    return { content: topic, title: topic.slice(0, TITLE_CHARS), description: topic, origin: { input: 'topic', name: topic, storage: 'none' }, transcription: null }
  }

  if (input.kind === 'text') {
    const text = input.text.trim()
    const firstLine = text.split('\n')[0].replace(/^#+\s*/, '').trim()
    const body = prompt ? `${text}\n\n${prompt}` : text
    return {
      content: `# Conteúdo\n\n${body}`,
      title: firstLine.slice(0, TITLE_CHARS) || 'Texto colado',
      description: 'texto colado',
      origin: { input: 'text', name: 'texto colado', sizeBytes: new Blob([text]).size, mime: 'text/plain', storage: 'none' },
      transcription: null,
    }
  }

  if (input.kind === 'link') {
    const url = input.url.trim()
    const ytId = youtubeId(url)
    if (ytId) {
      progress('Lendo a legenda do vídeo')
      let fetched: { title: string; content: string } | null = null
      if (settings.youtube.reader !== 'gemini') {
        try {
          const { detectYoutubeExtension, fetchCaptionViaExtension } = await import('@/lib/youtube/extension-bridge')
          const ext = await detectYoutubeExtension(400)
          if (ext.installed) {
            const extRes = await fetchCaptionViaExtension(ytId, settings.transcription.language, 11000)
            if (extRes.ok && extRes.content.trim()) {
              fetched = { title: extRes.title || 'Vídeo do YouTube', content: extRes.content }
            }
          }
        } catch {
          // Fall through seamlessly to default controller
        }
      }
      if (!fetched) {
        fetched =
          settings.youtube.reader === 'gemini'
            ? await fetchYoutubeWithGeminiController(url, settings.youtube.geminiApiKey, signal)
            : await fetchYoutubeTranscriptController(url, settings.transcription.language, signal)
      }
      return {
        content: `# ${fetched.title}\n\n${fetched.content}`,
        title: fetched.title,
        description: url,
        origin: { input: 'youtube', name: fetched.title, url, storage: 'none' },
        transcription: null,
      }
    }
    if (!isWebUrl(url)) throw new SourceError('Esse endereço não parece um link de site (precisa começar com http:// ou https://).')
    progress('Lendo a página')
    const fetched = await fetchWebPageController(url, signal)
    return {
      content: `# ${fetched.title}\n\n${fetched.content}`,
      title: fetched.title,
      description: url,
      origin: { input: 'url', name: fetched.title, url, storage: 'none' },
      transcription: null,
    }
  }

  const file = input.file
  progress(input.kind === 'recording' ? 'Transcrevendo a gravação' : 'Lendo o arquivo')
  const { text, transcription } = await readUpload(file, settings, progress, signal, transcriptionModel)
  const body = prompt ? `${text}\n\n${prompt}` : text
  return {
    content: `# Conteúdo\n\n${body}`,
    title: file.name,
    description: file.name,
    origin: {
      input: input.kind === 'recording' ? 'recording' : 'file',
      name: file.name,
      sizeBytes: file.size,
      mime: file.type || 'application/octet-stream',
      durationSeconds: transcription?.durationSeconds ?? (file.type.startsWith('audio') || file.type.startsWith('video') ? await mediaDuration(file) : undefined),
      storage: 'none',
    },
    transcription,
  }
}
