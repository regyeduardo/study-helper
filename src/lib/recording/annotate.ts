/**
 * Pure Flameshot-style screen annotation primitives, vector scaling (desktop overlay -> frame),
 * and HTML5 Canvas renderer. Runs 100% locally ($0 AI tokens).
 */

export type AnnotationTool = 'pen' | 'highlight' | 'arrow' | 'rect' | 'ellipse' | 'text' | 'number' | 'blur'

export interface Point {
  x: number
  y: number
}

export type AnnotationOp =
  | { kind: 'pen'; color: string; size: number; points: Point[] }
  | { kind: 'highlight'; color: string; size: number; points: Point[] }
  | { kind: 'arrow'; color: string; size: number; from: Point; to: Point }
  | { kind: 'rect'; color: string; size: number; from: Point; to: Point }
  | { kind: 'ellipse'; color: string; size: number; from: Point; to: Point }
  | { kind: 'blur'; from: Point; to: Point }
  | { kind: 'text'; color: string; size: number; at: Point; text: string }
  | { kind: 'number'; color: string; size: number; at: Point; value: number }

export const ANNOTATION_COLORS: { value: string; label: string }[] = [
  { value: '#ef4444', label: 'Vermelho' },
  { value: '#f59e0b', label: 'Amarelo' },
  { value: '#22c55e', label: 'Verde' },
  { value: '#3b82f6', label: 'Azul' },
  { value: '#a855f7', label: 'Roxo' },
  { value: '#ffffff', label: 'Branco' },
  { value: '#111827', label: 'Preto' },
]

export const STROKE_SIZES: { value: number; label: string }[] = [
  { value: 3, label: 'Fino' },
  { value: 6, label: 'Médio' },
  { value: 10, label: 'Grosso' },
]

export interface AnnotationHistory {
  ops: AnnotationOp[]
  undone: AnnotationOp[]
}

export const EMPTY_HISTORY: AnnotationHistory = { ops: [], undone: [] }

export function pushOp(history: AnnotationHistory, op: AnnotationOp): AnnotationHistory {
  return { ops: [...history.ops, op], undone: [] }
}

export function undoOp(history: AnnotationHistory): AnnotationHistory {
  if (!history.ops.length) return history
  const next = history.ops.slice(0, -1)
  const last = history.ops[history.ops.length - 1]
  return { ops: next, undone: [last, ...history.undone] }
}

export function redoOp(history: AnnotationHistory): AnnotationHistory {
  if (!history.undone.length) return history
  const [first, ...rest] = history.undone
  return { ops: [...history.ops, first], undone: rest }
}

export function clearOps(history: AnnotationHistory): AnnotationHistory {
  if (!history.ops.length) return history
  return { ops: [], undone: [] }
}

/** Next sequential Flameshot callout badge number (1, 2, 3…). */
export function nextCalloutNumber(ops: AnnotationOp[]): number {
  let max = 0
  for (const op of ops) {
    if (op.kind === 'number' && op.value > max) max = op.value
  }
  return max + 1
}

export function normalizeRect(from: Point, to: Point): { x: number; y: number; w: number; h: number } {
  const x = Math.min(from.x, to.x)
  const y = Math.min(from.y, to.y)
  return { x, y, w: Math.abs(to.x - from.x), h: Math.abs(to.y - from.y) }
}

/** Scales vector annotations from desktop overlay coordinates into captured frame coordinates. */
export function scaleOps(ops: AnnotationOp[], fromW: number, fromH: number, toW: number, toH: number): AnnotationOp[] {
  if (!fromW || !fromH || (fromW === toW && fromH === toH)) return ops
  const sx = toW / fromW
  const sy = toH / fromH
  const s = (sx + sy) / 2
  const pt = (p: Point): Point => ({ x: p.x * sx, y: p.y * sy })
  return ops.map(op => {
    switch (op.kind) {
      case 'pen':
      case 'highlight':
        return { ...op, size: op.size * s, points: op.points.map(pt) }
      case 'arrow':
      case 'rect':
      case 'ellipse':
        return { ...op, size: op.size * s, from: pt(op.from), to: pt(op.to) }
      case 'blur':
        return { ...op, from: pt(op.from), to: pt(op.to) }
      case 'text':
      case 'number':
        return { ...op, size: op.size * s, at: pt(op.at) }
    }
  })
}

