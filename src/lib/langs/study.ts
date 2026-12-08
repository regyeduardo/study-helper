import type { Card, Item, LanguageText, RealContextChallenge } from '@/controllers/langs.controller'
import { isDue, isWithinEarlyCutoff, type Schedule } from '@/lib/langs/fsrs'
import { tautologicalTargetOptions, textContextProblem } from '@/lib/langs/generate/validate'
import { newSlot, type Slot } from '@/lib/langs/listen'
import { cardStage, itemStage, type StageSlug, stageSlug } from '@/lib/langs/stage'

/**
 * Idiomas Tutor Study Engine (Spec 013 / v4):
 * 5 clickable stages in full text mode:
 *   0. foundation  (Fundação — active Callan-Hybrid acquisition for unseen structures; soft-gated / skippable)
 *   1. vocab       (Vocabulário — surgical closed drills + real context challenges)
 *   2. grammar     (Gramática — surgical closed drills + real context challenges)
 *   3. expressions (Expressões — surgical closed drills + real context challenges)
 *   4. context     (Contexto — pure text comprehension; never enters general review)
 *
 * Key Spec 013 invariants:
 * - Zero self-declaration: completing Stage 0 never marks an item mastered/proven.
 * - Anti-"café com leite" (FR-002): wrong or "Não sei" answers show prerequisite LearnCards and the item's LearnCard,
 *   but NEVER splice an immediate retest into the same queue (> 30 min FSRS delay governs retesting).
 * - 2-day cutoff (FR-003): items already mastered with > 48h slack skip both Stage 0 and immediate practice;
 *   items due within <= 48h enter immediate review without repeating Stage 0.
 */

export type Knowledge = Record<string, Record<string, string | boolean>>
export type PromptLang = 'native' | 'target'
export const MAX_TRIES = 3
export const LEECH_LAPSES = 8

/** All closed + speaking card types are active across practice stages. */
export const SHOWN: Card['type'][] = [
  'mc',
  'tf',
  'gap',
  'order',
  'match',
  'odd',
  'listen_mc',
  'minimal_pair',
  'same_diff',
  'find_diff',
  'stress',
  'dictation',
  'dictation_gap',
  'speak',
]
const shown = (card: Card) => SHOWN.includes(card.type)

export type Part = StageSlug
export const PARTS: Part[] = ['foundation', 'vocab', 'grammar', 'expressions', 'context']

interface EntryBase {
  slot: Slot
  /** The language the question came in, fixed once shown. */
  lang?: PromptLang
}

export interface FoundationEntry extends EntryBase {
  t: 'foundation'
  id: string
}

export interface ChallengeEntry extends EntryBase {
  t: 'challenge'
  id: string
  challengeKey: string
}

export interface TestEntry extends EntryBase {
  t: 'test' | 'teach'
  id: string
  n: number
  k?: number
  review?: boolean
}

export interface CardEntry extends EntryBase {
  t: 'card'
  id: string
  retry?: boolean
}

export type StageEntry = FoundationEntry | ChallengeEntry | TestEntry | CardEntry

export interface StageQueue {
  entries: StageEntry[]
  pos: number
}

export interface Outcome {
  id: string
  ok: boolean | null
  stage: Part
  retry?: boolean
  dontKnow?: boolean
  lang?: PromptLang
}

export interface StudyState {
  v: 4
  step: Part | 'done'
  stages: Record<Part, StageQueue>
  proven: Record<string, boolean>
  results: Outcome[]
  enWrong: number
  ptMode: boolean
  ptRight: number
  /** The server reads it to say "terminado" on the language page. */
  done?: boolean
}

export type Current =
  | { kind: 'done' }
  | { kind: 'foundation'; stage: 'foundation'; id: string; item: Item; position: number; total: number }
  | { kind: 'challenge'; stage: Part; challenge: RealContextChallenge; position: number; total: number }
  | { kind: 'teach'; stage: Part; id: string; item: Item; position: number; total: number }
  | {
      kind: 'card'
      stage: Part
      card: Card
      entry: StageEntry
      position: number
      total: number
      review?: boolean
      again?: boolean
      leech?: boolean
    }

