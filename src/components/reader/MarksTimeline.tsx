import type { RecordingMark } from '@/types/domain'
import { clockTime } from '@/lib/transcription/export'
import '@/styles/screen-annotator.css'

interface MarksTimelineProps {
  marks: RecordingMark[]
  duration: number
  currentTime?: number | null
  onSeek(seconds: number): void
}

/**
 * Scrubbable visual indicator strip showing static print/note pins and video/audio clip ranges [start – end].
 */
export function MarksTimeline({ marks, duration, currentTime = null, onSeek }: MarksTimelineProps) {
  if (!marks.length || !Number.isFinite(duration) || duration <= 0) return null
  const pct = (seconds: number) => `${Math.max(0, Math.min(100, (seconds / duration) * 100))}%`
  const ordered = [...marks].sort((a, b) => a.at - b.at)
  const clips = ordered.filter(item => item.kind === 'clip' && item.endAt !== undefined && item.endAt > item.at)
  const pins = ordered.filter(item => !(item.kind === 'clip' && item.endAt !== undefined && item.endAt > item.at))

  return (
    <div className="mt-wrap" aria-label="Linha do tempo das marcações">
      <div className="mt-head">
        <span>Marcações na linha do tempo ({ordered.length})</span>
        <span>{clockTime(duration)}</span>
      </div>
      <div className="mt-track">
        {clips.map(clip => {
          const left = Math.max(0, Math.min(100, (clip.at / duration) * 100))
          const right = Math.max(left, Math.min(100, ((clip.endAt ?? clip.at) / duration) * 100))
          const label = `Trecho ${clockTime(clip.at)} – ${clockTime(clip.endAt!)}${clip.text ? `: ${clip.text}` : ''}`
          return (
            <button
              key={clip.id}
              type="button"
              className="mt-clip"
              style={{ left: `${left}%`, width: `${Math.max(1.2, right - left)}%` }}
              title={label}
              aria-label={label}
              onClick={() => onSeek(clip.at)}
            />
          )
        })}
        {pins.map(pin => {
          const label = `${pin.image ? 'Print' : 'Marcação'} em ${clockTime(pin.at)}${pin.text ? `: ${pin.text}` : ''}`
          return (
            <button
              key={pin.id}
              type="button"
              className={`mt-pin${pin.image ? ' shot' : ''}`}
              style={{ left: pct(pin.at) }}
              title={label}
              aria-label={label}
              onClick={() => onSeek(pin.at)}
            />
          )
        })}
        {currentTime !== null && Number.isFinite(currentTime) && <span className="mt-playhead" style={{ left: pct(currentTime) }} aria-hidden="true" />}
      </div>
    </div>
  )
}
