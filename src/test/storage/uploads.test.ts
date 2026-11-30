// Entrega 4 (spec 003, FR-019, FR-044): a mídia vai para o App em partes de 10 MiB; se a conexão cai, continua de onde parou, e um
// arquivo pela metade nunca aparece como guardado. Sem espaço, nada é reservado e o app diz quanto falta.
import '@/test/account/storage-shim'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

const { mockEnv } = vi.hoisted(() => ({ mockEnv: { apiUrl: 'https://api.example.test' } }))
vi.mock('@/lib/env', () => ({ env: mockEnv }))

import { StorageLimitError } from '@/lib/storage/repository'
import { UploadInterrupted, UploadQueue, uploadMedia, type UploadProgress } from '@/lib/storage/uploads'
import { FakeAppServer } from '@/test/storage/fake-app-server'

const MiB = 1024 * 1024
const noWait = async () => {}
let server: FakeAppServer

function note(id: string) {
  server.rows.set(id, { id, itemKind: 'file', meta: {}, parts: {}, media: null, noteBytes: 0, mediaBytes: 0, trashedAt: null, trashedWith: null, removedAt: null, rev: 1, seq: 1 })
}

const file = (bytes: number) => new Blob([new Uint8Array(bytes)], { type: 'video/webm' })
const partPuts = () => server.calls.filter(call => call.method === 'PUT' && call.path.includes('/v1/uploads/')).map(call => Number(call.path.split('/').pop()))

beforeEach(() => {
  server = new FakeAppServer()
  vi.stubGlobal('fetch', server.fetch)
  note('n1')
})

afterEach(() => {
  vi.unstubAllGlobals()
})

