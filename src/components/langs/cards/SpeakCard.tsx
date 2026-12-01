import { useEffect, useRef, useState } from 'react'

import { Icon } from '@/components/ui/Icon'
import type { Card, SpeechAssessment } from '@/controllers/langs.controller'
import { MAX_RECORD_MS, micErrorMessage, type MicRecorderHandle, type RecordedAudio, startMicRecorder } from '@/lib/langs/recorder'
import { sayAll, stop } from '@/lib/langs/voice'

const MODE_LABEL: Record<string, string> = {
  repeat: 'Ouça e repita',
  read: 'Leia em voz alta',
  shadow: 'Fale junto com o modelo',
  answer: 'Responda em voz alta',
  translate: 'Traduza falando',
}

interface Props {
  card: Card
  locale: string
  language: string
  lang: 'native' | 'target'
  assessment: SpeechAssessment | null
  assessing: boolean
  audioUrl: string | null
  error: string | null
  onRecordComplete: (audio: RecordedAudio) => void
  onSkip: () => void
  onRetry?: () => void
}

/**
 * Speaking card following approved wireframes A + B (specs/004-aprender-idiomas/mocks/falar/):
 * - Hold-to-speak button + desktop click-to-record toggle, live audio level bar, 10 s cap
 * - Target phrase with word-level color + icon feedback (never color alone)
 * - "Como acertar" tips in Portuguese
 * - "▶ Modelo" and "▶ A sua voz" playback buttons
 * - Collapsible "Como avaliamos" showing each independent proof
 * - "Pular (não conta)" ALWAYS visible
 */
