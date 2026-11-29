import { type ReactNode, useCallback, useEffect, useRef, useState } from 'react'

import type { RecordingData, RecordingMark } from '@/types/domain'
import { TranscriptEditModal } from '@/components/dialogs/TranscriptEditModal'
import { MediaPlayer, type MeetingMedia, playAt } from '@/components/reader/MediaPlayer'
import { MinutesTab } from '@/components/reader/MinutesTab'
import { TranscriptTab } from '@/components/reader/TranscriptTab'
import { useMarks } from '@/components/reader/use-marks'
import { Icon } from '@/components/ui/Icon'
import { clockTime, speakerName } from '@/lib/transcription/export'
import type { SecondTabAgent } from '@/stores/jobs'

export interface SecondTab {
  label: string
  node: ReactNode
}

interface MeetingTabsProps {
  fileId?: string
  recording: RecordingData
  media: MeetingMedia
  name?: string
  second?: SecondTab
  ata?: ReactNode
  onChooseParts?(): void
  onRename?(speakerId: string, name: string): void
  onGenerate?(agent: SecondTabAgent): void
  onRedo?(): void
  onRedoTranscript?(instruction: string, model: string | null): void
  onMarks?(marks: RecordingMark[]): void
  startAt?: number
  /** The transcription's warning closed for good (dono, 27/11). */
  onCloseWarning?(): void
  /** Saves batch manual edits to the transcription (FR-087); omitted on read-only live shares. */
  onSaveTranscript?(nextTexts: string[]): Promise<boolean>
}

type TabId = 'transcript' | 'second' | 'ata'

export function MeetingTabs({ fileId, recording, media, name, second, ata, onChooseParts, onRename, onGenerate, onRedo, onRedoTranscript, onMarks, startAt, onCloseWarning, onSaveTranscript }: MeetingTabsProps) {
  const player = useRef<HTMLMediaElement | null>(null)
  const [tab, setTab] = useState<TabId>(startAt !== undefined ? 'transcript' : ata ? 'ata' : second ? 'second' : 'transcript')
  const [time, setTime] = useState<number | null>(startAt ?? null)
  const [waiting, setWaiting] = useState<number | null>(startAt ?? null)
  const [editingTranscript, setEditingTranscript] = useState(false)
  const marking = useMarks(recording.marks, onMarks)
  // a mark made at the player lives in the transcription: that is where its field opens
  const addMark = marking.add
  const markHere = addMark && ((seconds: number) => {
    addMark(seconds)
    setTab('transcript')
  })

  useEffect(() => {
    if (startAt !== undefined && !media.url) void media.request()
  }, [])
  const shown: TabId = tab === 'ata' ? (ata ? 'ata' : 'transcript') : tab === 'second' && !second ? 'transcript' : tab
  const hasSecond = Boolean(second)
  const hasAta = Boolean(ata)
  const secondLabel = second && ata && second.label === 'Ata' ? 'Ata anterior' : second?.label

  useEffect(() => {
    if (hasSecond) setTab('second')
  }, [hasSecond])

  useEffect(() => {
    if (hasAta) setTab('ata')
  }, [hasAta])

  const start = useCallback((seconds: number) => {
    const audio = player.current
    if (!audio) return
    setTime(seconds)
    playAt(audio, seconds)
  }, [])

  const playFrom = (seconds: number) => {
    if (media.url) start(seconds)
    else {
      setWaiting(seconds)
      void media.request()
    }
  }

  useEffect(() => {
    if (waiting === null || !media.url) return
    setWaiting(null)
    start(waiting)
  }, [waiting, media.url, start])

  const speaking = time === null ? undefined : recording.blocks.findLast(block => block.start <= time)

  return (
    <div className="meeting">
      <div className="meeting-tabs" role="tablist" aria-label="Partes da nota">
        <button role="tab" aria-selected={shown === 'transcript'} onClick={() => setTab('transcript')}>
          Transcrição
        </button>
        {ata && (
          <button role="tab" aria-selected={shown === 'ata'} onClick={() => setTab('ata')}>
            Ata
          </button>
        )}
        {second && (
          <button role="tab" aria-selected={shown === 'second'} onClick={() => setTab('second')}>
            {secondLabel}
          </button>
        )}
        {second && onRedo && !(onChooseParts && second.label === 'Ata') && (
          <span className="meeting-make">
            <button className="btn" onClick={onRedo}>
              <Icon name="sync" />
              Refazer a {secondLabel}
            </button>
          </span>
        )}
        {!second && onGenerate && (
          <span className="meeting-make">
            <button className="btn" onClick={() => onGenerate('lesson')}>
              <Icon name="plus" />
              Gerar a Aula
            </button>
          </span>
        )}
        {onChooseParts && (
          <span className="meeting-make">
            <button className="btn" onClick={onChooseParts}>
              <Icon name="plus" />
              {ata || second?.label === 'Ata' ? 'Refazer a Ata' : 'Gerar a Ata'}
            </button>
          </span>
        )}
      </div>
      {shown === 'ata' && ata ? (
        <MinutesTab onMoment={playFrom}>{ata}</MinutesTab>
      ) : shown === 'second' && second ? (
        <MinutesTab frames={recording.frames} onMoment={playFrom}>{second.node}</MinutesTab>
      ) : (
        <TranscriptTab recording={recording} name={name} time={time} onPlay={media.available ? playFrom : undefined} onRename={onRename} onMarks={onMarks} editing={marking.editing} onEditing={marking.setEditing} onRedo={onRedoTranscript} onCloseWarning={onCloseWarning} onEditTranscript={fileId && onSaveTranscript ? () => setEditingTranscript(true) : undefined} />
      )}
      {editingTranscript && fileId && onSaveTranscript && (
        <TranscriptEditModal
          fileId={fileId}
          name={name ?? 'reunião'}
          recording={recording}
          onPlay={media.available ? playFrom : undefined}
          onConfirm={onSaveTranscript}
          onClose={() => setEditingTranscript(false)}
        />
      )}
      {media.available && (
        <div className="meeting-dock">
          {speaking && shown !== 'transcript' && (
            <button className="meeting-now" aria-label={`Ver na transcrição: ${speaking.text}`} title="Ver na transcrição" onClick={() => setTab('transcript')}>
              <b>{speaking.speaker ? speakerName(recording, speaking.speaker) : clockTime(speaking.start)}</b>
              <span>{speaking.text}</span>
            </button>
          )}
          <MediaPlayer player={player} media={media} onTime={setTime} onPlayFrom={playFrom} onMark={markHere} />
        </div>
      )}
      {!media.available && media.notice && (
        <div className="banner" role="status">
          {media.notice}
        </div>
      )}
    </div>
  )
}
