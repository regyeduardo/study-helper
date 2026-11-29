import '@/test/account/storage-shim'
// FR-087 (T212): lógica, cache no navegador e persistência da edição manual da transcrição.
import { beforeEach, describe, expect, it } from 'vitest'

import type { MeetingDocument, RecordingData } from '@/types/domain'
import {
  clearTranscriptDraft,
  findTermOccurrences,
  loadTranscriptEditCache,
  replaceSelectedOccurrences,
  saveTranscriptDraft,
  saveTranscriptEdits,
} from '@/lib/transcription/edit-transcript'
import { useLibraryStore } from '@/stores/library'
import { studyLibrary } from '@/test/generation/study-fixture'

const RECORDING: RecordingData = {
  blocks: [
    { speaker: 's1', start: 252, end: 261, text: 'Vamos alinhar com o Tiago o fechamento de 5 milhões ainda hoje.' },
    { speaker: 's2', start: 268, end: 277, text: 'O Tiago mandou a planilha do Q4 com o Tiago do financeiro.' },
    { speaker: 's1', start: 665, end: 675, text: 'Esse aqui é o Tiago da área fiscal, não o Santiago.' },
    { speaker: 's3', start: 1120, end: 1130, text: 'Confirmado: falar com Tiago e revisar a meta de 5 milhões.' },
  ],
  speakers: [
    { id: 's1', name: 'Carla', suggested: false },
    { id: 's2', name: 'Marcos', suggested: false },
    { id: 's3', name: 'Ana', suggested: false },
  ],
  marks: [{ id: 'm1', kind: 'mark', at: 260, text: 'Conferir valor' }],
}

const ATA_TEXT = '# Ata\n\n- Meta de 5 milhões com o Tiago.'
const AULA_TEXT = '# Aula\n\nResumo de 5 milhões.'

let memory: ReturnType<typeof studyLibrary>

beforeEach(() => {
  localStorage.clear()
  memory = studyLibrary()
})

describe('ocorrências e troca seletiva em lote (FR-087)', () => {
  it('acha todas as ocorrências de uma palavra respeitando fronteira de palavra (ignora Santiago)', () => {
    const found = findTermOccurrences(RECORDING.blocks, RECORDING.speakers, 'Tiago')
    expect(found).toHaveLength(5)
    expect(found.map(item => `${item.blockIndex}:${item.match}`)).toEqual([
      '0:Tiago',
      '1:Tiago',
      '1:Tiago',
      '2:Tiago',
      '3:Tiago',
    ])
    expect(found[0].speaker).toBe('Carla')
    expect(found[0].clock).toBe('04:12')
  })

  it('acha ocorrências de um trecho com mais de uma palavra', () => {
    const found = findTermOccurrences(RECORDING.blocks, RECORDING.speakers, '5 milhões')
    expect(found).toHaveLength(2)
    expect(found.map(item => item.blockIndex)).toEqual([0, 3])
  })

  it('troca somente o subconjunto escolhido, inclusive quando a palavra repete duas vezes na mesma fala', () => {
    const found = findTermOccurrences(RECORDING.blocks, RECORDING.speakers, 'Tiago')
    // troca na fala 0, na segunda ocorrência da fala 1 e na fala 3; deixa a 1ª da fala 1 e a da fala 2 intactas
    const chosen = new Set([found[0].id, found[2].id, found[4].id])
    const next = replaceSelectedOccurrences(
      RECORDING.blocks.map(block => block.text),
      found,
      chosen,
      'Thiago',
    )
    expect(next[0]).toBe('Vamos alinhar com o Thiago o fechamento de 5 milhões ainda hoje.')
    expect(next[1]).toBe('O Tiago mandou a planilha do Q4 com o Thiago do financeiro.')
    expect(next[2]).toBe('Esse aqui é o Tiago da área fiscal, não o Santiago.')
    expect(next[3]).toBe('Confirmado: falar com Thiago e revisar a meta de 5 milhões.')
  })
})

