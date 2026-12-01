import { type MouseEvent, useState } from 'react'

import type { RecordingMark } from '@/types/domain'
import { Dialog } from '@/components/ui/Dialog'
import { Icon } from '@/components/ui/Icon'
import { copyDataUrlImage, downloadDataUrl } from '@/lib/recording/annotate'
import { clockTime } from '@/lib/transcription/export'
import { useUiStore } from '@/stores/ui'

export interface MarkActions {
  editing: string | null
  onEditing(id: string | null): void
  onChange(mark: RecordingMark): void
  onRemove(id: string): void
}

const apart = (event: MouseEvent) => event.stopPropagation()

const stampOf = (mark: RecordingMark) =>
  mark.kind === 'clip' && mark.endAt !== undefined ? `${clockTime(mark.at)} – ${clockTime(mark.endAt)}` : clockTime(mark.at)
const titleOf = (mark: RecordingMark) =>
  `${mark.kind === 'clip' ? 'Trecho marcado' : mark.kind === 'mark' ? 'Momento marcado' : 'Anotação'} em ${stampOf(mark)}`
const nameOf = (mark: RecordingMark) =>
  `${mark.kind === 'clip' ? 'o trecho' : mark.kind === 'mark' ? 'a marcação' : 'a anotação'} de ${stampOf(mark)}`

export function MarkGlyph({ kind }: { kind: RecordingMark['kind'] }) {
  return (
    <svg className="ic" viewBox="0 0 24 24" aria-hidden="true">
      {kind === 'clip' ? (
        <path d="M4 7h16v10H4zM9 7v10M15 7v10" />
      ) : kind === 'mark' ? (
        <path d="M6 21V4.5M6 5h11l-2 3.5 2 3.5H6" />
      ) : (
        <path d="M5 5.5h14v10H10l-4 3.5v-3.5H5z" />
      )}
    </svg>
  )
}

function MarkEditor({ mark, actions }: { mark: RecordingMark; actions: MarkActions }) {
  const [text, setText] = useState(mark.text)
  const keep = () => {
    const clean = text.trim()
    if (clean !== mark.text) {
      actions.onChange({ ...mark, text: clean, kind: mark.kind === 'clip' ? 'clip' : clean ? 'note' : 'mark' })
    }
    actions.onEditing(null)
  }
  return (
    <span className={`tr-mark editing ${mark.kind}`} role="note" aria-label={titleOf(mark)} onClick={apart}>
      <MarkGlyph kind={mark.kind} />
      <time>{stampOf(mark)}</time>
      <input
        className="tr-mark-text"
        aria-label="Texto da anotação"
        placeholder="Anotação (opcional) · Enter guarda"
        autoFocus
        value={text}
        onChange={event => setText(event.target.value)}
        onKeyDown={event => {
          if (event.key === 'Enter') keep()
          if (event.key === 'Escape') actions.onEditing(null)
        }}
      />
      <button className="tr-mark-del" aria-label={`Apagar ${nameOf(mark)}`} title="Apagar" onClick={() => actions.onRemove(mark.id)}>
        <Icon name="trash" />
      </button>
    </span>
  )
}

/** The marks, in a row. With `onPlay` each time plays the media from there (a list with no speech around it to click). */
export function Markers({ marks, actions, onPlay }: { marks: RecordingMark[]; actions?: MarkActions; onPlay?(seconds: number): void }) {
  const [preview, setPreview] = useState<RecordingMark | null>(null)
  const toast = useUiStore(state => state.toast)
  if (!marks.length) return null

  const renderShot = (mark: RecordingMark) =>
    mark.image ? (
      <button
        type="button"
        className="tr-mark-shot"
        aria-label={`Ver print de ${stampOf(mark)}`}
        title="Ampliar print"
        onClick={event => {
          apart(event)
          setPreview(mark)
        }}
      >
        <img src={mark.image} alt={mark.text || `Print em ${stampOf(mark)}`} />
      </button>
    ) : null

  return (
    <>
      <div className="tr-marks">
        {marks.map(mark => {
          if (actions?.editing === mark.id) return <MarkEditor key={mark.id} mark={mark} actions={actions} />
          if (onPlay) {
            return (
              <span key={mark.id} className={`tr-mark ${mark.kind}`} role="note" aria-label={titleOf(mark)}>
                <button className="tr-mark-play" aria-label={`Tocar a partir de ${clockTime(mark.at)}`} title="Tocar a partir daqui" onClick={() => onPlay(mark.at)}>
                  <MarkGlyph kind={mark.kind} />
                  <time>{stampOf(mark)}</time>
                </button>
                {renderShot(mark)}
                {actions ? (
                  <button className="tr-mark-open" aria-label={`Editar ${nameOf(mark)}`} title="Editar ou apagar" onClick={() => actions.onEditing(mark.id)}>
                    {mark.text ? <span>{mark.text}</span> : <Icon name="pen" />}
                  </button>
                ) : (
                  mark.text && <span>{mark.text}</span>
                )}
              </span>
            )
          }
          const body = (
            <>
              <MarkGlyph kind={mark.kind} />
              <time>{stampOf(mark)}</time>
              {mark.text && <span>{mark.text}</span>}
            </>
          )
          return (
            <span key={mark.id} className={`tr-mark ${mark.kind}`} role="note" aria-label={titleOf(mark)}>
              {renderShot(mark)}
              {actions ? (
                <button
                  className="tr-mark-open"
                  aria-label={`Editar ${nameOf(mark)}`}
                  title="Editar ou apagar"
                  onClick={event => {
                    apart(event)
                    actions.onEditing(mark.id)
                  }}
                >
                  {body}
                </button>
              ) : (
                body
              )}
            </span>
          )
        })}
      </div>
      {preview?.image && (
        <Dialog
          title={preview.text || titleOf(preview)}
          onClose={() => setPreview(null)}
          footer={
            <>
              {onPlay && (
                <button
                  type="button"
                  className="btn quiet"
                  onClick={() => {
                    onPlay(preview.at)
                    setPreview(null)
                  }}
                >
                  <Icon name="play" />
                  Tocar a partir de {clockTime(preview.at)}
                </button>
              )}
              <button
                type="button"
                className="btn quiet"
                onClick={async () => {
                  const ok = await copyDataUrlImage(preview.image!)
                  toast(ok ? 'Print copiado.' : 'Não deu para copiar. Use Baixar PNG.')
                }}
              >
                Copiar
              </button>
              <button
                type="button"
                className="btn quiet"
                onClick={() => downloadDataUrl(preview.image!, `marcacao-${clockTime(preview.at).replace(/:/g, '-')}.png`)}
              >
                <Icon name="download" />
                Baixar PNG
              </button>
              <button type="button" className="btn primary" onClick={() => setPreview(null)}>
                Fechar
              </button>
            </>
          }
        >
          <div className="db">
            <img className="tr-shot-full" src={preview.image} alt={preview.text || titleOf(preview)} />
          </div>
        </Dialog>
      )}
    </>
  )
}

/** The marks of a media that has no transcription to hold them: a list of their own, each one playable. */
export function MarkList({ marks, actions, onPlay }: { marks: RecordingMark[]; actions?: MarkActions; onPlay?(seconds: number): void }) {
  if (!marks.length) return null
  return (
    <section className="mark-list" aria-label="Momentos marcados">
      <h3>Momentos marcados</h3>
      <Markers marks={[...marks].sort((a, b) => a.at - b.at)} actions={actions} onPlay={onPlay} />
    </section>
  )
}
