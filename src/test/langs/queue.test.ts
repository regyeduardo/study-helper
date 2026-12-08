// Spec 013 (Idiomas Tutor v4): 5 clickable stages (foundation, vocab, grammar, expressions, context),
// all senses including speak, Anki/FSRS priority ordering inside each stage,
// zero immediate retest after error (shows LearnCard + prerequisites; FSRS > 30 min governs retest),
// progressive target language with silent fallback.
import { describe, expect, it } from 'vitest'

import type { Card, LanguageText } from '@/controllers/langs.controller'
import type { Schedule } from '@/lib/langs/fsrs'
import { answer, completeFoundationStep, currentOf, fitsStudy, goTo, type Knowledge, langOf, partLeft, PARTS, prune, SHOWN, skipFoundation, startStudy, type StudyState, summaryOf, taught } from '@/lib/langs/study'

const mc = (id: string, extra: Partial<Card> = {}): Card => ({ id, type: 'mc', skill: 'read', q: `Pergunta ${id}`, opts: ['a', 'b', 'c', 'd', 'e'], a: 0, ...extra })

const NOW = new Date('2026-11-30T12:00:00Z')
const none = () => 0

function seeded(seed: number) {
  let a = seed >>> 0
  return () => {
    a = (a + 0x6d2b79f5) >>> 0
    let t = a
    t = Math.imul(t ^ (t >>> 15), t | 1)
    t ^= t + Math.imul(t ^ (t >>> 7), t | 61)
    return ((t ^ (t >>> 14)) >>> 0) / 4294967296
  }
}

const schedule = (state: Schedule['state'], dueAt: string): Schedule => ({
  state,
  step: 0,
  stability: 3,
  difficulty: 5,
  dueAt,
  lastReviewAt: '2026-11-25T12:00:00.000Z',
  scheduledDays: state === 'review' ? 3 : 0,
  reps: 2,
  lapses: state === 'relearning' ? 1 : 0,
})
const due = schedule('review', '2026-11-30T08:00:00.000Z')
const notDue = schedule('review', '2026-12-03T08:00:00.000Z')
const learning = schedule('learning', '2026-11-30T12:40:00.000Z')
const relearning = schedule('relearning', '2026-11-30T12:40:00.000Z')

function text(): LanguageText {
  return {
    id: 't1',
    language: 'en',
    locale: 'en-US',
    title: 'Chuva',
    status: 'ready',
    lines: ["I'm gonna walk", 'in the rain'],
    equivalences: [],
    items: {
      rain: { area: 'lexico', kind: 'word', stage: 1, label: 'rain', meaning: 'chuva', test: [mc('rain_1', { qEn: 'What is rain?', optsEn: ['A', 'B', 'C', 'D', 'E'], needs: ['be'], covers: ['rain'] })] },
      be: { area: 'lexico', kind: 'word', stage: 1, label: 'am/is/are', meaning: 'ser, estar', test: [mc('be_1', { covers: ['be'] })] },
      gonna: { area: 'gramatica', kind: 'spoken_form', stage: 2, label: 'gonna', meaning: 'vou', needs: ['going_to'], test: [mc('gonna_1', { covers: ['gonna'] }), mc('gonna_2', { covers: ['gonna'] }), mc('gonna_3', { covers: ['gonna'] })] },
      going_to: { area: 'gramatica', kind: 'structure', stage: 2, label: 'going to', meaning: 'futuro com intenção', needs: ['be'], test: [mc('going_to_1', { covers: ['going_to'] }), mc('going_to_2', { covers: ['going_to'] })] },
      take_off: { area: 'lexico', kind: 'phrasal_verb', stage: 3, label: 'take off', meaning: 'decolar', test: [mc('take_1', { covers: ['take_off'] })] },
    },
    practice: [
      mc('p1', { stage: 1, covers: ['rain'] }),
      { id: 'p2', type: 'dictation', skill: 'listen', stage: 1, q: 'Ouça e escreva:', say: 'in the rain', covers: ['rain'] },
      { id: 'p3', type: 'speak', skill: 'speak', stage: 3, q: 'Fale:', mode: 'repeat', target: 'take off', covers: ['take_off'] },
    ],
    context: [mc('c1', { dp: 'literal', stage: 4 }), mc('c2', { dp: 'inferencia', stage: 4 })],
    facets: [],
  }
}

