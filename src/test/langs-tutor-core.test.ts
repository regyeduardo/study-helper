import { describe, expect, it } from 'vitest'

import { EARLY_CUTOFF_MS, enforceMinDelay, isWithinEarlyCutoff, MIN_REVIEW_DELAY_MS, newSchedule, rate, review } from '@/lib/langs/fsrs'
import { axisLabel, STAGE_META, stageForAxis, taxonomyKicker } from '@/lib/langs/stage'

describe('Spec 013 FSRS anti-cafe-com-leite (>30m) and 2-day cutoff', () => {
  it('schedules wrong and first learning answers strictly > 30 minutes ahead', async () => {
    const now = new Date('2026-12-08T12:00:00.000Z')
    const afterWrong = await review('c1', newSchedule(), rate(false, false), now)
    expect(afterWrong.dueAt).not.toBeNull()
    const delayWrong = new Date(afterWrong.dueAt!).getTime() - now.getTime()
    expect(delayWrong).toBeGreaterThan(30 * 60 * 1000)

    const afterGood = await review('c2', newSchedule(), rate(true, false), now)
    expect(afterGood.dueAt).not.toBeNull()
    const delayGood = new Date(afterGood.dueAt!).getTime() - now.getTime()
    expect(delayGood).toBeGreaterThan(30 * 60 * 1000)
  })

  it('enforceMinDelay raises any < 30m due timestamp above 30 minutes', () => {
    const now = new Date('2026-12-08T12:00:00.000Z')
    const fiveMin = new Date(now.getTime() + 5 * 60 * 1000).toISOString()
    const enforced = enforceMinDelay(fiveMin, now)
    expect(new Date(enforced).getTime() - now.getTime()).toBeGreaterThanOrEqual(MIN_REVIEW_DELAY_MS)
  })

  it('isWithinEarlyCutoff applies exact 2-day (48h) cutoff', () => {
    const now = new Date('2026-12-08T12:00:00.000Z')
    const in36h = new Date(now.getTime() + 36 * 3600 * 1000).toISOString()
    const in72h = new Date(now.getTime() + 72 * 3600 * 1000).toISOString()
    expect(EARLY_CUTOFF_MS).toBe(48 * 3600 * 1000)
    expect(isWithinEarlyCutoff(in36h, now)).toBe(true)
    expect(isWithinEarlyCutoff(in72h, now)).toBe(false)
  })
})

describe('Spec 013 5 stages and rich 2-level taxonomy', () => {
  it('defines Stage 0 Fundação and routes taxonomy axes deterministically', () => {
    expect(STAGE_META.foundation.num).toBe(0)
    expect(STAGE_META.foundation.label).toBe('Fundação')
    expect(stageForAxis('sistema_verbal')).toBe(2)
    expect(stageForAxis('preposicao_regencia')).toBe(2)
    expect(stageForAxis('phrasal_verb')).toBe(3)
    expect(stageForAxis('verbo')).toBe(1)
  })

  it('never returns generic Léxico label and formats 2-level kicker', () => {
    expect(axisLabel('sistema_verbal')).toBe('Sistema Verbal')
    expect(axisLabel('verbo')).toBe('Verbo')
    expect(axisLabel('preposicao_regencia')).toBe('Preposição e Regência')
    expect(taxonomyKicker('sistema_verbal', 'Present Continuous')).toBe('Sistema Verbal · Present Continuous')
    expect(taxonomyKicker('verbo', 'Verbo')).toBe('Verbo')
  })
})
