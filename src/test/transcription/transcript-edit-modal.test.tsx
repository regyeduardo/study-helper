import '@/test/account/storage-shim'
// FR-087 (T212): modal de edição da transcrição (opção B + D + E).
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { fireEvent, render, screen, waitFor, within } from '@testing-library/react'

import { TranscriptEditModal } from '@/components/dialogs/TranscriptEditModal'
import { TranscriptTab } from '@/components/reader/TranscriptTab'
import type { RecordingData } from '@/types/domain'

const RECORDING: RecordingData = {
  blocks: [
    { speaker: 's1', start: 252, end: 261, text: 'Vamos alinhar com o Tiago o fechamento de 5 milhões ainda hoje.' },
    { speaker: 's2', start: 268, end: 277, text: 'O Tiago mandou a planilha do Q4 ontem.' },
    { speaker: 's1', start: 665, end: 675, text: 'Esse aqui é o Tiago da área fiscal, não o do produto.' },
    { speaker: 's3', start: 1120, end: 1130, text: 'Confirmado: falar com Tiago e revisar a meta de 5 milhões.' },
  ],
  speakers: [
    { id: 's1', name: 'Carla', suggested: false },
    { id: 's2', name: 'Marcos', suggested: false },
    { id: 's3', name: 'Ana', suggested: false },
  ],
  marks: [],
}

beforeEach(() => {
  localStorage.clear()
})

describe('botão Editar transcrição em TranscriptTab', () => {
  it('mostra o botão quando onEditTranscript é passado e esconde quando é somente leitura', () => {
    const onEdit = vi.fn()
    const { rerender } = render(<TranscriptTab recording={RECORDING} onEditTranscript={onEdit} />)
    fireEvent.click(screen.getByRole('button', { name: /Editar transcrição/i }))
    expect(onEdit).toHaveBeenCalledTimes(1)

    rerender(<TranscriptTab recording={RECORDING} />)
    expect(screen.queryByRole('button', { name: /Editar transcrição/i })).not.toBeInTheDocument()
  })
})