function drawFreehand(ctx: CanvasRenderingContext2D, points: Point[], color: string, size: number, alpha: number) {
  if (!points.length) return
  ctx.save()
  ctx.globalAlpha = alpha
  ctx.strokeStyle = color
  ctx.fillStyle = color
  ctx.lineWidth = size
  ctx.lineCap = 'round'
  ctx.lineJoin = 'round'
  if (points.length === 1) {
    ctx.beginPath()
    ctx.arc(points[0].x, points[0].y, size / 2, 0, Math.PI * 2)
    ctx.fill()
    ctx.restore()
    return
  }
  ctx.beginPath()
  ctx.moveTo(points[0].x, points[0].y)
  for (let i = 1; i < points.length; i++) ctx.lineTo(points[i].x, points[i].y)
  ctx.stroke()
  ctx.restore()
}

function drawArrow(ctx: CanvasRenderingContext2D, from: Point, to: Point, color: string, size: number) {
  const dx = to.x - from.x
  const dy = to.y - from.y
  const length = Math.hypot(dx, dy)
  if (length < 2) return
  const angle = Math.atan2(dy, dx)
  const headLen = Math.max(14, size * 3.4)
  const spread = Math.PI / 6.5
  const shaftEndX = to.x - Math.cos(angle) * (headLen * 0.65)
  const shaftEndY = to.y - Math.sin(angle) * (headLen * 0.65)

  ctx.save()
  ctx.strokeStyle = color
  ctx.fillStyle = color
  ctx.lineWidth = size
  ctx.lineCap = 'round'
  ctx.beginPath()
  ctx.moveTo(from.x, from.y)
  ctx.lineTo(shaftEndX, shaftEndY)
  ctx.stroke()

  ctx.beginPath()
  ctx.moveTo(to.x, to.y)
  ctx.lineTo(to.x - headLen * Math.cos(angle - spread), to.y - headLen * Math.sin(angle - spread))
  ctx.lineTo(to.x - headLen * Math.cos(angle + spread), to.y - headLen * Math.sin(angle + spread))
  ctx.closePath()
  ctx.fill()
  ctx.restore()
}

function drawPixelate(ctx: CanvasRenderingContext2D, from: Point, to: Point, width: number, height: number) {
  const rect = normalizeRect(from, to)
  const x = Math.max(0, Math.floor(rect.x))
  const y = Math.max(0, Math.floor(rect.y))
  const w = Math.min(width - x, Math.ceil(rect.w))
  const h = Math.min(height - y, Math.ceil(rect.h))
  if (w < 4 || h < 4) return

  const block = Math.max(10, Math.round(Math.min(width, height) / 64))
  try {
    const img = ctx.getImageData(x, y, w, h)
    const data = img.data
    for (let py = 0; py < h; py += block) {
      for (let px = 0; px < w; px += block) {
        const bw = Math.min(block, w - px)
        const bh = Math.min(block, h - py)
        let r = 0
        let g = 0
        let b = 0
        let count = 0
        for (let yy = py; yy < py + bh; yy++) {
          for (let xx = px; xx < px + bw; xx++) {
            const idx = (yy * w + xx) * 4
            r += data[idx]
            g += data[idx + 1]
            b += data[idx + 2]
            count++
          }
        }
        ctx.fillStyle = `rgb(${Math.round(r / count)},${Math.round(g / count)},${Math.round(b / count)})`
        ctx.fillRect(x + px, y + py, bw, bh)
      }
    }
  } catch {
    ctx.save()
    ctx.fillStyle = 'rgba(15, 23, 42, 0.85)'
    ctx.fillRect(x, y, w, h)
    ctx.restore()
  }
}

function drawTextLabel(ctx: CanvasRenderingContext2D, at: Point, text: string, color: string, size: number) {
  const clean = text.trim()
  if (!clean) return
  const fontSize = Math.max(16, size * 4)
  ctx.save()
  ctx.font = `700 ${fontSize}px system-ui, -apple-system, BlinkMacSystemFont, "Segoe UI", sans-serif`
  ctx.textBaseline = 'top'
  const lines = clean.split('\n')
  const lineHeight = fontSize * 1.25
  const padX = 10
  const padY = 6
  const maxWidth = Math.max(...lines.map(line => ctx.measureText(line).width))
  const boxW = maxWidth + padX * 2
  const boxH = lines.length * lineHeight + padY * 2

  ctx.fillStyle = color === '#111827' ? 'rgba(255, 255, 255, 0.92)' : 'rgba(15, 23, 42, 0.82)'
  ctx.beginPath()
  if (typeof ctx.roundRect === 'function') ctx.roundRect(at.x - padX, at.y - padY, boxW, boxH, 8)
  else ctx.rect(at.x - padX, at.y - padY, boxW, boxH)
  ctx.fill()

  ctx.fillStyle = color
  lines.forEach((line, idx) => {
    ctx.fillText(line, at.x, at.y + idx * lineHeight)
  })
  ctx.restore()
}

