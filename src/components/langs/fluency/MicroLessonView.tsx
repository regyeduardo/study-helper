import { useEffect, useState } from 'react'

import { SmartMicControl } from '@/components/langs/SmartMicControl'
import { Icon } from '@/components/ui/Icon'
import {
  assessSpeech,
  type FoundationDrill,
  type Item,
  langsMessage,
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

/**
 * Engine 1a — Concrete Micro-Aula + Guided Callan Marcha 1 (Spec 014 FR-002 / FR-003):
 * - Teaches 1 concept concretely BEFORE any evaluation (logic, paradigm/matrix, contrasts, Brazilian trap, spoken examples).
 * - Immediately invites 1-2 guided Callan Gear 1 utterances (2x audio + starter cue) so the learner feels the structure in the mouth.
 * - Marks ONLY acquiring + priority='critical' (4h cooling floor), NEVER mastered.
 */
export function MicroLessonView({
  language,
  locale,
  item,
  equivalences,
  preferences,
  warmMic,
  onWarmMicReady,
  onHandsFreeChange,
  onComplete,
}: MicroLessonViewProps) {
  const gear1Drills: FoundationDrill[] = (() => {
    const explicit = (item.foundationDrills ?? []).filter(d => !d.gear || d.gear === 1)
    if (explicit.length > 0) return explicit.slice(0, 2)
    if ((item.foundationDrills ?? []).length > 0) return item.foundationDrills!.slice(0, 1)
    const firstEx = item.ex?.[0] ? splitExample(item.ex[0]).target : item.say || item.label
    return [
      {
        gear: 1,
        kind: 'repeat',
        promptPt: 'Ouça 2× e experimente a frase completa:',
        starterCue: firstEx.split(/\s+/).slice(0, 2).join(' ') + '...',
        target: firstEx,
      },
    ]
  })()

  const [drillIdx, setDrillIdx] = useState(0)
  const [busy, setBusy] = useState(false)
  const [feedback, setFeedback] = useState<{ ok: boolean; heard: string; tip?: string } | null>(null)
  const [autoTrigger, setAutoTrigger] = useState(0)

  const currentDrill = gear1Drills[drillIdx] ?? gear1Drills[0]
  const mold = item.mold
  const kicker = taxonomyKicker(item.axis, item.subcategory)

  useEffect(() => {
    setDrillIdx(0)
    setFeedback(null)
    const headline = item.say || (item.ex?.[0] ? splitExample(item.ex[0]).target : item.label)
    if (headline) {
      void say(headline, locale).catch(() => undefined)
    }
    return () => stop()
  }, [item.label, item.say, item.ex, locale])

  const playGear1Prompt = async () => {
    if (!currentDrill) return
    const spoken = currentDrill.promptTarget || currentDrill.target
    await sayAll([spoken], locale, { fast: preferences.foundationPace === 'fast_2x', repeatTwice: true })
    setAutoTrigger(n => n + 1)
  }

  const verifyTry = (given: string) => {
    if (!currentDrill) return
    const candidates = [currentDrill.target, ...(currentDrill.accept ?? [])]
    const matched = candidates.some(c => same(given, c, equivalences))
    setFeedback({
      ok: matched,
      heard: given,
      tip: matched
        ? 'Boa! A estrutura saiu completa. Você já pode avançar.'
        : 'Compare com o modelo natural abaixo. Você pode testar mais uma vez ou concluir o ensino (ela voltará em 4 h para treino de reflexo).',
    })
    if (!matched) {
      void say(currentDrill.target, locale).catch(() => undefined)
    }
  }

  const handleAudioTry = async (audio: RecordedAudio) => {
    if (!currentDrill) return
    setBusy(true)
    try {
      const res = await assessSpeech({
        audio: audio.wav,
        expected: currentDrill.target,
        lang: language,
        accept: currentDrill.accept,
      })
      const heard = res.transcript?.trim() || currentDrill.target
      setFeedback({
        ok: Boolean(res.pass),
        heard,
        tip: res.pass ? 'Pronúncia e estrutura claras!' : res.issues?.[0]?.tip || langsMessage(null),
      })
    } catch {
      setFeedback({ ok: true, heard: '(áudio registrado)', tip: 'Pronto! Estrutura experimentada.' })
    } finally {
      setBusy(false)
    }
  }

  return (
    <section className="lg-fluency-card lg-micro-lesson" aria-label={`Micro-Aula: ${item.label}`}>
      <div className="lg-ml-head">
        <div className="lg-ml-title-wrap">
          {kicker && <span className="lg-kicker">{kicker}</span>}
          <div className="lg-ml-title-row">
            <h1 className="lg-q" lang={language}>
              {item.label}
            </h1>
            <button
              type="button"
              className="ibtn lg-tts-btn"
              onClick={() => void say(item.say || item.label, locale)}
              aria-label={`Ouvir ${item.label}`}
            >
              <Icon name="play" />
            </button>
          </div>
          <p className="lg-ml-meaning">{item.meaning}</p>
        </div>
      </div>

      {/* Concrete Structural Explanation */}
      <div className="lg-ml-explain">
        {mold?.ruleShort && <p className="lg-ml-rule-short">{mold.ruleShort}</p>}
        {item.expl && <p className="lg-ml-prose">{item.expl}</p>}
        {mold?.regency && (
          <p className="lg-ml-regency">
            <b>Regência / Padrão:</b> <code lang={language}>{mold.regency}</code>
          </p>
        )}
      </div>

      {/* Verb Paradigm Table */}
      {mold?.paradigm && (mold.paradigm.base || mold.paradigm.past || mold.paradigm.participle) && (
        <div className="lg-ml-block">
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

      {/* Affirmative / Negative / Question Matrix */}
      {mold?.matrix && (mold.matrix.affirmative || mold.matrix.negative || mold.matrix.question) && (
        <div className="lg-ml-block">
          <span className="lg-ml-label">Como montar a frase</span>
          <div className="lg-ml-matrix">
            {mold.matrix.affirmative && (
              <button type="button" className="lg-ml-matrix-row" onClick={() => void say(mold.matrix!.affirmative!, locale)}>
                <span className="tag ok">+ Afirmativa</span>
                <b lang={language}>{mold.matrix.affirmative}</b>
                <Icon name="play" />
              </button>
            )}
            {mold.matrix.negative && (
              <button type="button" className="lg-ml-matrix-row" onClick={() => void say(mold.matrix!.negative!, locale)}>
                <span className="tag bad">− Negativa</span>
                <b lang={language}>{mold.matrix.negative}</b>
                <Icon name="play" />
              </button>
            )}
            {mold.matrix.question && (
              <button type="button" className="lg-ml-matrix-row" onClick={() => void say(mold.matrix!.question!, locale)}>
                <span className="tag ask">? Pergunta</span>
                <b lang={language}>{mold.matrix.question}</b>
                <Icon name="play" />
              </button>
            )}
          </div>
        </div>
      )}

      {/* Decision Map & Contrasts */}
      {mold?.decisionMap && (mold.decisionMap.useWhen || (mold.decisionMap.contrastWith?.length ?? 0) > 0) && (
        <div className="lg-ml-block">
          <span className="lg-ml-label">Quando usar vs. estruturas parecidas</span>
          {mold.decisionMap.useWhen && <p className="lg-ml-usewhen">{mold.decisionMap.useWhen}</p>}
          {mold.decisionMap.contrastWith?.map((c, idx) => (
            <div key={idx} className="lg-ml-contrast-item">
              <b>vs. {c.other}:</b> <span>{c.difference}</span>
            </div>
          ))}
        </div>
      )}

      {/* Brazilian Portuguese Interference Trap */}
      {mold?.trapPtBr && (
        <div className="lg-ml-trap" role="note">
          <Icon name="bulb" />
          <div>
            <b>Diferença para o português:</b> <span>{mold.trapPtBr}</span>
          </div>
        </div>
      )}

      {/* Everyday Spoken Examples */}
      {(item.ex?.length ?? 0) > 0 && (
        <div className="lg-ml-block">
          <span className="lg-ml-label">Exemplos no ritmo natural</span>
          <ul className="lg-ml-examples">
            {item.ex!.map((raw, i) => {
              const ex = splitExample(raw)
              return (
                <li key={i}>
                  <button type="button" className="lg-ml-ex-btn" onClick={() => void say(ex.target, locale)}>
                    <Icon name="play" />
                    <div>
                      <b lang={language}>{ex.target}</b>
                      {ex.pt && <span>{ex.pt}</span>}
                    </div>
                  </button>
                </li>
              )
            })}
          </ul>
        </div>
      )}

      {/* Inline Callan Marcha 1 — Guided First Mouth Production */}
      {currentDrill && (
        <div className="lg-callan-g1">
          <div className="lg-callan-g1-head">
            <div>
              <span className="lg-pillar-chip callan">Callan · Marcha 1 (guiada)</span>
              <p className="lg-callan-g1-prompt">{currentDrill.promptPt}</p>
            </div>
            <button type="button" className="btn quiet" onClick={() => void playGear1Prompt()}>
              <Icon name="play" /> Ouvir 2×
            </button>
          </div>

          {currentDrill.promptTarget && (
            <p className="lg-callan-g1-question" lang={language}>
              “{currentDrill.promptTarget}”
            </p>
          )}
          {(currentDrill.starterCue || currentDrill.cue) && (
            <p className="lg-callan-starter">
              Comece com: <b lang={language}>{currentDrill.starterCue || currentDrill.cue}</b>
            </p>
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
            onTextSubmit={verifyTry}
          />

          {feedback && (
            <div className={`lg-fluency-verdict ${feedback.ok ? 'ok' : 'guide'}`} role="status">
              <div className="lg-fv-top">
                <Icon name={feedback.ok ? 'check' : 'info'} />
                <b>{feedback.ok ? 'Estrutura sentida na prática!' : 'Modelo natural do Tutor:'}</b>
              </div>
              <p className="lg-fv-model" lang={language}>
                {currentDrill.target}
              </p>
              {feedback.tip && <p className="lg-fv-tip">{feedback.tip}</p>}
              <div className="lg-fv-actions">
                {drillIdx + 1 < gear1Drills.length && (
                  <button
                    type="button"
                    className="btn quiet"
                    onClick={() => {
                      setDrillIdx(i => i + 1)
                      setFeedback(null)
                    }}
                  >
                    Mais 1 frase guiada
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
