import { afterEach, describe, expect, it, vi } from 'vitest'

import { moveBetweenDriveAndAppOnServer } from '@/lib/storage/moves'
import { storedStream } from '@/lib/storage/source-storage'
import { useLibraryStore } from '@/stores/library'

describe('Spec 008 US3 — Google Drive e movimentação passam pelo servidor Go quando appOn', () => {
  afterEach(() => {
    useLibraryStore.setState({ appOn: false })
    vi.restoreAllMocks()
  })

  it('FR-019: mídia guardada no Drive toca por /v1/media do Go quando appOn está ligado', async () => {
    useLibraryStore.setState({ appOn: true })
    const url = await storedStream(
      { input: 'file', name: 'aula.mp4', mime: 'video/mp4', storage: 'drive', storedFileId: 'drv-file-99' },
      {} as never,
      'nota-1',
    )
    expect(url).toContain('/v1/media/nota-1/drv-file-99')
  })

  it('FR-021: mover Drive <-> App dispara POST /v1/moves no Go sem trafegar mídia pelo navegador', async () => {
    const fetchSpy = vi.spyOn(globalThis, 'fetch').mockResolvedValue(
      new Response(JSON.stringify({ id: 'job-mv-1', state: 'queued', title: 'Levar para o App' }), {
        status: 202,
        headers: { 'Content-Type': 'application/json' },
      }),
    )
    const job = await moveBetweenDriveAndAppOnServer(['n1', 'n2'], 'app')
    expect(job.id).toBe('job-mv-1')
    expect(fetchSpy.mock.calls[0][0]).toContain('/v1/moves')
  })
})
