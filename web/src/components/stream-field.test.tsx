import { act, cleanup, render, waitFor } from '@testing-library/react'
import { StreamField, type FieldLeave } from '@/components/stream-field'
import { serve, type FromHost, type ToHost } from '@/lib/stream-host'

/** A canvas context that draws nothing, and counts the regions it is clipped to for painting. */
function context(canvas: { width: number; height: number }) {
  const state: Record<string | symbol, unknown> & { clips: number } = { canvas, globalAlpha: 1, lineWidth: 1, clips: 0 }
  return new Proxy(state, {
    get: (target, key) => (key === 'clip' ? () => target.clips++ : key in target ? target[key] : () => ({ addColorStop() {} })),
    set(target, key, value) {
      target[key] = value
      return true
    },
  }) as unknown as OffscreenCanvasRenderingContext2D & { clips: number }
}

class FakeOffscreen {
  ctx?: ReturnType<typeof context>
  constructor(public width = 300, public height = 150) {}
  getContext() {
    return (this.ctx ??= context(this))
  }
}

/** The drawing worker, run in this thread; what it is sent is kept in `sent`. */
class FakeWorker {
  static sent: ToHost[] = []
  static terminated = 0
  onmessage: ((event: MessageEvent<FromHost>) => void) | null = null
  private readonly handle = serve((message) => queueMicrotask(() => this.onmessage?.({ data: message } as MessageEvent<FromHost>)))
  postMessage(message: ToHost) {
    FakeWorker.sent.push(message)
    this.handle(message)
  }
  terminate() {
    FakeWorker.terminated++
  }
}

/** Like a browser's, it reports each element once as it starts to watch it. */
class Observer {
  static disconnected = 0
  constructor(private readonly callback: ResizeObserverCallback) {}
  observe(target: Element) {
    this.callback([{ target } as ResizeObserverEntry], this as unknown as ResizeObserver)
  }
  unobserve() {}
  disconnect() {
    Observer.disconnected++
  }
}

const own = { left: 0, top: 0, right: 1440, bottom: 900, width: 1440, height: 900, x: 0, y: 0 } as DOMRect
const docked = { left: 380, top: 722, right: 1060, bottom: 858, width: 680, height: 136, x: 380, y: 722 } as DOMRect

beforeEach(() => {
  FakeWorker.sent = []
  FakeWorker.terminated = 0
  Observer.disconnected = 0
  vi.stubGlobal('ResizeObserver', Observer)
  vi.stubGlobal('Worker', FakeWorker)
  vi.stubGlobal('OffscreenCanvas', FakeOffscreen)
  Object.defineProperty(HTMLCanvasElement.prototype, 'transferControlToOffscreen', { configurable: true, value: () => new FakeOffscreen() })
  vi.spyOn(HTMLElement.prototype, 'clientWidth', 'get').mockReturnValue(1440)
  vi.spyOn(HTMLElement.prototype, 'clientHeight', 'get').mockReturnValue(900)
  vi.spyOn(Element.prototype, 'getBoundingClientRect').mockImplementation(function (this: Element) {
    return this.matches('[data-box]') ? docked : own
  })
})

afterEach(() => {
  cleanup()
  delete (HTMLCanvasElement.prototype as Partial<HTMLCanvasElement>).transferControlToOffscreen
  vi.restoreAllMocks()
  vi.unstubAllGlobals()
})

function Card({ enter, leave, onGone }: { enter?: boolean; leave?: FieldLeave; onGone: () => void }) {
  return (
    <div style={{ position: 'relative', isolation: 'isolate' }}>
      <StreamField around={() => document.querySelector<HTMLElement>('[data-box]')} strength="full" enter={enter} leave={leave} onGone={onGone} />
      <div data-box />
    </div>
  )
}

async function rested(onGone: () => void) {
  const view = render(<Card onGone={onGone} />)
  const field = document.querySelector<HTMLElement>('[data-slot=stream-field]')!
  await waitFor(() => expect(field.dataset.ready).toBeDefined(), { timeout: 10_000 })
  // The rest drawing is a grid of tiles, handed to the worker with the motion canvas.
  expect(field.querySelectorAll('.stream-field-rest > canvas').length).toBe(15)
  expect(FakeWorker.sent.find((m) => m.type === 'tiles')).toMatchObject({ tiles: { length: 15 } })
  return { view, field }
}

