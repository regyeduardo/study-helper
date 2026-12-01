import { useEffect, useRef, useState } from 'react'
import { Link, useLocation, useNavigate, useParams, useSearchParams } from 'react-router-dom'

import { LearnCard } from '@/components/langs/cards/LearnCard'
import { ListenCard } from '@/components/langs/cards/ListenCard'
import { READ_TYPES, ReadCard } from '@/components/langs/cards/ReadCard'
import { SpeakCard } from '@/components/langs/cards/SpeakCard'
import { ReportDialog } from '@/components/langs/ReportDialog'
import { Icon } from '@/components/ui/Icon'
import { ApiError } from '@/controllers/api.controller'
import {
  type Area,
  assessSpeech,
  type Card,
  getKnowledge,
  getLanguage,
  getProgress,
  getReview,
  getText,
  type LanguageText,
  langsMessage,
  recordAnswer,
  saveProgress,
  type SpeechAssessment,
} from '@/controllers/langs.controller'
import { areaText } from '@/lib/langs/area'
import { useLangsPlace } from '@/lib/langs/browser'
import { newSchedule, rate, review } from '@/lib/langs/fsrs'
import { stripDuplicateGapText } from '@/lib/langs/generate/validate'
import { type Answer, choices, grade, ready, type Result, type Slot } from '@/lib/langs/listen'
import type { RecordedAudio } from '@/lib/langs/recorder'
import { STAGE_META } from '@/lib/langs/stage'
import {
  answer as answered,
  type Current,
  currentOf,
  fitsStudy,
  goTo,
  type Knowledge,
  langOf,
  type Part,
  partLeft,
  PARTS,
  prune,
  startStudy,
  type StudyState,
  summaryOf,
  taught,
} from '@/lib/langs/study'
import { stop } from '@/lib/langs/voice'
import { paths } from '@/lib/paths'
import { useUiStore } from '@/stores/ui'
import '@/styles/langs.css'

/**
 * Idiomas v2 Study Screen (spec 011):
 * - 4 clickable stages in text mode: Vocabulário · Gramática · Expressões · Contexto
 * - 3 clickable stages (NO Contexto) in General Review (/idiomas/:code/revisar), Standalone Terms (?source=standalone), and Area mode
 * - Exercises all senses (read, listen, write/order/dictation, speak with independent pronunciation proof)
 * - Progressive PT -> target language questioning (qEn / optsEn) + keyboard shortcuts (1-5, Enter)
 */

const SKILL: Record<string, string> = { read: 'Ler', listen: 'Ouvir', speak: 'Falar' }
const AREA: Record<string, string> = {
  lexico: 'Léxico',
  gramatica: 'Gramática',
  semantica: 'Sentidos',
  fonologia: 'Pronúncia',
  ortografia: 'Escrita',
  registro: 'Registro',
  pragmatica: 'Uso e discurso',
}

function kicker(now: Extract<Current, { kind: 'card' }>, text: LanguageText, lang: 'native' | 'target'): string {
  const part = STAGE_META[now.stage].label
  const rawArea = now.card.covers?.length ? AREA[(text.items[now.card.covers[0]] ?? text.needed?.[now.card.covers[0]])?.area ?? ''] : undefined
  const area = rawArea && rawArea !== part ? rawArea : undefined
  const extra = now.review ? 'revisão' : now.again ? 'de novo' : undefined
  return [part, extra, SKILL[now.card.skill] ?? 'Ler', area, now.leech ? 'revisão reforçada' : undefined, lang === 'target' ? text.language.toUpperCase() : undefined]
    .filter(Boolean)
    .join(' · ')
}

