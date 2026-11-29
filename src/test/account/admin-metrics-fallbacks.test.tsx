import '@/test/account/storage-shim'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { MemoryRouter } from 'react-router-dom'

const { mockEnv } = vi.hoisted(() => ({ mockEnv: { apiUrl: 'https://api.example.test', basePath: '/' } }))
vi.mock('@/lib/env', () => ({ env: mockEnv }))

import AdminPage from '@/pages/admin'
import { useServerAccount } from '@/stores/server-account'
import { useUiStore } from '@/stores/ui'

const ME = {
  user: { id: 'u1', email: 'dono@exemplo.com', name: 'Dono', photoUrl: null, status: 'enabled', appEnabled: true, admin: true, deleteAt: null, hasPassword: false, hasGoogle: true },
  requireCode: true,
  device: { id: 'd1', name: 'Chrome' },
  space: { notes: 0, media: 0, reserved: 0, limit: 10737418240, warnAt: 0.9 },
}

const USES = {
  providers: [
    { id: 'p-or', type: 'openrouter', name: 'OpenRouter', key: '', base: '' },
    { id: 'p-oa', type: 'openai', name: 'OpenAI', key: '', base: '' },
  ],
  models: [
    { uid: 'm-sonnet', pid: 'p-or', mid: 'anthropic/claude-sonnet-4.6', name: 'Claude Sonnet 4.6' },
    { uid: 'm-gpt', pid: 'p-oa', mid: 'gpt-5.4', name: 'GPT-5.4' },
    { uid: 'm-gem', pid: 'p-or', mid: 'google/gemini-2.5-pro', name: 'Gemini 2.5 Pro' },
  ],
  defaults: { estudo: 'm-sonnet' },
  steps: {},
}

const METRICS = {
  window: '7d',
  from: '2026-11-22T00:00:00Z',
  to: '2026-11-29T00:00:00Z',
  summary: {
    totalCalls: 42,
    totalJobs: 15,
    successRate: 0.95,
    avgDurationMs: 4200,
    p95DurationMs: 11500,
    avgTtftMs: 1400,
    fallbackCount: 3,
    fallbackRate: 0.07,
    truncationCount: 2,
    degradedCount: 2,
    failedCount: 1,
    totalInputTokens: 200000,
    totalOutputTokens: 45000,
    totalCachedInputTokens: 80000,
    cacheReuseRate: 0.4,
    totalCostUsd: 0.74,
  },
  byKind: [
    { jobKind: 'write', jobs: 10, calls: 20, successRate: 1, avgDurationMs: 3800, p95DurationMs: 8200, avgTtftMs: 1200, fallbackCount: 1, degradedCount: 1, cacheReuseRate: 0.5, costUsd: 0.42 },
    { jobKind: 'ata', jobs: 5, calls: 22, successRate: 0.91, avgDurationMs: 4600, p95DurationMs: 11500, avgTtftMs: null, fallbackCount: 2, degradedCount: 1, cacheReuseRate: 0.3, costUsd: 0.32 },
  ],
  byStage: [
    { jobKind: 'ata', stage: 'ata.estado_final', calls: 5, successRate: 1, avgDurationMs: 5100, p95DurationMs: 9200, avgAttempts: 1.2, fallbackCount: 1, truncationCount: 1, cacheReuseRate: 0.6, costUsd: 0.14 },
  ],
  byModel: [
    { provider: 'openrouter', model: 'anthropic/claude-sonnet-4.6', calls: 39, successRate: 0.97, avgDurationMs: 4000, p95DurationMs: 10200, avgTtftMs: 1350, fallbackCount: 0, cacheReuseRate: 0.42, costUsd: 0.65 },
    { provider: 'openai', model: 'gpt-5.4', calls: 3, successRate: 1, avgDurationMs: 5200, p95DurationMs: 7000, avgTtftMs: 1800, fallbackCount: 3, cacheReuseRate: 0.2, costUsd: 0.09 },
  ],
  recentJobs: [
    {
      jobId: 'job-abc',
      jobKind: 'ata',
      userEmail: 'ana@exemplo.com',
      status: 'degraded',
      stagesCount: 2,
      totalDurationMs: 9300,
      ttftMs: 1100,
      totalAttempts: 3,
      usedFallback: true,
      degradedEvents: ['truncation_retry'],
      inputTokens: 12000,
      outputTokens: 3400,
      cachedInputTokens: 6000,
      costUsd: 0.11,
      models: ['anthropic/claude-sonnet-4.6', 'gpt-5.4'],
      createdAt: '2026-11-29T13:00:00Z',
    },
  ],
}

