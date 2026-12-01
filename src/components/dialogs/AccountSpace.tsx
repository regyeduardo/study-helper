import { useCallback, useEffect, useState } from 'react'

import { Dialog } from '@/components/ui/Dialog'
import { Icon } from '@/components/ui/Icon'
import { stopLiveLink } from '@/controllers/live-share.controller'
import { type AccountSpace as Space, getSpace, type LargeItem, largestItems } from '@/controllers/space.controller'
import { useNestedEscape } from '@/hooks/use-nested-escape'
import { working } from '@/lib/working'
import { useLibraryStore } from '@/stores/library'
import { formatBytes } from '@/utils/format'

import '@/styles/account-space.css'

interface PendingConfirm {
  title: string
  text: string
  ok: string
  danger?: boolean
  run: () => void
}

function SpaceConfirm({ pending, onClose }: { pending: PendingConfirm; onClose(): void }) {
  useNestedEscape(onClose)
  return (
    <Dialog
      title={pending.title}
      size="narrow"
      role="alertdialog"
      onClose={onClose}
      footer={
        <>
          <button type="button" className="btn quiet" onClick={onClose}>
            Cancelar
          </button>
          <button
            type="button"
            className={`btn ${pending.danger ? 'danger' : 'primary'}`}
            onClick={() => {
              onClose()
              pending.run()
            }}
          >
            {pending.ok}
          </button>
        </>
      }
    >
      <div className="db">
        <p style={{ margin: 0, lineHeight: 1.5 }}>{pending.text}</p>
      </div>
    </Dialog>
  )
}

/**
 * The space of the account in the App (spec 007, história 5, FR-050 to FR-053; owner's choice C of 21/11, "maiores primeiro"): notes,
 * media and the Lixeira apart, what is left of the 10 GB, the warning from 9 GB, and "Liberar espaço" with the biggest first and what
 * can be done with each. Every action uses what the library already does (Locais, apagar só a mídia, Lixeira).
 */
