import { beforeEach, describe, expect, it, vi } from 'vitest'
import { fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { MemoryRouter } from 'react-router-dom'

const { startNewContent } = vi.hoisted(() => ({ startNewContent: vi.fn(async (..._args: unknown[]) => null) }))

vi.mock('@/lib/transcription', () => ({ ENGINES: [{ id: 'groq', name: 'Groq', where: 'cloud', limits: 'limits' }] }))
vi.mock('@/stores/jobs', async importOriginal => {
  const { create } = await import('zustand')
  const { defaultKeep } = await importOriginal<typeof import('@/stores/jobs')>()
  return { defaultKeep, useJobsStore: create(() => ({ jobs: [], cancel: vi.fn(), startNewContent })) }
})

import { NewContentDialog } from '@/components/dialogs/NewContentDialog'
import { LOCAL_ACCOUNT, useAccountStore } from '@/stores/account'
import { useSyncStore } from '@/stores/sync'
import { installBlobShim } from '@/test/imports/blob-shim'

installBlobShim()

const MB = 1024 * 1024
const GB = 1024 * MB
const GOOGLE = { id: 'g-1', kind: 'google' as const, name: 'Ana Souza', email: 'ana@example.com', picture: '', token: { accessToken: 'a', expiresAt: Date.now() + 3600_000 } }

function sizedFile(name: string, size: number): File {
  const file = new File(['hello world'], name, { type: 'text/plain' })
  Object.defineProperty(file, 'size', { value: size })
  return file
}

async function openWithFile(file: File) {
  render(
    <MemoryRouter>
      <NewContentDialog />
    </MemoryRouter>,
  )
  fireEvent.click(screen.getByRole('button', { name: /Arquivo/ }))
  const input = document.getElementById('nc-file') as HTMLInputElement
  fireEvent.change(input, { target: { files: [file] } })
  await screen.findByText('O que guardar da fonte')
  return within(screen.getByRole('radiogroup', { name: 'O que guardar da fonte' }))
}

const where = () => within(screen.getByRole('radiogroup', { name: 'Onde guardar o arquivo' }))

function checkedName(group: ReturnType<typeof within>): string {
  return group.getAllByRole('radio').find((radio: HTMLElement) => radio.getAttribute('aria-checked') === 'true')!.querySelector('b')!.textContent!
}

beforeEach(() => {
  startNewContent.mockClear()
  useSyncStore.setState({ usage: null })
  useAccountStore.setState({ accounts: [LOCAL_ACCOUNT], activeId: LOCAL_ACCOUNT.id })
})

describe('NewContentDialog storage choice', () => {
  it('on Local, a document keeps nothing but the record by default, and says why the file cannot be kept', async () => {
    const group = await openWithFile(sizedFile('notes.txt', 20))
    expect(checkedName(group)).toBe('Só o registro')
    expect(group.getByText('Entre com o Google para guardar no Drive.')).toBeInTheDocument()
    expect(screen.queryByText(/Serviço de terceiro/)).toBeNull()
  })

  it('for a video, the place without cloud says it stays in Mídias, on this computer', async () => {
    await openWithFile(sizedFile('aula.mp4', 20))
    expect(await screen.findByText('Só neste computador')).toBeInTheDocument()
    expect(where().queryByText('Não guardar')).not.toBeInTheDocument()
    expect(where().getByText(/Fica em Mídias, neste navegador/)).toBeInTheDocument()
  })

  it('defaults to Drive when logged in, without the third-party warning', async () => {
    useAccountStore.setState({ accounts: [LOCAL_ACCOUNT, GOOGLE], activeId: GOOGLE.id })
    await openWithFile(sizedFile('lecture.txt', 5 * GB))
    expect(checkedName(where())).toBe('Google Drive')
    expect(screen.queryByText(/Serviço de terceiro/)).toBeNull()
  })

  it('does not let the file be kept while logged out', async () => {
    const group = await openWithFile(sizedFile('lecture.txt', 20))
    fireEvent.click(group.getByText('Registro e arquivo'))
    expect(checkedName(group)).toBe('Só o registro')
  })
})

describe('NewContentDialog Ata & media options', () => {
  it('a meeting video with "Ata de reunião" hides Partes da ata, defaults to Registro e arquivo, and sends Padrão', async () => {
    await openWithFile(sizedFile('Reunião 28-10.mp4', 20))
    await waitFor(() => expect(screen.getByRole('radio', { name: /Ata de reunião/ })).toHaveAttribute('aria-checked', 'true'))
    expect(screen.queryByRole('group', { name: 'Partes da ata' })).toBeNull()
    expect(screen.queryByLabelText('Resumo')).toBeNull()
    expect(screen.getByLabelText('Modelo da ata')).toHaveValue('')
    const group = within(screen.getByRole('radiogroup', { name: 'O que guardar da fonte' }))
    expect(checkedName(group)).toBe('Registro e arquivo')
    fireEvent.click(screen.getByRole('button', { name: 'Gerar ata' }))
    await waitFor(() => expect(startNewContent).toHaveBeenCalled())
    expect(startNewContent.mock.calls[0][0]).toMatchObject({ agent: 'meeting', ataParts: ['resumo'], keep: 'arquivo' })
  })

  it('choosing a "Modelo da ata" sends the chosen model without Partes da ata', async () => {
    await openWithFile(sizedFile('Reunião 28-10.mp4', 20))
    await waitFor(() => expect(screen.getByRole('radio', { name: /Ata de reunião/ })).toHaveAttribute('aria-checked', 'true'))
    expect(screen.queryByRole('group', { name: 'Partes da ata' })).toBeNull()
    fireEvent.change(screen.getByLabelText('Modelo da ata'), { target: { value: 'adr' } })
    fireEvent.click(screen.getByRole('button', { name: 'Gerar ata' }))
    await waitFor(() => expect(startNewContent).toHaveBeenCalled())
    expect(startNewContent.mock.calls[0][0]).toMatchObject({ agent: 'meeting', ataParts: [], ataModel: 'adr' })
  })

  it('permite mandar mídia para "Só transcrever" sem gerar aula nem ata', async () => {
    await openWithFile(sizedFile('Reunião 28-10.mp4', 20))
    await waitFor(() => expect(screen.getByRole('radio', { name: /Só transcrever/ })).toBeInTheDocument())
    fireEvent.click(screen.getByRole('radio', { name: /Só transcrever/ }))
    fireEvent.click(screen.getByRole('button', { name: 'Transcrever' }))
    await waitFor(() => expect(startNewContent).toHaveBeenCalled())
    expect(startNewContent.mock.calls[0][0]).toMatchObject({ agent: 'reading', keep: 'arquivo' })
    expect((startNewContent.mock.calls[0][0] as { transcribe?: boolean }).transcribe).toBeUndefined()
  })

  it('permite mandar mídia para "Só guardar a mídia" sem transcrever nem gerar nada', async () => {
    await openWithFile(sizedFile('Reunião 28-10.mp4', 20))
    await waitFor(() => expect(screen.getByRole('radio', { name: /Só guardar a mídia/ })).toBeInTheDocument())
    fireEvent.click(screen.getByRole('radio', { name: /Só guardar a mídia/ }))
    expect(screen.queryByLabelText('Transcrição')).toBeNull()
    fireEvent.click(screen.getByRole('button', { name: 'Guardar mídia' }))
    await waitFor(() => expect(startNewContent).toHaveBeenCalled())
    expect(startNewContent.mock.calls[0][0]).toMatchObject({ agent: 'reading', transcribe: false, keep: 'arquivo' })
  })

  it('exibe erro visível se startNewContent falhar ao clicar em Gerar ata', async () => {
    startNewContent.mockRejectedValueOnce(new Error('Falha simulada do servidor'))
    await openWithFile(sizedFile('Reunião 28-10.mp4', 20))
    await waitFor(() => expect(screen.getByRole('radio', { name: /Ata de reunião/ })).toHaveAttribute('aria-checked', 'true'))
    fireEvent.click(screen.getByRole('button', { name: 'Gerar ata' }))
    expect(await screen.findByRole('alert')).toHaveTextContent('Falha simulada do servidor')
  })
})