describe('the stream field', () => {
  it('rests in tiles drawn by the worker, then surges off downstream when asked, carried as it goes', async () => {
    const onGone = vi.fn()
    const { view, field } = await rested(onGone)
    const carried = vi.spyOn(field, 'animate')
    view.rerender(<Card leave="surge" onGone={onGone} />)
    await waitFor(() => expect(onGone).toHaveBeenCalledTimes(1))
    expect(FakeWorker.sent.at(-1)).toMatchObject({ type: 'leave', leave: 'surge' })
    expect(carried.mock.calls.some(([frames]) => JSON.stringify(frames).includes('140px'))).toBe(true)
  })

  it('measures a comb or a ripple once, from its own rectangle, as it starts to leave', async () => {
    const rows = { top: 40, pitch: 20, count: 10, left: 16, right: 600, text: {} }
    const makers = [
      (at: (rect: DOMRect) => void) => ({ comb: (rect: DOMRect) => (at(rect), rows) }),
      (at: (rect: DOMRect) => void) => ({ ripple: (rect: DOMRect) => (at(rect), [400, 790] as [number, number]) }),
    ]
    for (const make of makers) {
      const onGone = vi.fn()
      const measured = vi.fn()
      const { view } = await rested(onGone)
      const leave = make(measured)
      view.rerender(<Card leave={leave} onGone={onGone} />)
      view.rerender(<Card leave={leave} onGone={onGone} />)
      await waitFor(() => expect(onGone).toHaveBeenCalledTimes(1))
      expect(measured).toHaveBeenCalledTimes(1)
      expect(measured).toHaveBeenCalledWith(own)
      expect(FakeWorker.sent.filter((m) => m.type === 'leave')).toHaveLength(1)
      cleanup()
      FakeWorker.sent = []
    }
  })

  it('is centred on the box as it lies unscrolled', async () => {
    render(
      <div>
        <StreamField around={() => document.querySelector<HTMLElement>('[data-box]')} strength="full" />
        <div data-scroller ref={(el) => { if (el) el.scrollTop = 120 }}><div data-box /></div>
      </div>,
    )
    await waitFor(() => expect(document.querySelector<HTMLElement>('[data-slot=stream-field]')!.dataset.ready).toBeDefined(), { timeout: 10_000 })
    // The worker rehearses once after its first field rests, and needs the canvas until then.
    await act(() => new Promise((resolve) => setTimeout(resolve)))
    const laid = FakeWorker.sent.find((m) => m.type === 'layout')!
    expect(laid).toMatchObject({ layout: { cy: docked.top + docked.height / 2 + 120 } })
  })

  it('passes a mouse pointer on to the worker, in its own pixels', async () => {
    const { field } = await rested(() => {})
    act(() => field.parentElement!.dispatchEvent(Object.assign(new MouseEvent('pointermove', { clientX: 300, clientY: 200 }), { pointerType: 'mouse' })))
    expect(FakeWorker.sent.at(-1)).toMatchObject({ type: 'point', x: 300, y: 200, on: true })
  })

  it('fades in when its rest drawing is ready, also when it does not enter', async () => {
    const played = vi.spyOn(Element.prototype, 'animate')
    const { field } = await rested(() => {})
    expect(played.mock.contexts.some((el, i) => el === field && JSON.stringify(played.mock.calls[i]![0]) === JSON.stringify([{ opacity: 0 }, { opacity: 1 }]))).toBe(true)
  })

  it('blooms its light in from nothing as the current is released', async () => {
    document.documentElement.style.setProperty('--duration-field-enter', '820ms')
    const played = vi.spyOn(Element.prototype, 'animate')
    render(<Card enter onGone={() => {}} />)
    const glow = document.querySelector('.stream-field-light')
    await waitFor(() => expect(played.mock.contexts).toContain(glow), { timeout: 10_000 })
    const frames = played.mock.calls[played.mock.contexts.indexOf(glow)]![0] as Keyframe[]
    expect(frames).toEqual([expect.objectContaining({ opacity: 0, offset: 0 })])
    document.documentElement.style.removeProperty('--duration-field-enter')
  })

  it('paints every tile, also those handed over while the lines are still being traced', async () => {
    const posted: FromHost[] = []
    const handle = serve((message) => posted.push(message))
    const layout = (cols: number): ToHost => ({
      type: 'layout', id: 1, count: cols * 3, enter: false, ms: 0,
      layout: { width: cols * 300, height: 900, cx: cols * 150, cy: 790, box: { width: 680, height: 136 }, colours: ['', '', '', '', ''], lift: 0, level: 0.24, density: 1, cols },
    })
    const first = Array.from({ length: 9 }, () => new FakeOffscreen())
    const more = Array.from({ length: 3 }, () => new FakeOffscreen())
    handle({ type: 'add', id: 1, motion: new FakeOffscreen() as unknown as OffscreenCanvas })
    handle({ type: 'tiles', id: 1, tiles: first as unknown as OffscreenCanvas[] })
    handle(layout(3))
    handle({ type: 'tiles', id: 1, tiles: more as unknown as OffscreenCanvas[] })
    handle(layout(4))
    await waitFor(() => expect(posted).toContainEqual({ type: 'rest', id: 1 }), { timeout: 10_000 })
    expect([...first, ...more].map((tile) => tile.ctx!.clips > 0)).toEqual(Array(12).fill(true))
    handle({ type: 'remove', id: 1 })
  })

  it('removes its listeners and observers, and the worker stops with the last field', async () => {
    const { view, field } = await rested(() => {})
    const removed = vi.spyOn(field.parentElement!, 'removeEventListener')
    act(() => view.unmount())
    expect(Observer.disconnected).toBe(1)
    expect(removed.mock.calls.map(([type]) => type).sort()).toEqual(['pointerenter', 'pointerleave', 'pointermove'])
    expect(FakeWorker.sent.at(-1)).toMatchObject({ type: 'remove' })
    expect(FakeWorker.terminated).toBe(1)
  })
})
