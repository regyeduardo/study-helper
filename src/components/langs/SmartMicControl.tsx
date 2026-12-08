import { type FormEvent, type KeyboardEvent, useEffect, useId, useRef, useState } from 'react'

import { Icon } from '@/components/ui/Icon'
import {
  acquireWarmMic,
  MAX_RECORD_MS,
  micErrorMessage,
  type MicRecorderHandle,
  type RecordedAudio,
  type WarmMicSession,
} from '@/lib/langs/recorder'

export interface SmartMicControlProps {
  warmMic: WarmMicSession | null
  onWarmMicReady?: (session: WarmMicSession) => void
  maxDurationMs?: number
  defaultMode?: 'mic' | 'keyboard'
  handsFree?: boolean
  onHandsFreeChange?: (enabled: boolean) => void
  /** Increment or change after Tutor prompt finishes speaking to auto-open mic when handsFree is enabled. */
  autoTriggerKey?: string | number
  disabled?: boolean
  busy?: boolean
  multiline?: boolean
  placeholder?: string
  submitLabel?: string
  inputAriaLabel?: string
  onAudioSubmit: (audio: RecordedAudio) => void
  onTextSubmit: (text: string) => void
}

const HOLD_THRESHOLD_MS = 300

function formatClock(ms: number): string {
  const totalSec = Math.max(0, Math.floor(ms / 1000))
  const m = Math.floor(totalSec / 60)
  const s = totalSec % 60
  return `${String(m).padStart(2, '0')}:${String(s).padStart(2, '0')}`
}

/**
 * Single WhatsApp-style hybrid microphone & free-typing control (Spec 014 FR-009):
 * - Short tap (< 300 ms): starts recording on 1st tap, stops & sends on 2nd tap.
 * - Long hold (>= 300 ms): walkie-talkie mode, sends on pointer release.
 * - Pre-warmed 250 ms ring-buffer capture (< 10 ms start, zero cut first syllable, quick-tap race safe).
 * - Discreet keyboard toggle (free full-sentence input, IME-safe Enter submit, zero chips/multiple choice).
 * - Optional Hands-Free ("Mãos-livres") toggle with VAD silence auto-stop.
 */
