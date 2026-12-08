import { type FormEvent, useEffect, useId, useRef, useState } from 'react'

import { SmartMicControl } from '@/components/langs/SmartMicControl'
import { Icon } from '@/components/ui/Icon'
import {
  type CallanAttemptResponse,
  type FoundationDrill,
  type Item,
  langsMessage,
  submitCallanAnswer,
  type TutorPreferences,
} from '@/controllers/langs.controller'
import { same } from '@/lib/langs/grade'
import type { RecordedAudio, WarmMicSession } from '@/lib/langs/recorder'
import { taxonomyKicker } from '@/lib/langs/stage'
import { say, sayAll, stop } from '@/lib/langs/voice'

export interface CallanGear2ViewProps {
  code: string
  language: string
  locale: string
  itemId: string
  item?: Item
  drillIdx: number
  drill: FoundationDrill
  equivalences: string[][]
  preferences: TutorPreferences
  warmMic: WarmMicSession | null
  onWarmMicReady?: (session: WarmMicSession) => void
  onHandsFreeChange?: (enabled: boolean) => void
  onComplete: (res: CallanAttemptResponse) => void
}

/**
 * Engine 1b — Callan Marcha 2 (Spaced Ear-Only Reflex + Measured Latency + Mandatory Error Repetition, Spec 014 FR-003):
 * - Speaks the question 2x with prompt text HIDDEN by default so the learner listens directly without reading.
 * - "Socorro (ver texto / devagar)" reveals text & starter cue and plays at 0.7x, honestly marking usedHelp=true (4h critical return).
 * - Measures reaction latency (ms) after audio ends to distinguish automatic reflex (Good) from mental translation (Hard).
 * - On any error or help: plays & highlights the natural model sentence and REQUIRES 1 immediate spoken/typed repetition before advancing!
 */
