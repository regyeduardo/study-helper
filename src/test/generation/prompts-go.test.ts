import { readFileSync } from 'node:fs'
import { describe, expect, it } from 'vitest'

// T204 (FR-084): the backend in Go asks the AI with the same instructions as the browser: api/internal/prompts/prompts.json is made from
// prompts.data.ts by scripts/prompts-go.py. This test fails when they drift apart (run the script after changing an instruction).

import { PROMPTS } from '@/lib/generation/prompts.data'
import * as ATA from '@/lib/generation/ata-prompts'
import { ATA_MODELS } from '@/lib/generation/ata'
import { MAX_AUDIO_BYTES, OUVIR, OUVIR_E_LER, PARTES, TAREFAS } from '@/lib/generation/from-media'

describe('as instruções da IA do backend em Go', () => {
  it('são as mesmas do navegador', () => {
    const go = JSON.parse(readFileSync('api/internal/prompts/prompts.json', 'utf8'))
    expect(go).toEqual(JSON.parse(JSON.stringify(PROMPTS)))
  })

  // T207: the Ata's own instructions and models, made by scripts/ata-prompts-go.ts
  it('as da Ata são as mesmas do navegador', () => {
    const go = JSON.parse(readFileSync('api/internal/generate/ata_prompts.json', 'utf8'))
    expect(go.prompts).toEqual(Object.fromEntries(Object.entries(ATA).filter(([, value]) => typeof value === 'string')))
    expect(go.models).toEqual(JSON.parse(JSON.stringify(ATA_MODELS)))
  })

  // T207: what the writer does with the media sent straight to it, made by scripts/media-prompts-go.ts
  it('as da mídia direto à IA são as mesmas do navegador', () => {
    const go = JSON.parse(readFileSync('api/internal/generate/media_prompts.json', 'utf8'))
    expect(go).toEqual({ prompts: { OUVIR, OUVIR_E_LER, TAREFAS, PARTES }, maxAudioBytes: MAX_AUDIO_BYTES })
  })
})
