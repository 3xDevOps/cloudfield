import { act, renderHook } from '@testing-library/react'
import { beginLeave, chooseWay, endLeave, fieldLeave, next, useLanding, useLaunchLeave, type Leave } from '@/components/launch/launch-leave'

const rows = () => ({ top: 10, pitch: 20, count: 4, left: 0, right: 600, text: {} })

describe('the hand-off states', () => {
  it('holds the page from an accepted launch until its session is claimed, then ends', () => {
    const handing = next(null, { type: 'accepted', runID: 'run-1' })
    expect(handing).toEqual({ runID: 'run-1', phase: 'handing' })
    const leaving = next(handing, { type: 'claimed', way: 'chat' })
    expect(leaving).toEqual({ runID: 'run-1', phase: 'leaving', way: 'chat', rows: undefined })
    expect(next(leaving, { type: 'ended' })).toBeNull()
  })

  it('claims a session once, and nothing without a launch', () => {
    const leaving: Leave = { runID: 'run-1', phase: 'leaving', way: 'terminal' }
    expect(next(leaving, { type: 'claimed', way: 'plain' })).toBe(leaving)
    expect(next(null, { type: 'claimed', way: 'chat' })).toBeNull()
  })

  it('lets a second launch replace one still leaving', () => {
    const leaving: Leave = { runID: 'run-1', phase: 'leaving', way: 'chat' }
    expect(next(leaving, { type: 'accepted', runID: 'run-2' })).toEqual({ runID: 'run-2', phase: 'handing' })
  })
})

describe('the way a session takes over', () => {
  const none = { card: false, composer: false, loaded: false, rows: false }
  const chat = { card: true, composer: true, loaded: true, rows: false }
  const terminal = { card: true, composer: false, loaded: false, rows: true }

  it('waits for a chat session\'s box and its first message or overview', () => {
    expect(chooseWay('acp', false, none, false)).toBeNull()
    expect(chooseWay('acp', false, { ...chat, loaded: false }, false)).toBeNull()
    expect(chooseWay('acp', false, chat, false)).toBe('chat')
  })

  it('waits for a terminal session\'s rows, and any other session\'s card', () => {
    expect(chooseWay('tui', false, { ...terminal, rows: false }, false)).toBeNull()
    expect(chooseWay('tui', false, terminal, false)).toBe('terminal')
    expect(chooseWay('headless', false, none, false)).toBeNull()
    expect(chooseWay('headless', false, { ...none, card: true }, false)).toBe('plain')
  })

  it('fades the page under reduced motion, once the session shows', () => {
    expect(chooseWay('acp', true, { ...chat, loaded: false }, false)).toBeNull()
    expect(chooseWay('acp', true, chat, false)).toBe('plain')
    expect(chooseWay('tui', true, terminal, false)).toBe('plain')
  })

  it('takes over with what shows once the wait runs out, and fades the page when nothing does', () => {
    expect(chooseWay('acp', false, { ...chat, loaded: false }, true)).toBe('chat')
    expect(chooseWay('acp', false, none, true)).toBe('plain')
    expect(chooseWay('tui', false, none, true)).toBe('plain')
  })
})

describe('the field as the page leaves', () => {
  it('surges for a chat, combs for a terminal, and goes with the page otherwise', () => {
    expect(fieldLeave(null)).toBeUndefined()
    expect(fieldLeave({ runID: 'run-1', phase: 'handing' })).toBeUndefined()
    expect(fieldLeave({ runID: 'run-1', phase: 'leaving', way: 'chat' })).toBe('surge')
    const comb = fieldLeave({ runID: 'run-1', phase: 'leaving', way: 'terminal', rows })
    expect(comb).toEqual({ comb: rows })
    expect(fieldLeave({ runID: 'run-1', phase: 'leaving', way: 'plain' })).toBeUndefined()
  })
})

