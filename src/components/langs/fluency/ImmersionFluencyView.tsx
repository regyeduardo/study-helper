import { useState } from 'react'

import { SmartMicControl } from '@/components/langs/SmartMicControl'
import { Icon } from '@/components/ui/Icon'
import {
  assessImmersionRound,
  type ImmersionAssessResponse,
  type ImmersionStory,
  langsMessage,
  type TutorPreferences,
} from '@/controllers/langs.controller'
import type { RecordedAudio, WarmMicSession } from '@/lib/langs/recorder'
import { say, sayAll, stop } from '@/lib/langs/voice'

export interface ImmersionFluencyViewProps {
  code: string
  language: string
  locale: string
  story: ImmersionStory
  preferences: TutorPreferences
  warmMic: WarmMicSession | null
  onWarmMicReady?: (session: WarmMicSession) => void
  onHandsFreeChange?: (enabled: boolean) => void
  onComplete: (finalRound: ImmersionAssessResponse) => void
}

/**
 * Engine 4 — Imersão Compreensível i+1 + Fala Contínua 45 s -> 30 s (Nation's 4/3/2 adapted, Spec 014 FR-007):
 * - Phase 1: Continuous 6-8 line dialogue/micro-story (~95% known base + ~5% acquiring target structures) with audio & optional PT translation.
 * - Phase 2: Two time-compressed continuous retelling/opinion rounds (45 s -> 30 s) measuring WPM speed and discourse continuity.
 */
