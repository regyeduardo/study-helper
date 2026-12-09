import '@/test/account/storage-shim'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { fireEvent, render, screen, waitFor } from '@testing-library/react'
import { MemoryRouter, Route, Routes } from 'react-router-dom'

const { mockEnv, say } = vi.hoisted(() => ({ mockEnv: { apiUrl: 'https://api.example.test', basePath: '/' }, say: vi.fn(async () => {}) }))
vi.mock('@/lib/env', () => ({ env: mockEnv }))
vi.mock('@/lib/langs/voice', () => ({ say, sayAll: vi.fn(async () => {}), stop: vi.fn(), prefetchVoice: vi.fn() }))

import StudyPage from '@/pages/idiomas/study'
import type { Item, TutorSession } from '@/controllers/langs.controller'
import { useServerAccount } from '@/stores/server-account'
import { useLibraryStore } from '@/stores/library'

// Spec 014 (Phase 5 Convergence — T019):
// Every server study route (/tutor, /:textId, /revisar, /area/:area) routes through the unified Single-Flow Tutor
// (`GET /v1/languages/:code/tutor` with focus query params) with zero legacy 5-stage tab bar, zero "Pular Fundação",
// zero closed MC/TF/chip cards, and clean not_ready / invalid-area error states.

type Call = { method: string; path: string; body: unknown }
let calls: Call[]
const json = (status: number, value: unknown) => new Response(value === undefined ? null : JSON.stringify(value), { status })

const walkItem: Item = {
  area: 'lexico',
  kind: 'word',
  axis: 'verbo',
  subcategory: 'Verbo regular',
  stage: 1,
  label: 'walk',
  meaning: 'andar',
  expl: 'Ir a pé de um lugar a outro.',
  ex: ['I walk to school every day. = Eu vou a pé para a escola todos os dias.'],
  mold: {
    ruleShort: 'Use walk + to + destino para ir a pé.',
    paradigm: { base: 'walk', thirdPerson: 'walks', past: 'walked', participle: 'walked', ing: 'walking' },
    matrix: {
      affirmative: 'I walk to work.',
      negative: "I don't walk to work.",
      question: 'Do you walk to work?',
    },
    trapPtBr: 'Não use "walk of foot"; walk sozinho já significa ir a pé.',
  },
  foundationDrills: [
    {
      gear: 1,
      kind: 'qa',
      directionPt: 'Afirmativa',
      promptPt: 'Responda dizendo que vai a pé:',
      promptTarget: 'Do you walk to work every day?',
      starterCue: 'Yes, I walk...',
      target: 'Yes, I walk to work every day.',
      accept: ['I walk to work every day.'],
    },
  ],
  test: [],
}

const usedToItem: Item = {
  area: 'gramatica',
  kind: 'structure',
  axis: 'sistema_verbal',
  subcategory: 'used to + base verb',
  stage: 2,
  label: 'used to + verbo base',
  meaning: 'hábito passado que mudou',
  expl: 'Fala de algo que era rotina antes e hoje não acontece mais.',
  ex: ['I used to work late. = Eu costumava trabalhar até tarde.'],
  mold: {
    ruleShort: "Com did ou didn't, cai o -d: escreva use to.",
    // Even if legacy data had an unrelated verb paradigm attached, MicroLessonView must NOT render Formas do verbo on sistema_verbal!
    paradigm: { base: 'work', thirdPerson: 'works', past: 'worked', participle: 'worked', ing: 'working' },
    matrix: {
      affirmative: 'I used to work late.',
      negative: "I didn't use to work late.",
      question: 'Did you use to work late?',
    },
    trapPtBr: 'Para hábito atual ("eu costumo"), use usually, nunca use to.',
  },
  foundationDrills: [
    {
      gear: 1,
      kind: 'qa',
      directionPt: 'Negativa',
      promptPt: 'Responda com um hábito que você não tinha:',
      promptTarget: 'Did you use to drive to work?',
      starterCue: "No, I didn't use to...",
      target: "No, I didn't use to drive to work.",
    },
  ],
  test: [],
}

function buildTutorPayload(title: string, mode: 'daily' | 'text' = 'daily', textId?: string, steps?: TutorSession['steps']): TutorSession {
  return {
    language: 'en',
    locale: 'en-US',
    mode,
    textId,
    title,
    dailyGoalMinutes: 15,
    estimatedMinutes: 3,
    preferences: { dailyGoalMinutes: 15, foundationPace: 'normal', foundationMode: 'mixed' },
    xray: { freshCovered: 1, immediateReview: 1, newForFoundation: 1 },
    steps: steps ?? [
      {
        id: 'step_ml_1',
        kind: 'micro_lesson',
        pillar: 'ensino',
        stage: 'foundation',
        reason: 'new_structure',
        estimatedSeconds: 90,
        itemId: 'walk',
      },
    ],
    items: { walk: walkItem, used_to: usedToItem },
    structureStates: {},
    equivalences: [],
    lines: [],
  }
}

