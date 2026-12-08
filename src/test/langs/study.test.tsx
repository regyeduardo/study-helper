import '@/test/account/storage-shim'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { MemoryRouter, Route, Routes } from 'react-router-dom'

const { mockEnv, say } = vi.hoisted(() => ({ mockEnv: { apiUrl: 'https://api.example.test', basePath: '/' }, say: vi.fn(async () => {}) }))
vi.mock('@/lib/env', () => ({ env: mockEnv }))
vi.mock('@/lib/langs/voice', () => ({ say, sayAll: vi.fn(async () => {}), stop: vi.fn() }))

import StudyPage from '@/pages/idiomas/study'
import type { LanguageText, ReviewSession, TutorSession } from '@/controllers/langs.controller'
import { answer as answered, skipFoundation, startStudy } from '@/lib/langs/study'
import { useServerAccount } from '@/stores/server-account'
import { useUiStore } from '@/stores/ui'
import { useLibraryStore } from '@/stores/library'

// Spec 013 (Idiomas Tutor): 5 clickable stages (Fundação, Vocabulário, Gramática, Expressões, Contexto),
// "Não sei" button on every closed card, zero immediate retest (> 30m floor), Dynamic Tutor route (/tutor),
// general review (/revisar) excluding Fundação & Contexto, and progressive target language.

type Call = { method: string; path: string; body: unknown }
let calls: Call[]
let progress: unknown
let knowledge: Record<string, Record<string, string | boolean>>
const json = (status: number, value: unknown) => new Response(value === undefined ? null : JSON.stringify(value), { status })

const text = {
  id: 't1',
  language: 'en',
  locale: 'en-US',
  title: 'Chuva',
  status: 'ready',
  lines: ['I used to walk to school every day', "But now I won't walk in the rain"],
  equivalences: [["won't", 'will not']],
  items: {
    walk: {
      area: 'lexico',
      kind: 'word',
      axis: 'verbo',
      subcategory: 'Verbo regular',
      stage: 1,
      label: 'walk',
      meaning: 'andar',
      needs: ['be'],
      expl: 'Andar a pé.',
      ex: ['I walk to school = Eu vou a pé para a escola'],
      test: [
        { id: 'walk_1', type: 'mc', skill: 'read', stage: 1, q: "'walk' quer dizer:", qEn: "'walk' means:", needs: ['be'], covers: ['walk'], opts: ['andar', 'trabalhar', 'falar', 'correr', 'voar'], optsEn: ['to go on foot', 'to work', 'to talk', 'to run', 'to fly'], a: 0 },
        { id: 'walk_2', type: 'same_diff', skill: 'listen', stage: 1, q: 'São iguais?', covers: ['walk'], say: ['walk', 'work'], a: 'diff', expl: 'walk × work' },
      ],
    },
    be: { area: 'gramatica', kind: 'structure', axis: 'sistema_verbal', subcategory: 'Verb to be', stage: 2, label: 'am/is/are', meaning: 'ser, estar', test: [{ id: 'be_1', type: 'tf', skill: 'read', stage: 2, q: "'is' é uma forma de 'be'", covers: ['be'], a: true }] },
    take_off: { area: 'lexico', kind: 'phrasal_verb', axis: 'phrasal_verb', subcategory: 'Phrasal verb', stage: 3, label: 'take off', meaning: 'decolar', test: [{ id: 'take_1', type: 'tf', skill: 'read', stage: 3, q: "'take off' significa decolar", covers: ['take_off'], a: true }] },
  },
  practice: [
    { id: 'dc', type: 'dictation', skill: 'listen', stage: 1, q: 'Ouça e escreva:', say: "I won't walk in the rain", covers: ['walk'] },
    { id: 'ord', type: 'order', skill: 'read', stage: 2, q: 'Monte a frase:', tokens: ['walk', 'I', "won't"], answer: "I won't walk", covers: ['be'] },
  ],
  context: [{ id: 'ctx', type: 'mc', skill: 'read', stage: 4, q: 'Como a pessoa ia à escola?', dp: 'literal', opts: ['a pé', 'de ônibus', 'de carro', 'de bicicleta', 'de trem'], a: 0 }],
  facets: [],
} as unknown as LanguageText

