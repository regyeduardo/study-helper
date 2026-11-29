import { useLibraryStore } from '@/stores/library'

/**
 * When a generation goes to the account (spec 007/008): with the structure on, generations run in Go on the server;
 * without the structure, they run on this device as before.
 */

type Pick = (args: unknown[]) => string | null
const first: Pick = args => (typeof args[0] === 'string' ? args[0] : null)

/** The calls that may go to the account, and the note each one starts from. */
export const ROUTED_CALLS: Record<string, Pick> = {
  generateFromNote: first,
  generateAta: first,
  generatePending: first,
  generateSecondTab: first,
  redoTranscript: first,
  transcribeNote: first,
  createQuestions: first,
  regenerate: first,
  suggestTags: first,
  explainSelection: first,
  generateFromSelection: first,
  generateArtifact: args => (args[0] && typeof args[0] === 'object' && typeof (args[0] as { fileId?: unknown }).fileId === 'string' ? (args[0] as { fileId: string }).fileId : null),
  // a course folder: its lessons are born in the App
  generateRemaining: () => null,
  // Spec 008 (FR-008, FR-012): Novo conteúdo e trabalhos auxiliares rodam 100% no servidor Go
  startNewContent: () => null,
  provisionalTitle: first,
  examDiagnosis: first,
  explainGaps: first,
  readingExam: first,
  acceptCourse: first,
  rejectCourse: first,
}

const LABELS: Record<string, string> = {
  generateFromNote: 'Gerando',
  generateAta: 'Ata',
  generatePending: 'Aula',
  generateSecondTab: 'Gerando',
  redoTranscript: 'Refazendo a transcrição',
  transcribeNote: 'Transcrição',
  createQuestions: 'Prova',
  regenerate: 'Gerando de novo',
  suggestTags: 'Etiquetas',
  explainSelection: 'Explicação',
  generateFromSelection: 'Gerando',
  generateArtifact: 'Mapa ou cartões',
  generateRemaining: 'Aulas do curso',
  startNewContent: 'Novo conteúdo',
  provisionalTitle: 'Título',
  examDiagnosis: 'Diagnóstico da Prova',
  explainGaps: 'Explicando lacunas',
  readingExam: 'Prova de leitura',
  acceptCourse: 'Criando aulas do curso',
  rejectCourse: 'Gerando explicação',
}

/** Spec 008 (FR-026): explicit offline notice when appOn === true; never queues silently or falls back to browser AI. */
export const OFFLINE_APP_ON_MESSAGE = 'Precisa de internet para gerar ou transcrever com a estrutura do app.'

export interface AccountRoute {
  fileId: string | null
  title: string
  scope: 'account' | 'local'
  offline?: boolean
}

/**
 * Spec 008 (FR-024, FR-026, FR-027):
 * - When `appOn === false`: returns `null` (runs locally in the browser as before).
 * - When `appOn === true`: routes 100% of calls (App, Google Drive AND Local notes) to the Go server — never returns `null` for silent fallback.
 * - When offline with `appOn === true`: returns `{ ..., offline: true }` so `runOnAccount` fails explicitly without queuing or local execution.
 */
export function routeOf(call: string, args: unknown[]): AccountRoute | null {
  const pick = ROUTED_CALLS[call]
  if (!pick) return null
  const library = useLibraryStore.getState()
  if (!library.appOn || library.sharedView) return null
  const offline = typeof navigator !== 'undefined' && navigator.onLine === false
  const fileId = pick(args)
  const label = LABELS[call] ?? 'Gerando'
  if (!fileId) return { fileId: null, title: label, scope: 'account', ...(offline ? { offline: true } : {}) }
  const repo = library.repo as { sideOf?: (id: string) => string | undefined } | null
  const meta = library.files.find(file => file.id === fileId)
  const side = repo?.sideOf?.(fileId) ?? meta?.place ?? 'app'
  const scope: 'account' | 'local' = side === 'local' ? 'local' : 'account'
  const title = meta ? `${label} · ${meta.name}` : label
  return { fileId, title, scope, ...(offline ? { offline: true } : {}) }
}