beforeEach(() => {
  useLibraryStore.setState({ appOn: true })
  calls = []
  say.mockClear()
  useServerAccount.setState({ status: 'signed-in' } as never)
  vi.stubGlobal(
    'fetch',
    vi.fn(async (url: string, init: RequestInit = {}) => {
      const call = { method: init.method ?? 'GET', path: url.replace(mockEnv.apiUrl, ''), body: init.body ? JSON.parse(String(init.body)) : undefined }
      calls.push(call)
      if (call.path === '/v1/languages/preferences') return json(200, { dailyGoalMinutes: 15, foundationPace: 'normal', foundationMode: 'mixed' })

      if (call.path.startsWith('/v1/languages/en/tutor')) {
        const u = new URL(url)
        const tid = u.searchParams.get('textId') ?? ''
        const area = u.searchParams.get('area') ?? ''
        const source = u.searchParams.get('source') ?? ''
        if (tid === 't2') return json(409, { error: 'not_ready', status: 'generating' })
        if (tid === 't1') {
          return json(
            200,
            buildTutorPayload('Chuva', 'text', 't1', [
              {
                id: 'step_ml_used_to',
                kind: 'micro_lesson',
                pillar: 'ensino',
                stage: 'foundation',
                reason: 'new_structure',
                estimatedSeconds: 90,
                itemId: 'used_to',
              },
              {
                id: 'step_ml_walk',
                kind: 'micro_lesson',
                pillar: 'ensino',
                stage: 'foundation',
                reason: 'new_structure',
                estimatedSeconds: 90,
                itemId: 'walk',
              },
            ]),
          )
        }
        if (area === 'lexico') {
          return json(200, buildTutorPayload('Vocabulário'))
        }
        if (source === 'standalone') {
          return json(200, buildTutorPayload('Termos avulsos'))
        }
        return json(
          200,
          buildTutorPayload('Sessão do Tutor', 'daily', undefined, [
            {
              id: 'step_rc_1',
              kind: 'unexpected_challenge',
              stage: 'grammar',
              reason: 'unexpected_test',
              estimatedSeconds: 120,
              unexpected: true,
              challenge: {
                id: 'ch_1',
                challengeKey: 'ch_cafe',
                stage: 2,
                cefr: 'A2',
                recommendedChannel: 'write',
                situationPt: 'Um amigo pergunta se você ainda vai a pé para o trabalho.',
                promptText: 'Do you still walk to work every day?',
                targetItemIds: ['walk'],
              },
            },
          ]),
        )
      }

      if (call.path === '/v1/languages/en/callan/answer') {
        const b = call.body as { response: string }
        return json(200, {
          pass: true,
          rating: 'good',
          channel: 'write',
          transcript: b.response,
          needsImmediateRepeat: false,
          modelSentence: b.response,
          feedbackPt: 'Estrutura aplicada com naturalidade.',
          reactionMs: 1800,
          state: { itemId: 'used_to', status: 'acquiring', priority: 'critical' },
        })
      }

      if (call.path === '/v1/languages/en/assess-context') {
        return json(200, {
          pass: true,
          channel: 'write',
          transcript: 'I walk to work every morning.',
          overallFeedbackPt: 'Excelente resposta natural!',
          correction: 'I walk to work every morning.',
          itemResults: [
            {
              itemId: 'walk',
              passed: true,
              avoided: false,
              feedbackPt: 'Usou walk corretamente.',
              newStatus: 'partial',
              writtenProven: true,
              spokenProven: false,
              dueAt: '2026-12-09T12:00:00Z',
            },
          ],
          fireCredited: ['used_to'],
          roadmapChanges: [{ nodeId: 'a1_verbs', from: 'acquiring', to: 'partial', delta: 'progressed' }],
          remediationItemIds: [],
        })
      }
      if (call.path === '/v1/languages/en/foundation/complete') return json(200, { itemId: 'walk', status: 'acquiring' })
      return json(404, { error: 'not_found' })
    }),
  )
})

afterEach(() => {
  vi.unstubAllGlobals()
})

function open(route = '/idiomas/en/t1') {
  return render(
    <MemoryRouter initialEntries={[route]}>
      <Routes>
        <Route path="/idiomas/:code/tutor" element={<StudyPage />} />
        <Route path="/idiomas/:code/revisar" element={<StudyPage />} />
        <Route path="/idiomas/:code/area/:area" element={<StudyPage />} />
        <Route path="/idiomas/:code/:textId" element={<StudyPage />} />
        <Route path="/idiomas/:code" element={<p>página do idioma</p>} />
      </Routes>
    </MemoryRouter>,
  )
}

