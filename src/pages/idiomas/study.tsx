import { useEffect, useMemo, useRef, useState } from 'react'
import { Link, useLocation, useNavigate, useParams, useSearchParams } from 'react-router-dom'

import { FoundationCard } from '@/components/langs/cards/FoundationCard'
import { LearnCard } from '@/components/langs/cards/LearnCard'
import { ListenCard } from '@/components/langs/cards/ListenCard'
import { READ_TYPES, ReadCard } from '@/components/langs/cards/ReadCard'
import { RealContextCard } from '@/components/langs/cards/RealContextCard'
import { SpeakCard } from '@/components/langs/cards/SpeakCard'
import { CallanGear2View } from '@/components/langs/fluency/CallanGear2View'
import { ImmersionFluencyView } from '@/components/langs/fluency/ImmersionFluencyView'
import { LiveConversationView } from '@/components/langs/fluency/LiveConversationView'
import { MicroLessonView } from '@/components/langs/fluency/MicroLessonView'
import { RealEarView } from '@/components/langs/fluency/RealEarView'
import { ReportDialog } from '@/components/langs/ReportDialog'
import { Icon } from '@/components/ui/Icon'
import { ApiError } from '@/controllers/api.controller'
import {
  type Area,
  type AssessContextResponse,
  assessSpeech,
  type Card,
  completeFoundation,
  getKnowledge,
  getLanguage,
  getProgress,
  getReview,
  getText,
  getTutorPreferences,
  getTutorSession,
  type Item,
  type LanguageText,
  langsMessage,
  recordAnswer,
  saveProgress,
  saveTutorPreferences,
  type SpeechAssessment,
  type TutorPreferences,
  type TutorSession,
  type TutorStep,
} from '@/controllers/langs.controller'
import { areaText } from '@/lib/langs/area'
import { useLangsPlace } from '@/lib/langs/browser'
import { burySiblingSteps, newSchedule, rate, review } from '@/lib/langs/fsrs'
import { stripDuplicateGapText } from '@/lib/langs/generate/validate'
import { type Answer, choices, grade, newSlot, ready, type Result, type Slot } from '@/lib/langs/listen'
import type { RecordedAudio, WarmMicSession } from '@/lib/langs/recorder'
import { STAGE_META, taxonomyKicker } from '@/lib/langs/stage'
import {
  answer as answered,
  completeChallenge,
  completeFoundationStep,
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
  skipFoundation,
  startStudy,
  type StudyState,
  summaryOf,
  taught,
} from '@/lib/langs/study'
import * as voice from '@/lib/langs/voice'
import { paths } from '@/lib/paths'
import { useUiStore } from '@/stores/ui'
import '@/styles/langs.css'

/**
 * Idiomas Tutor Study Screen (Spec 013):
 * - Dynamic Tutor mode (/idiomas/:code/tutor): paced by daily goal in minutes, blending Stage 0 Fundação,
 *   light spiral relief, surgical cards, Real Context Challenges, and unexpected tests from earlier texts.
 * - Full Text mode (/idiomas/:code/:textId): 5 clickable stages (Fundação · Vocabulário · Gramática · Expressões · Contexto),
 *   soft-gated Stage 0, X-Ray 2-day cutoff summary, rich 2-level taxonomy kickers, "Não sei" button on every closed card,
 *   zero immediate retest (> 30 min FSRS floor), and Real Context Challenges.
 * - General Review / Standalone / Area modes: stages 1–3 only (no Stage 0, no Contexto).
 */

const SKILL: Record<string, string> = { read: 'Ler', listen: 'Ouvir', speak: 'Falar' }
const AREA: Record<string, string> = {
  lexico: 'Vocabulário',
  gramatica: 'Gramática',
  semantica: 'Sentidos',
  fonologia: 'Pronúncia',
  ortografia: 'Escrita',
  registro: 'Registro',
  pragmatica: 'Uso e discurso',
}

const DEFAULT_PREFS: TutorPreferences = { dailyGoalMinutes: 15, foundationPace: 'normal', foundationMode: 'mixed' }
const stop = () => voice.stop()

function pillarLabel(step: TutorStep): string {
  switch (step.pillar ?? step.kind) {
    case 'ensino':
    case 'micro_lesson':
      return 'Ensino'
    case 'callan':
    case 'callan_m2':
      return 'Callan'
    case 'ouvido':
    case 'real_ear':
      return 'Ouvido Real'
    case 'conversa':
    case 'live_conversation':
      return 'Conversa Viva'
    case 'imersao':
    case 'immersion_i1':
      return 'Imersão i+1'
    default:
      return 'Tutor'
  }
}