export function SpeakCard({ card, locale, language, assessment, assessing, audioUrl, error, onRecordComplete, onSkip, onRetry }: Props) {
  const [recording, setRecording] = useState(false)
  const [clickMode, setClickMode] = useState(false)
  const [level, setLevel] = useState(0)
  const [elapsedMs, setElapsedMs] = useState(0)
  const [micError, setMicError] = useState<string | null>(null)
  const [playingModel, setPlayingModel] = useState(false)
  const [playingMine, setPlayingMine] = useState(false)

  const handleRef = useRef<MicRecorderHandle | null>(null)
  const mineAudioRef = useRef<HTMLAudioElement | null>(null)
  const aliveRef = useRef(true)

  const modelTexts = ([] as string[]).concat(card.say ?? []).filter(Boolean)
  if (!modelTexts.length && card.target && card.mode !== 'translate' && card.mode !== 'answer') {
    modelTexts.push(card.target)
  }
  const showTargetBefore = card.mode !== 'translate' && card.mode !== 'answer'

  useEffect(() => {
    aliveRef.current = true
    return () => {
      aliveRef.current = false
      handleRef.current?.cancel()
      handleRef.current = null
      mineAudioRef.current?.pause()
      stop()
    }
  }, [card.id])

  const playModel = async (slow = false) => {
    const texts = modelTexts.length ? modelTexts : card.target ? [card.target] : []
    if (!texts.length) return
    setPlayingModel(true)
    await sayAll(texts, locale, { slow })
    if (aliveRef.current) setPlayingModel(false)
  }

  const playMine = () => {
    if (!audioUrl) return
    if (mineAudioRef.current) {
      mineAudioRef.current.pause()
      mineAudioRef.current = null
    }
    const el = new Audio(audioUrl)
    mineAudioRef.current = el
    setPlayingMine(true)
    el.onended = () => aliveRef.current && setPlayingMine(false)
    el.onerror = () => aliveRef.current && setPlayingMine(false)
    void el.play().catch(() => aliveRef.current && setPlayingMine(false))
  }

  const beginRecording = async (asClick = false) => {
    if (recording || assessing) return
    setMicError(null)
    stop()
    try {
      const rec = await startMicRecorder({
        onLevel: (lvl, ms) => {
          if (!aliveRef.current) return
          setLevel(lvl)
          setElapsedMs(ms)
        },
        onAutoStop: audio => {
          if (!aliveRef.current) return
          handleRef.current = null
          setRecording(false)
          setClickMode(false)
          setLevel(0)
          onRecordComplete(audio)
        },
      })
      if (!aliveRef.current) {
        rec.cancel()
        return
      }
      handleRef.current = rec
      setRecording(true)
      setClickMode(asClick)
      setElapsedMs(0)
    } catch (err) {
      setMicError(micErrorMessage(err))
    }
  }

  const stopRecording = async () => {
    const rec = handleRef.current
    if (!rec) return
    handleRef.current = null
    setRecording(false)
    setClickMode(false)
    setLevel(0)
    const audio = await rec.stop()
    if (audio.durationMs >= 150) {
      onRecordComplete(audio)
    } else {
      setMicError('Gravação muito curta. Segure o botão enquanto fala a frase.')
    }
  }

  const displayedError = micError || error
  const secsLeft = Math.max(0, Math.ceil((MAX_RECORD_MS - elapsedMs) / 1000))

  return (
    <div className="lg-card-body lg-speak">
      {card.mode && MODE_LABEL[card.mode] && <span className="lg-speak-mode">{MODE_LABEL[card.mode]}</span>}

      {/* Target phrase: plain before answering, colored + icon per word after assessment (Wireframe A) */}
      {(showTargetBefore || assessment) && (
        <div className="lg-speak-phrase" lang={language} aria-live="polite">
          {assessment?.words?.length ? (
            <p className="lg-speak-words">
              {assessment.words.map((w, idx) => (
                <span key={`${w.word}-${idx}`} className={`lg-word ${w.status}`} title={w.tip}>
                  <Icon name={w.status === 'ok' ? 'check' : 'x'} />
                  <span>{w.word}</span>
                  <span className="sr-only">{w.status === 'ok' ? ' (pronúncia boa)' : ' (precisa ajustar)'}</span>
                </span>
              ))}
            </p>
          ) : (
            card.target && <p className="lg-sentence">{card.target}</p>
          )}
        </div>
      )}

      {/* Playback controls: Model + User's own voice */}
      <div className="lg-play">
        {(modelTexts.length > 0 || (assessment && card.target)) && (
          <>
            <button type="button" className="btn lg-play-main" onClick={() => void playModel(false)} aria-pressed={playingModel}>
              <Icon name="play" />
              {playingModel ? 'Tocando…' : 'Modelo'}
            </button>
            <button type="button" className="btn quiet" onClick={() => void playModel(true)}>
              Devagar
            </button>
          </>
        )}
        {audioUrl && (
          <button type="button" className="btn" onClick={playMine} aria-pressed={playingMine}>
            <Icon name="play" />
            {playingMine ? 'Tocando…' : 'A sua voz'}
          </button>
        )}
      </div>

      {/* Hold-to-speak + desktop click-to-speak controls (Wireframe B) */}
      {!assessing && (
        <div className="lg-speak-controls">
          <button
            type="button"
            className={`btn primary lg-hold ${recording ? 'recording' : ''}`}
            disabled={assessing}
            onPointerDown={event => {
              if (clickMode) return
              event.currentTarget.setPointerCapture?.(event.pointerId)
              void beginRecording(false)
            }}
            onPointerUp={() => {
              if (!clickMode && recording) void stopRecording()
            }}
            onPointerCancel={() => {
              if (!clickMode && recording) void stopRecording()
            }}
            onKeyDown={event => {
              if ((event.key === ' ' || event.key === 'Enter') && !event.repeat && !recording) {
                event.preventDefault()
                void beginRecording(true)
              }
            }}
          >
            <Icon name="mic" />
            {recording ? `Gravando… (${secsLeft}s)` : assessment ? 'Segure para falar de novo' : 'Segure para falar'}
          </button>

          <button
            type="button"
            className="btn quiet lg-speak-toggle"
            onClick={() => (recording ? void stopRecording() : void beginRecording(true))}
          >
            {recording ? 'Parar gravação' : 'Ou clique para gravar'}
          </button>
        </div>
      )}

      {/* Live audio level meter while recording */}
      {recording && (
        <div className="lg-vu" role="status" aria-label="Nível do microfone">
          <span className="lg-vu-bar">
            <i style={{ transform: `scaleX(${Math.max(0.06, level)})` }} />
          </span>
          <span className="lg-vu-time">{(elapsedMs / 1000).toFixed(1)}s / 10s</span>
        </div>
      )}

      {/* Transparent waiting indicator while proofs run (> 2 s — Constitution IV) */}
      {assessing && (
        <div className="lg-speak-status" role="status">
          <span className="spin" aria-hidden="true" />
          <span>Avaliando sua pronúncia (fonemas + transcrição)…</span>
        </div>
      )}

      {/* Microphone or server error */}
      {displayedError && (
        <p className="lg-error" role="alert">
          {displayedError}
        </p>
      )}

      {/* Assessment feedback: Portuguese tips ("Como acertar") + collapsible "Como avaliamos" */}
      {assessment && !assessing && (
        <div className="lg-speak-result">
          {assessment.pass === null && (
            <p className="lg-speak-note" role="status">
              Não foi possível concluir a avaliação automática agora. Tente gravar de novo ou clique em “Pular (não conta)”.
            </p>
          )}
          {assessment.issues.length > 0 && (
            <section className="lg-tips" aria-label="Como acertar">
              <h4>Como acertar</h4>
              <ul>
                {assessment.issues.map((iss, i) => (
                  <li key={`${iss.word}-${i}`}>
                    {iss.word && <strong lang={language}>{iss.word}: </strong>}
                    <span>{iss.tip}</span>
                  </li>
                ))}
              </ul>
            </section>
          )}
          {assessment.pass === false && onRetry && (
            <button type="button" className="btn quiet" onClick={onRetry}>
              Limpar e tentar de novo
            </button>
          )}
          {assessment.proofs.length > 0 && (
            <details className="lg-proofs">
              <summary>Como avaliamos</summary>
              <ul>
                {assessment.proofs.map(proof => (
                  <li key={proof.name} className={proof.pass === true ? 'ok' : proof.pass === false ? 'bad' : 'na'}>
                    <span className="lg-proof-head">
                      <Icon name={proof.pass === true ? 'check' : proof.pass === false ? 'x' : 'info'} />
                      <b>{proof.label}</b>
                      <span className="lg-proof-badge">{proof.pass === true ? 'Passou' : proof.pass === false ? 'Ajustar' : 'Indisponível'}</span>
                    </span>
                    {proof.detail && <span className="lg-proof-detail">{proof.detail}</span>}
                  </li>
                ))}
              </ul>
            </details>
          )}
        </div>
      )}

      {/* Always visible skip action (ok: null — never penalizes FSRS) */}
      <div className="lg-speak-skip-row">
        <button type="button" className="btn quiet lg-skip" onClick={onSkip}>
          Pular (não conta)
        </button>
      </div>
    </div>
  )
}
