import { memo } from 'react'
import { Link, useNavigate } from 'react-router-dom'

import type { FileMeta, FolderMeta } from '@/types/domain'
import { FamilyCount, MotherBadge } from '@/components/library/Badges'
import { DateLine, kindIcon, kindLine, Marked, OptionsButton, Snippet, TableCheck } from '@/components/library/FileRows'
import { SaveToDrive } from '@/components/library/SaveToDrive'
import { AwayMark, LocalMark, useIsLocal } from '@/components/library/SyncLocal'
import { useFileActions } from '@/components/library/use-file-actions'
import { FolderIcon } from '@/components/ui/FolderIcon'
import { Icon } from '@/components/ui/Icon'
import { typeInfo } from '@/lib/file-types'
import type { SearchHit } from '@/lib/library-search'
import { paths } from '@/lib/paths'
import { useUiStore } from '@/stores/ui'

type FileActions = ReturnType<typeof useFileActions>

const onCardKey = (open: () => void) => (event: React.KeyboardEvent<HTMLElement>) => {
  if (event.key === 'Enter' && event.target === event.currentTarget) open()
}

interface FolderCardProps {
  folder: FolderMeta
  items: number
  selectable: boolean
  draggable: boolean
  actions: FileActions
}

export const FolderCard = memo(function FolderCard({ folder, items, selectable, draggable, actions }: FolderCardProps) {
  const navigate = useNavigate()
  const selected = useUiStore(state => state.selection.has(folder.id))
  const toggleSelected = useUiStore(state => state.toggleSelected)
  const open = () => navigate(paths.folder(folder.id))

  return (
    <article
      className={`ex-card ex-card-folder${selected ? ' sel' : ''}`}
      role="listitem"
      aria-label={folder.name}
      data-folder-id={folder.id}
      tabIndex={0}
      onClick={open}
      onKeyDown={onCardKey(open)}
      {...(draggable ? actions.dragFolder(folder) : {})}
      {...(selectable ? actions.dropTarget(folder.id) : {})}
    >
      <div className="ex-card-head">
        <div className="ex-card-lead">
          {selectable && (
            <span className="ex-card-check" onClick={event => event.stopPropagation()}>
              <TableCheck checked={selected} label={`Marcar ${folder.name}`} onToggle={() => toggleSelected(folder.id)} />
            </span>
          )}
          <span className="ex-card-badge folder">
            <FolderIcon color={folder.color} />
          </span>
        </div>
        <div className="ex-card-act">
          {selectable && (
            <button
              className={`ibtn star ${folder.favorite ? 'on' : ''}`}
              onClick={event => (event.stopPropagation(), void actions.toggleFolderFavorite(folder))}
              aria-label={folder.favorite ? 'Tirar dos favoritos' : 'Favoritar'}
            >
              <Icon name="star" />
            </button>
          )}
          {selectable && <OptionsButton kind="folder" id={folder.id} name={folder.name} />}
        </div>
      </div>

      <div className="ex-card-body">
        <div className="ex-card-title">{folder.name}</div>
        <div className="ex-card-meta">
          <span>{items === 0 ? 'Pasta vazia' : `${items} ${items === 1 ? 'item' : 'itens'}`}</span>
          <LocalMark id={folder.id} />
          <AwayMark awayId={folder.awayParentId} />
        </div>
      </div>

      <div className="ex-card-foot">
        <DateLine at={folder.updated.at} />
      </div>
    </article>
  )
})

interface FileCardProps {
  file: FileMeta
  hit?: SearchHit
  onOpen?(): void
  folderName?: string
  place?: string | null
  selectable: boolean
  draggable: boolean
  actions: FileActions
}

export const FileCard = memo(function FileCard({ file, hit, onOpen, folderName, place, selectable, draggable, actions }: FileCardProps) {
  const selected = useUiStore(state => state.selection.has(file.id))
  const toggleSelected = useUiStore(state => state.toggleSelected)
  const local = useIsLocal(file.id)
  const open = onOpen ?? (() => actions.openFile(file))
  const tone = typeInfo(file.type).tone

  return (
    <article
      className={`ex-card ex-card-file${selected ? ' sel' : ''}`}
      role="listitem"
      aria-label={file.name}
      data-file-id={file.id}
      tabIndex={0}
      onClick={open}
      onKeyDown={onCardKey(open)}
      {...(draggable ? actions.dragFile(file) : {})}
    >
      <div className="ex-card-head">
        <div className="ex-card-lead">
          {selectable && (
            <span className="ex-card-check" onClick={event => event.stopPropagation()}>
              <TableCheck checked={selected} label={`Marcar ${file.name}`} onToggle={() => toggleSelected(file.id)} />
            </span>
          )}
          <span className={`ex-card-badge ${tone}`}>
            <Icon name={kindIcon(file)} />
          </span>
          <span className="ex-card-kind">{kindLine(file)}</span>
        </div>
        <div className="ex-card-act">
          <button
            className={`ibtn star ${file.favorite ? 'on' : ''}`}
            onClick={event => (event.stopPropagation(), void actions.toggleFavorite(file))}
            aria-label={file.favorite ? 'Tirar dos favoritos' : 'Favoritar'}
          >
            <Icon name="star" />
          </button>
          <OptionsButton kind="file" id={file.id} name={file.name} />
        </div>
      </div>

      <div className="ex-card-body">
        <div className="ex-card-title">
          <span className="ex-title">{hit ? <Marked parts={hit.name} /> : file.name}</span>
          {file.status !== 'ready' && <span className="pending">{file.status === 'generating' ? 'gerando…' : 'pendente'}</span>}
        </div>
        {hit && <Snippet hit={hit} />}
        <div className="ex-card-meta">
          {folderName && (
            <Link className="ex-where" to={paths.folder(file.folderId)} onClick={event => event.stopPropagation()}>
              <Icon name="folder" />
              {folderName}
            </Link>
          )}
          <FamilyCount file={file} />
          <MotherBadge file={file} className="ex-mother" />
          {file.mastery !== null && <span className="ex-card-mastery">Prova {file.mastery}%</span>}
          {file.tags.slice(0, 3).map(tag => (
            <span key={tag} className="ex-card-tag">
              #{tag}
            </span>
          ))}
          {file.tags.length > 3 && <span className="ex-card-tag">+{file.tags.length - 3}</span>}
          {place && <span className="ex-place">{place}</span>}
          {local ? <LocalMark id={file.id} /> : <SaveToDrive fileId={file.id} compact />}
          <AwayMark awayId={file.awayFolderId} />
        </div>
      </div>

      <div className="ex-card-foot">
        <DateLine at={file.updated.at} />
      </div>
    </article>
  )
})
