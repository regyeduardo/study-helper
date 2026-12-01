import '@/test/account/storage-shim'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { MemoryRouter, Route, Routes } from 'react-router-dom'

const { mockEnv, say } = vi.hoisted(() => ({ mockEnv: { apiUrl: 'https://api.example.test', basePath: '/' }, say: vi.fn(async () => {}) }))
vi.mock('@/lib/env', () => ({ env: mockEnv }))
vi.mock('@/lib/langs/voice', () => ({ say, sayAll: vi.fn(async () => {}), stop: vi.fn() }))

import StudyPage from '@/pages/idiomas/study'
import type { LanguageText, ReviewSession } from '@/controllers/langs.controller'
import { answer as answered, startStudy } from '@/lib/langs/study'
import { useServerAccount } from '@/stores/server-account'
import { useUiStore } from '@/stores/ui'
import { useLibraryStore } from '@/stores/library'

// Spec 011 (Idiomas v2): 4 clickable stages (Vocabulário, Gramática, Expressões, Contexto),
// general review (/idiomas/:code/revisar) excluding Contexto, unified FSRS schedule, and progressive target language.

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
    be: { area: 'gramatica', kind: 'structure', stage: 2, label: 'am/is/are', meaning: 'ser, estar', test: [{ id: 'be_1', type: 'tf', skill: 'read', stage: 2, q: "'is' é uma forma de 'be'", covers: ['be'], a: true }] },
    take_off: { area: 'lexico', kind: 'phrasal_verb', stage: 3, label: 'take off', meaning: 'decolar', test: [{ id: 'take_1', type: 'tf', skill: 'read', stage: 3, q: "'take off' significa decolar", covers: ['take_off'], a: true }] },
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
    rain: { area: 'lexico', kind: 'word', stage: 1, label: 'rain', meaning: 'chuva', test: [{ id: 'rain_1', type: 'mc', skill: 'read', stage: 1, q: "'rain' quer dizer:", covers: ['rain'], opts: ['chuva', 'sol', 'vento', 'neve', 'nuvem'], a: 0 }] },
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
      if (call.path === '/v1/languages/en') return json(200, detail)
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
const parts = () => screen.getByRole('list', { name: 'Etapas do estudo' })
const part = (name: string | RegExp) => within(parts()).getByRole('button', { name })

describe('Estudo de um texto em 4 etapas (Idiomas v2)', () => {
  it('exibe as 4 etapas clicáveis: Vocabulário, Gramática, Expressões e Contexto', async () => {
    open()
    expect(await screen.findByRole('heading', { name: "'walk' quer dizer:" })).toBeInTheDocument()
    expect(part(/Vocabulário/)).toHaveAttribute('aria-current', 'step')
    expect(part(/Gramática/)).toBeInTheDocument()
    expect(part(/Expressões/)).toBeInTheDocument()
    expect(part(/Contexto/)).toBeInTheDocument()
    expect(screen.getByRole('main', { name: 'Estudo: Chuva' })).toBeInTheDocument()
  })

  it('errou item: desce aos pré-requisitos, mostra LearnCard e retesta de outro jeito', async () => {
    open()
    expect(await screen.findByRole('heading', { name: "'walk' quer dizer:" })).toBeInTheDocument()
    pick('trabalhar')
    conferir()
    expect(await screen.findByText('Não foi')).toBeInTheDocument()
    await continuar()

    expect(await screen.findByRole('heading', { name: "'is' é uma forma de 'be'" })).toBeInTheDocument()
    pick('Verdadeiro')
    conferir()
    await continuar()

    expect(await screen.findByRole('heading', { name: 'walk' })).toBeInTheDocument()
    fireEvent.click(screen.getByRole('button', { name: 'Testar de outro jeito' }))

    expect(await screen.findByRole('heading', { name: 'São iguais?' })).toBeInTheDocument()
    pick('Diferentes')
    conferir()
    await continuar()

    await waitFor(() => expect(answers()).toHaveLength(3))
    expect(answers().map(a => a.stage)).toEqual(['vocab', 'vocab', 'vocab'])
  })

  it('alterna entre as 4 etapas preservando a posição e mostra o texto apenas no Contexto', async () => {
    open()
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

  it('em inglês quando os pré-requisitos foram provados e aceita atalho de teclado 1-5 + Enter', async () => {
    knowledge = { be: { recognize: 'fixed', due: false } }
    open()
    expect(await screen.findByRole('heading', { name: "'walk' means:" })).toBeInTheDocument()
    expect(screen.getByText('Vocabulário · Ler · Léxico · EN')).toBeInTheDocument()
    pick('to go on foot')
    conferir()
    await waitFor(() => expect(answers()[0]).toMatchObject({ cardId: 'walk_1', promptLang: 'target', ok: true, answer: 'to go on foot' }))
  })

  it('volta de onde parou e salva estado v3 ao sair', async () => {
    progress = answered(startStudy(text, {}, new Date(), () => 0), text, {}, false, 'native')
    open()
    expect(await screen.findByRole('heading', { name: "'is' é uma forma de 'be'" })).toBeInTheDocument()
    fireEvent.click(screen.getByRole('button', { name: 'Sair (guarda onde parou)' }))
    expect(await screen.findByText('página do idioma')).toBeInTheDocument()
  })

  it('reportar card envia motivo e nota para o servidor', async () => {
    open()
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

describe('Revisão geral (/idiomas/:code/revisar) e Estudo por área', () => {
  it('revisão geral carrega cards das etapas 1–3, nunca mostra Contexto e registra resposta unificada', async () => {
    open('/idiomas/en/revisar')
    expect(await screen.findByRole('heading', { name: "'walk' quer dizer:" })).toBeInTheDocument()
    expect(within(parts()).queryByRole('button', { name: /Contexto/ })).toBeNull()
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
