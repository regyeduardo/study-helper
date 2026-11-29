import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { render, screen } from '@testing-library/react'

import { WaitStatus } from '@/components/ui/WaitStatus'
import type { Wait } from '@/lib/wait'

describe('WaitStatus (spec 009 — progresso real sem travar)', () => {
  beforeEach(() => {
    vi.useFakeTimers()
    vi.setSystemTime(new Date('2026-11-29T15:00:30Z'))
  })

  afterEach(() => {
    vi.useRealTimers()
  })

  it('mostra "última parte" quando lastProgressAt avançou mesmo sem fração nem ritmo', () => {
    const startedAt = Date.parse('2026-11-29T15:00:00Z')
    const wait: Wait = {
      what: 'Escrevendo a nota',
      startedAt,
      lastProgressAt: Date.parse('2026-11-29T15:00:25Z'),
      paces: [],
      normalStepMs: 60_000,
    }
    render(<WaitStatus wait={wait} />)
    expect(screen.getByRole('progressbar', { name: 'Escrevendo a nota' })).toBeInTheDocument()
    expect(screen.getByText(/sem travar: última parte/)).toBeInTheDocument()
  })

  it('mostra "começou" quando lastProgressAt ainda é igual a startedAt', () => {
    const startedAt = Date.parse('2026-11-29T15:00:20Z')
    const wait: Wait = {
      what: 'Na fila da conta',
      startedAt,
      lastProgressAt: startedAt,
      paces: [],
      normalStepMs: 60_000,
    }
    render(<WaitStatus wait={wait} />)
    expect(screen.getByText(/sem travar: começou/)).toBeInTheDocument()
  })
})