/** Proven in the base: a skill seen and no review due. */
export function fromBase(knowledge: Knowledge, id: string): boolean {
  const entry = knowledge[id]
  return Boolean(entry) && !entry.due && Object.keys(entry).some(skill => skill !== 'due')
}

const itemOf = (text: LanguageText, id: string): Item | undefined => text.items[id] ?? text.needed?.[id]
const testCards = (text: LanguageText, id: string) => (itemOf(text, id)?.test ?? []).filter(card => shown(card) && !textContextProblem(card))
const proven = (state: StudyState, knowledge: Knowledge, id: string) => Boolean(state.proven[id]) || fromBase(knowledge, id)
const cardOf = (cards: Card[], entry: TestEntry) => cards[((entry.k ?? 0) + entry.n) % cards.length]

function testEntry(text: LanguageText, id: string, n: number, review = false, k = 0): TestEntry {
  const cards = testCards(text, id)
  const entry: TestEntry = { t: 'test', id, n, ...(k ? { k } : {}), ...(review ? { review } : {}), slot: {} }
  if (cards.length) entry.slot = newSlot(cardOf(cards, entry))
  return entry
}

const waiting = (schedule: Schedule | undefined, now: Date) => schedule?.state === 'review' && !isDue(schedule, now)

const NEW = 2
function need(schedule: Schedule | undefined, now: Date): number {
  if (schedule?.state === 'review') return isDue(schedule, now) ? 0 : NEW
  if (schedule?.state === 'relearning') return 0
  if (schedule?.state === 'learning') return isDue(schedule, now) ? 0 : 1
  return NEW
}

function shuffled<T>(list: T[], random: () => number): T[] {
  const out = [...list]
  for (let i = 0; i < out.length - 1; i++) {
    const j = i + Math.floor(random() * (out.length - i))
    ;[out[i], out[j]] = [out[j], out[i]]
  }
  return out
}

function byNeed<T>(list: T[], needOf: (value: T) => number, random: () => number): T[] {
  const groups: T[][] = [[], [], []]
  for (const value of list) groups[needOf(value)].push(value)
  return groups.flatMap(group => shuffled(group, random))
}

/** Topological order so prerequisite items appear before dependent items in Stage 0 Fundação. */
function orderByPrerequisites(ids: string[], items: Record<string, Item>): string[] {
  const set = new Set(ids)
  const visited = new Set<string>()
  const visiting = new Set<string>()
  const out: string[] = []
  const visit = (id: string) => {
    if (visited.has(id) || visiting.has(id) || !set.has(id)) return
    visiting.add(id)
    for (const dep of items[id]?.needs ?? []) {
      if (set.has(dep)) visit(dep)
    }
    visiting.delete(id)
    visited.add(id)
    out.push(id)
  }
  for (const id of ids) visit(id)
  return out
}

function isFreshCoveredByCutoff(text: LanguageText, knowledge: Knowledge, id: string, now: Date): boolean {
  const st = text.structureStates?.[id]
  if (st) {
    if (st.status === 'mastered' && st.dueAt && !isWithinEarlyCutoff(st.dueAt, now)) return true
    if (st.status === 'regressed') return false
    if (st.dueAt && !isWithinEarlyCutoff(st.dueAt, now) && (st.status === 'partial' || st.status === 'mastered')) return true
    return false
  }
  return fromBase(knowledge, id)
}

function needsFoundation(text: LanguageText, knowledge: Knowledge, id: string): boolean {
  if (text.lines.length === 0) return false
  const item = text.items[id]
  if (!item || item.source === 'standalone') return false
  const st = text.structureStates?.[id]
  if (st) {
    return st.status === 'unseen' && !st.foundationSeenAt
  }
  if (knowledge[id] && Object.keys(knowledge[id]).some(skill => skill !== 'due')) return false
  return true
}

function findChallenge(text: LanguageText, entry: ChallengeEntry): RealContextChallenge | undefined {
  return (text.challenges ?? []).find(
    (ch, idx) => (ch.id && ch.id === entry.id) || (ch.challengeKey && ch.challengeKey === entry.challengeKey) || `ch_${idx}` === entry.id,
  )
}

