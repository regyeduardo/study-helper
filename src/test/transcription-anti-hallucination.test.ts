import { describe, expect, it } from 'vitest'

import { timedWords } from '@/lib/transcription/providers/custom'
import { instruction } from '@/lib/transcription/providers/gemini'
import { listenerInstruction } from '@/lib/transcription/types'

describe('Spec 014 Phase 5 — Anti-Alucinação de Silêncio/Ruído na Transcrição Geral (TS + Go parity)', () => {
  it('timedWords descarta palavras e segmentos alucinados (no_speech_prob alto, avg_logprob baixo, compression_ratio > 2.40 e artefatos de legenda)', () => {
    const body = {
      duration: 9,
      segments: [
        { start: 0.0, end: 2.4, text: ' O orçamento fecha hoje.', no_speech_prob: 0.05, avg_logprob: -0.21, compression_ratio: 1.1 },
        { start: 2.5, end: 5.5, text: ' Legendas pela comunidade Amara.org', no_speech_prob: 0.85, avg_logprob: -0.95, compression_ratio: 1.3 },
        { start: 5.6, end: 8.9, text: ' obrigado obrigado obrigado obrigado obrigado', no_speech_prob: 0.25, avg_logprob: -0.55, compression_ratio: 2.85 },
      ],
      words: [
        { word: 'O', start: 0.1, end: 0.3 },
        { word: 'orçamento', start: 0.3, end: 1.1 },
        { word: 'fecha', start: 1.1, end: 1.6 },
        { word: 'hoje.', start: 1.6, end: 2.2 },
        { word: 'Legendas', start: 2.7, end: 3.3 },
        { word: 'pela', start: 3.3, end: 3.7 },
        { word: 'comunidade', start: 3.7, end: 4.5 },
        { word: 'obrigado', start: 5.8, end: 6.3 },
        { word: 'obrigado', start: 6.3, end: 6.9 },
      ],
    }

    const kept = timedWords(body, 20)
    expect(kept.map(w => w.text)).toEqual(['O', 'orçamento', 'fecha', 'hoje.'])
    expect(kept[0]?.start).toBeCloseTo(20.1, 2)
  })

  it('timedWords retorna vazio quando o texto bruto sem segmentos é alucinação clássica de legenda/silêncio', () => {
    expect(timedWords({ text: 'Thank you for watching!' }, 0)).toEqual([])
    expect(timedWords({ text: 'Legendas pela comunidade Amara.org' }, 0)).toEqual([])
  })

  it('instruções multimodais (listenerInstruction e gemini instruction) exigem retorno vazio em silêncio ou ruído sem fala humana', () => {
    expect(listenerInstruction('pt')).toMatch(/silêncio|ruído/i)
    expect(instruction('pt', [])).toMatch(/silêncio|ruído/i)
  })
})