describe('a hand-off on the page', () => {
  let page: HTMLElement
  let reduced = false

  beforeEach(() => {
    reduced = false
    vi.stubGlobal('Worker', class {})
    Object.defineProperty(HTMLCanvasElement.prototype, 'transferControlToOffscreen', { configurable: true, value: () => ({}) })
    vi.stubGlobal('matchMedia', (query: string) => ({ matches: reduced && query.includes('reduce'), addEventListener() {}, removeEventListener() {} }))
    vi.stubGlobal('requestAnimationFrame', (fn: FrameRequestCallback) => window.setTimeout(() => fn(Date.now()), 16))
    vi.stubGlobal('cancelAnimationFrame', (id: number) => window.clearTimeout(id))
    page = document.createElement('section')
    page.innerHTML = '<div data-slot="launch-box"><div data-slot="composer"><textarea>Round the totals</textarea></div></div>'
    document.body.append(page)
  })

  afterEach(() => {
    act(() => endLeave())
    document.body.replaceChildren()
    delete (HTMLCanvasElement.prototype as Partial<HTMLCanvasElement>).transferControlToOffscreen
    delete (Range.prototype as Partial<Range>).getBoundingClientRect
    vi.unstubAllGlobals()
    vi.useRealTimers()
  })

  const session = (runID: string) => {
    const frame = document.createElement('div')
    frame.dataset.runFrame = runID
    frame.innerHTML = '<div data-slot="chat-card"><section aria-label="Session overview"><div data-slot="session-overview"></div></section><div data-slot="composer"><div></div></div></div>'
    document.body.append(frame)
  }

  it('starts nothing where the field cannot draw', () => {
    delete (HTMLCanvasElement.prototype as Partial<HTMLCanvasElement>).transferControlToOffscreen
    const { result } = renderHook(() => useLaunchLeave())
    act(() => beginLeave(page, 'run-1', 'acp'))
    expect(result.current.leave).toBeNull()
  })

  it('holds the page, then fades it under reduced motion once the session shows, and lets the session land', async () => {
    vi.useFakeTimers()
    reduced = true
    const { result } = renderHook(() => ({ hand: useLaunchLeave(), landing: useLanding('run-1') }))
    const before = result.current.hand.generation
    act(() => beginLeave(page, 'run-1', 'acp'))
    expect(result.current.hand.leave).toEqual({ runID: 'run-1', phase: 'handing' })
    expect(result.current.landing).toBe('landing')
    act(() => { vi.advanceTimersByTime(50) })
    expect(result.current.hand.leave).toEqual({ runID: 'run-1', phase: 'handing' })
    session('run-1')
    // jsdom has no motion tokens, so every duration is 0 ms: step one timer at a time to see the leave before its end.
    act(() => { vi.advanceTimersToNextTimer() })
    expect(result.current.hand.leave).toMatchObject({ phase: 'leaving', way: 'plain' })
    act(() => { vi.advanceTimersToNextTimer() })
    expect(result.current.hand.leave).toBeNull()
    expect(result.current.hand.generation).toBe(before + 1)
    expect(result.current.landing).toBe('landed')
  })

  it('fades the page when its session does not show in time', () => {
    vi.useFakeTimers()
    const { result } = renderHook(() => useLaunchLeave())
    act(() => beginLeave(page, 'run-2', 'tui'))
    act(() => { vi.advanceTimersByTime(1200) })
    expect(result.current.leave).toEqual({ runID: 'run-2', phase: 'handing' })
    act(() => { vi.advanceTimersToNextTimer() })
    expect(result.current.leave).toMatchObject({ phase: 'leaving', way: 'plain' })
  })

  it('takes the clicks over the held page until its session shows', () => {
    vi.useFakeTimers()
    reduced = true
    act(() => beginLeave(page, 'run-4', 'acp'))
    const shield = page.nextElementSibling as HTMLElement
    expect(shield.style.position).toBe('fixed')
    expect(shield.closest('[inert]')).toBeNull()
    session('run-4')
    act(() => { vi.advanceTimersByTime(20) })
    expect(shield.isConnected).toBe(false)
  })

  it('wraps the carried words as the first message does', () => {
    vi.useFakeTimers()
    Object.defineProperty(Range.prototype, 'getBoundingClientRect', { configurable: true, value: () => new DOMRect() })
    act(() => beginLeave(page, 'run-5', 'acp'))
    const frame = document.createElement('div')
    frame.dataset.runFrame = 'run-5'
    frame.innerHTML = '<div data-slot="chat-card"><div data-slot="first-message"><p><span>Round the totals</span></p></div><div data-slot="composer"><div></div></div></div>'
    frame.querySelector('p')!.getBoundingClientRect = () => new DOMRect(0, 0, 300, 44)
    document.body.append(frame)
    act(() => { vi.advanceTimersToNextTimer() })
    const copy = document.querySelector<HTMLElement>('.launch-words')!
    expect([copy.style.maxWidth, copy.style.maxHeight]).toEqual(['300px', '44px'])
  })

  it('carries the checkpoints from the page to the session, and leaves the words where they are', () => {
    vi.useFakeTimers()
    Object.defineProperty(Range.prototype, 'getBoundingClientRect', { configurable: true, value: () => new DOMRect() })
    const place = (el: Element, rect: DOMRect) => { el.getBoundingClientRect = () => rect }
    page.insertAdjacentHTML('afterbegin', '<div data-slot="launch-track"></div>')
    const from = page.querySelector<HTMLElement>('[data-slot=launch-track]')!
    place(from, new DOMRect(500, 180, 480, 68))
    act(() => beginLeave(page, 'run-6', 'acp'))
    const frame = document.createElement('div')
    frame.dataset.runFrame = 'run-6'
    frame.innerHTML = '<div data-slot="chat-card"><section aria-label="Session overview"><div data-slot="session-overview"><h2>Round the totals</h2><div data-slot="launch-track"></div></div></section><div data-slot="composer"><div></div></div></div>'
    const to = frame.querySelector('[data-slot=launch-track]')!
    place(to, new DOMRect(380, 340, 440, 68))
    document.body.append(frame)
    const played: [Element, Keyframe[]][] = []
    vi.spyOn(Element.prototype, 'animate').mockImplementation(function (this: Element, frames) {
      played.push([this, frames as Keyframe[]])
      return { finish() {}, cancel() {}, finished: new Promise(() => {}) } as unknown as Animation
    })
    act(() => { vi.advanceTimersToNextTimer() })
    const of = (el: Element) => played.filter(([on]) => on === el).map(([, frames]) => frames)
    // Centre to centre, and it never fades.
    expect(of(to)).toEqual([[{ translate: '140px -160px' }, { translate: '0 0' }]])
    expect(from.style.visibility).toBe('hidden')
    expect(of(frame.querySelector('h2')!)).toEqual([[{ opacity: 0 }, { opacity: 1 }]])
    expect(of(document.querySelector('.launch-words')!)).toEqual([[{ translate: '0 0' }, { translate: '0px 0px' }], [{ opacity: 1 }, { opacity: 0 }]])
  })

  it('ends at once on Esc, leaving no listener or copy behind', () => {
    vi.useFakeTimers()
    const { result } = renderHook(() => useLaunchLeave())
    const listeners = vi.spyOn(window, 'removeEventListener')
    act(() => beginLeave(page, 'run-3', 'acp'))
    act(() => { window.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape' })) })
    expect(result.current.leave).toBeNull()
    expect(listeners).toHaveBeenCalledWith('keydown', expect.any(Function), true)
    expect(document.querySelector('.launch-words')).toBeNull()
    act(() => { vi.advanceTimersByTime(2000) })
    expect(result.current.leave).toBeNull()
  })
})