describe('TranscriptEditModal (opção B + aba O que foi mudado)', () => {
  it('abre com duas abas, edita uma fala em Transcrição atual e permite editar de novo na aba O que foi mudado', async () => {
    const onConfirm = vi.fn().mockResolvedValue(true)
    const onClose = vi.fn()
    render(
      <TranscriptEditModal
        fileId="note-1"
        name="Revisão Trimestral"
        recording={RECORDING}
        onConfirm={onConfirm}
        onClose={onClose}
      />,
    )

    const atualTab = screen.getByRole('tab', { name: /Transcrição atual/i })
    const mudadoTab = screen.getByRole('tab', { name: /O que foi mudado/i })
    expect(atualTab).toHaveAttribute('aria-selected', 'true')
    expect(mudadoTab).toHaveAttribute('aria-selected', 'false')

    // Edita a primeira fala na aba Transcrição atual
    const firstCard = screen.getAllByTestId('te-speech')[0]
    fireEvent.click(within(firstCard).getByRole('button', { name: 'Editar' }))
    const box = within(firstCard).getByRole('textbox', { name: /Editar fala/i })
    fireEvent.change(box, { target: { value: 'Vamos alinhar com o Thiago o fechamento de 2,5 milhões ainda hoje.' } })
    fireEvent.click(within(firstCard).getByRole('button', { name: 'Salvar fala' }))

    // Muda para a aba O que foi mudado e vê o contador e o botão Editar na própria aba
    fireEvent.click(mudadoTab)
    expect(mudadoTab).toHaveAttribute('aria-selected', 'true')
    const changedCards = screen.getAllByTestId('te-speech')
    expect(changedCards).toHaveLength(1)

    fireEvent.click(within(changedCards[0]).getByRole('button', { name: 'Editar' }))
    const box2 = within(changedCards[0]).getByRole('textbox', { name: /Editar fala/i })
    fireEvent.change(box2, { target: { value: 'Vamos alinhar com o Thiago o fechamento de 2,5 milhões hoje.' } })
    fireEvent.click(within(changedCards[0]).getByRole('button', { name: 'Salvar fala' }))

    // Confirma todas as mudanças de uma vez
    fireEvent.click(screen.getByRole('button', { name: /Confirmar alterações \(1\)/i }))
    await waitFor(() => expect(onConfirm).toHaveBeenCalledTimes(1))
    expect(onConfirm.mock.calls[0][0][0]).toBe('Vamos alinhar com o Thiago o fechamento de 2,5 milhões hoje.')
    expect(onClose).toHaveBeenCalledTimes(1)
  })

  it('passar o mouse num termo mostra todas as ocorrências na lateral e troca só o subconjunto marcado', () => {
    const onConfirm = vi.fn().mockResolvedValue(true)
    render(
      <TranscriptEditModal
        fileId="note-2"
        name="Revisão Trimestral"
        recording={RECORDING}
        onConfirm={onConfirm}
        onClose={() => undefined}
      />,
    )

    // Passa o mouse na palavra "Tiago" da primeira fala
    const firstCard = screen.getAllByTestId('te-speech')[0]
    fireEvent.mouseEnter(within(firstCard).getByText('Tiago'))

    const batch = screen.getByTestId('te-batch')
    const checkboxes = within(batch).getAllByRole('checkbox')
    expect(checkboxes).toHaveLength(4)
    expect(checkboxes.every(cb => (cb as HTMLInputElement).checked)).toBe(true)

    // Desmarca a 3ª ocorrência ("Tiago da área fiscal")
    fireEvent.click(checkboxes[2])
    expect((checkboxes[2] as HTMLInputElement).checked).toBe(false)

    // Editar outra fala não zera o subconjunto desmarcado no painel de lote (regressão revisão de design)
    const secondCard = screen.getAllByTestId('te-speech')[1]
    fireEvent.click(within(secondCard).getByRole('button', { name: 'Editar' }))
    fireEvent.click(within(secondCard).getByRole('button', { name: 'Salvar fala' }))
    expect((within(batch).getAllByRole('checkbox')[2] as HTMLInputElement).checked).toBe(false)

    // Digita "Thiago" e aplica nas 3 marcadas
    fireEvent.change(within(batch).getByLabelText(/Substituir por/i), { target: { value: 'Thiago' } })
    fireEvent.click(within(batch).getByRole('button', { name: /Aplicar nas 3 marcadas/i }))

    const cards = screen.getAllByTestId('te-speech')
    expect(cards[0]).toHaveTextContent('Vamos alinhar com o Thiago o fechamento de 5 milhões ainda hoje.')
    expect(cards[1]).toHaveTextContent('O Thiago mandou a planilha do Q4 ontem.')
    expect(cards[2]).toHaveTextContent('Esse aqui é o Tiago da área fiscal, não o do produto.')
    expect(cards[3]).toHaveTextContent('Confirmado: falar com Thiago e revisar a meta de 5 milhões.')
    expect(screen.getByRole('button', { name: /Confirmar alterações \(3\)/i })).toBeEnabled()
  })

  it('mantém rascunho no cache do navegador, permite voltar ao texto da IA e mantém o clique no tempo', () => {
    const onPlay = vi.fn()
    const { unmount } = render(
      <TranscriptEditModal
        fileId="note-3"
        name="Revisão Trimestral"
        recording={RECORDING}
        onPlay={onPlay}
        onConfirm={vi.fn().mockResolvedValue(true)}
        onClose={() => undefined}
      />,
    )

    // Clique no tempo toca o momento da fala
    const firstCard = screen.getAllByTestId('te-speech')[0]
    fireEvent.click(within(firstCard).getByRole('button', { name: /Tocar a partir de 04:12/i }))
    expect(onPlay).toHaveBeenCalledWith(252)

    // Faz uma alteração e fecha sem confirmar (rascunho fica no cache)
    fireEvent.click(within(firstCard).getByRole('button', { name: 'Editar' }))
    fireEvent.change(within(firstCard).getByRole('textbox', { name: /Editar fala/i }), { target: { value: 'Texto rascunhado.' } })
    fireEvent.click(within(firstCard).getByRole('button', { name: 'Salvar fala' }))
    unmount()

    // Reabre: rascunho volta do cache do navegador
    render(
      <TranscriptEditModal
        fileId="note-3"
        name="Revisão Trimestral"
        recording={RECORDING}
        onPlay={onPlay}
        onConfirm={vi.fn().mockResolvedValue(true)}
        onClose={() => undefined}
      />,
    )
    expect(screen.getAllByTestId('te-speech')[0]).toHaveTextContent('Texto rascunhado.')

    // Voltar ao texto da IA restaura o original
    fireEvent.click(screen.getByRole('button', { name: /Voltar ao texto da IA/i }))
    expect(screen.getAllByTestId('te-speech')[0]).toHaveTextContent(RECORDING.blocks[0].text)
  })

  it('selecionar várias palavras com o mouse mostra ocorrências do trecho e troca em lote', () => {
    render(
      <TranscriptEditModal
        fileId="note-4"
        name="Revisão Trimestral"
        recording={RECORDING}
        onConfirm={vi.fn().mockResolvedValue(true)}
        onClose={() => undefined}
      />,
    )

    const getSelectionSpy = vi.spyOn(window, 'getSelection').mockReturnValue({
      toString: () => '5 milhões',
    } as Selection)

    const firstCard = screen.getAllByTestId('te-speech')[0]
    const paragraph = firstCard.querySelector('.te-text')!
    fireEvent.mouseUp(paragraph)
    getSelectionSpy.mockRestore()

    const batch = screen.getByTestId('te-batch')
    expect(within(batch).getByTitle('5 milhões')).toBeInTheDocument()
    const checkboxes = within(batch).getAllByRole('checkbox')
    expect(checkboxes).toHaveLength(2)

    fireEvent.change(within(batch).getByLabelText(/Substituir por/i), { target: { value: '2,5 milhões' } })
    fireEvent.click(within(batch).getByRole('button', { name: /Aplicar nas 2 marcadas/i }))

    const cards = screen.getAllByTestId('te-speech')
    expect(cards[0]).toHaveTextContent('2,5 milhões')
    expect(cards[3]).toHaveTextContent('2,5 milhões')
  })

  it('Cancelar descarta o rascunho não confirmado do cache e setas do teclado trocam de aba', () => {
    const onClose = vi.fn()
    const { unmount } = render(
      <TranscriptEditModal
        fileId="note-5"
        name="Revisão Trimestral"
        recording={RECORDING}
        onConfirm={vi.fn().mockResolvedValue(true)}
        onClose={onClose}
      />,
    )

    const atualTab = screen.getByRole('tab', { name: /Transcrição atual/i })
    const mudadoTab = screen.getByRole('tab', { name: /O que foi mudado/i })
    fireEvent.keyDown(atualTab, { key: 'ArrowRight' })
    expect(mudadoTab).toHaveAttribute('aria-selected', 'true')
    fireEvent.keyDown(mudadoTab, { key: 'ArrowLeft' })
    expect(atualTab).toHaveAttribute('aria-selected', 'true')

    const firstCard = screen.getAllByTestId('te-speech')[0]
    fireEvent.click(within(firstCard).getByRole('button', { name: 'Editar' }))
    fireEvent.change(within(firstCard).getByRole('textbox', { name: /Editar fala/i }), { target: { value: 'Descartável.' } })
    fireEvent.click(within(firstCard).getByRole('button', { name: 'Salvar fala' }))
    fireEvent.click(screen.getByRole('button', { name: 'Cancelar' }))
    expect(onClose).toHaveBeenCalledTimes(1)
    unmount()

    render(
      <TranscriptEditModal
        fileId="note-5"
        name="Revisão Trimestral"
        recording={RECORDING}
        onConfirm={vi.fn().mockResolvedValue(true)}
        onClose={() => undefined}
      />,
    )
    expect(screen.getAllByTestId('te-speech')[0]).toHaveTextContent(RECORDING.blocks[0].text)
  })
})
