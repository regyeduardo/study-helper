import { useEffect, useMemo, useRef, useState } from 'react'

import { LearnCard } from '@/components/langs/cards/LearnCard'
import { Player } from '@/components/langs/cards/ListenCard'
import { Icon } from '@/components/ui/Icon'
import {
  assessSpeech,
  type FoundationDrill,
  type Item,
  langsMessage,
  type SpeechAssessment,
  type TutorPreferences,
} from '@/controllers/langs.controller'
import { langPlace } from '@/lib/langs/browser'
import { MAX_RECORD_MS, micErrorMessage, type MicRecorderHandle, type RecordedAudio, startMicRecorder } from '@/lib/langs/recorder'
import { sayAll, stop } from '@/lib/langs/voice'

interface Props {
  item: Item
  labels: Record<string, string>
  facets: { id: string; area: string; name: string }[]
  locale: string
  language: string
  preferences: TutorPreferences
  onComplete: (completedDrills: number) => void
  onSkipFoundation?: () => void
}

function normalizeSentence(raw: string): string {
  return raw
    .toLowerCase()
    .replace(/[.,!?;:"“”()]/g, '')
    .replace(/\s+/g, ' ')
    .trim()
}

function fallbackDrills(item: Item): FoundationDrill[] {
  if (item.foundationDrills && item.foundationDrills.length > 0) return item.foundationDrills
  const firstEx = (item.ex ?? [])[0] ?? ''
  const target = firstEx.includes(' = ') ? firstEx.split(' = ')[0].trim() : firstEx.trim() || item.say || item.label
  const ptHint = firstEx.includes(' = ') ? firstEx.split(' = ')[1].trim() : item.meaning
  return [
    {
      kind: 'repeat',
      promptPt: ptHint ? `Produza a frase completa para “${ptHint}”:` : 'Ouça e produza a frase completa:',
      promptTarget: target,
      target,
    },
  ]
}

function tokenizeSentence(target: string, provided?: string[]): string[] {
  const base = provided && provided.length >= 2 ? [...provided] : target.trim().split(/\s+/).filter(Boolean)
  // Deterministic non-identical shuffle based on word lengths & index so tokens aren't already in exact answer order
  if (base.length <= 1) return base
  const indexed = base.map((word, idx) => ({ word, key: ((idx * 7 + word.length * 3) % 13) * 100 + idx }))
  indexed.sort((a, b) => a.key - b.key)
  const out = indexed.map(x => x.word)
  if (out.join(' ') === base.join(' ') && out.length > 1) {
    ;[out[0], out[out.length - 1]] = [out[out.length - 1], out[0]]
  }
  return out
}

/**
 * Stage 0 Fundação (Callan-Hybrid, Spec 013 / FR-001):
 * 1. Short 15-second micro-explanation + class mold (LearnCard compact).
 * 2. Guided full-sentence active production drills (oral via mic or token assembly in mixed mode),
 *    supporting Callan 2× fast playback when preferred.
 * 3. Zero self-declaration ("Já sei" / "Entendi" forbidden): advancing only marks "acquiring" (> 30 min floor).
 * 4. Soft gate: user can skip Fundação anytime.
 */
export function FoundationCard({ item, labels, facets, locale, language, preferences, onComplete, onSkipFoundation }: Props) {
  const drills = useMemo(() => fallbackDrills(item), [item])
  const fast2x = preferences.foundationPace === 'fast_2x'
  const canSpeakServer = langPlace() === 'app'

  const [drillIdx, setDrillIdx] = useState(0)
  const [completedCount, setCompletedCount] = useState(0)
  const [mode, setMode] = useState<'speak' | 'assemble'>(() =>
    preferences.foundationMode === 'oral_only' && canSpeakServer ? 'speak' : 'assemble',
  )

  // Assemble mode state
  const drill = drills[Math.min(drillIdx, drills.length - 1)]
  const pool = useMemo(() => tokenizeSentence(drill.target, drill.tokens), [drill])
  const [pickedIndices, setPickedIndices] = useState<number[]>([])
  const [checkState, setCheckState] = useState<'idle' | 'ok' | 'bad'>('idle')

  // Speak mode state
  const [recording, setRecording] = useState(false)
  const [assessing, setAssessing] = useState(false)
  const [level, setLevel] = useState(0)
  const [elapsedMs, setElapsedMs] = useState(0)
  const [micError, setMicError] = useState<string | null>(null)
  const [speech, setSpeech] = useState<SpeechAssessment | null>(null)
  const handleRef = useRef<MicRecorderHandle | null>(null)
  const aliveRef = useRef(true)

  useEffect(() => {
    setDrillIdx(0)
    setCompletedCount(0)
  }, [item.label])

  useEffect(() => {
    setPickedIndices([])
    setCheckState('idle')
    setSpeech(null)
    setMicError(null)
  }, [drillIdx, item.label])

  useEffect(() => {
    aliveRef.current = true
    return () => {
      aliveRef.current = false
      handleRef.current?.cancel()
      stop()
    }
  }, [item.label])

  const builtSentence = pickedIndices.map(i => pool[i]).join(' ')

  const verifyAssemble = () => {
    const accepted = [drill.target, ...(drill.accept ?? [])].map(normalizeSentence)
    const ok = accepted.includes(normalizeSentence(builtSentence))
    setCheckState(ok ? 'ok' : 'bad')
    if (ok) {
      setCompletedCount(c => Math.max(c, drillIdx + 1))
      void sayAll([drill.target], locale, { fast: fast2x })
    } else {
      // Gentle Callan correction: play natural target sentence immediately
      void sayAll([drill.target], locale, { slow: false })
    }
  }

  const handleRecorded = async (audio: RecordedAudio) => {
    setAssessing(true)
    setMicError(null)
    try {
      const assessed = await assessSpeech({
        audio: audio.wav,
        expected: drill.target,
        lang: language,
        accept: drill.accept,
      })
      if (!aliveRef.current) return
      setSpeech(assessed)
      if (assessed.pass === true) {
        setCheckState('ok')
        setCompletedCount(c => Math.max(c, drillIdx + 1))
      } else if (assessed.pass === false) {
        setCheckState('bad')
        void sayAll([drill.target], locale, { slow: false })
      }
    } catch (err) {
      if (aliveRef.current) setMicError(langsMessage(err))
    } finally {
      if (aliveRef.current) setAssessing(false)
    }
  }

  const beginRecording = async () => {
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
          setLevel(0)
          void handleRecorded(audio)
        },
      })
      if (!aliveRef.current) {
        rec.cancel()
        return
      }
      handleRef.current = rec
      setRecording(true)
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
    setLevel(0)
    const audio = await rec.stop()
    if (audio.durationMs >= 150) {
      void handleRecorded(audio)
    } else {
      setMicError('Gravação muito curta. Fale a frase completa perto do microfone.')
    }
  }

  const isLastDrill = drillIdx >= drills.length - 1
  const secsLeft = Math.max(0, Math.ceil((MAX_RECORD_MS - elapsedMs) / 1000))

  const advance = () => {
    stop()
    if (!isLastDrill) {
      setDrillIdx(drillIdx + 1)
    } else {
      onComplete(Math.max(completedCount, checkState === 'ok' ? drillIdx + 1 : completedCount))
    }
  }

  return (
    <div className="lg-card-body lg-foundation">
      <div className="lg-foundation-top">
        <span className="lg-kicker">
          Etapa 0 · Fundação{fast2x ? ' · Ritmo rápido 2×' : ''}
        </span>
        {onSkipFoundation && (
          <button type="button" className="btn quiet lg-skip-foundation" onClick={onSkipFoundation}>
            Pular Fundação
          </button>
        )}
      </div>

      {/* Micro-explanation + Class Mold */}
      <LearnCard
        item={item}
        labels={labels}
        facets={facets}
        locale={locale}
        language={language}
        compact
        headingLevel="h1"
        fastAudio={fast2x}
        repeatTwice={fast2x}
      />

      {/* Callan-Hybrid Active Full-Sentence Production Drill */}
      <section className="lg-drill-box" aria-label="Prática guiada em frase completa">
        <div className="lg-drill-head">
          <b>
            Prática guiada ({drillIdx + 1} de {drills.length})
          </b>
          <div className="lg-channel-tabs" role="tablist" aria-label="Modo de prática guiada">
            {canSpeakServer && (
              <button
                type="button"
                role="tab"
                aria-selected={mode === 'speak'}
                className={`btn quiet ${mode === 'speak' ? 'on' : ''}`}
                onClick={() => setMode('speak')}
              >
                <Icon name="mic" />
                Falar
              </button>
            )}
            <button
              type="button"
              role="tab"
              aria-selected={mode === 'assemble'}
              className={`btn quiet ${mode === 'assemble' ? 'on' : ''}`}
              onClick={() => setMode('assemble')}
            >
              Montar frase
            </button>
          </div>
        </div>

        <p className="lg-drill-prompt">{drill.promptPt}</p>
        {drill.cue && <p className="faint lg-drill-cue">Pista: {drill.cue}</p>}

        {(drill.promptTarget || drill.kind === 'repeat') && (
          <div className="lg-drill-audio">
            <Player
              texts={[drill.promptTarget || drill.target]}
              locale={locale}
              autoPlay={false}
              fast={fast2x}
              repeatTwice={fast2x}
            />
          </div>
        )}

        {mode === 'speak' && canSpeakServer ? (
          <div className="lg-drill-speak">
            {drill.kind === 'repeat' && (
              <p className="lg-sentence" lang={language}>
                {drill.target}
              </p>
            )}
            <div className="lg-speak-controls">
              <button
                type="button"
                className={`btn primary lg-hold ${recording ? 'recording' : ''}`}
                disabled={assessing}
                onClick={() => (recording ? void stopRecording() : void beginRecording())}
              >
                <Icon name="mic" />
                {recording ? `Parar (${secsLeft}s)` : 'Falar frase completa'}
              </button>
              <button type="button" className="btn quiet" onClick={() => setMode('assemble')}>
                Sem microfone? Montar frase
              </button>
            </div>
            {recording && (
              <div className="lg-vu" role="status" aria-label="Nível do microfone">
                <span className="lg-vu-bar">
                  <i style={{ transform: `scaleX(${Math.max(0.06, level)})` }} />
                </span>
                <span className="lg-vu-time">{(elapsedMs / 1000).toFixed(1)}s</span>
              </div>
            )}
            {assessing && (
              <p className="lg-speak-status" role="status">
                <span className="spin" aria-hidden="true" />
                <span>Avaliando sua fala na prática guiada…</span>
              </p>
            )}
            {micError && (
              <p className="lg-error" role="alert">
                {micError}
              </p>
            )}
            {speech?.transcript && (
              <p className="faint">
                Ouvimos: <span lang={language}>“{speech.transcript}”</span>
              </p>
            )}
          </div>
        ) : (
          <div className="lg-drill-assemble">
            <div className={`lg-built ${checkState === 'ok' ? 'right' : checkState === 'bad' ? 'wrong' : ''}`} aria-live="polite">
              {pickedIndices.length === 0 ? (
                <span className="faint">Toque nas palavras abaixo para montar a frase completa…</span>
              ) : (
                pickedIndices.map((poolIdx, pos) => (
                  <button
                    key={`${poolIdx}-${pos}`}
                    type="button"
                    className="lg-chip on"
                    disabled={checkState === 'ok'}
                    onClick={() => {
                      setCheckState('idle')
                      setPickedIndices(pickedIndices.filter((_, i) => i !== pos))
                    }}
                  >
                    {pool[poolIdx]}
                  </button>
                ))
              )}
            </div>
            <div className="lg-chips">
              {pool.map((token, idx) => {
                const used = pickedIndices.includes(idx)
                return (
                  <button
                    key={`${token}-${idx}`}
                    type="button"
                    className="lg-chip"
                    disabled={used || checkState === 'ok'}
                    onClick={() => {
                      setCheckState('idle')
                      setPickedIndices([...pickedIndices, idx])
                    }}
                  >
                    {token}
                  </button>
                )
              })}
            </div>
            <div className="lg-drill-actions">
              {pickedIndices.length > 0 && checkState !== 'ok' && (
                <button
                  type="button"
                  className="btn quiet"
                  onClick={() => {
                    setPickedIndices([])
                    setCheckState('idle')
                  }}
                >
                  Limpar
                </button>
              )}
              {checkState !== 'ok' && (
                <button type="button" className="btn" disabled={pickedIndices.length === 0} onClick={verifyAssemble}>
                  Conferir frase
                </button>
              )}
            </div>
          </div>
        )}

        {checkState === 'ok' && (
          <div className="lg-feedback ok" role="status">
            <b>
              <Icon name="check" />
              Frase natural!
            </b>
            <span lang={language}>{drill.target}</span>
          </div>
        )}
        {checkState === 'bad' && (
          <div className="lg-feedback bad" role="status">
            <b>
              <Icon name="x" />
              Ajuste rápido: repita ouvindo o modelo
            </b>
            <span lang={language}>{drill.target}</span>
          </div>
        )}
      </section>

      <div className="lg-foundation-foot">
        <p className="faint lg-foundation-note">
          Registra aquisição inicial. O Tutor volta a cobrar em situação real após 30 min.
        </p>
        <button type="button" className="btn primary lg-go" onClick={advance}>
          {isLastDrill ? 'Próximo' : 'Próxima frase guiada'}
        </button>
      </div>
    </div>
  )
}