describe('Fluxo Único do Tutor em todas as rotas de estudo (Spec 014 / T019)', () => {
  it('abre texto (/idiomas/:code/:textId) no Fluxo Único com ?textId=t1, sem abas de 5 etapas, sem Pular Fundação e sem Formas do verbo em estruturas', async () => {
    open('/idiomas/en/t1')
    expect(await screen.findByRole('heading', { name: 'used to + verbo base' })).toBeInTheDocument()
    expect(calls.some(c => c.path === '/v1/languages/en/tutor?textId=t1')).toBe(true)

    // Zero legacy 5-stage UI or passive self-declaration
    expect(screen.queryByRole('button', { name: /Pular Fundação/i })).toBeNull()
    expect(screen.queryByRole('list', { name: 'Etapas do estudo' })).toBeNull()
    expect(screen.queryByRole('button', { name: /Já sei|Já domino|Entendi/i })).toBeNull()
    // Non-verb structure must NOT show Formas do verbo
    expect(screen.queryByText('Formas do verbo')).toBeNull()

    // Semantic Callan response (different lexical choice than preset target!) passes via /callan/answer gear=1
    fireEvent.click(screen.getByRole('button', { name: /Digitar|Teclado/i }))
    fireEvent.change(screen.getByPlaceholderText(/Digite a frase completa/i), {
      target: { value: "No, I didn't use to take the bus to work." },
    })
    fireEvent.click(screen.getByRole('button', { name: /Testar frase|Enviar/i }))
    expect(await screen.findByText(/Estrutura aplicada com naturalidade/i)).toBeInTheDocument()
    fireEvent.click(screen.getByRole('button', { name: /Concluir ensino/i }))

    // Next step is a true lexical verb (axis === 'verbo') -> DOES show Formas do verbo
    expect(await screen.findByRole('heading', { name: 'walk' })).toBeInTheDocument()
    expect(screen.getByText('Formas do verbo')).toBeInTheDocument()
  })

  it('texto ainda gerando exibe aviso claro para voltar em alguns minutos', async () => {
    open('/idiomas/en/t2')
    expect(await screen.findByRole('alert')).toHaveTextContent('ainda está sendo preparado')
  })

  it('Tutor (/idiomas/:code/tutor) executa desafio inesperado, comprova Escrita ✓ · Fala pendente e fecha meta do dia', async () => {
    open('/idiomas/en/tutor')
    expect(await screen.findByText('Do you still walk to work every day?')).toBeInTheDocument()
    expect(screen.getAllByText('Teste inesperado do Tutor').length).toBeGreaterThanOrEqual(1)

    fireEvent.change(screen.getByLabelText('Sua resposta no idioma estudado'), { target: { value: 'I walk to work every morning.' } })
    fireEvent.click(screen.getByRole('button', { name: 'Enviar resposta' }))

    expect(await screen.findByText('Aprovado no contexto real!')).toBeInTheDocument()
    expect(screen.getByText(/Parcial \(Escrita ✓ · Fala pendente\)/)).toBeInTheDocument()
    expect(screen.getByText(/Crédito implícito FIRe/)).toBeInTheDocument()

    fireEvent.click(await screen.findByRole('button', { name: 'Continuar' }))
    expect(await screen.findByRole('heading', { name: 'Meta do dia concluída!' })).toBeInTheDocument()
  })

  it('rotas /revisar?source=standalone e /area/:area entram no Fluxo Único com filtros dedicados', async () => {
    const rev = open('/idiomas/en/revisar?source=standalone')
    expect(await screen.findByRole('heading', { name: 'walk' })).toBeInTheDocument()
    expect(calls.some(c => c.path === '/v1/languages/en/tutor?source=standalone')).toBe(true)
    expect(screen.queryByRole('list', { name: 'Etapas do estudo' })).toBeNull()
    rev.unmount()

    const area = open('/idiomas/en/area/lexico')
    expect(await screen.findByRole('heading', { name: 'walk' })).toBeInTheDocument()
    expect(calls.some(c => c.path === '/v1/languages/en/tutor?area=lexico')).toBe(true)
    expect(screen.queryByRole('list', { name: 'Etapas do estudo' })).toBeNull()
    area.unmount()
  })

  it('Sair retorna para a página do idioma', async () => {
    open('/idiomas/en/t1')
    expect(await screen.findByRole('heading', { name: 'used to + verbo base' })).toBeInTheDocument()
    fireEvent.click(screen.getByRole('button', { name: 'Sair' }))
    expect(await screen.findByText('página do idioma')).toBeInTheDocument()
  })
})
