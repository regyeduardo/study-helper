import { useEffect, useRef, useState } from 'react'

import { LearnCard } from '@/components/langs/cards/LearnCard'
import { Player } from '@/components/langs/cards/ListenCard'
import { Icon } from '@/components/ui/Icon'
import {
  assessContext,
  type AssessContextResponse,
  type Item,
  langsMessage,
  type RealContextChallenge,
  type StructureState,
} from '@/controllers/langs.controller'
import { langPlace } from '@/lib/langs/browser'
import { MAX_RECORD_MS, micErrorMessage, type MicRecorderHandle, type RecordedAudio, startMicRecorder } from '@/lib/langs/recorder'
import { stop } from '@/lib/langs/voice'

interface Props {
  code: string
  challenge: RealContextChallenge
  items: Record<string, Item>
  facets: { id: string; area: string; name: string }[]
  locale: string
  language: string
  unexpected?: boolean
  structureStates?: Record<string, StructureState>
  onComplete: (result: AssessContextResponse) => void
}

function channelProgressLabel(written: boolean, spoken: boolean, status: string): string {
  if (status === 'mastered' || (written && spoken)) return 'Dominado 100% (Escrita ✓ · Fala ✓)'
  if (written && !spoken) return 'Parcial (Escrita ✓ · Fala pendente)'
  if (!written && spoken) return 'Parcial (Fala ✓ · Escrita pendente)'
  if (status === 'regressed') return 'Precisa reforço'
  return 'Em aquisição'
}

/**
 * Real Context Challenge (Spec 013 / US2 / FR-007 & FR-008):
 * The SOLE criterion for genuine mastery ("Dominado"):
 * - Everyday spontaneous scenario outside the text/song (zero grammar spoiler before submission).
 * - User responds via Write OR Speak (never blocked without mic; dual-channel mastery tracked honestly).
 * - Strict AI + speech evaluation with avoidance detection, natural correction + audio, FIRe credit,
 *   Roadmap progression/regression notice, and inline LearnCard remediation (> 30 min floor).
 */