function drawNumberPin(ctx: CanvasRenderingContext2D, at: Point, value: number, color: string, size: number) {
  const radius = Math.max(15, size * 3.2)
  ctx.save()
  ctx.beginPath()
  ctx.arc(at.x, at.y, radius, 0, Math.PI * 2)
  ctx.fillStyle = color
  ctx.fill()
  ctx.lineWidth = 2.5
  ctx.strokeStyle = color === '#ffffff' ? '#111827' : '#ffffff'
  ctx.stroke()

  ctx.fillStyle = color === '#ffffff' || color === '#f59e0b' ? '#111827' : '#ffffff'
  ctx.font = `700 ${Math.round(radius * 1.05)}px system-ui, -apple-system, sans-serif`
  ctx.textAlign = 'center'
  ctx.textBaseline = 'middle'
  ctx.fillText(String(value), at.x, at.y + 1)
  ctx.restore()
}

export function drawAnnotationOp(ctx: CanvasRenderingContext2D, op: AnnotationOp, width: number, height: number) {
  switch (op.kind) {
    case 'pen':
      drawFreehand(ctx, op.points, op.color, op.size, 1)
      break
    case 'highlight':
      drawFreehand(ctx, op.points, op.color, op.size * 3.4, 0.36)
      break
    case 'arrow':
      drawArrow(ctx, op.from, op.to, op.color, op.size)
      break
    case 'rect': {
      const r = normalizeRect(op.from, op.to)
      if (r.w < 2 && r.h < 2) return
      ctx.save()
      ctx.strokeStyle = op.color
      ctx.lineWidth = op.size
      ctx.lineJoin = 'round'
      ctx.strokeRect(r.x, r.y, r.w, r.h)
      ctx.restore()
      break
    }
    case 'ellipse': {
      const r = normalizeRect(op.from, op.to)
      if (r.w < 2 && r.h < 2) return
      ctx.save()
      ctx.strokeStyle = op.color
      ctx.lineWidth = op.size
      ctx.beginPath()
      ctx.ellipse(r.x + r.w / 2, r.y + r.h / 2, r.w / 2, r.h / 2, 0, 0, Math.PI * 2)
      ctx.stroke()
      ctx.restore()
      break
    }
    case 'blur':
      drawPixelate(ctx, op.from, op.to, width, height)
      break
    case 'text':
      drawTextLabel(ctx, op.at, op.text, op.color, op.size)
      break
    case 'number':
      drawNumberPin(ctx, op.at, op.value, op.color, op.size)
      break
  }
}

export function renderAnnotations(
  ctx: CanvasRenderingContext2D,
  base: CanvasImageSource | null,
  width: number,
  height: number,
  ops: AnnotationOp[],
  preview?: AnnotationOp | null,
) {
  ctx.clearRect(0, 0, width, height)
  if (base) {
    ctx.drawImage(base, 0, 0, width, height)
  } else {
    ctx.fillStyle = '#0f172a'
    ctx.fillRect(0, 0, width, height)
  }
  for (const op of ops) drawAnnotationOp(ctx, op, width, height)
  if (preview) drawAnnotationOp(ctx, preview, width, height)
}

export interface CapturedFrame {
  dataUrl: string
  width: number
  height: number
}

/** Captures the current displayed frame from a `<video>` element (for imported or recorded videos). */
export function captureVideoElementFrame(video: HTMLVideoElement, maxWidth = 1280): CapturedFrame | null {
  const rawW = video.videoWidth
  const rawH = video.videoHeight
  if (!rawW || !rawH) return null
  const scale = rawW > maxWidth ? maxWidth / rawW : 1
  const width = Math.max(1, Math.round(rawW * scale))
  const height = Math.max(1, Math.round(rawH * scale))
  const canvas = document.createElement('canvas')
  canvas.width = width
  canvas.height = height
  const ctx = canvas.getContext('2d')
  if (!ctx) return null
  try {
    ctx.drawImage(video, 0, 0, width, height)
    return { dataUrl: canvas.toDataURL('image/jpeg', 0.86), width, height }
  } catch {
    return null
  }
}

