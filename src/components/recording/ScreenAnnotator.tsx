import { type PointerEvent as ReactPointerEvent, type WheelEvent as ReactWheelEvent, useCallback, useEffect, useRef, useState } from 'react'
import { createPortal } from 'react-dom'

import { Icon } from '@/components/ui/Icon'
import {
  ANNOTATION_COLORS,
  type AnnotationHistory,
  type AnnotationOp,
  type AnnotationTool,
  type CapturedFrame,
  captureStreamFrame,
  clearOps,
  copyDataUrlImage,
  downloadDataUrl,
  EMPTY_HISTORY,
  nextCalloutNumber,
  type Point,
  pushOp,
  redoOp,
  renderAnnotations,
  STROKE_SIZES,
  undoOp,
} from '@/lib/recording/annotate'
import { INTEGRATION_DOWNLOADS, integrationOsOf } from '@/lib/recording/integration'
import { clockTime } from '@/lib/transcription/export'
import { useUiStore } from '@/stores/ui'
import '@/styles/screen-annotator.css'

const TOOLS: { id: AnnotationTool; label: string; keyHint: string; svg: string }[] = [
  { id: 'rect', label: 'Retângulo', keyHint: 'R', svg: '<rect x="4" y="5" width="16" height="14" rx="1.5"/>' },
  { id: 'arrow', label: 'Seta', keyHint: 'A', svg: '<path d="M5 19 19 5M11 5h8v8"/>' },
  { id: 'ellipse', label: 'Círculo', keyHint: 'E', svg: '<ellipse cx="12" cy="12" rx="8" ry="6"/>' },
  { id: 'pen', label: 'Caneta', keyHint: 'P', svg: '<path d="M4 20h4L19 9l-4-4L4 16z"/>' },
  { id: 'highlight', label: 'Marca-texto', keyHint: 'H', svg: '<path d="m14 4 6 6-9 9H5v-6z"/><path d="M4 20h16"/>' },
  { id: 'text', label: 'Texto', keyHint: 'T', svg: '<path d="M5 6h14M12 6v13M9 19h6"/>' },
  { id: 'number', label: 'Contador', keyHint: 'N', svg: '<circle cx="12" cy="12" r="8"/><path d="M11 9.5 12.5 8v8"/>' },
  { id: 'blur', label: 'Censurar', keyHint: 'B', svg: '<rect x="4" y="4" width="16" height="16" rx="2"/><path d="M9 4v16M15 4v16M4 9h16M4 15h16"/>' },
]

export interface ScreenAnnotatorProps {
  /** Live screen capture stream (when opened during recording fallback). */
  stream?: MediaStream | null
  /** Initial pre-captured frame (used for MediaMarksEditor video frames or tests). */
  initialFrame?: CapturedFrame | null
  /** Timestamp in seconds of the recording or video. */
  capturedAt: number
  /** Show hint to install `study-helper` desktop for native overlay over shared windows. */
  showDesktopHint?: boolean
  onSave(imageDataUrl: string, caption: string, at: number): void
  onClose(): void
}

