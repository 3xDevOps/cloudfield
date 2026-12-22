import { readFileSync } from 'node:fs'
import path from 'node:path'
import { fileURLToPath } from 'node:url'
import { act, render } from '@testing-library/react'
import type { ComponentProps } from 'react'
import { RouteLine } from '@/components/launch/route-line'

const sheet = readFileSync(path.join(path.dirname(fileURLToPath(import.meta.url)), '../../route-line.css'), 'utf8')

/** Reports every element at `size` once as it starts to watch it, as a browser does. */
function observeAt(size: { width: number; height: number }) {
  vi.stubGlobal('ResizeObserver', class {
    constructor(private readonly callback: ResizeObserverCallback) {}
    observe(target: Element) {
      this.callback([{ target, contentRect: size } as ResizeObserverEntry], this as unknown as ResizeObserver)
    }
    disconnect() {}
  })
  return vi.spyOn(Element.prototype, 'getBoundingClientRect').mockReturnValue({ left: 0, top: 0, ...size } as DOMRect)
}

/** Each frame asked for, to be run by the test. */
function frames() {
  const asked: FrameRequestCallback[] = []
  vi.stubGlobal('requestAnimationFrame', vi.fn((callback: FrameRequestCallback) => asked.push(callback)))
  vi.stubGlobal('cancelAnimationFrame', vi.fn())
  return asked
}

const mouse = (host: Element, x: number, y: number, pointerType = 'mouse') =>
  act(() => host.dispatchEvent(Object.assign(new MouseEvent('pointermove', { clientX: x, clientY: y }), { pointerType })))

/** The points a path moves and draws straight lines to. */
const points = (d: string) => [...d.matchAll(/[ML]([\d.]+) ([\d.]+)/g)].map(([, x, y]) => [Number(x), Number(y)])

function mount(props: Partial<ComponentProps<typeof RouteLine>> = {}) {
  const host = document.createElement('div')
  document.body.append(host)
  const view = render(<RouteLine stops={3} over={() => host} {...props} />)
  const line = view.container.querySelector('.route-line')!
  return { host, view, line, trace: line.querySelector('.route-trace')! }
}

afterEach(() => {
  vi.unstubAllGlobals()
  vi.restoreAllMocks()
  document.body.innerHTML = ''
})

it('draws a stop for each station and stays hidden from assistive technology', () => {
  const { line } = mount()
  expect(line.querySelectorAll('.route-stop')).toHaveLength(3)
  expect(line.getAttribute('aria-hidden')).toBe('true')
  expect(line.hasAttribute('data-enter')).toBe(false)
})

it('marks the entrance only when the page enters', () => {
  expect(mount({ enter: true }).line.hasAttribute('data-enter')).toBe(true)
})

it('runs across its drawing and turns up at the trailing end, or straight down when stacked', () => {
  observeAt({ width: 400, height: 64 })
  expect(mount().trace.getAttribute('d')).toBe('M0 32L367.5 32C385.2 32 399.5 17.7 399.5 0')
  observeAt({ width: 16, height: 300 })
  expect(mount().trace.getAttribute('d')).toBe('M8 0L8 300')
})

