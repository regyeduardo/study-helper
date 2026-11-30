import { env } from '@/lib/env'

/** The account as the backend tells it (`GET /v1/me`, spec 003, contracts/api-conta.md, names in English). */
export interface ServerUser {
  id: string
  email: string
  name: string | null
  photoUrl: string | null
  status: 'no-code' | 'enabled' | 'revoked'
  appEnabled: boolean
  admin: boolean
  deleteAt: string | null
  hasPassword: boolean
  hasGoogle: boolean
  /** Spec 008 (FR-002): true when the server holds a valid Google Drive refresh token. */
  hasGoogleDrive?: boolean
  /** Spec 008 (FR-002): true for Google accounts that need a one-time reconnection through the server. */
  driveReconnectRequired?: boolean
  /** Spec 008 (FR-017): when the Drive index was migrated to the server. */
  driveIndexMigratedAt?: string | null
  /** When the person's hierarchy was taken to the account (spec 005, R8); null or absent = still the way of before. */
  hierarchyAt?: string | null
}

export interface ServerMe {
  user: ServerUser
  requireCode: boolean
  device: { id: string; name: string }
  space: { notes: number; media: number; shares?: number; reserved: number; limit: number; warnAt: number }
}

export interface ModelCapability {
  text: boolean
  image: boolean
  audio: boolean
  video: boolean
  pdf: boolean
}

export interface ServerDevice {
  id: string
  name: string
  seenAt: string
  current: boolean
}

export interface PromoCode {
  id: string
  code: string
  maxUses: number
  uses: number
  validUntil: string
  madeFor: string
  status: 'active' | 'used-up' | 'expired' | 'canceled'
  createdAt: string
  accounts: { id: string; name: string; email: string; usedAt: string }[]
}

export interface AdminAccount {
  id: string
  name: string
  email: string
  status: ServerUser['status']
  appEnabled: boolean
  enabledAt: string | null
  deleteAt: string | null
  code: string | null
  seenAt: string | null
  space: { notes: number; media: number; limit: number }
  /** Spec 007 (FR-055): the jobs of generating now and ended in the last 30 days, and the use of the app's AI in the last 30 days. */
  jobs?: { running: number; queued: number; done: number; failed: number }
  ai?: { calls: number; inputTokens: number; outputTokens: number; cachedInputTokens?: number; costUsd?: number }
}

export interface RecommendedFallback {
  provider: string
  model: string
  name: string
}

export interface NoteStreamSnapshot {
  active: boolean
  streamType?: 'note' | 'transcript'
  fileId?: string
  jobId?: string
  kind?: string
  seq?: number
  phase?: string
  doneParts?: number
  totalParts?: number
  markdown?: string
  blocks?: { speaker: string; start: number; end: number; text: string }[]
  speakers?: Record<string, { id: string; name: string }>
}

export interface AdminMetricsSummary {
  totalCalls: number
  totalJobs: number
  successRate: number
  avgDurationMs: number
  p95DurationMs: number
  avgTtftMs: number | null
  fallbackCount: number
  fallbackRate: number
  truncationCount: number
  degradedCount: number
  failedCount: number
  totalInputTokens: number
  totalOutputTokens: number
  totalCachedInputTokens: number
  cacheReuseRate: number
  totalCostUsd: number
}

export interface AdminMetricsByKind {
  jobKind: string
  jobs: number
  calls: number
  successRate: number
  avgDurationMs: number
  p95DurationMs: number
  avgTtftMs: number | null
  fallbackCount: number
  degradedCount: number
  cacheReuseRate: number
  costUsd: number
}

export interface AdminMetricsByStage {
  jobKind: string
  stage: string
  calls: number
  successRate: number
  avgDurationMs: number
  p95DurationMs: number
  avgAttempts: number
  fallbackCount: number
  truncationCount: number
  cacheReuseRate: number
  costUsd: number
}