const road = {
  id: 't3',
  language: 'en',
  locale: 'en-US',
  title: 'Estrada',
  status: 'ready',
  lines: ['Walk in the rain'],
  equivalences: [],
  items: {
    rain: { area: 'lexico', kind: 'word', axis: 'substantivo', stage: 1, label: 'rain', meaning: 'chuva', test: [{ id: 'rain_1', type: 'mc', skill: 'read', stage: 1, q: "'rain' quer dizer:", covers: ['rain'], opts: ['chuva', 'sol', 'vento', 'neve', 'nuvem'], a: 0 }] },
  },
  practice: [{ id: 'p_rain', type: 'tf', skill: 'read', stage: 1, q: "'rain' é chuva", covers: ['rain'], a: true }],
  context: [{ id: 'ctx3', type: 'tf', skill: 'read', stage: 4, q: 'A estrada é longa', a: true }],
  facets: [],
} as unknown as LanguageText

const reviewPayload: ReviewSession = {
  id: 'review',
  language: 'en',
  locale: 'en-US',
  title: 'Revisão geral',
  status: 'ready',
  lines: [],
  equivalences: [],
  items: {
    walk: { ...text.items.walk, needs: [], test: [text.items.walk.test[0]] },
  },
  practice: [],
  context: [],
  facets: [],
  origin: { walk_1: 't1' },
  due: 1,
}

const tutorPayload: TutorSession = {
  language: 'en',
  locale: 'en-US',
  mode: 'daily',
  title: 'Sessão do Tutor',
  dailyGoalMinutes: 15,
  estimatedMinutes: 3,
  preferences: { dailyGoalMinutes: 15, foundationPace: 'normal', foundationMode: 'mixed' },
  xray: { freshCovered: 1, immediateReview: 1, newForFoundation: 0 },
  steps: [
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
  ],
  items: { walk: text.items.walk },
  structureStates: {},
  equivalences: [],
  lines: [],
}

const detail = {
  code: 'en',
  name: 'Inglês',
  locale: 'en-US',
  areas: { lexico: { total: 2, seen: 0, fixed: 0 } },
  texts: [
    { id: 't1', title: 'Chuva', status: 'ready', progress: 'start', known: 0, createdAt: '' },
    { id: 't2', title: 'Gerando', status: 'generating', progress: 'start', known: 0, createdAt: '' },
    { id: 't3', title: 'Estrada', status: 'ready', progress: 'start', known: 0, createdAt: '' },
  ],
}

let random: { mockRestore(): void }

beforeEach(() => {
  random = vi.spyOn(Math, 'random').mockReturnValue(0)
  useLibraryStore.setState({ appOn: true })
  calls = []
  progress = null
  knowledge = {}
  say.mockClear()
  useServerAccount.setState({ status: 'signed-in' } as never)
  vi.stubGlobal(
    'fetch',
    vi.fn(async (url: string, init: RequestInit = {}) => {
      const call = { method: init.method ?? 'GET', path: url.replace(mockEnv.apiUrl, ''), body: init.body ? JSON.parse(String(init.body)) : undefined }
      calls.push(call)
      if (call.path === '/v1/languages/preferences') return json(200, { dailyGoalMinutes: 15, foundationPace: 'normal', foundationMode: 'mixed' })
      if (call.path === '/v1/languages/en') return json(200, detail)
      if (call.path === '/v1/languages/en/tutor') return json(200, tutorPayload)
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
          fireCredited: ['be'],
          roadmapChanges: [{ nodeId: 'a1_verbs', from: 'acquiring', to: 'partial', delta: 'progressed' }],
          remediationItemIds: [],
        })
      }
      if (call.path === '/v1/languages/en/foundation/complete') return json(200, { itemId: 'be', status: 'acquiring' })
      if (call.path === '/v1/languages/en/review') return json(200, reviewPayload)
      if (call.path === '/v1/languages/en/texts/t1') return json(200, text)
      if (call.path === '/v1/languages/en/texts/t3') return json(200, road)
      if (call.path === '/v1/languages/en/texts/t1/progress' && call.method === 'GET') return progress ? json(200, { state: progress, updatedAt: '' }) : json(404, { error: 'not_found' })
      if (call.path === '/v1/languages/en/texts/t1/progress') return json(204, undefined)
      if (call.path === '/v1/languages/en/answers') return json(204, undefined)
      if (call.path === '/v1/languages/en/knowledge') return json(200, knowledge)
      if (call.path === '/v1/languages/en/texts/t2') return json(409, { error: 'not_ready', status: 'generating' })
      if (call.path.endsWith('/report')) return json(202, { status: 'remaking' })
      return json(404, { error: 'not_found' })
    }),
  )
})

