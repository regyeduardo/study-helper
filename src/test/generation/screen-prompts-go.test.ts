import { readFileSync } from 'node:fs'
import { describe, expect, it } from 'vitest'
import { amongPrompt, TILES_PROMPT, WHO_PROMPT } from '@/lib/generation/speakers-from-tiles'

// T207 (FR-084): the Ata with the screen read in Go asks about the call's tiles with the browser's questions:
// api/internal/generate/screen_prompts.json is made from speakers-from-tiles.ts by scripts/screen-prompts-go.ts.

describe('as perguntas dos quadros da chamada no backend em Go', () => {
  it('são as mesmas do navegador', () => {
    const go = JSON.parse(readFileSync('api/internal/generate/screen_prompts.json', 'utf8'))
    expect(go.who).toBe(WHO_PROMPT)
    expect(go.tiles).toBe(TILES_PROMPT)
    const names = ['Natália Lenza', 'Bruno', 'Ana']
    expect(go.among.replaceAll('{{nomes_e}}', names.join(' e ')).replaceAll('{{nomes_ou}}', names.join(' | '))).toBe(amongPrompt(names))
  })
})
