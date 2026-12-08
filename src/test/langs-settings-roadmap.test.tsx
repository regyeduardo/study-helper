import '@/test/account/storage-shim'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { fireEvent, render, screen, waitFor, within } from '@testing-library/react'

const { mockEnv } = vi.hoisted(() => ({ mockEnv: { apiUrl: 'https://api.example.test', basePath: '/' } }))
vi.mock('@/lib/env', () => ({ env: mockEnv }))

import { LanguageSettingsTab } from '@/components/dialogs/LanguageSettingsTab'
import { useLibraryStore } from '@/stores/library'
import { useServerAccount } from '@/stores/server-account'

type Call = { method: string; path: string; body: unknown }
let calls: Call[]
const json = (status: number, value: unknown) => new Response(JSON.stringify(value), { status })

const sampleRoadmap = {
  language: 'en',
  estimatedCefr: 'A2',
  calibrated: true,
  summary: { total: 4, mastered: 1, partial: 1, acquiring: 0, regressed: 1, unseen: 1 },
  recentProgressions: [{ nodeId: 'a1_be', title: 'Verbo to be (ser/estar)', cefr: 'A1', at: '2026-12-08T10:00:00Z' }],
  recentRegressions: [{ nodeId: 'a2_past', title: 'Past Simple', cefr: 'A2', at: '2026-12-08T11:00:00Z' }],
  levels: [
    {
      cefr: 'A1',
      label: 'Iniciante',
      mastered: 1,
      partial: 0,
      total: 1,
      nodes: [
        {
          id: 'a1_be',
          cefr: 'A1',
          axis: 'sistema_verbal',
          category: 'verb_system',
          title: 'Verbo to be (ser/estar)',
          description: 'Presente de be',
          prerequisites: [],
          status: 'mastered',
          evidenceCount: 3,
        },
      ],
    },
    {
      cefr: 'A2',
      label: 'Básico',
      mastered: 0,
      partial: 1,
      total: 2,
      nodes: [
        {
          id: 'a2_past',
          cefr: 'A2',
          axis: 'sistema_verbal',
          category: 'verb_system',
          title: 'Past Simple',
          description: 'Passado simples',
          prerequisites: ['a1_be'],
          status: 'regressed',
          evidenceCount: 2,
          lastDelta: 'regressed',
        },
        {
          id: 'a2_going_to',
          cefr: 'A2',
          axis: 'sistema_verbal',
          category: 'verb_system',
          title: 'Going to (planos)',
          description: 'Futuro planejado',
          prerequisites: ['a1_be'],
          status: 'partial',
          evidenceCount: 1,
        },
      ],
    },
  ],
}

beforeEach(() => {
  calls = []
  useLibraryStore.setState({ appOn: true })
  useServerAccount.setState({ status: 'signed-in' } as never)
  vi.stubGlobal(
    'fetch',
    vi.fn(async (url: string, init: RequestInit = {}) => {
      const call = { method: init.method ?? 'GET', path: url.replace(mockEnv.apiUrl, ''), body: init.body ? JSON.parse(String(init.body)) : undefined }
      calls.push(call)
      if (call.path === '/v1/languages/preferences' && call.method === 'GET') {
        return json(200, { dailyGoalMinutes: 15, foundationPace: 'normal', foundationMode: 'mixed' })
      }
      if (call.path === '/v1/languages/preferences' && call.method === 'PUT') {
        return json(200, call.body)
      }
      if (call.path === '/v1/languages') {
        return json(200, { languages: [{ code: 'en', name: 'Inglês', locale: 'en-US', items: 10, seen: 5, fixed: 2, due: 1, texts: 1 }] })
      }
      if (call.path === '/v1/languages/en/roadmap') {
        return json(200, sampleRoadmap)
      }
      return json(404, { error: 'not_found' })
    }),
  )
})

afterEach(() => vi.unstubAllGlobals())

describe('Configurações › Idiomas (Meta diária, Etapa 0 e Roadmap A1–C2 somente leitura)', () => {
  it('carrega e salva meta diária em minutos e ritmo Callan 2×', async () => {
    render(<LanguageSettingsTab />)
    const btn30 = await screen.findByRole('button', { name: '30 min' })
    fireEvent.click(btn30)
    await waitFor(() => expect(calls.some(c => c.method === 'PUT' && c.path === '/v1/languages/preferences')).toBe(true))
    expect(calls.find(c => c.method === 'PUT')?.body).toEqual({
      dailyGoalMinutes: 30,
      foundationPace: 'normal',
      foundationMode: 'mixed',
    })

    fireEvent.click(screen.getByRole('radio', { name: /Ritmo rápido Callan/ }))
    await waitFor(() => expect(calls.filter(c => c.method === 'PUT')).toHaveLength(2))
    expect(calls.filter(c => c.method === 'PUT')[1].body).toMatchObject({ foundationPace: 'fast_2x' })
  })

  it('exibe Roadmap A1–C2 com progressões e regressões e sem botões para escolher nós manualmente', async () => {
    render(<LanguageSettingsTab />)
    expect(await screen.findByText('A2')).toBeInTheDocument()
    expect(screen.getByText(/Regressões detectadas/)).toBeInTheDocument()
    expect(screen.getByText(/Progressões recentes/)).toBeInTheDocument()
    expect(screen.getByText('Precisa reforço')).toBeInTheDocument()

    const levels = screen.getByLabelText('Níveis A1 a C2')
    // Strictly read-only (SC-005 / FR-009): zero buttons or links inside Roadmap nodes!
    expect(within(levels).queryAllByRole('button')).toHaveLength(0)
    expect(within(levels).queryAllByRole('link')).toHaveLength(0)
  })
})
