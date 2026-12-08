import { describe, expect, it } from 'vitest'

import type { Card, LanguageText } from '@/controllers/langs.controller'
import { fixBlanks, gapAmbiguityProblem, stripDuplicateGapText, tautologicalTargetOptions, textContextProblem } from '@/lib/langs/generate/validate'
import { answer, currentOf, goTo, type Knowledge, langOf, partLeft, PARTS, prune, SHOWN, skipFoundation, startStudy, type StudyState, taught } from '@/lib/langs/study'
import { cardStage, stageOf, stageSlug } from '@/lib/langs/stage'

const mc = (id: string, extra: Partial<Card> = {}): Card => ({
  id,
  type: 'mc',
  skill: 'read',
  q: `Pergunta ${id}`,
  qEn: `Question ${id}`,
  opts: ['a', 'b', 'c', 'd', 'e'],
  optsEn: ['A', 'B', 'C', 'D', 'E'],
  a: 0,
  ...extra,
})

const NOW = new Date('2026-11-30T12:00:00Z')
const none = () => 0

function makeText(): LanguageText {
  return {
    id: 't1',
    language: 'en',
    locale: 'en-US',
    title: 'Estudo Completo',
    status: 'ready',
    lines: ['I used to take off early.', 'The rain kept falling.'],
    equivalences: [],
    items: {
      rain: { area: 'lexico', kind: 'word', stage: 1, label: 'rain', meaning: 'chuva', test: [mc('rain_1', { covers: ['rain'] }), mc('rain_2', { covers: ['rain'] })] },
      used_to: { area: 'gramatica', kind: 'structure', stage: 2, label: 'used to', meaning: 'costumava', needs: ['rain'], test: [mc('used_1'), mc('used_2')] },
      take_off: {
        area: 'lexico',
        kind: 'phrasal_verb',
        stage: 3,
        label: 'take off',
        meaning: 'decolar / sair',
        test: [
          mc('take_1'),
          { id: 'take_speak', type: 'speak', skill: 'speak', stage: 3, mode: 'repeat', q: 'Repita:', qEn: 'Repeat:', say: 'I take off early.', target: 'I take off early.', covers: ['take_off'] },
        ],
      },
    },
    practice: [
      { id: 'p_vocab', type: 'listen_mc', skill: 'listen', stage: 1, q: 'Ouça:', qEn: 'Listen:', say: 'Rain', opts: ['chuva', 'sol', 'vento', 'mar', 'céu'], optsEn: ['rain', 'sun', 'wind', 'sea', 'sky'], a: 0, covers: ['rain'] },
      { id: 'p_expr_speak', type: 'speak', skill: 'speak', stage: 3, mode: 'repeat', q: 'Fale:', say: 'Take off', target: 'Take off', covers: ['take_off'] },
    ],
    context: [mc('c1', { dp: 'literal', stage: 4 })],
    facets: [],
  }
}

