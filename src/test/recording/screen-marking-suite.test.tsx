import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { fireEvent, render, screen, within } from '@testing-library/react'

import type { RecordingMark } from '@/types/domain'
import { RecordingWindow } from '@/components/dialogs/RecordDialogs'
import { MarkList } from '@/components/reader/Markers'
import { MarksTimeline } from '@/components/reader/MarksTimeline'
import { MediaMarksEditor } from '@/components/recording/MediaMarksEditor'
import { ScreenAnnotator } from '@/components/recording/ScreenAnnotator'
import {
  clearOps,
  EMPTY_HISTORY,
  nextCalloutNumber,
  pushOp,
  redoOp,
  scaleOps,
  undoOp,
} from '@/lib/recording/annotate'
import type { LiveCapture } from '@/lib/recording/recorder'
import { useRecorderStore } from '@/stores/recorder'

const SAMPLE_IMG = 'data:image/jpeg;base64,/9j/4AAQSkZJRg=='

const LIVE: LiveCapture = {
  preview: null,
  meters: { microphone: null, computer: null },
  computerAudio: 'som da aba',
  hasMicrophone: true,
  hasSource: true,
  microphoneOn: true,
  sourceOn: true,
  microphoneId: null,
  sourceChoice: 'display',
  paused: false,
  screenOn: true,
}

const initialRecorder = useRecorderStore.getState()

beforeEach(() => {
  useRecorderStore.setState(
    {
      ...initialRecorder,
      active: false,
      seconds: 0,
      mode: null,
      live: null,
      floating: null,
      result: null,
      error: null,
      marks: [],
      activeClipStart: null,
      overlayVisible: false,
      overlayInteractive: true,
      overlayBackend: null,
      lastShot: null,
    },
    true,
  )
})

afterEach(() => {
  vi.restoreAllMocks()
})

describe('annotate.ts — primitivas Flameshot e escala desktop -> vídeo', () => {
  it('gerencia histórico de desfazer/refazer/limpar e numeração sequencial', () => {
    let hist = EMPTY_HISTORY
    hist = pushOp(hist, { kind: 'rect', color: '#ef4444', size: 6, from: { x: 10, y: 10 }, to: { x: 100, y: 80 } })
    hist = pushOp(hist, { kind: 'number', color: '#3b82f6', size: 6, at: { x: 40, y: 40 }, value: nextCalloutNumber(hist.ops) })
    expect(hist.ops).toHaveLength(2)
    expect(nextCalloutNumber(hist.ops)).toBe(2)

    hist = undoOp(hist)
    expect(hist.ops).toHaveLength(1)
    expect(hist.undone).toHaveLength(1)

    hist = redoOp(hist)
    expect(hist.ops).toHaveLength(2)

    hist = clearOps(hist)
    expect(hist.ops).toHaveLength(0)
  })

  it('escala coordenadas vetoriais do overlay desktop para a resolução do frame gravado', () => {
    const scaled = scaleOps(
      [
        { kind: 'arrow', color: '#ef4444', size: 6, from: { x: 960, y: 540 }, to: { x: 1920, y: 1080 } },
        { kind: 'text', color: '#ffffff', size: 6, at: { x: 480, y: 270 }, text: 'Ponto A' },
      ],
      1920,
      1080,
      1280,
      720,
    )
    expect(scaled[0]).toMatchObject({ kind: 'arrow', from: { x: 640, y: 360 }, to: { x: 1280, y: 720 } })
    expect(scaled[1]).toMatchObject({ kind: 'text', at: { x: 320, y: 180 }, text: 'Ponto A' })
  })
})

