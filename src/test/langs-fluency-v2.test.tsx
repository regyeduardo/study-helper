import '@/test/account/storage-shim'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { act, fireEvent, render, screen, waitFor } from '@testing-library/react'
import { MemoryRouter, Route, Routes } from 'react-router-dom'

const { mockEnv } = vi.hoisted(() => ({ mockEnv: { apiUrl: 'https://api.example.test', basePath: '/' } }))
vi.mock('@/lib/env', () => ({ env: mockEnv }))
vi.mock('@/components/layout/ReaderShell', () => ({ ReaderShell: ({ children }: { children: unknown }) => children }))

import { acquireWarmMic, MAX_LONG_RECORD_MS, PRE_ROLL_MS } from '@/lib/langs/recorder'
import { prefetchVoice, say } from '@/lib/langs/voice'
import {
  burySiblingSteps,
  CRITICAL_REVIEW_DELAY_MS,
  FAST_SPEAK_REFLEX_MS,
  rateFluencyAttempt,
  reviewStructureFSRS6,
} from '@/lib/langs/fsrs'
import { SmartMicControl } from '@/components/langs/SmartMicControl'
import LanguagePage from '@/pages/idiomas/language'
import StudyPage from '@/pages/idiomas/study'
import { useLangsStore } from '@/stores/langs'
import { useLibraryStore } from '@/stores/library'
import { useServerAccount } from '@/stores/server-account'
import { useUiStore } from '@/stores/ui'

describe('Spec 014 — Zero-Delay WarmMicSession (250 ms pré-roll, até 60 s, cancel seguro e VAD)', () => {
  let audioProcessCb: ((ev: { inputBuffer: { getChannelData: (ch: number) => Float32Array } }) => void) | null = null
  let trackStopSpy: ReturnType<typeof vi.fn>
  let getUserMediaSpy: ReturnType<typeof vi.fn>

  beforeEach(() => {
    audioProcessCb = null
    trackStopSpy = vi.fn()
    getUserMediaSpy = vi.fn(async () => ({
      getTracks: () => [{ stop: trackStopSpy, readyState: 'live' }],
    }))
    Object.defineProperty(globalThis.navigator, 'mediaDevices', {
      configurable: true,
      value: { getUserMedia: getUserMediaSpy },
    })
    class FakeAudioContext {
      sampleRate = 16000
      state = 'running'
      destination = {}
      resume = vi.fn(async () => {})
      close = vi.fn(async () => {})
      createMediaStreamSource() {
        return { connect: vi.fn(), disconnect: vi.fn() }
      }
      createScriptProcessor() {
        const node = {
          connect: vi.fn(),
          disconnect: vi.fn(),
          set onaudioprocess(fn: typeof audioProcessCb) {
            audioProcessCb = fn
          },
        }
        return node
      }
    }
    vi.stubGlobal('AudioContext', FakeAudioContext)
  })

  afterEach(() => {
    vi.unstubAllGlobals()
  })

  it('mantém stream aquecido entre capturas, preserva 250 ms de pré-roll sem cortar a 1ª sílaba e suporta 60 s', async () => {
    expect(PRE_ROLL_MS).toBe(250)
    expect(MAX_LONG_RECORD_MS).toBe(60_000)

    const warm = await acquireWarmMic()
    expect(getUserMediaSpy).toHaveBeenCalledTimes(1)

    // Simula 250 ms (4000 amostras a 16 kHz) de pré-roll ANTES do clique em gravar (a 1ª sílaba falada no instante do clique)
    const preRollChunk = new Float32Array(4000).fill(0.25)
    audioProcessCb?.({ inputBuffer: { getChannelData: () => preRollChunk } })

    // Inicia captura instantânea (< 10 ms, sem novo getUserMedia!)
    const tStart = performance.now()
    const cap1 = warm.startCapture({ maxDurationMs: MAX_LONG_RECORD_MS })
    const startLatency = performance.now() - tStart
    expect(startLatency).toBeLessThan(10)
    expect(getUserMediaSpy).toHaveBeenCalledTimes(1)

    // Mais 4000 amostras (250 ms) durante a fala ativa
    const liveChunk = new Float32Array(4000).fill(0.35)
    audioProcessCb?.({ inputBuffer: { getChannelData: () => liveChunk } })

    const rec1 = await cap1.stop()
    // WAV 16 kHz mono 16-bit deve conter 44 bytes header + (4000 pré-roll + 4000 live) * 2 bytes = 16044 bytes!
    expect(rec1.wav.size).toBe(44 + 8000 * 2)
    expect(trackStopSpy).not.toHaveBeenCalled()

    // Toque rápido cancelado: não trava a gravação nem derruba o stream pré-aquecido
    const capQuick = warm.startCapture({ maxDurationMs: 10_000 })
    capQuick.cancel()
    expect(trackStopSpy).not.toHaveBeenCalled()

    // Segunda captura reutiliza exatamente o mesmo stream aquecido (0 chamadas extras a getUserMedia)
    const cap2 = warm.startCapture({ maxDurationMs: 10_000 })
    audioProcessCb?.({ inputBuffer: { getChannelData: () => liveChunk } })
    const rec2 = await cap2.stop()
    expect(rec2.wav.size).toBeGreaterThan(44)
    expect(getUserMediaSpy).toHaveBeenCalledTimes(1)

    warm.release()
    expect(trackStopSpy).toHaveBeenCalledTimes(1)
  })
})

