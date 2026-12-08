import { type FormEvent, useEffect, useId, useState } from 'react'

import { Icon } from '@/components/ui/Icon'
import {
  type EarAttemptResponse,
  type EarDrill,
  type Item,
  langsMessage,
  submitEarAnswer,
} from '@/controllers/langs.controller'
import { taxonomyKicker } from '@/lib/langs/stage'
import { say, stop } from '@/lib/langs/voice'

export interface RealEarViewProps {
  code: string
  language: string
  locale: string
  itemId: string
  item?: Item
  earDrill: EarDrill
  onComplete: (res: EarAttemptResponse) => void
}

/**
 * Engine 2 — Ouvido Real (Connected-Speech Dictation + Surgical Sound Contrast, Spec 014 FR-004):
 * - Zero 5-option multiple choice, zero word chips.
 * - Full-sentence dictation of natural connected speech with word-by-word diff and linking/reduction notes,
 *   or surgical 2-word phonetic contrast for real Brazilian sound traps.
 */
export function RealEarView({ code, language, locale, itemId, item, earDrill, onComplete }: RealEarViewProps) {
  const inputId = useId()
  const [typed, setTyped] = useState('')
  const [usedHelp, setUsedHelp] = useState(false)
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState<string | null>(null)
  const [verdict, setVerdict] = useState<EarAttemptResponse | null>(null)

  useEffect(() => {
    setTyped('')
    setUsedHelp(false)
    setVerdict(null)
    setError(null)
    void say(earDrill.say, locale).catch(() => undefined)
    return () => stop()
  }, [itemId, earDrill.say, locale])

  const submitAnswer = async (value: string) => {
    if (!value.trim() || busy) return
    setBusy(true)
    setError(null)
    try {
      const res = await submitEarAnswer(code, {
        itemId,
        kind: earDrill.kind,
        expected: earDrill.targetWord || earDrill.say,
        accept: earDrill.accept,
        response: value.trim(),
        usedHelp,
      })
      setVerdict(res)
    } catch (err) {
      setError(langsMessage(err))
    } finally {
      setBusy(false)
    }
  }

  const handleForm = (e: FormEvent) => {
    e.preventDefault()
    void submitAnswer(typed)
  }

  const kicker = item ? taxonomyKicker(item.axis, item.subcategory) : undefined

  return (
    <section className="lg-fluency-card lg-real-ear" aria-label="Ouvido Real: fala natural conectada">
      <div className="lg-cm2-top">
        <div className="lg-cm2-badges">
          <span className="lg-pillar-chip ear">Ouvido Real</span>
          {kicker && <span className="faint">{kicker}</span>}
        </div>
      </div>

      <h1 className="lg-q">
        {earDrill.kind === 'contrast'
          ? 'Ouça o som pronunciado e identifique a palavra exata:'
          : 'Ouça a fala natural conectada e digite a frase completa:'}
      </h1>

      <div className="lg-ear-controls">
        <button type="button" className="lg-ear-play-hero" onClick={() => void say(earDrill.say, locale)}>
          <Icon name="play" />
          <div>
            <b>Ouvir em velocidade natural</b>
            <span>Preste atenção nas ligações e contrações entre as palavras</span>
          </div>
        </button>
        <button
          type="button"
          className="btn quiet"
          disabled={busy || Boolean(verdict)}
          onClick={() => {
            setUsedHelp(true)
            void say(earDrill.say, locale, { slow: true })
          }}
        >
          Ouvir devagar (0,7×)
        </button>
      </div>

      {error && (
        <p className="lg-error" role="alert">
          {error}
        </p>
      )}

      {!verdict ? (
        earDrill.kind === 'contrast' && (earDrill.pair?.length ?? 0) === 2 ? (
          <div className="lg-ear-pair">
            {earDrill.pair!.map(word => (
              <button
                key={word}
                type="button"
                className="btn lg-ear-pair-btn"
                lang={language}
                disabled={busy}
                onClick={() => void submitAnswer(word)}
              >
                {word}
              </button>
            ))}
          </div>
        ) : (
          <form className="lg-ear-form" onSubmit={handleForm}>
            <label htmlFor={inputId} className="sr-only">
              Digite exatamente o que ouviu
            </label>
            <input
              id={inputId}
              type="text"
              className="input lg-kb-input"
              value={typed}
              disabled={busy}
              autoComplete="off"
              placeholder="Digite exatamente o que ouviu..."
              onChange={e => setTyped(e.target.value)}
            />
            <button type="submit" className="btn primary" disabled={busy || !typed.trim()}>
              {busy ? 'Verificando...' : 'Verificar ditado'}
            </button>
          </form>
        )
      ) : (
        <div className={`lg-fluency-verdict ${verdict.pass ? 'ok' : 'bad'}`} role="status">
          <div className="lg-fv-top">
            <Icon name={verdict.pass ? 'check' : 'x'} />
            <b>{verdict.pass ? 'Fala conectada decodificada!' : 'Compare onde os sons se juntaram:'}</b>
          </div>

          {verdict.wordDiff.length > 0 && (
            <div className="lg-ear-diff" lang={language} aria-label="Comparação palavra por palavra">
              {verdict.wordDiff.map((w, idx) => (
                <span key={idx} className={`lg-diff-w st-${w.status}`}>
                  {w.status === 'ok' && w.word}
                  {w.status === 'wrong' && (
                    <>
                      <s>{w.word}</s> <b>{w.expected}</b>
                    </>
                  )}
                  {w.status === 'missing' && <b>[{w.expected}]</b>}
                  {w.status === 'extra' && <s>{w.word}</s>}
                </span>
              ))}
            </div>
          )}

          {verdict.connectedNotePt && (
            <p className="lg-ear-note">
              <Icon name="info" /> {verdict.connectedNotePt}
            </p>
          )}
          <p className="lg-fv-tip">{verdict.feedbackPt}</p>

          <div className="lg-fv-actions">
            <button type="button" className="btn quiet" onClick={() => void say(earDrill.say, locale)}>
              <Icon name="play" /> Ouvir frase limpa
            </button>
            <button type="button" className="btn primary lg-go" onClick={() => onComplete(verdict)} autoFocus>
              Continuar
            </button>
          </div>
        </div>
      )}
    </section>
  )
}
