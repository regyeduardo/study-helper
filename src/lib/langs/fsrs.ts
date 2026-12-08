/**
 * A repetição espaçada de cada card (spec 004, FR-028 a FR-030, FR-039; dono, 24/11: "é por card… melhores práticas do anki"):
 * o FSRS-6, o agendador do Anki, para lembrar com 90% de chance, com os passos curtos do Anki (1 e 10 min; 10 min ao errar) e
 * uma pequena variação nas datas que depende do card (o mesmo card com as mesmas respostas dá as mesmas datas). Vale para os
 * três lugares (App, Drive e Local): o servidor só guarda o que sai daqui.
 */
import { DefaultScheduler, Rating } from 'ts-fsrs'

export type Rate = 1 | 2 | 3

export interface Schedule {
  state: 'new' | 'learning' | 'review' | 'relearning'
  step: number
  stability: number
  difficulty: number
  dueAt: string | null
  lastReviewAt: string | null
  scheduledDays: number
  reps: number
  lapses: number
}

const STATES = ['new', 'learning', 'review', 'relearning'] as const
const FIXED_DAYS = 21
const LEECH_LAPSES = 8
/** Spec 013 FR-002: anti-"café com leite" floor — freshly seen or failed items NEVER return in <= 30 min. */
export const MIN_REVIEW_DELAY_MS = 35 * 60 * 1000
/** Spec 013 FR-003: 2-day early-review cutoff across texts (<= 48h enters immediate review; > 48h covered). */
export const EARLY_CUTOFF_MS = 48 * 60 * 60 * 1000

/** Spec 014 FR-008: 4-hour Critical Priority cooling floor for newly taught, failed, or help-assisted structures. */
export const CRITICAL_REVIEW_DELAY_MS = 4 * 60 * 60 * 1000
/** Spec 014 FR-008: ~24-hour High Priority consolidation for accurate-but-slow (mentally translated) responses. */
export const HIGH_REVIEW_DELAY_MS = 24 * 60 * 60 * 1000
export const FAST_SPEAK_REFLEX_MS = 4_500
export const FAST_WRITE_REFLEX_MS = 14_000
export const DESIRED_FLUENCY_RETENTION = 0.92

export type FluencyRating = 'again' | 'hard' | 'good'
export type FluencyPriority = 'normal' | 'high' | 'critical'

/** Speed-aware Callan / fluency rating: prevents mental translation from being scored as automatic mastery. */
export function rateFluencyAttempt(params: {
  accurate: boolean
  usedHelp: boolean
  reactionMs: number
  channel: 'speak' | 'write'
}): FluencyRating {
  if (!params.accurate || params.usedHelp) return 'again'
  const threshold = params.channel === 'write' ? FAST_WRITE_REFLEX_MS : FAST_SPEAK_REFLEX_MS
  return params.reactionMs > threshold ? 'hard' : 'good'
}

/** Structure-level FSRS-6 (92% retention) state update mirroring api/internal/langs/fluency.go. */
export function reviewStructureFSRS6(
  prev: { stability: number; difficulty: number; scheduledDays: number; reps: number; lapses: number },
  rating: FluencyRating,
  now: Date,
): {
  priority: FluencyPriority
  fsrsState: 'learning' | 'review' | 'relearning'
  stability: number
  difficulty: number
  scheduledDays: number
  reps: number
  lapses: number
  dueAt: string
} {
  let difficulty = prev.difficulty >= 1 && prev.difficulty <= 10 ? prev.difficulty : 5.0
  const reps = prev.reps + 1

  if (rating === 'again') {
    difficulty = Math.min(10, difficulty + 0.4)
    const stability = Math.max(0.5, prev.stability * 0.5)
    return {
      priority: 'critical',
      fsrsState: 'relearning',
      stability,
      difficulty,
      scheduledDays: 0,
      reps,
      lapses: prev.lapses + 1,
      dueAt: new Date(now.getTime() + CRITICAL_REVIEW_DELAY_MS).toISOString(),
    }
  }

  if (rating === 'hard') {
    const stability = Math.max(1.2, prev.stability * 1.2)
    return {
      priority: 'high',
      fsrsState: 'learning',
      stability,
      difficulty,
      scheduledDays: 1,
      reps,
      lapses: prev.lapses,
      dueAt: new Date(now.getTime() + HIGH_REVIEW_DELAY_MS).toISOString(),
    }
  }

  difficulty = Math.max(1, Math.min(10, difficulty - 0.15))
  if (prev.stability < 1 || reps <= 1) {
    return {
      priority: 'normal',
      fsrsState: 'review',
      stability: 2.6,
      difficulty,
      scheduledDays: 2,
      reps,
      lapses: prev.lapses,
      dueAt: new Date(now.getTime() + 2 * 86_400_000).toISOString(),
    }
  }

  const growth = Math.max(1.55, 2.35 - (difficulty - 1) * 0.08)
  const stability = Math.min(365 / 0.72, prev.stability * growth)
  let scheduledDays = Math.round(stability * 0.77)
  if (scheduledDays <= prev.scheduledDays) scheduledDays = prev.scheduledDays + 2
  scheduledDays = Math.max(2, Math.min(365, scheduledDays))

  return {
    priority: 'normal',
    fsrsState: 'review',
    stability,
    difficulty,
    scheduledDays,
    reps,
    lapses: prev.lapses,
    dueAt: new Date(now.getTime() + scheduledDays * 86_400_000).toISOString(),
  }
}