describe('Spec 014 — FSRS-6 (92%), Piso Crítico de 4h, Nota com Velocidade e Bury Siblings', () => {
  it('aplica resfriamento crítico de 4h, diferencia reflexo rápido (Good) de tradução lenta (Hard) e enterra irmãos na hora', () => {
    expect(CRITICAL_REVIEW_DELAY_MS).toBe(4 * 60 * 60 * 1000)
    expect(FAST_SPEAK_REFLEX_MS).toBeLessThanOrEqual(5000)

    const now = new Date('2026-12-08T12:00:00.000Z')

    // 1. Erro ou botão de socorro -> Again + prioridade crítica + piso mínimo de 4h
    expect(rateFluencyAttempt({ accurate: false, usedHelp: false, reactionMs: 2000, channel: 'speak' })).toBe('again')
    expect(rateFluencyAttempt({ accurate: true, usedHelp: true, reactionMs: 2000, channel: 'speak' })).toBe('again')
    const crit = reviewStructureFSRS6({ stability: 3, difficulty: 5, scheduledDays: 3, reps: 2, lapses: 0 }, 'again', now)
    expect(crit.priority).toBe('critical')
    expect(new Date(crit.dueAt).getTime() - now.getTime()).toBeGreaterThanOrEqual(CRITICAL_REVIEW_DELAY_MS)

    // 2. Correto porém lento -> Hard + prioridade alta (~24h)
    expect(rateFluencyAttempt({ accurate: true, usedHelp: false, reactionMs: 9200, channel: 'speak' })).toBe('hard')
    const slow = reviewStructureFSRS6({ stability: 2, difficulty: 5, scheduledDays: 1, reps: 1, lapses: 0 }, 'hard', now)
    expect(slow.priority).toBe('high')

    // 3. Correto e reflexo rápido -> Good + prioridade normal + salto em dias a 92% de retenção
    expect(rateFluencyAttempt({ accurate: true, usedHelp: false, reactionMs: 2100, channel: 'speak' })).toBe('good')
    const fast = reviewStructureFSRS6({ stability: 2.6, difficulty: 5, scheduledDays: 2, reps: 2, lapses: 0 }, 'good', now)
    expect(fast.priority).toBe('normal')
    expect(fast.scheduledDays).toBeGreaterThanOrEqual(4)

    // 4. Enterramento imediato de irmãos da mesma estrutura/família na fila ativa
    const steps = [
      { id: 's1', kind: 'micro_lesson', itemId: 'present_continuous' },
      { id: 's2', kind: 'callan_m2', itemId: 'present_continuous__2' },
      { id: 's3', kind: 'callan_m2', itemId: 'verb_be' },
    ]
    const remaining = burySiblingSteps(steps, 0, 'present_continuous')
    expect(remaining.map(s => s.id)).toEqual(['s1', 's3'])
  })
})