export function SmartMicControl({
  warmMic,
  onWarmMicReady,
  maxDurationMs = MAX_RECORD_MS,
  defaultMode = 'mic',
  handsFree = false,
  onHandsFreeChange,
  autoTriggerKey,
  disabled = false,
  busy = false,
  multiline = false,
  placeholder = 'Digite a frase completa...',
  submitLabel = 'Enviar',
  inputAriaLabel,
  onAudioSubmit,
  onTextSubmit,
}: SmartMicControlProps) {
  const inputId = useId()
  const formRef = useRef<HTMLFormElement>(null)
  const [mode, setMode] = useState<'mic' | 'keyboard'>(defaultMode)
  const [recording, setRecording] = useState(false)
  const [level, setLevel] = useState(0)
  const [elapsedMs, setElapsedMs] = useState(0)
  const [text, setText] = useState('')
  const [micError, setMicError] = useState<string | null>(null)

  const localWarmRef = useRef<WarmMicSession | null>(null)
  const handleRef = useRef<MicRecorderHandle | null>(null)
  const pressDownAtRef = useRef<number | null>(null)
  const pressingRef = useRef(false)
  const lastCompositionEndRef = useRef<number | null>(null)

  useEffect(() => {
    return () => {
      handleRef.current?.cancel()
      handleRef.current = null
      localWarmRef.current?.release()
      localWarmRef.current = null
    }
  }, [])

  const finishRecording = async () => {
    const h = handleRef.current
    if (!h) return
    handleRef.current = null
    setRecording(false)
    setLevel(0)
    const audio = await h.stop()
    if (audio.wav.size > 44) {
      onAudioSubmit(audio)
    }
  }

  const cancelRecording = () => {
    pressingRef.current = false
    pressDownAtRef.current = null
    handleRef.current?.cancel()
    handleRef.current = null
    setRecording(false)
    setLevel(0)
    setElapsedMs(0)
  }

  const beginRecording = async (useVad: boolean) => {
    if (disabled || busy || handleRef.current) return
    setMicError(null)
    try {
      let session = warmMic ?? localWarmRef.current
      if (!session || !session.isWarm) {
        session = await acquireWarmMic()
        if (onWarmMicReady) {
          onWarmMicReady(session)
        } else {
          localWarmRef.current = session
        }
      }
      // Race safety: if user did a quick hold-and-release while cold getUserMedia was resolving, do not leave mic stuck!
      if (pressDownAtRef.current !== null && !pressingRef.current && Date.now() - pressDownAtRef.current >= HOLD_THRESHOLD_MS) {
        pressDownAtRef.current = null
        return
      }
      setElapsedMs(0)
      setRecording(true)
      handleRef.current = session.startCapture({
        maxDurationMs,
        vadAutoStop: useVad,
        onLevel: (lvl, ms) => {
          setLevel(lvl)
          setElapsedMs(ms)
        },
        onAutoStop: audio => {
          handleRef.current = null
          setRecording(false)
          setLevel(0)
          if (audio.wav.size > 44) onAudioSubmit(audio)
        },
      })
    } catch (err) {
      setRecording(false)
      setMicError(micErrorMessage(err))
      setMode('keyboard')
    }
  }

  // Hands-free auto-open after Tutor prompt playback finishes
  useEffect(() => {
    if (!handsFree || mode !== 'mic' || disabled || busy || autoTriggerKey === undefined) return
    void beginRecording(true)
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [autoTriggerKey, handsFree])

  const handlePointerDown = () => {
    if (disabled || busy) return
    if (recording) {
      // Second tap stops & sends
      pressingRef.current = false
      pressDownAtRef.current = null
      void finishRecording()
      return
    }
    pressingRef.current = true
    pressDownAtRef.current = Date.now()
    void beginRecording(handsFree)
  }

  const handlePointerUp = () => {
    if (!pressingRef.current) return
    pressingRef.current = false
    const downAt = pressDownAtRef.current
    pressDownAtRef.current = null
    if (downAt !== null && Date.now() - downAt >= HOLD_THRESHOLD_MS && handleRef.current) {
      // Walkie-talkie hold > 300 ms: send immediately on release!
      void finishRecording()
    }
  }

  const handleFormSubmit = (e: FormEvent) => {
    e.preventDefault()
    const clean = text.trim()
    if (!clean || disabled || busy) return
    setText('')
    onTextSubmit(clean)
  }

  const handleKeyDown = (e: KeyboardEvent<HTMLInputElement | HTMLTextAreaElement>) => {
    if (e.key !== 'Enter') return
    if (multiline && e.shiftKey) return
    e.preventDefault()
    if (e.nativeEvent.isComposing || e.keyCode === 229) return
    if (lastCompositionEndRef.current !== null && Math.abs(e.timeStamp - lastCompositionEndRef.current) < 50) return
    formRef.current?.requestSubmit()
  }

  const bars = [0.35, 0.6, 0.85, 1, 0.8, 0.55, 0.4]

  return (
    <div className="lg-smart-mic">
      {micError && (
        <p className="lg-mic-alert" role="alert">
          <Icon name="warn" /> {micError}
        </p>
      )}

      {mode === 'mic' ? (
        <div className={`lg-mic-bar ${recording ? 'is-rec' : ''}`}>
          <button
            type="button"
            className={`lg-mic-fab ${recording ? 'is-rec' : ''}`}
            disabled={disabled || busy}
            onPointerDown={handlePointerDown}
            onPointerUp={handlePointerUp}
            onPointerCancel={handlePointerUp}
            aria-label={recording ? 'Enviar fala gravada' : 'Toque para falar ou segure para gravar'}
          >
            <Icon name={recording ? 'check' : 'mic'} />
            <span>{recording ? 'Enviar fala' : busy ? 'Avaliando...' : 'Falar'}</span>
          </button>

          {recording ? (
            <div className="lg-mic-live" role="status" aria-live="polite">
              <div className="lg-mic-wave" aria-hidden="true">
                {bars.map((w, idx) => (
                  <i key={idx} style={{ transform: `scaleY(${Math.max(0.18, Math.min(1, 0.2 + level * w))})` }} />
                ))}
              </div>
              <span className="lg-mic-clock">
                {formatClock(elapsedMs)} / {formatClock(maxDurationMs)}
              </span>
              <button type="button" className="btn quiet lg-mic-cancel" onClick={cancelRecording}>
                <Icon name="x" /> Cancelar
              </button>
            </div>
          ) : (
            <span className="lg-mic-hint">Toque para iniciar/enviar ou segure para falar</span>
          )}

          <div className="lg-mic-toggles">
            {onHandsFreeChange && (
              <button
                type="button"
                className={`btn quiet lg-hf-pill ${handsFree ? 'on' : ''}`}
                aria-pressed={handsFree}
                disabled={disabled || busy}
                onClick={() => onHandsFreeChange(!handsFree)}
                title="Abre o microfone após a voz do Tutor e envia no silêncio"
              >
                Mãos-livres
              </button>
            )}
            <button
              type="button"
              className="btn quiet lg-kb-toggle"
              disabled={disabled || busy || recording}
              onClick={() => setMode('keyboard')}
            >
              <Icon name="pen" /> Digitar
            </button>
          </div>
        </div>
      ) : (
        <form ref={formRef} className="lg-kb-form" onSubmit={handleFormSubmit}>
          <label htmlFor={inputId} className="sr-only">
            {inputAriaLabel ?? placeholder}
          </label>
          {multiline ? (
            <textarea
              id={inputId}
              className="input lg-kb-textarea"
              rows={2}
              value={text}
              disabled={disabled || busy}
              placeholder={placeholder}
              onChange={e => setText(e.target.value)}
              onCompositionEnd={e => {
                lastCompositionEndRef.current = e.timeStamp
              }}
              onKeyDown={handleKeyDown}
            />
          ) : (
            <input
              id={inputId}
              type="text"
              className="input lg-kb-input"
              value={text}
              disabled={disabled || busy}
              placeholder={placeholder}
              autoComplete="off"
              onChange={e => setText(e.target.value)}
              onCompositionEnd={e => {
                lastCompositionEndRef.current = e.timeStamp
              }}
              onKeyDown={handleKeyDown}
            />
          )}
          <div className="lg-kb-actions">
            <button
              type="button"
              className="btn quiet lg-kb-toggle"
              disabled={disabled || busy}
              onClick={() => setMode('mic')}
            >
              <Icon name="mic" /> Microfone
            </button>
            {onHandsFreeChange && (
              <button
                type="button"
                className={`btn quiet lg-hf-pill ${handsFree ? 'on' : ''}`}
                aria-pressed={handsFree}
                disabled={disabled || busy}
                onClick={() => onHandsFreeChange(!handsFree)}
              >
                Mãos-livres
              </button>
            )}
            <button type="submit" className="btn primary" disabled={disabled || busy || !text.trim()}>
              {busy ? 'Enviando...' : submitLabel}
            </button>
          </div>
        </form>
      )}
    </div>
  )
}
