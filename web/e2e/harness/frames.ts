// Records every compositor frame around one interaction and finds the frames
// that flicker. A press may change what it changes, but between the frame
// before it and the settled frame after it, pixels that end where they began
// must hold still, and a region that changes must not pass through blank.

import { createRequire } from 'node:module'

import type { Locator, Page } from '@playwright/test'

interface Image {
  width: number
  height: number
  data: Buffer
}

const { PNG } = createRequire(import.meta.url)('playwright-core/lib/utilsBundle') as {
  PNG: { sync: { read(png: Buffer): Image } }
}

interface Rect {
  x: number
  y: number
  width: number
  height: number
}

export interface FrameProblem {
  /** The in-between frame, counted from the frame before the press. */
  frame: number
  /** `unstable`: pixels equal before and after changed here; `blank`: most of the changing region shows the page's background. */
  rule: 'unstable' | 'blank'
  /** Pixels that broke the rule, at the frame's scale. */
  pixels: number
  /** Where they are, in CSS pixels. */
  box: Rect
}

export interface FrameReport {
  /** PNG frames: the one before the press, each frame in between, and the settled one last. */
  frames: Buffer[]
  problems: FrameProblem[]
}

export interface WatchOptions {
  /** The control the press lands on; its own press scale and hover fill are not a flicker. */
  pressed?: Locator
  /** Selectors of elements that animate on purpose through the press, such as a gliding panel. */
  moving?: string[]
  /** How long the page gets to settle after the press, in milliseconds. */
  settle?: number
}

/** A channel may differ this much and still be the same colour, for anti-aliasing and dithering. */
const tolerance = 16
/** Fewer changed pixels than this is a caret blink or a glyph's edge, not a flicker. */
const minPixels = 80
/** A blank frame shows background over this share of the changing region... */
const blankShare = 0.5
/** ...and over this much more of it than either end frame shows. */
const blankGain = 0.2

/**
 * Runs `act` while the browser's screencast records every frame, then checks
 * each frame between the one before and the settled one.
 */
export async function watchFrames(page: Page, act: () => Promise<unknown>, options: WatchOptions = {}): Promise<FrameReport> {
  const viewport = page.viewportSize()
  if (!viewport) throw new Error('watchFrames needs a fixed viewport')
  const cdp = await page.context().newCDPSession(page)
  const frames: Buffer[] = []
  cdp.on('Page.screencastFrame', (frame) => {
    frames.push(Buffer.from(frame.data, 'base64'))
    cdp.send('Page.screencastFrameAck', { sessionId: frame.sessionId }).catch(() => {})
  })
  const ignored: Rect[] = []
  const pressedBox = async () => {
    const box = await options.pressed?.boundingBox({ timeout: 2000 }).catch(() => null)
    if (box) ignored.push(box)
  }
  try {
    await pressedBox()
    const start = await movingRects(page, options.moving ?? [])
    const backgrounds = await surfaceColours(page)
    await cdp.send('Page.startScreencast', { format: 'png', everyNthFrame: 1, maxWidth: viewport.width, maxHeight: viewport.height })
    await page.waitForTimeout(250)
    for (let tries = 0; frames.length === 0 && tries < 10; tries++) {
      // A still page sends no frame until something paints; a dot too faint to see makes one.
      await page.evaluate(() => {
        const dot = Object.assign(document.createElement('div'), { style: 'position:fixed;left:0;top:0;width:1px;height:1px;background:#000;opacity:0.004;pointer-events:none' })
        document.body.append(dot)
        requestAnimationFrame(() => requestAnimationFrame(() => dot.remove()))
      })
      await page.waitForTimeout(200)
    }
    if (frames.length === 0) throw new Error('the screencast sent no first frame')
    const first = frames.length - 1
    await act()
    await page.waitForTimeout(options.settle ?? 1500)
    await cdp.send('Page.stopScreencast')
    await pressedBox()
    const end = await movingRects(page, options.moving ?? [])
    // A selection indicator glides across everything between where it was and where it lands.
    const glides = start.glides.map((a, i) => {
      const b = end.glides[i] ?? a
      const x = Math.min(a.x, b.x), y = Math.min(a.y, b.y)
      return { x, y, width: Math.max(a.x + a.width, b.x + b.width) - x, height: Math.max(a.y + a.height, b.y + b.height) - y }
    })
    ignored.push(...start.boxes, ...end.boxes, ...glides)
    backgrounds.push(...(await surfaceColours(page)))
    const kept = frames.slice(first)
    return { frames: kept, problems: findProblems(kept.map((png) => PNG.sync.read(png)), viewport.width, ignored, backgrounds) }
  } finally {
    await cdp.detach().catch(() => {})
  }
}