describe('envio da mídia para o App', () => {
  it('manda em partes de 10 MiB em paralelo, só a última menor, e conclui com o tamanho real', async () => {
    const progress: UploadProgress[] = []
    const done = await uploadMedia({ item: 'n1', media: 'm1', file: file(21 * MiB), name: 'Reunião.webm' }, { onProgress: p => progress.push(p), wait: noWait })
    expect(partPuts().sort((a, b) => a - b)).toEqual([1, 2, 3])
    expect([...server.uploads.values()][0].parts.get(3)?.bytes).toBe(1 * MiB)
    expect(done).toMatchObject({ bytes: 21 * MiB, mime: 'video/webm' })
    expect(progress.at(-1)).toEqual({ state: 'stored', sentBytes: 21 * MiB, totalBytes: 21 * MiB })
    expect(progress.slice(0, -1).every(p => p.state === 'uploading')).toBe(true)
    expect(server.rows.get('n1')?.media?.status).toBe('stored')
    expect(server.reserved).toBe(0)
  })

  it('a conexão cai no meio: para sem dizer que guardou e, na volta, manda só o que faltou', async () => {
    server.dropParts.add(2)
    await expect(uploadMedia({ item: 'n1', media: 'm1', file: file(21 * MiB), name: 'Reunião.webm' }, { retries: 0, wait: noWait, concurrency: 1 })).rejects.toBeInstanceOf(UploadInterrupted)
    expect(server.rows.get('n1')?.media?.status).toBe('uploading')
    server.calls = []
    await uploadMedia({ item: 'n1', media: 'm1', file: file(21 * MiB), name: 'Reunião.webm' }, { wait: noWait })
    expect(partPuts().sort((a, b) => a - b)).toEqual([2, 3])
    expect(server.rows.get('n1')?.media?.status).toBe('stored')
  })

  it('usa URL pré-assinada direta ao R2 em paralelo quando o servidor anuncia direct: true, sem passar bytes pelo proxy', async () => {
    const directPuts: number[] = []
    const confirmed: number[] = []
    let inFlightNow = 0
    let maxConcurrent = 0
    vi.stubGlobal('fetch', async (input: string | URL | Request, init?: RequestInit) => {
      const url = String(input)
      if (url.endsWith('/v1/uploads') && init?.method === 'POST') {
        const res = await server.fetch(url, init)
        const json = (await res.json()) as Record<string, unknown>
        return new Response(JSON.stringify({ ...json, direct: true }), { status: res.status, headers: { 'Content-Type': 'application/json' } })
      }
      if (url.includes('/presign') && init?.method === 'POST') {
        const body = JSON.parse(String(init.body)) as { parts: number[] }
        const urls = Object.fromEntries(body.parts.map(n => [String(n), `https://r2.example.test/bucket/part/${n}`]))
        return new Response(JSON.stringify({ urls, expiresIn: 900 }), { status: 200, headers: { 'Content-Type': 'application/json' } })
      }
      if (url.startsWith('https://r2.example.test/bucket/part/') && init?.method === 'PUT') {
        const n = Number(url.split('/').pop())
        inFlightNow++
        maxConcurrent = Math.max(maxConcurrent, inFlightNow)
        await new Promise(resolve => setTimeout(resolve, 10))
        inFlightNow--
        directPuts.push(n)
        return new Response(null, { status: 200, headers: { ETag: `"r2-etag-${n}"` } })
      }
      const confirmMatch = /\/v1\/uploads\/([^/]+)\/parts\/(\d+)\/confirm$/.exec(url)
      if (confirmMatch && init?.method === 'POST') {
        const [, upId, nStr] = confirmMatch
        const n = Number(nStr)
        const body = JSON.parse(String(init.body)) as { etag: string; bytes: number }
        confirmed.push(n)
        server.uploads.get(upId)?.parts.set(n, { etag: body.etag, bytes: body.bytes })
        return new Response(JSON.stringify({ n, etag: body.etag }), { status: 200, headers: { 'Content-Type': 'application/json' } })
      }
      return server.fetch(url, init)
    })

    const done = await uploadMedia({ item: 'n1', media: 'm1', file: file(35 * MiB), name: 'Reunião.mp4' }, { wait: noWait })
    expect(done).toMatchObject({ bytes: 35 * MiB })
    expect(directPuts.sort((a, b) => a - b)).toEqual([1, 2, 3, 4])
    expect(confirmed.sort((a, b) => a - b)).toEqual([1, 2, 3, 4])
    expect(maxConcurrent).toBeGreaterThanOrEqual(2)
    expect(partPuts()).toEqual([])
    expect(server.rows.get('n1')?.media?.status).toBe('stored')
  })

  it('se o upload direto ao R2 falhar por CORS ou falta de ETag, recua automaticamente para o proxy sem erro', async () => {
    vi.stubGlobal('fetch', async (input: string | URL | Request, init?: RequestInit) => {
      const url = String(input)
      if (url.endsWith('/v1/uploads') && init?.method === 'POST') {
        const res = await server.fetch(url, init)
        const json = (await res.json()) as Record<string, unknown>
        return new Response(JSON.stringify({ ...json, direct: true }), { status: res.status, headers: { 'Content-Type': 'application/json' } })
      }
      if (url.includes('/presign') && init?.method === 'POST') {
        const body = JSON.parse(String(init.body)) as { parts: number[] }
        const urls = Object.fromEntries(body.parts.map(n => [String(n), `https://r2.example.test/bucket/part/${n}`]))
        return new Response(JSON.stringify({ urls, expiresIn: 900 }), { status: 200, headers: { 'Content-Type': 'application/json' } })
      }
      if (url.startsWith('https://r2.example.test/bucket/part/') && init?.method === 'PUT') {
        // Simulate R2 CORS without ExposeHeaders: ["ETag"]
        return new Response(null, { status: 200 })
      }
      return server.fetch(url, init)
    })

    const done = await uploadMedia({ item: 'n1', media: 'm1', file: file(12 * MiB), name: 'Reunião.mp4' }, { wait: noWait })
    expect(done).toMatchObject({ bytes: 12 * MiB })
    expect(partPuts().sort((a, b) => a - b)).toEqual([1, 2])
    expect(server.rows.get('n1')?.media?.status).toBe('stored')
  })

  it('uma parte que falha uma vez é mandada de novo sozinha', async () => {
    server.dropParts.add(1)
    await uploadMedia({ item: 'n1', media: 'm1', file: file(3 * MiB), name: 'audio.webm' }, { wait: noWait })
    // a tentativa que caiu e a que foi de novo
    expect(partPuts()).toEqual([1, 1])
    expect(server.rows.get('n1')?.media?.status).toBe('stored')
  })

  it('uma parte que não responde não prende o envio: passa do prazo, vai de novo e termina (23/11)', async () => {
    let stuck = true
    vi.stubGlobal('fetch', (input: string | URL | Request, init?: RequestInit) => {
      // the first try of part 1 never answers until its time limit
      if (stuck && init?.method === 'PUT' && String(input).endsWith('/parts/1')) {
        stuck = false
        return new Promise((_, reject) => init.signal?.addEventListener('abort', () => reject(new DOMException('timeout', 'TimeoutError'))))
      }
      return server.fetch(input as string, init)
    })
    await uploadMedia({ item: 'n1', media: 'm1', file: file(3 * MiB), name: 'reuniao.webm' }, { wait: noWait, partTimeout: 30 })
    expect(server.rows.get('n1')?.media?.status).toBe('stored')
  })

  it('a janela mostra quanto já subiu e o Cancelar para entre as partes, guardando o que foi', async () => {
    const { watchedUpload, UploadCancelled } = await import('@/lib/storage/uploads')
    const seen: number[] = []
    watchedUpload.onProgress = progress => seen.push(progress.sentBytes)
    watchedUpload.cancelled = () => seen.length >= 2
    try {
      const error = await uploadMedia({ item: 'n1', media: 'm1', file: file(25 * MiB), name: 'reuniao.webm' }, { wait: noWait, concurrency: 1 }).catch(e => e)
      expect(error).toBeInstanceOf(UploadCancelled)
      expect(seen).toEqual([0, 10 * MiB])
      expect(server.rows.get('n1')?.media?.status).not.toBe('stored')
    } finally {
      watchedUpload.onProgress = undefined
      watchedUpload.cancelled = undefined
    }
  })

  it('sem espaço nos 10 GB: diz quanto falta e não reserva nada', async () => {
    server.limit = 5 * MiB
    const error = await uploadMedia({ item: 'n1', media: 'm1', file: file(8 * MiB), name: 'grande.webm' }, { wait: noWait }).catch(e => e)
    expect(error).toBeInstanceOf(StorageLimitError)
    expect((error as StorageLimitError).missingBytes).toBe(3 * MiB)
    expect(server.reserved).toBe(0)
    expect(partPuts()).toEqual([])
  })

  it('o envio que caiu fica na fila e continua quando a internet volta', async () => {
    const blobs = new Map([['n1/m1', file(12 * MiB)]])
    const queue = new UploadQueue('acc1', async (item, media) => blobs.get(`${item}/${media}`) ?? null, { retries: 0, wait: noWait })
    server.dropParts.add(2)
    await queue.add({ item: 'n1', media: 'm1', name: 'Reunião.webm', mime: 'video/webm', bytes: 12 * MiB })
    expect(queue.pending().map(job => job.item)).toEqual(['n1'])
    expect(server.rows.get('n1')?.media?.status).toBe('uploading')
    // a fila sobrevive a recarregar a página
    const again = new UploadQueue('acc1', async (item, media) => blobs.get(`${item}/${media}`) ?? null, { wait: noWait })
    expect(again.pending().map(job => job.item)).toEqual(['n1'])
    await again.resumeAll()
    expect(again.pending()).toEqual([])
    expect(server.rows.get('n1')?.media?.status).toBe('stored')
  })
})