const JOB_STEPS = {
  jobId: 'job-abc',
  steps: [
    {
      id: 'st-1',
      stage: 'ata.estado_final',
      useName: 'ata',
      provider: 'openai',
      model: 'gpt-5.4',
      isFallback: true,
      fallbackFromModel: 'anthropic/claude-sonnet-4.6',
      fallbackReason: 'http_502',
      status: 'degraded',
      finishReason: 'stop',
      attempts: 2,
      durationMs: 5200,
      ttftMs: 1100,
      inputTokens: 12000,
      outputTokens: 3400,
      cachedInputTokens: 6000,
      reasoningTokens: 0,
      costUsd: 0.11,
      costEstimated: true,
      degradationEvents: ['truncation_retry'],
      errorCode: null,
      errorMessage: null,
      createdAt: '2026-11-29T13:00:00Z',
    },
  ],
}

let puts: unknown[]
let metricUrls: string[]

beforeEach(() => {
  puts = []
  metricUrls = []
  useServerAccount.setState({ me: null, status: 'unknown' })
  useUiStore.setState({ overlay: null, toasts: [] })
  vi.stubGlobal(
    'fetch',
    vi.fn(async (url: string, init: RequestInit = {}) => {
      const path = url.replace(mockEnv.apiUrl, '')
      const json = (status: number, value: unknown) => new Response(JSON.stringify(value), { status })
      if (path === '/v1/me') return json(200, ME)
      if (path === '/v1/admin/codes') return json(200, { codes: [] })
      if (path === '/v1/admin/accounts') {
        return json(200, {
          accounts: [
            {
              id: 'a1',
              name: 'Ana Souza',
              email: 'ana@exemplo.com',
              status: 'enabled',
              appEnabled: true,
              enabledAt: '2026-11-21T11:00:00Z',
              deleteAt: null,
              code: 'K7QM3XRT9PWD',
              seenAt: '2026-11-29T11:30:00Z',
              space: { notes: 1024, media: 2048, limit: 10737418240 },
              ai: { calls: 12, inputTokens: 10000, outputTokens: 2500, cachedInputTokens: 6000, costUsd: 0.48 },
            },
          ],
        })
      }
      if (path === '/v1/admin/ai' && (init.method ?? 'GET') === 'GET') {
        return json(200, {
          providers: ['openrouter', 'openai'],
          known: ['openrouter', 'openai', 'anthropic'],
          uses: USES,
          recommendedFallbacks: {
            estudo: [
              { provider: 'openai', model: 'gpt-5.4', name: 'GPT-5.4' },
              { provider: 'openrouter', model: 'google/gemini-2.5-pro', name: 'Gemini 2.5 Pro' },
            ],
          },
        })
      }
      if (path === '/v1/admin/ai' && init.method === 'PUT') {
        puts.push(JSON.parse(String(init.body)))
        return json(200, JSON.parse(String(init.body)))
      }
      if (path.startsWith('/v1/admin/metrics/jobs/')) return json(200, JOB_STEPS)
      if (path.startsWith('/v1/admin/metrics')) {
        metricUrls.push(path)
        return json(200, METRICS)
      }
      return json(200, { data: [] })
    }),
  )
})

afterEach(() => vi.unstubAllGlobals())

