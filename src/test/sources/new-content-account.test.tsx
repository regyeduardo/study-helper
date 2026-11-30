import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

const { runOnAccountMock, uploadMediaMock, keepLocalMediaMock } = vi.hoisted(() => ({
  runOnAccountMock: vi.fn(async (..._args: unknown[]) => 'note-from-server'),
  uploadMediaMock: vi.fn(async () => ({ upload: 'up-doc-1', key: 'tmp/jobs/u/doc.md', bytes: 18, mime: 'text/plain' })),
  keepLocalMediaMock: vi.fn(async () => undefined),
}))

vi.mock('@/stores/account-jobs', async importOriginal => {
  const actual = await importOriginal<typeof import('@/stores/account-jobs')>()
  return { ...actual, runOnAccount: runOnAccountMock }
})

vi.mock('@/lib/storage/uploads', async importOriginal => {
  const actual = await importOriginal<typeof import('@/lib/storage/uploads')>()
  return { ...actual, uploadMedia: uploadMediaMock }
})

vi.mock('@/lib/recording/media-library', async importOriginal => {
  const actual = await importOriginal<typeof import('@/lib/recording/media-library')>()
  return { ...actual, keepLocalMedia: keepLocalMediaMock }
})

vi.mock('@/lib/transcription', () => ({ ENGINES: [], transcribe: vi.fn(() => Promise.reject(new Error('should not transcribe'))) }))

import type { FileSidecar } from '@/types/domain'
import { defaultIndex } from '@/lib/defaults'
import type { Repository } from '@/lib/storage/repository'
import { type NewContentRequest, useJobsStore } from '@/stores/jobs'
import { useLibraryStore } from '@/stores/library'

function makeMemoryRepo() {
  const sidecars = new Map<string, FileSidecar>()
  const contents = new Map<string, string>()
  let index = defaultIndex()
  const putSource = vi.fn(async (fileId: string) => ({ ref: `app:${fileId}`, sizeBytes: 12 }))
  const removeSource = vi.fn(async () => undefined)
  const repo: Repository = {
    kind: 'app',
    accountId: 'acc-1',
    load: async () => ({ index, folders: [], files: [...sidecars.values()].map(item => item.meta) }),
    readContent: async id => contents.get(id) ?? '',
    readSidecar: async id => {
      const found = sidecars.get(id)
      if (!found) throw new Error(`missing ${id}`)
      return found
    },
    saveFile: async (sidecar, content) => {
      sidecars.set(sidecar.meta.id, sidecar)
      if (content !== undefined) contents.set(sidecar.meta.id, content)
      return sidecar
    },
    removeFile: async id => {
      sidecars.delete(id)
      contents.delete(id)
    },
    saveFolder: async () => undefined,
    removeFolder: async () => undefined,
    saveIndex: async next => {
      index = next
    },
    putSource,
    getSource: async () => new Blob(),
    removeSource,
    usage: async () => ({ appBytes: 0, limitBytes: null, cloudUsedBytes: null, cloudTotalBytes: null }),
    fileSizes: async () => ({}),
    pullChanges: async () => ({ snapshot: { index, folders: [], files: [...sidecars.values()].map(item => item.meta) }, changedFileIds: [] }),
    setConflictResolver: () => undefined,
    forget: async () => undefined,
  }
  return { repo, putSource, removeSource }
}

function baseRequest(overrides: Partial<NewContentRequest> = {}): NewContentRequest {
  return {
    agent: 'meeting',
    input: { kind: 'file', file: new File([new Uint8Array(12)], 'reuniao.mp4', { type: 'video/mp4' }) },
    name: '',
    description: '',
    folderId: null,
    prompt: '',
    keep: 'arquivo',
    storage: 'drive',
    litterboxTime: '24h',
    ataParts: ['resumo'],
    analyze: 'quadros',
    ...overrides,
  }
}

