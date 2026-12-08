import { useEffect, useState } from 'react'

import { SmartMicControl } from '@/components/langs/SmartMicControl'
import { Icon } from '@/components/ui/Icon'
import {
  type AssessContextResponse,
  type ConversationPreview,
  type ConversationSession,
  type Item,
  langsMessage,
  startConversation,
  submitConversationTurn,
  type TutorPreferences,
} from '@/controllers/langs.controller'
import { MAX_LONG_RECORD_MS, type RecordedAudio, type WarmMicSession } from '@/lib/langs/recorder'
import { say, stop } from '@/lib/langs/voice'

export interface LiveConversationViewProps {
  code: string
  language: string
  locale: string
  preview: ConversationPreview
  items: Record<string, Item>
  unexpected?: boolean
  preferences: TutorPreferences
  warmMic: WarmMicSession | null
  onWarmMicReady?: (session: WarmMicSession) => void
  onHandsFreeChange?: (enabled: boolean) => void
  onComplete: (summary: AssessContextResponse) => void
}

function estimatedFinishClock(secondsFromNow: number): string {
  return new Date(Date.now() + secondsFromNow * 1000).toLocaleTimeString('pt-BR', { hour: '2-digit', minute: '2-digit' })
}

/**
 * Engine 3 — Conversa Viva Multiturno (4 to 6 live turns, up to 60 s speech/turn, Spec 014 FR-006):
 * - Back-and-forth natural dialogue reacting to what the learner actually says without naming grammar rules.
 * - Displays learner turn immediately and transparent Constitution IV progress (> 2 s) while Tutor replies or grades.
 * - Concludes with strict per-structure verdict, avoidance detection, spaced dual-channel mastery, and FIRe credit.
 */