export function ImmersionFluencyView({
  code,
  language,
  locale,
  story,
  preferences,
  warmMic,
  onWarmMicReady,
  onHandsFreeChange,
  onComplete,
}: ImmersionFluencyViewProps) {
  const [phase, setPhase] = useState<'read' | 'round1' | 'round2' | 'done'>('read')
  const [lastInputMode, setLastInputMode] = useState<'mic' | 'keyboard'>('mic')
  const [showPt, setShowPt] = useState(true)
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState<string | null>(null)
  const [round1Res, setRound1Res] = useState<ImmersionAssessResponse | null>(null)
  const [round2Res, setRound2Res] = useState<ImmersionAssessResponse | null>(null)

  const playFullStory = () => {
    const texts = story.lines.map(l => l.text).filter(Boolean)
    void sayAll(texts, locale).catch(() => undefined)
  }

  const submitRound = async (round: 1 | 2, payload: { audio?: RecordedAudio; text?: string }) => {
    setBusy(true)
    setError(null)
    try {
      const res = await assessImmersionRound(code, {
        immersionKey: story.immersionKey,
        round,
        previousWpm: round === 2 ? round1Res?.wpm ?? 0 : 0,
        audio: payload.audio?.wav,
        transcript: payload.text,
      })
      if (round === 1) {
        setRound1Res(res)
      } else {
        setRound2Res(res)
        setPhase('done')
      }
    } catch (err) {
      setError(langsMessage(err))
    } finally {
      setBusy(false)
    }
  }

  const r1Sec = story.round1Seconds || 45
  const r2Sec = story.round2Seconds || 30

  return (
    <section className="lg-fluency-card lg-immersion" aria-label={`Imersão e Fluência: ${story.title}`}>
      <div className="lg-cm2-top">
        <div className="lg-cm2-badges">
          <span className="lg-pillar-chip imm">Imersão i+1 · {r1Sec}s → {r2Sec}s</span>
          <span className="lg-direction-pill">Nível {story.cefr}</span>
          <span className="faint">~95% base conhecida</span>
        </div>
      </div>

      <div className="lg-imm-head">
        <h1 className="lg-q">{story.title}</h1>
        <div className="lg-imm-actions">
          <button type="button" className="btn quiet" onClick={playFullStory}>
            <Icon name="play" /> Ouvir diálogo completo
          </button>
          <button type="button" className="btn quiet" onClick={() => setShowPt(v => !v)}>
            {showPt ? 'Ocultar tradução' : 'Mostrar tradução'}
          </button>
        </div>
      </div>

      <ul className="lg-imm-lines">
        {story.lines.map((ln, idx) => (
          <li key={idx}>
            <button type="button" className="lg-imm-line-btn" onClick={() => void say(ln.text, locale)}>
              <Icon name="play" />
              <div>
                <p lang={language}>
                  {ln.speaker && <b>{ln.speaker}: </b>}
                  {ln.text}
                </p>
                {showPt && ln.translationPt && <span className="faint">{ln.translationPt}</span>}
              </div>
            </button>
          </li>
        ))}
      </ul>

      {error && (
        <p className="lg-error" role="alert">
          {error}
        </p>
      )}

      {phase === 'read' && (
        <div className="lg-fv-actions">
          <button
            type="button"
            className="btn primary lg-go"
            onClick={() => {
              stop()
              setShowPt(false)
              setPhase('round1')
            }}
          >
            Iniciar desafio {r1Sec} s
          </button>
        </div>
      )}

      {phase === 'round1' && (
        <div className="lg-imm-challenge">
          <div className="lg-imm-round-head">
            <b>Rodada 1 ({r1Sec} s) · Organize e conte a ideia completa</b>
            <p>{story.retellPromptPt}</p>
          </div>

          {!round1Res ? (
            <SmartMicControl
              warmMic={warmMic}
              onWarmMicReady={onWarmMicReady}
              maxDurationMs={r1Sec * 1000}
              defaultMode={lastInputMode}
              handsFree={Boolean(preferences.handsFree)}
              onHandsFreeChange={onHandsFreeChange}
              busy={busy}
              multiline
              placeholder="Reconte com suas palavras..."
              submitLabel="Enviar rodada"
              onAudioSubmit={audio => {
                setLastInputMode('mic')
                void submitRound(1, { audio })
              }}
              onTextSubmit={text => {
                setLastInputMode('keyboard')
                void submitRound(1, { text })
              }}
            />
          ) : (
            <div className="lg-fluency-verdict ok" role="status">
              <div className="lg-fv-top">
                <Icon name="check" />
                <b>Rodada 1 concluída · {round1Res.wpm} palavras/min</b>
              </div>
              <p className="lg-fv-heard" lang={language}>
                “{round1Res.transcript}”
              </p>
              <p className="lg-fv-tip">{round1Res.feedbackPt}</p>
              <div className="lg-fv-actions">
                <button type="button" className="btn primary lg-go" onClick={() => setPhase('round2')}>
                  Iniciar rodada {r2Sec} s
                </button>
              </div>
            </div>
          )}
        </div>
      )}

      {phase === 'round2' && (
        <div className="lg-imm-challenge">
          <div className="lg-imm-round-head">
            <b>Rodada 2 ({r2Sec} s) · Mesma mensagem com mais fluidez e menos pausas!</b>
            <p>Rodada anterior: {round1Res?.wpm ?? 0} palavras/min. Comprima o tempo mantendo a naturalidade.</p>
          </div>
          <SmartMicControl
            warmMic={warmMic}
            onWarmMicReady={onWarmMicReady}
            maxDurationMs={r2Sec * 1000}
            defaultMode={lastInputMode}
            handsFree={Boolean(preferences.handsFree)}
            onHandsFreeChange={onHandsFreeChange}
            busy={busy}
            multiline
            placeholder="Reconte com suas palavras..."
            submitLabel="Enviar rodada"
            onAudioSubmit={audio => {
              setLastInputMode('mic')
              void submitRound(2, { audio })
            }}
            onTextSubmit={text => {
              setLastInputMode('keyboard')
              void submitRound(2, { text })
            }}
          />
        </div>
      )}

      {phase === 'done' && round2Res && (
        <div className="lg-fluency-verdict ok" role="status">
          <div className="lg-fv-top">
            <Icon name="star" />
            <b>
              Fluência em compressão: {round2Res.wpm} palavras/min{' '}
              {round2Res.wpmDelta !== 0 && (
                <span className="lg-wpm-delta">{round2Res.wpmDelta > 0 ? `+${round2Res.wpmDelta}` : round2Res.wpmDelta} WPM</span>
              )}
            </b>
          </div>
          <p className="lg-fv-tip">{round2Res.feedbackPt}</p>
          {round2Res.naturalModel && (
            <div className="lg-fv-model-row">
              <p className="lg-fv-model" lang={language}>
                {round2Res.naturalModel}
              </p>
              <button type="button" className="ibtn" onClick={() => void say(round2Res.naturalModel!, locale)} aria-label="Ouvir modelo fluido">
                <Icon name="play" />
              </button>
            </div>
          )}
          <div className="lg-fv-actions">
            <button type="button" className="btn primary lg-go" onClick={() => onComplete(round2Res)} autoFocus>
              Concluir sessão
            </button>
          </div>
        </div>
      )}
    </section>
  )
}