describe('cache do navegador: rascunho e texto original da IA', () => {
  it('guarda o texto original da IA na primeira abertura, persiste o rascunho e mantém o original após limpar o rascunho', () => {
    const initial = loadTranscriptEditCache('f1', RECORDING.blocks)
    expect(initial.aiOriginal).toEqual(RECORDING.blocks.map(b => b.text))
    expect(initial.draft).toBeNull()

    const edited = RECORDING.blocks.map((b, i) => (i === 0 ? 'Fala corrigida.' : b.text))
    saveTranscriptDraft('f1', RECORDING.blocks, edited)

    const resumed = loadTranscriptEditCache('f1', RECORDING.blocks)
    expect(resumed.draft).toEqual(edited)
    expect(resumed.aiOriginal[0]).toBe(RECORDING.blocks[0].text)

    clearTranscriptDraft('f1', RECORDING.blocks)
    const afterConfirm = loadTranscriptEditCache('f1', RECORDING.blocks.map((b, i) => ({ ...b, text: edited[i] })))
    expect(afterConfirm.draft).toBeNull()
    expect(afterConfirm.aiOriginal[0]).toBe(RECORDING.blocks[0].text)
  })

  it('reinicia o original da IA se a nota for retranscrita com novos tempos', () => {
    loadTranscriptEditCache('f1', RECORDING.blocks)
    const reTranscribed = [{ speaker: 's1', start: 0, end: 5, text: 'Nova transcrição.' }]
    const fresh = loadTranscriptEditCache('f1', reTranscribed)
    expect(fresh.aiOriginal).toEqual(['Nova transcrição.'])
    expect(fresh.draft).toBeNull()
  })
})

describe('persistência da correção da transcrição (FR-087)', () => {
  async function setupFamily() {
    const library = useLibraryStore.getState()
    const media = await library.createFile(
      { name: 'Revisão Trimestral', type: 'audio', folderId: null, origin: { input: 'recording', name: 'rev.webm', mime: 'audio/webm', storage: 'none' } },
      '',
    )
    await library.updateSidecar(media.id, sidecar => ({ ...sidecar, recording: RECORDING, transcript: 'antigo' }))
    const ata = await library.createFile({ name: 'Ata: Revisão', type: 'meeting', parentFileId: media.id, folderId: null }, ATA_TEXT)
    const doc = { id: 'd1', kind: 'ata', parts: [], markdown: ATA_TEXT, images: [], createdAt: '2026-11-28T10:00:00.000Z', models: {} } as MeetingDocument
    await library.updateSidecar(ata.id, sidecar => ({ ...sidecar, documents: [doc] }))
    const aula = await library.createFile({ name: 'Aula: Revisão', type: 'class', parentFileId: media.id, folderId: null }, AULA_TEXT)
    return { media: media.id, ata: ata.id, aula: aula.id }
  }

  it('grava recording.blocks e transcript preservando marcas de tempo, falantes e marcações, sem alterar Ata nem Aula já geradas', async () => {
    const { media, ata, aula } = await setupFamily()
    const nextTexts = RECORDING.blocks.map((b, i) => (i === 0 ? 'Vamos alinhar com o Thiago o fechamento de 2,5 milhões ainda hoje.' : b.text))
    const saved = await saveTranscriptEdits(media, nextTexts)
    expect(saved).toBe(true)

    const sidecar = memory.sidecars.get(media)!
    expect(sidecar.recording?.blocks[0]).toMatchObject({ speaker: 's1', start: 252, end: 261, text: nextTexts[0] })
    expect(sidecar.recording?.marks).toEqual(RECORDING.marks)
    expect(sidecar.transcript).toContain('Carla [04:12]: Vamos alinhar com o Thiago o fechamento de 2,5 milhões ainda hoje.')

    // Ata e Aula já geradas ficam exatamente como estavam
    expect(memory.contents.get(ata)).toBe(ATA_TEXT)
    expect(memory.sidecars.get(ata)?.documents?.[0].markdown).toBe(ATA_TEXT)
    expect(memory.contents.get(aula)).toBe(AULA_TEXT)
  })

  it('recusa gravar quando o app está em modo link ao vivo (sharedView)', async () => {
    const { media } = await setupFamily()
    useLibraryStore.setState({ sharedView: { id: 'sh-1', rootId: media, live: true } as never })
    const saved = await saveTranscriptEdits(media, ['Tentativa indevida', ...RECORDING.blocks.slice(1).map(b => b.text)])
    expect(saved).toBe(false)
    expect(memory.sidecars.get(media)?.recording?.blocks[0].text).toBe(RECORDING.blocks[0].text)
  })
})
