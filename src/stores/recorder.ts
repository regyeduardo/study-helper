import { create } from 'zustand'

import type { RecordingMark } from '@/types/domain'
import { newId } from '@/lib/ids'
import { compositeOverlayOnStream } from '@/lib/recording/annotate'
import { IntegrationLink, type IntegrationCapture, type IntegrationSourceChoice, type OverlayEvent } from '@/lib/recording/integration'
import { addLocalMedia } from '@/lib/recording/media-library'
import { type CaptureMode, type LiveCapture, MeetingRecorder, type RecordingResult, type StartOptions } from '@/lib/recording/recorder'
import { clockTime } from '@/lib/transcription/export'
import { useUiStore } from '@/stores/ui'

export type ResultPlace = 'window' | 'dialog'

interface RecorderState {
  active: boolean
  seconds: number
  mode: CaptureMode | null
  live: LiveCapture | null
  floating: Window | null
  result: RecordingResult | null
  resultPlace: ResultPlace
  error: string | null
  marks: RecordingMark[]
  /** Start timestamp (seconds) of an in-progress clip mark ("Iniciar trecho" -> "Finalizar trecho"). */
  activeClipStart: number | null
  /** Native desktop transparent overlay (`study-helper`) state. */
  overlayVisible: boolean
  overlayInteractive: boolean
  overlayBackend: string | null
  /** Most recent captured print for CleanShot-style quick copy/download handoff. */
  lastShot: RecordingMark | null
  mark(): void
  annotate(text: string): void
  annotateScreen(image: string, text?: string, at?: number): RecordingMark
  startClip(at?: number): void
  finishClip(text?: string, image?: string, endAt?: number): RecordingMark | null
  cancelClip(): void
  updateMark(mark: RecordingMark): void
  removeMark(id: string): void
  dismissLastShot(): void
  toggleDesktopOverlay(): Promise<'desktop' | 'fallback'>
  setDesktopOverlayInteractive(on: boolean): Promise<void>
  closeDesktopOverlay(): Promise<void>
  setScreen(on: boolean): Promise<void>
  switchScreen(): Promise<void>
  start(mode: CaptureMode, computerAudio?: string, options?: StartOptions): Promise<void>
  startIntegration(capture: IntegrationCapture, options?: StartOptions): Promise<void>
  /** Resolves once the file is closed (the result, or the error, is in the store). */
  finish(): Promise<void>
  /** Resolves once the file is gone. */
  cancel(): Promise<void>
  pause(): void
  resume(): void
  setEnabled(kind: 'microphone' | 'source', on: boolean): void
  switchMicrophone(id: string | null): Promise<void>
  switchComputerInput(choice: string): Promise<void>
  reshare(): Promise<void>
  switchIntegrationSource(choice: IntegrationSourceChoice): Promise<void>
  clearResult(): void
  reopen(result: RecordingResult): void
  openFloating(): Promise<boolean>
}

let recorder: MeetingRecorder | null = null
let destination: RecordingResult['destination'] = 'none'
let folderId: string | null = null
let overlayLink: IntegrationLink | null = null
let clipStartImage: string | null = null

function closeOverlayLink() {
  if (!overlayLink) return
  const link = overlayLink
  overlayLink = null
  link.onOverlayEvent = null
  void link.overlayHide().finally(() => link.close())
}

