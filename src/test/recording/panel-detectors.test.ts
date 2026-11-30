import { describe, expect, it } from 'vitest'
import {
  DEFAULT_HYSTERESIS_MS,
  MAX_BOXES,
  detectCanvasDiffRegions,
  detectContourRegions,
  detectHybridRegions,
  stabilizeBoxes,
} from '../../../scripts/bench-recording-panel/detectors/core.js'

function makeFrame(width: number, height: number, draw?: (buf: Uint8ClampedArray) => void): Uint8ClampedArray {
  const buf = new Uint8ClampedArray(width * height * 4)
  for (let i = 0; i < buf.length; i += 4) {
    buf[i] = 24
    buf[i + 1] = 28
    buf[i + 2] = 36
    buf[i + 3] = 255
  }
  draw?.(buf)
  return buf
}

function paintRect(buf: Uint8ClampedArray, width: number, x0: number, y0: number, w: number, h: number, rgb: [number, number, number]) {
  for (let y = y0; y < y0 + h; y++) {
    for (let x = x0; x < x0 + w; x++) {
      const idx = (y * width + x) * 4
      buf[idx] = rgb[0]
      buf[idx + 1] = rgb[1]
      buf[idx + 2] = rgb[2]
    }
  }
}

describe('Spec 010 US5a (T051): recording panel detector hysteresis, cap & speaker detection', () => {
  it('enforces hysteresis >= 1500 ms and caps simultaneous markers at 6', () => {
    const raw = Array.from({ length: 10 }, (_, i) => ({
      x: (i % 5) * 0.18,
      y: Math.floor(i / 5) * 0.45,
      w: 0.15,
      h: 0.35,
      kind: 'region',
      score: 10 - i,
    }))
    // At t=0ms: nothing should be stable yet (prevents flicker on transient scroll)
    const step0 = stabilizeBoxes(raw, [], 0, DEFAULT_HYSTERESIS_MS)
    expect(step0.stable).toHaveLength(0)

    // At t=1000ms: still below 1500ms hysteresis
    const step1 = stabilizeBoxes(raw, step0.tracks, 1000, DEFAULT_HYSTERESIS_MS)
    expect(step1.stable).toHaveLength(0)

    // At t=1600ms: stabilized and strictly capped at MAX_BOXES (6)
    const step2 = stabilizeBoxes(raw, step1.tracks, 1600, DEFAULT_HYSTERESIS_MS)
    expect(step2.stable).toHaveLength(MAX_BOXES)
  })

  it('Candidate A & C detect active speaker highlight tile and suppress full-screen scroll bursts', () => {
    const W = 320
    const H = 180
    const base = makeFrame(W, H)
    const speakerFrame = makeFrame(W, H, buf => {
      // Bright blue active speaker border/tile at top-left quadrant
      paintRect(buf, W, 16, 16, 120, 72, [20, 120, 250])
    })

    const r0 = detectCanvasDiffRegions(base, speakerFrame, W, H, [], 0)
    const r1 = detectCanvasDiffRegions(base, speakerFrame, W, H, r0.tracks, 1700)
    expect(r1.stable.length).toBeGreaterThanOrEqual(1)
    expect(r1.stable[0].kind).toBe('speaker')

    // Full-screen scroll burst (everything white/gray changed) must NOT spawn spurious diff boxes
    const scrolled = makeFrame(W, H, buf => {
      paintRect(buf, W, 0, 0, W, H, [220, 220, 220])
    })
    const burst = detectCanvasDiffRegions(base, scrolled, W, H, [], 0)
    expect(burst.tracks).toHaveLength(0)
  })

  it('Candidate B (contours) and Candidate C (hybrid) detect static slide/table boxes', () => {
    const W = 320
    const H = 180
    const slide = makeFrame(W, H, buf => {
      paintRect(buf, W, 20, 20, 120, 100, [245, 245, 245])
      paintRect(buf, W, 170, 30, 120, 100, [235, 240, 250])
    })
    const b0 = detectContourRegions(slide, W, H, [], 0)
    const b1 = detectContourRegions(slide, W, H, b0.tracks, 1700)
    expect(b1.stable.length).toBeGreaterThanOrEqual(1)

    const c0 = detectHybridRegions(slide, slide, W, H, [], 0)
    const c1 = detectHybridRegions(slide, slide, W, H, c0.tracks, 1700)
    expect(c1.stable.length).toBeGreaterThanOrEqual(1)
  })
})
