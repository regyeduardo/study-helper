import { describe, expect, it, vi, beforeEach } from 'vitest'
import {
  clearStoredAuthTokens,
  consumeAuthCodeFromHash,
  getBearerToken,
  storeAuthTokens,
} from '@/controllers/api.controller'
import { playAt } from '@/components/reader/MediaPlayer'

describe('Spec 010 US4: iPhone Bearer auth, #auth_code exchange & iOS MediaPlayer', () => {
  beforeEach(() => {
    clearStoredAuthTokens()
    window.history.replaceState(null, '', '/')
  })

  it('consumeAuthCodeFromHash extracts #auth_code and immediately scrubs it from location hash', () => {
    window.history.replaceState(null, '', '/biblioteca#auth_code=tok_abc_123')
    const code = consumeAuthCodeFromHash()
    expect(code).toBe('tok_abc_123')
    expect(window.location.hash).toBe('')
    expect(window.location.pathname).toBe('/biblioteca')
  })

  it('stores and returns accessToken / deviceToken for Authorization Bearer and clears on logout', () => {
    storeAuthTokens({ deviceToken: 'dev-secret', accessToken: 'jwt-short', expiresIn: 300 })
    expect(getBearerToken()).toBe('jwt-short')
    clearStoredAuthTokens()
    expect(getBearerToken()).toBeNull()
  })

  it('playAt waits for loadedmetadata when readyState < 1 (iOS Safari seek safety)', () => {
    const listeners: Record<string, () => void> = {}
    const play = vi.fn().mockResolvedValue(undefined)
    const load = vi.fn()
    const fakeEl = {
      readyState: 0,
      networkState: 2, // NETWORK_LOADING (Safari iOS before metadata arrives)
      error: null,
      currentTime: 0,
      play,
      load,
      addEventListener: vi.fn((event: string, fn: () => void) => {
        listeners[event] = fn
      }),
    } as unknown as HTMLMediaElement

    playAt(fakeEl, 75)
    // Must NOT set currentTime or call play before metadata loads
    expect(fakeEl.currentTime).toBe(0)
    expect(play).not.toHaveBeenCalled()
    expect(listeners['loadedmetadata']).toBeTypeOf('function')

    // Once loadedmetadata fires, seeks to 75 and plays
    listeners['loadedmetadata']()
    expect(fakeEl.currentTime).toBe(75)
    expect(play).toHaveBeenCalledTimes(1)
  })
})
