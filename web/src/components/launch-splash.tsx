import { useEffect, useLayoutEffect, useRef, useState } from 'react'
import { OPENING_MS, Opening } from '@/components/launch-splash-opening'
import { desktopBridge } from '@/components/shell/window-bar'
import { prefersReducedMotion } from '@/lib/hooks'
import { useStore } from '@/store'

/** Held this long so a fast hydrate reads as a beat rather than a flicker. */
const MIN_VISIBLE_MS = 600
/**
 * Hard ceiling on the splash. It covers the frameless window's title bar, so
 * while it is up the member cannot drag, minimize or close the window and
 * cannot read the connection error. The store only reports a failed hydrate
 * after the stream has retried for several seconds, and a socket that hangs
 * never reports at all, so nothing else brings the window controls back.
 */
const MAX_VISIBLE_MS = 2500
/** The fade in index.css runs 260ms; unmount as it finishes. */
const FADE_MS = 260
/** The landing glide in index.css runs 520ms. */
const LAND_MS = 520
/** The landed lockup's fade into the screen's own logo in index.css runs 160ms. */
const SETTLE_MS = 160
/** The opening plays once the app is idle, or after this long however busy it is. */
const IDLE_WAIT_MS = 1000

const SHOWN_KEY = 'cloudfield.launchSplashShown'

/**
 * The splash belongs to the desktop shell opening, not to loading: a browser
 * tab and every reload inside the same shell session skip it. Reading storage
 * throws in some embedded contexts, and a decoration is never worth a crash.
 */
function firstLaunch(): boolean {
  if (!desktopBridge()) return false
  if (prefersReducedMotion()) return false
  try {
    return window.sessionStorage.getItem(SHOWN_KEY) === null
  } catch {
    return false
  }
}

/** Glides the lockup onto `target`, centre on centre and width on width. */
function land(splash: HTMLElement, target: Element) {
  splash.classList.add('launch-splash--landing')
  const lockup = splash.querySelector<HTMLElement>('.launch-splash__lockup')
  if (!lockup) return
  const from = lockup.getBoundingClientRect()
  const to = target.getBoundingClientRect()
  const x = to.left + to.width / 2 - (from.left + from.width / 2)
  const y = to.top + to.height / 2 - (from.top + from.height / 2)
  // The measured box already carries the lockup's own lift, so it is kept.
  lockup.style.transform = `translate(${x}px, ${y}px) translateY(-3vh) scale(${from.width ? to.width / from.width : 1})`
}

export function LaunchSplash() {
  // Read at first render, marked in an effect: StrictMode runs both twice, and
  // a claim made while rendering would hide the splash from its own remount.
  const [show] = useState(firstLaunch)
  const hydrated = useStore((s) => s.hydrated)
  // A hydrate that failed is also over: the connection error page below is
  // what the member needs to read, not an opening that never ends.
  const failed = useStore((s) => s.hydrationError !== null)
  const [held, setHeld] = useState(true)
  const [playing, setPlaying] = useState(false)
  const [opened, setOpened] = useState(false)
  const [capped, setCapped] = useState(false)
  const [leaving, setLeaving] = useState<'fade' | 'land' | 'landed' | null>(null)
  const [removed, setRemoved] = useState(false)
  const splash = useRef<HTMLDivElement>(null)
  const landed = leaving === 'landed'

  // The sign-in screen keeps its logo and words back while this is set.
  useLayoutEffect(() => {
    if (!show || removed || landed) return
    const root = document.documentElement
    root.dataset.splash = ''
    return () => {
      delete root.dataset.splash
    }
  }, [show, removed, landed])

  useEffect(() => {
    // The shell session counts as launched whether or not the splash played,
    // so a reduced-motion launch does not leave the key unwritten and make the
    // next reload in the same window look like a first launch.
    if (!desktopBridge()) return
    try {
      window.sessionStorage.setItem(SHOWN_KEY, '1')
    } catch {
      // Storage is blocked; the splash repeats rather than the app breaking.
    }
    if (!show) return
    const hold = window.setTimeout(() => setHeld(false), MIN_VISIBLE_MS)
    const cap = window.setTimeout(() => setCapped(true), MAX_VISIBLE_MS)
    // The opening runs on the clock, and a launch is when the app is busiest:
    // started at once, it would jump ahead after each long task.
    let live = true
    window.requestIdleCallback(() => live && setPlaying(true), { timeout: IDLE_WAIT_MS })
    return () => {
      live = false
      window.clearTimeout(hold)
      window.clearTimeout(cap)
    }
  }, [show])

  useEffect(() => {
    if (!playing) return
    const open = window.setTimeout(() => setOpened(true), OPENING_MS)
    return () => window.clearTimeout(open)
  }, [playing])

  useEffect(() => {
    if (!show || leaving || held || !(hydrated || failed || capped)) return
    // The first screen's logo is where the lockup ends, once the opening has played.
    const target = document.querySelector('[data-splash-target]')
    if (!target) {
      setLeaving('fade')
    } else if (opened || capped) {
      land(splash.current!, target)
      setLeaving('land')
    }
  }, [show, leaving, held, hydrated, failed, capped, opened])

  useEffect(() => {
    if (leaving === 'fade' || leaving === 'landed') {
      const remove = window.setTimeout(() => setRemoved(true), leaving === 'fade' ? FADE_MS : SETTLE_MS)
      return () => window.clearTimeout(remove)
    }
    if (leaving !== 'land') return
    // The screen's own logo shows only once the glide has ended, under the
    // lockup as it fades: a lockup rastered mid-glide draws its strokes a
    // little heavier than the logo does. The timer covers a glide with no
    // distance to travel, which ends without a transitionend.
    const lockup = splash.current!.querySelector('.launch-splash__lockup')!
    const settle = (e: Event) => {
      if (e.target === lockup) setLeaving('landed')
    }
    lockup.addEventListener('transitionend', settle)
    // The words rise once the shrinking lockup has passed above them, read
    // from where it is drawn: a timer would let a late frame print the
    // lockup over the headline.
    let frame = requestAnimationFrame(function watch() {
      const words = document.querySelector('.signin-rise')
      if (words && lockup.getBoundingClientRect().bottom > words.getBoundingClientRect().top) {
        frame = requestAnimationFrame(watch)
        return
      }
      document.documentElement.dataset.splash = 'rise'
    })
    const end = window.setTimeout(() => setLeaving('landed'), LAND_MS + 100)
    return () => {
      lockup.removeEventListener('transitionend', settle)
      cancelAnimationFrame(frame)
      window.clearTimeout(end)
    }
  }, [leaving])

  if (!show || removed) return null

  return (
    <div
      ref={splash}
      className={`launch-splash${playing ? ' launch-splash--playing' : ''}${leaving === 'fade' ? ' launch-splash--leaving' : leaving === 'land' ? ' launch-splash--landing' : landed ? ' launch-splash--landing launch-splash--landed' : ''}`}
      aria-hidden="true"
    >
      <Opening mode={leaving ? 'still' : playing ? 'playing' : 'asleep'} />
    </div>
  )
}
