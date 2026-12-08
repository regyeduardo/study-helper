import type { Card, Item } from '@/controllers/langs.controller'
import { textContextProblem } from '@/lib/langs/generate/validate'

export type StudyStageNum = 0 | 1 | 2 | 3 | 4
export type StageSlug = 'foundation' | 'vocab' | 'grammar' | 'expressions' | 'context'
export type PracticeStageSlug = Exclude<StageSlug, 'foundation'>

export const STAGE_META: Record<StageSlug, { num: StudyStageNum; label: string; short: string; description: string }> = {
  foundation: { num: 0, label: 'Fundação', short: 'Fundação', description: 'Aquisição ativa Callan-Híbrido das estruturas novas (pulável)' },
  vocab: { num: 1, label: 'Vocabulário', short: 'Vocabulário', description: 'Verbos, substantivos, adjetivos, advérbios, pronomes e conectivos' },
  grammar: { num: 2, label: 'Gramática', short: 'Gramática', description: 'Sistema verbal, sintaxe, preposições/regência, sons e escrita' },
  expressions: { num: 3, label: 'Expressões', short: 'Expressões', description: 'Phrasal verbs, collocations, expressões fixas, polissemia e registro' },
  context: { num: 4, label: 'Contexto', short: 'Contexto', description: 'Compreensão pura do texto (não entra na revisão geral)' },
}

export const STAGE_SLUGS: StageSlug[] = ['foundation', 'vocab', 'grammar', 'expressions', 'context']
export const PRACTICE_STAGE_SLUGS: PracticeStageSlug[] = ['vocab', 'grammar', 'expressions', 'context']
export const REUSABLE_STAGE_SLUGS: Exclude<StageSlug, 'foundation' | 'context'>[] = ['vocab', 'grammar', 'expressions']

/** Rich 2-level taxonomy axes replacing vague generic "Léxico" (Spec 013 / FR-004). */
export const AXIS_LABELS: Record<string, string> = {
  verbo: 'Verbo',
  substantivo: 'Substantivo',
  adjetivo: 'Adjetivo',
  adverbio: 'Advérbio',
  pronome: 'Pronome',
  determinante: 'Determinante',
  conjuncao: 'Conjunção',
  sistema_verbal: 'Sistema Verbal',
  sintaxe: 'Sintaxe',
  preposicao_regencia: 'Preposição e Regência',
  sons_escrita: 'Sons e Escrita',
  phrasal_verb: 'Phrasal Verb',
  collocation: 'Collocation',
  expressao_fixa: 'Expressão Fixa',
  polissemia: 'Polissemia',
  registro_pragmatica: 'Registro e Pragmática',
}

export function axisLabel(axis: string | undefined): string {
  const key = (axis ?? '').trim().toLowerCase()
  return AXIS_LABELS[key] ?? 'Vocabulário'
}

export function taxonomyKicker(axis: string | undefined, subcategory: string | undefined): string {
  const main = axisLabel(axis)
  const sub = (subcategory ?? '').trim()
  if (!sub || sub.toLowerCase() === main.toLowerCase() || sub.toLowerCase() === 'léxico' || sub.toLowerCase() === 'lexico') {
    return main
  }
  return `${main} · ${sub}`
}

export function stageForAxis(axis: string | undefined): 1 | 2 | 3 | 0 {
  switch ((axis ?? '').trim().toLowerCase()) {
    case 'sistema_verbal':
    case 'sintaxe':
    case 'preposicao_regencia':
    case 'sons_escrita':
      return 2
    case 'phrasal_verb':
    case 'collocation':
    case 'expressao_fixa':
    case 'polissemia':
    case 'registro_pragmatica':
      return 3
    case 'verbo':
    case 'substantivo':
    case 'adjetivo':
    case 'adverbio':
    case 'pronome':
    case 'determinante':
    case 'conjuncao':
      return 1
    default:
      return 0
  }
}

/** Deterministic mapping of (area, kind, axis) to stages 1, 2, or 3 — exact mirror of api/internal/langs/taxonomy.go ($0 tokens). */
export function stageOf(area: string, kind: string, axis?: string): 1 | 2 | 3 {
  const byAxis = stageForAxis(axis)
  if (byAxis !== 0) return byAxis
  const a = (area ?? '').trim().toLowerCase()
  const k = (kind ?? '').trim().toLowerCase()
  if (['phrasal_verb', 'collocation', 'idiom', 'fixed_expression', 'sense', 'function', 'discourse', 'register'].includes(k)) return 3
  if (['structure', 'contraction', 'spoken_form', 'sound', 'stress', 'linking', 'spelling'].includes(k)) return 2
  if (a === 'semantica' || a === 'pragmatica' || a === 'registro') return 3
  if (a === 'gramatica' || a === 'fonologia' || a === 'ortografia') return 2
  return 1
}

export function stageSlug(stage: number | undefined): StageSlug {
  if (stage === 0) return 'foundation'
  if (stage === 2) return 'grammar'
  if (stage === 3) return 'expressions'
  if (stage === 4) return 'context'
  return 'vocab'
}

export function stageLabel(stage: number | StageSlug | undefined): string {
  if (typeof stage === 'string' && stage in STAGE_META) return STAGE_META[stage as StageSlug].label
  return STAGE_META[stageSlug(typeof stage === 'number' ? stage : 1)].label
}

export function itemStage(item: Pick<Item, 'area' | 'kind' | 'stage' | 'axis'> | undefined): 1 | 2 | 3 {
  if (!item) return 1
  const byAxis = stageForAxis(item.axis)
  if (byAxis !== 0) return byAxis
  if (item.stage === 1 || item.stage === 2 || item.stage === 3) return item.stage
  return stageOf(item.area, item.kind, item.axis)
}

export function cardStage(card: Card, items: Record<string, Item>, isContext = false): 1 | 2 | 3 | 4 {
  if (isContext || card.stage === 4 || Boolean(card.dp?.trim()) || Boolean(textContextProblem(card))) return 4
  if (card.stage === 1 || card.stage === 2 || card.stage === 3) return card.stage
  let best: 1 | 2 | 3 = 1
  for (const id of card.covers ?? []) {
    const st = itemStage(items[id])
    if (st > best) best = st
  }
  return best
}