export function ScreenAnnotator({ stream = null, initialFrame = null, capturedAt, showDesktopHint = false, onSave, onClose }: ScreenAnnotatorProps) {
  const toast = useUiStore(state => state.toast)
  const canvasRef = useRef<HTMLCanvasElement>(null)
  const baseImageRef = useRef<HTMLImageElement | null>(null)
  const [frame, setFrame] = useState<CapturedFrame | null>(initialFrame)
  const [capturing, setCapturing] = useState(!initialFrame && Boolean(stream))
  const [tool, setTool] = useState<AnnotationTool>('rect')
  const [color, setColor] = useState<string>(ANNOTATION_COLORS[0].value)
  const [sizeIdx, setSizeIdx] = useState<number>(1)
  const [history, setHistory] = useState<AnnotationHistory>(EMPTY_HISTORY)
  const [draft, setDraft] = useState<AnnotationOp | null>(null)
  const [caption, setCaption] = useState('')
  const [textInput, setTextInput] = useState<{ canvas: Point; leftPct: number; topPct: number; value: string } | null>(null)
  const [stamp, setStamp] = useState(capturedAt)

  const size = STROKE_SIZES[sizeIdx]?.value ?? STROKE_SIZES[1].value
  const os = integrationOsOf()

  const grab = useCallback(
    async (updateTime: boolean) => {
      if (!stream) {
        setCapturing(false)
        return
      }
      setCapturing(true)
      const next = await captureStreamFrame(stream)
      if (next) {
        setFrame(next)
        if (updateTime) setStamp(capturedAt)
      }
      setCapturing(false)
    },
    [stream, capturedAt],
  )

  useEffect(() => {
    if (!initialFrame && stream) void grab(false)
  }, [initialFrame, stream, grab])

  const redraw = useCallback((ops: AnnotationOp[], preview: AnnotationOp | null) => {
    const canvas = canvasRef.current
    if (!canvas) return
    const ctx = canvas.getContext('2d')
    if (!ctx) return
    renderAnnotations(ctx, baseImageRef.current, canvas.width, canvas.height, ops, preview)
  }, [])

  useEffect(() => {
    if (!frame) {
      baseImageRef.current = null
      redraw(history.ops, draft)
      return
    }
    const img = new Image()
    img.onload = () => {
      baseImageRef.current = img
      redraw(history.ops, draft)
    }
    img.src = frame.dataUrl
  }, [frame]) // eslint-disable-line react-hooks/exhaustive-deps

  useEffect(() => {
    redraw(history.ops, draft)
  }, [history.ops, draft, redraw])

  useEffect(() => {
    const onKey = (event: KeyboardEvent) => {
      if (event.key === 'Escape') {
        if (textInput) {
          event.stopPropagation()
          setTextInput(null)
          return
        }
        onClose()
        return
      }
      const target = event.target as HTMLElement | null
      const typing = Boolean(target?.closest?.('input, textarea, select'))
      if ((event.ctrlKey || event.metaKey) && !typing) {
        const lower = event.key.toLowerCase()
        if (lower === 'z' && !event.shiftKey) {
          event.preventDefault()
          setHistory(undoOp)
        } else if (lower === 'y' || (lower === 'z' && event.shiftKey)) {
          event.preventDefault()
          setHistory(redoOp)
        }
        return
      }
      if (!typing && !event.ctrlKey && !event.metaKey && !event.altKey) {
        const match = TOOLS.find(item => item.keyHint.toLowerCase() === event.key.toLowerCase())
        if (match) {
          event.preventDefault()
          setTool(match.id)
        }
      }
    }
    window.addEventListener('keydown', onKey)
    return () => window.removeEventListener('keydown', onKey)
  }, [onClose, textInput])

  const pointFromEvent = (event: ReactPointerEvent<HTMLCanvasElement>): { canvas: Point; leftPct: number; topPct: number } => {
    const el = canvasRef.current!
    const rect = el.getBoundingClientRect()
    const relX = rect.width > 0 ? Math.max(0, Math.min(1, (event.clientX - rect.left) / rect.width)) : 0
    const relY = rect.height > 0 ? Math.max(0, Math.min(1, (event.clientY - rect.top) / rect.height)) : 0
    return { canvas: { x: relX * el.width, y: relY * el.height }, leftPct: relX * 100, topPct: relY * 100 }
  }

  const commitText = () => {
    if (!textInput) return
    const value = textInput.value.trim()
    if (value) setHistory(current => pushOp(current, { kind: 'text', color, size, at: textInput.canvas, text: value }))
    setTextInput(null)
  }

  const onPointerDown = (event: ReactPointerEvent<HTMLCanvasElement>) => {
    if (event.button !== 0 && event.pointerType === 'mouse') return
    const pos = pointFromEvent(event)
    if (textInput) commitText()

    if (tool === 'text') {
      setTextInput({ canvas: pos.canvas, leftPct: pos.leftPct, topPct: pos.topPct, value: '' })
      return
    }
    if (tool === 'number') {
      setHistory(current => pushOp(current, { kind: 'number', color, size, at: pos.canvas, value: nextCalloutNumber(current.ops) }))
      return
    }
    event.currentTarget.setPointerCapture?.(event.pointerId)
    if (tool === 'pen' || tool === 'highlight') setDraft({ kind: tool, color, size, points: [pos.canvas] })
    else if (tool === 'blur') setDraft({ kind: 'blur', from: pos.canvas, to: pos.canvas })
    else setDraft({ kind: tool, color, size, from: pos.canvas, to: pos.canvas })
  }

  const onPointerMove = (event: ReactPointerEvent<HTMLCanvasElement>) => {
    if (!draft) return
    const pos = pointFromEvent(event).canvas
    if (draft.kind === 'pen' || draft.kind === 'highlight') setDraft({ ...draft, points: [...draft.points, pos] })
    else if (draft.kind === 'rect' || draft.kind === 'ellipse' || draft.kind === 'arrow' || draft.kind === 'blur') setDraft({ ...draft, to: pos })
  }

  const onPointerUp = (event: ReactPointerEvent<HTMLCanvasElement>) => {
    if (!draft) return
    event.currentTarget.releasePointerCapture?.(event.pointerId)
    const finished = draft
    setDraft(null)
    setHistory(current => pushOp(current, finished))
  }

  const onWheel = (event: ReactWheelEvent<HTMLCanvasElement>) => {
    if (Math.abs(event.deltaY) < 4) return
    setSizeIdx(cur => Math.max(0, Math.min(STROKE_SIZES.length - 1, cur + (event.deltaY < 0 ? 1 : -1))))
  }

  const exportDataUrl = (mime: 'image/jpeg' | 'image/png', quality = 0.85): string => {
    const canvas = canvasRef.current
    if (!canvas) return frame?.dataUrl ?? ''
    try {
      return canvas.toDataURL(mime, quality) || frame?.dataUrl || ''
    } catch {
      return frame?.dataUrl ?? ''
    }
  }

  const handleDownload = () => {
    const url = exportDataUrl('image/png')
    if (!url) return
    downloadDataUrl(url, `print-${clockTime(stamp).replace(/:/g, '-')}.png`)
    toast('Print baixado em PNG.')
  }

  const handleCopy = async () => {
    const url = exportDataUrl('image/png')
    const ok = url ? await copyDataUrlImage(url) : false
    toast(ok ? 'Print copiado para a área de transferência.' : 'Não deu para copiar a imagem. Use Baixar PNG.')
  }

  const handleSave = () => {
    if (textInput?.value.trim()) {
      const extra: AnnotationOp = { kind: 'text', color, size, at: textInput.canvas, text: textInput.value.trim() }
      redraw([...history.ops, extra], null)
    }
    const url = exportDataUrl('image/jpeg', 0.85)
    onSave(url, caption.trim(), stamp)
    onClose()
  }

  const width = frame?.width ?? 1280
  const height = frame?.height ?? 720

  const dialog = (
    <div className="sa-backdrop" role="presentation" onClick={event => event.target === event.currentTarget && onClose()}>
      <div className="sa-dialog" role="dialog" aria-modal="true" aria-label="Anotar print da tela">
        <div className="sa-head">
          <div className="sa-title">
            <h2>Print e marcações</h2>
            <span className="sa-time">{clockTime(stamp)}</span>
          </div>
          <div className="sa-head-acts">
            {stream && (
              <button type="button" className="btn quiet" disabled={capturing} onClick={() => void grab(true)}>
                <Icon name="sync" />
                {capturing ? 'Capturando…' : 'Novo quadro'}
              </button>
            )}
            <button type="button" className="ibtn" aria-label="Fechar" onClick={onClose}>
              <Icon name="x" />
            </button>
          </div>
        </div>

        {showDesktopHint && os && (
          <div className="sa-install-hint">
            <span>Para desenhar direto por cima da tela compartilhada sem sair na gravação, abra o app desktop Study Helper.</span>
            <a href={INTEGRATION_DOWNLOADS[os]} target="_blank" rel="noreferrer">
              Baixar Study Helper ({os === 'windows' ? 'Windows' : 'Linux'})
            </a>
          </div>
        )}

        <div className="sa-toolbar" role="toolbar" aria-label="Ferramentas de marcação">
          <div className="sa-group" role="group" aria-label="Ferramentas">
            {TOOLS.map(item => (
              <button key={item.id} type="button" className="sa-tool" aria-pressed={tool === item.id} title={`${item.label} (${item.keyHint})`} onClick={() => setTool(item.id)}>
                <svg viewBox="0 0 24 24" aria-hidden="true" dangerouslySetInnerHTML={{ __html: item.svg }} />
                <span className="sa-tool-lbl">{item.label}</span>
              </button>
            ))}
          </div>
          <span className="sa-sep" aria-hidden="true" />
          <div className="sa-colors" role="group" aria-label="Cor">
            {ANNOTATION_COLORS.map(item => (
              <button key={item.value} type="button" className="sa-color" aria-label={item.label} aria-pressed={color === item.value} title={item.label} style={{ background: item.value }} onClick={() => setColor(item.value)} />
            ))}
          </div>
          <span className="sa-sep" aria-hidden="true" />
          <div className="sa-sizes" role="group" aria-label="Espessura (ou use o scroll)">
            {STROKE_SIZES.map((item, idx) => (
              <button key={item.value} type="button" className="sa-size" aria-pressed={sizeIdx === idx} onClick={() => setSizeIdx(idx)}>
                {item.label}
              </button>
            ))}
          </div>
          <span className="sa-sep" aria-hidden="true" />
          <div className="sa-group">
            <button type="button" className="btn quiet" disabled={!history.ops.length} title="Desfazer (Ctrl+Z)" onClick={() => setHistory(undoOp)}>
              <Icon name="undo" />
              Desfazer
            </button>
            <button type="button" className="btn quiet" disabled={!history.undone.length} title="Refazer (Ctrl+Y)" onClick={() => setHistory(redoOp)}>
              Refazer
            </button>
            <button type="button" className="btn quiet" disabled={!history.ops.length} onClick={() => setHistory(clearOps)}>
              Limpar
            </button>
          </div>
        </div>

        <div className="sa-stage">
          <div className="sa-canvas-wrap">
            <canvas
              ref={canvasRef}
              width={width}
              height={height}
              aria-label="Tela capturada para marcação"
              className={`sa-canvas${tool === 'text' ? ' text-tool' : tool === 'number' ? ' number-tool' : ''}`}
              onPointerDown={onPointerDown}
              onPointerMove={onPointerMove}
              onPointerUp={onPointerUp}
              onWheel={onWheel}
            />
            {textInput && (
              <div className="sa-text-pop" style={{ left: `${textInput.leftPct}%`, top: `${textInput.topPct}%` }}>
                <input
                  type="text"
                  aria-label="Texto na imagem"
                  placeholder="Escreva e aperte Enter"
                  autoFocus
                  value={textInput.value}
                  onChange={event => setTextInput(cur => (cur ? { ...cur, value: event.target.value } : null))}
                  onKeyDown={event => {
                    if (event.key === 'Enter') commitText()
                    if (event.key === 'Escape') {
                      event.stopPropagation()
                      setTextInput(null)
                    }
                  }}
                />
                <button type="button" className="btn primary" onClick={commitText}>
                  OK
                </button>
              </div>
            )}
          </div>
        </div>

        <div className="sa-foot">
          <input
            type="text"
            className="input sa-caption"
            aria-label="Legenda da marcação"
            placeholder="Legenda ou anotação deste print (opcional)"
            value={caption}
            onChange={event => setCaption(event.target.value)}
            onKeyDown={event => {
              if (event.key === 'Enter') handleSave()
            }}
          />
          <div className="sa-foot-acts">
            <button type="button" className="btn quiet" onClick={() => void handleCopy()}>
              Copiar
            </button>
            <button type="button" className="btn quiet" onClick={handleDownload}>
              <Icon name="download" />
              Baixar PNG
            </button>
            <button type="button" className="btn primary" onClick={handleSave}>
              <Icon name="check" />
              Salvar marcação
            </button>
          </div>
        </div>
      </div>
    </div>
  )

  return createPortal(dialog, document.body)
}