function createRecorder(set: (patch: Partial<RecorderState>) => void, get: () => RecorderState): MeetingRecorder {
  return new MeetingRecorder({
    onLive: live => set({ live }),
    onFloating: floating => set({ floating }),
    onTick: seconds => set({ seconds }),
    onFinished: result => {
      closeOverlayLink()
      // Auto-close any active clip mark cleanly at the end of the recording
      const activeClip = get().activeClipStart
      let finalMarks = get().marks
      if (activeClip !== null) {
        const end = Math.max(activeClip + 1, Math.round(result.durationSeconds))
        finalMarks = [
          ...finalMarks,
          { id: newId(), kind: 'clip', at: activeClip, endAt: end, text: '', ...(clipStartImage ? { image: clipStartImage } : {}) },
        ]
        clipStartImage = null
      }
      set({
        active: false,
        marks: finalMarks,
        activeClipStart: null,
        overlayVisible: false,
        overlayBackend: null,
        lastShot: null,
        result: { ...result, marks: finalMarks, destination, folderId },
        resultPlace: 'window',
        mode: null,
        live: null,
      })
      void addLocalMedia({
        storedName: result.storedName,
        name: result.file.name,
        mime: result.mime || result.file.type,
        durationSeconds: result.durationSeconds,
        size: result.file.size,
        createdAt: new Date().toISOString(),
        fileIds: [],
      })
    },
    onCancelled: () => {
      closeOverlayLink()
      clipStartImage = null
      set({ active: false, mode: null, live: null, floating: null, activeClipStart: null, overlayVisible: false, overlayBackend: null, lastShot: null })
      useUiStore.getState().toast('Gravação descartada')
    },
    onError: message => {
      closeOverlayLink()
      clipStartImage = null
      get().floating?.close()
      set({ active: false, error: message, mode: null, live: null, floating: null, activeClipStart: null, overlayVisible: false, overlayBackend: null, lastShot: null })
    },
  })
}

const failure = (error: unknown, fallback: string) => (error instanceof Error ? error.message : fallback)