export function startStudy(text: LanguageText, knowledge: Knowledge, now = new Date(), random: () => number = Math.random): StudyState {
  const allItems = { ...text.needed, ...text.items }
  const buckets: Record<Exclude<Part, 'foundation' | 'context'>, { entry: StageEntry; priority: number }[]> = {
    vocab: [],
    grammar: [],
    expressions: [],
  }

  // 0. Stage 0 (Fundação): unseen structures of a full text, ordered by prerequisites.
  const foundationIds = orderByPrerequisites(
    Object.keys(text.items).filter(id => needsFoundation(text, knowledge, id)),
    text.items,
  )
  const foundationEntries: StageEntry[] = foundationIds.map(id => ({ t: 'foundation', id, slot: {} }))

  // 1. Place each item's test entry into its deterministic stage (1=vocab, 2=grammar, 3=expressions),
  // respecting the 2-day cutoff (FR-003).
  const itemIds = Object.keys(text.items).filter(id => testCards(text, id).length > 0 && !isFreshCoveredByCutoff(text, knowledge, id, now))
  for (const id of itemIds) {
    const own = testCards(text, id).map(card => need(text.schedules?.[card.id], now))
    const best = Math.min(...own)
    const st = text.structureStates?.[id]
    const isReview = Boolean(knowledge[id]?.due) || Boolean(st && st.status !== 'unseen' && isWithinEarlyCutoff(st.dueAt ?? null, now))
    const priority = st?.status === 'regressed' ? 0 : best === NEW && isReview ? 0 : best
    const k = best < NEW ? own.indexOf(best) : Math.floor(random() * own.length)
    const slug = stageSlug(itemStage(text.items[id])) as Exclude<Part, 'foundation' | 'context'>
    buckets[slug].push({
      entry: testEntry(text, id, 0, isReview, k),
      priority,
    })
  }

  // 2. Place each practice card into its corresponding stage (1..3), skipping cards waiting in FSRS review.
  // Any text-context card never leaks into stages 1..3; it moves to stage 4 (context) only when a text is present.
  const extraContext: Card[] = []
  const seenContext = new Set<string>(text.context.map(card => card.id))
  const addContext = (card: Card) => {
    if (!text.lines.length || seenContext.has(card.id)) return
    seenContext.add(card.id)
    extraContext.push(card)
  }
  for (const item of Object.values(text.items)) {
    for (const card of item.test ?? []) {
      if (shown(card) && textContextProblem(card)) addContext(card)
    }
  }
  for (const card of text.practice) {
    if (!shown(card)) continue
    const slug = stageSlug(cardStage(card, allItems, false))
    if (slug === 'context') {
      addContext(card)
      continue
    }
    if (waiting(text.schedules?.[card.id], now)) continue
    buckets[slug as Exclude<Part, 'foundation' | 'context'>].push({
      entry: { t: 'card', id: card.id, slot: newSlot(card) },
      priority: need(text.schedules?.[card.id], now),
    })
  }

  // 3. Append Real Context Challenges to their corresponding practice stages (after surgical drills).
  const challengesByStage: Record<Exclude<Part, 'foundation' | 'context'>, StageEntry[]> = {
    vocab: [],
    grammar: [],
    expressions: [],
  }
  for (let i = 0; i < (text.challenges ?? []).length; i++) {
    const ch = text.challenges![i]
    const slug = stageSlug(ch.stage ?? 2) as Exclude<Part, 'foundation' | 'context'>
    const targetSlug = slug === 'vocab' || slug === 'grammar' || slug === 'expressions' ? slug : 'grammar'
    challengesByStage[targetSlug].push({
      t: 'challenge',
      id: ch.id || `ch_${i}`,
      challengeKey: ch.challengeKey || ch.id || `ch_${i}`,
      slot: {},
    })
  }

  // 4. Stage 4 (context): keep comprehension order (Day & Park literal -> evaluation).
  const ctxEntries: StageEntry[] = [...text.context.filter(shown), ...extraContext].map(card => ({ t: 'card', id: card.id, slot: newSlot(card) }))

  const stages: Record<Part, StageQueue> = {
    foundation: { entries: foundationEntries, pos: 0 },
    vocab: { entries: [...byNeed(buckets.vocab, x => x.priority, random).map(x => x.entry), ...challengesByStage.vocab], pos: 0 },
    grammar: { entries: [...byNeed(buckets.grammar, x => x.priority, random).map(x => x.entry), ...challengesByStage.grammar], pos: 0 },
    expressions: { entries: [...byNeed(buckets.expressions, x => x.priority, random).map(x => x.entry), ...challengesByStage.expressions], pos: 0 },
    context: { entries: ctxEntries, pos: 0 },
  }

  return settle({
    v: 4,
    step: foundationEntries.length > 0 ? 'foundation' : 'vocab',
    stages,
    proven: {},
    results: [],
    enWrong: 0,
    ptMode: false,
    ptRight: 0,
  })
}

