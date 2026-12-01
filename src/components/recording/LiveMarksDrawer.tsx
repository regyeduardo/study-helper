import { useEffect, useState } from 'react'
import { createPortal } from 'react-dom'

import type { RecordingMark } from '@/types/domain'
import { Dialog } from '@/components/ui/Dialog'
import { Icon } from '@/components/ui/Icon'
import { copyDataUrlImage, downloadDataUrl } from '@/lib/recording/annotate'
import { clockTime } from '@/lib/transcription/export'
import { useRecorderStore } from '@/stores/recorder'
import { useUiStore } from '@/stores/ui'
import '@/styles/screen-annotator.css'

/**
 * Live Marks Viewer shown during active recording:
 * lets the user inspect every captured mark (annotated screenshots, video clips [start–end], and notes)
 * exactly as they are while recording continues.
 */
export function LiveMarksDrawer({ onClose, onFinishClip }: { onClose(): void; onFinishClip(): void }) {
  const { marks, activeClipStart, seconds, updateMark, removeMark, cancelClip } = useRecorderStore()
  const toast = useUiStore(state => state.toast)
  const [zoom, setZoom] = useState<RecordingMark | null>(null)
  const [confirmDelete, setConfirmDelete] = useState<RecordingMark | null>(null)

  useEffect(() => {
    const onKey = (event: KeyboardEvent) => {
      if (event.key === 'Escape' && !zoom && !confirmDelete) onClose()
    }
    window.addEventListener('keydown', onKey)
    return () => window.removeEventListener('keydown', onKey)
  }, [onClose, zoom, confirmDelete])

  const ordered = [...marks].sort((a, b) => a.at - b.at)

  const copyShot = async (mark: RecordingMark) => {
    if (!mark.image) return
    const ok = await copyDataUrlImage(mark.image)
    toast(ok ? 'Print copiado.' : 'Não deu para copiar. Use Baixar PNG.')
  }

  const downloadShot = (mark: RecordingMark) => {
    if (!mark.image) return
    downloadDataUrl(mark.image, `marcacao-${clockTime(mark.at).replace(/:/g, '-')}.png`)
  }

  const node = (
    <div className="sa-backdrop" role="presentation" onClick={event => event.target === event.currentTarget && onClose()}>
      <div className="lm-dialog" role="dialog" aria-modal="true" aria-label="Marcações desta gravação">
        <div className="sa-head">
          <div className="sa-title">
            <h2>Marcações desta gravação</h2>
            <span className="sa-time">{ordered.length}</span>
          </div>
          <button type="button" className="ibtn" aria-label="Fechar" onClick={onClose}>
            <Icon name="x" />
          </button>
        </div>

        <div className="lm-body">
          {activeClipStart !== null && (
            <div className="lm-clip-live" role="status">
              <span>
                <b>Trecho em andamento:</b> iniciado em {clockTime(activeClipStart)} ({clockTime(Math.max(0, seconds - activeClipStart))})
              </span>
              <div className="lm-acts">
                <button type="button" className="btn quiet" onClick={cancelClip}>
                  Descartar trecho
                </button>
                <button type="button" className="btn danger" onClick={onFinishClip}>
                  Finalizar trecho
                </button>
              </div>
            </div>
          )}

          {ordered.length === 0 ? (
            <div className="empty">
              <div>
                <b>Nenhuma marcação ainda</b>
                <div className="muted">Use “Suíte na tela” para tirar prints anotados ou “Iniciar trecho” para marcar intervalos do vídeo.</div>
              </div>
            </div>
          ) : (
            <ul className="lm-list" aria-label="Lista de marcações">
              {ordered.map(mark => {
                const isClip = mark.kind === 'clip' && mark.endAt !== undefined
                return (
                  <li key={mark.id} className={`lm-item${mark.image ? '' : ' no-img'}`}>
                    {mark.image && (
                      <button type="button" className="lm-thumb" aria-label={`Ampliar print de ${clockTime(mark.at)}`} onClick={() => setZoom(mark)}>
                        <img src={mark.image} alt={mark.text || `Print em ${clockTime(mark.at)}`} />
                      </button>
                    )}
                    <div className="lm-info">
                      <div className="lm-meta">
                        <span className={`lm-badge ${isClip ? 'clip' : mark.image ? 'shot' : ''}`}>
                          {isClip ? `Trecho ${clockTime(mark.at)} – ${clockTime(mark.endAt!)}` : clockTime(mark.at)}
                        </span>
                        {mark.image && <span className="muted" style={{ fontSize: 11.5 }}>Print anotado</span>}
                      </div>
                      <input
                        type="text"
                        className="input lm-caption-input"
                        aria-label={`Legenda da marcação de ${clockTime(mark.at)}`}
                        placeholder="Adicionar legenda…"
                        value={mark.text}
                        onChange={event => updateMark({ ...mark, text: event.target.value, kind: isClip ? 'clip' : event.target.value.trim() ? 'note' : 'mark' })}
                      />
                      <div className="lm-acts">
                        {mark.image && (
                          <>
                            <button type="button" className="btn quiet" onClick={() => setZoom(mark)}>
                              Ampliar
                            </button>
                            <button type="button" className="btn quiet" onClick={() => void copyShot(mark)}>
                              Copiar
                            </button>
                            <button type="button" className="btn quiet" onClick={() => downloadShot(mark)}>
                              <Icon name="download" />
                              PNG
                            </button>
                          </>
                        )}
                        <button type="button" className="btn quiet danger" onClick={() => setConfirmDelete(mark)}>
                          <Icon name="trash" />
                          Apagar
                        </button>
                      </div>
                    </div>
                  </li>
                )
              })}
            </ul>
          )}
        </div>
      </div>

      {zoom?.image && (
        <Dialog
          title={zoom.text || `Print marcado em ${clockTime(zoom.at)}`}
          onClose={() => setZoom(null)}
          footer={
            <>
              <button type="button" className="btn quiet" onClick={() => void copyShot(zoom)}>
                Copiar
              </button>
              <button type="button" className="btn quiet" onClick={() => downloadShot(zoom)}>
                <Icon name="download" />
                Baixar PNG
              </button>
              <button type="button" className="btn primary" onClick={() => setZoom(null)}>
                Fechar
              </button>
            </>
          }
        >
          <div className="db">
            <img className="tr-shot-full" src={zoom.image} alt={zoom.text || `Print em ${clockTime(zoom.at)}`} />
          </div>
        </Dialog>
      )}

      {confirmDelete && (
        <Dialog
          title="Apagar esta marcação?"
          size="narrow"
          role="alertdialog"
          onClose={() => setConfirmDelete(null)}
          footer={
            <>
              <button type="button" className="btn quiet" onClick={() => setConfirmDelete(null)}>
                Cancelar
              </button>
              <button
                type="button"
                className="btn danger"
                onClick={() => {
                  removeMark(confirmDelete.id)
                  setConfirmDelete(null)
                }}
              >
                Apagar marcação
              </button>
            </>
          }
        >
          <div className="db">
            <p style={{ margin: 0 }}>A marcação de {clockTime(confirmDelete.at)} será removida desta gravação.</p>
          </div>
        </Dialog>
      )}
    </div>
  )

  return createPortal(node, document.body)
}
