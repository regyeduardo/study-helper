import { useEffect, useRef, useState } from 'react'

import { SmartMicControl } from '@/components/langs/SmartMicControl'
import { Icon } from '@/components/ui/Icon'
import { ApiError } from '@/controllers/api.controller'
import {
  assessSpeech,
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

export interface MicroLessonViewProps {
  code: string
  language: string
  locale: string
  itemId?: string
  item: Item
  equivalences: string[][]
  preferences: TutorPreferences
  warmMic: WarmMicSession | null
  onWarmMicReady?: (session: WarmMicSession) => void
  onHandsFreeChange?: (enabled: boolean) => void
  onComplete: (completedDrills: number) => void
}

function splitExample(raw: string): { target: string; pt: string } {
  const idx = raw.indexOf(' = ')
  if (idx > 0) {
    return { target: raw.slice(0, idx).trim(), pt: raw.slice(idx + 3).trim() }
  }
  return { target: raw.trim(), pt: '' }
}

function cleanGear1Intent(drill: FoundationDrill): string {
  const raw = (drill.promptPt || '').trim()
  if (drill.promptTarget && (!raw || /ouça\s*2[x×]\s*e\s*(repita|experimente)/i.test(raw))) {
    return 'Responda com uma frase completa:'
  }
  return raw || 'Responda com uma frase completa:'
}

/**
 * Engine 1a — Concrete Micro-Aula + Guided Callan Marcha 1 (Spec 014 FR-002 / FR-003, Option B Zero-Scroll Layout):
 * - Unified header + 1-line practical rule (zero duplicate prose).
 * - Verb paradigm strip strictly locked to lexical verbs (`item.axis === 'verbo'`).
 * - 3-column horizontal `+ / − / ?` matrix (or spoken examples fallback) + 2-column `Contraste | Atenção` strip.
 * - Integrated bottom Callan practice dock with auto-played 2× spoken TTS prompt and semantic proficiency grading.
 */
export function MicroLessonView({
  code,
  language,
  locale,
  itemId,
  item,
  equivalences,
  preferences,
  warmMic,
  onWarmMicReady,
  onHandsFreeChange,
  onComplete,
}: MicroLessonViewProps) {
  const gear1Entries: { drill: FoundationDrill; rawIdx: number }[] = (() => {
    const all = item.foundationDrills ?? []
    const explicit = all
      .map((drill, rawIdx) => ({ drill, rawIdx }))
      .filter(entry => !entry.drill.gear || entry.drill.gear === 1)
    if (explicit.length > 0) return explicit.slice(0, 2)
    if (all.length > 0) return [{ drill: all[0], rawIdx: 0 }]
    const firstEx = item.ex?.[0] ? splitExample(item.ex[0]).target : item.say || item.label
    return [
      {
        rawIdx: 0,
        drill: {
          gear: 1,
          kind: 'repeat',
          promptPt: 'Responda com uma frase completa:',
          starterCue: firstEx.split(/\s+/).slice(0, 2).join(' ') + '...',
          target: firstEx,
        },
      },
    ]
  })()

  const [drillIdx, setDrillIdx] = useState(0)
  const [busy, setBusy] = useState(false)
  const [feedback, setFeedback] = useState<{ ok: boolean; heard: string; model: string; tip?: string } | null>(null)
  const [autoTrigger, setAutoTrigger] = useState(0)
  const reactionStartRef = useRef<number>(Date.now())

  const currentEntry = gear1Entries[drillIdx] ?? gear1Entries[0]
  const currentDrill = currentEntry?.drill
  const mold = item.mold
  const kicker = taxonomyKicker(item.axis, item.subcategory)

  const showVerbParadigm =
    item.axis === 'verbo' &&
    Boolean(
      mold?.paradigm &&
        (mold.paradigm.base ||
          mold.paradigm.thirdPerson ||
          mold.paradigm.past ||
          mold.paradigm.participle ||
          mold.paradigm.ing),
    )

  const hasMatrix = Boolean(mold?.matrix && (mold.matrix.affirmative || mold.matrix.negative || mold.matrix.question))
  const fallbackExamples = !hasMatrix ? (item.ex ?? []).slice(0, 3).map(splitExample) : []
  const hasContrast = Boolean(mold?.decisionMap && (mold.decisionMap.useWhen || (mold.decisionMap.contrastWith?.length ?? 0) > 0))
  const hasTrap = Boolean(mold?.trapPtBr)
  const singleRule = mold?.ruleShort || item.expl || ''

  const playGear1Prompt = async () => {
    if (!currentDrill) return
    const spoken = currentDrill.promptTarget || currentDrill.target
    if (!spoken) return
    try {
      await sayAll([spoken], locale, { fast: preferences.foundationPace === 'fast_2x', repeatTwice: true })
    } catch {
      /* ignore browser autoplay rejection */
    } finally {
      reactionStartRef.current = Date.now()
      setAutoTrigger(n => n + 1)
    }
  }

  useEffect(() => {
    setDrillIdx(0)
    setFeedback(null)
  }, [item.label])

  useEffect(() => {
    if (!currentDrill) return
    reactionStartRef.current = Date.now()
    void playGear1Prompt()
    return () => stop()
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [item.label, drillIdx, currentDrill?.promptTarget, currentDrill?.target, locale])

  const verifyTry = async (given: string) => {
    if (!currentDrill) return
    const candidates = [currentDrill.target, ...(currentDrill.accept ?? [])].filter(Boolean)
    if (candidates.some(c => same(given, c, equivalences))) {
      setFeedback({
        ok: true,
        heard: given,
        model: given,
        tip: 'Frase natural.',
      })
      return
    }

    if (itemId && code) {
      setBusy(true)
      try {
        const res = await submitCallanAnswer(code, {
          itemId,
          drillIdx: currentEntry.rawIdx,
          gear: 1,
          channel: 'write',
          response: given,
          reactionMs: Math.max(400, Date.now() - reactionStartRef.current),
          usedHelp: false,
        })
        const model = res.modelSentence || currentDrill.target
        setFeedback({
          ok: res.pass,
          heard: res.transcript || given,
          model,
          tip: res.feedbackPt,
        })
        if (!res.pass && model) {
          void say(model, locale).catch(() => undefined)
        }
        return
      } catch {
        /* fallback to local comparison when offline or in isolated test mocks */
      } finally {
        setBusy(false)
      }
    }

    setFeedback({
      ok: false,
      heard: given,
      model: currentDrill.target,
      tip: 'Compare com a estrutura natural.',
    })
    void say(currentDrill.target, locale).catch(() => undefined)
  }

  const handleAudioTry = async (audio: RecordedAudio) => {
    if (!currentDrill) return
    setBusy(true)
    try {
      if (itemId && code) {
        try {
          const res = await submitCallanAnswer(code, {
            itemId,
            drillIdx: currentEntry.rawIdx,
            gear: 1,
            channel: 'speak',
            audio: audio.wav,
            reactionMs: Math.max(400, Date.now() - reactionStartRef.current),
            usedHelp: false,
          })
          const heard = res.transcript?.trim() || ''
          if (!heard) {
            setFeedback({
              ok: false,
              heard: '',
              model: currentDrill.target,
              tip: 'Não detectamos fala clara. Fale perto do microfone.',
            })
            return
          }
          const model = res.modelSentence || currentDrill.target
          setFeedback({
            ok: res.pass,
            heard,
            model,
            tip: res.feedbackPt,
          })
          if (!res.pass && model) {
            void say(model, locale).catch(() => undefined)
          }
          return
        } catch (err) {
          if (err instanceof ApiError && err.code === 'audio_invalid') {
            setFeedback({
              ok: false,
              heard: '',
              model: currentDrill.target,
              tip: langsMessage(err),
            })
            return
          }
          /* fallback to direct speech assessment if /callan/answer is unmocked */
        }
      }

      const res = await assessSpeech({
        audio: audio.wav,
        expected: currentDrill.target,
        lang: language,
        accept: currentDrill.accept,
      })
      const heard = res.transcript?.trim() || ''
      if (!heard) {
        setFeedback({
          ok: false,
          heard: '',
          model: currentDrill.target,
          tip: 'Não detectamos fala clara. Fale perto do microfone.',
        })
        return
      }
      setFeedback({
        ok: Boolean(res.pass),
        heard,
        model: res.pass ? heard : currentDrill.target,
        tip: res.pass ? 'Frase natural.' : res.issues?.[0]?.tip || 'Compare com a pronúncia modelo.',
      })
    } catch (err) {
      setFeedback({
        ok: false,
        heard: '',
        model: currentDrill.target,
        tip: langsMessage(err),
      })
    } finally {
      setBusy(false)
    }
  }

  return (
    <section className="lg-fluency-card lg-micro-lesson lg-ml-optb" aria-label={`Micro-Aula: ${item.label}`}>
      {/* 1. Unified Header + 1-Line Practical Rule */}
      <header className="lg-ml-optb-head">
        <div className="lg-ml-optb-top">
          <div className="lg-ml-optb-badges">
            {kicker && <span className="lg-taxonomy-badge">{kicker}</span>}
            {mold?.registerLevel && <span className="lg-register-badge">{mold.registerLevel}</span>}
          </div>
          <button
            type="button"
            className="btn quiet lg-ml-listen-btn"
            onClick={() => void say(item.say || item.label, locale)}
            aria-label={`Ouvir ${item.label}`}
          >
            <Icon name="play" /> Ouvir
          </button>
        </div>

        <div className="lg-ml-title-row">
          <h1 className="lg-q" lang={language}>
            {item.label}
          </h1>
          {item.meaning && <span className="lg-ml-meaning">{item.meaning}</span>}
        </div>

        {(singleRule || mold?.regency) && (
          <p className="lg-ml-rule-line">
            {singleRule && <span>{singleRule}</span>}
            {mold?.regency && <code lang={language}>{mold.regency}</code>}
          </p>
        )}
      </header>

      {/* 2a. Verb Paradigm Strip — STRICTLY for lexical verbs (item.axis === 'verbo') */}
      {showVerbParadigm && mold?.paradigm && (
        <div className="lg-ml-paradigm-bar" aria-label="Formas do verbo">
          <span className="lg-ml-label">Formas do verbo</span>
          <div className="lg-ml-paradigm" lang={language}>
            {mold.paradigm.base && (
              <div>
                <span>Base</span>
                <b>{mold.paradigm.base}</b>
              </div>
            )}
            {mold.paradigm.thirdPerson && (
              <div>
                <span>3ª pessoa</span>
                <b>{mold.paradigm.thirdPerson}</b>
              </div>
            )}
            {mold.paradigm.past && (
              <div>
                <span>Passado</span>
                <b>{mold.paradigm.past}</b>
              </div>
            )}
            {mold.paradigm.participle && (
              <div>
                <span>Particípio</span>
                <b>{mold.paradigm.participle}</b>
              </div>
            )}
            {mold.paradigm.ing && (
              <div>
                <span>-ing</span>
                <b>{mold.paradigm.ing}</b>
              </div>
            )}
          </div>
        </div>
      )}

      {/* 2b. 3-Column Horizontal Matrix (+ / − / ?) or Spoken Examples Grid */}
      {(hasMatrix || fallbackExamples.length > 0) && (
        <div className="lg-ml-optb-matrix" aria-label={hasMatrix ? 'Como montar a frase' : 'Exemplos em uso'}>
          {hasMatrix && mold?.matrix ? (
            <>
              {mold.matrix.affirmative && (
                <button type="button" className="lg-ml-matrix-card" onClick={() => void say(mold.matrix!.affirmative!, locale)}>
                  <div className="lg-ml-matrix-head">
                    <span className="tag ok">+ Afirmativa</span>
                    <Icon name="play" />
                  </div>
                  <b lang={language}>{mold.matrix.affirmative}</b>
                </button>
              )}
              {mold.matrix.negative && (
                <button type="button" className="lg-ml-matrix-card" onClick={() => void say(mold.matrix!.negative!, locale)}>
                  <div className="lg-ml-matrix-head">
                    <span className="tag bad">− Negativa</span>
                    <Icon name="play" />
                  </div>
                  <b lang={language}>{mold.matrix.negative}</b>
                </button>
              )}
              {mold.matrix.question && (
                <button type="button" className="lg-ml-matrix-card" onClick={() => void say(mold.matrix!.question!, locale)}>
                  <div className="lg-ml-matrix-head">
                    <span className="tag ask">? Pergunta</span>
                    <Icon name="play" />
                  </div>
                  <b lang={language}>{mold.matrix.question}</b>
                </button>
              )}
            </>
          ) : (
            fallbackExamples.map((ex, idx) => (
              <button key={idx} type="button" className="lg-ml-matrix-card" onClick={() => void say(ex.target, locale)}>
                <div className="lg-ml-matrix-head">
                  <span className="lg-ml-label">Exemplo {idx + 1}</span>
                  <Icon name="play" />
                </div>
                <b lang={language}>{ex.target}</b>
                {ex.pt && <span className="lg-ml-ex-sub">{ex.pt}</span>}
              </button>
            ))
          )}
        </div>
      )}

      {/* 3. 2-Column Compact Notes: Contraste | Atenção */}
      {(hasContrast || hasTrap) && (
        <div className={`lg-ml-optb-notes ${hasContrast && hasTrap ? 'cols-2' : 'cols-1'}`}>
          {hasContrast && mold?.decisionMap && (
            <div className="lg-ml-note-card">
              <span className="lg-ml-label">Contraste</span>
              {mold.decisionMap.useWhen && <p className="lg-ml-note-line">{mold.decisionMap.useWhen}</p>}
              {mold.decisionMap.contrastWith?.slice(0, 2).map((c, idx) => (
                <p key={idx} className="lg-ml-note-line">
                  <b>vs. {c.other}:</b> {c.difference}
                </p>
              ))}
            </div>
          )}
          {hasTrap && mold?.trapPtBr && (
            <div className="lg-ml-note-card trap" role="note">
              <span className="lg-ml-label">
                <Icon name="bulb" /> Atenção
              </span>
              <p className="lg-ml-note-line">{mold.trapPtBr}</p>
            </div>
          )}
        </div>
      )}

      {/* 4. Integrated Bottom Practice Dock (Callan Marcha 1) */}
      {currentDrill && (
        <div className="lg-ml-optb-dock">
          <div className="lg-ml-dock-head">
            <div className="lg-ml-dock-meta">
              <span className="lg-pillar-chip callan">
                Prática · {drillIdx + 1}/{gear1Entries.length}
              </span>
              {currentDrill.directionPt && <span className="lg-direction-pill">{currentDrill.directionPt}</span>}
              <span className="lg-ml-dock-intent">{cleanGear1Intent(currentDrill)}</span>
            </div>
            <button type="button" className="btn quiet lg-ml-replay" onClick={() => void playGear1Prompt()}>
              <Icon name="play" /> Ouvir 2×
            </button>
          </div>

          {(currentDrill.promptTarget || currentDrill.starterCue || currentDrill.cue) && (
            <div className="lg-ml-dock-q">
              {currentDrill.promptTarget && (
                <p className="lg-callan-g1-question" lang={language}>
                  “{currentDrill.promptTarget}”
                </p>
              )}
              {(currentDrill.starterCue || currentDrill.cue) && (
                <span className="lg-callan-starter">
                  Início: <b lang={language}>{currentDrill.starterCue || currentDrill.cue}</b>
                </span>
              )}
            </div>
          )}

          <SmartMicControl
            warmMic={warmMic}
            onWarmMicReady={onWarmMicReady}
            handsFree={Boolean(preferences.handsFree)}
            onHandsFreeChange={onHandsFreeChange}
            autoTriggerKey={autoTrigger > 0 ? autoTrigger : undefined}
            busy={busy}
            submitLabel="Testar frase"
            placeholder="Digite a frase completa..."
            onAudioSubmit={audio => void handleAudioTry(audio)}
            onTextSubmit={txt => void verifyTry(txt)}
          />

          {feedback && (
            <div className={`lg-ml-optb-verdict ${feedback.ok ? 'ok' : 'guide'}`} role="status">
              <div className="lg-ml-verdict-body">
                <div className="lg-ml-verdict-main">
                  <Icon name={feedback.ok ? 'check' : 'info'} />
                  <b>{feedback.ok ? 'Correto:' : 'Ajuste:'}</b>
                  <span className="lg-fv-model" lang={language}>
                    {feedback.model}
                  </span>
                </div>
                {feedback.tip && <span className="lg-fv-tip">{feedback.tip}</span>}
              </div>
              <div className="lg-ml-verdict-actions">
                {drillIdx + 1 < gear1Entries.length && (
                  <button
                    type="button"
                    className="btn quiet"
                    onClick={() => {
                      setDrillIdx(i => i + 1)
                      setFeedback(null)
                    }}
                  >
                    Próxima
                  </button>
                )}
                <button type="button" className="btn primary" onClick={() => onComplete(drillIdx + 1)}>
                  Concluir ensino
                </button>
              </div>
            </div>
          )}
        </div>
      )}
    </section>
  )
}