export function RealContextCard({
  code,
  challenge,
  items,
  facets,
  locale,
  language,
  unexpected = false,
  onComplete,
}: Props) {
  const canSpeak = langPlace() === 'app'
  const [channel, setChannel] = useState<'write' | 'speak'>(() =>
    challenge.recommendedChannel === 'speak' && canSpeak ? 'speak' : 'write',
  )
  const [writtenText, setWrittenText] = useState('')
  const [submitting, setSubmitting] = useState(false)
  const [waitSec, setWaitSec] = useState(0)
  const [error, setError] = useState<string | null>(null)
  const [assessment, setAssessment] = useState<AssessContextResponse | null>(null)

  // Recording state for Speak channel
  const [recording, setRecording] = useState(false)
  const [level, setLevel] = useState(0)
  const [elapsedMs, setElapsedMs] = useState(0)
  const [audioUrl, setAudioUrl] = useState<string | null>(null)
  const handleRef = useRef<MicRecorderHandle | null>(null)
  const aliveRef = useRef(true)

  useEffect(() => {
    setChannel(challenge.recommendedChannel === 'speak' && canSpeak ? 'speak' : 'write')
    setWrittenText('')
    setSubmitting(false)
    setWaitSec(0)
    setError(null)
    setAssessment(null)
    if (audioUrl?.startsWith('blob:')) URL.revokeObjectURL(audioUrl)
    setAudioUrl(null)
  }, [challenge.id, challenge.challengeKey, challenge.promptText])

  useEffect(() => {
    aliveRef.current = true
    return () => {
      aliveRef.current = false
      handleRef.current?.cancel()
      stop()
    }
  }, [])

  // Constitution IV: transparent elapsed progress for waits > 2s
  useEffect(() => {
    if (!submitting) {
      setWaitSec(0)
      return
    }
    const start = Date.now()
    const timer = window.setInterval(() => {
      setWaitSec(Math.floor((Date.now() - start) / 1000))
    }, 500)
    return () => window.clearInterval(timer)
  }, [submitting])

  const submitWrite = async () => {
    if (!writtenText.trim() || submitting) return
    setSubmitting(true)
    setError(null)
    try {
      const res = await assessContext(code, {
        challengeId: challenge.id,
        challengeKey: challenge.challengeKey,
        channel: 'write',
        response: writtenText.trim(),
        unexpected,
      })
      if (aliveRef.current) setAssessment(res)
    } catch (err) {
      if (aliveRef.current) setError(langsMessage(err))
    } finally {
      if (aliveRef.current) setSubmitting(false)
    }
  }

  const submitAudio = async (audio: RecordedAudio) => {
    if (audioUrl?.startsWith('blob:')) URL.revokeObjectURL(audioUrl)
    setAudioUrl(audio.url)
    setSubmitting(true)
    setError(null)
    try {
      const res = await assessContext(code, {
        challengeId: challenge.id,
        challengeKey: challenge.challengeKey,
        channel: 'speak',
        audio: audio.wav,
        unexpected,
      })
      if (aliveRef.current) setAssessment(res)
    } catch (err) {
      if (aliveRef.current) setError(langsMessage(err))
    } finally {
      if (aliveRef.current) setSubmitting(false)
    }
  }

  const beginRecording = async () => {
    if (recording || submitting) return
    setError(null)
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
          void submitAudio(audio)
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
      setError(micErrorMessage(err))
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
      void submitAudio(audio)
    } else {
      setError('Gravação muito curta. Responda com uma frase natural completa.')
    }
  }

  const labels = Object.fromEntries(Object.entries(items).map(([id, it]) => [id, it.label]))
  const secsLeft = Math.max(0, Math.ceil((MAX_RECORD_MS - elapsedMs) / 1000))
  const progressions = (assessment?.roadmapChanges ?? []).filter(c => c.delta === 'progressed')
  const regressions = (assessment?.roadmapChanges ?? []).filter(c => c.delta === 'regressed')

  return (
    <div className="lg-card-body lg-real-context">
      <div className="lg-rc-badges">
        <span className="lg-kicker">Desafio de Situação Real</span>
        {unexpected && <span className="lg-unexpected-pill">Teste inesperado do Tutor</span>}
        {challenge.cefr && <span className="lg-cefr-pill">{challenge.cefr}</span>}
      </div>

      <section className="lg-rc-scenario" aria-label="Situação cotidiana">
        <h1 className="lg-q lg-rc-title" tabIndex={-1}>
          {challenge.situationPt}
        </h1>
        <p className="lg-sentence lg-rc-prompt" lang={language}>
          {challenge.promptText}
        </p>
        <Player texts={[challenge.promptAudio || challenge.promptText]} locale={locale} autoPlay={false} />
      </section>

      {!assessment && (
        <>
          <div className="lg-channel-bar">
            <div className="lg-channel-tabs" role="tablist" aria-label="Canal de resposta">
              <button
                type="button"
                role="tab"
                aria-selected={channel === 'write'}
                disabled={submitting}
                className={`btn quiet ${channel === 'write' ? 'on' : ''}`}
                onClick={() => setChannel('write')}
              >
                Escrever
                {challenge.recommendedChannel === 'write' && <span className="lg-rec-dot"> · sugerido</span>}
              </button>
              {canSpeak && (
                <button
                  type="button"
                  role="tab"
                  aria-selected={channel === 'speak'}
                  disabled={submitting}
                  className={`btn quiet ${channel === 'speak' ? 'on' : ''}`}
                  onClick={() => setChannel('speak')}
                >
                  <Icon name="mic" />
                  Falar
                  {challenge.recommendedChannel === 'speak' && <span className="lg-rec-dot"> · sugerido</span>}
                </button>
              )}
            </div>
            <span className="faint lg-channel-hint">
              Domínio 100% exige provar em Escrita e Fala em dias separados.
            </span>
          </div>

          {channel === 'write' ? (
            <div className="lg-rc-write">
              <textarea
                className="input lg-rc-textarea"
                rows={4}
                disabled={submitting}
                aria-label="Sua resposta no idioma estudado"
                placeholder="Responda naturalmente no idioma estudado como se estivesse nessa situação real…"
                value={writtenText}
                onChange={e => setWrittenText(e.target.value)}
                onKeyDown={e => {
                  if (e.key === 'Enter' && (e.metaKey || e.ctrlKey)) {
                    e.preventDefault()
                    void submitWrite()
                  }
                }}
              />
              <div className="lg-rc-write-foot">
                <span className="faint lg-rc-shortcut">Ctrl+Enter para enviar</span>
                <button
                  type="button"
                  className="btn primary lg-go"
                  disabled={!writtenText.trim() || submitting}
                  onClick={() => void submitWrite()}
                >
                  {submitting ? 'Avaliando…' : 'Enviar resposta'}
                </button>
              </div>
            </div>
          ) : (
            <div className="lg-rc-speak">
              <div className="lg-speak-controls">
                <button
                  type="button"
                  className={`btn primary lg-hold ${recording ? 'recording' : ''}`}
                  disabled={submitting}
                  onClick={() => (recording ? void stopRecording() : void beginRecording())}
                >
                  <Icon name="mic" />
                  {recording ? `Parar gravação (${secsLeft}s)` : 'Gravar resposta falada'}
                </button>
                <button type="button" className="btn quiet" disabled={submitting} onClick={() => setChannel('write')}>
                  Sem microfone? Responder por escrito
                </button>
              </div>
              {recording && (
                <div className="lg-vu" role="status" aria-label="Nível do microfone">
                  <span className="lg-vu-bar">
                    <i style={{ transform: `scaleX(${Math.max(0.06, level)})` }} />
                  </span>
                  <span className="lg-vu-time">{(elapsedMs / 1000).toFixed(1)}s / 10s</span>
                </div>
              )}
            </div>
          )}

          {/* Constitution IV: transparent progress when evaluation takes > 2s */}
          {submitting && (
            <div className="lg-rc-wait" role="status" aria-live="polite">
              <span className="spin" aria-hidden="true" />
              <div>
                <b>Avaliando sua resposta no contexto real{waitSec >= 2 ? ` (${waitSec}s)` : '…'}</b>
                <span>
                  {channel === 'speak'
                    ? 'Transcrevendo sua fala, checando pronúncia e conferindo o uso natural das estruturas. O app continua processando.'
                    : 'Conferindo gramática, naturalidade e uso efetivo das estruturas na situação real. O app continua processando.'}
                </span>
              </div>
            </div>
          )}

          {error && (
            <p className="lg-error" role="alert">
              {error}
            </p>
          )}
        </>
      )}

      {assessment && (
        <div className="lg-rc-result">
          <div className={`lg-feedback ${assessment.pass ? 'ok' : 'bad'}`} role="status">
            <b>
              <Icon name={assessment.pass ? 'check' : 'x'} />
              {assessment.pass ? 'Aprovado no contexto real!' : 'Precisa reforço nesta situação'}
            </b>
            <span>{assessment.overallFeedbackPt}</span>
          </div>

          {assessment.transcript && (
            <div className="lg-rc-box">
              <span className="lg-rc-box-label">{assessment.channel === 'speak' ? 'O que você falou' : 'Sua resposta'}</span>
              <p lang={language}>{assessment.transcript}</p>
            </div>
          )}

          {assessment.correction && (
            <div className="lg-rc-box lg-rc-correction">
              <span className="lg-rc-box-label">Como um nativo diria naturalmente</span>
              <p lang={language}>{assessment.correction}</p>
              <Player texts={[assessment.correction]} locale={locale} autoPlay={false} />
            </div>
          )}

          {assessment.itemResults.length > 0 && (
            <section className="lg-rc-items" aria-label="Avaliação por estrutura">
              <h4>Estruturas avaliadas</h4>
              <ul>
                {assessment.itemResults.map(res => {
                  const item = items[res.itemId]
                  return (
                    <li key={res.itemId} className={`lg-rc-item ${res.passed ? 'ok' : res.avoided ? 'avoided' : 'bad'}`}>
                      <div className="lg-rc-item-head">
                        <Icon name={res.passed ? 'check' : 'x'} />
                        <strong lang={language}>{item?.label ?? res.itemId}</strong>
                        <span className="lg-rc-item-badge">
                          {res.passed ? 'Passou' : res.avoided ? 'Esquiva (não usou)' : 'Ajustar'}
                        </span>
                      </div>
                      <span className="lg-rc-dual">
                        {channelProgressLabel(res.writtenProven, res.spokenProven, res.newStatus)}
                      </span>
                      {res.feedbackPt && <p className="lg-rc-item-fb">{res.feedbackPt}</p>}
                    </li>
                  )
                })}
              </ul>
            </section>
          )}

          {assessment.fireCredited.length > 0 && (
            <p className="lg-fire-pill" role="status">
              <Icon name="check" />
              Crédito implícito FIRe: {assessment.fireCredited.length}{' '}
              {assessment.fireCredited.length === 1 ? 'pré-requisito reforçado' : 'pré-requisitos reforçados'} automaticamente.
            </p>
          )}

          {(progressions.length > 0 || regressions.length > 0) && (
            <div className="lg-roadmap-delta" role="status">
              {progressions.length > 0 && (
                <span className="lg-delta-up">
                  Roadmap: +{progressions.length} {progressions.length === 1 ? 'progressão' : 'progressões'}
                </span>
              )}
              {regressions.length > 0 && (
                <span className="lg-delta-down">
                  Roadmap: {regressions.length} {regressions.length === 1 ? 'estrutura marcada para reforço' : 'estruturas marcadas para reforço'}
                </span>
              )}
            </div>
          )}

          {assessment.remediationItemIds.length > 0 && (
            <section className="lg-rc-remediation" aria-label="Reforço imediato">
              <h4>Revise agora (volta em cenário diferente após 30 min)</h4>
              {assessment.remediationItemIds.map(id => {
                const it = items[id]
                if (!it) return null
                return (
                  <details key={id} className="lg-remediation-card" open>
                    <summary lang={language}>{it.label} · {it.meaning}</summary>
                    <LearnCard item={it} labels={labels} facets={facets} locale={locale} language={language} compact headingLevel="h3" />
                  </details>
                )
              })}
            </section>
          )}

          <button type="button" className="btn primary lg-go" onClick={() => onComplete(assessment)} autoFocus>
            Continuar
          </button>
        </div>
      )}
    </div>
  )
}
