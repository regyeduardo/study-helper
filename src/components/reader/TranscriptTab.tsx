import { diffWords } from 'diff'
import { type MouseEvent, type ReactNode, useEffect, useRef, useState } from 'react'

import type { FileSidecar, RecordingData, RecordingMark, RecordingSpeaker, TranscriptBlock } from '@/types/domain'
import { ModelPick, useModelChoice } from '@/components/dialogs/ModelPick'
import { type MarkActions, MarkGlyph, Markers } from '@/components/reader/Markers'
import { Icon } from '@/components/ui/Icon'
import { newId } from '@/lib/ids'
import { clockTime, transcriptSrt, transcriptText } from '@/lib/transcription/export'
import { useLibraryStore } from '@/stores/library'
import { downloadBlob, safeFilename } from '@/utils/download'

const TONES = 4

interface TranscriptTabProps {
  recording: RecordingData
  name?: string
  time?: number | null
  onPlay?(seconds: number): void
  onRename?(speakerId: string, name: string): void
  onMarks?(marks: RecordingMark[]): void
  /** The mark being edited, when the page keeps it: a mark made at the player opens for editing here. */
  editing?: string | null
  onEditing?(id: string | null): void
  /** "Refazer a transcrição" with what is wrong, by the model chosen there (null: the default). */
  onRedo?(instruction: string, model: string | null): void
  /** The second of the speech a search found (FR-074): marked, and scrolled to. */
  found?: number | null
  /** "Exportar" (and "Refazer") above the speeches; false where the page's "⋯" has them (the entrada, dono 27/11). */
  tools?: boolean
  /** The warning closed for good, kept so (dono, 27/11: "Não permite fechar a mensagem"); without it, it closes only here. */
  onCloseWarning?(): void
  /** Opens the manual transcript editor modal (FR-087); omitted on read-only live shares. */
  onEditTranscript?(): void
  /** Spec 010 (US1): active progressive transcription streaming state; hides edit/export toolbar and shows live status pill. */
  live?: { phase?: string; doneParts?: number; totalParts?: number }
}

/** The transcription as a .txt or a .srt, named after the note: the buttons here and the "⋯" of the entrada. */
export function saveTranscript(recording: RecordingData, name: string, extension: 'txt' | 'srt'): void {
  const text = extension === 'txt' ? transcriptText(recording) : transcriptSrt(recording)
  downloadBlob(new Blob([text], { type: 'text/plain;charset=utf-8' }), `${safeFilename(name)} - transcrição.${extension}`)
}

/** "Fechar o aviso": the warning leaves the transcription kept in the note, on the screen at once and where it is saved. */
export function forgetWarning(fileId: string): void {
  const without = (sidecar: FileSidecar): FileSidecar => {
    if (!sidecar.recording?.warning) return sidecar
    const recording = { ...sidecar.recording }
    delete recording.warning
    return { ...sidecar, recording }
  }
  useLibraryStore.setState(state => (state.opened[fileId] ? { opened: { ...state.opened, [fileId]: { ...state.opened[fileId], sidecar: without(state.opened[fileId].sidecar) } } } : {}))
  void useLibraryStore.getState().updateSidecar(fileId, without)
}

const apart = (event: MouseEvent) => event.stopPropagation()

function Speech({ block }: { block: TranscriptBlock }) {
  if (!block.original) return <p>{block.text}</p>
  const parts: ReactNode[] = []
  let heard = ''
  for (const [index, part] of diffWords(block.original, block.text).entries()) {
    if (part.removed) heard = part.value
    else if (part.added) {
      parts.push(
        <span key={index} className="tr-fix" title={`Ouvido: ${heard.trim() || 'nada'}`}>
          {part.value}
        </span>,
      )
      heard = ''
    } else {
      parts.push(part.value)
      heard = ''
    }
  }
  return <p>{parts}</p>
}

