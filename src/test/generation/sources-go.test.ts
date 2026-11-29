import { readFileSync } from 'node:fs'
import { describe, expect, it } from 'vitest'

// T207 (FR-084): a YouTube link as video goes from the backend in Go with the same words as from the browser:
// api/internal/sources/youtube_prompts.json is made from youtube-video.ts by scripts/sources-go.ts. This test fails when they drift apart.

import { ASSISTIR, ASSISTIR_E_LER } from '@/lib/generation/youtube-video'

describe('o vídeo do YouTube pedido pelo backend em Go', () => {
  it('vai com as mesmas palavras do navegador', () => {
    expect(JSON.parse(readFileSync('api/internal/sources/youtube_prompts.json', 'utf8'))).toEqual({ ASSISTIR, ASSISTIR_E_LER })
  })
})
