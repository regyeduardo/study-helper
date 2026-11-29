import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import { mapChatApi, tutorChatApi } from '@/controllers/api.controller'
import { ROUTED_CALLS, routeOf } from '@/lib/generation/account-routing'
import { newFileMeta } from '@/lib/defaults'
import { useLibraryStore } from '@/stores/library'

describe('Spec 008 US2 — Operações de criação, conversas REST e trabalhos auxiliares no servidor Go', () => {
  beforeEach(() => {
    const meta = { ...newFileMeta({ name: 'Fotossíntese', type: 'explanation', folderId: null }), id: 'n1' }
    useLibraryStore.setState({ appOn: true, sharedView: null, files: [meta], localMedia: [], repo: { sideOf: () => 'app' } as never })
  })

  afterEach(() => {
    vi.restoreAllMocks()
  })

  it('FR-008 & FR-012: startNewContent e todos os trabalhos auxiliares estão registrados em ROUTED_CALLS', () => {
    for (const call of ['startNewContent', 'provisionalTitle', 'examDiagnosis', 'explainGaps', 'readingExam', 'acceptCourse', 'rejectCourse']) {
      expect(ROUTED_CALLS[call], call).toBeDefined()
    }
    expect(routeOf('startNewContent', [{ input: 'url', url: 'https://pt.wikipedia.org/wiki/Fotossíntese' }])).toMatchObject({
      fileId: null,
      title: 'Novo conteúdo',
      scope: 'account',
    })
    expect(routeOf('explainGaps', ['n1', []])?.fileId).toBe('n1')
    expect(routeOf('readingExam', ['n1'])?.fileId).toBe('n1')
  })

  it('FR-011: Tutor e MapChat enviam conversas por REST para /v1/notes/{id}/tutor e /v1/notes/{id}/map-chat', async () => {
    const fetchSpy = vi.spyOn(globalThis, 'fetch').mockImplementation(() =>
      Promise.resolve(new Response(JSON.stringify({ reply: 'Resposta do Go' }), { status: 200, headers: { 'Content-Type': 'application/json' } })),
    )
    const t = await tutorChatApi('n1', [{ role: 'user', content: 'Explique ATP' }])
    expect(t.reply).toBe('Resposta do Go')
    expect(fetchSpy.mock.calls[0][0]).toContain('/v1/notes/n1/tutor')

    const m = await mapChatApi('local', [{ role: 'user', content: 'Resuma' }], { localNote: { name: 'Local', content: 'Texto', map: 'graph TD; A-->B' } })
    expect(m.reply).toBe('Resposta do Go')
    expect(fetchSpy.mock.calls[1][0]).toContain('/v1/notes/local/map-chat')
  })
})