export function LiveConversationView({
  code,
  language,
  locale,
  preview,
  items,
  unexpected = false,
  preferences,
  warmMic,
  onWarmMicReady,
  onHandsFreeChange,
  onComplete,
}: LiveConversationViewProps) {
  const [session, setSession] = useState<ConversationSession | null>(null)
  const [loadingInit, setLoadingInit] = useState(true)
  const [sending, setSending] = useState(false)
  const [waitSec, setWaitSec] = useState(0)
  const [pendingBubble, setPendingBubble] = useState<string | null>(null)
  const [error, setError] = useState<string | null>(null)
  const [autoTrigger, setAutoTrigger] = useState(0)

  useEffect(() => {
    let alive = true
    setLoadingInit(true)
    setError(null)
    startConversation(code, {
      targetItemIds: preview.targetItemIds,
      channel: preview.recommendedChannel,
    })
      .then(conv => {
        if (!alive) return
        setSession(conv)
        const opening = conv.turns[conv.turns.length - 1]?.text
        if (opening) {
          void say(opening, locale)
            .then(() => {
              if (alive) setAutoTrigger(n => n + 1)
            })
            .catch(() => undefined)
        }
      })
      .catch(err => {
        if (alive) setError(langsMessage(err))
      })
      .finally(() => {
        if (alive) setLoadingInit(false)
      })
    return () => {
      alive = false
      stop()
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [code])

  // Constitution Principle IV: transparent live elapsed counter whenever wait exceeds 2 s
  useEffect(() => {
    if (!loadingInit && !sending) {
      setWaitSec(0)
      return
    }
    const id = setInterval(() => setWaitSec(s => s + 1), 1000)
    return () => clearInterval(id)
  }, [loadingInit, sending])

  const sendTurn = async (channel: 'speak' | 'write', payload: { audio?: RecordedAudio; text?: string }, forceFinish = false) => {
    if (!session || sending) return
    setSending(true)
    setError(null)
    setPendingBubble(channel === 'write' ? payload.text ?? null : 'Transcrevendo sua fala (até 60 s)…')
    const nextTurnNum = session.turnCount + 1
    const shouldFinish = forceFinish || nextTurnNum >= session.maxTurns
    try {
      const updated = await submitConversationTurn(code, session.id, {
        channel,
        audio: payload.audio?.wav,
        text: payload.text,
        finish: shouldFinish,
      })
      setPendingBubble(null)
      setSession(updated)
      const lastTutor = [...updated.turns].reverse().find(t => t.role === 'tutor')
      if (lastTutor?.text) {
        void say(lastTutor.text, locale)
          .then(() => {
            if (updated.status === 'active') setAutoTrigger(n => n + 1)
          })
          .catch(() => undefined)
      }
    } catch (err) {
      setPendingBubble(null)
      setError(langsMessage(err))
    } finally {
      setSending(false)
    }
  }

  if (loadingInit) {
    return (
      <section className="lg-fluency-card lg-live-conv" aria-busy="true">
        <span className="lg-pillar-chip conv">Conversa Viva</span>
        <p className="lg-wait-box" role="status">
          <b>Preparando cenário de conversa com o Tutor…</b>
          <span>
            Etapa 1 de 1 · {waitSec > 0 ? `em andamento há ${waitSec} s · ` : ''}termina por volta de {estimatedFinishClock(6)}
          </span>
        </p>
      </section>
    )
  }

  if (!session) {
    return (
      <section className="lg-fluency-card lg-live-conv">
        <p className="lg-error" role="alert">
          {error ?? 'Não foi possível iniciar a conversa agora.'}
        </p>
      </section>
    )
  }

  const summary = session.summary

  return (
    <section className="lg-fluency-card lg-live-conv" aria-label="Conversa Viva Multiturno">
      <div className="lg-cm2-top">
        <div className="lg-cm2-badges">
          <span className="lg-pillar-chip conv">{unexpected ? 'Conversa Surpresa do Tutor' : 'Conversa Viva'}</span>
          <span className="lg-direction-pill">Nível {session.cefr}</span>
          <span className="faint">
            Turno {Math.min(session.turnCount + 1, session.maxTurns)} de {session.maxTurns} · até 60 s por fala
          </span>
        </div>
      </div>

      <p className="lg-conv-scenario">{session.scenarioPt}</p>

      {/* Multi-Turn Chat Thread */}
      <div className="lg-conv-thread" role="log" aria-label="Diálogo com o Tutor">
        {session.turns.map((turn, idx) => (
          <div key={idx} className={`lg-conv-bubble role-${turn.role}`}>
            <div className="lg-conv-bubble-head">
              <b>{turn.role === 'tutor' ? 'Tutor' : 'Você'}</b>
              {turn.role === 'tutor' && (
                <button
                  type="button"
                  className="ibtn"
                  onClick={() => void say(turn.audioText || turn.text, locale)}
                  aria-label="Ouvir fala do Tutor"
                >
                  <Icon name="play" />
                </button>
              )}
              {turn.role === 'learner' && turn.wpm ? <span className="faint">{turn.wpm} WPM</span> : null}
            </div>
            <p lang={language}>{turn.text}</p>
          </div>
        ))}
        {pendingBubble && (
          <div className="lg-conv-bubble role-learner is-pending">
            <div className="lg-conv-bubble-head">
              <b>Você</b>
            </div>
            <p>{pendingBubble}</p>
          </div>
        )}
      </div>

      {sending && waitSec >= 2 && (
        <div className="lg-wait-box" role="status">
          <b>
            {session.turnCount + 1 >= session.maxTurns
              ? 'Avaliando rigorosamente suas estruturas na conversa…'
              : 'O Tutor está ouvindo e formulando a resposta…'}
          </b>
          <span>
            Andando há {waitSec} s · conclui por volta de {estimatedFinishClock(8)} · conexão ativa
          </span>
        </div>
      )}

      {error && (
        <p className="lg-error" role="alert">
          {error}
        </p>
      )}

      {session.status === 'active' ? (
        <div className="lg-conv-composer">
          <SmartMicControl
            warmMic={warmMic}
            onWarmMicReady={onWarmMicReady}
            maxDurationMs={MAX_LONG_RECORD_MS}
            defaultMode={session.recommendedChannel === 'write' ? 'keyboard' : 'mic'}
            handsFree={Boolean(preferences.handsFree)}
            onHandsFreeChange={onHandsFreeChange}
            autoTriggerKey={autoTrigger > 0 ? autoTrigger : undefined}
            busy={sending}
            multiline
            placeholder="Responda naturalmente..."
            submitLabel="Enviar turno"
            onAudioSubmit={audio => void sendTurn('speak', { audio })}
            onTextSubmit={text => void sendTurn('write', { text })}
          />
        </div>
      ) : summary ? (
        <div className={`lg-fluency-verdict ${summary.pass ? 'ok' : 'warn'}`} role="status">
          <div className="lg-fv-top">
            <Icon name={summary.pass ? 'check' : 'info'} />
            <b>{summary.pass ? 'Conversa aprovada com uso natural!' : 'Resumo honesto da conversa'}</b>
          </div>

          <p className="lg-fv-tip">{summary.overallFeedbackPt}</p>

          {summary.correction && (
            <div className="lg-fv-model-row">
              <p className="lg-fv-model" lang={language}>
                {summary.correction}
              </p>
              <button type="button" className="ibtn" onClick={() => void say(summary.correction, locale)} aria-label="Ouvir forma natural">
                <Icon name="play" />
              </button>
            </div>
          )}

          {summary.itemResults.length > 0 && (
            <ul className="lg-conv-results">
              {summary.itemResults.map(ir => {
                const label = items[ir.itemId]?.label ?? ir.itemId
                return (
                  <li key={ir.itemId} className={ir.passed ? 'ok' : 'bad'}>
                    <div className="lg-cr-head">
                      <b lang={language}>{label}</b>
                      <span className="lg-cr-channels">
                        Escrita {ir.writtenProven ? '✓' : 'pendente'} · Fala {ir.spokenProven ? '✓' : 'pendente'}
                      </span>
                    </div>
                    <p>
                      {ir.avoided ? 'Esquiva detectada: ' : ''}
                      {ir.feedbackPt}
                    </p>
                  </li>
                )
              })}
            </ul>
          )}

          {summary.fireCredited.length > 0 && (
            <p className="lg-fire-note">
              <Icon name="star" /> Crédito implícito FIRe propagado para pré-requisitos: <b>{summary.fireCredited.join(', ')}</b>
            </p>
          )}

          <div className="lg-fv-actions">
            <button type="button" className="btn primary lg-go" onClick={() => onComplete(summary)} autoFocus>
              Continuar
            </button>
          </div>
        </div>
      ) : null}
    </section>
  )
}