/** Grabs a clean frame from the active screen MediaStream (capped to `maxWidth` px wide). */
export async function captureStreamFrame(stream: MediaStream, maxWidth = 1280): Promise<CapturedFrame | null> {
  const track = stream.getVideoTracks()[0]
  if (!track || track.readyState === 'ended') return null

  const video = document.createElement('video')
  video.muted = true
  video.playsInline = true
  video.srcObject = stream

  try {
    await video.play().catch(() => undefined)
    if (video.readyState < 2) {
      await new Promise<void>(resolve => {
        const timer = window.setTimeout(resolve, 600)
        video.addEventListener(
          'loadeddata',
          () => {
            window.clearTimeout(timer)
            resolve()
          },
          { once: true },
        )
      })
    }
    const rawW = video.videoWidth || track.getSettings?.().width || 1280
    const rawH = video.videoHeight || track.getSettings?.().height || 720
    const scale = rawW > maxWidth ? maxWidth / rawW : 1
    const width = Math.max(1, Math.round(rawW * scale))
    const height = Math.max(1, Math.round(rawH * scale))
    const canvas = document.createElement('canvas')
    canvas.width = width
    canvas.height = height
    const ctx = canvas.getContext('2d')
    if (!ctx) return null
    ctx.drawImage(video, 0, 0, width, height)
    return { dataUrl: canvas.toDataURL('image/jpeg', 0.88), width, height }
  } catch {
    return null
  } finally {
    video.pause()
    video.srcObject = null
  }
}

/** Composites desktop overlay vector ops onto a clean live frame from the shared screen stream. */
export async function compositeOverlayOnStream(
  stream: MediaStream | null,
  ops: AnnotationOp[],
  overlayW: number,
  overlayH: number,
): Promise<string | null> {
  const frame = stream ? await captureStreamFrame(stream) : null
  const width = frame?.width ?? Math.min(1280, overlayW || 1280)
  const height = frame?.height ?? Math.min(720, overlayH || 720)
  const canvas = document.createElement('canvas')
  canvas.width = width
  canvas.height = height
  const ctx = canvas.getContext('2d')
  if (!ctx) return frame?.dataUrl ?? null

  const scaled = scaleOps(ops, overlayW, overlayH, width, height)
  if (!frame) {
    renderAnnotations(ctx, null, width, height, scaled)
    try {
      return canvas.toDataURL('image/jpeg', 0.86)
    } catch {
      return null
    }
  }

  return await new Promise<string | null>(resolve => {
    const img = new Image()
    img.onload = () => {
      renderAnnotations(ctx, img, width, height, scaled)
      try {
        resolve(canvas.toDataURL('image/jpeg', 0.86))
      } catch {
        resolve(frame.dataUrl)
      }
    }
    img.onerror = () => resolve(frame.dataUrl)
    img.src = frame.dataUrl
  })
}

/** Copies a data URL image to the browser clipboard as PNG (Chrome & Firefox). */
export async function copyDataUrlImage(dataUrl: string): Promise<boolean> {
  if (typeof navigator === 'undefined' || !navigator.clipboard?.write || typeof ClipboardItem === 'undefined') return false
  try {
    const res = await fetch(dataUrl)
    const blob = await res.blob()
    const pngBlob = blob.type === 'image/png' ? blob : await toPngBlob(dataUrl)
    if (!pngBlob) return false
    await navigator.clipboard.write([new ClipboardItem({ 'image/png': pngBlob })])
    return true
  } catch {
    return false
  }
}

function toPngBlob(dataUrl: string): Promise<Blob | null> {
  return new Promise(resolve => {
    const img = new Image()
    img.onload = () => {
      const canvas = document.createElement('canvas')
      canvas.width = img.naturalWidth || 1280
      canvas.height = img.naturalHeight || 720
      const ctx = canvas.getContext('2d')
      if (!ctx) return resolve(null)
      ctx.drawImage(img, 0, 0)
      canvas.toBlob(blob => resolve(blob), 'image/png')
    }
    img.onerror = () => resolve(null)
    img.src = dataUrl
  })
}

export function downloadDataUrl(dataUrl: string, filename: string): void {
  const a = document.createElement('a')
  a.href = dataUrl
  a.download = filename
  a.click()
}