describe('startNewContent no App (appOn = true) e envio de mídia sem gerar', () => {
  let memory: ReturnType<typeof makeMemoryRepo>

  beforeEach(() => {
    memory = makeMemoryRepo()
    runOnAccountMock.mockClear()
    uploadMediaMock.mockClear()
    keepLocalMediaMock.mockClear()
    useLibraryStore.setState({
      repo: memory.repo,
      appOn: true,
      sharedView: null,
      index: defaultIndex(),
      files: [],
      folders: [],
      localMedia: [],
    })
    useJobsStore.setState({ jobs: [] })
  })

  afterEach(() => {
    useLibraryStore.setState({ appOn: false })
  })

  it('mídia + Ata de reunião (appOn): cria nota de mídia, envia ao App e enfileira transcribeNote ANTES de generateAta', async () => {
    const id = await useJobsStore.getState().startNewContent(baseRequest({ agent: 'meeting', ataModel: 'fathom', ataParts: [] }))
    expect(id).toBeTruthy()
    const created = useLibraryStore.getState().files.find(file => file.id === id)
    expect(created).toMatchObject({ type: 'video', kept: 'arquivo' })
    expect(memory.putSource).toHaveBeenCalledTimes(1)
    expect(runOnAccountMock.mock.calls.map(call => call[0])).toEqual(['transcribeNote', 'generateAta'])
    expect(runOnAccountMock).toHaveBeenNthCalledWith(
      1,
      'transcribeNote',
      [id, undefined, null, '', { read: true }],
      id,
      expect.stringContaining('Transcrição'),
      expect.objectContaining({ scope: 'account' }),
    )
    expect(runOnAccountMock).toHaveBeenNthCalledWith(
      2,
      'generateAta',
      [id, [], 'fathom', { model: null }, { folderId: null }, '', undefined, 'quadros'],
      id,
      expect.stringContaining('Ata'),
      expect.objectContaining({ scope: 'account' }),
    )
  })

  it('mídia + Só transcrever (appOn): cria nota de mídia, envia ao App e dispara apenas transcribeNote', async () => {
    const id = await useJobsStore.getState().startNewContent(baseRequest({ agent: 'reading', ataParts: undefined, analyze: undefined }))
    expect(id).toBeTruthy()
    expect(memory.putSource).toHaveBeenCalledTimes(1)
    expect(runOnAccountMock).toHaveBeenCalledTimes(1)
    expect(runOnAccountMock.mock.calls[0][0]).toBe('transcribeNote')
    expect(runOnAccountMock.mock.calls[0][2]).toBe(id)
  })

  it('mídia + Só guardar a mídia (appOn): salva a mídia no App sem transcrever e sem gerar nada', async () => {
    const id = await useJobsStore.getState().startNewContent(baseRequest({ agent: 'reading', transcribe: false, ataParts: undefined, analyze: undefined }))
    expect(id).toBeTruthy()
    const created = useLibraryStore.getState().files.find(file => file.id === id)
    expect(created).toMatchObject({ type: 'video', kept: 'arquivo' })
    expect(memory.putSource).toHaveBeenCalledTimes(1)
    expect(runOnAccountMock).not.toHaveBeenCalled()
  })

  it('mídia + Só guardar a mídia (sem App / modo navegador): guarda sem chamar transcrição nem IA', async () => {
    useLibraryStore.setState({ appOn: false })
    const id = await useJobsStore.getState().startNewContent(baseRequest({ agent: 'reading', transcribe: false, storage: 'none', ataParts: undefined, analyze: undefined }))
    expect(id).toBeTruthy()
    const created = useLibraryStore.getState().files.find(file => file.id === id)
    expect(created).toMatchObject({ type: 'video', kept: 'arquivo' })
    expect(keepLocalMediaMock).toHaveBeenCalledTimes(1)
    expect(runOnAccountMock).not.toHaveBeenCalled()
  })

  it('mídia + Aula (appOn): envia mídia ao App e enfileira transcribeNote ANTES de generateFromNote', async () => {
    const id = await useJobsStore.getState().startNewContent(baseRequest({ agent: 'lesson', ataParts: undefined }))
    expect(id).toBeTruthy()
    expect(memory.putSource).toHaveBeenCalledTimes(1)
    expect(runOnAccountMock.mock.calls.map(call => call[0])).toEqual(['transcribeNote', 'generateFromNote'])
    expect(runOnAccountMock).toHaveBeenNthCalledWith(
      2,
      'generateFromNote',
      [id, 'lesson', null, { folderId: null }, '', 'quadros', undefined],
      id,
      expect.stringContaining('Gerando'),
      expect.objectContaining({ scope: 'account' }),
    )
  })

  it('mídia + Tudo numa chamada (analyze: video): não enfileira transcribeNote separada', async () => {
    const id = await useJobsStore.getState().startNewContent(baseRequest({ agent: 'meeting', analyze: 'video', ataParts: ['resumo'] }))
    expect(id).toBeTruthy()
    expect(runOnAccountMock.mock.calls.map(call => call[0])).toEqual(['generateAta'])
  })

  it('arquivo de documento (appOn): faz upload temporário e envia uploadId para startNewContent no servidor', async () => {
    const doc = new File(['# Conteúdo\n\nTexto da reunião.'], 'pauta.md', { type: '' })
    const id = await useJobsStore.getState().startNewContent(
      baseRequest({ agent: 'meeting', input: { kind: 'file', file: doc }, storage: 'none', keep: 'registro', ataParts: undefined, analyze: undefined }),
    )
    expect(id).toBe('note-from-server')
    expect(uploadMediaMock).toHaveBeenCalledWith(
      expect.objectContaining({ purpose: 'temp', name: 'pauta.md', mime: 'text/plain' }),
      expect.any(Object),
    )
    expect(runOnAccountMock).toHaveBeenCalledWith(
      'startNewContent',
      [expect.objectContaining({ agent: 'meeting', uploadId: 'up-doc-1', fileName: 'pauta.md', mime: 'text/plain', input: { kind: 'file' } })],
      null,
      'Novo conteúdo',
      expect.objectContaining({ tempUploadId: 'up-doc-1' }),
    )
  })

  it('link, texto e tema (appOn): enviam payload serializável para startNewContent no servidor', async () => {
    const linkId = await useJobsStore.getState().startNewContent(
      baseRequest({ agent: 'meeting', input: { kind: 'link', url: 'https://exemplo.com/reuniao' }, storage: 'none', keep: 'registro', ataParts: undefined, analyze: undefined }),
    )
    expect(linkId).toBe('note-from-server')
    expect(runOnAccountMock).toHaveBeenLastCalledWith(
      'startNewContent',
      [expect.objectContaining({ agent: 'meeting', input: { kind: 'link', url: 'https://exemplo.com/reuniao' } })],
      null,
      'Novo conteúdo',
      expect.objectContaining({ scope: 'account' }),
    )
  })
})
