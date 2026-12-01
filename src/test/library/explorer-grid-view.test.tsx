import '@/test/account/storage-shim'
import { beforeEach, describe, expect, it } from 'vitest'
import { fireEvent, render, screen, within } from '@testing-library/react'
import { MemoryRouter, Route, Routes, useLocation } from 'react-router-dom'

import { Explorer } from '@/components/library/Explorer'
import { useUiStore } from '@/stores/ui'
import { seedLibrary } from '@/test/library/explorer-fixture'

function Where() {
  return <output aria-label="rota">{useLocation().pathname}</output>
}

function renderExplorer(folderId: string | null = null) {
  return render(
    <MemoryRouter initialEntries={[folderId ? `/biblioteca/${folderId}` : '/biblioteca']}>
      <Routes>
        <Route
          path="/biblioteca"
          element={
            <>
              <Explorer view="folder" folderId={null} />
              <Where />
            </>
          }
        />
        <Route
          path="/biblioteca/:folderId"
          element={
            <>
              <Explorer view="folder" folderId={folderId} />
              <Where />
            </>
          }
        />
        <Route path="/arquivo/:fileId" element={<Where />} />
        <Route path="/entrada/:fileId" element={<Where />} />
      </Routes>
    </MemoryRouter>,
  )
}

beforeEach(() => {
  localStorage.clear()
  seedLibrary()
  useUiStore.setState({ libraryView: 'list', query: '', selection: new Set(), tag: null, lowMastery: false })
})

describe('Visualização em bloco na Biblioteca', () => {
  it('alterna entre Lista e Blocos e persiste a preferência no localStorage', () => {
    renderExplorer()
    expect(screen.getByRole('table', { name: 'Notas e pastas' })).toBeInTheDocument()
    const gridBtn = screen.getByRole('button', { name: 'Visualização em bloco' })
    fireEvent.click(gridBtn)
    expect(gridBtn).toHaveAttribute('aria-pressed', 'true')
    expect(screen.queryByRole('table', { name: 'Notas e pastas' })).toBeNull()
    expect(screen.getByRole('list', { name: 'Notas e pastas' })).toBeInTheDocument()
    expect(localStorage.getItem('study-helper:library-view')).toBe('grid')

    fireEvent.click(screen.getByRole('button', { name: 'Visualização em lista' }))
    expect(screen.getByRole('table', { name: 'Notas e pastas' })).toBeInTheDocument()
    expect(localStorage.getItem('study-helper:library-view')).toBe('list')
  })

  it('mostra pastas e notas como blocos clicáveis e permite selecionar todos', () => {
    useUiStore.getState().setLibraryView('grid')
    renderExplorer('calc')
    const grid = screen.getByRole('list', { name: 'Notas e pastas' })
    const cards = within(grid).getAllByRole('listitem')
    expect(cards.length).toBeGreaterThan(0)

    const allCheckbox = screen.getByRole('checkbox', { name: 'Marcar todos' })
    fireEvent.click(allCheckbox)
    expect(useUiStore.getState().selection.size).toBe(cards.length)
  })

  it('abre uma pasta ao clicar no bloco da pasta', () => {
    useUiStore.getState().setLibraryView('grid')
    renderExplorer(null)
    const folderCard = screen.getByRole('listitem', { name: 'Cálculo I' })
    fireEvent.click(folderCard)
    expect(screen.getByLabelText('rota')).toHaveTextContent('/biblioteca/calc')
  })
})