describe('RecordingWindow — marcações de trechos, prints e visualizador ao vivo', () => {
  it('permite iniciar e finalizar um trecho e visualizar prints e trechos ao vivo durante a gravação', async () => {
    useRecorderStore.setState({ active: true, seconds: 15, mode: 'screen', live: LIVE })
    render(<RecordingWindow />)

    // Keeps the 6 original tile buttons intact
    expect(screen.getAllByRole('button').filter(b => b.classList.contains('tile'))).toHaveLength(6)

    // Start a clip mark at 00:15
    fireEvent.click(screen.getByRole('button', { name: 'Iniciar trecho' }))
    expect(useRecorderStore.getState().activeClipStart).toBe(15)

    // Advance recording time to 00:42 and finish clip
    useRecorderStore.setState({ seconds: 42 })
    fireEvent.click(screen.getByRole('button', { name: /Fim trecho/ }))
    const marks = useRecorderStore.getState().marks
    expect(marks).toHaveLength(1)
    expect(marks[0]).toMatchObject({ kind: 'clip', at: 15, endAt: 42 })

    // Also add an annotated screenshot mark
    useRecorderStore.getState().annotateScreen(SAMPLE_IMG, 'Tabela de custos', 50)

    // Open LiveMarksDrawer to inspect marks exactly as they are during recording
    fireEvent.click(screen.getByRole('button', { name: /Marcações/ }))
    const drawer = screen.getByRole('dialog', { name: 'Marcações desta gravação' })
    expect(within(drawer).getByText('Trecho 00:15 – 00:42')).toBeInTheDocument()
    expect(within(drawer).getByDisplayValue('Tabela de custos')).toBeInTheDocument()
    expect(within(drawer).getByRole('button', { name: 'Ampliar print de 00:50' })).toBeInTheDocument()
  })
})

describe('ScreenAnnotator — estúdio Flameshot local', () => {
  it('alterna ferramentas por atalho de tecla única e salva print com legenda', () => {
    const onSave = vi.fn()
    const onClose = vi.fn()
    render(<ScreenAnnotator initialFrame={{ dataUrl: SAMPLE_IMG, width: 640, height: 360 }} capturedAt={85} onSave={onSave} onClose={onClose} />)

    fireEvent.keyDown(window, { key: 'a' })
    expect(screen.getByRole('button', { name: 'Seta' })).toHaveAttribute('aria-pressed', 'true')

    fireEvent.keyDown(window, { key: 'n' })
    expect(screen.getByRole('button', { name: 'Contador' })).toHaveAttribute('aria-pressed', 'true')

    fireEvent.change(screen.getByLabelText('Legenda da marcação'), { target: { value: 'Fluxo principal' } })
    fireEvent.click(screen.getByRole('button', { name: 'Salvar marcação' }))

    expect(onSave).toHaveBeenCalledWith(expect.any(String), 'Fluxo principal', 85)
    expect(onClose).toHaveBeenCalledOnce()
  })
})

describe('Editor de marcações para mídia externa + Timeline + MarkList', () => {
  it('cria trecho [início – fim] em mídia externa sem Ata nem transcrição e renderiza na timeline e na lista', () => {
    const onSaveMarks = vi.fn()
    const media = { url: 'blob:video-externo', available: true, video: true, request: async () => undefined }
    const initial: RecordingMark[] = [{ id: 'm1', kind: 'note', at: 12, text: 'Slide 1', image: SAMPLE_IMG }]

    const { unmount } = render(
      <MediaMarksEditor title="Aula externa.mp4" media={media} durationHint={120} marks={initial} onSaveMarks={onSaveMarks} onClose={vi.fn()} />,
    )

    expect(screen.getByRole('dialog', { name: 'Editor de marcações: Aula externa.mp4' })).toBeInTheDocument()
    expect(screen.getByDisplayValue('Slide 1')).toBeInTheDocument()

    // Start clip at 00:00, advance +5s, finish clip
    fireEvent.click(screen.getByRole('button', { name: 'Iniciar trecho' }))
    fireEvent.click(screen.getByRole('button', { name: '+5 s' }))
    fireEvent.change(screen.getByLabelText('Legenda do trecho'), { target: { value: 'Explicação chave' } })
    fireEvent.click(screen.getByRole('button', { name: /Finalizar trecho/ }))

    expect(onSaveMarks).toHaveBeenCalledTimes(1)
    const saved = onSaveMarks.mock.calls[0][0] as RecordingMark[]
    expect(saved).toHaveLength(2)
    expect(saved[0]).toMatchObject({ kind: 'clip', at: 0, endAt: 5, text: 'Explicação chave' })
    unmount()

    // Verify Timeline & MarkList render both clip range and screenshot thumbnail cleanly
    const onSeek = vi.fn()
    render(
      <>
        <MarksTimeline marks={saved} duration={120} onSeek={onSeek} />
        <MarkList marks={saved} onPlay={onSeek} />
      </>,
    )
    expect(screen.getByRole('button', { name: /Trecho 00:00 – 00:05: Explicação chave/ })).toBeInTheDocument()
    fireEvent.click(screen.getByRole('button', { name: 'Ver print de 00:12' }))
    expect(screen.getByRole('dialog', { name: 'Slide 1' })).toBeInTheDocument()
  })
})
