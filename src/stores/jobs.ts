import { create } from 'zustand'

import type { MarkedScreens } from '@/lib/recording/screen-marks'
import type { VolumePart } from '@/lib/recording/volume'
import { type AccountRoute, OFFLINE_APP_ON_MESSAGE, ROUTED_CALLS, routeOf } from '@/lib/generation/account-routing'
import { inBackground } from '@/lib/generation/background'
import { runOnAccount, waitForJobCreated } from '@/stores/account-jobs'
import { extensionOf } from '@/lib/generation/uploads'
import { uploadMedia } from '@/lib/storage/uploads'
import type { AiSettings, AiStep, AiUse, Artifact, AtaModelId, AtaPart, AtaStepModels, CourseAnalysis, FileMeta, FileType, FolderMeta, GenerationChoice, GenerationMeta, MediaAnalysis, MeetingDocument, Place, RecordingData, RecordingMark, SourceMeta, SourceStorage, StageTime, StoredQuestion, TranscriptionChoice } from '@/types/domain'
import { Cancelled } from '@/controllers/ai.controller'
import type { LitterboxTime } from '@/lib/storage/source-storage'
import { youtubeId, youtubeTitle } from '@/controllers/sources.controller'
import { artifactsOf, newCardsArtifact, newMapArtifact } from '@/lib/artifacts'
import { blocking } from '@/lib/blocking'
import { storedFromRaw } from '@/lib/exam'
import { aiConfigOf, modelByUid, providerById, targetFor, targetOf, transcriptionOf, uidFor } from '@/lib/ai/config'
import { modelOf } from '@/lib/ai/providers'
import { generateCards } from '@/lib/generation/cards'
import { analyzeCourse } from '@/lib/generation/course'
import { ATA_MODELS, buildAta, chosenParts, readVideoScreen } from '@/lib/generation/ata'
import { ataDocument, ataPrompt, type MediaParts, mediaParts, withTranscript } from '@/lib/generation/from-media'
import { type AtaModels, appAi } from '@/lib/generation/ata-ai'
import type { FrameSource } from '@/lib/generation/ata-types'
import { renderPrint } from '@/lib/generation/prints'
import { openVideoFrames, signatureDifference } from '@/lib/generation/video-source'
import { courseLessonInput, courseOf, explanationName, selectionInput, selectionTitle } from '@/lib/generation/course-lesson'
import { type ContentInput, mediaDuration, resolveInput, type ResolvedInput } from '@/lib/generation/inputs'
import { withInstruction } from '@/lib/generation/instruction'
import { buildMinutes, minutesFileName } from '@/lib/generation/minutes'
import { generateMap } from '@/lib/generation/mindmap'
import { generateContent, type GenerationEvent } from '@/lib/generation/pipeline'
import { PROMPTS } from '@/lib/generation/prompts.data'
import { generateQuestions, generateReadingExam, type WrongQuestion } from '@/lib/generation/questions'
import type { WebOutcome } from '@/lib/generation/web-questions'
import { lookAtScreen, REAL_TOOLS, ScreenUnread, visionSettingsOf } from '@/lib/generation/frames'
import { markedFrameSource, type MarkedScreensSource, markedTools } from '@/lib/generation/marked-screens'
import { checkScreen } from '@/lib/generation/screen-check'
import { polishTranscript } from '@/lib/generation/polish'
import { redoTranscript } from '@/lib/generation/reviewer'
import { GenerationSession } from '@/lib/generation/session'
import { suggestTags } from '@/lib/generation/tags'
import { newId, nowIso } from '@/lib/ids'
import { sourceKey } from '@/lib/entry-migration'
import { isSourceNote, isYoutube, mediaOf, type NoteMedia, readsAsTranscript, recordingName, sourceTypeOf } from '@/lib/file-types'
import { entryOfSource, entryOriginOf, keptInNote, linkIn, noteSourceOf } from '@/lib/note-source'
import { cannotWatch, youtubeParts } from '@/lib/generation/youtube-video'
import { rememberAppMedia } from '@/lib/storage/media-ref'
import { downloadStoredSource, sourceExpired, storeSource } from '@/lib/storage/source-storage'
import { convertVideo, NotConvertible } from '@/lib/recording/convert-video'
import { keepLocalMedia, linkLocalMedia, listLocalMedia, readLocalMedia } from '@/lib/recording/media-library'
import { transcribe } from '@/lib/transcription'
import { StageClock } from '@/lib/transcription/types'
import { transcriptText } from '@/lib/transcription/export'
import { recorderName, useAccountStore } from '@/stores/account'
import { liveFolders, useLibraryStore } from '@/stores/library'
import { mediaOfModel, searchesWeb, useModelsStore } from '@/stores/models'
import { askOf } from '@/stores/retry'
import { type Overlay, useUiStore } from '@/stores/ui'

export type Agent = 'lesson' | 'explanation' | 'meeting' | 'reading'

export type SecondTabAgent = 'meeting' | 'lesson'

/** What a note made from another can be. */
export type NoteAgent = SecondTabAgent | 'explanation'

/** Where a note made from another goes: 'home', the folder named after the source (made if missing; the source moves in), or the folder picked. */
export type Placement = 'home' | { folderId: string | null }

/** A new note, placed; or `replace`: the note made before from the same source gets the new text. */
export type Target = Placement | { replace: string }

/** Transcribing a video (T187): `read` false is "Só a transcrição", the screen not read; `model`, the Vídeo step picked (absent: the Leitura de tela). */
export interface ScreenChoice {
  read: boolean
  model?: string
}

export type JobStatus = 'running' | 'done' | 'error' | 'cancelled'

/** What stays of the source (FR-023): nothing ("Sem rastro"), its name, link and origin ("Só o registro"), or also the file, in `storage` ("Registro e arquivo"). */
export type KeepLevel = 'sem-rastro' | 'registro' | 'arquivo'

/** Text, topic and link start at "Só o registro"; a file and media (including Ata), at "Registro e arquivo". */
export function defaultKeep(kind: ContentInput['kind'], _agent?: Agent): KeepLevel {
  return kind === 'file' || kind === 'recording' ? 'arquivo' : 'registro'
}

export interface Job {
  id: string
  kind: 'generation' | 'questions' | 'course' | 'transcription' | 'sync' | 'artifact'
  title: string
  fileId: string | null
  /** The note a map or a deck is made from: kept out of `fileId`, so the note itself does not read as being written (its banner, its buttons). */
  noteId?: string
  status: JobStatus
  message: string
  fraction: number | null
  error: string | null
  startedAt: number
  /** Spec 009 (Constituição IV): wait metadata preserved from server AccountJob for WaitStatus in reader. */
  etaAt?: string | null
  etaBasis?: 'parts' | 'history' | null
  lastProgress?: string | null
  lastProgressAt?: string | null
  stalledSince?: string | null
  /** The window that asked for it, as it was filled in: a failure offers "Tentar de novo" with it. */
  retry?: Overlay
  /** What "Abrir" opens once it came out: the map or the deck made. */
  open?: Overlay
}

/** A map or a deck of a note: who makes it and what to focus on; `again`: the one made before ("Gerar de novo"), `replace`: the new one takes its place. */
export interface ArtifactRequest {
  fileId: string
  artifact: 'mapa' | 'cartoes'
  model?: string | null
  instruction?: string
  again?: string
  replace?: boolean
}

export interface NewContentRequest {
  agent: Agent
  input: ContentInput
  name: string
  description: string
  folderId: string | null
  prompt: string
  /** Absent: the level the input starts at (`defaultKeep`). */
  keep?: KeepLevel
  /** Where the file goes with "Registro e arquivo". */
  storage: SourceStorage
  litterboxTime: LitterboxTime
  marks?: RecordingMark[]
  ataParts?: AtaPart[]
  /** "Modelo da ata": the Ata in that model instead of the parts. */
  ataModel?: AtaModelId
  /** Models picked in the dialog (the default comes preselected there). */
  models?: GenerationModels
  /** Of a video, what the AI analyzes (FR-046); absent: the media when the model hears it, else the transcription. An audio always goes by its transcription. */
  analyze?: MediaAnalysis
  /** "Converter para o formato otimizado" (T184): a video sent becomes the optimized recording's format before it is kept or read. */
  optimize?: boolean
  /** When false with `agent === 'reading'` and media input, saves the media without transcribing or generating anything. */
  transcribe?: boolean
}

/** What the generation dialog picked: who writes, who transcribes; `everyStep`: the video model writes the document (Aula and Explicação); `steps`: what was picked in "Modelos por passo" for the Ata of a video. */
export interface GenerationModels {
  write?: string | null
  transcription?: string | null
  everyStep?: boolean
  steps?: Omit<AtaModels, 'model'>
}

export interface SaveRecordingRequest {
  file: File
  storedName: string | null
  durationSeconds: number
  folderId: string | null
  storage: SourceStorage
  /** Where the person wants the note and its media (App or Google Drive): the note's own place, whatever the folder (a folder has no place, spec 005). */
  place?: Place
  litterboxTime: LitterboxTime
  marks: RecordingMark[]
  transcribe: boolean
  /** The Transcrição model picked when saving (else the default). */
  transcriptionModel?: string | null
  /** A note to write from the recording right after saving it (Ata, Aula, Explicação). It transcribes first when it needs the text, so `transcribe` stays off. */
  write?: RecordingWrite
  /** Several notes to write at once (spec 007, "Gerar" with many marked): after the transcription, when it is marked, so it is made once. */
  writes?: RecordingWrite[]
  /** The name the person typed for the note (else the recording's file name). */
  name?: string
  /** T201/T203: the screens marked while recording (the index goes in the note, the photos apart). */
  screens?: MarkedScreens
  /** T202/T203: the volume of each channel every 50 ms (apart from the note). */
  volume?: VolumePart
}

/** The note a recording starts as soon as it is saved: the entrada's child, in the entrada's folder, as "Gerar desta entrada" makes it. */
export interface RecordingWrite {
  agent: NoteAgent
  /** Who writes (the video model when it also writes); null: the default. */
  model: string | null
  instruction?: string
  /** Of a video, what the AI analyzes (FR-046); absent: as the model allows. */
  analyze?: MediaAnalysis
  /** Ata: the parts that go into the document. */
  parts?: AtaPart[]
  /** Ata: the "Modelo da ata", in place of the parts. */
  ataModel?: AtaModelId
}

export interface CourseProposal {
  analysis: CourseAnalysis
  request: NewContentRequest
  resolved: ResolvedInput
}

export interface LiveStreamMeta {
  kind?: string
  phase?: string
  doneParts?: number
  totalParts?: number
}

export interface LiveTranscriptSnapshot {
  phase: string
  doneParts: number
  totalParts: number
  speakers: Record<string, { id: string; name: string }>
  blocks: { speaker: string; start: number; end: number; text: string }[]
}

export interface StreamEndedInfo {
  status: 'failed' | 'cancelled'
  reason?: string
  partial?: string
}

interface JobsState {
  jobs: Job[]
  live: Record<string, string>
  liveMeta: Record<string, LiveStreamMeta>
  /** Spec 009 (FR-012) & Spec 010 (US1): monotonic sequence per fileId for idempotent progressive streaming. */
  liveSeq: Record<string, { jobId: string; seq: number }>
  liveTranscript: Record<string, LiveTranscriptSnapshot>
  liveTranscriptSeq: Record<string, { jobId: string; seq: number }>
  streamEnded: Record<string, StreamEndedInfo>
  proposals: CourseProposal[]
  /** `retry`: the window as it was filled in, kept on the job for "Tentar de novo". */
  startNewContent(request: NewContentRequest, onJob?: (jobId: string) => void, retry?: Overlay): Promise<string | null>
  saveRecording(request: SaveRecordingRequest): Promise<string>
  /** `instruction`: what the person asks of the revision (names, words), as in "Refazer a transcrição". `screen`: of a video, whether its
   * screen is read and by which model of the Vídeo step (T187); absent, it is read by the Leitura de tela, as before. */
  transcribeNote(fileId: string, source?: File, transcriptionModel?: string | null, instruction?: string, screen?: ScreenChoice): Promise<void>
  acceptCourse(proposal: CourseProposal, folderId: string | null): Promise<string>
  declineCourse(proposal: CourseProposal): Promise<string>
  /** `instruction` absent: the one the note kept. */
  generatePending(fileId: string, model?: string | null, instruction?: string): Promise<void>
  generateSecondTab(fileId: string, agent: SecondTabAgent, model?: string | null, instruction?: string): Promise<void>
  redoTranscript(fileId: string, instruction: string, model?: string | null): Promise<void>
  /** `analyze`: of a video entrada, what the AI analyzes (FR-046); an audio entrada always goes by its transcription, made first when missing. */
  /** `steps`: the models of the Vídeo and the Contexto when the note of a video goes step by step (`analyze` "quadros", T177). */
  generateFromNote(fileId: string, agent: NoteAgent, model?: string | null, place?: Target, instruction?: string, analyze?: MediaAnalysis, steps?: AtaStepModels): Promise<string | null>
  /** `file`: the media in hand (Novo conteúdo), heard straight even when the entrada does not keep it. `analyze`: as in `generateFromNote`. */
  generateAta(fileId: string, parts: AtaPart[], model?: AtaModelId, ai?: AtaModels, place?: Target, instruction?: string, file?: File, analyze?: MediaAnalysis): Promise<string | undefined>
  suggestTags(fileId: string): Promise<void>
  /** Every lesson still to write in the course folder, all with the same model (and instruction, when given). */
  generateRemaining(folderId: string, model?: string | null, instruction?: string): Promise<void>
  regenerate(fileId: string): Promise<void>
  /** `place`: Gerar de novo of an explanation, over it (`replace`) or in a folder; absent, where the mode puts it. */
  explainSelection(fileId: string, excerpt: string, prompt: string, mode: 'concept' | 'context', model?: string | null, place?: Target): Promise<string>
  /**
   * "Gerar a partir disto": a link or a passage selected in a note. The new note is the note's child and keeps what was selected as its source;
   * a YouTube link becomes an entrada inside the note, and the new note is born of it (`analyze` as in `generateFromNote`).
   */
  generateFromSelection(fileId: string, excerpt: string, agent: NoteAgent, model?: string | null, place?: { folderId: string | null }, instruction?: string, analyze?: MediaAnalysis): Promise<string | null>
  /** "Virar entrada": the source the note keeps becomes an entrada, as Novo conteúdo made it before, and the note its child. Again, nothing new: the id of that entrada. */
  turnIntoEntry(fileId: string): Promise<string | null>
  explainGaps(target: { fileId: string | null; folderId: string | null }, notes: { title: string; excerpt: string }[], model?: string | null): Promise<string[]>
  createQuestions(fileId: string, wrong?: WrongQuestion[], model?: string | null, instruction?: string): Promise<{ count: number; web: WebOutcome }>
  readingExam(content: string, title: string): Promise<StoredQuestion[]>
  /** A map or a deck made under a job of its own (Gerações): the one saved; a failure or a cancel throws, after its job says so. */
  generateArtifact(request: ArtifactRequest): Promise<Artifact>
  cancel(jobId: string): void
  dismiss(jobId: string): void
  /** Spec 009 (FR-012) & Spec 010 (US1): idempotent progressive markdown & transcript stream updates. */
  setLiveStream(fileId: string, jobId: string, seq: number, markdown: string, meta?: LiveStreamMeta): void
  endLiveStream(fileId: string, jobId?: string, status?: 'done' | 'failed' | 'cancelled', reason?: string): void
  setLiveTranscript(fileId: string, jobId: string, seq: number, snap: LiveTranscriptSnapshot): void
  endLiveTranscript(fileId: string, jobId?: string, status?: 'done' | 'failed' | 'cancelled', reason?: string): void
  clearStreamEnded(fileId: string): void
  /** fileId: the note the task is about (a failure shows on it). */
  trackTask(title: string, fileId?: string | null): TrackedTask
}