export function AccountSpace({ onMove, onOpenFolder }: { onMove(id: string): void; onOpenFolder?(folderId: string | null): void }) {
  const [space, setSpace] = useState<Space | null>(null)
  const [items, setItems] = useState<LargeItem[] | null>(null)
  const [open, setOpen] = useState(false)
  const [error, setError] = useState<string | null>(null)
  const [confirm, setConfirm] = useState<PendingConfirm | null>(null)
  const library = useLibraryStore.getState
  const files = useLibraryStore(state => state.files)

  const refresh = useCallback(async () => {
    try {
      setSpace(await getSpace())
      setError(null)
    } catch {
      setError('Não deu para ler o espaço da conta agora.')
    }
  }, [])
  const loadItems = useCallback(async () => setItems(await largestItems().catch(() => [])), [])

  useEffect(() => void refresh(), [refresh])
  useEffect(() => {
    if (open) void loadItems()
  }, [open, loadItems])

  // after an action the space shown changes (FR-053), and the list follows
  const after = async () => {
    await refresh()
    if (open) await loadItems()
  }
  const act = (title: string, run: () => Promise<unknown>) => void working(title, run).then(ok => {
    if (ok) void after()
  })

  if (error) return <p className="muted">{error}</p>
  if (!space) return <p className="muted" role="status">Lendo o espaço da conta…</p>
  const share = (bytes: number) => `${Math.max(0, Math.min(100, (bytes / space.limit) * 100))}%`
  const near = space.used >= space.warnAt
  const full = space.free <= 0

  const sharesBytes = space.shares ?? 0
  return (
    <div className="field acc-space">
      <span className="lab">Espaço no App</span>
      <div className="acc-bar" role="img" aria-label={`${formatBytes(space.used)} de ${formatBytes(space.limit)} usados`}>
        <i className="notes" style={{ width: share(space.notes) }} />
        <i className="media" style={{ width: share(space.media) }} />
        <i className="shares" style={{ width: share(sharesBytes) }} />
        <i className="trash" style={{ width: share(space.trash) }} />
      </div>
      <ul className="acc-legend">
        <li>
          <i className="notes" /> Notas <b>{formatBytes(space.notes)}</b>
        </li>
        <li>
          <i className="media" /> Mídia <b>{formatBytes(space.media)}</b>
        </li>
        <li>
          <i className="shares" /> Compartilhamentos <b>{formatBytes(sharesBytes)}</b>
        </li>
        <li>
          <i className="trash" /> Lixeira <b>{formatBytes(space.trash)}</b>
        </li>
      </ul>
      <span className="usage">
        {formatBytes(space.used)} de {formatBytes(space.limit)} · faltam {formatBytes(space.free)}
      </span>
      {(near || full) && (
        <div className={`banner ${full ? '' : 'info'}`} role={full ? 'alert' : 'status'}>
          <Icon name="warn" />
          <span>
            {full
              ? 'O App da sua conta está cheio. Arquivos e mídias novas não vão para o App: guarde no Google Drive ou em Local, ou libere espaço. O texto que você escreve continua sendo guardado.'
              : `O App da sua conta está quase cheio: faltam ${formatBytes(space.free)}.`}
          </span>
        </div>
      )}
      <div className="acc-actions">
        <button className="btn" aria-expanded={open} onClick={() => setOpen(value => !value)}>
          <Icon name="trash" />
          Liberar espaço
        </button>
        {space.trash > 0 && (
          <button
            className="btn quiet"
            onClick={() =>
              setConfirm({
                title: 'Esvaziar a Lixeira?',
                text: `Tudo o que está na Lixeira (${formatBytes(space.trash)}) será apagado definitivamente e não poderá ser restaurado.`,
                ok: 'Esvaziar a Lixeira',
                danger: true,
                run: () => act('Esvaziando a Lixeira…', () => library().emptyTrash()),
              })
            }
          >
            Esvaziar a Lixeira ({formatBytes(space.trash)})
          </button>
        )}
      </div>
      {open && (
        <div className="acc-largest" aria-label="O que mais ocupa no App">
          {items === null ? (
            <p className="muted" role="status">
              Procurando o que mais ocupa…
            </p>
          ) : !items.length ? (
            <p className="muted">Nada guardado no App ainda.</p>
          ) : (
            <ol>
              {items.map(item => {
                const isShareCopy = item.kind === 'share_copy'
                const totalBytes = item.bytes ?? item.noteBytes + item.mediaBytes
                const sourceLabel = item.sourcePlace === 'drive' ? 'Google Drive' : item.sourcePlace === 'local' ? 'Local' : null
                const expiryLabel = isShareCopy ? (item.expiresAt ? 'link temporário' : 'link permanente') : null
                const libFile = !isShareCopy ? files.find(file => file.id === item.id) : undefined
                return (
                  <li key={item.id}>
                    <div className="acc-item">
                      <b>{item.name}</b>
                      <span className="faint">
                        {onOpenFolder && libFile && !item.trashed ? (
                          <button type="button" className="acc-folder-link" onClick={() => onOpenFolder(libFile.folderId)}>
                            {item.folderPath}
                          </button>
                        ) : (
                          item.folderPath
                        )}
                        {sourceLabel ? ` · ${sourceLabel}` : ''}
                        {expiryLabel ? ` · ${expiryLabel}` : ''}
                        {item.trashed ? ' · na Lixeira' : ''}
                      </span>
                    </div>
                    <span className="acc-size">{formatBytes(totalBytes)}</span>
                    <div className="acc-item-actions">
                      {isShareCopy ? (
                        <button
                          type="button"
                          className="btn quiet danger"
                          onClick={() =>
                            setConfirm({
                              title: `Parar de compartilhar “${item.name}”?`,
                              text: 'O link público deixará de funcionar imediatamente e a cópia compartilhada será removida.',
                              ok: 'Parar de compartilhar',
                              danger: true,
                              run: () =>
                                act(`Parando o compartilhamento de "${item.name}"…`, async () => {
                                  await stopLiveLink(item.shareId ?? item.id)
                                  await library().dropShare(item.shareId ?? item.id).catch(() => undefined)
                                }),
                            })
                          }
                        >
                          Parar de compartilhar
                        </button>
                      ) : (
                        <>
                          <button type="button" className="btn quiet" onClick={() => onMove(item.id)}>
                            Mover…
                          </button>
                          {item.mediaBytes > 0 && (
                            <button
                              type="button"
                              className="btn quiet"
                              onClick={() =>
                                setConfirm({
                                  title: `Apagar só a mídia de “${item.name}”?`,
                                  text: `A nota e a transcrição continuam salvas, mas o arquivo de mídia (${formatBytes(item.mediaBytes)}) será removido definitivamente.`,
                                  ok: 'Apagar mídia',
                                  danger: true,
                                  run: () => act(`Apagando a mídia de "${item.name}"…`, () => library().removeMedia(item.id)),
                                })
                              }
                            >
                              Apagar só a mídia
                            </button>
                          )}
                          {!item.trashed && (
                            <button
                              type="button"
                              className="btn quiet danger"
                              onClick={() =>
                                setConfirm({
                                  title: `Mandar “${item.name}” para a lixeira?`,
                                  text: 'Você pode restaurar este item depois na Lixeira.',
                                  ok: 'Mandar para a lixeira',
                                  danger: true,
                                  run: () => act(`Apagando "${item.name}"…`, () => library().trashFiles([item.id])),
                                })
                              }
                            >
                              Apagar
                            </button>
                          )}
                        </>
                      )}
                    </div>
                  </li>
                )
              })}
            </ol>
          )}
        </div>
      )}
      {confirm && <SpaceConfirm pending={confirm} onClose={() => setConfirm(null)} />}
    </div>
  )
}