export function fitsStudy(state: unknown): state is StudyState {
  const s = state as StudyState
  return Boolean(
    s &&
      s.v === 4 &&
      s.stages &&
      PARTS.every(part => Array.isArray(s.stages[part]?.entries) && typeof s.stages[part]?.pos === 'number'),
  )
}

export function partLeft(state: StudyState, part: Part): number {
  const q = state.stages[part]
  return q ? Math.max(0, q.entries.length - q.pos) : 0
}

function settle(state: StudyState): StudyState {
  if (state.step !== 'done' && !partLeft(state, state.step)) {
    const at = PARTS.indexOf(state.step)
    state.step = [...PARTS.slice(at + 1), ...PARTS.slice(0, at)].find(part => partLeft(state, part) > 0) ?? 'done'
  }
  if (state.step === 'done') state.done = true
  return state
}

export function goTo(state: StudyState, part: Part): StudyState {
  return partLeft(state, part) > 0 ? { ...state, step: part } : state
}

function findCard(text: LanguageText, id: string, stage: Part): Card | undefined {
  if (stage === 'context') {
    return (
      text.context.find(c => c.id === id) ??
      text.practice.find(c => c.id === id) ??
      Object.values(text.items)
        .flatMap(it => it.test ?? [])
        .find(c => c.id === id)
    )
  }
  const found = text.practice.find(c => c.id === id)
  return found && !textContextProblem(found) ? found : undefined
}

export function currentOf(state: StudyState, text: LanguageText): Current {
  if (state.step === 'done') return { kind: 'done' }
  const stage = state.step
  const q = state.stages[stage]
  const entry = q?.entries[q.pos]
  if (!entry) return { kind: 'done' }
  const position = q.pos + 1
  const total = q.entries.length
  if (entry.t === 'foundation') {
    const item = itemOf(text, entry.id)
    if (!item) return { kind: 'done' }
    return { kind: 'foundation', stage: 'foundation', id: entry.id, item, position, total }
  }
  if (entry.t === 'challenge') {
    const challenge = findChallenge(text, entry)
    if (!challenge) return { kind: 'done' }
    return { kind: 'challenge', stage, challenge, position, total }
  }
  if (entry.t === 'teach') {
    const item = itemOf(text, entry.id)
    if (!item) return { kind: 'done' }
    return { kind: 'teach', stage, id: entry.id, item, position, total }
  }
  if (entry.t === 'test') {
    const cards = testCards(text, entry.id)
    if (!cards.length) return { kind: 'done' }
    const card = cardOf(cards, entry)
    const lapses = text.schedules?.[card.id]?.lapses ?? 0
    return { kind: 'card', stage, card, entry, position, total, review: entry.review, again: entry.n > 0, leech: lapses >= LEECH_LAPSES }
  }
  const card = findCard(text, entry.id, stage)
  if (!card) return { kind: 'done' }
  const lapses = text.schedules?.[card.id]?.lapses ?? 0
  return { kind: 'card', stage, card, entry, position, total, again: entry.t === 'card' ? entry.retry : false, leech: lapses >= LEECH_LAPSES }
}

/**
 * Progressive target-language questioning:
 * - Starts in native Portuguese for brand-new items.
 * - Escalates to target language (qEn / optsEn) once the learner demonstrates competence on prerequisites/item.
 * - Silently drops back to Portuguese after 2 consecutive target-language errors until 2 right.
 */