it('draws its last stretch twice, so the line brightens as it turns up under Launch', () => {
  observeAt({ width: 400, height: 64 })
  const { line, trace } = mount()
  expect(line.querySelector('.route-arrive')!.getAttribute('d')).toBe(trace.getAttribute('d'))
  expect(sheet).toMatch(/\.route-arrive \{\s*stroke-dasharray: 0 0\.8 1;/)
  // The drawing ends short of the block's trailing edge, under the middle of Launch.
  expect(sheet).toMatch(/width: calc\(100% \+ var\(--route-overhang\) - var\(--route-arrive\)\)/)
})

it('stacks the stations at any width on a touch screen, where a short line would fold words no tooltip can name', () => {
  expect(sheet).toMatch(/@custom-variant launch-stacked \{[^@]*@container chat \(width < [\d.]+em\) \{\s*@slot;\s*\}\s*@media \(pointer: coarse\) \{\s*@slot;/)
})

it('listens only for the pointer, and does nothing until the mouse moves', () => {
  const asked = frames()
  const host = document.createElement('div')
  const view = render(<div />)
  const onHost = vi.spyOn(host, 'addEventListener')
  const onWindow = vi.spyOn(window, 'addEventListener')
  const onDocument = vi.spyOn(document, 'addEventListener')
  view.rerender(<RouteLine stops={3} over={() => host} />)
  expect(onHost.mock.calls.map(([type]) => type).sort()).toEqual(['pointerleave', 'pointermove'])
  expect(onWindow).not.toHaveBeenCalled()
  expect(onDocument).not.toHaveBeenCalled()
  expect(asked).toHaveLength(0)
  mouse(host, 100, 60, 'touch')
  expect(asked).toHaveLength(0)
  mouse(host, 100, 60)
  mouse(host, 120, 60)
  expect(asked).toHaveLength(1)
})

it('bows toward the mouse near it, and glides back flat when it leaves', () => {
  observeAt({ width: 400, height: 64 })
  const asked = frames()
  const { host, trace } = mount()
  mouse(host, 200, 68)
  act(() => asked.shift()!(0))
  const bowed = points(trace.getAttribute('d')!)
  const under = bowed.find(([x]) => x === 200)![1]!
  expect(under - 32).toBeGreaterThan(3)
  expect(under - 32).toBeLessThanOrEqual(6)
  expect(Math.max(...bowed.map(([, y]) => y!))).toBe(under)
  expect(bowed.filter(([x]) => Math.abs(x! - 200) > 104).every(([, y]) => y === 32)).toBe(true)

  const glide = vi.spyOn(Element.prototype, 'animate')
  act(() => host.dispatchEvent(new MouseEvent('pointerleave')))
  expect(trace.getAttribute('d')).toBe('M0 32L367.5 32C385.2 32 399.5 17.7 399.5 0')
  const [from, to] = glide.mock.calls[glide.mock.contexts.indexOf(trace)]![0] as { d: string }[]
  const commands = (d: string) => d.replace(/[^MLC]/g, '')
  expect(commands(from!.d)).toBe(commands(to!.d))
  expect(points(to!.d).every(([, y]) => y === 32)).toBe(true)
})

it('reads its place once per visit and asks one frame per burst of moves, and again after a scroll or once the mouse leaves', () => {
  const reads = observeAt({ width: 400, height: 64 })
  const asked = frames()
  vi.spyOn(Date, 'now').mockReturnValue(0)
  const { host, line } = mount()
  const svg = line.querySelector('svg')!
  const placeReads = () => reads.mock.contexts.filter((context) => context === svg).length
  const burst = (y: number) => {
    for (let x = 100; x < 300; x += 20) mouse(host, x, y)
    expect(asked).toHaveLength(1)
    act(() => asked.shift()!(0))
  }
  for (const y of [60, 64, 70, 76]) burst(y)
  expect(placeReads()).toBe(1)
  act(() => window.dispatchEvent(new Event('scroll')))
  burst(60)
  burst(64)
  expect(placeReads()).toBe(2)
  act(() => host.dispatchEvent(new MouseEvent('pointerleave')))
  burst(60)
  expect(placeReads()).toBe(3)
  // The drawing's own box: a bow lays out the drawing alone, not the page.
  expect(sheet).toMatch(/\.route-drawing \{\s*position: absolute;\s*contain: strict;/)
})

it('reads its place again after the mouse pauses, as the options can move under a still pointer', () => {
  const reads = observeAt({ width: 400, height: 64 })
  const asked = frames()
  const now = vi.spyOn(Date, 'now').mockReturnValue(0)
  const { host, trace } = mount()
  mouse(host, 200, 68)
  act(() => asked.shift()!(0))
  const bowed = trace.getAttribute('d')
  // The sidebar folds while the pointer rests: the drawing moves sideways with no resize, scroll or pointerleave.
  reads.mockReturnValue({ left: 129, top: 0, width: 400, height: 64 } as DOMRect)
  now.mockReturnValue(1000)
  mouse(host, 329, 68)
  act(() => asked.shift()!(0))
  expect(trace.getAttribute('d')).toBe(bowed)
})

it('redraws nothing while the mouse moves out of the bow\'s reach, and lies flat once it moves out', () => {
  observeAt({ width: 400, height: 64 })
  const asked = frames()
  const { host, trace } = mount()
  const flat = trace.getAttribute('d')
  const writes = vi.spyOn(Element.prototype, 'setAttribute')
  mouse(host, 200, 32 + 104)
  act(() => asked.shift()!(0))
  expect(writes).not.toHaveBeenCalled()
  mouse(host, 200, 68)
  act(() => asked.shift()!(0))
  expect(trace.getAttribute('d')).not.toBe(flat)
  mouse(host, 220, 32 + 120)
  act(() => asked.shift()!(0))
  expect(trace.getAttribute('d')).toBe(flat)
  writes.mockClear()
  mouse(host, 240, 32 + 120)
  act(() => asked.shift()!(0))
  expect(writes).not.toHaveBeenCalled()
})

it('keeps the line still under reduced motion: no bow, and every animation is off', () => {
  observeAt({ width: 400, height: 64 })
  const asked = frames()
  vi.spyOn(window, 'matchMedia').mockImplementation((query) => ({ matches: query === '(prefers-reduced-motion: reduce)' }) as MediaQueryList)
  const { host, trace } = mount({ enter: true })
  mouse(host, 200, 68)
  expect(asked).toHaveLength(0)
  expect(trace.getAttribute('d')).toBe('M0 32L367.5 32C385.2 32 399.5 17.7 399.5 0')
  const start = sheet.indexOf('@media (prefers-reduced-motion: no-preference) {')
  let end = sheet.indexOf('{', start)
  for (let depth = 1; depth; ) depth += { '{': 1, '}': -1 }[sheet[++end]!] ?? 0
  const animations = [...sheet.matchAll(/\banimation:/g)].map((match) => match.index)
  expect(animations.length).toBeGreaterThan(0)
  expect(animations.every((at) => at > start && at < end)).toBe(true)
  expect(sheet).not.toMatch(/\binfinite\b/)
})

it('pops the stop of the station that changed, once per change', () => {
  const { view, line } = mount()
  const rings = () => [...line.querySelectorAll('.route-stop > span')]
  const marked = () => rings().map((ring) => ring.hasAttribute('data-changed'))
  expect(marked()).toEqual([false, false, false])
  view.rerender(<RouteLine stops={3} over={() => null} changed={{ index: 1, count: 1 }} />)
  expect(marked()).toEqual([false, true, false])
  const first = rings()[1]
  view.rerender(<RouteLine stops={3} over={() => null} changed={{ index: 1, count: 1 }} />)
  expect(rings()[1]).toBe(first)
  view.rerender(<RouteLine stops={3} over={() => null} changed={{ index: 1, count: 2 }} />)
  expect(rings()[1]).not.toBe(first)
  view.rerender(<RouteLine stops={3} over={() => null} changed={{ index: 2, count: 3 }} />)
  expect(marked()).toEqual([false, false, true])
})