export interface TrackedTask {
  /** `bytes`: how much of a file went (a window that holds the app shows it, with the time left). */
  update(message: string, fraction: number | null, bytes?: { done: number; total: number }): void
  done(message: string): void
  fail(error: string): void
  /** The line leaves the panel without a trace: whoever started it says the end another way (a toast). */
  drop?(): void
}

const controllers = new Map<string, AbortController>()

const AGENT_PROMPTS: Record<Exclude<Agent, 'reading' | 'meeting'>, string> = {
  lesson: PROMPTS.LESSON_PROMPT,
  explanation: PROMPTS.EXPLANATION_PROMPT,
}

const GAP_INSTRUCTION = 'Explique o que faltou aprender em cada tema, usando as questões erradas como exemplo do equívoco, sem repetir a prova.'

const FILE_TYPE: Record<Agent, FileType> = { lesson: 'class', explanation: 'explanation', meeting: 'meeting', reading: 'reading' }

const AGENT_LABEL: Record<Agent, string> = { lesson: 'Aula', explanation: 'Explicação', meeting: 'Ata', reading: 'Leitura' }

/** A map's or a deck's job: the start of its title (Gerações reads "O que" from it), what it says while it is made, and why it failed. */
const ARTIFACT_WORDS: Record<ArtifactRequest['artifact'], { label: string; busy: string; empty: string; failed: string }> = {
  mapa: { label: 'Mapa', busy: 'Desenhando o mapa da nota', empty: 'A IA não devolveu um mapa. Tente de novo.', failed: 'O mapa não saiu.' },
  cartoes: { label: 'Cartões', busy: 'Fazendo os cartões da nota', empty: 'A IA não devolveu nenhum cartão. Tente de novo.', failed: 'Os cartões não saíram.' },
}

const CONTENT_HEADER = '# Conteúdo\n\n'
const polishSessions = new WeakMap<object, GenerationSession>()

function library() {
  return useLibraryStore.getState()
}

const AGENT_USE: Record<Agent, AiUse> = { lesson: 'aula', explanation: 'explicacao', meeting: 'ata', reading: 'estudo' }

/** A session with the model of that use: the one picked at generation time, else the default of Padrões por uso. */
function sessionFor(use: AiUse | AiStep, signal?: AbortSignal, pick?: string | null): GenerationSession {
  return new GenerationSession(targetFor(library().index.settings, use, pick), signal)
}

/** The Questões da web model: its own default, else Estudo's when the app knows it searches the web; none → the Prova goes without. */
function webTarget(): AiSettings | null {
  const config = aiConfigOf(library().index.settings)
  const { live, probes } = useModelsStore.getState()
  return targetOf(config, uidFor(config, 'web', uid => searchesWeb(config, live, probes, uid)))
}

function generationMeta(session: GenerationSession, resolved: ResolvedInput | null, stages: StageTime[] = []): GenerationMeta {
  const usage = session.usage()
  return {
    ...(stages.length ? { stages } : {}),
    provider: usage.provider,
    model: usage.model,
    startedAt: usage.startedAt,
    durationMs: usage.durationMs,
    inputTokens: usage.inputTokens,
    outputTokens: usage.outputTokens,
    estimatedTokens: usage.estimated,
    transcriptionEngine: resolved?.transcription?.engine,
    language: resolved?.transcription?.language || undefined,
  }
}

function destinationName(folderId: string | null): string {
  const folder = library().folders.find(item => item.id === folderId)
  return folder ? `pasta "${folder.name}"` : 'Biblioteca (raiz)'
}

/** What the person reads of a failure; without internet, that generating needs it (história 6, US6/AC4). */
export const OFFLINE_GENERATION = 'Gerar precisa de internet. Quando a conexão voltar, use “Tentar de novo” em Gerações.'

function failureText(error: unknown): string {
  if (typeof navigator !== 'undefined' && navigator.onLine === false) return OFFLINE_GENERATION
  return error instanceof Error ? error.message : String(error)
}

/** When the meeting started: from the recording's name ("Reunião 28-10-2026, 18-15-41"), else creation minus length. */
export function meetingStart(meta: FileMeta): Date {
  const found = /(\d{2})-(\d{2})-(\d{4}),?\s+(\d{2})-(\d{2})/.exec(meta.origin?.name ?? meta.name)
  if (found) return new Date(Number(found[3]), Number(found[2]) - 1, Number(found[1]), Number(found[4]), Number(found[5]))
  return new Date(new Date(meta.created.at).getTime() - (meta.origin?.durationSeconds ?? 0) * 1000)
}

/** The lessons still to write in a course folder and in the folders inside it. */
export function remainingIn(folderId: string, folders: FolderMeta[], files: FileMeta[]): FileMeta[] {
  const ids = new Set<string>([folderId])
  let grew = true
  while (grew) {
    grew = false
    for (const folder of folders) if (folder.parentId && ids.has(folder.parentId) && !ids.has(folder.id)) (ids.add(folder.id), (grew = true))
  }
  return files.filter(file => file.folderId && ids.has(file.folderId) && file.status === 'pending' && !file.deletedAt)
}

/** The folder named after a note: the one it is in, one beside it with that name, or (id null) the one to make beside it. */
export function homeFolderOf(source: FileMeta, folders: FolderMeta[]): Pick<FolderMeta, 'name' | 'parentId'> & { id: string | null } {
  const live = liveFolders(folders)
  const own = live.find(folder => folder.id === source.folderId)
  if (own?.name === source.name) return own
  return live.find(folder => folder.parentId === source.folderId && folder.name === source.name) ?? { id: null, name: source.name, parentId: source.folderId }
}

/** The "Instrução extra para a IA" a note keeps for the next time; none when it was empty. */
const instructionOf = (instruction?: string): Pick<GenerationChoice, 'instruction'> => (instruction?.trim() ? { instruction: instruction.trim() } : {})

/** What a note made from another keeps of its generation: the model picked, else the default of that moment. */
function choiceOf(use: AiUse, model: string | null | undefined, rest: Omit<GenerationChoice, 'model' | 'at'> = {}): GenerationChoice {
  const uid = model || uidFor(aiConfigOf(library().index.settings), use)
  return { ...rest, ...(uid ? { model: uid } : {}), at: nowIso() }
}

/** What the Ata of a video kept of "Modelos por passo": the model each step used, the picked one or the default it had. The Escrita is the `model` of the note. */
function stepsOf(chosen: AtaModels | undefined): AtaStepModels {
  const config = aiConfigOf(library().index.settings)
  const own = config.models.some(model => model.uid === config.steps.contexto) ? config.steps.contexto : undefined
  const video = chosen?.video || uidFor(config, 'tela')
  const context = chosen?.context || own || chosen?.model || uidFor(config, 'ata')
  return { ...(video ? { video } : {}), ...(context ? { context } : {}) }
}

/** The screen of the transcription made before a note, from what the window chose (T188); absent, as before. */
const screenFor = (asked: MediaAnalysis | undefined, video: string | null | undefined): ScreenChoice | undefined =>
  asked === 'transcricao' ? { read: false } : asked === 'quadros' ? { read: true, ...(video ? { model: video } : {}) } : undefined

/** The screen the person chose to read could not be read (T188): the work stops before writing, saying why and what to do. */
const unread = (why: unknown) => {
  const message = why instanceof Error ? why.message : String(why)
  return new ScreenUnread(`${why instanceof ScreenUnread ? message : `A tela não foi lida: ${message}`} Nada foi escrito. ${WITHOUT_SCREEN}`)
}

/** T203 (research R30): the screens the recording marked, when the note has them (the photos apart from the note, in the App); else null. */
function markedSourceFor(fileId: string, recording: RecordingData | undefined): MarkedScreensSource | null {
  const index = recording?.screenIndex
  const repo = library().repo as { aside?: (id: string, part: string) => Promise<string | undefined> } | null
  if (index?.madeBy !== 'gravacao' || !index.screens.length || !repo?.aside) return null
  const aside = repo.aside.bind(repo)
  return {
    index,
    image: async n => {
      const raw = await aside(fileId, `telas/${String(n).padStart(3, '0')}`)
      if (!raw) return null
      try {
        return (JSON.parse(raw) as { image?: string }).image ?? null
      } catch {
        return null
      }
    },
  }
}

/**
 * The video of a note, open for reading its screen, after the check of T188 (it opens, jumps, shows a picture, the vision model answers):
 * what keeps the screen the person chose from being read fails here, before anything is written. With the screens the recording marked
 * (T203), their photos instead of the video.
 */
async function openChosenScreen(video: Blob | null | undefined, chosen: AtaModels | undefined, signal: AbortSignal, marked: MarkedScreensSource | null = null): Promise<FrameSource> {
  if (!video && !marked) throw unread(NO_MEDIA_TO_READ)
  const frames = marked ? markedFrameSource(marked) : await openVideoFrames(video!).catch(error => Promise.reject(unread(`O vídeo não deixa ler os quadros: ${error instanceof Error ? error.message : String(error)}`)))
  try {
    const problem = await checkScreen(frames, visionSettingsOf(library().index.settings, chosen?.video), { signal })
    if (problem) throw unread(problem)
    return frames
  } catch (error) {
    frames.close?.()
    throw error
  }
}

/**
 * T177: an Aula or an Explicação of a video, step by step: the screen read by the frames of the video, the way the Ata reads it (the
 * Vídeo model looks, the Contexto model finds where the speech points at the screen), as text the writer gets with the transcription.
 * T188 ("se marcar pra ver a tela é pra ver a tela"): a video that does not open, or a screen that cannot be read, fails the note with
 * the reason before it is written (it used to come out from the transcription alone, without a word).
 */
function lookAtVideo(video: () => Promise<Blob | null>, recording: RecordingData | undefined, chosen: AtaModels, startedAt: Date, marked: MarkedScreensSource | null = null) {
  return async (progress: (message: string) => void, signal: AbortSignal): Promise<string> => {
    if (!recording?.blocks.length) return ''
    // T203: with the screens the recording marked, the video is not even fetched
    if (!marked) progress('Abrindo o vídeo da gravação')
    const blob = marked ? null : await video().catch(error => (signal.aborted ? Promise.reject(error) : Promise.reject(unread(error))))
    progress('Conferindo se dá para ler a tela do vídeo')
    const frames = await openChosenScreen(blob, chosen, signal, marked)
    try {
      const ai = appAi(library().index.settings, signal, undefined, chosen)
      // T193: the vision or the Contexto AI going down in the middle is the screen not read, before anything is written
      const screen = await readVideoScreen(recording, { ai, frames, difference: signatureDifference }, progress, startedAt, { strict: true })
      return screen ? `Leitura da tela (o que aparecia na tela do vídeo, lido pelos quadros):\n${screen}` : ''
    } catch (error) {
      if (error instanceof Cancelled || signal.aborted) throw error
      throw unread(error)
    } finally {
      frames.close?.()
    }
  }
}

/** The use's model hears audio: the provider's list says so, or "Testar" saw it (unknown is not enough). */
/** The provider of the use's model when that model hears audio; null when it does not. */
async function hearsAudio(use: AiUse, pick?: string | null): Promise<string | null> {
  const config = aiConfigOf(library().index.settings)
  const model = modelByUid(config, (pick && modelByUid(config, pick) ? pick : undefined) ?? uidFor(config, use))
  const provider = providerById(config, model?.pid)
  if (!model || !provider) return null
  if (useModelsStore.getState().live[provider.id]?.state !== 'ok') await useModelsStore.getState().read(provider, false)
  const { live, probes } = useModelsStore.getState()
  return mediaOfModel(config, live, probes, model.uid)?.audio === true ? provider.type : null
}

const NOT_HEARD = 'O modelo escolhido não ouve a mídia: escolha um que ouça áudio, ou "Só a transcrição".'
/** What to do when the screen chosen cannot be read (T188). */
const WITHOUT_SCREEN = 'Para seguir sem a tela, faça de novo com "Só a transcrição".'
const NO_MEDIA_TO_READ = 'o vídeo desta nota não está mais guardado.'
const NO_MEDIA = 'A mídia desta nota não está mais guardada: use "Só a transcrição".'
const MEDIA_WONT_GO = 'Não deu para mandar a mídia ao modelo (longa demais ou sem áudio): use "Só a transcrição".'
const NOTHING_TO_READ = 'Esta nota não tem texto nem arquivo para a IA ler.'
const NO_TRANSCRIPT = 'Esta nota não tem transcrição, e a mídia não pôde ser transcrita.'

/** The media for ONE call to the use's model, when it hears audio and the light audio fits; null keeps the transcription path. `required` (the person chose the media): it fails saying why instead. */
async function directMedia(use: AiUse, pick: string | null | undefined, open: () => Promise<File>, required = false): Promise<MediaParts | null> {
  const refuse = (reason: string) => {
    if (required) throw new Error(reason)
    return null
  }
  const provider = await hearsAudio(use, pick)
  if (!provider) return refuse(NOT_HEARD)
  const file = await open().catch(() => null)
  if (!file) return refuse(NO_MEDIA)
  return (await mediaParts(file, provider)) ?? refuse(MEDIA_WONT_GO)
}

/** A YouTube link as video for ONE call to the use's model, only when the person chose it ("Só o vídeo", "Transcrição + vídeo"); a model that cannot watch it fails saying why. */
async function youtubeMedia(use: AiUse, pick: string | null | undefined, asked: MediaAnalysis | undefined, url: string): Promise<MediaParts | null> {
  if (asked !== 'video' && asked !== 'ambos') return null
  const config = aiConfigOf(library().index.settings)
  const uid = (pick && modelByUid(config, pick) ? pick : undefined) ?? uidFor(config, use)
  const provider = providerById(config, modelByUid(config, uid)?.pid)
  if (provider && useModelsStore.getState().live[provider.id]?.state !== 'ok') await useModelsStore.getState().read(provider, false)
  const { live, probes } = useModelsStore.getState()
  const reason = cannotWatch(config, uid, uid ? mediaOfModel(config, live, probes, uid) : null)
  if (reason) throw new Error(reason)
  return youtubeParts(url)
}

/** The YouTube link of a request, when it is one. */
const youtubeLink = (input: ContentInput): string | null => (input.kind === 'link' && youtubeId(input.url) ? input.url.trim() : null)

/** A YouTube link the writer watches ("Só o vídeo"): only its title is read, never the legenda. */
async function watchedInput(url: string, progress: (message: string) => void, signal: AbortSignal): Promise<ResolvedInput> {
  progress('Lendo o título do vídeo')
  const title = await youtubeTitle(url, signal)
  return { content: '', title, description: url, origin: { input: 'youtube', name: title, url, storage: 'none' }, transcription: null }
}

/** What the AI analyzes of a media (FR-046): of a video, what the person chose (absent: the media when the model hears it, else the transcription); of an audio, always the transcription. */
const analysisOf = (media: NoteMedia, analyze?: MediaAnalysis): MediaAnalysis | undefined => (media === 'audio' ? 'transcricao' : media === 'video' ? analyze : undefined)

/** What a note keeps of that choice for "Gerar de novo": only a video has one. */
const analyzedOf = (media: NoteMedia, analyze?: MediaAnalysis): Pick<GenerationChoice, 'analyze'> => (media === 'video' && analyze ? { analyze } : {})

const VIDEO_EXT_MIME: Record<string, string> = {
  mp4: 'video/mp4',
  webm: 'video/webm',
  avi: 'video/x-msvideo',
  mkv: 'video/x-matroska',
  mov: 'video/quicktime',
  wmv: 'video/x-ms-wmv',
  flv: 'video/x-flv',
  mpeg: 'video/mpeg',
  mpg: 'video/mpeg',
  m4v: 'video/mp4',
  '3gp': 'video/3gpp',
}

const AUDIO_EXT_MIME: Record<string, string> = {
  mp3: 'audio/mpeg',
  wav: 'audio/wav',
  ogg: 'audio/ogg',
  oga: 'audio/ogg',
  m4a: 'audio/mp4',
  aac: 'audio/aac',
  flac: 'audio/flac',
  opus: 'audio/opus',
  wma: 'audio/x-ms-wma',
  aiff: 'audio/aiff',
}