export function langOf(card: Card, state: StudyState, knowledge: Knowledge, ownerItemId?: string): PromptLang {
  if (!card.qEn || state.ptMode || tautologicalTargetOptions(card)) return 'native'
  const needs = card.needs ?? []
  if (needs.length > 0) {
    return needs.every(id => proven(state, knowledge, id)) ? 'target' : 'native'
  }
  const covers = card.covers?.length ? card.covers : ownerItemId ? [ownerItemId] : []
  if (covers.length > 0) {
    return covers.some(id => proven(state, knowledge, id)) ? 'target' : 'native'
  }
  const provenCount = Object.keys(state.proven).length + Object.keys(knowledge).filter(id => fromBase(knowledge, id)).length
  return provenCount >= 2 ? 'target' : 'native'
}

const copy = (state: StudyState): StudyState => ({
  ...state,
  stages: {
    foundation: { entries: state.stages.foundation.entries.map(e => ({ ...e })), pos: state.stages.foundation.pos },
    vocab: { entries: state.stages.vocab.entries.map(e => ({ ...e })), pos: state.stages.vocab.pos },
    grammar: { entries: state.stages.grammar.entries.map(e => ({ ...e })), pos: state.stages.grammar.pos },
    expressions: { entries: state.stages.expressions.entries.map(e => ({ ...e })), pos: state.stages.expressions.pos },
    context: { entries: state.stages.context.entries.map(e => ({ ...e })), pos: state.stages.context.pos },
  },
  proven: { ...state.proven },
  results: [...state.results],
})

/** Completes one Stage 0 Fundação structure: marks acquiring (>30m server-side), NEVER marks proven/mastered. */
export function completeFoundationStep(before: StudyState, _text?: LanguageText): StudyState {
  if (before.step !== 'foundation') return before
  const state = copy(before)
  state.stages.foundation.pos++
  return settle(state)
}

/** Soft gate (FR-001): skips remaining Stage 0 Fundação items directly into practice stages. */
export function skipFoundation(before: StudyState): StudyState {
  const state = copy(before)
  state.stages.foundation.pos = state.stages.foundation.entries.length
  return settle(state)
}

/** Completes a Real Context Challenge inside a text stage. */
export function completeChallenge(before: StudyState, challenge: RealContextChallenge, passed: boolean, passedItemIds: string[] = []): StudyState {
  if (before.step === 'done') return before
  const state = copy(before)
  const q = state.stages[before.step]
  const entry = q.entries[q.pos]
  if (!entry || entry.t !== 'challenge') return before
  state.results.push({ id: challenge.id || entry.id, ok: passed, stage: before.step })
  for (const id of passedItemIds) state.proven[id] = true
  q.pos++
  return settle(state)
}

/**
 * Advances state after answering (or skipping with ok=null, or "Não sei" with ok=false, dontKnow=true).
 * Anti-"café com leite" (Spec 013 FR-002): wrong/dontKnow answers show prerequisite LearnCards + item LearnCard,
 * and NEVER splice an immediate retest into the same queue (> 30 min FSRS delay governs retesting).
 */
export function answer(before: StudyState, text: LanguageText, knowledge: Knowledge, ok: boolean | null, lang: PromptLang, dontKnow = false): StudyState {
  const state = copy(before)
  const now = currentOf(before, text)
  if (now.kind !== 'card') return before

  if (ok !== null) {
    if (lang === 'target') {
      if (ok) state.enWrong = 0
      else if (++state.enWrong >= 2) {
        state.ptMode = true
        state.ptRight = 0
      }
    } else if (state.ptMode) {
      if (ok) {
        if (++state.ptRight >= 2) {
          state.ptMode = false
          state.enWrong = 0
        }
      } else state.ptRight = 0
    }
  }
  if (ok && lang === 'target') {
    for (const id of now.card.needs ?? []) state.proven[id] = true
  }

  const q = state.stages[now.stage]
  const entry = q.entries[q.pos]
  entry.lang = lang

  if (entry.t === 'test') {
    state.results.push({ id: now.card.id, ok, stage: now.stage, retry: entry.n > 0, ...(dontKnow ? { dontKnow: true } : {}), lang })
    if (ok) {
      state.proven[entry.id] = true
    } else if (ok === false) {
      // Show unproven prerequisites as LearnCards (teaching) + this item's LearnCard.
      // NEVER splice an immediate retest entry — FSRS > 30 min schedules the next retrieval!
      const prereqTeach: StageEntry[] = (itemOf(text, entry.id)?.needs ?? [])
        .filter(id => Boolean(itemOf(text, id)) && !proven(state, knowledge, id))
        .map(depId => ({ t: 'teach' as const, id: depId, n: 0, slot: {} }))
      q.entries.splice(q.pos + 1, 0, ...prereqTeach, { t: 'teach', id: entry.id, n: entry.n, slot: {} })
    }
    q.pos++
  } else {
    const retry = entry.t === 'card' && Boolean(entry.retry)
    state.results.push({ id: now.card.id, ok, stage: now.stage, retry, ...(dontKnow ? { dontKnow: true } : {}), lang })
    if (ok) {
      for (const id of now.card.covers ?? []) state.proven[id] = true
    } else if (ok === false && now.stage !== 'context') {
      // Show the LearnCard of the first covered item for immediate understanding — zero immediate retry splice!
      const coverId = (now.card.covers ?? []).find(id => Boolean(itemOf(text, id)))
      if (coverId) {
        q.entries.splice(q.pos + 1, 0, { t: 'teach', id: coverId, n: 0, slot: {} })
      }
    }
    q.pos++
  }
  return settle(state)
}