export const useRecorderStore = create<RecorderState>((set, get) => ({
  active: false,
  seconds: 0,
  mode: null,
  live: null,
  floating: null,
  result: null,
  resultPlace: 'dialog',
  error: null,
  marks: [],
  activeClipStart: null,
  overlayVisible: false,
  overlayInteractive: true,
  overlayBackend: null,
  lastShot: null,

  mark: () => set({ marks: [...get().marks, { id: newId(), kind: 'mark', at: recorder?.position() ?? get().seconds, text: '' }] }),
  annotate: text => set({ marks: [...get().marks, { id: newId(), kind: 'note', at: recorder?.position() ?? get().seconds, text }] }),
  annotateScreen: (image, text = '', at) => {
    const clean = text.trim()
    const created: RecordingMark = {
      id: newId(),
      kind: clean ? 'note' : 'mark',
      at: at ?? recorder?.position() ?? get().seconds,
      text: clean,
      image,
    }
    set({ marks: [...get().marks, created], lastShot: created })
    return created
  },
  startClip: at => {
    const start = at ?? recorder?.position() ?? get().seconds
    clipStartImage = null
    set({ activeClipStart: start })
    if (overlayLink) void overlayLink.overlayClip(true).catch(() => undefined)
  },
  finishClip: (text = '', image, endAt) => {
    const start = get().activeClipStart
    if (start === null) return null
    const now = endAt ?? recorder?.position() ?? get().seconds
    const end = Math.max(start, now)
    const shot = image ?? clipStartImage ?? undefined
    clipStartImage = null
    const created: RecordingMark = {
      id: newId(),
      kind: 'clip',
      at: start,
      endAt: end,
      text: text.trim(),
      ...(shot ? { image: shot } : {}),
    }
    set({ marks: [...get().marks, created], activeClipStart: null, ...(shot ? { lastShot: created } : {}) })
    if (overlayLink) void overlayLink.overlayClip(false).catch(() => undefined)
    return created
  },
  cancelClip: () => {
    clipStartImage = null
    set({ activeClipStart: null })
    if (overlayLink) void overlayLink.overlayClip(false).catch(() => undefined)
  },
  updateMark: updated =>
    set({
      marks: get().marks.map(item => (item.id === updated.id ? updated : item)),
      lastShot: get().lastShot?.id === updated.id ? updated : get().lastShot,
    }),
  removeMark: id =>
    set({
      marks: get().marks.filter(item => item.id !== id),
      lastShot: get().lastShot?.id === id ? null : get().lastShot,
    }),
  dismissLastShot: () => set({ lastShot: null }),

  toggleDesktopOverlay: async () => {
    if (get().overlayVisible) {
      await get().closeDesktopOverlay()
      return 'desktop'
    }
    const link = await IntegrationLink.open(1200)
    if (!link) return 'fallback'
    const hello = await link.hello().catch(() => null)
    if (!hello || !hello.capabilities?.includes('overlay')) {
      link.close()
      return 'fallback'
    }

    const handleEvent = (event: OverlayEvent) => {
      if (event.event === 'state') {
        set({
          overlayVisible: event.visible,
          overlayInteractive: event.interactive,
          overlayBackend: event.backend || get().overlayBackend,
        })
        if (!event.visible) {
          closeOverlayLink()
        }
        return
      }
      const stream = get().live?.preview ?? null
      const at = recorder?.position() ?? get().seconds
      if (event.event === 'capture_image') {
        void compositeOverlayOnStream(stream, event.ops, event.width, event.height).then(img => {
          if (!img) return
          get().annotateScreen(img, '', at)
          useUiStore.getState().toast(`Print marcado em ${clockTime(at)}`)
        })
        return
      }
      if (event.event === 'clip_start') {
        get().startClip(at)
        void compositeOverlayOnStream(stream, event.ops, event.width, event.height).then(img => {
          if (img) clipStartImage = img
        })
        useUiStore.getState().toast(`Trecho iniciado em ${clockTime(at)}`)
        return
      }
      if (event.event === 'clip_end') {
        void compositeOverlayOnStream(stream, event.ops, event.width, event.height).then(img => {
          const saved = get().finishClip('', img ?? undefined, at)
          if (saved) useUiStore.getState().toast(`Trecho salvo: ${clockTime(saved.at)} – ${clockTime(saved.endAt ?? saved.at)}`)
        })
      }
    }

    link.onOverlayEvent = handleEvent
    try {
      const reply = await link.overlayShow(true)
      overlayLink = link
      set({ overlayVisible: reply.visible, overlayInteractive: reply.interactive, overlayBackend: reply.backend })
      if (get().activeClipStart !== null) void link.overlayClip(true).catch(() => undefined)
      return 'desktop'
    } catch {
      link.close()
      return 'fallback'
    }
  },
  setDesktopOverlayInteractive: async on => {
    set({ overlayInteractive: on })
    if (overlayLink) {
      await overlayLink.overlayMode(on).catch(() => undefined)
    }
  },
  closeDesktopOverlay: async () => {
    closeOverlayLink()
    set({ overlayVisible: false, overlayBackend: null })
  },

  setScreen: async on => {
    await recorder?.setScreen(on)
  },
  switchScreen: async () => {
    await recorder?.switchScreen()
  },

  start: async (mode, computerAudio, options) => {
    closeOverlayLink()
    clipStartImage = null
    set({ error: null, seconds: 0, result: null, live: null, marks: [], activeClipStart: null, overlayVisible: false, overlayBackend: null, lastShot: null })
    recorder = createRecorder(set, get)
    destination = options?.destination ?? 'none'
    folderId = options?.folderId ?? null
    try {
      await recorder.start(mode, computerAudio, options)
      set({ active: true, mode })
    } catch (error) {
      set({ active: false, mode: null, live: null, error: failure(error, 'O navegador não deixou gravar.') })
      throw error
    }
  },
  startIntegration: async (capture, options) => {
    closeOverlayLink()
    clipStartImage = null
    set({ error: null, seconds: 0, result: null, live: null, marks: [], activeClipStart: null, overlayVisible: false, overlayBackend: null, lastShot: null })
    recorder = createRecorder(set, get)
    destination = options?.destination ?? 'none'
    folderId = options?.folderId ?? null
    try {
      await recorder.startIntegration(capture, options)
      set({ active: true, mode: 'integration' })
    } catch (error) {
      set({ active: false, mode: null, live: null, error: failure(error, 'Não deu para gravar pela integração.') })
      throw error
    }
  },
  finish: async () => {
    closeOverlayLink()
    await recorder?.finish()
  },
  cancel: async () => {
    closeOverlayLink()
    await recorder?.cancel()
  },
  pause: () => recorder?.pause(),
  resume: () => recorder?.resume(),
  setEnabled: (kind, on) => recorder?.setEnabled(kind, on),
  switchMicrophone: async id => {
    await recorder?.switchMicrophone(id)
  },
  switchComputerInput: async choice => {
    await recorder?.switchComputerInput(choice)
  },
  reshare: async () => {
    await recorder?.reshare()
  },
  switchIntegrationSource: async choice => {
    await recorder?.switchIntegrationSource(choice)
  },
  clearResult: () => {
    get().floating?.close()
    set({ result: null, floating: null })
  },
  reopen: result => set({ result, resultPlace: 'dialog' }),
  openFloating: async () => (recorder ? recorder.openFloating() : false),
}))
