// FR-087 (T212): edição manual da transcrição com troca seletiva em lote, cache no navegador e gravação única.
import type { RecordingData, RecordingSpeaker, TranscriptBlock } from '@/types/domain'
import { readsAsTranscript } from '@/lib/file-types'
import { clockTime, speakerName, transcriptText } from '@/lib/transcription/export'
import { working } from '@/lib/working'
import { useLibraryStore } from '@/stores/library'

const CACHE_PREFIX = 'estudo:transcript-edit:'
const CONTEXT_CHARS = 34
const WORD_CHAR = /[\p{L}\p{N}]/u
const TOKEN_RE = /([\p{L}\p{N}]+(?:[-'.,][\p{L}\p{N}]+)*)/gu

export interface TranscriptOccurrence {
  id: string
  blockIndex: number
  start: number
  end: number
  speaker: string
  clock: string
  before: string
  match: string
  after: string
}

export interface TranscriptEditCache {
  aiOriginal: string[]
  draft: string[] | null
  signature: string
  updatedAt: string
}

export interface SpeechToken {
  text: string
  word: boolean
}

export function transcriptionSignature(blocks: TranscriptBlock[]): string {
  return blocks.map(block => `${block.start}:${block.end}`).join('|')
}

function cacheKey(fileId: string): string {
  return `${CACHE_PREFIX}${fileId}`
}

function writeCache(fileId: string, cache: TranscriptEditCache): void {
  try {
    if (typeof localStorage !== 'undefined' && typeof localStorage.setItem === 'function') {
      localStorage.setItem(cacheKey(fileId), JSON.stringify(cache))
    }
  } catch {
    // navegador sem espaço ou modo restrito: segue em memória
  }
}

function readRawCache(fileId: string): TranscriptEditCache | null {
  try {
    if (typeof localStorage === 'undefined' || typeof localStorage.getItem !== 'function') return null
    const raw = localStorage.getItem(cacheKey(fileId))
    if (!raw) return null
    const parsed = JSON.parse(raw) as Partial<TranscriptEditCache>
    if (!Array.isArray(parsed.aiOriginal) || typeof parsed.signature !== 'string') return null
    return {
      aiOriginal: parsed.aiOriginal.map(String),
      draft: Array.isArray(parsed.draft) ? parsed.draft.map(String) : null,
      signature: parsed.signature,
      updatedAt: typeof parsed.updatedAt === 'string' ? parsed.updatedAt : new Date().toISOString(),
    }
  } catch {
    return null
  }
}

/**
 * Loads (or initializes) the browser cache for a transcription: keeps the AI's original text across edits
 * and preserves any unconfirmed draft. Resets cleanly if the note was re-transcribed with new timestamps.
 */
export function loadTranscriptEditCache(fileId: string, blocks: TranscriptBlock[]): TranscriptEditCache {
  const signature = transcriptionSignature(blocks)
  const existing = readRawCache(fileId)
  if (existing && existing.signature === signature && existing.aiOriginal.length === blocks.length) {
    if (existing.draft && existing.draft.length !== blocks.length) {
      const fixed: TranscriptEditCache = { ...existing, draft: null }
      writeCache(fileId, fixed)
      return fixed
    }
    return existing
  }
  const fresh: TranscriptEditCache = {
    aiOriginal: blocks.map(block => block.text),
    draft: null,
    signature,
    updatedAt: new Date().toISOString(),
  }
  writeCache(fileId, fresh)
  return fresh
}

export function saveTranscriptDraft(fileId: string, blocks: TranscriptBlock[], draft: string[]): TranscriptEditCache {
  const base = loadTranscriptEditCache(fileId, blocks)
  const unchanged = draft.length === blocks.length && draft.every((text, index) => text === blocks[index].text)
  const next: TranscriptEditCache = {
    ...base,
    draft: unchanged ? null : [...draft],
    updatedAt: new Date().toISOString(),
  }
  writeCache(fileId, next)
  return next
}

/** Clears the unconfirmed draft while keeping the original AI snapshot in browser cache for future restore. */
export function clearTranscriptDraft(fileId: string, blocks: TranscriptBlock[]): TranscriptEditCache {
  const base = loadTranscriptEditCache(fileId, blocks)
  const next: TranscriptEditCache = {
    ...base,
    draft: null,
    updatedAt: new Date().toISOString(),
  }
  writeCache(fileId, next)
  return next
}

export function tokenizeSpeech(text: string): SpeechToken[] {
  if (!text) return []
  const tokens: SpeechToken[] = []
  let last = 0
  TOKEN_RE.lastIndex = 0
  let match: RegExpExecArray | null
  while ((match = TOKEN_RE.exec(text)) !== null) {
    if (match.index > last) tokens.push({ text: text.slice(last, match.index), word: false })
    tokens.push({ text: match[0], word: true })
    last = match.index + match[0].length
  }
  if (last < text.length) tokens.push({ text: text.slice(last), word: false })
  return tokens
}

function snippetBefore(text: string, start: number): string {
  if (start <= CONTEXT_CHARS) return text.slice(0, start)
  const slice = text.slice(start - CONTEXT_CHARS, start)
  const trimmed = slice.replace(/^\S*\s+/, '')
  return `…${trimmed || slice}`
}

function snippetAfter(text: string, end: number): string {
  if (text.length - end <= CONTEXT_CHARS) return text.slice(end)
  const slice = text.slice(end, end + CONTEXT_CHARS)
  const trimmed = slice.replace(/\s+\S*$/, '')
  return `${trimmed || slice}…`
}

export function findTermOccurrences(blocks: TranscriptBlock[], speakers: RecordingSpeaker[], rawTerm: string): TranscriptOccurrence[] {
  const term = rawTerm.trim()
  if (!term) return []
  const escaped = term.replace(/[.*+?^${}()|[\]\\]/g, '\\$&')
  const leftBound = WORD_CHAR.test(term[0]) ? '(?<![\\p{L}\\p{N}])' : ''
  const rightBound = WORD_CHAR.test(term[term.length - 1]) ? '(?![\\p{L}\\p{N}])' : ''
  const regex = new RegExp(`${leftBound}${escaped}${rightBound}`, 'giu')
  const holder: RecordingData = { blocks, speakers, marks: [] }
  const out: TranscriptOccurrence[] = []
  for (const [blockIndex, block] of blocks.entries()) {
    regex.lastIndex = 0
    const speaker = block.speaker ? speakerName(holder, block.speaker) : ''
    const clock = clockTime(block.start)
    let match: RegExpExecArray | null
    while ((match = regex.exec(block.text)) !== null) {
      const start = match.index
      const end = start + match[0].length
      out.push({
        id: `${blockIndex}:${start}:${end}`,
        blockIndex,
        start,
        end,
        speaker,
        clock,
        before: snippetBefore(block.text, start),
        match: match[0],
        after: snippetAfter(block.text, end),
      })
      if (match[0].length === 0) regex.lastIndex++
    }
  }
  return out
}

export function replaceSelectedOccurrences(
  texts: string[],
  occurrences: TranscriptOccurrence[],
  selectedIds: ReadonlySet<string>,
  replacement: string,
): string[] {
  if (!selectedIds.size) return texts
  const byBlock = new Map<number, TranscriptOccurrence[]>()
  for (const item of occurrences) {
    if (!selectedIds.has(item.id)) continue
    const list = byBlock.get(item.blockIndex)
    if (list) list.push(item)
    else byBlock.set(item.blockIndex, [item])
  }
  if (!byBlock.size) return texts
  return texts.map((text, blockIndex) => {
    const items = byBlock.get(blockIndex)
    if (!items?.length) return text
    const sorted = [...items].sort((a, b) => b.start - a.start)
    let next = text
    for (const item of sorted) {
      next = `${next.slice(0, item.start)}${replacement}${next.slice(item.end)}`
    }
    return next
  })
}

export function changedBlockIndices(baseTexts: string[], workingTexts: string[]): number[] {
  const out: number[] = []
  const count = Math.min(baseTexts.length, workingTexts.length)
  for (let i = 0; i < count; i++) {
    if (workingTexts[i] !== baseTexts[i]) out.push(i)
  }
  return out
}

export function applyBlockTexts(recording: RecordingData, nextTexts: string[]): RecordingData {
  return {
    ...recording,
    blocks: recording.blocks.map((block, index) => (index < nextTexts.length ? { ...block, text: nextTexts[index] } : block)),
  }
}

/**
 * Persists all confirmed manual edits to `recording.blocks` and `transcript` in one save.
 * Does NOT modify already-generated child notes (Ata, Aula, etc.) and refuses in read-only live shares.
 */
export async function saveTranscriptEdits(fileId: string, nextTexts: string[]): Promise<boolean> {
  const library = useLibraryStore.getState()
  if (library.sharedView) return false
  const meta = library.files.find(file => file.id === fileId)
  const opened = await library.openFile(fileId)
  const recording = opened.sidecar.recording
  if (!meta || !recording || recording.blocks.length !== nextTexts.length) return false
  const updated = applyBlockTexts(recording, nextTexts)
  const text = transcriptText(updated).trim()
  await library.updateSidecar(fileId, sidecar => ({
    ...sidecar,
    recording: updated,
    ...(sidecar.transcript !== undefined || readsAsTranscript(meta) ? { transcript: text } : {}),
  }))
  if (readsAsTranscript(meta) && opened.content.trim() && text !== opened.content) {
    await library.saveContent(fileId, text)
  }
  clearTranscriptDraft(fileId, updated.blocks)
  return true
}

export function saveTranscriptEditsOnConfirm(fileId: string, nextTexts: string[]): Promise<boolean> {
  return working('Salvando a transcrição…', () => saveTranscriptEdits(fileId, nextTexts), { done: 'Transcrição atualizada' })
}