export function taught(before: StudyState): StudyState {
  if (before.step === 'done') return before
  const step = before.step
  const state = copy(before)
  state.stages[step].pos++
  return settle(state)
}

export function prune(before: StudyState, text: LanguageText): StudyState {
  const state = copy(before)
  const movedToContext: Card[] = []
  for (const part of PARTS) {
    const q = state.stages[part]
    const keep = (entry: StageEntry) => {
      if (entry.t === 'foundation') return Boolean(itemOf(text, entry.id))
      if (entry.t === 'challenge') return Boolean(findChallenge(text, entry))
      if (entry.t === 'teach') return Boolean(itemOf(text, entry.id))
      if (entry.t === 'test') return testCards(text, entry.id).length > 0
      const ok = Boolean(findCard(text, entry.id, part))
      if (!ok && part !== 'context' && text.lines.length > 0) {
        const ctxCard = findCard(text, entry.id, 'context')
        if (ctxCard) movedToContext.push(ctxCard)
      }
      return ok
    }
    q.pos -= q.entries.slice(0, q.pos).filter(entry => !keep(entry)).length
    q.entries = q.entries.filter(keep)
  }
  if (movedToContext.length) {
    const existing = new Set(state.stages.context.entries.filter((e): e is CardEntry => e.t === 'card').map(e => e.id))
    for (const card of movedToContext) {
      if (existing.has(card.id)) continue
      existing.add(card.id)
      state.stages.context.entries.push({ t: 'card', id: card.id, slot: newSlot(card) })
    }
  }
  return settle(state)
}

export interface Summary {
  tested: number
  taught: string[]
  practice: { right: number; total: number }
  context: { right: number; total: number }
  target: number
  byStage: Record<Part, { right: number; total: number }>
}

export function summaryOf(state: StudyState, text: LanguageText): Summary {
  const firstReusable = state.results.filter(r => r.stage !== 'context' && r.stage !== 'foundation' && !r.retry && r.ok !== null)
  const taughtIds = [
    ...new Set(
      PARTS.flatMap(p => state.stages[p].entries)
        .filter((e): e is TestEntry | FoundationEntry => e.t === 'teach' || e.t === 'foundation')
        .map(e => e.id),
    ),
  ]
  const byStage = Object.fromEntries(
    PARTS.map(p => {
      const list = state.results.filter(r => r.stage === p && !r.retry && r.ok !== null)
      return [p, { right: list.filter(r => r.ok).length, total: list.length }]
    }),
  ) as Record<Part, { right: number; total: number }>

  return {
    tested: PARTS.flatMap(p => state.stages[p].entries).filter(e => e.t === 'test').length,
    taught: taughtIds.map(id => itemOf(text, id)?.label ?? id),
    practice: { right: firstReusable.filter(r => r.ok).length, total: firstReusable.length },
    context: byStage.context,
    target: state.results.filter(r => r.lang === 'target').length,
    byStage,
  }
}