export interface AdminMetricsByModel {
  provider: string
  model: string
  calls: number
  successRate: number
  avgDurationMs: number
  p95DurationMs: number
  avgTtftMs: number | null
  fallbackCount: number
  cacheReuseRate: number
  costUsd: number
}

export interface AdminMetricsRecentJob {
  jobId: string
  jobKind: string
  userEmail: string
  status: 'ok' | 'degraded' | 'failed'
  stagesCount: number
  totalDurationMs: number
  ttftMs: number | null
  totalAttempts: number
  usedFallback: boolean
  degradedEvents: string[]
  inputTokens: number
  outputTokens: number
  cachedInputTokens: number
  costUsd: number
  models: string[]
  createdAt: string
}

export interface AdminMetricsResponse {
  window: '24h' | '7d' | '30d'
  from: string
  to: string
  summary: AdminMetricsSummary
  byKind: AdminMetricsByKind[]
  byStage: AdminMetricsByStage[]
  byModel: AdminMetricsByModel[]
  recentJobs: AdminMetricsRecentJob[]
}

export interface AdminJobMetricStep {
  id: string
  stage: string
  useName: string
  provider: string
  model: string
  isFallback: boolean
  fallbackFromModel: string | null
  fallbackReason: string | null
  status: 'ok' | 'degraded' | 'failed'
  finishReason: string | null
  attempts: number
  durationMs: number
  ttftMs: number | null
  inputTokens: number
  outputTokens: number
  cachedInputTokens: number
  reasoningTokens: number
  costUsd: number | null
  costEstimated: boolean
  degradationEvents: string[]
  errorCode: string | null
  errorMessage: string | null
  createdAt: string
}

export interface AdminJobMetricsResponse {
  jobId: string
  steps: AdminJobMetricStep[]
}

/** A refusal of the backend: the code and its data; the app writes the sentence (`apiMessage`). */
export class ApiError extends Error {
  constructor(
    readonly status: number,
    readonly code: string,
    readonly data: Record<string, unknown> = {},
  ) {
    super(code)
    this.name = 'ApiError'
  }
}

const DEVICE_TOKEN_KEY = 'study-helper-device-token'
let memAccessToken: string | null = null
let memAccessExpAt = 0

export interface AuthExchangeResult {
  deviceToken: string
  accessToken: string
  expiresIn: number
}

export function isStandaloneMode(): boolean {
  if (typeof window === 'undefined') return false
  const nav = window.navigator as Navigator & { standalone?: boolean }
  return Boolean(nav.standalone) || Boolean(window.matchMedia?.('(display-mode: standalone)')?.matches)
}

export function storeAuthTokens(tokens: AuthExchangeResult): void {
  memAccessToken = tokens.accessToken
  memAccessExpAt = Date.now() + Math.max(30, (tokens.expiresIn || 300) - 15) * 1000
  try {
    localStorage.setItem(DEVICE_TOKEN_KEY, tokens.deviceToken)
  } catch {
    // Private browsing or disabled storage: keep in-memory token for this session
  }
}

export function clearStoredAuthTokens(): void {
  memAccessToken = null
  memAccessExpAt = 0
  try {
    localStorage.removeItem(DEVICE_TOKEN_KEY)
  } catch {
    // ignore
  }
}

function readDeviceToken(): string | null {
  try {
    return localStorage.getItem(DEVICE_TOKEN_KEY)
  } catch {
    return null
  }
}

export function getBearerToken(preferDevice = false): string | null {
  if (!preferDevice && memAccessToken && Date.now() < memAccessExpAt) return memAccessToken
  return readDeviceToken() ?? memAccessToken
}

