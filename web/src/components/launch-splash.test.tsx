import { readFileSync } from 'node:fs'
import path from 'node:path'
import { fileURLToPath } from 'node:url'
import { act, render } from '@testing-library/react'
import { StrictMode } from 'react'
import { LaunchSplash } from '@/components/launch-splash'
import type { CloudfieldDesktop } from '@/components/shell/window-bar'
import { useStore } from '@/store'
import logoSource from '../../public/cloudfield-logo-small.svg?raw'

const shellWindow = window as Window & { cloudfieldDesktop?: CloudfieldDesktop }

/** Holds the app's idle callbacks back until the returned call runs them. */
function holdIdle() {
  const pending: IdleRequestCallback[] = []
  vi.spyOn(window, 'requestIdleCallback').mockImplementation((callback) => pending.push(callback))
  return () => act(() => pending.splice(0).forEach((callback) => callback({ didTimeout: false, timeRemaining: () => 0 })))
}

function fakeCanvas() {
  const context = {
    setTransform: () => {},
    clearRect: vi.fn(),
    beginPath: () => {},
    moveTo: () => {},
    lineTo: () => {},
    stroke: () => {},
  }
  vi.spyOn(HTMLCanvasElement.prototype, 'getContext').mockReturnValue(context as unknown as CanvasRenderingContext2D)
  return context
}