describe('Spec 014 — Prefetch de TTS, Botão Único SmartMicControl e Fluxo Único dos 4 Motores', () => {
  type Call = { method: string; path: string; body?: unknown }
  let calls: Call[]

  beforeEach(() => {
    calls = []
    useLibraryStore.setState({ appOn: true })
    useLangsStore.setState({ languages: null, details: {}, error: null })
    useUiStore.setState({ overlay: null, toasts: [] })
    useServerAccount.setState({
      status: 'signed-in',
      me: {
        user: { id: 'u1', email: 'ana@test.com', name: 'Ana', photoUrl: null, status: 'enabled', appEnabled: true, admin: false, deleteAt: null, hasPassword: false, hasGoogle: true },
        requireCode: false,
        device: { id: 'd1', name: 'Chrome' },
        space: { notes: 0, media: 0, reserved: 0, limit: 1, warnAt: 0.9 },
      },
    } as never)

    class FakeAudio {
      playbackRate = 1
      onended: (() => void) | null = null
      onerror: (() => void) | null = null
      play() {
        queueMicrotask(() => this.onended?.())
        return Promise.resolve()
      }
      pause() {}
    }
    vi.stubGlobal('Audio', FakeAudio)

    vi.stubGlobal(
      'fetch',
      vi.fn(async (url: string, init: RequestInit = {}) => {
        const path = url.replace(mockEnv.apiUrl, '')
        const method = init.method ?? 'GET'
        let parsedBody: unknown
        if (typeof init.body === 'string') {
          try {
            parsedBody = JSON.parse(init.body)
          } catch {
            parsedBody = init.body
          }
        }
        calls.push({ method, path, body: parsedBody })

        if (path === '/v1/speech/tts') {
          return new Response(new Blob(['ID3'], { type: 'audio/mpeg' }), { status: 200 })
        }
        if (path === '/v1/languages/en' && method === 'GET') {
          // 0 user texts & 0 items -> Proactive Tutor CTA MUST still appear!
          return new Response(
            JSON.stringify({
              code: 'en',
              name: 'Inglês',
              locale: 'en-US',
              items: 0,
              seen: 0,
              fixed: 0,
              due: 0,
              estimatedCefr: 'A1',
              dailyGoalMinutes: 15,
              tutorDue: 0,
              areas: {},
              texts: [],
              standalone: [],
            }),
            { status: 200 },
          )
        }
        if (path === '/v1/languages/preferences' && method === 'GET') {
          return new Response(JSON.stringify({ dailyGoalMinutes: 15, foundationPace: 'fast_2x', foundationMode: 'mixed', handsFree: false }), { status: 200 })
        }
        if (path.startsWith('/v1/languages/en/tutor')) {
          return new Response(
            JSON.stringify({
              language: 'en',
              locale: 'en-US',
              estimatedCefr: 'A1',
              mode: 'daily',
              title: 'Tutor de Fluência · Inglês',
              dailyGoalMinutes: 15,
              estimatedMinutes: 8,
              preferences: { dailyGoalMinutes: 15, foundationPace: 'fast_2x', foundationMode: 'mixed', handsFree: false },
              xray: { freshCovered: 0, immediateReview: 1, newForFoundation: 1 },
              equivalences: [["isn't", 'is not']],
              lines: [],
              structureStates: {},
              items: {
                verb_be: {
                  area: 'gramatica',
                  kind: 'structure',
                  axis: 'sistema_verbal',
                  subcategory: 'Verbo to be',
                  stage: 2,
                  label: 'am / is / are',
                  say: "She isn't at home right now.",
                  meaning: 'ser ou estar no presente',
                  expl: 'Em inglês usamos am/is/are conforme a pessoa e negamos direto com isn’t / aren’t.',
                  ex: ["She isn't at home. = Ela não está em casa."],
                  mold: {
                    ruleShort: 'I am · he/she/it is · we/you/they are',
                    paradigm: { base: 'work', past: 'worked', participle: 'worked', ing: 'working', thirdPerson: 'works' },
                    matrix: { affirmative: 'She is ready.', negative: "She isn't ready.", question: 'Is she ready?' },
                    decisionMap: { useWhen: 'Estado ou localização atual.', contrastWith: [{ other: "don't / doesn't", difference: 'Nunca misture don’t com am/is/are.' }] },
                    trapPtBr: 'Nunca omita o sujeito em inglês.',
                  },
                  foundationDrills: [
                    { gear: 1, kind: 'answer', directionPt: 'Negativa', starterCue: "No, she isn't...", promptPt: 'Experimente negando em frase completa:', promptTarget: 'Is she at home?', target: "No, she isn't at home." },
                  ],
                  test: [],
                },
                pres_cont: {
                  area: 'gramatica',
                  kind: 'structure',
                  axis: 'sistema_verbal',
                  subcategory: 'Present Continuous',
                  stage: 2,
                  label: 'be + -ing',
                  meaning: 'ação em andamento agora',
                  expl: 'am/is/are + verbo-ing.',
                  ex: ["She isn't working today. = Ela não está trabalhando hoje."],
                  test: [],
                },
                wont_neg: {
                  area: 'gramatica',
                  kind: 'contraction',
                  axis: 'sons_escrita',
                  subcategory: 'Contrações',
                  stage: 2,
                  label: "aren't / won't",
                  meaning: 'negação contraída na fala rápida',
                  expl: 'Contração natural falada.',
                  ex: ["They aren't waiting outside anymore. = Eles não estão mais esperando lá fora."],
                  test: [],
                },
              },
              steps: [
                {
                  id: 'step_1',
                  kind: 'micro_lesson',
                  pillar: 'ensino',
                  stage: 'foundation',
                  reason: 'new_structure',
                  estimatedSeconds: 90,
                  itemId: 'verb_be',
                },
                {
                  id: 'step_1_sibling_must_bury',
                  kind: 'callan_m2',
                  pillar: 'callan',
                  stage: 'grammar',
                  reason: 'due_reflex',
                  estimatedSeconds: 45,
                  itemId: 'verb_be__2',
                  drillIdx: 0,
                  callanDrill: {
                    gear: 2,
                    kind: 'answer',
                    directionPt: 'Afirmativa',
                    promptPt: 'Este irmão deve ser enterrado automaticamente ao concluir verb_be!',
                    promptTarget: 'THIS SIBLING MUST BE BURIED',
                    target: 'THIS SIBLING MUST BE BURIED',
                  },
                },
                {
                  id: 'step_2',
                  kind: 'callan_m2',
                  pillar: 'callan',
                  stage: 'grammar',
                  priority: 'critical',
                  reason: 'critical_4h_return',
                  estimatedSeconds: 50,
                  itemId: 'pres_cont',
                  drillIdx: 1,
                  callanDrill: {
                    gear: 2,
                    kind: 'answer',
                    directionPt: 'Negativa',
                    starterCue: "No, she isn't...",
                    promptPt: 'Responda negando em frase completa:',
                    promptTarget: 'Is she working at the office today?',
                    target: "No, she isn't working at the office today.",
                    accept: ['No, she is not working at the office today.'],
                  },
                },
                {
                  id: 'step_3',
                  kind: 'real_ear',
                  pillar: 'ouvido',
                  stage: 'grammar',
                  reason: 'due_ear',
                  estimatedSeconds: 55,
                  itemId: 'wont_neg',
                  earDrill: {
                    kind: 'dictation',
                    say: "They aren't waiting outside anymore.",
                    connectedNotePt: "Na fala natural, 'aren't' cola em 'waiting' sem pausa.",
                  },
                },
                {
                  id: 'step_4',
                  kind: 'live_conversation',
                  pillar: 'conversa',
                  stage: 'grammar',
                  reason: 'discourse_synthesis',
                  estimatedSeconds: 150,
                  conversation: {
                    cefr: 'A1',
                    scenarioPt: 'Um colega pergunta onde está a equipe hoje.',
                    targetItemIds: ['pres_cont'],
                    recommendedChannel: 'write',
                    maxTurns: 4,
                  },
                },
                {
                  id: 'step_5',
                  kind: 'immersion_i1',
                  pillar: 'imersao',
                  stage: 'expressions',
                  reason: 'fluency_45_30',
                  estimatedSeconds: 120,
                  immersion: {
                    immersionKey: 'imm_test_1',
                    cefr: 'A1',
                    title: 'Chuva na estação',
                    knownRatio: 0.95,
                    focusItemIds: ['pres_cont'],
                    retellPromptPt: 'Reconte o que aconteceu na estação com suas palavras.',
                    round1Seconds: 45,
                    round2Seconds: 30,
                    lines: [
                      { speaker: 'Ana', text: "It's raining heavily outside.", translationPt: 'Está chovendo forte lá fora.' },
                      { speaker: 'Leo', text: 'Everyone is waiting inside the station.', translationPt: 'Todo mundo está esperando dentro da estação.' },
                    ],
                  },
                },
              ],
            }),
            { status: 200 },
          )
        }
        if (path === '/v1/languages/en/foundation/complete') {
          return new Response(
            JSON.stringify({
              itemId: 'verb_be',
              status: 'acquiring',
              priority: 'critical',
              foundationSeenAt: '2026-12-08T12:00:00Z',
              writtenProven: false,
              spokenProven: false,
              fsrsState: 'learning',
              stability: 1,
              difficulty: 5,
              dueAt: '2026-12-08T16:00:00Z',
              scheduledDays: 0,
              reps: 1,
              lapses: 0,
              consecutiveFails: 0,
            }),
            { status: 200 },
          )
        }
        if (path === '/v1/languages/en/callan/answer') {
          const b = parsedBody as { response: string }
          const ok = b.response.toLowerCase().includes("isn't working")
          return new Response(
            JSON.stringify({
              pass: ok,
              rating: ok ? 'good' : 'again',
              channel: 'write',
              transcript: b.response,
              needsImmediateRepeat: !ok,
              modelSentence: "No, she isn't working at the office today.",
              feedbackPt: ok ? 'Reflexo rápido!' : 'Ouça e repita a frase natural uma vez antes de seguir.',
              reactionMs: 2200,
              state: { itemId: 'pres_cont', status: 'acquiring', priority: ok ? 'normal' : 'critical' },
            }),
            { status: 200 },
          )
        }
        if (path === '/v1/languages/en/ear/answer') {
          return new Response(
            JSON.stringify({
              pass: true,
              expected: "They aren't waiting outside anymore.",
              wordDiff: [
                { word: 'They', expected: 'They', status: 'ok' },
                { word: "aren't", expected: "aren't", status: 'ok' },
              ],
              connectedNotePt: "Na fala natural, 'aren't' cola em 'waiting' sem pausa.",
              feedbackPt: 'Ouvido afiado!',
              state: { itemId: 'pres_cont', status: 'acquiring', earProven: true },
            }),
            { status: 200 },
          )
        }
        if (path === '/v1/languages/en/conversations' && method === 'POST') {
          return new Response(
            JSON.stringify({
              id: 'conv_1',
              language: 'en',
              cefr: 'A1',
              scenarioPt: 'Um colega pergunta onde está a equipe hoje.',
              targetItemIds: ['pres_cont'],
              recommendedChannel: 'write',
              turnCount: 0,
              maxTurns: 4,
              status: 'active',
              turns: [{ role: 'tutor', text: 'Hey! Where is everyone working today?', createdAt: '2026-12-08T12:00:00Z' }],
            }),
            { status: 201 },
          )
        }
        if (path === '/v1/languages/en/conversations/conv_1/turn' && method === 'POST') {
          return new Response(
            JSON.stringify({
              id: 'conv_1',
              language: 'en',
              cefr: 'A1',
              scenarioPt: 'Um colega pergunta onde está a equipe hoje.',
              targetItemIds: ['pres_cont'],
              recommendedChannel: 'write',
              turnCount: 4,
              maxTurns: 4,
              status: 'completed',
              turns: [
                { role: 'tutor', text: 'Hey! Where is everyone working today?', createdAt: '2026-12-08T12:00:00Z' },
                { role: 'learner', text: 'Everyone is working from home today.', channel: 'write', createdAt: '2026-12-08T12:01:00Z' },
                { role: 'tutor', text: 'Got it, thanks!', createdAt: '2026-12-08T12:01:05Z' },
              ],
              summary: {
                pass: true,
                channel: 'write',
                transcript: 'Everyone is working from home today.',
                overallFeedbackPt: 'Conversa fluida e natural!',
                correction: '',
                itemResults: [{ itemId: 'pres_cont', passed: true, avoided: false, feedbackPt: 'Present Continuous aplicado com precisão.', newStatus: 'partial', writtenProven: true, spokenProven: false, dueAt: '2026-12-10T12:00:00Z' }],
                fireCredited: ['verb_be'],
                roadmapChanges: [],
                remediationItemIds: [],
              },
            }),
            { status: 200 },
          )
        }
        if (path === '/v1/languages/en/immersion/assess' && method === 'POST') {
          const b = parsedBody as { round: number }
          return new Response(
            JSON.stringify({
              round: b.round,
              pass: true,
              transcript: 'Everyone is waiting inside the station because it is raining heavily outside.',
              durationMs: b.round === 1 ? 40_000 : 25_000,
              wordCount: 12,
              wpm: b.round === 1 ? 72 : 98,
              wpmDelta: b.round === 2 ? 26 : 0,
              feedbackPt: b.round === 1 ? 'Ótimo! Agora em 30 segundos.' : 'Ganho real de fluidez (+26 palavras/min)!',
              naturalModel: 'Everyone is waiting inside the station while it rains.',
              usedFocusItemIds: ['pres_cont'],
            }),
            { status: 200 },
          )
        }
        return new Response(JSON.stringify({ error: 'not_found' }), { status: 404 })
      }),
    )
  })

  afterEach(() => vi.unstubAllGlobals())

  it('prefetchVoice pré-carrega áudios em background evitando espera na hora da fala', async () => {
    prefetchVoice(['Unique prefetch sentence A', 'Unique prefetch sentence B'], 'en-US')
    await waitFor(() => expect(calls.filter(c => c.path === '/v1/speech/tts')).toHaveLength(2))
    const before = calls.filter(c => c.path === '/v1/speech/tts').length
    await say('Unique prefetch sentence A', 'en-US')
    expect(calls.filter(c => c.path === '/v1/speech/tts')).toHaveLength(before)
  })

  it('SmartMicControl permite alternar para teclado livre sem fichinhas e ativar modo Mãos-livres', async () => {
    const onTextSubmit = vi.fn()
    const onHandsFreeChange = vi.fn()
    render(
      <SmartMicControl
        warmMic={null}
        handsFree={false}
        onHandsFreeChange={onHandsFreeChange}
        onAudioSubmit={vi.fn()}
        onTextSubmit={onTextSubmit}
        placeholder="Digite a frase completa..."
      />,
    )
    fireEvent.click(screen.getByRole('button', { name: /Mãos-livres/i }))
    expect(onHandsFreeChange).toHaveBeenCalledWith(true)

    fireEvent.click(screen.getByRole('button', { name: /Digitar|Teclado/i }))
    const input = screen.getByPlaceholderText('Digite a frase completa...')
    fireEvent.change(input, { target: { value: "No, she isn't working today." } })
    fireEvent.submit(input.closest('form')!)
    expect(onTextSubmit).toHaveBeenCalledWith("No, she isn't working today.")
  })

  it('LanguagePage exibe Estudar agora proativo mesmo com 0 textos enviados', async () => {
    render(
      <MemoryRouter initialEntries={['/idiomas/en']}>
        <Routes>
          <Route path="/idiomas/:code" element={<LanguagePage />} />
          <Route path="/idiomas/:code/tutor" element={<p>tutor proativo aberto</p>} />
        </Routes>
      </MemoryRouter>,
    )
    const cta = await screen.findByRole('button', { name: /Estudar agora/i })
    expect(cta).toBeInTheDocument()
    fireEvent.click(cta)
    expect(await screen.findByText('tutor proativo aberto')).toBeInTheDocument()
  })

  it('StudyPage opera em Fluxo Único Limpo percorrendo Micro-Aula, Callan M2 (texto oculto + repetição obrigatória no erro), Ouvido Real, Conversa Viva e Imersão 45s->30s', async () => {
    render(
      <MemoryRouter initialEntries={['/idiomas/en/tutor']}>
        <Routes>
          <Route path="/idiomas/:code/tutor" element={<StudyPage />} />
        </Routes>
      </MemoryRouter>,
    )

    // 1. Micro-Aula Concreta + Callan Marcha 1
    expect(await screen.findByText('am / is / are')).toBeInTheDocument()
    expect(screen.getByText(/Nunca omita o sujeito em inglês/)).toBeInTheDocument()
    // Sem abas quebradas de contagem de cards
    expect(screen.queryByRole('tablist', { name: 'Etapas do estudo' })).toBeNull()

    // Experimenta Marcha 1 e conclui Micro-Aula
    fireEvent.click(screen.getByRole('button', { name: /Digitar|Teclado/i }))
    fireEvent.change(screen.getByPlaceholderText(/Digite a frase completa/i), { target: { value: "No, she isn't at home." } })
    fireEvent.click(screen.getByRole('button', { name: /Testar frase|Enviar/i }))
    const finishLesson = await screen.findByRole('button', { name: /Concluir ensino|Continuar/i })
    fireEvent.click(finishLesson)

    // 2. Callan Marcha 2: o irmão verb_be__2 foi enterrado na hora e o texto da pergunta de pres_cont fica oculto por padrão!
    expect(screen.queryByText('THIS SIBLING MUST BE BURIED')).toBeNull()
    expect(await screen.findByText(/Negativa/)).toBeInTheDocument()
    expect(screen.queryByText('Is she working at the office today?')).toBeNull()

    // Erra na 1ª tentativa -> exige 1 repetição imediata da frase natural antes de liberar Continuar!
    fireEvent.click(screen.getByRole('button', { name: /Digitar|Teclado/i }))
    fireEvent.change(screen.getByPlaceholderText(/Digite a frase completa/i), { target: { value: 'She not working' } })
    fireEvent.click(screen.getByRole('button', { name: /Enviar/i }))

    expect(await screen.findByText("No, she isn't working at the office today.")).toBeInTheDocument()
    expect(screen.queryByRole('button', { name: /^Continuar$/i })).toBeNull()

    // Faz a repetição Callan obrigatória da frase certa -> libera avanço!
    fireEvent.change(screen.getByPlaceholderText(/Repita a frase natural/i), { target: { value: "No, she isn't working at the office today." } })
    fireEvent.click(screen.getByRole('button', { name: /Confirmar repetição/i }))
    fireEvent.click(await screen.findByRole('button', { name: /^Continuar$/i }))

    // 3. Ouvido Real: ditado de fala conectada sem alternativas
    expect(await screen.findByRole('heading', { name: /Ouça a fala natural conectada/i })).toBeInTheDocument()
    fireEvent.change(screen.getByPlaceholderText(/Digite exatamente o que ouviu/i), { target: { value: "They aren't waiting outside anymore." } })
    fireEvent.click(screen.getByRole('button', { name: /Verificar ditado/i }))
    expect(await screen.findByText(/aren't.*cola em.*waiting/i)).toBeInTheDocument()
    fireEvent.click(screen.getByRole('button', { name: /^Continuar$/i }))

    // 4. Conversa Viva Multiturno
    expect(await screen.findByText('Hey! Where is everyone working today?')).toBeInTheDocument()
    fireEvent.change(screen.getByPlaceholderText(/Responda naturalmente/i), { target: { value: 'Everyone is working from home today.' } })
    fireEvent.click(screen.getByRole('button', { name: /Enviar turno/i }))
    expect(await screen.findByText(/Conversa fluida e natural/i)).toBeInTheDocument()
    expect(screen.getByText(/verb_be/)).toBeInTheDocument() // FIRe credit!
    fireEvent.click(screen.getByRole('button', { name: /^Continuar$/i }))

    // 5. Imersão i+1 + Fala Contínua 45s -> 30s
    expect(await screen.findByText('Chuva na estação')).toBeInTheDocument()
    fireEvent.click(screen.getByRole('button', { name: /Iniciar desafio 45 s/i }))
    fireEvent.click(screen.getByRole('button', { name: /Digitar|Teclado/i }))
    fireEvent.change(screen.getByPlaceholderText(/Reconte com suas palavras/i), { target: { value: 'Everyone is waiting inside the station because it is raining heavily.' } })
    fireEvent.click(screen.getByRole('button', { name: /Enviar rodada/i }))
    expect(await screen.findByText(/72 palavras\/min|72 WPM/i)).toBeInTheDocument()

    fireEvent.click(screen.getByRole('button', { name: /Iniciar rodada 30 s/i }))
    fireEvent.change(screen.getByPlaceholderText(/Reconte com suas palavras/i), { target: { value: 'Everyone is waiting inside the station because it is raining heavily.' } })
    fireEvent.click(screen.getByRole('button', { name: /Enviar rodada/i }))
    expect(await screen.findByText('+26 WPM')).toBeInTheDocument()

    await act(async () => {
      fireEvent.click(screen.getByRole('button', { name: /Concluir sessão|Continuar/i }))
    })
    expect(await screen.findByRole('heading', { name: /Meta do dia concluída|Sessão concluída/i })).toBeInTheDocument()
  })

  it('Phase 5 Convergence: LanguagePage sem slop textual, rotas /:textId /revisar /area unificadas no Fluxo Único e MicroLessonView Opção B sem Formas do verbo em estruturas', async () => {
    // 1. LanguagePage sem badge promocional "Tutor Proativo" nem parágrafos tutoriais verbosos
    const { unmount } = render(
      <MemoryRouter initialEntries={['/idiomas/en']}>
        <Routes>
          <Route path="/idiomas/:code" element={<LanguagePage />} />
        </Routes>
      </MemoryRouter>,
    )
    expect(await screen.findByRole('button', { name: /Estudar agora/i })).toBeInTheDocument()
    expect(screen.queryByText('Tutor Proativo')).toBeNull()
    expect(screen.queryByText(/Mesmo sem enviar textos, o Tutor ensina/i)).toBeNull()
    expect(screen.queryByText(/Estude palavras, phrasal verbs, expressões ou tópicos/i)).toBeNull()
    unmount()

    // 2. Rota direta de texto (/idiomas/en/t_song) entra no Fluxo Único do Tutor com ?textId=t_song (zero Pular Fundação / zero Montar frase) e oculta Formas do verbo em sistema_verbal!
    render(
      <MemoryRouter initialEntries={['/idiomas/en/t_song']}>
        <Routes>
          <Route path="/idiomas/:code/:textId" element={<StudyPage />} />
        </Routes>
      </MemoryRouter>,
    )
    expect(await screen.findByText('am / is / are')).toBeInTheDocument()
    expect(calls.some(c => c.path.includes('/v1/languages/en/tutor') && c.path.includes('textId=t_song'))).toBe(true)
    expect(screen.queryByRole('button', { name: /Pular Fundação/i })).toBeNull()
    expect(screen.queryByRole('tab', { name: /Montar frase/i })).toBeNull()
    expect(screen.queryByText('Formas do verbo')).toBeNull()
    // Verifica layout Opção B (matriz horizontal 3 colunas .lg-ml-optb-matrix)
    expect(document.querySelector('.lg-ml-optb-matrix')).not.toBeNull()
  })
})