function itemTaxonomy(item: Item | undefined): string | undefined {
  if (!item) return undefined
  if (item.axis || item.subcategory) return taxonomyKicker(item.axis, item.subcategory)
  return AREA[item.area]
}

function kicker(now: Extract<Current, { kind: 'card' }>, text: LanguageText, lang: 'native' | 'target'): string {
  const part = STAGE_META[now.stage].label
  const ownerItem = now.card.covers?.length ? text.items[now.card.covers[0]] ?? text.needed?.[now.card.covers[0]] : undefined
  const tax = itemTaxonomy(ownerItem)
  const extra = now.review ? 'revisão' : now.again ? 'de novo' : undefined
  return [part, extra, SKILL[now.card.skill] ?? 'Ler', tax && tax !== part ? tax : undefined, now.leech ? 'revisão reforçada' : undefined, lang === 'target' ? text.language.toUpperCase() : undefined]
    .filter(Boolean)
    .join(' · ')
}

function reasonBadge(reason: string): string {
  switch (reason) {
    case 'critical_4h_return':
      return 'Prioridade crítica (4 h)'
    case 'prerequisite_gate':
      return 'Pré-requisito obrigatório'
    case 'new_structure':
    case 'foundation_new':
      return 'Estrutura nova'
    case 'due_reflex':
      return 'Reflexo espaçado'
    case 'due_ear':
      return 'Fala conectada'
    case 'discourse_synthesis':
      return 'Síntese em conversa'
    case 'fluency_45_30':
      return 'Compressão 45 s → 30 s'
    case 'spiral_relief':
      return 'Espiral leve'
    case 'unexpected_check':
    case 'unexpected_test':
      return 'Teste inesperado do Tutor'
    case 'early_cutoff_review':
      return 'Revisão (corte de 2 dias)'
    case 'mastery_challenge':
      return 'Prova de contexto real'
    case 'due_review':
      return 'Revisão programada'
    default:
      return 'Passo do Tutor'
  }
}