const start = (t: LanguageText = text(), knowledge: Knowledge = {}) => startStudy(t, knowledge, NOW, none)
const stageIds = (state: StudyState, part: keyof StudyState['stages']) =>
  state.stages[part].entries.map(e => (e.t === 'card' ? `card:${e.id}${e.retry ? '#r' : ''}` : e.t === 'test' || e.t === 'teach' ? `${e.t}:${e.id}${e.n ? `#${e.n}` : ''}` : `${e.t}:${e.id}`))

describe('a fila do estudo em 5 etapas (Spec 013 / Idiomas Tutor)', () => {
  it('começa pela Fundação (etapa 0) para itens novos, pula Fundação para itens já vistos e põe o vencido como revisão na frente', () => {
    const state = start(text(), { be: { recognize: 'learning', due: false }, rain: { recognize: 'fixed', due: true } })
    expect(PARTS).toEqual(['foundation', 'vocab', 'grammar', 'expressions', 'context'])
    expect(SHOWN).toContain('speak')
    expect(state.step).toBe('foundation')
    // be and rain are already known/seen -> excluded from Stage 0 Fundação
    expect(stageIds(state, 'foundation')).not.toContain('foundation:be')
    expect(stageIds(state, 'foundation')).not.toContain('foundation:rain')
    // Skipping Stage 0 lands on Vocabulário with due 'rain' as review first
    const inPractice = skipFoundation(state)
    expect(inPractice.step).toBe('vocab')
    expect(stageIds(inPractice, 'vocab')[0]).toBe('test:rain')
    expect(currentOf(inPractice, text())).toMatchObject({ kind: 'card', stage: 'vocab', review: true, card: { id: 'rain_1' } })
  })

  it('errou: mostra LearnCard dos pré-requisitos não provados e do item, SEM reteste imediato (anti café-com-leite)', () => {
    const t = text()
    let state = goTo(start(t), 'grammar')
    // errou "gonna" (exige going_to)
    state = answer(state, t, {}, false, 'native')
    // Splices teach:going_to + teach:gonna ONLY — zero test:gonna#1 immediate retest!
    expect(stageIds(state, 'grammar').slice(0, 3)).toEqual(['test:gonna', 'teach:going_to', 'teach:gonna'])
    expect(stageIds(state, 'grammar').filter(id => id.startsWith('test:gonna#'))).toHaveLength(0)
    expect(currentOf(state, t)).toMatchObject({ kind: 'teach', id: 'going_to' })
    state = taught(state)
    expect(currentOf(state, t)).toMatchObject({ kind: 'teach', id: 'gonna' })
    state = taught(state)
    expect(currentOf(state, t)).toMatchObject({ kind: 'card', stage: 'grammar', card: { id: 'going_to_1' } })
  })

  it('completar Fundação ordena pré-requisitos primeiro e nunca marca o item como provado/dominado', () => {
    const t = text()
    let state = start(t)
    const fIds = stageIds(state, 'foundation')
    expect(fIds.indexOf('foundation:be')).toBeLessThan(fIds.indexOf('foundation:going_to'))
    expect(fIds.indexOf('foundation:going_to')).toBeLessThan(fIds.indexOf('foundation:gonna'))
    state = completeFoundationStep(state, t)
    expect(Object.keys(state.proven)).toHaveLength(0)
  })

  it('inclui cards de fala (speak) e NÃO repete cards de prática errados imediatamente na mesma fila', () => {
    const base = text()
    const t: LanguageText = { ...base, items: {} }
    let state = start(t)
    expect(state.step).toBe('vocab')
    expect(stageIds(state, 'vocab')).toEqual(['card:p1', 'card:p2'])
    expect(stageIds(state, 'expressions')).toEqual(['card:p3'])
    state = answer(state, t, {}, false, 'native')
    state = answer(state, t, {}, true, 'native')
    expect(stageIds(state, 'vocab')).toEqual(['card:p1', 'card:p2'])
    expect(state.step).toBe('expressions')
    expect(currentOf(state, t)).toMatchObject({ kind: 'card', stage: 'expressions', card: { id: 'p3', type: 'speak' } })
  })

  it('mantém a ordem das perguntas do Contexto e pula cards já em review não vencidos', () => {
    const t = text()
    t.schedules = { p1: notDue, p2: due }
    for (let seed = 1; seed <= 5; seed++) {
      const s = startStudy(t, {}, NOW, seeded(seed))
      expect(stageIds(s, 'context')).toEqual(['card:c1', 'card:c2'])
      expect(stageIds(s, 'vocab')).not.toContain('card:p1')
      expect(stageIds(s, 'vocab')).toContain('card:p2')
    }
  })

  it('ordena por prioridade Anki/FSRS dentro da etapa: vencidos/relearning -> learning -> novos', () => {
    const t: LanguageText = {
      ...text(),
      items: {},
      practice: [mc('new1', { stage: 1 }), mc('learn1', { stage: 1 }), mc('due1', { stage: 1 }), mc('relearn1', { stage: 1 })],
      schedules: { due1: due, learn1: learning, relearn1: relearning },
    }
    const s = startStudy(t, {}, NOW, none)
    const ids = stageIds(s, 'vocab')
    expect(ids.slice(0, 2).sort()).toEqual(['card:due1', 'card:relearn1'])
    expect(ids[2]).toBe('card:learn1')
    expect(ids[3]).toBe('card:new1')
  })

  it('troca entre as 5 etapas preservando a posição e termina somente quando todas acabam', () => {
    const t = text()
    let s = start(t)
    s = goTo(s, 'context')
    expect(s.step).toBe('context')
    s = answer(s, t, {}, true, 'native')
    expect(partLeft(s, 'context')).toBe(1)
    s = goTo(s, 'expressions')
    expect(s.step).toBe('expressions')
    s = answer(s, t, {}, true, 'native')
    s = answer(s, t, {}, true, 'native')
    expect(partLeft(s, 'expressions')).toBe(0)
    // Etapa finalizada não reabre
    expect(goTo(s, 'expressions').step).toBe(s.step)
    expect(fitsStudy(s)).toBe(true)
  })

  it('o enunciado vem em inglês quando os pré-requisitos foram provados e volta ao português após 2 erros', () => {
    const t = text()
    let s = skipFoundation(start(t))
    const rainCard = t.items.rain.test[0]
    expect(langOf(rainCard, s, {})).toBe('native')
    expect(langOf(rainCard, s, { be: { recognize: 'fixed', due: false } })).toBe('target')
    s = answer(s, t, { be: { recognize: 'fixed', due: false } }, false, 'target')
    expect(s.ptMode).toBe(false)
    s = answer(goTo(s, 'context'), t, { be: { recognize: 'fixed', due: false } }, false, 'target')
    expect(s.ptMode).toBe(true)
    expect(langOf(rainCard, s, { be: { recognize: 'fixed', due: false } })).toBe('native')
  })

  it('prune remove cards removidos do texto sem perder a posição e summaryOf resume por etapa', () => {
    const t = text()
    let s = skipFoundation(start(t))
    s = answer(s, t, {}, true, 'native')
    const shrunk: LanguageText = { ...t, practice: [t.practice[0]] }
    const pruned = prune(s, shrunk)
    expect(fitsStudy(pruned)).toBe(true)
    const sum = summaryOf(pruned, shrunk)
    expect(sum.byStage.vocab.total).toBe(1)
  })
})