export function CallanGear2View({
  code,
  language,
  locale,
  itemId,
  item,
  drillIdx,
  drill,
  equivalences,
  preferences,
  warmMic,
  onWarmMicReady,
  onHandsFreeChange,
  onComplete,
}: CallanGear2ViewProps) {
  const repeatInputId = useId()
  const [usedHelp, setUsedHelp] = useState(false)
  const [speakingPrompt, setSpeakingPrompt] = useState(false)
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState<string | null>(null)
  const [verdict, setVerdict] = useState<CallanAttemptResponse | null>(null)
  const [repeatDone, setRepeatDone] = useState(false)
  const [repeatText, setRepeatText] = useState('')
  const [repeatHint, setRepeatHint] = useState<string | null>(null)
  const [autoTrigger, setAutoTrigger] = useState(0)

  const reactionStartRef = useRef<number>(Date.now())
  const spokenPrompt = drill.promptTarget || drill.target

  const playTwice = async (slow = false) => {
    setSpeakingPrompt(true)
    try {
      if (slow) {
        await say(spokenPrompt, locale, { slow: true })
      } else {
        await sayAll([spokenPrompt], locale, {
          fast: preferences.foundationPace === 'fast_2x',
          repeatTwice: true,
        })
      }
    } finally {
      setSpeakingPrompt(false)
      reactionStartRef.current = Date.now()
      if (!slow) setAutoTrigger(n => n + 1)
    }
  }

  useEffect(() => {
    setUsedHelp(false)
    setVerdict(null)
    setRepeatDone(false)
    setRepeatText('')
    setRepeatHint(null)
    setError(null)
    reactionStartRef.current = Date.now()
    void playTwice(false)
    return () => stop()
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [itemId, drillIdx, drill.target])

  const handleHelp = () => {
    setUsedHelp(true)
    void playTwice(true)
  }

  const submitAttempt = async (channel: 'speak' | 'write', payload: { audio?: RecordedAudio; text?: string }) => {
    const reactionMs = Math.max(400, Date.now() - reactionStartRef.current)
    setBusy(true)
    setError(null)
    try {
      const res = await submitCallanAnswer(code, {
        itemId,
        drillIdx,
        channel,
        audio: payload.audio?.wav,
        response: payload.text,
        reactionMs,
        usedHelp,
      })
      setVerdict(res)
      if (res.needsImmediateRepeat && res.modelSentence) {
        setRepeatDone(false)
        void say(res.modelSentence, locale).catch(() => undefined)
      } else {
        setRepeatDone(true)
      }
    } catch (err) {
      setError(langsMessage(err))
    } finally {
      setBusy(false)
    }
  }

  const confirmTypedRepeat = (e: FormEvent) => {
    e.preventDefault()
    if (!verdict) return
    const candidates = [verdict.modelSentence, drill.target, ...(drill.accept ?? [])]
    if (candidates.some(c => same(repeatText, c, equivalences))) {
      setRepeatDone(true)
      setRepeatHint(null)
    } else {
      setRepeatHint('Repita exatamente a frase natural destacada acima para destravar a memória motora.')
      void say(verdict.modelSentence, locale).catch(() => undefined)
    }
  }

  const confirmAudioRepeat = async (audio: RecordedAudio) => {
    if (!verdict) return
    setBusy(true)
    try {
      const check = await submitCallanAnswer(code, {
        itemId,
        drillIdx,
        channel: 'speak',
        audio: audio.wav,
        reactionMs: 2000,
        usedHelp: true,
      })
      if (same(check.transcript, verdict.modelSentence, equivalences) || (drill.accept ?? []).some(a => same(check.transcript, a, equivalences))) {
        setRepeatDone(true)
        setRepeatHint(null)
      } else {
        setRepeatHint(`Ouvimos "${check.transcript || '...'}". Ouça mais uma vez e repita a frase completa.`)
        void say(verdict.modelSentence, locale).catch(() => undefined)
      }
    } catch {
      // Allow advance if local offline audio capture succeeded so learner is never deadlocked
      setRepeatDone(true)
    } finally {
      setBusy(false)
    }
  }

  const kicker = item ? taxonomyKicker(item.axis, item.subcategory) : undefined

  return (
    <section className="lg-fluency-card lg-callan-m2" aria-label="Callan Marcha 2: reflexo pelo ouvido">
      <div className="lg-cm2-top">
        <div className="lg-cm2-badges">
          <span className="lg-pillar-chip callan">Callan · Marcha 2</span>
          {drill.directionPt && <span className="lg-direction-pill">{drill.directionPt}</span>}
          {kicker && <span className="faint">{kicker}</span>}
        </div>
        <span className="lg-reflex-hint" title="Responda direto no idioma sem traduzir mentalmente">
          <Icon name="clock" /> Reflexo direto
        </span>
      </div>

      {/* Ear-Only Audio Stage */}
      <div className="lg-ear-stage">
        <button
          type="button"
          className={`lg-ear-play-hero ${speakingPrompt ? 'is-playing' : ''}`}
          onClick={() => void playTwice(false)}
          aria-label="Ouvir pergunta 2 vezes"
        >
          <Icon name="play" />
          <div>
            <b>{speakingPrompt ? 'Ouvindo o Tutor (2×)…' : 'Ouvir pergunta 2×'}</b>
            <span>{drill.promptPt || 'Responda em frase completa com contração natural'}</span>
          </div>
        </button>

        {!usedHelp ? (
          <button type="button" className="btn quiet lg-help-btn" onClick={handleHelp} disabled={busy || Boolean(verdict)}>
            <Icon name="bulb" /> Socorro (ouvir devagar / ver texto)
          </button>
        ) : (
          <div className="lg-help-box" role="note">
            <p lang={language}>
              Pergunta: <b>{spokenPrompt}</b>
            </p>
            {(drill.starterCue || drill.cue) && (
              <p>
                Puxão inicial: <b lang={language}>{drill.starterCue || drill.cue}</b>
              </p>
            )}
            <span className="faint">Apoio registrado: esta estrutura voltará em prioridade crítica após 4 h em frase nova.</span>
          </div>
        )}
      </div>

      {error && (
        <p className="lg-error" role="alert">
          {error}
        </p>
      )}

      {!verdict ? (
        <SmartMicControl
          warmMic={warmMic}
          onWarmMicReady={onWarmMicReady}
          handsFree={Boolean(preferences.handsFree)}
          onHandsFreeChange={onHandsFreeChange}
          autoTriggerKey={autoTrigger > 0 ? autoTrigger : undefined}
          busy={busy}
          placeholder="Digite a frase completa..."
          submitLabel="Enviar"
          onAudioSubmit={audio => void submitAttempt('speak', { audio })}
          onTextSubmit={text => void submitAttempt('write', { text })}
        />
      ) : (
        <div className={`lg-fluency-verdict ${verdict.pass ? (verdict.rating === 'hard' ? 'warn' : 'ok') : 'bad'}`} role="status">
          <div className="lg-fv-top">
            <Icon name={verdict.pass ? 'check' : 'x'} />
            <b>
              {verdict.pass
                ? verdict.rating === 'hard'
                  ? `Certo, mas levou ${(verdict.reactionMs / 1000).toFixed(1)} s (consolidação em ~24 h)`
                  : `Reflexo automático em ${(verdict.reactionMs / 1000).toFixed(1)} s!`
                : 'Correção Callan imediata'}
            </b>
          </div>

          {verdict.transcript && (
            <p className="lg-fv-heard">
              Sua resposta: <span lang={language}>“{verdict.transcript}”</span>
            </p>
          )}

          <div className="lg-fv-model-row">
            <p className="lg-fv-model" lang={language}>
              {verdict.modelSentence}
            </p>
            <button
              type="button"
              className="ibtn"
              onClick={() => void say(verdict.modelSentence, locale)}
              aria-label="Ouvir frase natural"
            >
              <Icon name="play" />
            </button>
          </div>

          <p className="lg-fv-tip">{verdict.feedbackPt}</p>

          {verdict.needsImmediateRepeat && !repeatDone ? (
            <div className="lg-callan-repeat-gate">
              <b>Repita a frase natural 1 vez agora para fixar a forma certa:</b>
              {verdict.channel === 'speak' && warmMic ? (
                <SmartMicControl
                  warmMic={warmMic}
                  onWarmMicReady={onWarmMicReady}
                  busy={busy}
                  placeholder="Repita a frase natural..."
                  submitLabel="Confirmar repetição"
                  onAudioSubmit={audio => void confirmAudioRepeat(audio)}
                  onTextSubmit={txt => {
                    if (same(txt, verdict.modelSentence, equivalences)) {
                      setRepeatDone(true)
                      setRepeatHint(null)
                    } else {
                      setRepeatHint('Repita exatamente a frase natural destacada acima.')
                    }
                  }}
                />
              ) : (
                <form className="lg-repeat-form" onSubmit={confirmTypedRepeat}>
                  <label htmlFor={repeatInputId} className="sr-only">
                    Repita a frase natural
                  </label>
                  <input
                    id={repeatInputId}
                    type="text"
                    className="input"
                    value={repeatText}
                    autoComplete="off"
                    placeholder="Repita a frase natural..."
                    onChange={e => setRepeatText(e.target.value)}
                  />
                  <button type="submit" className="btn primary" disabled={!repeatText.trim()}>
                    Confirmar repetição
                  </button>
                </form>
              )}
              {repeatHint && <p className="lg-mic-alert">{repeatHint}</p>}
            </div>
          ) : (
            <div className="lg-fv-actions">
              <button type="button" className="btn primary lg-go" onClick={() => onComplete(verdict)} autoFocus>
                Continuar
              </button>
            </div>
          )}
        </div>
      )}
    </section>
  )
}