function Who({ speaker, onRename }: { speaker: RecordingSpeaker; onRename?(speakerId: string, name: string): void }) {
  const [draft, setDraft] = useState<string | null>(null)
  const commit = () => {
    const name = draft?.trim()
    setDraft(null)
    if (name && (name !== speaker.name || speaker.suggested)) onRename?.(speaker.id, name)
  }
  if (draft !== null) {
    return (
      <input
        className="tr-rename"
        aria-label="Nome do falante"
        autoFocus
        value={draft}
        onClick={apart}
        onFocus={event => event.target.select()}
        onChange={event => setDraft(event.target.value)}
        onBlur={() => setDraft(null)}
        onKeyDown={event => {
          if (event.key === 'Enter') commit()
          if (event.key === 'Escape') setDraft(null)
        }}
      />
    )
  }
  return (
    <>
      {onRename ? (
        <button
          className="tr-who"
          aria-label={`Renomear ${speaker.name}`}
          title="Renomear em todas as falas"
          onClick={event => {
            apart(event)
            setDraft(speaker.name)
          }}
        >
          {speaker.name}
        </button>
      ) : (
        <span className="tr-who">{speaker.name}</span>
      )}
      {speaker.suggested && <span className="tr-hint">sugestão</span>}
      {speaker.suggested && onRename && (
        <button
          className="tr-ok"
          aria-label={`Confirmar o nome ${speaker.name}`}
          title="Confirmar este nome"
          onClick={event => {
            apart(event)
            onRename(speaker.id, speaker.name)
          }}
        >
          <svg className="ic" viewBox="0 0 24 24" aria-hidden="true">
            <path d="m5 12.5 4.5 4.5L19 7.5" />
          </svg>
        </button>
      )}
    </>
  )
}

function RedoBox({ onRedo, onClose }: { onRedo(instruction: string, model: string | null): void; onClose(): void }) {
  const [instruction, setInstruction] = useState('')
  // who redoes it is chosen here, with the default preselected
  const choice = useModelChoice('estudo')
  return (
    <div className="tr-redo" style={{ marginTop: 10 }}>
      <textarea
        className="input"
        aria-label="O que está errado na transcrição"
        placeholder="Ex.: o nome certo é João Vitor; é PIX, não pics; a fala das 02:10 é minha"
        rows={3}
        autoFocus
        value={instruction}
        onChange={event => setInstruction(event.target.value)}
      />
      <ModelPick choice={choice} />
      <div className="tr-tools">
        <button
          className="btn primary"
          disabled={!instruction.trim() || !choice.ready}
          onClick={() => {
            onRedo(instruction.trim(), choice.model || null)
            onClose()
          }}
        >
          Refazer
        </button>
        <button className="btn" onClick={onClose}>
          Cancelar
        </button>
      </div>
    </div>
  )
}

