import { useEffect, useRef, useState } from 'react'
import { createPortal } from 'react-dom'

import type { RecordingMark } from '@/types/domain'
import { MarksTimeline } from '@/components/reader/MarksTimeline'
import type { MeetingMedia } from '@/components/reader/MediaPlayer'
import { ScreenAnnotator } from '@/components/recording/ScreenAnnotator'
import { Dialog } from '@/components/ui/Dialog'
import { Icon } from '@/components/ui/Icon'
import { newId } from '@/lib/ids'
import { type CapturedFrame, captureVideoElementFrame, copyDataUrlImage, downloadDataUrl } from '@/lib/recording/annotate'
import { clockTime } from '@/lib/transcription/export'
import { useUiStore } from '@/stores/ui'
import '@/styles/screen-annotator.css'

export interface MediaMarksEditorProps {
  title: string
  media: MeetingMedia
  durationHint?: number
  marks: RecordingMark[]
  onSaveMarks(marks: RecordingMark[]): void
  onClose(): void
}

/**
 * Post-recording & External Media Marking Editor ("editorzinho"):
 * works on ANY video or audio item (recorded in the app OR imported externally),
 * even without transcription or Ata — supports Flameshot frame annotations,
 * clip ranges [início -> fim], timestamp notes, timeline preview, and PNG copy/download.
 */
