import { Icon } from '@/components/ui/Icon'
import { exportManyWithFeedback } from '@/components/library/slow-actions'
import { filesInside, useLiveLibrary } from '@/hooks/use-library-view'
import { descendantsOf } from '@/lib/family'
import { itemsOf, unheld, working } from '@/lib/working'
import { useLibraryStore } from '@/stores/library'
import { useUiStore } from '@/stores/ui'

export function SelectionBar({ hideSingle = false }: { hideSingle?: boolean }) {
  const ui = useUiStore()
  const library = useLibraryStore()
  const live = useLiveLibrary()
  const ids = [...ui.selection]
  if (!ids.length || (hideSingle && ids.length === 1)) return null
  const count = ids.length
  const folderSet = new Set(library.folders.map(folder => folder.id))
  const folderIds = ids.filter(id => folderSet.has(id))
  const fileIds = ids.filter(id => !folderSet.has(id))
  // Prova and Exportar work on notes: a checked folder counts for what is inside it
  const notes = [...new Set([...fileIds, ...filesInside(live.files, live.folders, folderIds).map(file => file.id)])]
  return (
    <div className="selbar" role="toolbar" aria-label="Seleção">
      <strong>
        {count} selecionado{count > 1 ? 's' : ''}
      </strong>
      <button className="btn sel-move" onClick={() => ui.open({ kind: 'move', fileIds, folderIds })}>
        <Icon name="move" />
        Mover para…
      </button>
      {notes.length > 0 && (
        <button className="btn" onClick={() => ui.open({ kind: 'folder-exam', folderId: null, fileIds: notes })}>
          <Icon name="exam" />
          Prova da seleção
        </button>
      )}
      <button
        className="btn"
        onClick={() => {
          // the stars light up at once and the app goes on (T194): a slow write says so in the corner, a failure puts them back, saying why
          void unheld(
            `Favoritando ${itemsOf(count)}…`,
            async () => {
              await library.updateFiles(fileIds, { favorite: true })
              for (const id of folderIds) await library.updateFolder(id, { favorite: true })
            },
            { done: `${count} nos favoritos`, failed: `Não deu para favoritar ${itemsOf(count)}` },
          )
        }}
      >
        <Icon name="star" />
        Favoritar
      </button>
      {notes.length > 0 && (
        <button className="btn" onClick={() => void exportManyWithFeedback(notes)}>
          <Icon name="download" />
          Exportar
        </button>
      )}
      <button
        className="btn sel-danger"
        onClick={() => {
          const withFamily = fileIds.find(id => descendantsOf(library.files, id).length)
          if (withFamily) {
            return ui.open({ kind: 'delete-family', fileId: withFamily, fileIds, ...(folderIds.length ? { folderIds } : {}) })
          }
          // the items leave the list at once; to the Lixeira, the app goes on (T194: a slow write says so in the corner, a failure brings
          // them back, saying why); with the media, which does not come back, the window holds the app until it is done, as before
          const trash = async (media: boolean) => {
            const work = async () => {
              if (fileIds.length) await library.trashFiles(fileIds, { media })
              for (const id of folderIds) await library.trashFolder(id)
            }
            if (!media) {
              ui.clearSelection()
              return void unheld(`Apagando ${itemsOf(count)}…`, work, { done: `${count} na lixeira`, failed: `Não deu para apagar ${itemsOf(count)}` })
            }
            if (!(await working(`Apagando ${itemsOf(count)}…`, work, { message: 'Apagando as notas e as mídias' }))) return
            ui.clearSelection()
            ui.toast(`${count} na lixeira, com a mídia`)
          }
          const one = count === 1
          if (!fileIds.some(id => library.hasMedia(id))) {
            return ui.open({
              kind: 'confirm',
              title: folderIds.length
                ? one
                  ? 'Mandar esta pasta para a lixeira?'
                  : `Mandar ${count} itens para a lixeira?`
                : `Mandar ${one ? 'esta nota' : `${count} notas`} para a lixeira?`,
              text: folderIds.length
                ? 'Os itens e o conteúdo das pastas selecionadas vão para a Lixeira. Você pode restaurar depois.'
                : `${one ? 'A nota vai' : 'As notas vão'} para a Lixeira e dá para restaurar depois.`,
              ok: 'Mandar para a lixeira',
              danger: true,
              onConfirm: () => trash(false),
            })
          }
          ui.open({
            kind: 'confirm',
            title: folderIds.length ? `Apagar ${count} itens?` : `Apagar ${count} nota${one ? '' : 's'}?`,
            text: `${one ? 'A nota vai' : 'As notas vão'} para a lixeira e dá para restaurar. A mídia (áudio ou vídeo) pode ir junto, mas aí não volta.`,
            ok: one ? 'Apagar a nota e a mídia' : 'Apagar as notas e as mídias',
            danger: true,
            onConfirm: () => trash(true),
            alt: { label: one ? 'Apagar só a nota' : 'Apagar só as notas', onConfirm: () => trash(false) },
          })
        }}
      >
        <Icon name="trash" />
        Apagar
      </button>
      <button className="btn" onClick={ui.clearSelection} style={{ marginLeft: 'auto' }}>
        <Icon name="x" />
        Limpar seleção <span className="kbd">Esc</span>
      </button>
    </div>
  )
}