export function TranscriptTab({ recording, name = 'reunião', time = null, onPlay, onRename, onMarks, editing: keptEditing, onEditing, onRedo, found = null, tools = true, onCloseWarning, onEditTranscript, live }: TranscriptTabProps) {
  const [ownEditing, setOwnEditing] = useState<string | null>(null)
  const editing = onEditing ? (keptEditing ?? null) : ownEditing
  const setEditing = onEditing ?? setOwnEditing
  const [redoing, setRedoing] = useState(false)
  // the warning closed here: a new one (another transcription) shows again
  const [closedWarning, setClosedWarning] = useState<string | null>(null)
  const ids = recording.speakers.map(speaker => speaker.id)
  const playing = time === null ? -1 : recording.blocks.findLastIndex(block => block.start <= time)
  const foundAt = found === null ? -1 : recording.blocks.findLastIndex(block => block.start <= found)
  const foundSpeech = useRef<HTMLLIElement>(null)
  useEffect(() => {
    // a block: newer browsers return a promise from scrollIntoView, and an effect may return only its clean-up
    foundSpeech.current?.scrollIntoView?.({ block: 'center' })
  }, [foundAt])
  const marked = new Map<number, RecordingMark[]>()
  for (const mark of recording.marks) {
    const at = Math.max(0, recording.blocks.findLastIndex(block => block.start <= mark.at))
    marked.set(at, [...(marked.get(at) ?? []), mark])
  }
  const ordered = (marks: RecordingMark[]) => [...marks].sort((a, b) => a.at - b.at)
  const actions: MarkActions | undefined = onMarks && {
    editing,
    onEditing: setEditing,
    onChange: changed => onMarks(recording.marks.map(mark => (mark.id === changed.id ? changed : mark))),
    onRemove: id => {
      setEditing(null)
      onMarks(recording.marks.filter(mark => mark.id !== id))
    },
  }
  const markAt = (seconds: number) => {
    const mark: RecordingMark = { id: newId(), kind: 'mark', at: seconds, text: '' }
    onMarks?.(ordered([...recording.marks, mark]))
    setEditing(mark.id)
  }
  const play = (seconds: number) => {
    if (onPlay && !window.getSelection()?.toString()) onPlay(seconds)
  }
  return (
    <>
      {live && (
        <div className="tr-live-pill" role="status" aria-live="polite">
          <span className="tr-live-dot" aria-hidden="true" />
          <span>
            Transcrevendo ao vivo
            {live.totalParts && live.totalParts > 0 ? ` · parte ${Math.min(live.doneParts ?? 0, live.totalParts)} de ${live.totalParts}` : ''}
          </span>
        </div>
      )}
      {tools && !live && (
        <div className="tr-tools">
          <button className="btn" onClick={() => saveTranscript(recording, name, 'txt')}>
            <Icon name="download" />
            Exportar .txt
          </button>
          <button className="btn" onClick={() => saveTranscript(recording, name, 'srt')}>
            <Icon name="download" />
            Exportar .srt
          </button>
          {onEditTranscript && (
            <button className="btn" onClick={onEditTranscript}>
              <Icon name="pen" />
              Editar transcrição
            </button>
          )}
          {onRedo && (
            <button className="btn" aria-expanded={redoing} onClick={() => setRedoing(open => !open)}>
              <Icon name="sync" />
              Refazer a transcrição
            </button>
          )}
        </div>
      )}
      {tools && redoing && onRedo && <RedoBox onRedo={onRedo} onClose={() => setRedoing(false)} />}
      {recording.warning && recording.warning !== closedWarning && (
        <div className="banner" role="status" style={tools ? { marginTop: 10 } : undefined}>
          <span>{recording.warning}</span>
          <button
            className="ibtn banner-close"
            aria-label="Fechar o aviso"
            title="Fechar o aviso"
            onClick={() => {
              setClosedWarning(recording.warning ?? null)
              onCloseWarning?.()
            }}
          >
            <Icon name="x" />
          </button>
        </div>
      )}
      <ol className="tr-list" aria-label="Transcrição">
        {recording.blocks.map((block, index) => {
          const position = ids.indexOf(block.speaker)
          const clock = clockTime(block.start)
          return (
            <li
              key={`${block.start}-${block.speaker}`}
              ref={index === foundAt ? foundSpeech : undefined}
              className={['tr-block', onPlay && 'playable', index === foundAt && 'tr-found'].filter(Boolean).join(' ')}
              data-tone={block.speaker ? (Math.max(position, 0) % TONES) + 1 : 0}
              aria-current={index === playing ? 'true' : undefined}
              onClick={() => play(block.start)}
            >
              <div className="tr-head">
                {block.speaker && <Who speaker={recording.speakers[position] ?? { id: block.speaker, name: block.speaker, suggested: false }} onRename={onRename} />}
                {onPlay ? (
                  <button className="tr-time" aria-label={`Tocar a partir de ${clock}`}>
                    {clock}
                  </button>
                ) : (
                  <time className="tr-time">{clock}</time>
                )}
                {onMarks && (
                  <button
                    className="tr-add"
                    aria-label="Marcar esta fala"
                    title="Marcar ou anotar esta fala"
                    onClick={event => {
                      apart(event)
                      markAt(block.start)
                    }}
                  >
                    <MarkGlyph kind="mark" />
                  </button>
                )}
              </div>
              <Speech block={block} />
              <Markers marks={marked.get(index) ?? []} actions={actions} />
            </li>
          )
        })}
      </ol>
    </>
  )
}