export function MediaMarksEditor({ title, media, durationHint = 0, marks, onSaveMarks, onClose }: MediaMarksEditorProps) {
  const toast = useUiStore(state => state.toast)
  const mediaRef = useRef<HTMLVideoElement | HTMLAudioElement | null>(null)
  const [currentTime, setCurrentTime] = useState(0)
  const [duration, setDuration] = useState(durationHint)
  const [clipStart, setClipStart] = useState<number | null>(null)
  const [clipCaption, setClipCaption] = useState('')
  const [annotating, setAnnotating] = useState<{ frame: CapturedFrame; at: number } | null>(null)
  const [zoom, setZoom] = useState<RecordingMark | null>(null)
  const [confirmDelete, setConfirmDelete] = useState<RecordingMark | null>(null)

  useEffect(() => {
    if (!media.url && media.available) void media.request()
  }, [media])

  useEffect(() => {
    const onKey = (event: KeyboardEvent) => {
      if (event.key === 'Escape' && !annotating && !zoom && !confirmDelete) onClose()
    }
    window.addEventListener('keydown', onKey)
    return () => window.removeEventListener('keydown', onKey)
  }, [onClose, annotating, zoom, confirmDelete])

  const seek = (seconds: number) => {
    const el = mediaRef.current
    const target = Math.max(0, duration > 0 ? Math.min(duration, seconds) : seconds)
    setCurrentTime(target)
    if (el) {
      try {
        el.currentTime = target
      } catch {
        /* ignore before metadata */
      }
    }
  }

  const nowSeconds = () => {
    const el = mediaRef.current
    return Math.round(el && Number.isFinite(el.currentTime) ? el.currentTime : currentTime)
  }

  const ordered = [...marks].sort((a, b) => a.at - b.at)

  const commit = (next: RecordingMark[]) => {
    onSaveMarks([...next].sort((a, b) => a.at - b.at))
  }

  const openFrameAnnotator = () => {
    const el = mediaRef.current
    if (!media.video || !(el instanceof HTMLVideoElement)) {
      toast('A marcação visual de imagem está disponível para vídeos.')
      return
    }
    el.pause()
    const frame = captureVideoElementFrame(el)
    if (!frame) {
      toast('Aguarde o vídeo carregar o primeiro quadro para tirar print.')
      return
    }
    setAnnotating({ frame, at: nowSeconds() })
  }

  const toggleClip = () => {
    const now = nowSeconds()
    if (clipStart === null) {
      setClipStart(now)
      toast(`Início do trecho marcado em ${clockTime(now)}`)
      return
    }
    const start = Math.min(clipStart, now)
    const end = Math.max(clipStart, now)
    const el = mediaRef.current
    const thumb = media.video && el instanceof HTMLVideoElement ? captureVideoElementFrame(el, 640)?.dataUrl : undefined
    const created: RecordingMark = {
      id: newId(),
      kind: 'clip',
      at: start,
      endAt: end,
      text: clipCaption.trim(),
      ...(thumb ? { image: thumb } : {}),
    }
    commit([...marks, created])
    setClipStart(null)
    setClipCaption('')
    toast(`Trecho salvo: ${clockTime(start)} – ${clockTime(end)}`)
  }

  const addQuickMark = () => {
    const at = nowSeconds()
    const created: RecordingMark = { id: newId(), kind: 'mark', at, text: '' }
    commit([...marks, created])
    toast(`Momento marcado em ${clockTime(at)}`)
  }

  const updateCaption = (mark: RecordingMark, text: string) => {
    const isClip = mark.kind === 'clip'
    commit(marks.map(item => (item.id === mark.id ? { ...item, text, kind: isClip ? 'clip' : text.trim() ? 'note' : 'mark' } : item)))
  }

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
      <div className="me-dialog" role="dialog" aria-modal="true" aria-label={`Editor de marcações: ${title}`}>
        <div className="sa-head">
          <div className="sa-title">
            <h2>Editor de marcações · {title}</h2>
            <span className="sa-time">{ordered.length}</span>
          </div>
          <button type="button" className="ibtn" aria-label="Fechar" onClick={onClose}>
            <Icon name="x" />
          </button>
        </div>

        <div className="me-grid">
          <div className="me-player-col">
            {media.url ? (
              media.video ? (
                <video
                  ref={el => {
                    mediaRef.current = el
                  }}
                  className="me-media"
                  src={media.url}
                  controls
                  crossOrigin={media.streamed ? 'use-credentials' : media.remote ? 'anonymous' : undefined}
                  onTimeUpdate={event => setCurrentTime(event.currentTarget.currentTime)}
                  onLoadedMetadata={event => {
                    if (Number.isFinite(event.currentTarget.duration) && event.currentTarget.duration > 0) setDuration(event.currentTarget.duration)
                  }}
                />
              ) : (
                <audio
                  ref={el => {
                    mediaRef.current = el
                  }}
                  className="me-audio"
                  src={media.url}
                  controls
                  crossOrigin={media.streamed ? 'use-credentials' : media.remote ? 'anonymous' : undefined}
                  onTimeUpdate={event => setCurrentTime(event.currentTarget.currentTime)}
                  onLoadedMetadata={event => {
                    if (Number.isFinite(event.currentTarget.duration) && event.currentTarget.duration > 0) setDuration(event.currentTarget.duration)
                  }}
                />
              )
            ) : (
              <div className="empty" style={{ minHeight: 160 }}>
                <span className="muted">{media.available ? 'Carregando mídia…' : 'Mídia indisponível neste aparelho.'}</span>
              </div>
            )}

            <div className="me-controls">
              <button type="button" className="btn quiet" onClick={() => seek(currentTime - 5)}>
                −5 s
              </button>
              <span className="me-clock">{clockTime(Math.round(currentTime))}</span>
              <button type="button" className="btn quiet" onClick={() => seek(currentTime + 5)}>
                +5 s
              </button>
            </div>

            <MarksTimeline marks={ordered} duration={duration} currentTime={currentTime} onSeek={seek} />

            <div className="me-mark-actions">
              {media.video && (
                <button type="button" className="btn primary" disabled={!media.url} onClick={openFrameAnnotator}>
                  <Icon name="pen" />
                  Print e anotar quadro
                </button>
              )}
              <button type="button" className={`btn ${clipStart !== null ? 'danger' : ''}`} onClick={toggleClip}>
                <Icon name={clipStart !== null ? 'check' : 'flag'} />
                {clipStart !== null ? `Finalizar trecho (desde ${clockTime(clipStart)})` : 'Iniciar trecho'}
              </button>
              {clipStart !== null && (
                <button type="button" className="btn quiet" onClick={() => setClipStart(null)}>
                  Cancelar trecho
                </button>
              )}
              <button type="button" className="btn quiet" onClick={addQuickMark}>
                Marcar momento
              </button>
            </div>

            {clipStart !== null && (
              <input
                type="text"
                className="input"
                aria-label="Legenda do trecho"
                placeholder="Legenda opcional para este trecho…"
                value={clipCaption}
                onChange={event => setClipCaption(event.target.value)}
              />
            )}
          </div>

          <div className="me-list-col">
            <div className="me-list-head">
              <span>Marcações salvas ({ordered.length})</span>
            </div>
            <div className="me-list-scroll">
              {ordered.length === 0 ? (
                <p className="muted" style={{ margin: 0, fontSize: 13 }}>
                  Pause o vídeo no ponto desejado para capturar um print anotado, ou marque o início e o fim de um trecho. As marcações ficam salvas mesmo sem gerar Ata.
                </p>
              ) : (
                <ul className="lm-list" aria-label="Marcações salvas">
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
                            <button type="button" className={`lm-badge ${isClip ? 'clip' : mark.image ? 'shot' : ''}`} onClick={() => seek(mark.at)} title="Ir para este ponto">
                              {isClip ? `Trecho ${clockTime(mark.at)} – ${clockTime(mark.endAt!)}` : clockTime(mark.at)}
                            </button>
                          </div>
                          <input
                            type="text"
                            className="input lm-caption-input"
                            aria-label={`Legenda da marcação de ${clockTime(mark.at)}`}
                            placeholder="Adicionar legenda…"
                            value={mark.text}
                            onChange={event => updateCaption(mark, event.target.value)}
                          />
                          <div className="lm-acts">
                            {mark.image && (
                              <>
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
        </div>
      </div>

      {annotating && (
        <ScreenAnnotator
          initialFrame={annotating.frame}
          capturedAt={annotating.at}
          onSave={(image, caption, at) => {
            const created: RecordingMark = { id: newId(), kind: caption ? 'note' : 'mark', at, text: caption, image }
            commit([...marks, created])
            toast(`Print salvo em ${clockTime(at)}`)
          }}
          onClose={() => setAnnotating(null)}
        />
      )}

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
                  commit(marks.filter(item => item.id !== confirmDelete.id))
                  setConfirmDelete(null)
                }}
              >
                Apagar marcação
              </button>
            </>
          }
        >
          <div className="db">
            <p style={{ margin: 0 }}>A marcação de {clockTime(confirmDelete.at)} será removida desta mídia.</p>
          </div>
        </Dialog>
      )}
    </div>
  )

  return createPortal(node, document.body)
}