describe('Spec 009 — Modelos de reserva, Desempenho e custo/cache em Contas', () => {
  it('configura, reordena e remove modelos de reserva em IA do app e mostra escada automática quando vazio', async () => {
    render(
      <MemoryRouter initialEntries={['/administracao']}>
        <AdminPage />
      </MemoryRouter>,
    )
    fireEvent.click(await screen.findByRole('tab', { name: 'IA do app' }))
    await screen.findByText(/com chave: openrouter, openai/)
    fireEvent.click(screen.getByRole('tab', { name: 'Padrões por uso' }))

    const estudoBlock = (await screen.findByLabelText('Adicionar modelo de reserva para Estudo')).closest('.ias-fallbacks')! as HTMLElement
    expect(within(estudoBlock).getByText('Automático (escada recomendada do app)')).toBeInTheDocument()
    expect(within(estudoBlock).getByText(/GPT-5.4 → Gemini 2.5 Pro/)).toBeInTheDocument()

    // Add 2 reserves
    fireEvent.change(within(estudoBlock).getByLabelText('Adicionar modelo de reserva para Estudo'), { target: { value: 'm-gpt' } })
    await waitFor(() => expect(puts.length).toBe(1))
    expect((puts[0] as { uses: { fallbacks?: Record<string, string[]> } }).uses.fallbacks?.estudo).toEqual(['m-gpt'])

    fireEvent.change(within(estudoBlock).getByLabelText('Adicionar modelo de reserva para Estudo'), { target: { value: 'm-gem' } })
    await waitFor(() => expect(puts.length).toBe(2))
    expect((puts[1] as { uses: { fallbacks?: Record<string, string[]> } }).uses.fallbacks?.estudo).toEqual(['m-gpt', 'm-gem'])

    // Move second reserve up
    fireEvent.click(within(estudoBlock).getByRole('button', { name: /Subir reserva Gemini 2\.5 Pro/ }))
    await waitFor(() => expect(puts.length).toBe(3))
    expect((puts[2] as { uses: { fallbacks?: Record<string, string[]> } }).uses.fallbacks?.estudo).toEqual(['m-gem', 'm-gpt'])

    // Remove both reserves -> back to automatic
    fireEvent.click(within(estudoBlock).getByRole('button', { name: /Remover reserva Gemini 2\.5 Pro/ }))
    await waitFor(() => expect(puts.length).toBe(4))
    fireEvent.click(within(estudoBlock).getByRole('button', { name: /Remover reserva GPT-5\.4/ }))
    await waitFor(() => expect(puts.length).toBe(5))
    expect(within(estudoBlock).getByText('Automático (escada recomendada do app)')).toBeInTheDocument()
  })

  it('exibe aba Desempenho com KPIs, filtros, alternância comparativa e detalhes sob demanda por trabalho', async () => {
    render(
      <MemoryRouter initialEntries={['/administracao']}>
        <AdminPage />
      </MemoryRouter>,
    )
    fireEvent.click(await screen.findByRole('tab', { name: 'Desempenho' }))

    expect(await screen.findByText('42')).toBeInTheDocument()
    expect(screen.getByText('US$ 0,74')).toBeInTheDocument()
    expect(screen.getByText('40%')).toBeInTheDocument()
    expect(screen.getAllByText('Aula / explicação').length).toBeGreaterThan(0)

    // Switch comparative table to Por etapa and Por modelo
    fireEvent.click(screen.getByRole('button', { name: 'Por etapa' }))
    expect(screen.getByText('ata.estado_final')).toBeInTheDocument()
    fireEvent.click(screen.getByRole('button', { name: 'Por modelo' }))
    expect(screen.getAllByText('anthropic/claude-sonnet-4.6').length).toBeGreaterThan(0)

    // Toggle filter triggers query parameter update
    fireEvent.click(screen.getByLabelText('Só fallbacks'))
    await waitFor(() => expect(metricUrls.some(url => url.includes('onlyFallback=1'))).toBe(true))

    // Expand recent job details
    fireEvent.click(screen.getByRole('button', { name: 'Detalhes' }))
    expect(await screen.findByText(/Reserva de anthropic\/claude-sonnet-4\.6 \(http_502\)/)).toBeInTheDocument()
  })

  it('mostra percentual em cache e custo estimado na coluna IA da aba Contas', async () => {
    render(
      <MemoryRouter initialEntries={['/administracao']}>
        <AdminPage />
      </MemoryRouter>,
    )
    fireEvent.click(await screen.findByRole('tab', { name: 'Contas' }))
    const row = (await screen.findByText('ana@exemplo.com')).closest('tr')!
    expect(within(row).getByText('12 chamadas')).toBeInTheDocument()
    expect(within(row).getByText('60% em cache · US$ 0,48')).toBeInTheDocument()
  })
})
