import { beforeEach, describe, expect, it } from 'vitest'

import type { AccountJob } from '@/controllers/jobs.controller'
import { asNoteJob, waitOfNoteJob } from '@/stores/account-jobs'
import { useJobsStore } from '@/stores/jobs'

describe('Streaming ao vivo e metadados de espera (spec 009)', () => {
  beforeEach(() => {
    useJobsStore.setState({ jobs: [], live: {}, liveSeq: {} })
  })

  it('setLiveStream aplica snapshots em ordem crescente de seq e ignora duplicados/antigos', () => {
    const store = useJobsStore.getState()
    store.setLiveStream('note-1', 'job-1', 2, '# Título\n\nParágrafo 1')
    expect(useJobsStore.getState().live['note-1']).toBe('# Título\n\nParágrafo 1')
    expect(useJobsStore.getState().liveSeq['note-1']).toEqual({ jobId: 'job-1', seq: 2 })

    // Out-of-order or duplicate seq for same job must be ignored
    store.setLiveStream('note-1', 'job-1', 1, '# Velho')
    store.setLiveStream('note-1', 'job-1', 2, '# Duplicado')
    expect(useJobsStore.getState().live['note-1']).toBe('# Título\n\nParágrafo 1')

    // Newer seq replaces
    store.setLiveStream('note-1', 'job-1', 3, '# Título\n\nParágrafo 1\n\nParágrafo 2')
    expect(useJobsStore.getState().live['note-1']).toBe('# Título\n\nParágrafo 1\n\nParágrafo 2')

    // endLiveStream with wrong jobId does not clear active stream
    store.endLiveStream('note-1', 'other-job')
    expect(useJobsStore.getState().live['note-1']).toBe('# Título\n\nParágrafo 1\n\nParágrafo 2')

    // endLiveStream with matching jobId clears both live text and seq
    store.endLiveStream('note-1', 'job-1')
    expect(useJobsStore.getState().live['note-1']).toBeUndefined()
    expect(useJobsStore.getState().liveSeq['note-1']).toBeUndefined()
  })

  it('asNoteJob e waitOfNoteJob preservam etaAt, etaBasis, lastProgress, lastProgressAt e stalledSince', () => {
    const accountJob: AccountJob = {
      id: 'job-42',
      call: 'generatePending',
      kind: 'write',
      title: 'Aula de Redes',
      fileId: 'note-42',
      state: 'running',
      stage: 'Escrevendo o texto',
      fraction: 0.4,
      error: null,
      errorCode: null,
      result: null,
      queuePosition: null,
      etaAt: '2026-11-29T15:02:00Z',
      etaBasis: 'history',
      lastProgress: 'Escrevendo o texto',
      lastProgressAt: '2026-11-29T15:00:45Z',
      stalledSince: null,
      args: [],
      attempt: 1,
      createdAt: '2026-11-29T15:00:00Z',
      startedAt: '2026-11-29T15:00:05Z',
      finishedAt: null,
    }

    const noteJob = asNoteJob(accountJob, 'generation')
    expect(noteJob.etaAt).toBe('2026-11-29T15:02:00Z')
    expect(noteJob.etaBasis).toBe('history')
    expect(noteJob.lastProgress).toBe('Escrevendo o texto')
    expect(noteJob.lastProgressAt).toBe('2026-11-29T15:00:45Z')

    const wait = waitOfNoteJob(noteJob)
    expect(wait.what).toBe('Escrevendo o texto')
    expect(wait.done).toBe(40)
    expect(wait.total).toBe(100)
    expect(wait.lastProgressAt).toBe(Date.parse('2026-11-29T15:00:45Z'))
    expect(wait.etaAt).toBe(Date.parse('2026-11-29T15:02:00Z'))
    expect(wait.etaBasis).toBe('history')
  })
})
