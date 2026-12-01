import type { Card, Item } from '@/controllers/langs.controller'
import { textContextProblem } from '@/lib/langs/generate/validate'

export type StudyStageNum = 1 | 2 | 3 | 4
export type StageSlug = 'vocab' | 'grammar' | 'expressions' | 'context'

export const STAGE_META: Record<StageSlug, { num: StudyStageNum; label: string; short: string; description: string }> = {
  vocab: { num: 1, label: 'Vocabulário', short: 'Vocabulário', description: 'Palavras simples e termos básicos' },
  grammar: { num: 2, label: 'Gramática', short: 'Gramática', description: 'Estruturas, tempos verbais, pronúncia e escrita' },
  expressions: { num: 3, label: 'Expressões', short: 'Expressões', description: 'Phrasal verbs, collocations, expressões e usos naturais' },
  context: { num: 4, label: 'Contexto', short: 'Contexto', description: 'Compreensão pura do texto (não entra na revisão geral)' },
}

export const STAGE_SLUGS: StageSlug[] = ['vocab', 'grammar', 'expressions', 'context']
export const REUSABLE_STAGE_SLUGS: Exclude<StageSlug, 'context'>[] = ['vocab', 'grammar', 'expressions']

/** Deterministic mapping of (area, kind) to stages 1, 2, or 3 — exact mirror of api/internal/langs/stages.go ($0 tokens). */
export function stageOf(area: string, kind: string): 1 | 2 | 3 {
  const a = (area ?? '').trim().toLowerCase()
  const k = (kind ?? '').trim().toLowerCase()
  if (['phrasal_verb', 'collocation', 'idiom', 'fixed_expression', 'sense', 'function', 'discourse'].includes(k)) return 3
  if (['structure', 'contraction', 'spoken_form', 'sound', 'stress', 'linking', 'spelling', 'register'].includes(k)) return 2
  if (k === 'word') return 1
  if (a === 'semantica' || a === 'pragmatica') return 3
  if (a === 'gramatica' || a === 'fonologia' || a === 'ortografia' || a === 'registro') return 2
  return 1
}

export function stageSlug(stage: number | undefined): StageSlug {
  if (stage === 2) return 'grammar'
  if (stage === 3) return 'expressions'
  if (stage === 4) return 'context'
  return 'vocab'
}

export function stageLabel(stage: number | StageSlug | undefined): string {
  if (typeof stage === 'string' && stage in STAGE_META) return STAGE_META[stage as StageSlug].label
  return STAGE_META[stageSlug(typeof stage === 'number' ? stage : 1)].label
}

export function itemStage(item: Pick<Item, 'area' | 'kind' | 'stage'> | undefined): 1 | 2 | 3 {
  if (!item) return 1
  if (item.stage === 1 || item.stage === 2 || item.stage === 3) return item.stage
  return stageOf(item.area, item.kind)
}

export function cardStage(card: Card, items: Record<string, Item>, isContext = false): StudyStageNum {
  if (isContext || card.stage === 4 || Boolean(card.dp?.trim()) || Boolean(textContextProblem(card))) return 4
  if (card.stage === 1 || card.stage === 2 || card.stage === 3) return card.stage
  let best: 1 | 2 | 3 = 1
  for (const id of card.covers ?? []) {
    const st = itemStage(items[id])
    if (st > best) best = st
  }
  return best
}