/** Normalizes an item ID to its canonical structure/family root (`present_continuous__2` -> `present_continuous`). */
export function itemFamilyKey(itemId: string): string {
  const clean = itemId.trim().toLowerCase()
  const idx = clean.indexOf('__')
  return idx > 0 ? clean.slice(0, idx) : clean
}

/** Immediately purges any remaining sibling activity of the touched structure family after `activeIndex` (FR-008 / SC-002). */
export function burySiblingSteps<T extends { id: string; itemId?: string }>(steps: T[], activeIndex: number, touchedItemId: string): T[] {
  if (!touchedItemId) return steps
  const targetFamily = itemFamilyKey(touchedItemId)
  return steps.filter((step, index) => {
    if (index <= activeIndex || !step.itemId) return true
    return itemFamilyKey(step.itemId) !== targetFamily
  })
}

let scheduler: ReturnType<typeof DefaultScheduler> | null = null
const get = () =>
  (scheduler ??= DefaultScheduler({
    version: 'FSRS-6',
    desiredRetention: 0.9,
    enableShortTerm: true,
    learningSteps: ['35m', '4h'],
    relearningSteps: ['35m'],
    enableFuzz: true,
    maximumInterval: 36_500,
  }))

export function enforceMinDelay(dueAt: string | null, now: Date): string {
  const floor = now.getTime() + MIN_REVIEW_DELAY_MS
  if (dueAt) {
    const parsed = new Date(dueAt).getTime()
    if (Number.isFinite(parsed) && parsed >= floor) return new Date(parsed).toISOString()
  }
  return new Date(floor).toISOString()
}

export function isWithinEarlyCutoff(dueAt: string | null, now: Date): boolean {
  if (!dueAt) return true
  const parsed = new Date(dueAt).getTime()
  if (!Number.isFinite(parsed)) return true
  return parsed <= now.getTime() + EARLY_CUTOFF_MS
}

export const newSchedule = (): Schedule => ({ state: 'new', step: 0, stability: 0, difficulty: 0, dueAt: null, lastReviewAt: null, scheduledDays: 0, reps: 0, lapses: 0 })

/** Errou = Again; acertou = Good; acertou só depois do card de aprender (`retry`) = Hard. */
export const rate = (ok: boolean, retry: boolean): Rate => (!ok ? Rating.Again : retry ? Rating.Hard : Rating.Good) as Rate

export const isDue = (s: Schedule, now: Date) => s.state !== 'new' && s.dueAt !== null && new Date(s.dueAt).getTime() <= now.getTime()

/** Fixado = intervalo de 21 dias ou mais (o "maduro" do Anki). */
export const isFixed = (s: Schedule) => s.state === 'review' && s.scheduledDays >= FIXED_DAYS

/** Errado 8 vezes depois de aprendido (o "leech" do Anki). */
export const isLeech = (s: Schedule) => s.lapses >= LEECH_LAPSES

/** A repetição depois de uma resposta. Acertar um card de revisão antes de vencer não adianta nada (a prática mostra todos). */
export async function review(cardId: string, s: Schedule, rating: Rate, now: Date): Promise<Schedule> {
  if (s.state === 'review' && rating !== Rating.Again && !isDue(s, now)) return s
  const fsrs = await get()
  const index = STATES.indexOf(s.state)
  const card =
    s.state === 'new'
      ? fsrs.newCard({ now, cardId })
      : {
          stability: s.stability,
          difficulty: s.difficulty,
          state: index,
          scheduleStatus: s.state === 'review' ? 'review' : 'learning',
          dueAt: new Date(s.dueAt ?? now),
          lastReviewAt: s.lastReviewAt ? new Date(s.lastReviewAt) : null,
          cardId,
          reps: s.reps,
          lapses: s.lapses,
          scheduledDays: s.scheduledDays,
          learningStep: s.step,
        }
  const next = fsrs.review({ card: card as never, grade: rating as never, now }).card as unknown as {
    stability: number
    difficulty: number
    state: number
    dueAt: Date
    lastReviewAt: Date | null
    reps: number
    lapses: number
    scheduledDays: number
    learningStep: number
  }
  return {
    state: STATES[next.state],
    step: next.learningStep ?? 0,
    stability: next.stability,
    difficulty: next.difficulty,
    dueAt: enforceMinDelay(next.dueAt.toISOString(), now),
    lastReviewAt: next.lastReviewAt ? next.lastReviewAt.toISOString() : null,
    scheduledDays: next.scheduledDays,
    reps: next.reps,
    lapses: next.lapses,
  }
}