describe('LaunchSplash', () => {
  beforeEach(() => {
    vi.useFakeTimers()
    window.sessionStorage.clear()
    shellWindow.cloudfieldDesktop = { platform: 'linux' }
    useStore.setState({ hydrated: false, hydrationError: null })
  })

  afterEach(() => {
    vi.useRealTimers()
    vi.restoreAllMocks()
    window.sessionStorage.clear()
    delete shellWindow.cloudfieldDesktop
  })

  it('skips browser tabs without consuming a shell launch', () => {
    delete shellWindow.cloudfieldDesktop

    const { container } = render(<LaunchSplash />)

    expect(container.firstElementChild).toBeNull()
    expect(window.sessionStorage.getItem('cloudfield.launchSplashShown')).toBeNull()
  })

  it('holds a fast launch for 600ms in StrictMode, then fades for 260ms', () => {
    useStore.setState({ hydrated: true })
    const { container } = render(<StrictMode><LaunchSplash /></StrictMode>)
    const splash = container.firstElementChild!

    expect(splash).not.toBeNull()
    act(() => vi.advanceTimersByTime(599))
    expect(splash.classList.contains('launch-splash--leaving')).toBe(false)
    act(() => vi.advanceTimersByTime(1))
    expect(splash.classList.contains('launch-splash--leaving')).toBe(true)
    act(() => vi.advanceTimersByTime(259))
    expect(container.firstElementChild).toBe(splash)
    act(() => vi.advanceTimersByTime(1))
    expect(container.firstElementChild).toBeNull()
  })

  it('dismisses an early hydration error only after the minimum hold', () => {
    const { container } = render(<LaunchSplash />)
    const splash = container.firstElementChild!

    act(() => vi.advanceTimersByTime(100))
    act(() => useStore.setState({ hydrationError: 'dial tcp: connection refused' }))
    act(() => vi.advanceTimersByTime(499))
    expect(splash.classList.contains('launch-splash--leaving')).toBe(false)
    act(() => vi.advanceTimersByTime(1))
    expect(splash.classList.contains('launch-splash--leaving')).toBe(true)
    act(() => vi.advanceTimersByTime(260))
    expect(container.firstElementChild).toBeNull()
  })

  it('waits for hydration beyond the minimum instead of leaving on its own', () => {
    const { container } = render(<LaunchSplash />)
    const splash = container.firstElementChild!

    act(() => vi.advanceTimersByTime(1200))
    expect(splash.classList.contains('launch-splash--leaving')).toBe(false)
    act(() => useStore.setState({ hydrated: true }))
    expect(splash.classList.contains('launch-splash--leaving')).toBe(true)
    act(() => vi.advanceTimersByTime(260))
    expect(container.firstElementChild).toBeNull()
  })

  it('releases a hung launch at 2500ms even without hydration or an error', () => {
    const { container } = render(<LaunchSplash />)
    const splash = container.firstElementChild!

    act(() => vi.advanceTimersByTime(2499))
    expect(splash.classList.contains('launch-splash--leaving')).toBe(false)
    act(() => vi.advanceTimersByTime(1))
    expect(splash.classList.contains('launch-splash--leaving')).toBe(true)
    act(() => vi.advanceTimersByTime(259))
    expect(container.firstElementChild).toBe(splash)
    act(() => vi.advanceTimersByTime(1))
    expect(container.firstElementChild).toBeNull()
    expect(useStore.getState().hydrated).toBe(false)
    expect(useStore.getState().hydrationError).toBeNull()
  })

  it('marks the first shell launch so even a reload during the hold skips it', () => {
    const first = render(<LaunchSplash />)
    expect(first.container.firstElementChild).not.toBeNull()
    expect(window.sessionStorage.getItem('cloudfield.launchSplashShown')).toBe('1')
    first.unmount()

    const reload = render(<StrictMode><LaunchSplash /></StrictMode>)
    expect(reload.container.firstElementChild).toBeNull()
  })

  it('skips reduced motion and keeps the session marked after motion is enabled', () => {
    const media = vi.spyOn(window, 'matchMedia').mockImplementation(
      (query: string) => ({ matches: query.includes('prefers-reduced-motion') }) as MediaQueryList,
    )
    const first = render(<LaunchSplash />)

    expect(first.container.firstElementChild).toBeNull()
    expect(window.sessionStorage.getItem('cloudfield.launchSplashShown')).toBe('1')
    first.unmount()
    media.mockRestore()

    const reload = render(<LaunchSplash />)
    expect(reload.container.firstElementChild).toBeNull()
  })

  it('skips safely when sessionStorage access is blocked', () => {
    vi.spyOn(window, 'sessionStorage', 'get').mockImplementation(() => {
      throw new DOMException('Access denied', 'SecurityError')
    })

    const { container } = render(<StrictMode><LaunchSplash /></StrictMode>)
    expect(container.firstElementChild).toBeNull()
  })

  it('finishes the launch when storage can be read but not written', () => {
    const setItem = Storage.prototype.setItem
    vi.spyOn(Storage.prototype, 'setItem').mockImplementation(function (this: Storage, key, value) {
      if (this === window.sessionStorage) {
        throw new DOMException('Storage full', 'QuotaExceededError')
      }
      setItem.call(this, key, value)
    })
    const { container } = render(<StrictMode><LaunchSplash /></StrictMode>)
    expect(container.firstElementChild).not.toBeNull()

    act(() => useStore.setState({ hydrated: true }))
    act(() => vi.advanceTimersByTime(600))
    act(() => vi.advanceTimersByTime(260))
    expect(container.firstElementChild).toBeNull()
  })

  it('draws the checker paths unchanged, staggering each ring from its own start', () => {
    const { getByTestId } = render(<LaunchSplash />)
    const lockup = getByTestId('launch-splash-lockup')
    const source = new DOMParser().parseFromString(logoSource, 'image/svg+xml')
    const sourceDashes = [...source.querySelectorAll('path')].filter((path) => path.getAttribute('d')!.split('M').length === 2)

    const dashes = [...lockup.querySelectorAll<SVGPathElement>('.launch-splash__dash')]
    for (const attr of ['d', 'stroke', 'stroke-width', 'stroke-linejoin', 'fill']) {
      expect(dashes.map((dash) => dash.getAttribute(attr))).toEqual(sourceDashes.map((dash) => dash.getAttribute(attr)))
    }
    expect(dashes.map((dash) => dash.style.animationDelay)).toEqual([
      '30ms', '60ms', '90ms', '120ms', '150ms', '180ms', '210ms', '240ms', '270ms',
      '170ms', '200ms', '230ms', '260ms', '290ms', '320ms', '350ms',
    ])
    expect(lockup.querySelectorAll('.launch-splash__dot')).toHaveLength(1)

    const letters = [...lockup.querySelectorAll<SVGGElement>('.launch-splash__letter')]
    expect(letters).toHaveLength('loudfield'.length)
    expect(letters.map((letter) => letter.style.animationDelay)).toEqual(letters.map((_, n) => `${450 + n * 40}ms`))
    expect(letters[5].querySelector('circle')).not.toBeNull()
  })

  it('shows the logo file as a plain image when it cannot be split', async () => {
    vi.resetModules()
    vi.doMock('../../public/cloudfield-logo-small.svg?raw', () => ({ default: '<svg xmlns="http://www.w3.org/2000/svg"/>' }))
    const { LaunchSplash: Fallback } = await import('@/components/launch-splash')
    const { getByTestId } = render(<Fallback />)

    expect(getByTestId('launch-splash-lockup').querySelector('img')?.getAttribute('src')).toBe('/cloudfield-logo-small.svg')
    vi.doUnmock('../../public/cloudfield-logo-small.svg?raw')
  })

  /** The sign-in screen's logo, and its words 40px under it; `lockup.box` is where the lockup is drawn. */
  function landingTarget() {
    const target = document.body.appendChild(document.createElement('div'))
    target.dataset.splashTarget = ''
    const words = target.appendChild(document.createElement('div'))
    words.className = 'signin-rise'
    const lockup = { box: new DOMRect(397, 326, 486, 96) }
    vi.spyOn(HTMLElement.prototype, 'getBoundingClientRect').mockImplementation(function (this: HTMLElement) {
      if (this === target) return new DOMRect(540, 160, 200, 40)
      if (this === words) return new DOMRect(440, 240, 400, 120)
      return this.classList.contains('launch-splash__lockup') ? lockup.box : new DOMRect()
    })
    return { target, lockup }
  }

  it('holds the sign-in screen back while it plays and lands its lockup on that screen\'s logo', () => {
    const { target, lockup: glide } = landingTarget()
    const idle = holdIdle()
    const canvas = fakeCanvas()
    useStore.setState({ hydrated: true })
    try {
      const { container } = render(<LaunchSplash />)
      const splash = container.firstElementChild!
      expect(document.documentElement.dataset.splash).toBe('')

      // Nothing plays while the app is still busy starting.
      act(() => vi.advanceTimersByTime(300))
      expect(splash.className).toBe('launch-splash')
      idle()
      expect(splash.className).toBe('launch-splash launch-splash--playing')

      // A fast hydrate does not cut the opening short when there is somewhere to land.
      act(() => vi.advanceTimersByTime(1439))
      expect(splash.classList.contains('launch-splash--landing')).toBe(false)
      act(() => vi.advanceTimersByTime(1))
      expect(splash.classList.contains('launch-splash--landing')).toBe(true)
      expect(splash.classList.contains('launch-splash--leaving')).toBe(false)
      const lockup = container.querySelector<HTMLElement>('.launch-splash__lockup')!
      expect(lockup.style.transform).toMatch(/^translate\(0px, -194px\) translateY\(-3vh\) scale\(0\.4115\d*\)$/)

      // The field stops drawing for the glide.
      const drawn = canvas.clearRect.mock.calls.length
      act(() => vi.advanceTimersByTime(100))
      expect(canvas.clearRect.mock.calls.length).toBe(drawn)

      // The words rise once the lockup is drawn above them, however late
      // its frames come; the logo waits for the glide's end.
      act(() => vi.advanceTimersByTime(400))
      expect(document.documentElement.dataset.splash).toBe('')
      glide.box = new DOMRect(430, 200, 420, 82)
      act(() => vi.advanceTimersByTime(16))
      expect(document.documentElement.dataset.splash).toBe('')
      glide.box = new DOMRect(465, 158, 350, 69)
      act(() => vi.advanceTimersByTime(16))
      expect(document.documentElement.dataset.splash).toBe('rise')
      act(() => lockup.querySelector('path')!.dispatchEvent(new Event('transitionend', { bubbles: true })))
      expect(splash.classList.contains('launch-splash--landed')).toBe(false)
      // At the glide's end the screen's logo shows under the lockup, which fades out.
      act(() => lockup.dispatchEvent(new Event('transitionend')))
      expect(splash.classList.contains('launch-splash--landed')).toBe(true)
      expect('splash' in document.documentElement.dataset).toBe(false)
      act(() => vi.advanceTimersByTime(159))
      expect(container.firstElementChild).toBe(splash)
      act(() => vi.advanceTimersByTime(1))
      expect(container.firstElementChild).toBeNull()
    } finally {
      target.remove()
    }
  })

  it('ends a glide that reports no end 100ms after its 520ms', () => {
    const { target } = landingTarget()
    const idle = holdIdle()
    useStore.setState({ hydrated: true })
    try {
      const { container } = render(<LaunchSplash />)
      idle()
      act(() => vi.advanceTimersByTime(1440))
      expect(container.querySelector('.launch-splash--landing')).not.toBeNull()
      act(() => vi.advanceTimersByTime(619))
      expect(container.querySelector('.launch-splash--landed')).toBeNull()
      act(() => vi.advanceTimersByTime(1))
      expect(container.querySelector('.launch-splash--landed')).not.toBeNull()
      act(() => vi.advanceTimersByTime(160))
      expect(container.firstElementChild).toBeNull()
    } finally {
      target.remove()
    }
  })

  it('glides at 2500ms without playing when the app is never idle', () => {
    const { target } = landingTarget()
    holdIdle()
    useStore.setState({ hydrated: true })
    try {
      const { container } = render(<LaunchSplash />)
      const splash = container.firstElementChild!
      act(() => vi.advanceTimersByTime(2499))
      expect(splash.className).toBe('launch-splash')
      act(() => vi.advanceTimersByTime(1))
      expect(splash.className).toBe('launch-splash launch-splash--landing')
    } finally {
      target.remove()
    }
  })

  it('marks nothing on the page in a browser tab, so the sign-in screen shows at once', () => {
    delete shellWindow.cloudfieldDesktop
    render(<LaunchSplash />)
    expect('splash' in document.documentElement.dataset).toBe(false)
  })

  it('keeps the sign-in screen still under reduced motion', () => {
    const css = readFileSync(path.join(path.dirname(fileURLToPath(import.meta.url)), '../index.css'), 'utf8')
    const reduced = [...css.matchAll(/@media \(prefers-reduced-motion: reduce\) \{([\s\S]*?)\n {2}\}/g)].map((m) => m[1]).join('\n')
    expect(reduced).toMatch(/\.signin-rise > \* \{\s*animation: none;/)
  })

  it('sleeps until the wake after the app goes idle, then stops drawing the field when it unmounts', () => {
    const idle = holdIdle()
    const context = fakeCanvas()
    const { unmount } = render(<LaunchSplash />)

    act(() => vi.advanceTimersByTime(1000))
    expect(context.clearRect).toHaveBeenCalledTimes(1)
    idle()
    act(() => vi.advanceTimersByTime(800))
    expect(context.clearRect).toHaveBeenCalledTimes(1)
    act(() => vi.advanceTimersByTime(200))
    const drawn = context.clearRect.mock.calls.length
    expect(drawn).toBeGreaterThan(1)
    unmount()
    act(() => vi.advanceTimersByTime(100))
    expect(context.clearRect.mock.calls.length).toBe(drawn)
  })
})
