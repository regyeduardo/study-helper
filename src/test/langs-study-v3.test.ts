import { describe, expect, it } from 'vitest'

import type { LanguageText } from '@/controllers/langs.controller'
import { answer, completeFoundationStep, currentOf, skipFoundation, startStudy } from '@/lib/langs/study'

function sampleText(): LanguageText {
  return {
    id: 't1',
    language: 'en',
    locale: 'en-US',
    title: 'Mad',
    status: 'ready',
    lines: ["She's staring at me."],
    equivalences: [],
    facets: [],
    items: {
      present_continuous: {
        area: 'gramatica',
        kind: 'structure',
        axis: 'sistema_verbal',
        subcategory: 'Present Continuous',
        stage: 2,
        label: 'Present Continuous',
        meaning: 'ação acontecendo agora',
        expl: 'Usa am/is/are + verbo-ing para o que acontece agora.',
        ex: ['She is waiting outside. = Ela está esperando lá fora.'],
        foundationDrills: [{ kind: 'repeat', promptPt: 'Ouça e repita:', target: 'She is waiting outside.' }],
        test: [
          {
            id: 'pc__1',
            type: 'listen_mc',
            skill: 'listen',
            stage: 2,
            q: 'O que você ouviu?',
            say: 'She is waiting outside.',
            opts: ['Ela está esperando lá fora.', 'Ela espera lá fora.', 'Ela esperou lá fora.', 'Ela vai esperar lá fora.', 'Ela estava esperando lá fora.'],
            a: 0,
            covers: ['present_continuous'],
          },
        ],
      },
    },
    practice: [],
    context: [],
    structureStates: {},
  }
}

describe('Spec 013 Study Engine (5 stages, zero immediate retest, Stage 0 soft gate)', () => {
  it('starts on Stage 0 Fundação for unseen items and never marks them mastered when completed', () => {
    const text = sampleText()
    const state = startStudy(text, {})
    expect(state.step).toBe('foundation')
    const cur = currentOf(state, text)
    expect(cur.kind).toBe('foundation')

    const after = completeFoundationStep(state, text)
    // Completing Stage 0 marks acquiring (not proven!) and moves past Stage 0
    expect(after.proven['present_continuous']).toBeUndefined()
    expect(after.step).not.toBe('foundation')
  })

  it('allows skipping Stage 0 with soft gate directly into practice stages', () => {
    const text = sampleText()
    const state = startStudy(text, {})
    const skipped = skipFoundation(state)
    expect(skipped.step).toBe('grammar')
  })

  it('shows LearnCard on wrong/dontKnow but NEVER inserts an immediate retest card on the same queue (anti cafe-com-leite)', () => {
    const text = sampleText()
    const state = skipFoundation(startStudy(text, {}))
    expect(state.step).toBe('grammar')
    const afterWrong = answer(state, text, {}, false, 'native')
    const cur = currentOf(afterWrong, text)
    // Shows the relevant LearnCard explanation immediately so the learner understands the mistake...
    expect(cur.kind).toBe('teach')
    // ...and there is NO immediate second test entry spliced right after LearnCard (> 30 min FSRS handles retest!)
    const grammarQueue = afterWrong.stages.grammar.entries
    const testEntriesAfterTeach = grammarQueue.slice(afterWrong.stages.grammar.pos + 1).filter(e => e.t === 'test' && e.id === 'present_continuous')
    expect(testEntriesAfterTeach).toHaveLength(0)
  })
})
