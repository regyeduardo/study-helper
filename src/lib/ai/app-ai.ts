import type { AiConfig } from '@/types/domain'
import type { ModelCapability } from '@/controllers/api.controller'
import { create } from 'zustand'

import { env } from '@/lib/env'
import { PROVIDERS } from '@/lib/ai/providers'

/**
 * The app's AI (spec 006/008): with the structure on, the AI of every use is the one the administration chose for everyone, and
 * the browser NEVER falls back to personal keys or calls external AI providers directly — even before `/v1/ai/config` arrives
 * or when the server is unreachable (FR-005).
 */

/** Stands for the server's key: the server drops it and puts the real one. */
export const APP_KEY = 'app'

const EMPTY_APP_AI: AiConfig = { providers: [], models: [], defaults: {}, steps: {} }

interface AppAiState {
  /** Whether the app structure is currently enabled (governs isolation immediately, FR-005). */
  structureOn: boolean
  /** The AI everyone with the structure uses; null without the structure or before initial load completes. */
  config: AiConfig | null
  /** The providers with a key on the server. */
  providers: string[]
  /** Per-model input capabilities returned by GET /v1/ai/config (FR-013). */
  capabilities: Record<string, ModelCapability>
}

export const useAppAiStore = create<AppAiState>(() => ({ structureOn: false, config: null, providers: [], capabilities: {} }))

export function isAppAiActive(): boolean {
  const { structureOn, config } = useAppAiStore.getState()
  return structureOn || config !== null
}

export function appAiConfig(): AiConfig | null {
  const { structureOn, config } = useAppAiStore.getState()
  if (config) return config
  // Spec 008 (FR-005): while structure is on and config hasn't arrived yet, return an empty server config — NEVER fall back to user's personal keys.
  return structureOn ? EMPTY_APP_AI : null
}

export function appModelCapability(uid: string): ModelCapability | null {
  return useAppAiStore.getState().capabilities[uid] ?? null
}

/** The administration's choice, ready to use: only providers with a key on the server, each with the server's key. */
export function toAppConfig(raw: unknown, providers: string[]): AiConfig {
  const chosen = (raw && typeof raw === 'object' ? raw : {}) as Partial<AiConfig>
  // every provider with a key on the server is there by itself (one per kind); the ones chosen before keep their id
  const kept = providers.flatMap(type => {
    const before = (chosen.providers ?? []).find(provider => provider.type === type)
    const info = PROVIDERS.find(provider => provider.id === type)
    return info ? [before ?? { id: type, type: info.id, name: info.name, key: '', base: '' }] : []
  })
  const ids = new Set(kept.map(provider => provider.id))
  return {
    providers: kept.map(provider => ({ ...provider, key: APP_KEY, base: '' })),
    models: (chosen.models ?? []).filter(model => ids.has(model.pid)),
    defaults: chosen.defaults ?? {},
    steps: chosen.steps ?? {},
    ...(chosen.fallbacks ? { fallbacks: chosen.fallbacks } : {}),
  }
}

/** The administration saved in this tab: its own app AI follows at once, without waiting for the next minute. Off here, stays off. */
export function followAdminChoice(saved: AiConfig): void {
  const { config, providers } = useAppAiStore.getState()
  if (config) useAppAiStore.setState({ config: toAppConfig(saved, providers) })
}

/** What the server keeps of the administration's choice: never a key. */
export function fromAppConfig(config: AiConfig): AiConfig {
  return { ...config, providers: config.providers.map(provider => ({ ...provider, key: '', base: '' })) }
}

/** The address of each provider the app's AI can reach. */
const ORIGINS: [string, string][] = PROVIDERS.filter(provider => provider.baseUrl).map(provider => [provider.id, new URL(provider.baseUrl).origin])

let pendingLoad: Promise<void> | null = null

/** Wait for the initial `/v1/ai/config` load when the structure is on; throws clearly if the server is unavailable. */
export async function ensureAppAiReady(): Promise<void> {
  if (!isAppAiActive()) return
  if (useAppAiStore.getState().config) return
  if (pendingLoad) await pendingLoad
  if (!useAppAiStore.getState().config) {
    throw new Error('O servidor do app não respondeu para carregar a configuração de IA. Tente novamente em instantes.')
  }
}

/**
 * Every AI call goes through here. With the structure on (FR-005), external provider URLs NEVER go directly from the browser:
 * if `/v1/ai/config` hasn't arrived yet it waits or fails clearly instead of leaking to external providers.
 */
export async function aiFetch(input: string, init: RequestInit = {}): Promise<Response> {
  if (isAppAiActive()) {
    let url: URL | null = null
    try {
      url = new URL(input)
    } catch {
      url = null
    }
    const provider = url ? ORIGINS.find(([, origin]) => origin === url!.origin)?.[0] : undefined
    if (provider) {
      await ensureAppAiReady()
      const headers = new Headers(init.headers)
      for (const name of ['authorization', 'x-api-key', 'x-goog-api-key']) headers.delete(name)
      headers.set('X-Estudo', '1')
      url!.searchParams.delete('key')
      return fetch(`${env.apiUrl}/v1/ai/${provider}${url!.pathname}${url!.search}`, { ...init, headers, credentials: 'include', referrerPolicy: 'no-referrer' })
    }
    if (url && !input.startsWith(env.apiUrl)) {
      throw new Error('Com a estrutura do app ligada, o navegador não chama provedores externos diretamente.')
    }
  }
  return fetch(input, init)
}

let refresh: ReturnType<typeof setInterval> | null = null

/**
 * Follows the structure: on, sets `structureOn` synchronously (FR-005) and fetches `/v1/ai/config` every minute;
 * off, clears the server config so the person's own AI returns intact (006 FR-007).
 */
export function followAppAi(on: boolean): void {
  if (!on) {
    if (refresh) clearInterval(refresh)
    refresh = null
    pendingLoad = null
    useAppAiStore.setState({ structureOn: false, config: null, providers: [], capabilities: {} })
    return
  }
  useAppAiStore.setState({ structureOn: true })
  const read = async () => {
    const { appAi } = await import('@/controllers/api.controller')
    try {
      const answer = await appAi()
      useAppAiStore.setState({
        structureOn: true,
        config: toAppConfig(answer.uses, answer.providers),
        providers: answer.providers,
        capabilities: answer.capabilities ?? {},
      })
    } catch {
      // the server did not answer now: structureOn stays true so personal AI is never used; next minute tries again
    }
  }
  if (!refresh) {
    refresh = setInterval(() => void read(), 60_000)
    pendingLoad = read().finally(() => {
      pendingLoad = null
    })
  }
}