const mediaOfFile = (file: File): NoteMedia => {
  if (file.type.startsWith('video/')) return 'video'
  if (file.type.startsWith('audio/')) return 'audio'
  const ext = extensionOf(file.name)
  if (ext in VIDEO_EXT_MIME) return 'video'
  if (ext in AUDIO_EXT_MIME) return 'audio'
  return 'text'
}

const uploadMimeOf = (file: File): string => {
  const raw = file.type.split(';')[0].trim().toLowerCase()
  const ext = extensionOf(file.name)
  if (raw && (/^(video|audio|image)\//.test(raw) || raw === 'application/pdf' || raw === 'application/vnd.openxmlformats-officedocument.wordprocessingml.document')) return raw
  if (ext in VIDEO_EXT_MIME) return VIDEO_EXT_MIME[ext]
  if (ext in AUDIO_EXT_MIME) return AUDIO_EXT_MIME[ext]
  if (ext === 'pdf') return 'application/pdf'
  if (ext === 'docx') return 'application/vnd.openxmlformats-officedocument.wordprocessingml.document'
  return 'text/plain'
}

/** The media of an entrada for the call, by what the AI analyzes; a choice that cannot be met fails saying why. `inHand`: without a choice, the media is only tried when it is there. */
const entryMedia = (use: AiUse, pick: string | null | undefined, asked: MediaAnalysis | undefined, inHand: boolean, open: () => Promise<File>): Promise<MediaParts | null> =>
  asked === 'transcricao' || asked === 'quadros' || (!asked && !inHand) ? Promise.resolve(null) : directMedia(use, pick, open, Boolean(asked))

/** "Transcrição + vídeo": the one call with the media and the material already read; without the media chosen, nothing. */
const withMaterial = (both: MediaParts | null, material: string): MediaParts | undefined => (both ? withTranscript(both, material.replace(CONTENT_HEADER, '')) : undefined)

/** The note has its media at hand (kept here or stored). */
const keptMedia = (meta: FileMeta) => mediaOf(meta) !== 'text' && (library().localMedia.some(item => item.fileIds.includes(meta.id)) || Boolean(meta.origin?.storedFileId || meta.origin?.storedUrl))

async function mediaFileOf(meta: FileMeta): Promise<File> {
  const origin = meta.origin!
  const local = library().localMedia.find(item => item.fileIds.includes(meta.id))
  // T197: a media kept in the App (here or downloaded) can have its heavy reading made by the server, where it is kept
  const remembered = (file: File) => (rememberAppMedia(file, origin.storedFileId), file)
  if (local) return remembered(await readLocalMedia(local))
  if (!library().repo || !(origin.storedFileId || origin.storedUrl)) throw new Error('A mídia desta nota não está mais guardada: não dá para transcrever.')
  const stored = await downloadStoredSource(origin, library().repo!)
  const blob = typeof stored === 'string' ? await (await fetch(stored)).blob() : stored
  return remembered(new File([blob], origin.name, { type: origin.mime || blob.type }))
}

/** What is read again of a source the entrada does not hold as text: a link, a topic, a document still stored. */
async function entryInput(meta: FileMeta): Promise<ContentInput | null> {
  const origin = meta.origin
  if (!origin || mediaOf(meta) !== 'text') return null
  if ((origin.input === 'url' || origin.input === 'youtube') && origin.url) return { kind: 'link', url: origin.url }
  if (origin.input === 'topic') return { kind: 'topic', topic: origin.name }
  if (origin.input !== 'file' || origin.removedAt || sourceExpired(origin) || !(origin.storedFileId || origin.storedUrl)) return null
  return { kind: 'file', file: await mediaFileOf(meta) }
}

/** What is read again of the source a note keeps in itself: its link, its text, its topic. */
function sourceInput(meta: FileMeta): ContentInput | null {
  const source = meta.source
  if (source?.kind === 'link' && source.url) return { kind: 'link', url: source.url }
  if (source?.kind === 'text' && source.text?.trim()) return { kind: 'text', text: source.text }
  if (source?.kind === 'topic' && source.text?.trim()) return { kind: 'topic', topic: source.text }
  return null
}

/** "Virar entrada" asked twice before the first ends: the same answer. */
const turning = new Map<string, Promise<string | null>>()

export const useJobsStore = create<JobsState>((set, get) => {
  const patchJob = (id: string, patch: Partial<Job>) => set(state => ({ jobs: state.jobs.map(job => (job.id === id ? { ...job, ...patch } : job)) }))

  /** `extra`: what the job starts with besides (a map's note, its own message and window). */
  const openJob = (kind: Job['kind'], title: string, fileId: string | null, extra: Partial<Job> = {}): { job: Job; controller: AbortController } => {
    // a generation asked in a window keeps it, for "Tentar de novo"
    const retry = kind === 'generation' || kind === 'transcription' ? askOf(fileId) : undefined
    const job: Job = { id: newId(), kind, title, fileId, status: 'running', message: 'Começando', fraction: null, error: null, startedAt: Date.now(), ...(retry ? { retry } : {}), ...extra }
    const controller = new AbortController()
    controllers.set(job.id, controller)
    set(state => ({ jobs: [job, ...state.jobs] }))
    return { job, controller }
  }

  const closeJob = (id: string, status: JobStatus, message: string, error: string | null = null) => {
    controllers.delete(id)
    patchJob(id, { status, message, error, fraction: status === 'done' ? 1 : null })
  }

  const dropJob = (id: string) => {
    controllers.delete(id)
    set(state => ({ jobs: state.jobs.filter(job => job.id !== id) }))
  }

  /**
   * From the click until the real job exists (models read, media opened, notes read) the person sees a "Preparando" line, so the wait never looks like a click that did nothing.
   * The line is the job of the generation: it turns into the failure if the preparation fails, and `stopped()` makes its "Cancelar" real.
   */
  const preparing = (title: string, fileId: string) => {
    let id: string | null = null
    let controller: AbortController | null = null
    const open = () => {
      const opened = openJob('generation', title, fileId)
      id = opened.job.id
      controller = opened.controller
      patchJob(id, { message: 'Preparando' })
    }
    const end = () => {
      if (id) dropJob(id)
      id = null
    }
    open()
    return {
      /** The person pressed "Cancelar": the line says so and the generation does not go on. */
      stopped: (): boolean => {
        if (!id || !controller?.signal.aborted) return false
        closeJob(id, 'cancelled', 'Cancelado por você.')
        id = null
        return true
      },
      /** The preparation failed: the same line turns into the error (or into "Cancelado", if she cancelled meanwhile). */
      refuse: (message: string, error: unknown) => {
        if (!id) return
        const cancelled = controller?.signal.aborted
        closeJob(id, cancelled ? 'cancelled' : 'error', cancelled ? 'Cancelado por você.' : message, cancelled ? null : failureText(error))
        id = null
      },
      /** Another job (the transcription) takes the file for a while: the line steps aside and comes back after. */
      around: async <T>(run: () => Promise<T>): Promise<T> => {
        const cancelled = Boolean(controller?.signal.aborted)
        end()
        try {
          return await run()
        } finally {
          open()
          if (cancelled) (controller as AbortController | null)?.abort()
        }
      },
      /** The real job starts (or nothing will): the line leaves. */
      end,
    }
  }

  /** The material of a source the entrada does not hold as text; null when it cannot be read, with a failed job saying why. */
  const readEntrySource = async (source: FileMeta, title: string): Promise<string | null> => {
    const { job, controller } = openJob('generation', title, source.id)
    try {
      const input = await entryInput(source)
      if (!input) throw new Error(mediaOf(source) === 'text' ? NOTHING_TO_READ : NO_TRANSCRIPT)
      const { content } = await resolveInput(input, library().index.settings, '', (message, fraction) => patchJob(job.id, { message, fraction: fraction ?? null }), controller.signal)
      closeJob(job.id, 'done', 'Material lido.')
      return content
    } catch (error) {
      const cancelled = controller.signal.aborted
      closeJob(job.id, cancelled ? 'cancelled' : 'error', cancelled ? 'Cancelado por você.' : 'A geração não começou.', cancelled ? null : failureText(error))
      return null
    }
  }

  /** The material of a link, a text or a topic, read under a job of its own; null when it cannot be read, with the failed job saying why. */
  const readInput = async (fileId: string, title: string, input: ContentInput | null): Promise<ResolvedInput | null> => {
    const { job, controller } = openJob('generation', title, fileId)
    try {
      if (!input) throw new Error('Esta nota não guardou de onde veio: não há o que a IA ler.')
      const resolved = await resolveInput(input, library().index.settings, '', (message, fraction) => patchJob(job.id, { message, fraction: fraction ?? null }), controller.signal)
      closeJob(job.id, 'done', 'Material lido.')
      return resolved
    } catch (error) {
      const cancelled = controller.signal.aborted
      closeJob(job.id, cancelled ? 'cancelled' : 'error', cancelled ? 'Cancelado por você.' : 'A geração não começou.', cancelled ? null : failureText(error))
      return null
    }
  }

  const liveEmit = (fileId: string) => (event: GenerationEvent) => {
    if (event.type === 'phase1_complete' || event.type === 'lesson_complete') set(state => ({ live: { ...state.live, [fileId]: event.markdown } }))
  }

  const dropLive = (fileId: string) =>
    set(state => {
      const live = { ...state.live }
      delete live[fileId]
      return { live }
    })

  const writeDocument = async (
    fileId: string,
    agent: Agent,
    content: string,
    session: GenerationSession,
    jobId: string,
    systemPrompt?: string,
    recording?: RecordingData,
    media?: MediaParts,
    instruction = '',
  ): Promise<{ markdown: string; name?: string }> => {
    if (media) {
      // straight from the audio: one call writes it, like the text path's first pass
      patchJob(jobId, { message: 'Escrevendo direto da mídia' })
      return { markdown: await generateContent(withInstruction(media, instruction), systemPrompt ?? (agent === 'meeting' ? PROMPTS.MEETING_PROMPT : AGENT_PROMPTS[agent as 'lesson' | 'explanation']), session, liveEmit(fileId)) }
    }
    if (agent === 'meeting' && !systemPrompt) {
      patchJob(jobId, { message: 'Escrevendo a ata (duas passadas)' })
      const { markdown, subject } = await buildMinutes(content, session, liveEmit(fileId), recording, instruction)
      return { markdown, name: minutesFileName(subject) }
    }
    patchJob(jobId, { message: agent === 'lesson' ? 'Escrevendo a aula' : 'Escrevendo a explicação' })
    const markdown = await generateContent(withInstruction(content, instruction), systemPrompt ?? AGENT_PROMPTS[agent as 'lesson' | 'explanation'], session, event => {
      liveEmit(fileId)(event)
      if (event.type === 'phase1_complete') patchJob(jobId, { message: 'Desenhando os diagramas' })
    })
    return { markdown }
  }

  const runOnFile = async (
    meta: FileMeta,
    agent: Agent,
    content: string,
    resolved: ResolvedInput | null,
    label: string,
    origin: string,
    systemPrompt?: string,
    heard?: RecordingData,
    pick?: string | null,
    keepName = false,
    media?: MediaParts,
    instruction = '',
    /** T177: the screen of the video read step by step, added to the text before writing (empty: nothing read). */
    look?: (progress: (message: string) => void, signal: AbortSignal) => Promise<string>,
  ): Promise<void> => {
    const { job, controller } = openJob('generation', meta.name, meta.id)
    const activityId = await library().startActivity({ kind: agent, label: `${label}: ${meta.name}`, origin, destination: destinationName(meta.folderId), fileId: meta.id })
    await library().updateFile(meta.id, { status: 'generating' })
    const session = sessionFor(AGENT_USE[agent], controller.signal, pick)
    try {
      const recording = heard ?? resolved?.transcription?.recording ?? (await library().openFile(meta.id).catch(() => null))?.sidecar.recording
      const clock = new StageClock()
      clock.add(resolved?.transcription?.stages)
      const seen = look ? await clock.run('Ler a tela do vídeo', () => look(message => patchJob(job.id, { message }), controller.signal)) : ''
      const material = seen ? `${content}\n\n${seen}` : content
      const { markdown, name } = await clock.run(media ? 'Escrever direto da mídia' : 'Escrever', () => writeDocument(meta.id, agent, material, session, job.id, systemPrompt, recording, media, instruction))
      patchJob(job.id, { message: 'Salvando' })
      await library().saveContent(meta.id, markdown, { status: 'ready', pendingExcerpt: null, generation: generationMeta(session, resolved, clock.stages), ...(name && !keepName ? { name } : {}) })
      closeJob(job.id, 'done', 'Pronta e salva na Biblioteca.')
      await library().finishActivity(activityId, 'done', 'Pronta e salva na Biblioteca.')
      void suggestTagsFor(meta.id)
    } catch (error) {
      const cancelled = error instanceof Cancelled || controller.signal.aborted
      await library().updateFile(meta.id, { status: 'pending', pendingExcerpt: meta.pendingExcerpt ?? content }).catch(() => undefined)
      closeJob(job.id, cancelled ? 'cancelled' : 'error', cancelled ? 'Cancelado por você.' : 'A geração falhou.', cancelled ? null : failureText(error))
      await library().finishActivity(activityId, cancelled ? 'cancelled' : 'error', cancelled ? 'Cancelado por você.' : failureText(error))
    } finally {
      dropLive(meta.id)
    }
  }

  const suggestTagsFor = async (fileId: string): Promise<void> => {
    const meta = library().files.find(file => file.id === fileId)
    if (!meta) return
    const { content, sidecar } = await library().openFile(fileId)
    const text = content.trim() || (sidecar.recording ? transcriptText(sidecar.recording) : '')
    const known = [...new Set(library().files.flatMap(file => file.tags))]
    const suggested = (await suggestTags(text, known, sessionFor('titulo')).catch(() => [] as string[])).filter(tag => !meta.tags.includes(tag))
    if (suggested.length) await library().updateFile(fileId, { suggestedTags: suggested })
  }

  /**
   * "Converter para o formato otimizado" (T184, research R19): the video sent becomes the optimized recording's format before anything
   * keeps or reads it, so only the converted one is kept (owner's choice). One that cannot be converted goes as it is, saying why: the
   * sending is never lost. Cancelling here cancels the sending.
   */
  const optimizedRequest = async (request: NewContentRequest, progress: (message: string, fraction?: number) => void, signal: AbortSignal): Promise<NewContentRequest> => {
    const { input } = request
    if (!request.optimize || input.kind !== 'file' || !input.file.type.startsWith('video/')) return request
    const converting = 'Convertendo o vídeo para o formato otimizado'
    progress(converting, 0)
    try {
      const file = await convertVideo(input.file, fraction => progress(converting, fraction), signal)
      return { ...request, input: { ...input, file } }
    } catch (error) {
      if (signal.aborted) throw error
      useUiStore.getState().toast(`O vídeo não foi convertido: ${error instanceof NotConvertible ? error.message : failureText(error)}. Ele foi como estava.`)
      return request
    }
  }

  const folderFor = async (source: FileMeta, place: Placement): Promise<string | null> => {
    if (place !== 'home') return place.folderId
    const home = homeFolderOf(source, library().folders)
    const id = home.id ?? (await library().createFolder({ name: home.name, parentId: home.parentId })).id
    if (source.folderId !== id) await library().updateFile(source.id, { folderId: id })
    return id
  }

  /**
   * The level asked; absent (the windows before the level existed), a place chosen for the file means "Registro e arquivo".
   * An Ata always has an entrada (FR-055): "Sem rastro" counts as "Só o registro".
   */
  const keepOf = (request: NewContentRequest): KeepLevel => {
    const file = request.input.kind === 'file' || request.input.kind === 'recording'
    const level = request.keep ?? (file && request.storage !== 'none' ? 'arquivo' : defaultKeep(request.input.kind, request.agent))
    return request.agent === 'meeting' && level === 'sem-rastro' ? 'registro' : level
  }

  const isMedia = (origin: SourceMeta) => mediaOf({ origin }) !== 'text'

  /** What a request says of a video's analysis, when it is about a video. */
  const requestChoice = (request: NewContentRequest): Pick<GenerationChoice, 'analyze'> =>
    request.input.kind === 'file' || request.input.kind === 'recording' ? analyzedOf(mediaOfFile(request.input.file), request.analyze) : youtubeLink(request.input) ? analyzedOf('video', request.analyze) : {}

  /** Kept for "Tentar de novo" and "Gerar de novo": the instruction and what the AI analyzed, when there is one. */
  const madeOf = (request: NewContentRequest, agent: Agent): { made?: GenerationChoice } =>
    agent !== 'reading' ? { made: choiceOf(AGENT_USE[agent], request.models?.write, { ...instructionOf(request.prompt), ...requestChoice(request) }) } : {}

  /** What a note made from an entrada says of where it came from: the source of a link or document; for media, the entrada (the media lives there). */
  const noteOrigin = (origin: SourceMeta, entry: FileMeta): SourceMeta => (isMedia(origin) ? { input: 'text', name: entry.name, storage: 'none' } : { ...origin })

  /**
   * The item that keeps the media and its transcription: the entrada; with "Sem rastro", a note without origin.
   * With "Sem rastro" and a writing agent, it is also the note that gets the text (as before entradas).
   */
  const createHolder = async (request: NewContentRequest, resolved: ResolvedInput, agent: Agent, name?: string): Promise<FileMeta> => {
    const traceless = keepOf(request) === 'sem-rastro'
    const meta = await library().createFile(
      {
        name: name || request.name.trim() || resolved.title || AGENT_LABEL[agent],
        // the note that keeps the source has the type of the source (no more entradas); with "Sem rastro", the type of what is written
        type: traceless ? FILE_TYPE[agent] : sourceTypeOf(resolved.origin),
        description: request.description.trim() || resolved.description,
        folderId: request.folderId,
        status: agent === 'reading' ? 'ready' : 'generating',
        pendingExcerpt: agent === 'reading' ? null : resolved.content,
        origin: traceless ? null : resolved.origin,
        ...(traceless ? {} : { kept: 'registro' as const }),
        // kept for "Tentar de novo"
        ...(traceless ? madeOf(request, agent) : {}),
      },
      agent === 'reading' ? resolved.content.replace(/^# Conteúdo\n\n/, '') : '',
    )
    if (resolved.transcription) {
      // T193: the transcription is paid for: a write that fails is tried once more, and then the work fails saying so (it was lost without a word)
      const { text: transcript, recording } = resolved.transcription
      const keep = () => library().updateSidecar(meta.id, sidecar => ({ ...sidecar, transcript, ...(recording ? { recording } : {}) }))
      await keep()
        .catch(keep)
        .catch(error => Promise.reject(new Error(`A transcrição não foi guardada na nota: ${failureText(error)}`)))
    }
    if (request.input.kind === 'file' && resolved.transcription) await keepMedia(request, request.input.file, meta, resolved.transcription.durationSeconds)
    return meta
  }

  /** "Registro e arquivo" keeps the media in Mídias, linked to the entrada. */
  const keepMedia = async (request: NewContentRequest, file: File, entry: FileMeta, durationSeconds: number): Promise<void> => {
    if (keepOf(request) !== 'arquivo' || !isSourceNote(entry)) return
    const kept = await keepLocalMedia(file, entry.id, durationSeconds).then(
      () => true,
      () => false,
    )
    if (kept) await library().updateFile(entry.id, { kept: 'arquivo' })
  }

  /** The entrada of a link, text, topic or document: the one of the same source already in the library, or a new one; none with "Sem rastro". */
  const entryFor = async (request: NewContentRequest, resolved: ResolvedInput): Promise<FileMeta | null> => {
    if (keepOf(request) === 'sem-rastro') return null
    const key = sourceKey(resolved.origin)
    const found = library().files.find(file => isSourceNote(file) && !file.deletedAt && file.origin && sourceKey(file.origin) === key)
    if (found) return found
    const pasted = request.input.kind === 'text' ? request.input.text.trim() : ''
    return library().createFile(
      { name: pasted ? resolved.title : resolved.origin.name, kept: 'registro', type: sourceTypeOf(resolved.origin), description: resolved.description, folderId: request.folderId, status: 'ready', origin: resolved.origin },
      pasted,
    )
  }

  /** The entrada of the request: for media, a new one that keeps the transcription; else `entryFor`. */
  const sourceEntry = (request: NewContentRequest, resolved: ResolvedInput): Promise<FileMeta | null> =>
    keepOf(request) !== 'sem-rastro' && isMedia(resolved.origin) ? createHolder(request, resolved, 'reading', resolved.title) : entryFor(request, resolved)

  /** Of a link, a text or a topic, the note keeps where it came from in itself (no entrada); null for what becomes an entrada. */
  const keptSource = (request: NewContentRequest, resolved: ResolvedInput): Pick<FileMeta, 'origin' | 'source'> | null =>
    keptInNote(request.input) ? { origin: { ...resolved.origin }, source: noteSourceOf(request.input, resolved, nowIso()) } : null

  /** The note made of the source: the entrada's child; of a link, a text or a topic, a note that keeps it; with "Sem rastro", a note without mother and origin. */
  const createChild = (request: NewContentRequest, resolved: ResolvedInput, agent: Agent, entry: FileMeta | null): Promise<FileMeta> =>
    library().createFile(
      {
        name: request.name.trim() || resolved.title || AGENT_LABEL[agent],
        type: FILE_TYPE[agent],
        description: request.description.trim() || resolved.description,
        folderId: request.folderId,
        parentFileId: entry?.id ?? null,
        status: agent === 'reading' ? 'ready' : 'generating',
        pendingExcerpt: agent === 'reading' ? null : resolved.content,
        ...(keptSource(request, resolved) ?? { origin: entry ? noteOrigin(resolved.origin, entry) : null }),
        // kept for "Tentar de novo"
        ...madeOf(request, agent),
      },
      agent === 'reading' ? resolved.content.replace(/^# Conteúdo\n\n/, '') : '',
    )

  /** The note of a request whose material is already read: under its entrada, which keeps the file when asked. Transcribed media with "Só a transcrição" is the entrada alone. A link, a text or a topic: the note alone, keeping it. */
  const createForRequest = async (request: NewContentRequest, resolved: ResolvedInput, agent: Agent): Promise<FileMeta> => {
    if (keptInNote(request.input)) return createChild(request, resolved, agent, null)
    if (keepOf(request) === 'sem-rastro') return createHolder(request, resolved, agent)
    if (agent === 'reading' && isMedia(resolved.origin)) {
      const entry = await createHolder(request, resolved, agent)
      await keepSource(request, resolved, entry, null)
      return entry
    }
    const entry = await sourceEntry(request, resolved)
    const note = await createChild(request, resolved, agent, entry)
    await keepSource(request, resolved, entry, note)
    return note
  }

  /** "Registro e arquivo": the file is stored with the entrada, where the person chose (an entrada that already keeps it is left as is). */
  const keepSource = async (request: NewContentRequest, resolved: ResolvedInput, entry: FileMeta | null, note: FileMeta | null): Promise<void> => {
    if (!entry || keepOf(request) !== 'arquivo' || request.storage === 'none' || (request.input.kind !== 'file' && request.input.kind !== 'recording')) return
    if (entry.origin?.storedFileId || entry.origin?.storedUrl) return
    try {
      const keeping = new StageClock()
      const file = request.input.file
      const stored = await keeping.run('Guardar a mídia', () => storeSource(file, request.storage, entry.id, library().repo!, request.litterboxTime))
      resolved.transcription?.stages?.push(...keeping.stages)
      await library().updateFile(entry.id, { origin: { ...resolved.origin, ...stored } as SourceMeta, kept: 'arquivo' })
    } catch (error) {
      if (note) await library().updateFile(note.id, { status: 'pending' })
      throw new Error(`A aula não foi gerada porque a fonte não pôde ser guardada: ${failureText(error)}`)
    }
  }

  const finishEarlyNote = async (request: NewContentRequest, read: ResolvedInput, meta: FileMeta, agent: Agent, job: Job, signal: AbortSignal, both: MediaParts | null): Promise<void> => {
    const progress = (message: string, fraction?: number) => patchJob(job.id, { message, fraction: fraction ?? null })
    // the entrada keeps the transcription; with "Sem rastro", the note itself does
    const entry = isSourceNote(meta) ? meta : null
    try {
      await keepSource(request, read, entry, null)
      const resolved = await polished(read, request.marks ?? [], progress, signal, request.input.kind === 'recording' || request.input.kind === 'file' ? request.input.file : null)
      const { text: transcript, recording } = resolved.transcription!
      await library().updateSidecar(meta.id, sidecar => ({ ...sidecar, transcript, ...(recording ? { recording } : {}) }))
      const name = request.name.trim() || resolved.title || meta.name
      const description = request.description.trim() || resolved.description
      const ataParts = agent === 'meeting' ? chosenParts(request.ataParts ?? []) : []
      const ataModel = agent === 'meeting' ? request.ataModel : undefined
      const makesAta = Boolean(ataModel) || ataParts.length > 0
      // T177: a video in hand, step by step: the screen read by its frames goes with the transcription to the writer
      const inHand = request.input.kind === 'file' || request.input.kind === 'recording' ? request.input.file : null
      const stepped =
        inHand && inHand.type.startsWith('video/') && request.analyze === 'quadros' && !makesAta && agent !== 'reading'
          ? lookAtVideo(async () => inHand, resolved.transcription?.recording, { model: request.models?.write || uidFor(aiConfigOf(library().index.settings), AGENT_USE[agent]) || null, ...request.models?.steps }, new Date())
          : undefined
      if (agent === 'reading' || makesAta || entry) {
        const polishing = polishSessions.get(resolved.transcription!)
        await library().saveContent(meta.id, resolved.content.replace(/^# Conteúdo\n\n/, ''), { name, description, pendingExcerpt: null, ...(makesAta || entry ? { ...(entry ? {} : { type: 'reading' as const }), status: 'ready' as const } : {}), ...(polishing ? { generation: generationMeta(polishing, resolved, resolved.transcription?.stages) } : {}) })
        closeJob(job.id, 'done', 'Material lido.')
        if (entry && !makesAta && agent !== 'reading') {
          // the text written of the transcription is a note of its own, under the entrada
          const note = await createChild(request, { ...resolved, title: name, description }, agent, { ...entry, name })
          await runOnFile(note, agent, resolved.content, resolved, AGENT_LABEL[agent], resolved.origin.url ?? resolved.origin.name, undefined, undefined, request.models?.write, false, withMaterial(both, resolved.content), request.prompt, stepped)
          return
        }
        const picked = request.models?.write
        const ai: AtaModels | undefined = picked || request.models?.steps ? { model: picked, ...request.models?.steps } : undefined
        const { analyze } = requestChoice(request)
        // the choice goes with the media in hand: an Ata may not keep it
        if (analyze && makesAta) await get().generateAta(meta.id, ataModel ? [] : ataParts, ataModel, ai, 'home', request.prompt, request.input.kind === 'file' || request.input.kind === 'recording' ? request.input.file : undefined, analyze)
        else if (request.prompt.trim()) await get().generateAta(meta.id, ataModel ? [] : ataParts, ataModel, ai, 'home', request.prompt)
        else if (ataModel) await (ai ? get().generateAta(meta.id, [], ataModel, ai) : get().generateAta(meta.id, [], ataModel))
        else if (ataParts.length) await (ai ? get().generateAta(meta.id, ataParts, undefined, ai) : get().generateAta(meta.id, ataParts))
        return
      }
      await library().updateFile(meta.id, { name, description, pendingExcerpt: resolved.content })
      closeJob(job.id, 'done', 'Material lido.')
      const fresh = library().files.find(file => file.id === meta.id) ?? { ...meta, name, description }
      await runOnFile(fresh, agent, resolved.content, resolved, AGENT_LABEL[agent], resolved.origin.url ?? resolved.origin.name, undefined, undefined, request.models?.write, false, withMaterial(both, resolved.content), request.prompt, stepped)
    } catch (error) {
      const cancelled = signal.aborted
      await library().updateFile(meta.id, { status: 'pending' }).catch(() => undefined)
      closeJob(job.id, cancelled ? 'cancelled' : 'error', cancelled ? 'Cancelado por você.' : 'A nota não terminou.', cancelled ? null : failureText(error))
    }
  }

  const resolveRecording = async (file: File, progress: (message: string, fraction?: number) => void, signal: AbortSignal, transcriptionModel?: string | null): Promise<ResolvedInput> => {
    progress('Transcrevendo a gravação')
    const transcription = await transcribe(file, transcriptionOf(library().index.settings, transcriptionModel), progress, signal, { microphoneOnLeft: true, recorder: recorderName(useAccountStore.getState().active()) })
    return {
      content: `${CONTENT_HEADER}${transcription.text}`,
      title: file.name,
      description: file.name,
      origin: { input: 'recording', name: file.name, sizeBytes: file.size, mime: file.type || 'application/octet-stream', durationSeconds: transcription.durationSeconds, storage: 'none' },
      transcription,
    }
  }

  /** `skipped`: why the screen of the video is not read, found by the check before the transcription (T188); it goes with the transcription. */
  const polished = async (resolved: ResolvedInput, marks: RecordingMark[], progress: (message: string) => void, signal: AbortSignal, source: File | null, instruction = '', screen?: ScreenChoice, skipped: string | null = null, marked: MarkedScreensSource | null = null): Promise<ResolvedInput> => {
    const transcribed = resolved.transcription?.recording
    if (!resolved.transcription || !transcribed) return resolved
    const heard = skipped ? { ...transcribed, warning: [transcribed.warning, `A tela não foi lida: ${skipped}`].filter(Boolean).join(' ') } : transcribed
    const session = sessionFor('titulo', signal)
    const clock = new StageClock()
    clock.add(resolved.transcription.stages)
    // T203: the screens the recording marked are read from their photos and texts, without the video
    const fromMarks = marked && screen?.read !== false && !skipped ? marked : null
    const video = !fromMarks && source?.type.startsWith('video/') && screen?.read !== false && !skipped ? source : null
    if (video || fromMarks) progress('Olhando a tela gravada')
    // the screen the person chose to read is read, or the work fails saying why (T188)
    const look = () => lookAtScreen(heard, video, visionSettingsOf(library().index.settings, screen?.model), session, fromMarks ? markedTools(fromMarks, REAL_TOOLS) : undefined, { strict: screen?.read === true })
    const seen = await (video || fromMarks ? clock.run('Olhar a tela gravada', look) : look())
    progress('Dando título, nomes e revisando a transcrição')
    const finished = await clock.run('Acabamento: título, nomes e revisão', () => polishTranscript(seen, session, library().index.settings.transcription.terms ?? '', instruction))
    const recording = { ...finished.recording, marks }
    const text = transcriptText(recording).trim()
    const transcription = { ...resolved.transcription, text, recording, stages: clock.stages }
    polishSessions.set(transcription, session)
    const title = finished.title
    return { ...resolved, ...(title ? { title } : {}), content: `${CONTENT_HEADER}${text}`, transcription }
  }

  /** Novo conteúdo straight from the media: the note now, the writing in one call; the recording of an Ata is transcribed beside it. */
  const startFromMedia = async (request: NewContentRequest, agent: Agent, file: File, media: MediaParts, makesAta: boolean, job: Job): Promise<string> => {
    const durationSeconds = await mediaDuration(file).catch(() => undefined)
    const origin: SourceMeta = { input: request.input.kind === 'recording' ? 'recording' : 'file', name: file.name, sizeBytes: file.size, mime: file.type || 'application/octet-stream', ...(durationSeconds ? { durationSeconds } : {}), storage: 'none' }
    const resolved: ResolvedInput = { content: '', title: file.name, description: file.name, origin, transcription: null }
    const traceless = keepOf(request) === 'sem-rastro'
    // the entrada keeps the media; the text written from it is its child (with "Sem rastro", only that note)
    const holder = await createHolder(request, resolved, makesAta || !traceless ? 'reading' : agent, makesAta || traceless ? undefined : file.name)
    await keepMedia(request, file, holder, durationSeconds ?? 0)
    const note = !makesAta && !traceless ? await createChild(request, resolved, agent, holder) : null
    patchJob(job.id, { fileId: (note ?? holder).id })
    await keepSource(request, resolved, traceless ? null : holder, note)
    closeJob(job.id, 'done', 'Material lido.')
    if (!makesAta) {
      void runOnFile(note ?? holder, agent, '', resolved, AGENT_LABEL[agent], file.name, undefined, undefined, request.models?.write, false, media, request.prompt)
      return (note ?? holder).id
    }
    const picked = request.models?.write
    const ai: AtaModels | undefined = picked || request.models?.steps ? { model: picked, ...request.models?.steps } : undefined
    void get().transcribeNote(holder.id, file, request.models?.transcription)
    // the media in hand: the Ata hears it now, kept or not ("Só o registro")
    void get().generateAta(holder.id, request.ataModel ? [] : chosenParts(request.ataParts ?? []), request.ataModel, ai, 'home', request.prompt, file, requestChoice(request).analyze)
    return holder.id
  }

  /**
   * "Gerar" of a note still to write ("Gerar agora", "Tentar de novo", "Refazer"); null when it is gone or already running.
   * `start` writes the choice to the note and opens its job; `generation` (wrapped, so whoever starts it need not wait for it) is the writing itself.
   */
  const pendingOf = (fileId: string, model?: string | null, instruction?: string) => {
    const { files, folders } = library()
    const meta = files.find(file => file.id === fileId)
    if (!meta || get().jobs.some(job => job.fileId === fileId && job.status === 'running')) return null
    const course = Boolean(courseOf(folders, meta.folderId))
    const agent: Agent = course ? 'lesson' : meta.type === 'explanation' ? 'explanation' : meta.type === 'meeting' ? 'meeting' : 'lesson'
    // what this time asks stays with the note, for the next "Tentar de novo" and "Gerar de novo"
    const said = instruction ?? meta.made?.instruction ?? ''
    const made = choiceOf(AGENT_USE[agent], model, instructionOf(said))
    const write = async (): Promise<void> => {
      if (course) {
        await runOnFile({ ...meta, made }, 'lesson', courseLessonInput(meta, folders, files), null, 'Aula', meta.description || meta.name, undefined, undefined, model, false, undefined, said)
        return
      }
      // written again ("Refazer"), a note that keeps its link, text or topic reads it again
      const material = meta.pendingExcerpt ?? (meta.source ? (await readInput(meta.id, meta.name, sourceInput(meta)))?.content : undefined)
      if (meta.source && material === undefined) return
      await runOnFile({ ...meta, made }, agent, material ?? `# ${meta.name}`, null, 'Nova tentativa', meta.origin?.url ?? meta.origin?.name ?? meta.name, undefined, undefined, model, false, undefined, said)
    }
    return {
      title: `${AGENT_LABEL[agent]}: ${meta.name}`,
      start: async (): Promise<{ generation: Promise<void> }> => {
        await library().updateFile(meta.id, { made })
        return { generation: write() }
      },
    }
  }

  return {
    jobs: [],
    live: {},
    liveMeta: {},
    liveSeq: {},
    liveTranscript: {},
    liveTranscriptSeq: {},
    streamEnded: {},
    proposals: [],

    startNewContent: async (asked, onJob, retry) => {
      const agent: Agent = asked.input.kind === 'topic' && asked.agent === 'lesson' ? 'explanation' : asked.agent
      const { job, controller } = openJob('generation', asked.name || AGENT_LABEL[agent], null)
      if (retry) patchJob(job.id, { retry })
      onJob?.(job.id)
      // with "Converter para o formato otimizado", the converted video is the one kept and read from here on
      let request = asked
      let resolved: ResolvedInput
      // "Transcrição + vídeo": the media waits for the transcription, to go with it in the same call
      let both: MediaParts | null = null
      // "Só o vídeo" of a YouTube link: the writer watches it, and the legenda is not read
      let watched: MediaParts | null = null
      try {
        const progress = (message: string, fraction?: number) => patchJob(job.id, { message, fraction: fraction ?? null })
        request = await optimizedRequest(asked, progress, controller.signal)
        const heardBy = request.models?.transcription
        const file = request.input.kind === 'recording' || request.input.kind === 'file' ? request.input.file : null
        if (file && agent === 'reading' && request.transcribe === false && mediaOfFile(file) !== 'text') {
          const durationSeconds = (await mediaDuration(file).catch(() => undefined)) ?? 0
          const origin: SourceMeta = { input: request.input.kind === 'recording' ? 'recording' : 'file', name: file.name, sizeBytes: file.size, mime: uploadMimeOf(file), ...(durationSeconds ? { durationSeconds } : {}), storage: 'none' }
          const resolvedMedia: ResolvedInput = { content: '', title: recordingName(file.name), description: '', origin, transcription: null }
          const meta = await createHolder(request, resolvedMedia, 'reading')
          patchJob(job.id, { title: meta.name, fileId: meta.id })
          if (keepOf(request) === 'arquivo') {
            await keepMedia(request, file, meta, durationSeconds)
            await keepSource(request, resolvedMedia, meta, null)
          }
          closeJob(job.id, 'done', 'Mídia guardada.')
          return meta.id
        }
        if (file && agent !== 'reading' && mediaOfFile(file) !== 'text') {
          const makesAta = agent === 'meeting' && (Boolean(request.ataModel) || chosenParts(request.ataParts ?? []).length > 0)
          const asked = analysisOf(mediaOfFile(file), request.analyze)
          const media = asked === 'transcricao' || asked === 'quadros' ? null : await directMedia(makesAta ? 'ata' : AGENT_USE[agent], request.models?.write, async () => file, Boolean(asked))
          if (asked === 'ambos') both = media
          else if (media) return await startFromMedia(request, agent, file, media, makesAta, job)
        }
        const link = youtubeLink(request.input)
        const seen = link && agent !== 'reading' ? await youtubeMedia(AGENT_USE[agent], request.models?.write, request.analyze, link) : null
        if (seen && request.analyze === 'ambos') both = seen
        else if (seen) watched = seen
        // the instruction goes as its own block when writing, not inside the material
        const read = link && watched ? await watchedInput(link, progress, controller.signal) : request.input.kind === 'recording' ? await resolveRecording(request.input.file, progress, controller.signal, heardBy) : await resolveInput(request.input, library().index.settings, '', progress, controller.signal, heardBy)
        if (read.transcription?.recording && agent !== 'lesson') {
          patchJob(job.id, { title: request.name || read.title })
          const meta = await createHolder(request, read, agent)
          patchJob(job.id, { fileId: meta.id })
          void finishEarlyNote(request, read, meta, agent, job, controller.signal, both)
          return meta.id
        }
        resolved = await polished(read, request.marks ?? [], progress, controller.signal, request.input.kind === 'recording' || request.input.kind === 'file' ? request.input.file : null)
      } catch (error) {
        const cancelled = controller.signal.aborted
        closeJob(job.id, cancelled ? 'cancelled' : 'error', cancelled ? 'Cancelado por você.' : 'Não deu pra ler o material.', cancelled ? null : failureText(error))
        return null
      }
      patchJob(job.id, { title: request.name || resolved.title })

      // with the media in the call it is one note: the lessons of a course are written from text
      if (agent === 'lesson' && !both && !watched) {
        patchJob(job.id, { message: 'Vendo se cabe numa aula ou se rende várias, em módulos' })
        try {
          const analysis = await analyzeCourse(resolved.content, sessionFor('curso', controller.signal))
          if (analysis.isCourse) {
            closeJob(job.id, 'done', 'Virou proposta de pasta com aulas.')
            set(state => ({ proposals: [...state.proposals, { analysis, request, resolved }] }))
            return null
          }
        } catch (error) {
          if (controller.signal.aborted) {
            closeJob(job.id, 'cancelled', 'Cancelado por você.')
            return null
          }
        }
      }

      let meta: FileMeta
      try {
        meta = await createForRequest(request, resolved, agent)
      } catch (error) {
        closeJob(job.id, 'error', 'A geração não começou.', failureText(error))
        return null
      }
      closeJob(job.id, 'done', 'Material lido.')
      if (agent === 'reading') {
        const polishing = resolved.transcription && polishSessions.get(resolved.transcription)
        if (polishing) await library().updateFile(meta.id, { generation: generationMeta(polishing, resolved, resolved.transcription?.stages) })
        return meta.id
      }
      // T177: a video in hand, step by step (the Aula comes here): the screen read by its frames goes with the transcription
      const inHand = request.input.kind === 'file' || request.input.kind === 'recording' ? request.input.file : null
      const stepped =
        inHand && inHand.type.startsWith('video/') && request.analyze === 'quadros'
          ? lookAtVideo(async () => inHand, resolved.transcription?.recording, { model: request.models?.write || uidFor(aiConfigOf(library().index.settings), AGENT_USE[agent]) || null, ...request.models?.steps }, new Date())
          : undefined
      void runOnFile(meta, agent, resolved.content, resolved, AGENT_LABEL[agent], resolved.origin.url ?? resolved.origin.name, undefined, undefined, request.models?.write, false, watched ?? withMaterial(both, resolved.content), request.prompt, stepped)
      return meta.id
    },

    saveRecording: async request => {
      const { file } = request
      const origin: SourceMeta = { input: 'recording', name: file.name, sizeBytes: file.size, mime: file.type || 'application/octet-stream', durationSeconds: request.durationSeconds, storage: 'none' }
      // the recording is a media note (Vídeo or Áudio): the transcription and what is generated from it live under it
      // the choice is kept as the note's own: without it, a note made now is born in the App with the structure on, even with "Google Drive" chosen
      const own = request.place ? { place: request.place } : {}
      const meta = await library().createFile({ name: request.name?.trim() || recordingName(file.name), kept: 'registro', type: sourceTypeOf(origin), description: '', folderId: request.folderId, status: 'ready', pendingExcerpt: null, origin, ...own }, '')
      if (request.marks.length || request.screens) await library().updateSidecar(meta.id, sidecar => ({ ...sidecar, recording: { blocks: [], speakers: [], marks: request.marks, ...(request.screens ? { screenIndex: request.screens.index } : {}) } }))
      // T203: the photos of the screens and the volume go apart from the note (in the App); a failure says so in Gerações
      const asideParts: Record<string, string> = {}
      request.screens?.images.forEach((image, index) => (asideParts[`telas/${String(index).padStart(3, '0')}`] = JSON.stringify(image)))
      if (request.volume) asideParts.volume = JSON.stringify(request.volume)
      const asideRepo = library().repo as { putAside?: (id: string, parts: Record<string, string>) => Promise<boolean> } | null
      const keptAside: Promise<unknown> = Object.keys(asideParts).length && asideRepo?.putAside
        ? asideRepo.putAside(meta.id, asideParts).catch(error => get().trackTask(`Guardar as telas: ${meta.name}`, meta.id).fail(`As telas marcadas na gravação não foram guardadas: ${failureText(error)}`))
        : Promise.resolve()
      // T181: the recording kept in this browser (Mídias) is the copy that stays if the upload fails
      let keptHere = false
      if (request.storedName)
        await linkLocalMedia(request.storedName, meta.id).then(
          () => ((keptHere = true), library().updateFile(meta.id, { kept: 'arquivo' })),
          () => undefined,
        )
      const failed = (error: unknown, place: 'app' | 'drive') =>
        keptHere ? `${failureText(error).replace(/\.?$/, '.')} A gravação continua salva neste navegador, em Mídias: abra a nota e use "${place === 'app' ? 'Salvar no App' : 'Salvar no meu Drive'}" para enviar de novo.` : failureText(error)
      const writes = [...(request.write ? [request.write] : []), ...(request.writes ?? [])]
      // spec 007 (FR-027, FR-031): the media goes up to the App with the structure on, so what was asked goes to the account once it is
      // there, without the file in hand (the account reads the media it has); there the Ata runs after the transcription of the note
      const repo = library().repo as { sideOf?: (id: string) => string | undefined } | null
      const toAccount = request.storage === 'drive' && library().appOn && repo?.sideOf?.(meta.id) === 'app' && Boolean(request.transcribe || writes.length)
      let uploaded: Promise<boolean> = Promise.resolve(true)
      if (toAccount) {
        uploaded = blocking(
          'Guardando a mídia no App…',
          async blocker => {
            const stored = await library().repo!.putSource(meta.id, file, file.name, { onProgress: (doneBytes, totalBytes) => blocker.progress({ doneBytes, totalBytes }) })
            await library().updateFile(meta.id, { origin: { ...origin, storage: 'drive', storedFileId: stored.ref, expiresAt: null } as SourceMeta, kept: 'arquivo' })
          },
          { phase: 'O que você pediu começa na conta depois do envio; depois, pode fechar a aba', doneBytes: 0, totalBytes: file.size },
        ).then(
          () => true,
          error => {
            get().trackTask(`Guardar a mídia: ${meta.name}`).fail(failed(error, 'app'))
            return false
          },
        )
      } else if (request.storage !== 'none') {
        // the window holds the app until the upload ends, saying how much went (to the App and the Drive; a host says nothing)
        void blocking(request.storage !== 'drive' ? 'Guardando a mídia…' : request.place === 'app' ? 'Guardando a mídia no App…' : 'Guardando a mídia no Drive…', blocker =>
          storeSource(file, request.storage, meta.id, library().repo!, request.litterboxTime, { onProgress: (done, total) => blocker.progress({ phase: 'Enviando a mídia', doneBytes: done, totalBytes: total }) }).then(stored =>
            library().updateFile(meta.id, { origin: { ...origin, ...stored } as SourceMeta, kept: 'arquivo' }),
          ),
        ).catch(error => get().trackTask(`Guardar a mídia: ${meta.name}`).fail(failed(error, request.storage === 'drive' && request.place === 'app' ? 'app' : 'drive')))
      }
      // Spec 008 (FR-025): when appOn is active and upload failed, NEVER fall back to local transcription or Ata in the browser.
      // The recording remains saved locally in OPFS ("Mídias") so the user can resume sending it to the server.
      const sourceOf = (ok: boolean) => (toAccount && ok ? undefined : file)
      const place = { folderId: request.folderId }
      const runWrite = (write: RecordingWrite, source: File | undefined) => {
        // When transcription was also requested, never skip it in favor of audio-only "video" mode.
        const analyze = request.transcribe && write.analyze === 'video' ? 'ambos' : write.analyze
        return (write.agent === 'meeting'
          ? get().generateAta(meta.id, write.ataModel ? [] : (write.parts ?? []), write.ataModel, { model: write.model }, place, write.instruction, source, analyze)
          : get().generateFromNote(meta.id, write.agent, write.model, place, write.instruction, analyze)
        ).then(
          () => undefined,
          error => get().trackTask(`${AGENT_LABEL[write.agent]}: ${meta.name}`).fail(failureText(error)),
        )
      }
      void (async () => {
        await keptAside
        const ok = await uploaded
        if (library().appOn && !ok) return
        const source = sourceOf(ok)
        const inAccount = toAccount && ok
        if (request.transcribe) {
          const runTranscribe = () => get().transcribeNote(meta.id, source, request.transcriptionModel).catch(error => get().trackTask(`Transcrição: ${meta.name}`).fail(failureText(error)))
          if (inAccount) await waitForJobCreated('transcribeNote', meta.id, runTranscribe)
          else await runTranscribe()
        }
        if (!writes.length) return
        useLibraryStore.setState({ localMedia: await listLocalMedia().catch(() => library().localMedia) })
        if (inAccount || request.transcribe) await Promise.all(writes.map(write => runWrite(write, source)))
        else for (const write of writes) await runWrite(write, source)
      })()
      return meta.id
    },

    transcribeNote: async (fileId, source, transcriptionModel, instruction, screen) => {
      const meta = library().files.find(file => file.id === fileId)
      if (!meta?.origin || get().jobs.some(job => job.fileId === fileId && job.status === 'running')) return
      const origin = meta.origin
      const { job, controller } = openJob('transcription', meta.name, fileId)
      const progress = (message: string, fraction?: number) => patchJob(job.id, { message, fraction: fraction ?? null })
      try {
        progress('Abrindo a mídia')
        const file = source ?? (await mediaFileOf(meta))
        // T203: the screens the recording marked (read from their photos, not the video), and the index never lost from the note
        const before = (await library().openFile(fileId)).sidecar.recording
        const marked = markedSourceFor(fileId, before)
        // T188: whether the screen can be read is known before anything is spent; the screen the person chose stops everything here
        let skipped: string | null = null
        if ((file.type.startsWith('video/') || marked) && screen?.read !== false) {
          progress('Conferindo se dá para ler a tela do vídeo')
          skipped = await checkScreen(marked ? markedFrameSource(marked) : file, visionSettingsOf(library().index.settings, screen?.model), { signal: controller.signal })
          if (skipped && screen?.read === true) throw new ScreenUnread(`${skipped} Nada foi gasto: a transcrição nem começou. ${WITHOUT_SCREEN}`)
        }
        progress('Transcrevendo a gravação')
        const transcription = await transcribe(file, transcriptionOf(library().index.settings, transcriptionModel), progress, controller.signal, { microphoneOnLeft: origin.input === 'recording', recorder: recorderName(useAccountStore.getState().active()) })
        const read: ResolvedInput = { content: `${CONTENT_HEADER}${transcription.text}`, title: meta.name, description: meta.description, origin, transcription }
        const marks = (await library().openFile(fileId)).sidecar.recording?.marks ?? []
        const resolved = await polished(read, marks, progress, controller.signal, file, instruction, screen, skipped, marked).catch(error => {
          throw error instanceof ScreenUnread ? new ScreenUnread(`${error.message} A transcrição de antes ficou como estava. ${WITHOUT_SCREEN}`) : error
        })
        const done = resolved.transcription!
        // what was used, for the next "Refazer a transcrição" (T187)
        const looked = (file.type.startsWith('video/') || Boolean(marked)) && screen?.read !== false && !skipped
        const heard: TranscriptionChoice = { ...(transcriptionModel ? { model: transcriptionModel } : {}), screen: looked, ...(looked && screen?.model ? { vision: screen.model } : {}) }
        const kept = before?.screenIndex
        await library().updateSidecar(fileId, sidecar => ({ ...sidecar, transcript: done.text, ...(done.recording ? { recording: { ...done.recording, ...(!done.recording.screenIndex && kept ? { screenIndex: kept } : {}), heard } } : {}) }))
        const fresh = library().files.find(file => file.id === fileId) ?? meta
        const polishing = polishSessions.get(done)
        await library().saveContent(fileId, done.text, {
          ...(fresh.name === recordingName(origin.name) && resolved.title !== meta.name ? { name: resolved.title } : {}),
          ...(polishing ? { generation: generationMeta(polishing, resolved, done.stages) } : {}),
        })
        closeJob(job.id, 'done', 'Transcrição pronta.')
      } catch (error) {
        const cancelled = error instanceof Cancelled || controller.signal.aborted
        closeJob(job.id, cancelled ? 'cancelled' : 'error', cancelled ? 'Cancelado por você.' : 'A transcrição não saiu.', cancelled ? null : failureText(error))
      }
    },

    acceptCourse: async (proposal, folderId) => {
      set(state => ({ proposals: state.proposals.filter(item => item !== proposal) }))
      const { analysis, resolved } = proposal
      // a link or a text stays in each lesson, with no entrada
      const kept = keptSource(proposal.request, resolved)
      const entry = kept ? null : await sourceEntry(proposal.request, resolved)
      // T193: "Registro e arquivo" that could not keep the file says so, in Gerações (it stayed "Só o registro" without a word)
      await keepSource(proposal.request, resolved, entry, null).catch(error => get().trackTask(`Guardar a fonte: ${entry?.name ?? proposal.analysis.name}`, entry?.id).fail(`A fonte não foi guardada: ${failureText(error).replace(/^A aula não foi gerada porque a fonte não pôde ser guardada: /, '')}`))
      // a course is a new folder: one of the same name already there stays as it is, and this one gets " (2)" (FR-021)
      const root = await library().createFolder(
        {
          name: analysis.name || 'Aulas',
          parentId: folderId,
          isCourse: true,
          courseOrigin: resolved.origin.url ?? resolved.origin.name,
          courseDescription: analysis.description,
          courseMaterial: resolved.content,
        },
        'number',
      )
      const firstModule: FileMeta[] = []
      for (const [index, module] of analysis.modules.entries()) {
        const parent = module.lessons.length ? await library().createFolder({ name: module.title, parentId: root.id, position: index }, 'number') : root
        const plans = module.lessons.length ? module.lessons : [module]
        const created: FileMeta[] = []
        for (const [position, plan] of plans.entries()) {
          created.push(
            await library().createFile(
              { name: plan.title, type: 'class', folderId: parent.id, description: plan.covers, pendingExcerpt: plan.excerpt || null, status: 'pending', position: module.lessons.length ? position : index, parentFileId: entry?.id ?? null, ...(kept ?? { origin: entry ? noteOrigin(resolved.origin, entry) : null }), ...(proposal.request.prompt.trim() ? { made: choiceOf('aula', proposal.request.models?.write, instructionOf(proposal.request.prompt)) } : {}) },
              '',
            ),
          )
        }
        if (index === 0) firstModule.push(...created)
      }
      for (const file of firstModule) void get().generatePending(file.id, proposal.request.models?.write)
      return root.id
    },

    declineCourse: async proposal => {
      set(state => ({ proposals: state.proposals.filter(item => item !== proposal) }))
      const meta = await createForRequest(proposal.request, proposal.resolved, 'lesson')
      void runOnFile(meta, 'lesson', proposal.resolved.content, proposal.resolved, 'Aula', proposal.resolved.origin.url ?? proposal.resolved.origin.name, undefined, undefined, proposal.request.models?.write, false, undefined, proposal.request.prompt)
      return meta.id
    },

    generatePending: async (fileId, model, instruction) => {
      const pending = pendingOf(fileId, model, instruction)
      if (!pending) return
      // from the click until its job opens (the choice written to the note in the Drive) the app is held in the window
      const { generation } = await blocking(pending.title, pending.start, { phase: 'Preparando' })
      await generation
    },

    generateSecondTab: async (fileId, agent, model, instruction) => {
      const meta = library().files.find(file => file.id === fileId)
      if (!meta || get().jobs.some(job => job.fileId === fileId && job.status === 'running')) return
      // from the click until its job opens (the note read, the choice written in the Drive) the app is held in the window
      const started = await blocking(
        `${AGENT_LABEL[agent]}: ${meta.name}`,
        async () => {
          const recording = (await library().openFile(fileId)).sidecar.recording
          if (!recording) return null
          const made = choiceOf(AGENT_USE[agent], model, instructionOf(instruction))
          await library().updateFile(fileId, { type: FILE_TYPE[agent], made })
          return { generation: runOnFile({ ...meta, type: FILE_TYPE[agent], made }, agent, `${CONTENT_HEADER}${transcriptText(recording)}`, null, AGENT_LABEL[agent], meta.origin?.name ?? meta.name, undefined, undefined, model, false, undefined, instruction) }
        },
        { phase: 'Preparando' },
      )
      await started?.generation
    },

    generateFromNote: async (fileId, agent, model, place = 'home', instruction, analyze, steps) => {
      const source = library().files.find(file => file.id === fileId)
      if (!source) return null
      // from here to the real job, a "Preparando" line shows that the click worked
      const prep = preparing(`${AGENT_LABEL[agent]}: ${source.name}`, fileId)
      try {
        // a YouTube entrada is a video seen by its link
        const kind: NoteMedia = isYoutube(source) ? 'video' : mediaOf(source)
        const asked = analysisOf(kind, analyze)
        let media: MediaParts | null
        try {
          media = isYoutube(source) ? await youtubeMedia(AGENT_USE[agent], model, asked, source.origin!.url!) : await entryMedia(AGENT_USE[agent], model, asked, keptMedia(source), () => mediaFileOf(source))
        } catch (error) {
          prep.refuse('A geração não começou.', error)
          return null
        }
        if (prep.stopped()) return null
        const needsText = !media || asked === 'ambos'
        // the transcription is needed and missing: made first, and it stays in the entrada
        const before = (await library().openFile(fileId)).sidecar
        // the transcription made first follows the window (T188): "Só a transcrição" never reads the screen, "quadros" reads it or stops before spending
        if (needsText && keptMedia(source) && !before.recording?.blocks.length && !before.transcript?.trim()) await prep.around(() => get().transcribeNote(fileId, undefined, undefined, undefined, screenFor(asked, steps?.video)))
        if (prep.stopped()) return null
        const { content, sidecar } = await library().openFile(fileId)
        const recording = sidecar.recording?.blocks.length ? sidecar.recording : undefined
        const held = recording ? transcriptText(recording) : content || (sidecar.transcript ?? '')
        const material = needsText && !held.trim() ? await prep.around(() => readEntrySource(source, `${AGENT_LABEL[agent]}: ${source.name}`)) : `${CONTENT_HEADER}${held}`
        if (material === null || prep.stopped()) return null
        const parts = asked === 'ambos' ? withMaterial(media, material) : (media ?? undefined)
        // step by step (T177): the screen of the video read with the models of the steps; the Escrita is the note's model
        const chosen: AtaModels = { model: model || uidFor(aiConfigOf(library().index.settings), AGENT_USE[agent]) || null, ...steps }
        const look = kind === 'video' && asked === 'quadros' && !isYoutube(source) ? lookAtVideo(() => mediaFileOf(source), recording, chosen, meetingStart(source), markedSourceFor(fileId, recording)) : undefined
        const made = choiceOf(AGENT_USE[agent], model, { ...instructionOf(instruction), ...analyzedOf(kind, asked), ...(look ? { steps: stepsOf(chosen) } : {}) })
        if (typeof place === 'object' && 'replace' in place) {
          const meta = library().files.find(file => file.id === place.replace)
          if (!meta || get().jobs.some(job => job.fileId === meta.id && job.status === 'running')) return null
          await library().updateFile(meta.id, { made })
          // the note goes back now and is written after: the job page on the server waits for the writing (25/11)
          void inBackground(runOnFile(meta, agent, material, null, AGENT_LABEL[agent], source.name, undefined, recording, model, true, parts, instruction, look))
          return meta.id
        }
        const meta = await library().createFile(
          { name: `${AGENT_LABEL[agent]}: ${source.name}`, type: FILE_TYPE[agent], description: `gerado de ${source.name}`, folderId: await folderFor(source, place), parentFileId: source.id, status: 'generating', pendingExcerpt: material, origin: { input: 'text', name: source.name, storage: 'none' }, made },
          '',
        )
        void inBackground(runOnFile(meta, agent, material, null, AGENT_LABEL[agent], source.name, undefined, recording, model, false, parts, instruction, look))
        return meta.id
      } catch (error) {
        prep.refuse('A geração não começou.', error)
        return null
      } finally {
        // the writing job (opened in the same turn) takes the line's place
        prep.end()
      }
    },

    generateAta: async (fileId, parts, model, chosen, place = 'home', instruction, file, analyze) => {
      const source = library().files.find(file => file.id === fileId)
      const replaced = typeof place === 'object' && 'replace' in place ? library().files.find(file => file.id === place.replace) : undefined
      // The job shows in the note being replaced, else in the recording until the new note exists.
      const at = replaced?.id ?? fileId
      // a transcription running beside it no longer holds the Ata
      if (!source || !(model || chosenParts(parts).length) || get().jobs.some(job => job.fileId === at && job.status === 'running' && job.kind !== 'transcription')) return
      // from here to the real job, a "Preparando" line shows that the click worked
      const prep = preparing(`Ata: ${source.name}`, at)
      const asked = analysisOf(mediaOf(source), analyze)
      let media: MediaParts | null
      let heard: RecordingData | undefined
      try {
        media = await entryMedia('ata', chosen?.model, asked, Boolean(file) || keptMedia(source), async () => file ?? mediaFileOf(source))
        if (prep.stopped()) return
        const needsText = !media || asked === 'ambos'
        // the transcription is needed and missing: made first, and it stays in the entrada
        if (needsText && keptMedia(source) && !(await library().openFile(fileId)).sidecar.recording?.blocks.length) await prep.around(() => get().transcribeNote(fileId, undefined, undefined, undefined, screenFor(asked, chosen?.video)))
        if (prep.stopped()) return
        heard = (await library().openFile(fileId)).sidecar.recording
        if (needsText && !heard?.blocks.length) return
      } catch (error) {
        prep.refuse('A ata não saiu.', error)
        return
      } finally {
        // the real job opens in the same turn and takes the line's place
        prep.end()
      }
      const { job, controller } = openJob('generation', `Ata: ${source.name}`, at)
      const activityId = await library().startActivity({ kind: 'meeting', label: `Ata: ${source.name}`, origin: source.origin?.name ?? source.name, destination: replaced ? `nota "${replaced.name}"` : 'nota nova', fileId: at })
      const progress = (message: string) => patchJob(job.id, { message })
      const settings = library().index.settings
      const ai = appAi(settings, controller.signal, undefined, chosen)
      let frames: FrameSource | null = null
      try {
        if (media) {
          const session = sessionFor('ata', controller.signal, chosen?.model)
          const clock = new StageClock()
          progress('Escrevendo a ata direto da mídia')
          // the date and length the audio does not say (a model left alone invents them)
          const when = meetingStart(source).toLocaleString('pt-BR', { weekday: 'long', day: '2-digit', month: '2-digit', year: 'numeric', hour: '2-digit', minute: '2-digit' })
          const facts = { type: 'text', text: `Dados da reunião: ${when}${source.origin?.durationSeconds ? `, ${Math.round(source.origin.durationSeconds / 60)} min` : ''}.` }
          const sent = asked === 'ambos' ? withTranscript(media, transcriptText(heard!)) : media
          const raw = await clock.run('Ata direto da mídia', () => session.chat([...sent, facts], ataPrompt(model, parts, instruction)))
          if (!raw.trim()) throw new Error('A IA respondeu vazio.')
          return await saveAta({ markdown: ataDocument(raw, model), images: [], models: { write: modelOf(session.settings) }, stages: clock.stages })
        }
        // A video opens even without a vision model: the local OCR still reads the exact terms on screen
        if (mediaOf(source) === 'video' && asked === 'quadros') {
          // chosen ("Transcrição + quadros do vídeo"): checked first, and what keeps the screen from being read stops the Ata (T188);
          // with the screens the recording marked (T203), from their photos, without even fetching the video
          const marked = markedSourceFor(fileId, heard)
          if (!marked) progress('Abrindo o vídeo da gravação')
          const video = marked ? null : (file ?? (await mediaFileOf(source).catch(error => (controller.signal.aborted ? Promise.reject(error) : Promise.reject(unread(error))))))
          progress('Conferindo se dá para ler a tela do vídeo')
          frames = await openChosenScreen(video, chosen, controller.signal, marked)
        } else if (mediaOf(source) === 'video' && asked !== 'transcricao') {
          progress('Abrindo o vídeo da gravação')
          const video = file ?? (await mediaFileOf(source).catch(() => null))
          frames = video ? await openVideoFrames(video).catch(() => null) : null
        }
        // T193: with the screen chosen, the vision or the Contexto AI going down in the middle fails the Ata before it is written
        const done = await buildAta(
          { recording: heard!, parts, model, startedAt: meetingStart(source), instruction, onProgress: progress, ...(asked === 'quadros' ? { screen: 'required' as const } : {}) },
          { ai, frames, difference: signatureDifference, renderPrint: (image, marks, caption) => renderPrint(image, marks, caption) },
        ).catch(error => Promise.reject(error instanceof ScreenUnread ? unread(error) : error))
        if (done.recording !== heard) {
          await library().updateSidecar(fileId, sidecar => (sidecar.recording ? { ...sidecar, recording: { ...sidecar.recording, speakers: done.recording.speakers }, transcript: transcriptText({ ...sidecar.recording, speakers: done.recording.speakers }) } : sidecar))
          if (readsAsTranscript(source)) await library().saveContent(fileId, transcriptText(done.recording).trim())
        }
        return await saveAta(done)
      } catch (error) {
        const cancelled = error instanceof Cancelled || controller.signal.aborted
        closeJob(job.id, cancelled ? 'cancelled' : 'error', cancelled ? 'Cancelado por você.' : 'A ata não saiu.', cancelled ? null : failureText(error))
        await library().finishActivity(activityId, cancelled ? 'cancelled' : 'error', cancelled ? 'Cancelado por você.' : failureText(error))
      } finally {
        frames?.close?.()
      }

      async function saveAta(done: Pick<MeetingDocument, 'markdown' | 'images' | 'models' | 'costUsd' | 'stages'>): Promise<string> {
        progress('Salvando')
        const document: MeetingDocument = { id: newId(), kind: 'ata', parts: model ? [] : chosenParts(parts), ...(model ? { ataModel: { id: model, name: ATA_MODELS[model].name } } : {}), markdown: done.markdown, images: done.images, createdAt: new Date().toISOString(), models: done.models, ...(done.costUsd !== undefined ? { costUsd: done.costUsd } : {}), stages: done.stages }
        const made = choiceOf('ata', chosen?.model, { ...(!media && mediaOf(source!) === 'video' && asked !== 'transcricao' ? { steps: stepsOf(chosen) } : {}), ...(model ? { ataModel: model } : { parts: chosenParts(parts) }), ...instructionOf(instruction), ...analyzedOf(mediaOf(source!), asked) })
        const fresh = library().files.find(file => file.id === fileId) ?? source!
        const note =
          replaced ??
          (await library().createFile(
            { name: `Ata: ${fresh.name}`, type: 'meeting', description: `gerado de ${fresh.name}`, folderId: await folderFor(fresh, place as Placement), parentFileId: fileId, status: 'ready', origin: { input: 'text', name: fresh.name, storage: 'none' } },
            '',
          ))
        // The note is the Ata; its document keeps the prints and how it was made.
        await library().updateSidecar(note.id, sidecar => ({ ...sidecar, documents: [document] }))
        await library().saveContent(note.id, done.markdown, { made })
        patchJob(job.id, { fileId: note.id })
        closeJob(job.id, 'done', 'Pronta e salva na Biblioteca.')
        await library().finishActivity(activityId, 'done', 'Ata pronta.')
        return note.id
      }
    },

    suggestTags: fileId => suggestTagsFor(fileId),

    redoTranscript: async (fileId, instruction, model) => {
      const meta = library().files.find(file => file.id === fileId)
      if (!meta || get().jobs.some(job => job.fileId === fileId && job.status === 'running')) return
      const recording = (await library().openFile(fileId)).sidecar.recording
      if (!recording) return
      const { job, controller } = openJob('transcription', `Refazer a transcrição: ${meta.name}`, fileId)
      try {
        patchJob(job.id, { message: 'Refazendo a transcrição' })
        const session = sessionFor('estudo', controller.signal, model)
        const redone = await redoTranscript(recording, instruction, session, library().index.settings.transcription.terms ?? '')
        await library().updateSidecar(fileId, sidecar => ({ ...sidecar, recording: redone }))
        if (readsAsTranscript(meta)) await library().saveContent(fileId, transcriptText(redone).trim())
        closeJob(job.id, 'done', 'Transcrição refeita.')
      } catch (error) {
        const cancelled = error instanceof Cancelled || controller.signal.aborted
        closeJob(job.id, cancelled ? 'cancelled' : 'error', cancelled ? 'Cancelado por você.' : 'A transcrição não foi refeita.', cancelled ? null : failureText(error))
      }
    },

    generateRemaining: async (folderId, model, instruction) => {
      const { folders, files } = library()
      const pendings = remainingIn(folderId, folders, files).flatMap(file => pendingOf(file.id, model, instruction) ?? [])
      if (!pendings.length) return
      // one window for all, counting the lessons whose job already opened ("Preparando as aulas · 3 de 7")
      let opened = 0
      const started = await blocking(
        'Gerando as aulas que faltam',
        blocker =>
          Promise.all(
            pendings.map(async pending => {
              const started = await pending.start()
              blocker.progress({ done: ++opened })
              return started
            }),
          ),
        { phase: 'Preparando as aulas', total: pendings.length },
      )
      await Promise.all(started.map(item => item.generation))
    },

    regenerate: async fileId => {
      const meta = library().files.find(file => file.id === fileId)
      if (!meta) return
      if (meta.pendingExcerpt || (meta.status === 'pending' && !meta.origin)) return get().generatePending(fileId)
      const { content } = await library().openFile(fileId)
      const prompt = meta.type === 'explanation' ? PROMPTS.EXPLANATION_PROMPT : meta.type === 'meeting' ? PROMPTS.MEETING_PROMPT : PROMPTS.LESSON_PROMPT
      await runOnFile(meta, meta.type === 'explanation' ? 'explanation' : 'lesson', `# ${meta.name}\n\n${content}`, null, 'Nova versão', meta.name, prompt)
    },

    explainSelection: async (fileId, excerpt, prompt, mode, model, place) => {
      const source = library().files.find(file => file.id === fileId)
      if (!source) throw new Error('Arquivo de origem não encontrado.')
      const { content } = await library().openFile(fileId)
      // the model and the question stay with the explanation, for "Gerar de novo"
      const made = choiceOf('explicacao', model, instructionOf(prompt))
      const replaced = typeof place === 'object' && 'replace' in place ? library().files.find(file => file.id === place.replace) : undefined
      let folderId: string | null = null
      if (typeof place === 'object' && 'folderId' in place) folderId = place.folderId
      else if (place === 'home') folderId = await folderFor(source, 'home')
      else if (mode === 'context') {
        folderId = source.folderId
        if (!folderId) {
          const home = await library().createFolder({ name: source.name })
          await library().updateFile(source.id, { folderId: home.id })
          folderId = home.id
        }
      }
      if (replaced) await library().updateFile(replaced.id, { made })
      const meta =
        replaced ??
        (await library().createFile(
          { name: `${AGENT_LABEL.explanation}: ${selectionTitle(excerpt)}`, type: 'explanation', description: source.name, folderId, parentFileId: source.id, sourceExcerpt: excerpt, status: 'generating', origin: { input: 'text', name: `trecho de "${source.name}"`, storage: 'none' }, made },
          '',
        ))
      const input = selectionInput(source, content, library().files, excerpt, prompt, mode)
      // the note goes back now and is written after (the person goes on reading): the job page on the server waits for the writing and
      // its name (25/11: "Explicação: handshake" was never written)
      void inBackground(
        (async () => {
          await runOnFile(meta, 'explanation', input, null, 'Explicação', `trecho de "${source.name}"`, undefined, undefined, model, true)
          const saved = useLibraryStore.getState().opened[meta.id]?.content
          // replaced: the same name, the text new
          if (saved && !replaced) await library().updateFile(meta.id, { name: `${AGENT_LABEL.explanation}: ${explanationName(saved, excerpt)}` })
        })(),
      )
      return meta.id
    },

    generateFromSelection: async (fileId, excerpt, agent, model, place, instruction = '', analyze) => {
      const note = library().files.find(file => file.id === fileId)
      if (!note) return null
      const folderId = place ? place.folderId : note.folderId
      const url = linkIn(excerpt)
      if (url && youtubeId(url)) {
        // the video is an entrada of its own, inside the note; the new note is born of it, as from any YouTube entrada
        const origin: SourceMeta = { input: 'youtube', name: '', url, storage: 'none' }
        const key = sourceKey(origin)
        const known = library().files.find(file => isSourceNote(file) && !file.deletedAt && file.parentFileId === note.id && file.origin && sourceKey(file.origin) === key)
        // from the click until the "Preparando" line of the new note opens (the title read, the entrada made) the app is held in the window
        const started = await blocking(
          `${AGENT_LABEL[agent]}: ${url}`,
          async blocker => {
            const title = known ? known.name : await youtubeTitle(url)
            blocker.progress({ phase: 'Preparando' })
            const entry = known ?? (await library().createFile({ name: title, kept: 'registro', type: 'video', description: url, folderId, parentFileId: note.id, status: 'ready', origin: { ...origin, name: title } }, ''))
            return { generation: get().generateFromNote(entry.id, agent, model, { folderId }, instruction, analyze) }
          },
          { phase: 'Lendo o título do vídeo' },
        )
        return started.generation
      }
      const input: ContentInput = url ? { kind: 'link', url } : { kind: 'text', text: excerpt }
      const passage = `trecho de "${note.name}"`
      // a link's page is read; a passage is the material as it is
      const resolved = url
        ? await readInput(note.id, `${AGENT_LABEL[agent]}: ${url}`, input)
        : { content: `${CONTENT_HEADER}${excerpt.trim()}`, title: selectionTitle(excerpt), description: passage, origin: { input: 'text' as const, name: passage, sizeBytes: new Blob([excerpt.trim()]).size, mime: 'text/plain', storage: 'none' as const }, transcription: null }
      if (!resolved) return null
      // from here until its job opens (the new note made in the Drive) the app is held in the window
      return blocking(
        `${AGENT_LABEL[agent]}: ${resolved.title}`,
        async () => {
          const meta = await library().createFile(
            {
              name: `${AGENT_LABEL[agent]}: ${resolved.title}`,
              type: FILE_TYPE[agent],
              description: `gerado de ${note.name}`,
              folderId,
              parentFileId: note.id,
              status: 'generating',
              pendingExcerpt: resolved.content,
              origin: { ...resolved.origin },
              source: noteSourceOf(input, resolved, nowIso()),
              made: choiceOf(AGENT_USE[agent], model, instructionOf(instruction)),
            },
            '',
          )
          void inBackground(runOnFile(meta, agent, resolved.content, resolved, AGENT_LABEL[agent], url ?? passage, undefined, undefined, model, false, undefined, instruction))
          return meta.id
        },
        { phase: 'Preparando' },
      )
    },

    turnIntoEntry: fileId => {
      const running = turning.get(fileId)
      if (running) return running
      const turn = (async (): Promise<string | null> => {
        const note = library().files.find(file => file.id === fileId)
        const origin = note && entryOriginOf(note)
        if (!note?.source || !origin) return null
        const made = entryOfSource(library().files, note)
        if (made) return made.id
        // as Novo conteúdo made it: the entrada of the same source already in the library, or a new one ("Só o registro")
        const key = sourceKey(origin)
        const text = note.source.kind === 'text' ? (note.source.text ?? '').trim() : ''
        const entry =
          library().files.find(file => isSourceNote(file) && !file.deletedAt && file.origin && sourceKey(file.origin) === key) ??
          (await library().createFile(
            {
              name: text ? note.source.title || 'Texto colado' : origin.name,
              kept: 'registro',
              type: sourceTypeOf(origin),
              description: note.source.kind === 'link' ? (note.source.url ?? '') : origin.name,
              folderId: note.folderId,
              // a note born of another: the entrada stays inside that one
              parentFileId: note.parentFileId,
              status: 'ready',
              origin,
            },
            text,
          ))
        await library().updateFile(note.id, { parentFileId: entry.id })
        return entry.id
      })()
      turning.set(fileId, turn)
      return turn.finally(() => turning.delete(fileId))
    },

    explainGaps: async (target, notes, model) => {
      const source = target.fileId ? (library().files.find(file => file.id === target.fileId) ?? null) : null
      let folderId = target.folderId
      let context = ''
      if (source) {
        folderId = source.folderId
        if (!folderId) {
          const home = await library().createFolder({ name: source.name })
          await library().updateFile(source.id, { folderId: home.id })
          folderId = home.id
        }
        context = (await library().openFile(source.id)).content
      }
      const origin = source ? `diagnóstico da prova de "${source.name}"` : 'diagnóstico da prova da pasta'
      const ids: string[] = []
      for (const note of notes) {
        const meta = await library().createFile(
          { name: note.title, type: 'explanation', description: origin, folderId, parentFileId: source?.id ?? null, status: 'generating', origin: { input: 'text', name: origin, storage: 'none' } },
          '',
        )
        const input = source ? selectionInput(source, context, library().files, note.excerpt, '', 'context') : `Trecho selecionado:\n\n${note.excerpt}\n\nInstrução:\n\n${GAP_INSTRUCTION}`
        void runOnFile(meta, 'explanation', input, null, 'Explicação', origin, undefined, undefined, model)
        ids.push(meta.id)
      }
      return ids
    },

    createQuestions: async (fileId, wrong, model, instruction) => {
      const meta = library().files.find(file => file.id === fileId)
      if (!meta) return { count: 0, web: { found: 0, note: '' } }
      const { content } = await library().openFile(fileId)
      const { job, controller } = openJob('questions', wrong?.length ? `Reforço: ${meta.name}` : `Prova: ${meta.name}`, fileId)
      const activityId = await library().startActivity({ kind: 'exam', label: `${wrong?.length ? 'Reforço' : 'Prova'}: ${meta.name}`, origin: meta.name, destination: 'questões do próprio arquivo', fileId })
      try {
        patchJob(job.id, { message: 'Preparando as questões' })
        const session = sessionFor('prova', controller.signal, model)
        const { questions, web } = await generateQuestions(content, meta.name, meta.type, session, wrong, webTarget(), instruction)
        if (!questions.length) throw new Error('A IA não devolveu nenhuma questão válida. Tente de novo.')
        await library().setQuestions(fileId, questions.map(storedFromRaw), Boolean(wrong?.length))
        const done = `${questions.length} questões geradas. ${web.note}`
        closeJob(job.id, 'done', done)
        await library().finishActivity(activityId, 'done', done)
        return { count: questions.length, web }
      } catch (error) {
        const cancelled = controller.signal.aborted
        closeJob(job.id, cancelled ? 'cancelled' : 'error', cancelled ? 'Cancelado por você.' : 'A prova não saiu.', cancelled ? null : failureText(error))
        await library().finishActivity(activityId, cancelled ? 'cancelled' : 'error', failureText(error))
        throw error
      }
    },

    readingExam: async (content, title) => {
      const { job, controller } = openJob('questions', `Prova de leitura: ${title}`, null)
      try {
        const session = sessionFor('prova', controller.signal)
        const { questions } = await generateReadingExam(content, title, session)
        closeJob(job.id, 'done', `${questions.length} questões geradas.`)
        return questions.map(storedFromRaw)
      } catch (error) {
        closeJob(job.id, controller.signal.aborted ? 'cancelled' : 'error', 'A prova não saiu.', failureText(error))
        throw error
      }
    },

    generateArtifact: async ({ fileId, artifact, model, instruction = '', again, replace = false }) => {
      const words = ARTIFACT_WORDS[artifact]
      const title = `${words.label}: ${library().files.find(file => file.id === fileId)?.name ?? ''}`
      const said = instruction.trim()
      const retry: Overlay = {
        kind: 'generate-artifact',
        fileId,
        artifact,
        ...(again ? { again } : {}),
        prefill: { ...(model ? { model } : {}), ...(said ? { instruction: said } : {}), ...(again && replace ? { replace } : {}) },
      }
      // a new try of the same takes the failure before it off Gerações
      set(state => ({ jobs: state.jobs.filter(job => !(job.kind === 'artifact' && job.noteId === fileId && job.title === title && job.status === 'error')) }))
      const { job, controller } = openJob('artifact', title, null, { noteId: fileId, message: words.busy, retry })
      try {
        const { content, sidecar } = await library().openFile(fileId)
        const text = sidecar.recording?.blocks.length ? transcriptText(sidecar.recording) : content
        const before = again ? artifactsOf(sidecar).find(item => item.id === again && item.kind === artifact) : undefined
        const session = sessionFor(artifact, controller.signal, model)
        const made: GenerationChoice = { ...(model ? { model } : {}), ...(said ? { instruction: said } : {}), at: nowIso() }
        // "Substituir este": same name, unless it still has the placeholder
        const kept = replace && before && !before.provisionalName ? before.name : null
        let next: Artifact
        if (artifact === 'mapa') {
          const map = await generateMap(text, session, said)
          if (!map) throw new Error(words.empty)
          next = newMapArtifact({ name: kept ?? map.name, diagram: map.diagram, made })
        } else {
          const deck = await generateCards(text, session, said)
          if (!deck.cards.length) throw new Error(words.empty)
          next = newCardsArtifact({ name: kept ?? deck.name, cards: deck.cards, made })
        }
        if (controller.signal.aborted) throw new Cancelled()
        const saved = await library().saveArtifact(fileId, next, replace && before ? before.id : undefined)
        patchJob(job.id, { open: artifact === 'mapa' ? { kind: 'mindmap', fileId, artifactId: saved.id } : { kind: 'cards', fileId, deckId: saved.id } })
        closeJob(job.id, 'done', `Pronto: “${saved.name}”.`)
        return saved
      } catch (error) {
        const cancelled = controller.signal.aborted
        closeJob(job.id, cancelled ? 'cancelled' : 'error', cancelled ? 'Cancelado por você.' : words.failed, cancelled ? null : failureText(error))
        throw error
      }
    },

    trackTask: (title, fileId = null) => {
      const { job } = openJob('sync', title, fileId)
      return {
        update: (message, fraction) => patchJob(job.id, { message, fraction }),
        done: message => closeJob(job.id, 'done', message),
        fail: error => closeJob(job.id, 'error', 'Não terminou', error),
        drop: () => dropJob(job.id),
      }
    },
    cancel: jobId => {
      controllers.get(jobId)?.abort()
    },

    dismiss: jobId => set(state => ({ jobs: state.jobs.filter(job => job.id !== jobId) })),

    setLiveStream: (fileId, jobId, seq, markdown, meta) =>
      set(state => {
        const prev = state.liveSeq[fileId]
        if (prev && prev.jobId === jobId && seq <= prev.seq) return state
        const streamEnded = { ...state.streamEnded }
        delete streamEnded[fileId]
        return {
          live: { ...state.live, [fileId]: markdown },
          liveMeta: meta ? { ...state.liveMeta, [fileId]: meta } : state.liveMeta,
          liveSeq: { ...state.liveSeq, [fileId]: { jobId, seq } },
          streamEnded,
        }
      }),

    endLiveStream: (fileId, jobId, status, reason) =>
      set(state => {
        const prev = state.liveSeq[fileId]
        if (jobId && prev && prev.jobId && prev.jobId !== jobId) return state
        const hadPartial = state.live[fileId]
        const live = { ...state.live }
        const liveMeta = { ...state.liveMeta }
        const liveSeq = { ...state.liveSeq }
        const streamEnded = { ...state.streamEnded }
        delete live[fileId]
        delete liveMeta[fileId]
        delete liveSeq[fileId]
        if (status === 'failed' || status === 'cancelled') {
          streamEnded[fileId] = { status, reason, partial: hadPartial }
        } else {
          delete streamEnded[fileId]
        }
        return { live, liveMeta, liveSeq, streamEnded }
      }),

    setLiveTranscript: (fileId, jobId, seq, snap) =>
      set(state => {
        const prev = state.liveTranscriptSeq[fileId]
        if (prev && prev.jobId === jobId && seq <= prev.seq) return state
        const streamEnded = { ...state.streamEnded }
        delete streamEnded[fileId]
        return {
          liveTranscript: { ...state.liveTranscript, [fileId]: snap },
          liveTranscriptSeq: { ...state.liveTranscriptSeq, [fileId]: { jobId, seq } },
          streamEnded,
        }
      }),

    endLiveTranscript: (fileId, jobId, status, reason) =>
      set(state => {
        const prev = state.liveTranscriptSeq[fileId]
        if (jobId && prev && prev.jobId && prev.jobId !== jobId) return state
        const liveTranscript = { ...state.liveTranscript }
        const liveTranscriptSeq = { ...state.liveTranscriptSeq }
        const streamEnded = { ...state.streamEnded }
        delete liveTranscript[fileId]
        delete liveTranscriptSeq[fileId]
        if (status === 'failed' || status === 'cancelled') {
          streamEnded[fileId] = { status, reason }
        } else {
          delete streamEnded[fileId]
        }
        return { liveTranscript, liveTranscriptSeq, streamEnded }
      }),

    clearStreamEnded: fileId =>
      set(state => {
        if (!(fileId in state.streamEnded)) return state
        const streamEnded = { ...state.streamEnded }
        delete streamEnded[fileId]
        return { streamEnded }
      }),
  }
})

async function startNewContentOnAccount(asked: NewContentRequest, route: AccountRoute, onJob?: (jobId: string) => void): Promise<string | null> {
  const agent: Agent = asked.input.kind === 'topic' && asked.agent === 'lesson' ? 'explanation' : asked.agent
  const title = asked.name.trim() || route.title
  if (route.offline) {
    useJobsStore.getState().trackTask(title, null).fail(OFFLINE_APP_ON_MESSAGE)
    throw new Error(OFFLINE_APP_ON_MESSAGE)
  }

  const input = asked.input
  const file = input.kind === 'file' || input.kind === 'recording' ? input.file : null
  if (file && mediaOfFile(file) !== 'text') {
    let mediaFile = file
    if (asked.optimize && mediaOfFile(file) === 'video') {
      try {
        mediaFile = await blocking(
          'Convertendo o vídeo…',
          blocker => convertVideo(file, fraction => blocker.progress({ phase: 'Convertendo para o formato otimizado', done: Math.round(fraction * 100), total: 100 }), blocker.signal),
          { phase: 'Convertendo para o formato otimizado', total: 100 },
        )
      } catch (error) {
        useUiStore.getState().toast(`O vídeo não foi convertido: ${error instanceof NotConvertible ? error.message : failureText(error)}. Ele foi como estava.`)
      }
    }
    const level: KeepLevel =
      asked.keep ?? (asked.storage !== 'none' ? 'arquivo' : defaultKeep(input.kind, agent))
    const resolvedMime = uploadMimeOf(mediaFile)
    const durationSeconds = (await mediaDuration(mediaFile).catch(() => 0)) ?? 0
    const origin: SourceMeta = {
      input: input.kind === 'recording' ? 'recording' : 'file',
      name: mediaFile.name,
      sizeBytes: mediaFile.size,
      mime: resolvedMime,
      ...(durationSeconds ? { durationSeconds } : {}),
      storage: 'none',
    }
    const meta = await library().createFile(
      {
        name: asked.name.trim() || recordingName(mediaFile.name),
        kept: 'registro',
        type: sourceTypeOf(origin),
        description: asked.description.trim(),
        folderId: asked.folderId,
        status: 'ready',
        pendingExcerpt: null,
        origin,
      },
      '',
    )
    const storeOnly = agent === 'reading' && asked.transcribe === false
    let keptLocally = false
    if (level === 'arquivo' && asked.storage === 'none') {
      await keepLocalMedia(mediaFile, meta.id, durationSeconds)
      keptLocally = true
      await library().updateFile(meta.id, { kept: 'arquivo' })
    }
    let temporaryRef: string | null = null
    if (level === 'arquivo' && asked.storage === 'drive') {
      try {
        await blocking(
          'Guardando a mídia no App…',
          async blocker => {
            const stored = await library().repo!.putSource(meta.id, mediaFile, mediaFile.name, {
              onProgress: (doneBytes, totalBytes) => blocker.progress({ doneBytes, totalBytes }),
            })
            await library().updateFile(meta.id, {
              origin: { ...origin, storage: 'drive', storedFileId: stored.ref, expiresAt: null },
              kept: 'arquivo',
            })
          },
          { phase: storeOnly ? 'Enviando a mídia' : 'O que você pediu começa na conta depois do envio; depois, pode fechar a aba', doneBytes: 0, totalBytes: mediaFile.size },
        )
      } catch (error) {
        await library().deleteFileForever(meta.id).catch(() => undefined)
        throw error
      }
    } else if (!storeOnly) {
      // Server-side transcription/Ata/Aula needs the media in App storage while running; remove it once done when the user did not choose App storage.
      try {
        await blocking(
          'Enviando a mídia para processar…',
          async blocker => {
            const stored = await library().repo!.putSource(meta.id, mediaFile, mediaFile.name, {
              onProgress: (doneBytes, totalBytes) => blocker.progress({ doneBytes, totalBytes }),
            })
            temporaryRef = stored.ref
            await library().updateFile(meta.id, {
              origin: { ...origin, storage: 'drive', storedFileId: stored.ref, expiresAt: null },
            })
          },
          { phase: 'Enviando a mídia para o servidor processar', doneBytes: 0, totalBytes: mediaFile.size },
        )
      } catch (error) {
        if (!keptLocally) await library().deleteFileForever(meta.id).catch(() => undefined)
        throw error
      }
    }

    if (storeOnly) return meta.id

    const jobs = useJobsStore.getState()
    const cleanupTemporary = () => {
      if (!temporaryRef) return
      const ref = temporaryRef
      void library()
        .repo?.removeSource(ref)
        .then(() =>
          library().updateFile(meta.id, {
            origin: { ...origin, storage: 'none', storedFileId: undefined },
            kept: keptLocally ? 'arquivo' : 'registro',
          }),
        )
        .catch(() => undefined)
    }
    const place = { folderId: asked.folderId }
    if (agent === 'reading') {
      // Spec 012 (FR-008): "Só transcrever" on a video explicitly sets screen.read = false so Go does not block
      // on full screen indexing or invoke paid vision models.
      const transcribeScreen: ScreenChoice | undefined = mediaOfFile(mediaFile) === 'video' ? { read: false } : undefined
      let succeeded = true
      void jobs
        .transcribeNote(meta.id, undefined, asked.models?.transcription ?? null, asked.prompt, transcribeScreen)
        .catch(error => {
          succeeded = false
          jobs.trackTask(`Transcrição: ${meta.name}`, meta.id).fail(failureText(error))
        })
        .finally(() => {
          // Spec 012 (FR-004): preserve temporary media on recoverable failure so "Tentar de novo" works.
          if (succeeded) cleanupTemporary()
        })
      return meta.id
    }
    // When generating from media using transcription (default for audio, or video "quadros"/"transcricao"/"ambos"),
    // queue transcribeNote strictly BEFORE the generation job so the server always completes transcription first
    // and the generation analyzes that saved transcription.
    const needsTranscriptFirst = asked.analyze !== 'video'
    const screenChoice: ScreenChoice | undefined =
      mediaOfFile(mediaFile) === 'video'
        ? { read: asked.analyze !== 'transcricao', ...(asked.models?.steps?.video ? { model: asked.models.steps.video } : {}) }
        : undefined
    let allSucceeded = true
    let transcribePromise: Promise<unknown> = Promise.resolve()
    if (needsTranscriptFirst) {
      await waitForJobCreated('transcribeNote', meta.id, () => {
        transcribePromise = jobs
          .transcribeNote(meta.id, undefined, asked.models?.transcription ?? null, '', screenChoice)
          .catch(error => {
            allSucceeded = false
            jobs.trackTask(`Transcrição: ${meta.name}`, meta.id).fail(failureText(error))
          })
        return transcribePromise
      })
    }
    let generatePromise: Promise<unknown>
    if (agent === 'meeting') {
      const parts: AtaPart[] = asked.ataModel ? [] : asked.ataParts?.length ? asked.ataParts : ['resumo']
      const ai: AtaModels = { model: asked.models?.write || null, ...asked.models?.steps }
      generatePromise = jobs
        .generateAta(meta.id, parts, asked.ataModel, ai, place, asked.prompt, undefined, asked.analyze)
        .catch(error => {
          allSucceeded = false
          jobs.trackTask(`Ata: ${meta.name}`, meta.id).fail(failureText(error))
        })
    } else {
      const noteAgent: NoteAgent = agent === 'explanation' ? 'explanation' : 'lesson'
      const rawSteps = asked.models?.steps
      const stepModels: AtaStepModels | undefined = rawSteps
        ? {
            ...(rawSteps.video ? { video: rawSteps.video } : {}),
            ...(rawSteps.context ? { context: rawSteps.context } : {}),
            ...(rawSteps.write ? { write: rawSteps.write } : {}),
          }
        : undefined
      generatePromise = jobs
        .generateFromNote(meta.id, noteAgent, asked.models?.write || null, place, asked.prompt, asked.analyze, stepModels)
        .catch(error => {
          allSucceeded = false
          jobs.trackTask(`${AGENT_LABEL[noteAgent]}: ${meta.name}`, meta.id).fail(failureText(error))
        })
    }
    void Promise.allSettled([transcribePromise, generatePromise]).finally(() => {
      if (allSucceeded) cleanupTemporary()
    })
    return meta.id
  }

  let uploadId = ''
  let fileName = ''
  let mime = ''
  if (file) {
    fileName = file.name
    mime = uploadMimeOf(file)
    const uploaded = await blocking(
      'Enviando o arquivo…',
      blocker =>
        uploadMedia(
          { purpose: 'temp', item: '', media: newId(), file, name: file.name, mime },
          { onProgress: p => blocker.progress({ phase: 'Enviando o arquivo', doneBytes: p.sentBytes, totalBytes: p.totalBytes }) },
        ),
      { phase: 'Enviando o arquivo', doneBytes: 0, totalBytes: file.size },
    )
    uploadId = uploaded.upload
  }

  const payload = {
    agent,
    name: asked.name,
    description: asked.description,
    folderId: asked.folderId,
    prompt: asked.prompt,
    keep: asked.keep,
    storage: asked.storage,
    input: file ? { kind: 'file' } : asked.input,
    models: asked.models,
    ...(uploadId ? { uploadId, fileName, mime } : {}),
  }
  const result = await runOnAccount('startNewContent', [payload], route.fileId, title, {
    scope: route.scope,
    offline: route.offline,
    ...(uploadId ? { tempUploadId: uploadId } : {}),
    ...(onJob ? { onCreated: job => onJob(`conta:${job.id}`) } : {}),
  })
  return typeof result === 'string' ? result : null
}

// Spec 008 (FR-024): with the structure on, 100% of routed calls run in Go on the server with ZERO silent fallback to browser execution.
// Without the structure (appOn === false), they run in the browser as before.
{
  const here = useJobsStore.getState() as unknown as Record<string, (...args: unknown[]) => Promise<unknown>>
  const routed: Record<string, (...args: unknown[]) => Promise<unknown>> = {}
  for (const call of Object.keys(ROUTED_CALLS)) {
    const original = here[call]
    if (typeof original !== 'function') continue
    routed[call] = (...args: unknown[]) => {
      const route = routeOf(call, args)
      if (!route) return original(...args)
      if (call === 'startNewContent') return startNewContentOnAccount(args[0] as NewContentRequest, route, args[1] as ((jobId: string) => void) | undefined)
      return runOnAccount(call, args, route.fileId, route.title, { scope: route.scope, offline: route.offline })
    }
  }
  useJobsStore.setState(routed as unknown as Partial<JobsState>)
}