/** Extracts #auth_code=... from the URL fragment and immediately cleans the URL via history.replaceState (FR-013). */
export function consumeAuthCodeFromHash(): string | null {
  if (typeof window === 'undefined') return null
  const hash = window.location.hash
  if (!hash || !hash.includes('auth_code=')) return null
  const params = new URLSearchParams(hash.replace(/^#/, ''))
  const code = params.get('auth_code')
  if (!code) return null
  params.delete('auth_code')
  const rest = params.toString()
  const cleanUrl = `${window.location.pathname}${window.location.search}${rest ? `#${rest}` : ''}`
  try {
    window.history.replaceState(window.history.state, '', cleanUrl)
  } catch {
    // ignore
  }
  return code
}

async function request<T>(method: string, path: string, body?: unknown, preferDevice = false): Promise<T> {
  const headers: Record<string, string> = {}
  if (method !== 'GET') headers['X-Estudo'] = '1'
  if (body !== undefined) headers['Content-Type'] = 'application/json'
  const bearer = getBearerToken(preferDevice)
  if (bearer) headers['Authorization'] = `Bearer ${bearer}`
  let response: Response
  try {
    response = await fetch(`${env.apiUrl}${path}`, { method, credentials: 'include', headers, body: body === undefined ? undefined : JSON.stringify(body) })
  } catch {
    throw new ApiError(0, 'offline')
  }
  const renewed = response.headers?.get?.('X-Estudo-Access-Token')
  if (renewed) {
    memAccessToken = renewed
    memAccessExpAt = Date.now() + 285_000
  }
  const answer = (await response.json().catch(() => ({}))) as Record<string, unknown>
  if (!response.ok) {
    // If short JWT expired/rejected and we hold a persistent deviceToken, retry once with deviceToken to renew seamlessly
    if (response.status === 401 && !preferDevice && memAccessToken && readDeviceToken()) {
      memAccessToken = null
      memAccessExpAt = 0
      return request<T>(method, path, body, true)
    }
    const { error, ...data } = answer
    throw new ApiError(response.status, typeof error === 'string' ? error : 'internal_error', data)
  }
  return answer as T
}

/** A call to the API with the session (spec 007: the jobs of the account use it too). */
export const apiCall = <T>(method: string, path: string, body?: unknown): Promise<T> => request<T>(method, path, body)

/** Who is signed in; null when nobody is. */
export async function getMe(): Promise<ServerMe | null> {
  try {
    return await request<ServerMe>('GET', '/v1/me')
  } catch (error) {
    if (error instanceof ApiError && error.code === 'no_session') return null
    throw error
  }
}

/** Where "Entrar com o Google" goes: the server does the sign-in and comes back to `returnTo`, a path of the app. */
export function googleSignInUrl(returnTo: string): string {
  const mode = isStandaloneMode() ? '&mode=standalone' : ''
  return `${env.apiUrl}/v1/auth/google/start?return_to=${encodeURIComponent(returnTo)}${mode}`
}

export async function exchangeAuthCode(code: string): Promise<AuthExchangeResult> {
  const res = await request<AuthExchangeResult>('POST', '/v1/auth/exchange', { code })
  storeAuthTokens(res)
  return res
}

export const requestLiveTicket = () => request<{ ticket: string }>('POST', '/v1/live/ticket').then(r => r.ticket)
export const requestMediaTicket = (fileId: string) =>
  request<{ ticket: string; expiresAt: string }>('POST', `/v1/media/${encodeURIComponent(fileId)}/ticket`)

export const loginWithPassword = (email: string, password: string) => request<{ user: { id: string; email: string } }>('POST', '/v1/auth/password/login', { email, password })
export const registerWithPassword = (email: string, password: string, name: string) =>
  request<{ user: { id: string; email: string } }>('POST', '/v1/auth/password/register', { email, password, name })
export const logout = async () => {
  try {
    return await request<{ ok: true }>('POST', '/v1/auth/logout')
  } finally {
    clearStoredAuthTokens()
  }
}
/** Opens the server session with the Google access token the app already holds (no second sign-in screen). */
export const loginWithGoogleToken = (accessToken: string) => request<{ ok: true }>('POST', '/v1/auth/google/token', { accessToken })

export const redeemCode = (code: string) => request<{ status: 'enabled'; alreadyEnabled?: boolean }>('POST', '/v1/code/use', { code })
export const setStructure = (on: boolean) => request<{ appEnabled: boolean }>('POST', '/v1/structure', { on })

export const listDevices = () => request<{ devices: ServerDevice[] }>('GET', '/v1/devices').then(answer => answer.devices)
export const renameDevice = (id: string, name: string) => request<{ ok: true }>('PATCH', `/v1/devices/${encodeURIComponent(id)}`, { name })
export const signOutDevice = (id: string) => request<{ ok: true }>('DELETE', `/v1/devices/${encodeURIComponent(id)}`)

export const adminCodes = () => request<{ codes: PromoCode[] }>('GET', '/v1/admin/codes').then(answer => answer.codes)
export const adminCreateCode = (options: { maxUses?: number; validUntil?: string; madeFor?: string } = {}) => request<PromoCode>('POST', '/v1/admin/codes', options)
export const adminCancelCode = (id: string) => request<{ ok: true }>('POST', `/v1/admin/codes/${encodeURIComponent(id)}/cancel`)
export const adminAccounts = () => request<{ accounts: AdminAccount[] }>('GET', '/v1/admin/accounts').then(answer => answer.accounts)
export const adminRevoke = (id: string) => request<{ deleteAt: string }>('POST', `/v1/admin/accounts/${encodeURIComponent(id)}/revoke`)
export const adminSettings = () => request<{ requireCode: boolean }>('GET', '/v1/admin/settings')
export const adminSetSettings = (requireCode: boolean) => request<{ requireCode: boolean }>('PUT', '/v1/admin/settings', { requireCode })
/** Spec 006/008: the app's AI for a person with the structure on (never a key), including per-model capabilities (FR-013). */
export const appAi = () => request<{ providers: string[]; uses: unknown; capabilities?: Record<string, ModelCapability> }>('GET', '/v1/ai/config')
export const adminAi = () =>
  request<{
    providers: string[]
    known: string[]
    uses: unknown
    capabilities?: Record<string, ModelCapability>
    recommendedFallbacks?: Record<string, RecommendedFallback[]>
    catalogStatus?: Record<string, unknown>
  }>('GET', '/v1/admin/ai')
export const adminSetAi = (uses: unknown) => request<{ uses: unknown }>('PUT', '/v1/admin/ai', { uses })
export const adminRefreshCatalog = () => request<{ catalogStatus: Record<string, unknown> }>('POST', '/v1/admin/ai/refresh-catalog')
export const adminMetrics = (params: { window?: '24h' | '7d' | '30d'; kind?: string; model?: string; provider?: string; onlyFallback?: boolean; onlyDegraded?: boolean; limit?: number } = {}) => {
  const sp = new URLSearchParams()
  if (params.window) sp.set('window', params.window)
  if (params.kind) sp.set('kind', params.kind)
  if (params.model) sp.set('model', params.model)
  if (params.provider) sp.set('provider', params.provider)
  if (params.onlyFallback) sp.set('onlyFallback', '1')
  if (params.onlyDegraded) sp.set('onlyDegraded', '1')
  if (params.limit) sp.set('limit', String(params.limit))
  const qs = sp.toString()
  return request<AdminMetricsResponse>('GET', `/v1/admin/metrics${qs ? `?${qs}` : ''}`)
}
export const adminJobMetrics = (jobId: string) => request<AdminJobMetricsResponse>('GET', `/v1/admin/metrics/jobs/${encodeURIComponent(jobId)}`)
export const noteStream = (noteId: string) => request<NoteStreamSnapshot>('GET', `/v1/notes/${encodeURIComponent(noteId)}/stream`)

export interface YoutubeDelegateReply {
  ok: boolean
  source: 'extension' | 'browser'
  title?: string
  language?: string
  autoGenerated?: boolean
  content?: string
  errorCode?: string
  reason?: string
}

export const replyYoutubeDelegate = (reqId: string, body: YoutubeDelegateReply) =>
  request<{ accepted: boolean }>('POST', `/v1/sources/youtube/delegate/${encodeURIComponent(reqId)}`, { body })

/** Spec 008 (FR-011, FR-017, FR-021, FR-027): server REST endpoints for chats, moves, Drive migration/sync, and Local job ack. */
export interface ServerChatMessage {
  role: 'user' | 'assistant'
  content: string
}
export interface LocalNoteContext {
  name: string
  content: string
  map?: string
}
export const tutorChatApi = (noteId: string, messages: ServerChatMessage[], localNote?: LocalNoteContext) =>
  request<{ reply: string }>('POST', `/v1/notes/${encodeURIComponent(noteId)}/tutor`, { messages, localNote })
export const mapChatApi = (noteId: string, messages: ServerChatMessage[], options: { mapId?: string; mapSource?: string; localNote?: LocalNoteContext } = {}) =>
  request<{ reply: string }>('POST', `/v1/notes/${encodeURIComponent(noteId)}/map-chat`, { messages, ...options })
export const moveItemsApi = (itemIds: string[], target: 'app' | 'drive') =>
  request<{ id: string; state: string; title: string }>('POST', '/v1/moves', { itemIds, target })
export const migrateDriveIndexApi = () =>
  request<{ migrated: boolean; alreadyMigrated?: boolean; backupId?: string; migratedAt?: string }>('POST', '/v1/library/index/migrate-drive', {})
export const syncDriveApi = () =>
  request<{ imported: number; updated: number; seq: number }>('POST', '/v1/drive/sync', {})
export const ackJobApi = (jobId: string) =>
  request<{ acked: boolean }>('POST', `/v1/jobs/${encodeURIComponent(jobId)}/ack`, {})

function day(value: unknown): string {
  const date = new Date(String(value))
  if (Number.isNaN(date.getTime())) return ''
  return date.toLocaleDateString('pt-BR', { timeZone: 'UTC' })
}

function hour(value: unknown): string {
  const date = new Date(String(value))
  if (Number.isNaN(date.getTime())) return ''
  return date.toLocaleTimeString('pt-BR', { hour: '2-digit', minute: '2-digit' })
}

/** The sentence the person reads for each refusal (spec 003, história 1, cenários 5 a 8). */
export function apiMessage(error: unknown): string {
  if (!(error instanceof ApiError)) return error instanceof Error ? error.message : 'Não deu certo. Tente de novo.'
  switch (error.code) {
    case 'offline':
      return 'Não deu para falar com o servidor. Confira a internet e tente de novo.'
    case 'code_not_found':
      return 'Código não encontrado. Confira as letras e tente de novo.'
    case 'code_expired':
      return `Este código venceu em ${day(error.data.expiredAt)}. Peça um novo a quem te enviou.`
    case 'code_used_up':
      return 'Este código já foi usado por todas as pessoas que ele permite. Peça um novo a quem te enviou.'
    case 'code_canceled':
      return 'Este código foi cancelado. Peça um novo a quem te enviou.'
    case 'too_many_attempts':
      return `Muitas tentativas erradas. Tente de novo depois das ${hour(error.data.retryAfter)}.`
    case 'code_required':
      return 'Para usar a estrutura do app, digite o código que você recebeu.'
    case 'wrong_credentials':
      return 'E-mail ou senha errados.'
    case 'email_taken':
      return 'Já existe uma conta com este e-mail. Entre com ele.'
    case 'invalid_email':
      return 'Confira o e-mail.'
    case 'weak_password':
      return `A senha precisa de pelo menos ${Number(error.data.minLength) || 8} caracteres.`
    case 'no_session':
      return 'Entre na sua conta para continuar.'
    case 'access_revoked':
      return `O acesso desta conta foi retirado. Tudo será apagado em ${day(error.data.deleteAt)}.`
    default:
      return 'Não deu certo. Tente de novo.'
  }
}
