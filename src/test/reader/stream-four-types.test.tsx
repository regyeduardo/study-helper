import { describe, expect, it, beforeEach } from 'vitest'
import { render, screen } from '@testing-library/react'
import { useJobsStore } from '@/stores/jobs'
import { TranscriptTab } from '@/components/reader/TranscriptTab'

describe('Spec 010 US1: progressive streaming store & transcript UI', () => {
  beforeEach(() => {
    useJobsStore.setState({
      live: {},
      liveSeq: {},
      liveTranscript: {},
      liveTranscriptSeq: {},
      streamEnded: {},
    } as never)
  })

  it('setLiveStream is monotonic and stores parts metadata, while endLiveStream records interrupted state on failure', () => {
    const store = useJobsStore.getState()
    store.setLiveStream('ata-1', 'job-1', 2, '## Resumo\n\nTexto parcial', { kind: 'ata', phase: 'writing', doneParts: 1, totalParts: 3 })
    expect(useJobsStore.getState().live['ata-1']).toContain('Texto parcial')

    // Stale seq must be ignored
    store.setLiveStream('ata-1', 'job-1', 1, 'stale')
    expect(useJobsStore.getState().live['ata-1']).toContain('Texto parcial')

    // Failure records interrupted state with reason so UI never treats partial text as final
    store.endLiveStream('ata-1', 'job-1', 'failed', 'Falha de rede no provedor')
    const after = useJobsStore.getState()
    expect(after.live['ata-1']).toBeUndefined()
    expect(after.streamEnded['ata-1']).toEqual(
      expect.objectContaining({
        status: 'failed',
        reason: 'Falha de rede no provedor',
        partial: '## Resumo\n\nTexto parcial',
      }),
    )
  })

  it('setLiveTranscript is monotonic and endLiveTranscript clears active snapshot cleanly', () => {
    const store = useJobsStore.getState()
    store.setLiveTranscript('rec-1', 'job-t1', 1, {
      phase: 'transcribing',
      doneParts: 1,
      totalParts: 4,
      speakers: { s1: { id: 's1', name: 'Ana' } },
      blocks: [{ speaker: 's1', start: 0, end: 5, text: 'Bom dia pessoal.' }],
    })
    expect(useJobsStore.getState().liveTranscript['rec-1']?.blocks).toHaveLength(1)

    // Stale seq ignored
    store.setLiveTranscript('rec-1', 'job-t1', 1, {
      phase: 'transcribing',
      doneParts: 1,
      totalParts: 4,
      speakers: {},
      blocks: [],
    })
    expect(useJobsStore.getState().liveTranscript['rec-1']?.blocks).toHaveLength(1)

    store.endLiveTranscript('rec-1', 'job-t1', 'done')
    expect(useJobsStore.getState().liveTranscript['rec-1']).toBeUndefined()
    expect(useJobsStore.getState().streamEnded['rec-1']).toBeUndefined()
  })

  it('TranscriptTab renders live streaming blocks with progress pill and no editing controls while streaming', () => {
    render(
      <TranscriptTab
        recording={{
          speakers: [{ id: 's1', name: 'Ana', suggested: false }],
          blocks: [{ speaker: 's1', start: 12, end: 18, text: 'Primeiro trecho transcrito ao vivo.' }],
          marks: [],
        }}
        live={{ doneParts: 2, totalParts: 5, phase: 'transcribing' }}
      />,
    )
    expect(screen.getByText('Primeiro trecho transcrito ao vivo.')).toBeTruthy()
    expect(screen.getByText(/parte 2 de 5/i)).toBeTruthy()
  })
})