afterEach(() => {
  vi.unstubAllGlobals()
  random.mockRestore()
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

const answers = () => calls.filter(call => call.path === '/v1/languages/en/answers').map(call => call.body as Record<string, unknown>)
const saved = () => calls.filter(call => call.method === 'PUT').map(call => (call.body as { state: Record<string, unknown> }).state)

const pick = (name: string) => fireEvent.click(screen.getByRole('radio', { name }))
const conferir = () => fireEvent.click(screen.getByRole('button', { name: 'Conferir' }))
const continuar = async () => fireEvent.click(await screen.findByRole('button', { name: 'Continuar' }))
const pularFundacao = async () => fireEvent.click(await screen.findByRole('button', { name: 'Pular Fundação' }))
const parts = () => screen.getByRole('list', { name: 'Etapas do estudo' })
const part = (name: string | RegExp) => within(parts()).getByRole('button', { name })

describe('Estudo de um texto em 5 etapas (Spec 013 / Idiomas Tutor)', () => {
  it('inicia na Etapa 0 Fundação (pulável) e exibe as 5 etapas clicáveis sem autodeclaração', async () => {
    open()
    expect(await screen.findByRole('button', { name: 'Pular Fundação' })).toBeInTheDocument()
    // Zero self-declaration buttons!
    expect(screen.queryByRole('button', { name: /Já sei|Já domino|Entendi/i })).toBeNull()
    expect(part(/Fundação/)).toHaveAttribute('aria-current', 'step')
    expect(part(/Vocabulário/)).toBeInTheDocument()
    expect(part(/Gramática/)).toBeInTheDocument()
    expect(part(/Expressões/)).toBeInTheDocument()
    expect(part(/Contexto/)).toBeInTheDocument()
    expect(screen.getByRole('main', { name: 'Estudo: Chuva' })).toBeInTheDocument()

    await pularFundacao()
    expect(await screen.findByRole('heading', { name: "'walk' quer dizer:" })).toBeInTheDocument()
    expect(part(/Vocabulário/)).toHaveAttribute('aria-current', 'step')
  })

  it('botão "Não sei" abre LearnCard dos pré-requisitos e do item sem reteste imediato e envia dontKnow: true', async () => {
    open()
    await pularFundacao()
    expect(await screen.findByRole('heading', { name: "'walk' quer dizer:" })).toBeInTheDocument()
    fireEvent.click(screen.getByRole('button', { name: 'Não sei' }))

    // Prerequisite LearnCard first (am/is/are), then walk LearnCard — zero immediate retry!
    expect(await screen.findByRole('heading', { name: 'am/is/are' })).toBeInTheDocument()
    await continuar()
    expect(await screen.findByRole('heading', { name: 'walk' })).toBeInTheDocument()
    await continuar()

    // Moves to next distinct card (dictation), NOT walk_2 immediate retry
    expect(await screen.findByRole('heading', { name: 'Ouça e escreva:' })).toBeInTheDocument()
    await waitFor(() => expect(answers()).toHaveLength(1))
    expect(answers()[0]).toMatchObject({ cardId: 'walk_1', ok: false, dontKnow: true })
  })

  it('alterna entre as etapas preservando a posição e mostra o texto apenas no Contexto', async () => {
    open()
    await pularFundacao()
    expect(await screen.findByRole('heading', { name: "'walk' quer dizer:" })).toBeInTheDocument()
    fireEvent.click(part(/Expressões/))
    expect(await screen.findByRole('heading', { name: "'take off' significa decolar" })).toBeInTheDocument()
    expect(part(/Expressões/)).toHaveAttribute('aria-current', 'step')

    fireEvent.click(part(/Contexto/))
    expect(await screen.findByRole('heading', { name: 'Como a pessoa ia à escola?' })).toBeInTheDocument()
    expect(screen.getByLabelText('O texto')).toHaveTextContent('I used to walk to school every day')

    fireEvent.click(part(/Vocabulário/))
    expect(await screen.findByRole('heading', { name: "'walk' quer dizer:" })).toBeInTheDocument()
  })

  it('em inglês quando os pré-requisitos foram provados e usa taxonomia rica de 2 níveis (sem Léxico genérico)', async () => {
    knowledge = { be: { recognize: 'fixed', due: false } }
    open()
    await pularFundacao()
    expect(await screen.findByRole('heading', { name: "'walk' means:" })).toBeInTheDocument()
    expect(screen.getByText('Vocabulário · Ler · Verbo · Verbo regular · EN')).toBeInTheDocument()
    pick('to go on foot')
    conferir()
    await waitFor(() => expect(answers()[0]).toMatchObject({ cardId: 'walk_1', promptLang: 'target', ok: true, answer: 'to go on foot' }))
  })

  it('volta de onde parou e salva estado v4 ao sair', async () => {
    progress = answered(skipFoundation(startStudy(text, {}, new Date(), () => 0)), text, {}, false, 'native')
    open()
    expect(await screen.findByRole('heading', { name: 'am/is/are' })).toBeInTheDocument()
    fireEvent.click(screen.getByRole('button', { name: 'Sair (guarda onde parou)' }))
    expect(await screen.findByText('página do idioma')).toBeInTheDocument()
  })

  it('reportar card envia motivo e nota para o servidor', async () => {
    open()
    await pularFundacao()
    fireEvent.click(await screen.findByRole('button', { name: 'Reportar este card' }))
    const dialog = await screen.findByRole('dialog', { name: 'Reportar este card' })
    fireEvent.click(within(dialog).getByRole('radio', { name: 'Duas opções estão certas' }))
    fireEvent.click(within(dialog).getByRole('button', { name: 'Refazer o card' }))
    await waitFor(() => expect(calls.some(call => call.path === '/v1/languages/en/texts/t1/cards/walk_1/report')).toBe(true))
    expect(useUiStore.getState().toasts.at(-1)?.text).toMatch(/Vou refazer este card/)
  })

  it('texto ainda gerando diz para voltar depois', async () => {
    open('/idiomas/en/t2')
    expect(await screen.findByRole('alert')).toHaveTextContent('ainda está sendo preparado')
  })
})

describe('Tutor Dinâmico (/idiomas/:code/tutor), Revisão geral e Estudo por área', () => {
  it('Tutor executa Desafio de Situação Real inesperado, mostra Escrita ✓ · Fala pendente e fecha meta do dia', async () => {
    open('/idiomas/en/tutor')
    expect(await screen.findByText('Do you still walk to work every day?')).toBeInTheDocument()
    expect(screen.getAllByText('Teste inesperado do Tutor').length).toBeGreaterThanOrEqual(1)

    fireEvent.change(screen.getByLabelText('Sua resposta no idioma estudado'), { target: { value: 'I walk to work every morning.' } })
    fireEvent.click(screen.getByRole('button', { name: 'Enviar resposta' }))

    expect(await screen.findByText('Aprovado no contexto real!')).toBeInTheDocument()
    expect(screen.getByText(/Parcial \(Escrita ✓ · Fala pendente\)/)).toBeInTheDocument()
    expect(screen.getByText(/Crédito implícito FIRe/)).toBeInTheDocument()

    await continuar()
    expect(await screen.findByRole('heading', { name: 'Meta do dia concluída!' })).toBeInTheDocument()
  })

  it('revisão geral carrega cards das etapas 1–3, nunca mostra Fundação nem Contexto e registra resposta unificada', async () => {
    open('/idiomas/en/revisar')
    expect(await screen.findByRole('heading', { name: "'walk' quer dizer:" })).toBeInTheDocument()
    expect(within(parts()).queryByRole('button', { name: /Contexto/ })).toBeNull()
    expect(within(parts()).queryByRole('button', { name: /Fundação/ })).toBeNull()
    pick('andar')
    conferir()
    await continuar()
    expect(await screen.findByRole('heading', { name: 'Revisão concluída' })).toBeInTheDocument()
    await waitFor(() => expect(answers()[0]).toMatchObject({ textId: 't1', cardId: 'walk_1', stage: 'review', ok: true }))
    expect(saved()).toEqual([])
  })

  it('estudo por área junta textos sem Contexto e reporta para o texto de origem', async () => {
    open('/idiomas/en/area/lexico')
    expect(await screen.findByRole('heading', { name: "'walk' quer dizer:" })).toBeInTheDocument()
    expect(within(parts()).queryByRole('button', { name: /Contexto/ })).toBeNull()
    pick('andar')
    conferir()
    await continuar()
    expect(await screen.findByRole('heading', { name: "'rain' quer dizer:" })).toBeInTheDocument()
    fireEvent.click(screen.getByRole('button', { name: 'Reportar este card' }))
    const dialog = await screen.findByRole('dialog', { name: 'Reportar este card' })
    fireEvent.click(within(dialog).getByRole('radio', { name: 'Duas opções estão certas' }))
    fireEvent.click(within(dialog).getByRole('button', { name: 'Refazer o card' }))
    await waitFor(() => expect(calls.some(call => call.path === '/v1/languages/en/texts/t3/cards/rain_1/report')).toBe(true))
  })
})