/** Boxes of what moves on purpose: live loops and the listed selectors; and where each selection indicator is. */
function movingRects(page: Page, selectors: string[]): Promise<{ boxes: Rect[]; glides: Rect[] }> {
  return page.evaluate((selectors) => {
    const grown = (b: Rect) => ({ x: b.x - 2, y: b.y - 2, width: b.width + 4, height: b.height + 4 })
    const boxes: DOMRect[] = []
    for (const animation of document.getAnimations()) {
      const effect = animation.effect as KeyframeEffect | null
      if (animation.playState === 'running' && effect?.target && effect.getTiming().iterations === Infinity) {
        // A loop that moves by transform sweeps its parent, past where its own box is now: the live shimmer's band
        // over a live value (motion.md:237-240) and the Working mark's tiles (motion.md:257-261).
        for (const el of [effect.target, effect.target.parentElement]) if (el) boxes.push(el.getBoundingClientRect())
      }
    }
    // A listed element moves with its shadow, which reaches past its box.
    const shadowed: Rect[] = []
    for (const selector of selectors) {
      for (const el of document.querySelectorAll(selector)) {
        const b = el.getBoundingClientRect()
        const reach = Math.max(0, ...getComputedStyle(el).boxShadow.split(/,(?![^(]*\))/).map((shadow) =>
          (shadow.replace(/[a-z-]+\([^)]*\)/g, '').match(/-?[\d.]+px/g) ?? []).map((n) => Math.abs(parseFloat(n))).reduce((sum, n) => sum + n, 0)))
        if (b.width > 0 && b.height > 0) shadowed.push({ x: b.x - reach, y: b.y - reach, width: b.width + 2 * reach, height: b.height + 2 * reach })
      }
    }
    const glides = [...document.querySelectorAll('[data-slot=sliding-indicator]')].map((el) => grown(el.getBoundingClientRect()))
    return { boxes: [...boxes.filter((b) => b.width > 0 && b.height > 0).map(grown), ...shadowed.map(grown)], glides }
  }, selectors)
}

/** The fills of surfaces that cover a large part of the window: what a blank frame shows. */
function surfaceColours(page: Page): Promise<number[][]> {
  return page.evaluate(() => {
    const area = innerWidth * innerHeight
    const canvas = document.createElement('canvas').getContext('2d', { willReadFrequently: true })!
    const seen = new Map<string, number[]>()
    for (const el of [document.documentElement, ...document.body.querySelectorAll('*')]) {
      const fill = getComputedStyle(el).backgroundColor
      if (seen.has(fill)) continue
      const box = el.getBoundingClientRect()
      if (el !== document.documentElement && box.width * box.height < area * 0.02) continue
      canvas.clearRect(0, 0, 1, 1)
      canvas.fillStyle = fill
      canvas.fillRect(0, 0, 1, 1)
      const [r, g, b, a] = canvas.getImageData(0, 0, 1, 1).data
      if (a === 255) seen.set(fill, [r, g, b])
    }
    return [...seen.values()]
  })
}

function findProblems(images: Image[], cssWidth: number, ignored: Rect[], backgrounds: number[][]): FrameProblem[] {
  const before = images[0]
  const after = images.at(-1)!
  const { width, height } = before
  const scale = width / cssWidth
  const skip = new Uint8Array(width * height)
  for (const r of ignored) {
    for (let y = Math.max(0, Math.floor(r.y * scale)); y < Math.min(height, Math.ceil((r.y + r.height) * scale)); y++) {
      skip.fill(1, y * width + Math.max(0, Math.floor(r.x * scale)), y * width + Math.min(width, Math.ceil((r.x + r.width) * scale)))
    }
  }
  const same = (a: Image, b: Image, i: number) =>
    Math.abs(a.data[i] - b.data[i]) <= tolerance && Math.abs(a.data[i + 1] - b.data[i + 1]) <= tolerance && Math.abs(a.data[i + 2] - b.data[i + 2]) <= tolerance
  const blank = (img: Image, i: number) =>
    backgrounds.some(([r, g, b]) => Math.abs(img.data[i] - r) <= 6 && Math.abs(img.data[i + 1] - g) <= 6 && Math.abs(img.data[i + 2] - b) <= 6)
  const stable: number[] = []
  const changing: number[] = []
  for (let p = 0; p < width * height; p++) {
    if (skip[p]) continue
    ;(same(before, after, p * 4) ? stable : changing).push(p)
  }
  const blankShareOf = (img: Image) => changing.filter((p) => blank(img, p * 4)).length / changing.length
  const ends = changing.length >= minPixels ? Math.max(blankShareOf(before), blankShareOf(after)) : 1
  const problems: FrameProblem[] = []
  const boxOf = (pixels: number[]): Rect => {
    let x0 = width, y0 = height, x1 = 0, y1 = 0
    for (const p of pixels) {
      const x = p % width, y = Math.floor(p / width)
      x0 = Math.min(x0, x); y0 = Math.min(y0, y); x1 = Math.max(x1, x); y1 = Math.max(y1, y)
    }
    return { x: Math.round(x0 / scale), y: Math.round(y0 / scale), width: Math.round((x1 - x0 + 1) / scale), height: Math.round((y1 - y0 + 1) / scale) }
  }
  for (let f = 1; f < images.length - 1; f++) {
    const frame = images[f]
    if (frame.width !== width || frame.height !== height) continue
    const moved = stable.filter((p) => !same(before, frame, p * 4))
    if (moved.length >= minPixels) problems.push({ frame: f, rule: 'unstable', pixels: moved.length, box: boxOf(moved) })
    if (changing.length < minPixels) continue
    const share = blankShareOf(frame)
    if (share > blankShare && share - ends > blankGain) {
      problems.push({ frame: f, rule: 'blank', pixels: Math.round(share * changing.length), box: boxOf(changing.filter((p) => blank(frame, p * 4))) })
    }
  }
  return problems
}