export default function StudyPage() {
  const { code = '', textId = '', area = '' } = useParams()
  const location = useLocation()
  const [searchParams] = useSearchParams()
  const navigate = useNavigate()
  const toast = useUiStore(state => state.toast)
  const { place, ready: placeReady } = useLangsPlace()

  const isTutorRoute = location.pathname.endsWith('/tutor')
  const isReviewRoute = location.pathname.endsWith('/revisar')
  const reviewSource = searchParams.get('source') === 'standalone' ? 'standalone' : undefined
  const reviewStage = searchParams.get('stage') ?? undefined
  const tutorTextId = searchParams.get('textId') ?? undefined
  const isEphemeral = Boolean(area || isReviewRoute || isTutorRoute)

  // Shared Tutor preferences (pace & mode for Stage 0)
  const [prefs, setPrefs] = useState<TutorPreferences>(DEFAULT_PREFS)

  // Dynamic Tutor route state (/idiomas/:code/tutor)
  const [tutorSession, setTutorSession] = useState<TutorSession | null>(null)
  const [tutorPos, setTutorPos] = useState(0)
  const [tutorTeachId, setTutorTeachId] = useState<string | null>(null)
  const [tutorSlot, setTutorSlot] = useState<Slot>({})
  const [tutorStats, setTutorStats] = useState({ done: 0, passedChallenges: 0, foundations: 0 })
  const [warmMic, setWarmMic] = useState<WarmMicSession | null>(null)
  const warmMicRef = useRef<WarmMicSession | null>(null)

  const registerWarmMic = (session: WarmMicSession) => {
    warmMicRef.current = session
    setWarmMic(session)
  }

  useEffect(() => {
    return () => {
      warmMicRef.current?.release()
      warmMicRef.current = null
    }
  }, [])

  const handleHandsFreeChange = (enabled: boolean) => {
    const nextPrefs = { ...prefs, handsFree: enabled }
    setPrefs(nextPrefs)
    void saveTutorPreferences(nextPrefs).catch(() => undefined)
  }

  // Text / Review / Area state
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
    setProblem(null)
    ;(async () => {
      try {
        const loadedPrefs = await getTutorPreferences().catch(() => DEFAULT_PREFS)
        if (!alive) return
        setPrefs(loadedPrefs)

        if (isTutorRoute) {
          const session = await getTutorSession(code, { textId: tutorTextId })
          if (!alive) return
          setTutorSession(session)
          setPrefs(session.preferences ?? loadedPrefs)
          setTutorPos(0)
          setTutorTeachId(null)
          setTutorStats({ done: 0, passedChallenges: 0, foundations: 0 })
          setReply(null)
          setResult(null)
          clearSpeakState()
          const firstCard = session.steps[0]?.card
          setTutorSlot(firstCard ? newSlot(firstCard) : {})
          return
        }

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
  }, [code, textId, area, isTutorRoute, tutorTextId, isReviewRoute, reviewSource, reviewStage, round, placeReady, place])

  // Sync slot & background TTS prefetch when Tutor step changes (Spec 014 FR-009)
  const activeTutorStep: TutorStep | null = isTutorRoute && tutorSession ? tutorSession.steps[tutorPos] ?? null : null
  useEffect(() => {
    if (activeTutorStep?.card) {
      setTutorSlot(newSlot(activeTutorStep.card))
    }
    if (isTutorRoute && tutorSession) {
      const upcoming = tutorSession.steps.slice(tutorPos + 1, tutorPos + 4)
      const preloadTexts: string[] = []
      for (const st of upcoming) {
        if (st.callanDrill) {
          if (st.callanDrill.promptTarget) preloadTexts.push(st.callanDrill.promptTarget)
          if (st.callanDrill.target) preloadTexts.push(st.callanDrill.target)
        }
        if (st.earDrill?.say) preloadTexts.push(st.earDrill.say)
        if (st.itemId && tutorSession.items[st.itemId]?.say) {
          preloadTexts.push(tutorSession.items[st.itemId].say!)
        }
        if (st.immersion?.lines?.length) {
          preloadTexts.push(st.immersion.lines[0].text)
        }
      }
      if (preloadTexts.length > 0) {
        voice.prefetchVoice?.(preloadTexts, tutorSession.locale)
      }
    }
  }, [activeTutorStep?.id, isTutorRoute, tutorPos, tutorSession])

  const keep = (next: StudyState) => {
    setState(next)
    setReply(null)
    setResult(null)
    clearSpeakState()
    save(next)
  }

  const now: Current | null = !isTutorRoute && state && text ? currentOf(state, text) : null
  const card = now?.kind === 'card' ? now : null
  const lang = card && state ? (card.entry.lang ?? langOf(card.card, state, knowledge, card.entry.t === 'test' ? card.entry.id : undefined)) : 'native'
  const isSpeakCard = isTutorRoute ? activeTutorStep?.card?.type === 'speak' : card?.card.type === 'speak'

  const question = useRef<HTMLHeadingElement>(null)
  const focusKey = isTutorRoute
    ? `tutor-${tutorPos}-${tutorTeachId ?? ''}`
    : state && state.step !== 'done'
      ? `${state.step}-${state.stages[state.step].pos}`
      : state?.step ?? ''
  useEffect(() => {
    if (question.current) {
      question.current.focus({ preventScroll: true })
    } else {
      document.querySelector<HTMLElement>('.lg-stage .lg-q')?.focus({ preventScroll: true })
    }
  }, [focusKey])

  const checked = result !== null

  const submitAnswer = (
    shown: Card,
    stage: Part | 'tutor',
    ok: boolean | null,
    given: string,
    retry: boolean,
    extra: { dontKnow?: boolean; recordingId?: string; proofs?: SpeechAssessment['proofs'] } = {},
  ) => {
    const targetTextId = origin[shown.id] ?? (isReviewRoute || isTutorRoute ? tutorTextId ?? '' : textId)
    const answerStage = isTutorRoute ? 'tutor' : isReviewRoute ? 'review' : stage
    if (ok === null) {
      recordAnswer(code, { textId: targetTextId, cardId: shown.id, stage: answerStage, promptLang: lang, answer: given, ok: null, retry, ...extra }).catch(() =>
        toast('Não deu para guardar a resposta. Confira a internet.'),
      )
      return
    }
    const existingSchedule = text?.schedules?.[shown.id] ?? newSchedule()
    review(shown.id, existingSchedule, rate(ok, retry), new Date())
      .then(schedule => {
        if (text) {
          setText(current => (current ? { ...current, schedules: { ...current.schedules, [shown.id]: schedule } } : current))
        }
        return recordAnswer(code, { textId: targetTextId, cardId: shown.id, stage: answerStage, promptLang: lang, answer: given, ok, retry, schedule, ...extra })
      })
      .catch(() => toast('Não deu para guardar a resposta. Confira a internet.'))
  }

  // Advance Tutor step helper (immediately buries any sibling steps of the touched structure family!)
  const advanceTutorStep = (extraStats: Partial<typeof tutorStats> = {}, touchedItemId?: string) => {
    stop()
    setTutorTeachId(null)
    setReply(null)
    setResult(null)
    clearSpeakState()
    if (touchedItemId) {
      setTutorSession(prev => (prev ? { ...prev, steps: burySiblingSteps(prev.steps, tutorPos, touchedItemId) } : prev))
    }
    setTutorStats(prev => ({
      done: prev.done + (extraStats.done ?? 1),
      passedChallenges: prev.passedChallenges + (extraStats.passedChallenges ?? 0),
      foundations: prev.foundations + (extraStats.foundations ?? 0),
    }))
    setTutorPos(p => p + 1)
  }

  const check = () => {
    if (isTutorRoute && activeTutorStep?.card && !isSpeakCard && !checked) {
      if (!ready(activeTutorStep.card, reply)) return
      const graded = grade(activeTutorStep.card, reply, tutorSlot, tutorSession?.equivalences ?? [], 'native')
      setResult(graded)
      submitAnswer(activeTutorStep.card, 'tutor', graded.ok, graded.given, false)
      return
    }
    if (!card || !state || !text || isSpeakCard || !ready(card.card, reply) || checked) return
    const graded = grade(card.card, reply, card.entry.slot, text.equivalences, lang)
    setResult(graded)
    submitAnswer(card.card, card.stage, graded.ok, graded.given, Boolean(card.again))
  }

  /** FR-005 / FR-002: Explicit "Não sei" button — immediately opens LearnCard and reschedules > 30 min (no guessing!). */
  const handleDontKnow = () => {
    if (checked) return
    stop()
    if (isTutorRoute && activeTutorStep?.card && tutorSession) {
      submitAnswer(activeTutorStep.card, 'tutor', false, '', false, { dontKnow: true })
      const itemId = activeTutorStep.itemId ?? activeTutorStep.card.covers?.[0]
      if (itemId && tutorSession.items[itemId]) {
        setReply(null)
        setResult(null)
        clearSpeakState()
        setTutorTeachId(itemId)
      } else {
        advanceTutorStep()
      }
      return
    }
    if (!card || !state || !text) return
    submitAnswer(card.card, card.stage, false, '', Boolean(card.again), { dontKnow: true })
    keep(answered(state, text, knowledge, false, lang, true))
  }

  const handleSpeakRecorded = async (audio: RecordedAudio) => {
    const activeCard = isTutorRoute ? activeTutorStep?.card : card?.card
    const activeLang = isTutorRoute ? tutorSession?.language : text?.language
    if (!activeCard || !activeLang) return
    setAssessing(true)
    setSpeechError(null)
    if (speechAudioUrl?.startsWith('blob:')) URL.revokeObjectURL(speechAudioUrl)
    setSpeechAudioUrl(audio.url)
    const expected = activeCard.target || ([] as string[]).concat(activeCard.say ?? [])[0] || ''
    try {
      const assessed = await assessSpeech({
        audio: audio.wav,
        expected,
        lang: activeLang,
        cardId: activeCard.id,
        accept: activeCard.accept,
      })
      setSpeechAssessment(assessed)
      if (assessed.pass !== null) {
        setResult({ ok: assessed.pass, given: assessed.transcript ?? '', right: expected })
        submitAnswer(activeCard, isTutorRoute ? 'tutor' : card!.stage, assessed.pass, assessed.transcript ?? '', Boolean(card?.again), {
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
    stop()
    if (isTutorRoute && activeTutorStep?.card) {
      submitAnswer(activeTutorStep.card, 'tutor', null, '', false)
      advanceTutorStep()
      return
    }
    if (!card || !state || !text) return
    submitAnswer(card.card, card.stage, null, '', Boolean(card.again))
    keep(answered(state, text, knowledge, null, lang))
  }

  const next = () => {
    if (!result) return
    stop()
    if (isTutorRoute && activeTutorStep && tutorSession) {
      const itemId = activeTutorStep.itemId ?? activeTutorStep.card?.covers?.[0]
      if (!result.ok && itemId && tutorSession.items[itemId]) {
        setReply(null)
        setResult(null)
        clearSpeakState()
        setTutorTeachId(itemId)
        return
      }
      advanceTutorStep()
      return
    }
    if (!card || !state || !text) return
    keep(answered(state, text, knowledge, result.ok, lang))
  }

  // Keyboard shortcuts (1-5 select radio option, Enter confirms/advances)
  useEffect(() => {
    const onKey = (event: KeyboardEvent) => {
      if (reporting) return
      const target = event.target as HTMLElement | null
      const typing = target && (target.tagName === 'INPUT' || target.tagName === 'TEXTAREA')

      const activeCard = isTutorRoute ? activeTutorStep?.card : card?.card
      const activeSlot = isTutorRoute ? tutorSlot : card?.entry.slot
      const activeLang = isTutorRoute ? 'native' : lang

      if (!typing && activeCard && activeSlot && !checked && !isSpeakCard && !tutorTeachId && /^[1-5]$/.test(event.key)) {
        const opts = choices(activeCard, activeSlot, activeLang)
        const idx = Number(event.key) - 1
        if (opts[idx]) {
          event.preventDefault()
          setReply(opts[idx].value)
        }
        return
      }

      if (event.key !== 'Enter' || event.shiftKey) return
      if (target?.tagName === 'SUMMARY' || target?.closest?.('.lg-steps')) return

      if (isTutorRoute) {
        if (tutorTeachId) {
          event.preventDefault()
          advanceTutorStep()
        } else if (activeCard && !isSpeakCard) {
          event.preventDefault()
          if (checked) next()
          else check()
        } else if (activeCard && isSpeakCard && checked) {
          event.preventDefault()
          next()
        }
        return
      }

      if (!state) return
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

  const tutorLabels = useMemo(
    () => (tutorSession ? Object.fromEntries(Object.entries(tutorSession.items).map(([id, item]) => [id, item.label])) : {}),
    [tutorSession],
  )

  // Loading / Error screen
  if (problem || (isTutorRoute ? !tutorSession : !text || !state || !now)) {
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
            <p className="faint">
              {isTutorRoute ? 'O Tutor está montando sua sessão ideal…' : isReviewRoute ? 'Carregando revisão…' : area ? 'Juntando os textos…' : 'Abrindo o texto…'}
            </p>
          )}
        </div>
      </main>
    )
  }

  // ==================== DYNAMIC TUTOR ROUTE (/idiomas/:code/tutor) ====================
  if (isTutorRoute && tutorSession) {
    const totalSteps = tutorSession.steps.length
    const isFinished = tutorPos >= totalSteps
    const position = Math.min(tutorPos + 1, totalSteps)
    const teachItem = tutorTeachId ? tutorSession.items[tutorTeachId] : undefined

    const handleSkipTutorFoundations = () => {
      let nextIdx = tutorPos
      while (nextIdx < tutorSession.steps.length && tutorSession.steps[nextIdx].kind === 'foundation') {
        nextIdx++
      }
      setTutorPos(nextIdx)
    }

    return (
      <main className="lg-study" aria-label={`Tutor: ${tutorSession.title}`}>
        <header className="lg-top">
          <button className="ibtn" onClick={leave} aria-label="Sair" title="Sair">
            <Icon name="x" />
          </button>
          <div className="lg-progress" role="progressbar" aria-label="Meta diária do Tutor" aria-valuemin={0} aria-valuemax={totalSteps} aria-valuenow={isFinished ? totalSteps : tutorPos}>
            <i style={{ transform: `scaleX(${totalSteps ? (isFinished ? 1 : position / totalSteps) : 1})` }} />
          </div>
          <span className="lg-count-top">
            <span className="lg-count-name" title={tutorSession.title}>
              {tutorSession.title} · {tutorSession.dailyGoalMinutes} min
            </span>
            {totalSteps > 0 && !isFinished && (
              <span className="lg-count-n">
                {position} de {totalSteps}
              </span>
            )}
          </span>
        </header>

        <div className="lg-tutor-strip">
          <span className="lg-tutor-pill">Meta diária: {tutorSession.dailyGoalMinutes} min</span>
          {activeTutorStep && !isFinished && <span className="lg-cefr-pill">{pillarLabel(activeTutorStep)}</span>}
          {activeTutorStep && !isFinished && <span className={`lg-reason-pill r-${activeTutorStep.reason}`}>{reasonBadge(activeTutorStep.reason)}</span>}
          {tutorSession.estimatedCefr && <span className="faint">Nível {tutorSession.estimatedCefr}</span>}
        </div>

        {isFinished ? (
          <>
            <div className="lg-stage">
              <h1 className="lg-title">{totalSteps === 0 ? 'Tudo em dia com o seu Tutor' : 'Meta do dia concluída!'}</h1>
              {totalSteps === 0 ? (
                <p>
                  Suas estruturas recém-vistas estão em período de resfriamento (mínimo de 4 horas para prioridade crítica) para consolidação real na memória. Volte mais tarde ou adicione um texto/tópico específico.
                </p>
              ) : (
                <>
                  <div className="lg-results">
                    <div>
                      <b>{tutorStats.done}</b>
                      <span>atividades concluídas</span>
                    </div>
                    <div>
                      <b>{tutorStats.passedChallenges}</b>
                      <span>conversas e discursos aprovados</span>
                    </div>
                    <div>
                      <b>{tutorStats.foundations}</b>
                      <span>micro-aulas concluídas</span>
                    </div>
                  </div>
                  <p className="faint">
                    O Tutor atualizou seu Roadmap A1–C2 automaticamente (consulte em Configurações › Idiomas). Estruturas novas ou em prioridade crítica retornam após 4 horas no topo da fila em novas frases.
                  </p>
                </>
              )}
            </div>
            <footer className="lg-foot lg-foot-pair">
              <button className="btn lg-go" onClick={leave}>
                Voltar
              </button>
              <button className="btn primary lg-go" onClick={() => setRound(r => r + 1)}>
                Mais uma rodada
              </button>
            </footer>
          </>
        ) : teachItem ? (
          <>
            <div className="lg-stage">
              <p className="lg-kicker">Revisar estrutura · {itemTaxonomy(teachItem)}</p>
              <LearnCard item={teachItem} labels={tutorLabels} facets={[]} locale={tutorSession.locale} language={tutorSession.language} />
              <p className="faint">Esta estrutura foi reagendada em prioridade crítica para retornar após 4 horas em nova frase.</p>
            </div>
            <footer className="lg-foot">
              <button className="btn primary lg-go" onClick={() => advanceTutorStep()} autoFocus>
                Continuar
              </button>
            </footer>
          </>
        ) : activeTutorStep?.kind === 'micro_lesson' && activeTutorStep.itemId && tutorSession.items[activeTutorStep.itemId] ? (
          <div className="lg-stage" key={focusKey}>
            <MicroLessonView
              code={code}
              language={tutorSession.language}
              locale={tutorSession.locale}
              item={tutorSession.items[activeTutorStep.itemId]}
              equivalences={tutorSession.equivalences}
              preferences={prefs}
              warmMic={warmMic}
              onWarmMicReady={registerWarmMic}
              onHandsFreeChange={handleHandsFreeChange}
              onComplete={drills => {
                const touched = activeTutorStep.itemId!
                void completeFoundation(code, { itemId: touched, textId: tutorSession.textId, completedDrills: drills }).catch(() => undefined)
                advanceTutorStep({ foundations: 1 }, touched)
              }}
            />
          </div>
        ) : activeTutorStep?.kind === 'callan_m2' && activeTutorStep.itemId && activeTutorStep.callanDrill ? (
          <div className="lg-stage" key={focusKey}>
            <CallanGear2View
              code={code}
              language={tutorSession.language}
              locale={tutorSession.locale}
              itemId={activeTutorStep.itemId}
              item={tutorSession.items[activeTutorStep.itemId]}
              drillIdx={activeTutorStep.drillIdx ?? 0}
              drill={activeTutorStep.callanDrill}
              equivalences={tutorSession.equivalences}
              preferences={prefs}
              warmMic={warmMic}
              onWarmMicReady={registerWarmMic}
              onHandsFreeChange={handleHandsFreeChange}
              onComplete={() => advanceTutorStep({}, activeTutorStep.itemId)}
            />
          </div>
        ) : activeTutorStep?.kind === 'real_ear' && activeTutorStep.itemId && activeTutorStep.earDrill ? (
          <div className="lg-stage" key={focusKey}>
            <RealEarView
              code={code}
              language={tutorSession.language}
              locale={tutorSession.locale}
              itemId={activeTutorStep.itemId}
              item={tutorSession.items[activeTutorStep.itemId]}
              earDrill={activeTutorStep.earDrill}
              onComplete={() => advanceTutorStep({}, activeTutorStep.itemId)}
            />
          </div>
        ) : activeTutorStep?.kind === 'live_conversation' && activeTutorStep.conversation ? (
          <div className="lg-stage" key={focusKey}>
            <LiveConversationView
              code={code}
              language={tutorSession.language}
              locale={tutorSession.locale}
              preview={activeTutorStep.conversation}
              items={tutorSession.items}
              unexpected={Boolean(activeTutorStep.unexpected)}
              preferences={prefs}
              warmMic={warmMic}
              onWarmMicReady={registerWarmMic}
              onHandsFreeChange={handleHandsFreeChange}
              onComplete={summary => advanceTutorStep({ passedChallenges: summary.pass ? 1 : 0 })}
            />
          </div>
        ) : activeTutorStep?.kind === 'immersion_i1' && activeTutorStep.immersion ? (
          <div className="lg-stage" key={focusKey}>
            <ImmersionFluencyView
              code={code}
              language={tutorSession.language}
              locale={tutorSession.locale}
              story={activeTutorStep.immersion}
              preferences={prefs}
              warmMic={warmMic}
              onWarmMicReady={registerWarmMic}
              onHandsFreeChange={handleHandsFreeChange}
              onComplete={res => advanceTutorStep({ passedChallenges: res.pass ? 1 : 0 })}
            />
          </div>
        ) : activeTutorStep?.kind === 'foundation' && activeTutorStep.itemId && tutorSession.items[activeTutorStep.itemId] ? (
          <div className="lg-stage">
            <FoundationCard
              item={tutorSession.items[activeTutorStep.itemId]}
              labels={tutorLabels}
              facets={[]}
              locale={tutorSession.locale}
              language={tutorSession.language}
              preferences={prefs}
              onComplete={drills => {
                void completeFoundation(code, { itemId: activeTutorStep.itemId!, textId: tutorSession.textId, completedDrills: drills }).catch(() => undefined)
                advanceTutorStep({ foundations: 1 })
              }}
              onSkipFoundation={handleSkipTutorFoundations}
            />
          </div>
        ) : (activeTutorStep?.kind === 'real_context' || activeTutorStep?.kind === 'unexpected_challenge') && activeTutorStep.challenge ? (
          <div className="lg-stage">
            <RealContextCard
              code={code}
              challenge={activeTutorStep.challenge}
              items={tutorSession.items}
              facets={[]}
              locale={tutorSession.locale}
              language={tutorSession.language}
              unexpected={Boolean(activeTutorStep.unexpected || activeTutorStep.kind === 'unexpected_challenge')}
              structureStates={tutorSession.structureStates}
              onComplete={res => advanceTutorStep({ passedChallenges: res.pass ? 1 : 0 })}
            />
          </div>
        ) : activeTutorStep?.card ? (
          <>
            <div className="lg-stage" key={focusKey}>
              <p className="lg-kicker">
                {[STAGE_META[activeTutorStep.stage].label, SKILL[activeTutorStep.card.skill] ?? 'Ler', itemTaxonomy(activeTutorStep.itemId ? tutorSession.items[activeTutorStep.itemId] : undefined)]
                  .filter(Boolean)
                  .join(' · ')}
              </p>
              <h1 className="lg-q" tabIndex={-1} ref={question}>
                {(activeTutorStep.card.type === 'gap' || activeTutorStep.card.type === 'dictation_gap') && activeTutorStep.card.text
                  ? stripDuplicateGapText(activeTutorStep.card.q, activeTutorStep.card.text) || activeTutorStep.card.q
                  : activeTutorStep.card.q}
              </h1>
              {isSpeakCard ? (
                <SpeakCard
                  card={activeTutorStep.card}
                  locale={tutorSession.locale}
                  language={tutorSession.language}
                  lang="native"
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
              ) : READ_TYPES.includes(activeTutorStep.card.type) ? (
                <ReadCard card={activeTutorStep.card} slot={tutorSlot} lang="native" answer={reply} onAnswer={setReply} checked={checked} result={result} />
              ) : (
                <ListenCard card={activeTutorStep.card} locale={tutorSession.locale} slot={tutorSlot} lang="native" answer={reply} onAnswer={setReply} checked={checked} result={result} />
              )}
            </div>
            <footer className={`lg-foot ${!checked && !isSpeakCard ? 'lg-foot-check' : ''}`}>
              {result && (
                <div className={`lg-feedback ${result.ok ? 'ok' : 'bad'}`} role="status">
                  <b>
                    <Icon name={result.ok ? 'check' : 'x'} />
                    {result.ok ? 'Certo' : 'Não foi'}
                  </b>
                  {!result.ok && result.right && !isSpeakCard && (
                    <span>
                      Certo: <span lang={tutorSession.language}>{result.right}</span>
                    </span>
                  )}
                  {activeTutorStep.card.expl && <span className="lg-expl">{activeTutorStep.card.expl}</span>}
                </div>
              )}
              {checked ? (
                <button className="btn primary lg-go" onClick={next} autoFocus>
                  Continuar
                </button>
              ) : !isSpeakCard ? (
                <div className="lg-foot-actions">
                  <button type="button" className="btn quiet lg-dontknow" onClick={handleDontKnow}>
                    Não sei
                  </button>
                  <button className="btn primary lg-go" disabled={!ready(activeTutorStep.card, reply)} onClick={check}>
                    Conferir
                  </button>
                </div>
              ) : null}
            </footer>
          </>
        ) : null}
      </main>
    )
  }

  // ==================== TEXT / REVIEW / AREA MODES (5 STAGES) ====================
  if (!text || !state || !now) return null

  const position = now.kind !== 'done' ? now.position : 0
  const total = now.kind !== 'done' ? now.total : 0
  const summary = state.step === 'done' ? summaryOf(state, text) : null
  const labels = Object.fromEntries(Object.entries({ ...text.needed, ...text.items }).map(([id, item]) => [id, item.label]))
  const visibleParts = PARTS.filter(part => {
    if (isEphemeral && (part === 'context' || part === 'foundation')) return false
    if (part === 'foundation' && state.stages.foundation.entries.length === 0) return false
    return state.stages[part].entries.length > 0 || (!isEphemeral && part !== 'foundation')
  })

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

      {text.xray && !isEphemeral && (text.xray.freshCovered > 0 || text.xray.immediateReview > 0) && (
        <div className="lg-xray-strip" aria-label="Raio-X do texto">
          <span>
            <b>{text.xray.freshCovered}</b> já dominadas (&gt; 2d)
          </span>
          <span>
            <b>{text.xray.immediateReview}</b> revisão imediata (≤ 2d)
          </span>
          <span>
            <b>{text.xray.newForFoundation}</b> novas na Fundação
          </span>
        </div>
      )}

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

      {/* Stage 0: Fundação (Callan-Hybrid) */}
      {now.kind === 'foundation' && (
        <div className="lg-stage" key={focusKey}>
          <FoundationCard
            item={now.item}
            labels={labels}
            facets={text.facets}
            locale={text.locale}
            language={text.language}
            preferences={prefs}
            onComplete={drills => {
              void completeFoundation(code, { itemId: now.id, textId: text.id, completedDrills: drills }).catch(() => undefined)
              keep(completeFoundationStep(state, text))
            }}
            onSkipFoundation={() => keep(skipFoundation(state))}
          />
        </div>
      )}

      {/* Real Context Challenge inside a stage */}
      {now.kind === 'challenge' && (
        <div className="lg-stage" key={focusKey}>
          <RealContextCard
            code={code}
            challenge={now.challenge}
            items={{ ...text.needed, ...text.items }}
            facets={text.facets}
            locale={text.locale}
            language={text.language}
            structureStates={text.structureStates}
            onComplete={(res: AssessContextResponse) => {
              const passedIds = res.itemResults.filter(r => r.passed).map(r => r.itemId)
              keep(completeChallenge(state, now.challenge, res.pass, passedIds))
            }}
          />
        </div>
      )}

      {/* Immediate LearnCard after mistake or "Não sei" (ZERO immediate retest!) */}
      {now.kind === 'teach' && (
        <>
          <div className="lg-stage">
            <p className="lg-kicker">{['Aprender', STAGE_META[now.stage].label, itemTaxonomy(now.item)].filter(Boolean).join(' · ')}</p>
            <LearnCard item={now.item} labels={labels} facets={text.facets} locale={text.locale} language={text.language} />
            <p className="faint">Esta estrutura foi reagendada para voltar após 30 min para consolidar sem “café com leite”.</p>
          </div>
          <footer className="lg-foot">
            <button className="btn primary lg-go" onClick={() => keep(taught(state))} autoFocus>
              Continuar
            </button>
          </footer>
        </>
      )}

      {/* Closed surgical card / SpeakCard */}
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
              <div className="lg-foot-actions">
                <button type="button" className="btn quiet lg-dontknow" onClick={handleDontKnow}>
                  Não sei
                </button>
                <button className="btn primary lg-go" disabled={!ready(card.card, reply)} onClick={check}>
                  Conferir
                </button>
              </div>
            ) : null}
          </footer>
        </>
      )}

      {summary && isEphemeral && !state.results.length && (
        <>
          <div className="lg-stage">
            <h1 className="lg-title">{text.title} está em dia</h1>
            <p>Nada vencido nas etapas 1 a 3 agora. Volte quando chegar uma revisão ou adicione novos textos ou tópicos específicos.</p>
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
            <p>{summary.taught.length ? `Trabalhado nesta sessão: ${summary.taught.join(', ')}.` : 'Acertou todos os testes de primeira.'}</p>
            <p className="faint">Estruturas ainda não dominadas em Escrita e Fala voltam automaticamente no seu Tutor (Estudar agora) após 30 min.</p>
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