export default function StudyPage() {
  const { code = '', textId = '', area = '' } = useParams()
  const location = useLocation()
  const [searchParams] = useSearchParams()
  const navigate = useNavigate()
  const toast = useUiStore(state => state.toast)
  const { place, ready: placeReady } = useLangsPlace()

  const isReviewRoute = location.pathname.endsWith('/revisar')
  const reviewSource = searchParams.get('source') === 'standalone' ? 'standalone' : undefined
  const reviewStage = searchParams.get('stage') ?? undefined
  const isEphemeral = Boolean(area || isReviewRoute)

  const [text, setText] = useState<LanguageText | null>(null)
  const [knowledge, setKnowledge] = useState<Knowledge>({})
  const [state, setState] = useState<StudyState | null>(null)
  const [problem, setProblem] = useState<string | null>(null)
  const [reply, setReply] = useState<Answer>(null)
  const [result, setResult] = useState<Result | null>(null)
  const [reporting, setReporting] = useState(false)
  const [origin, setOrigin] = useState<Record<string, string>>({})
  const [round, setRound] = useState(0)

  // SpeakCard transient state
  const [assessing, setAssessing] = useState(false)
  const [speechAssessment, setSpeechAssessment] = useState<SpeechAssessment | null>(null)
  const [speechError, setSpeechError] = useState<string | null>(null)
  const [speechAudioUrl, setSpeechAudioUrl] = useState<string | null>(null)

  const clearSpeakState = () => {
    setAssessing(false)
    setSpeechAssessment(null)
    setSpeechError(null)
    if (speechAudioUrl?.startsWith('blob:')) URL.revokeObjectURL(speechAudioUrl)
    setSpeechAudioUrl(null)
  }

  const save = (next: StudyState) => {
    if (isEphemeral) return
    saveProgress(code, textId, next as unknown as Record<string, unknown>).catch(() => toast('Não deu para guardar onde você parou. Confira a internet.'))
  }

  useEffect(() => {
    if (!placeReady) return
    if (area && !AREA[area]) {
      setProblem('Esta área não existe. Volte à página do idioma e escolha uma área da sua base.')
      return
    }
    let alive = true
    ;(async () => {
      try {
        if (isReviewRoute) {
          const [rev, base] = await Promise.all([getReview(code, { source: reviewSource, stage: reviewStage }), getKnowledge(code).catch(() => ({}) as Knowledge)])
          if (!alive) return
          setOrigin(rev.origin ?? {})
          setText(rev)
          setKnowledge(base)
          const initial = startStudy(rev, reviewSource === 'standalone' ? {} : base)
          setState(initial)
          setReply(null)
          setResult(null)
          clearSpeakState()
          return
        }
        if (area) {
          const detail = await getLanguage(code)
          const readyTexts = detail.texts.filter(row => row.status === 'ready')
          const [texts, base] = await Promise.all([Promise.all(readyTexts.map(row => getText(code, row.id).catch(() => null))), getKnowledge(code).catch(() => ({}) as Knowledge)])
          if (!alive) return
          const study = areaText(
            texts.filter((loaded): loaded is LanguageText => Boolean(loaded)),
            area as Area,
            AREA[area],
          )
          setOrigin(study.origin)
          setText(study.text)
          setKnowledge(base)
          setState(startStudy(study.text, base))
          setReply(null)
          setResult(null)
          clearSpeakState()
          return
        }
        const loaded = await getText(code, textId)
        const [kept, base] = await Promise.all([getProgress(code, textId).then(found => found.state as unknown, () => null), getKnowledge(code).catch(() => ({}) as Knowledge)])
        if (!alive) return
        setText(loaded)
        setKnowledge(base)
        const goesOn = fitsStudy(kept) && kept.step !== 'done'
        const next = goesOn ? prune(kept, loaded) : startStudy(loaded, base)
        setState(next)
        if (!goesOn) save(next)
      } catch (error) {
        if (!alive) return
        setProblem(error instanceof ApiError && error.code === 'not_ready' ? 'Este texto ainda está sendo preparado. Volte em alguns minutos.' : langsMessage(error))
      }
    })()
    return () => {
      alive = false
      stop()
    }
  }, [code, textId, area, isReviewRoute, reviewSource, reviewStage, round, placeReady, place])

  const keep = (next: StudyState) => {
    setState(next)
    setReply(null)
    setResult(null)
    clearSpeakState()
    save(next)
  }

  const now: Current | null = state && text ? currentOf(state, text) : null
  const card = now?.kind === 'card' ? now : null
  const lang = card && state ? (card.entry.lang ?? langOf(card.card, state, knowledge, card.entry.t === 'test' ? card.entry.id : undefined)) : 'native'
  const isSpeakCard = card?.card.type === 'speak'

  const question = useRef<HTMLHeadingElement>(null)
  const focusKey = state && state.step !== 'done' ? `${state.step}-${state.stages[state.step].pos}` : state?.step ?? ''
  useEffect(() => {
    question.current?.focus({ preventScroll: true })
    document.querySelector<HTMLElement>('.lg-learn .lg-q')?.focus({ preventScroll: true })
  }, [focusKey])

  const checked = result !== null

  const submitAnswer = (shown: Card, stage: Part, ok: boolean | null, given: string, retry: boolean, extra: { recordingId?: string; proofs?: SpeechAssessment['proofs'] } = {}) => {
    if (!text) return
    const targetTextId = origin[shown.id] ?? (isReviewRoute ? '' : textId)
    const answerStage = isReviewRoute ? 'review' : stage
    if (ok === null) {
      recordAnswer(code, { textId: targetTextId, cardId: shown.id, stage: answerStage, promptLang: lang, answer: given, ok: null, retry, ...extra }).catch(() =>
        toast('Não deu para guardar a resposta. Confira a internet.'),
      )
      return
    }
    review(shown.id, text.schedules?.[shown.id] ?? newSchedule(), rate(ok, retry), new Date())
      .then(schedule => {
        setText(current => (current ? { ...current, schedules: { ...current.schedules, [shown.id]: schedule } } : current))
        return recordAnswer(code, { textId: targetTextId, cardId: shown.id, stage: answerStage, promptLang: lang, answer: given, ok, retry, schedule, ...extra })
      })
      .catch(() => toast('Não deu para guardar a resposta. Confira a internet.'))
  }

  const check = () => {
    if (!card || !state || !text || isSpeakCard || !ready(card.card, reply) || checked) return
    const graded = grade(card.card, reply, card.entry.slot, text.equivalences, lang)
    setResult(graded)
    submitAnswer(card.card, card.stage, graded.ok, graded.given, Boolean(card.again))
  }

  const handleSpeakRecorded = async (audio: RecordedAudio) => {
    if (!card || !state || !text) return
    setAssessing(true)
    setSpeechError(null)
    if (speechAudioUrl?.startsWith('blob:')) URL.revokeObjectURL(speechAudioUrl)
    setSpeechAudioUrl(audio.url)
    const expected = card.card.target || ([] as string[]).concat(card.card.say ?? [])[0] || ''
    try {
      const assessed = await assessSpeech({
        audio: audio.wav,
        expected,
        lang: text.language,
        cardId: card.card.id,
        accept: card.card.accept,
      })
      setSpeechAssessment(assessed)
      if (assessed.pass !== null) {
        setResult({ ok: assessed.pass, given: assessed.transcript ?? '', right: expected })
        submitAnswer(card.card, card.stage, assessed.pass, assessed.transcript ?? '', Boolean(card.again), {
          recordingId: assessed.recordingId,
          proofs: assessed.proofs,
        })
      }
    } catch (err) {
      setSpeechError(langsMessage(err))
    } finally {
      setAssessing(false)
    }
  }

  const handleSpeakSkip = () => {
    if (!card || !state || !text) return
    stop()
    submitAnswer(card.card, card.stage, null, '', Boolean(card.again))
    keep(answered(state, text, knowledge, null, lang))
  }

  const next = () => {
    if (!card || !state || !text || !result) return
    stop()
    keep(answered(state, text, knowledge, result.ok, lang))
  }

  useEffect(() => {
    const onKey = (event: KeyboardEvent) => {
      if (reporting || !state) return
      const target = event.target as HTMLElement | null
      const typing = target && (target.tagName === 'INPUT' || target.tagName === 'TEXTAREA')

      // Number keys 1..5 select choice options quickly when not typing
      if (!typing && card && !checked && !isSpeakCard && /^[1-5]$/.test(event.key)) {
        const opts = choices(card.card, card.entry.slot, lang)
        const idx = Number(event.key) - 1
        if (opts[idx]) {
          event.preventDefault()
          setReply(opts[idx].value)
        }
        return
      }

      if (event.key !== 'Enter' || event.shiftKey) return
      if (target?.tagName === 'SUMMARY' || target?.closest?.('.lg-steps')) return
      if (now?.kind === 'teach') {
        event.preventDefault()
        keep(taught(state))
      } else if (card && !isSpeakCard) {
        event.preventDefault()
        if (checked) next()
        else check()
      } else if (card && isSpeakCard && checked) {
        event.preventDefault()
        next()
      }
    }
    window.addEventListener('keydown', onKey)
    return () => window.removeEventListener('keydown', onKey)
  })

  const switchTo = (part: Part) => {
    if (!state || !text || state.step === part) return
    stop()
    keep(goTo(card && result ? answered(state, text, knowledge, result.ok, lang) : state, part))
  }

  const leave = () => {
    stop()
    navigate(paths.language(code))
  }
  const exit = isEphemeral ? 'Sair' : 'Sair (guarda onde parou)'

  if (problem || !text || !state || !now) {
    return (
      <main className="lg-study">
        <header className="lg-top">
          <Link className="ibtn" to={paths.language(code)} aria-label="Sair">
            <Icon name="x" />
          </Link>
        </header>
        <div className="lg-stage">
          {problem ? (
            <p className="lg-error" role="alert">
              {problem}
            </p>
          ) : (
            <p className="faint">{isReviewRoute ? 'Carregando revisão…' : area ? 'Juntando os textos…' : 'Abrindo o texto…'}</p>
          )}
        </div>
      </main>
    )
  }

  const position = now.kind === 'card' || now.kind === 'teach' ? now.position : 0
  const total = now.kind === 'card' || now.kind === 'teach' ? now.total : 0
  const summary = state.step === 'done' ? summaryOf(state, text) : null
  const labels = Object.fromEntries(Object.entries({ ...text.needed, ...text.items }).map(([id, item]) => [id, item.label]))
  const visibleParts = PARTS.filter(part => (!isEphemeral || part !== 'context') && (state.stages[part].entries.length > 0 || !isEphemeral))

  return (
    <main className="lg-study" aria-label={`Estudo: ${text.title}`}>
      <header className="lg-top">
        <button className="ibtn" onClick={leave} aria-label={exit} title={exit}>
          <Icon name="x" />
        </button>
        <div className="lg-progress" role="progressbar" aria-label="Andamento da etapa" aria-valuemin={0} aria-valuemax={total} aria-valuenow={position}>
          <i style={{ transform: `scaleX(${total ? position / total : state.step === 'done' ? 1 : 0})` }} />
        </div>
        <span className="lg-count-top">
          {total ? (
            <>
              <span className="lg-count-name" title={text.title}>
                {text.title}
              </span>
              <span className="lg-count-n">
                {position} de {total}
              </span>
            </>
          ) : (
            text.title
          )}
        </span>
        {card && (origin[card.card.id] || textId) && (
          <button className="ibtn lg-flag" onClick={() => setReporting(true)} aria-label="Reportar este card" title="Reportar este card">
            <Icon name="flag" />
          </button>
        )}
      </header>

      <ol className="lg-steps" aria-label="Etapas do estudo">
        {visibleParts.map(part => {
          const on = state.step === part
          const left = partLeft(state, part)
          const finished = !on && left === 0
          return (
            <li key={part}>
              <button className={on ? 'on' : finished ? 'done' : ''} aria-current={on ? 'step' : undefined} disabled={finished} onClick={() => switchTo(part)}>
                {finished && <Icon name="check" />}
                <span>{STAGE_META[part].label}</span>
                {left > 0 && <span className="lg-step-n">{left}</span>}
                {finished && <span className="sr-only"> (terminada)</span>}
              </button>
            </li>
          )
        })}
      </ol>

      {reporting && card && (
        <ReportDialog
          code={code}
          textId={origin[card.card.id] ?? textId}
          cardId={card.card.id}
          onClose={() => setReporting(false)}
          onSent={() => {
            setReporting(false)
            toast('Vou refazer este card. Na próxima vez ele vem diferente.')
          }}
        />
      )}

      {now.kind === 'teach' && (
        <>
          <div className="lg-stage">
            <p className="lg-kicker">{['Aprender', STAGE_META[now.stage].label, AREA[now.item.area]].filter(Boolean).join(' · ')}</p>
            <LearnCard item={now.item} labels={labels} facets={text.facets} locale={text.locale} language={text.language} />
          </div>
          <footer className="lg-foot">
            <button className="btn primary lg-go" onClick={() => keep(taught(state))} autoFocus>
              Testar de outro jeito
            </button>
          </footer>
        </>
      )}

      {card && (
        <>
          <div className="lg-stage" key={focusKey}>
            {card.stage === 'context' && text.lines.length > 0 && (
              <div className="lg-context" aria-label="O texto">
                {text.lines.map((line, n) => (
                  <p key={n} lang={text.language}>
                    {line}
                  </p>
                ))}
              </div>
            )}
            <p className="lg-kicker">{kicker(card, text, lang)}</p>
            <h1 className="lg-q" tabIndex={-1} ref={question} lang={lang === 'target' ? text.language : undefined}>
              {(() => {
                const rawQ = lang === 'target' && card.card.qEn ? card.card.qEn : card.card.q
                if ((card.card.type === 'gap' || card.card.type === 'dictation_gap') && card.card.text) {
                  return stripDuplicateGapText(rawQ, card.card.text) || rawQ
                }
                return rawQ
              })()}
            </h1>
            {isSpeakCard ? (
              <SpeakCard
                card={card.card}
                locale={text.locale}
                language={text.language}
                lang={lang}
                assessment={speechAssessment}
                assessing={assessing}
                audioUrl={speechAudioUrl}
                error={speechError}
                onRecordComplete={audio => void handleSpeakRecorded(audio)}
                onSkip={handleSpeakSkip}
                onRetry={() => {
                  setResult(null)
                  clearSpeakState()
                }}
              />
            ) : READ_TYPES.includes(card.card.type) ? (
              <ReadCard card={card.card} slot={card.entry.slot as Slot} lang={lang} answer={reply} onAnswer={setReply} checked={checked} result={result} />
            ) : (
              <ListenCard card={card.card} locale={text.locale} slot={card.entry.slot as Slot} lang={lang} answer={reply} onAnswer={setReply} checked={checked} result={result} />
            )}
          </div>
          <footer className="lg-foot">
            {result && (
              <div className={`lg-feedback ${result.ok ? 'ok' : 'bad'}`} role="status">
                <b>
                  <Icon name={result.ok ? 'check' : 'x'} />
                  {result.ok ? 'Certo' : 'Não foi'}
                </b>
                {!result.ok && result.right && !isSpeakCard && (
                  <span>
                    Certo: <span lang={text.language}>{result.right}</span>
                  </span>
                )}
                {card.card.expl && <span className="lg-expl">{card.card.expl}</span>}
              </div>
            )}
            {checked ? (
              <button className="btn primary lg-go" onClick={next} autoFocus>
                Continuar
              </button>
            ) : !isSpeakCard ? (
              <button className="btn primary lg-go" disabled={!ready(card.card, reply)} onClick={check}>
                Conferir
              </button>
            ) : null}
          </footer>
        </>
      )}

      {summary && isEphemeral && !state.results.length && (
        <>
          <div className="lg-stage">
            <h1 className="lg-title">{text.title} está em dia</h1>
            <p>Nada vencido nas etapas 1 a 3 agora. Volte quando chegar uma revisão ou adicione novos textos ou termos avulsos.</p>
          </div>
          <footer className="lg-foot">
            <button className="btn primary lg-go" onClick={leave}>
              Voltar
            </button>
          </footer>
        </>
      )}

      {summary && !(isEphemeral && !state.results.length) && (
        <>
          <div className="lg-stage">
            <h1 className="lg-title">{isReviewRoute ? 'Revisão concluída' : area ? `Estudo de ${text.title} terminado` : 'Texto terminado'}</h1>
            <div className="lg-results">
              <div>
                <b>
                  {summary.practice.right} de {summary.practice.total}
                </b>
                <span>etapas 1–3 certas de primeira</span>
              </div>
              {!isEphemeral && summary.context.total > 0 && (
                <div>
                  <b>
                    {summary.context.right} de {summary.context.total}
                  </b>
                  <span>contexto</span>
                </div>
              )}
              <div>
                <b>{summary.target}</b>
                <span>{text.language === 'en' ? 'perguntas em inglês' : 'perguntas no idioma'}</span>
              </div>
            </div>
            <p>{summary.taught.length ? `Aprendeu no caminho: ${summary.taught.join(', ')}.` : 'Acertou todos os testes de primeira.'}</p>
            <p className="faint">Os que você errou entram automaticamente nas suas revisões (etapas 1 a 3).</p>
          </div>
          <footer className="lg-foot lg-foot-pair">
            <button className="btn lg-go" onClick={leave}>
              Voltar
            </button>
            <button className="btn primary lg-go" onClick={() => (isEphemeral ? setRound(round + 1) : keep(startStudy(text, knowledge)))}>
              Estudar de novo
            </button>
          </footer>
        </>
      )}
    </main>
  )
}