describe('Idiomas Tutor (Spec 013) — 5 etapas, speak habilitado e idioma-alvo progressivo', () => {
  it('mapeia área/tipo deterministicamente para etapas 0..4', () => {
    expect(stageOf('lexico', 'word')).toBe(1)
    expect(stageOf('gramatica', 'structure')).toBe(2)
    expect(stageOf('fonologia', 'linking')).toBe(2)
    expect(stageOf('lexico', 'phrasal_verb')).toBe(3)
    expect(stageOf('semantica', 'sense')).toBe(3)
    expect(stageSlug(0)).toBe('foundation')
    expect(stageSlug(1)).toBe('vocab')
    expect(stageSlug(2)).toBe('grammar')
    expect(stageSlug(3)).toBe('expressions')
    expect(stageSlug(4)).toBe('context')
  })

  it('habilita speak em SHOWN e organiza o estudo nas 5 etapas clicáveis (com Fundação pulável)', () => {
    expect(SHOWN).toContain('speak')
    expect(PARTS).toEqual(['foundation', 'vocab', 'grammar', 'expressions', 'context'])

    const t = makeText()
    const state = startStudy(t, {}, NOW, none)
    expect(state.step).toBe('foundation')
    expect(partLeft(state, 'foundation')).toBe(3)
    expect(partLeft(state, 'vocab')).toBe(2) // item rain + practice p_vocab
    expect(partLeft(state, 'grammar')).toBe(1) // item used_to
    expect(partLeft(state, 'expressions')).toBe(2) // item take_off + practice p_expr_speak
    expect(partLeft(state, 'context')).toBe(1) // c1

    // Skipping Fundação moves straight to Vocabulário
    const skipped = skipFoundation(state)
    expect(skipped.step).toBe('vocab')

    // Switching stages preserves position independently
    const inExpr = goTo(skipped, 'expressions')
    expect(inExpr.step).toBe('expressions')
    const curExpr = currentOf(inExpr, t)
    expect(curExpr.kind).toBe('card')
    const afterOne = answer(inExpr, t, {}, true, 'native')
    expect(partLeft(afterOne, 'expressions')).toBe(1)

    const backToVocab = goTo(afterOne, 'vocab')
    expect(backToVocab.step).toBe('vocab')
    expect(partLeft(backToVocab, 'vocab')).toBe(2)
  })

  it('errou um item -> mostra LearnCard e segue adiante SEM reteste imediato (piso > 30 min)', () => {
    const t = makeText()
    let state = skipFoundation(startStudy(t, {}, NOW, none))
    state = answer(state, t, {}, false, 'native')
    const teachCur = currentOf(state, t)
    expect(teachCur.kind).toBe('teach')
    state = taught(state)
    const nextCur = currentOf(state, t)
    // Moves to next distinct card (p_vocab), NOT rain_2 immediate retry!
    expect(nextCur.kind === 'card' && nextCur.card.id).toBe('p_vocab')
  })

  it('começa em português para item novo e passa para o idioma estudado conforme domínio (recuando após 2 erros seguidos)', () => {
    const t = makeText()
    const state = skipFoundation(startStudy(t, {}, NOW, none))
    const rainCard = t.items.rain.test[0]

    // Brand-new item without knowledge starts in native PT
    expect(langOf(rainCard, state, {})).toBe('native')

    // Once item is proven in base or session, escalates to target language
    const knownBase: Knowledge = { rain: { recognize: 'learning', due: false } }
    expect(langOf(rainCard, state, knownBase)).toBe('target')

    // Two consecutive errors in target language silently fall back to native until 2 right
    let s: StudyState = { ...state, proven: { rain: true } }
    s = answer(s, t, knownBase, false, 'target')
    expect(s.ptMode).toBe(false)
    // Next card answered wrong in target triggers ptMode
    s = { ...s, enWrong: 1 }
    s = answer(goTo(s, 'expressions'), t, knownBase, false, 'target')
    expect(s.ptMode).toBe(true)
    expect(langOf(rainCard, s, knownBase)).toBe('native')
  })

  it('nunca coloca cards presos ao conteúdo do texto nas etapas 1–3 (Vocabulário, Gramática, Expressões) — contexto só na última aba', () => {
    const singerCard: Card = {
      id: 'p_singer_photos',
      type: 'mc',
      skill: 'read',
      stage: 1,
      q: 'O que a cantora diz sobre as fotos?',
      opts: ['Ela as apaga', 'Ela as queima', 'Ela as deleta', 'Ela as guarda todas', 'Ela as publica'],
      a: 1,
      covers: ['rain'],
    }
    expect(textContextProblem(singerCard)).not.toBe('')
    expect(cardStage(singerCard, makeText().items, false)).toBe(4)

    const t = makeText()
    t.practice.push(singerCard)
    const state = startStudy(t, {}, NOW, none)

    // Vocabulário must NOT contain the singer/photos comprehension card; it moves to Contexto.
    expect(state.stages.vocab.entries.some(e => e.t === 'card' && e.id === 'p_singer_photos')).toBe(false)
    expect(state.stages.grammar.entries.some(e => e.t === 'card' && e.id === 'p_singer_photos')).toBe(false)
    expect(state.stages.expressions.entries.some(e => e.t === 'card' && e.id === 'p_singer_photos')).toBe(false)
    expect(state.stages.context.entries.some(e => e.t === 'card' && e.id === 'p_singer_photos')).toBe(true)

    // Saved progress that previously had the card inside vocab gets pruned and migrated to context.
    const legacyState: StudyState = {
      ...state,
      stages: {
        ...state.stages,
        vocab: { entries: [{ t: 'card', id: 'p_singer_photos', slot: {} }, ...state.stages.vocab.entries], pos: 0 },
        context: { entries: [{ t: 'card', id: 'c1', slot: {} }], pos: 0 },
      },
    }
    const migrated = prune(legacyState, t)
    expect(migrated.stages.vocab.entries.some(e => e.t === 'card' && e.id === 'p_singer_photos')).toBe(false)
    expect(migrated.stages.context.entries.some(e => e.t === 'card' && e.id === 'p_singer_photos')).toBe(true)

    // In general review (no text lines), text-context cards are dropped completely.
    const reviewText: LanguageText = { ...t, lines: [], context: [] }
    const reviewState = startStudy(reviewText, {}, NOW, none)
    expect(reviewState.stages.vocab.entries.some(e => e.t === 'card' && e.id === 'p_singer_photos')).toBe(false)
    expect(reviewState.stages.context.entries.length).toBe(0)
  })

  it('rejeita cards gap curtos sem pista de sentido e remove duplicação da frase no título', () => {
    const t = makeText()
    const vague: Card = {
      id: 'vague_gap',
      type: 'gap',
      skill: 'read',
      q: 'Complete: ___ is talking.',
      text: '___ is talking.',
      opts: ['Anybody', 'Any', 'Everybody', 'Nobody', 'Somebody'],
      a: 3,
      covers: ['rain'],
    }
    expect(gapAmbiguityProblem(vague, t.items)).not.toBe('')

    const clear: Card = { ...vague, q: 'Complete "Ninguém está falando":' }
    expect(gapAmbiguityProblem(clear, t.items)).toBe('')

    expect(stripDuplicateGapText('Complete: ___ is talking.', '___ is talking.')).toBe('Complete:')
    const dup: Card = { ...clear, q: 'Complete "Ninguém está falando": ___ is talking.' }
    fixBlanks(dup)
    expect(dup.q).toBe('Complete "Ninguém está falando":')
  })

  it('bloqueia optsEn tautológico (ex.: perguntar o que "both of us" significa e responder "both of us") e recua para português', () => {
    const tautCard: Card = {
      id: 'taut_both',
      type: 'mc',
      skill: 'read',
      q: "O que significa 'both of us'?",
      qEn: "In the phrase 'Baby, when both of us are losing', what does 'both of us' mean?",
      opts: ['todos nós', 'cada um', 'nenhum de nós', 'um de nós', 'nós dois'],
      optsEn: ['all of us', 'each one', 'none of us', 'one of us', 'both of us'],
      a: 4,
      covers: ['rain'],
    }
    expect(tautologicalTargetOptions(tautCard)).toBe(true)

    const t = makeText()
    const state = startStudy(t, {}, NOW, none)
    const knownBase: Knowledge = { rain: { recognize: 'learning', due: false } }
    // Even with mastery, langOf refuses target mode on a tautological card so it displays the valid PT options.
    expect(langOf(tautCard, state, knownBase)).toBe('native')

    // Paraphrase in optsEn is accepted and activates target mode normally.
    const goodCard: Card = {
      ...tautCard,
      optsEn: ['every single person', 'each person alone', 'neither of the two', 'only one person', 'the two of us together'],
    }
    expect(tautologicalTargetOptions(goodCard)).toBe(false)
    expect(langOf(goodCard, state, knownBase)).toBe('target')
  })
})
