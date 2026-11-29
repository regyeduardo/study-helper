import { readFileSync } from 'node:fs'
import { describe, expect, it } from 'vitest'

// T207 (FR-084): the backend in Go transcribes by the Gemini, by a model that hears through chat or by OpenAI with the same words the
// browser sends: api/internal/transcribe/hearing_prompts.json is made from these by scripts/hearing-prompts-go.ts. This test fails when
// they drift apart (run the script after changing them).

import { instruction } from '@/lib/transcription/providers/gemini'
import { termsHint } from '@/lib/transcription/types'

const go = () => JSON.parse(readFileSync('api/internal/transcribe/hearing_prompts.json', 'utf8')) as { speeches: string; known: string; terms: string }

/** What the Go does with the JSON (api/internal/transcribe/engines.go, hearInstruction and termsHint). */
function inGo(language: string, before: { speaker: string; text: string }[]): string {
  const { speeches, known } = go()
  const base = language ? speeches.replaceAll('{idioma}', language) : speeches.replaceAll(' ({idioma})', '')
  return before.length ? base + known.replace('{falante}: {texto}', before.map(speech => `${speech.speaker}: ${speech.text}`).join('\n')) : base
}

describe('as instruções da transcrição do backend em Go', () => {
  it('são as mesmas do navegador', () => {
    const before = [
      { speaker: 'F1', start: 0, end: 2, text: 'Bom dia.' },
      { speaker: 'F2', start: 2, end: 4, text: 'O orçamento fecha na sexta.' },
    ]
    for (const language of ['pt', 'en', '']) {
      expect(inGo(language, [])).toBe(instruction(language, []))
      expect(inGo(language, before)).toBe(instruction(language, before))
    }
    expect(go().terms.replace('{termos}', 'Kubernetes, Nemotron')).toBe(termsHint('Kubernetes; Nemotron'))
  })
})
