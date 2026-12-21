import { prefersReducedMotion } from '@/lib/hooks'
import { play, readToken, time } from '@/lib/motion'

const opened = new Set<string>()

/** The person has pressed or typed in this page: what mounts before that is the page loading, which never moves. */
export const acted = () => navigator.userActivation?.hasBeenActive ?? false

/** Whether a session enters with motion: the person caused it, and it has not been on screen in this window, so it is no return. */
export const firstOpen = (runID: string) => acted() && !opened.has(runID)

export function markOpened(runID: string) {
  opened.add(runID)
}

const staggerCap = 3

/**
 * A session's tab or header item arriving, `index` steps after the first: it
 * slides in from the leading side and brightens from half strength, so nothing
 * is blank for a frame. Under reduced motion it only brightens.
 */
export function arrive(parts: Iterable<Element>, index: number) {
  const from = Number.parseFloat(readToken('--opacity-muted')) || 0
  const slide = !prefersReducedMotion()
  for (const part of parts) {
    play(part, [{ opacity: from, ...(slide && { translate: '-8px 0' }) }, { opacity: 1, ...(slide && { translate: '0 0' }) }], { duration: '--duration-220', easing: '--ease-enter' }, {
      extraDelay: Math.min(index, staggerCap) * time('--stagger-row'),
      fill: 'backwards',
    })
  }
}

/** A session's card rising into place. It never fades, so its content shows from the first frame; under reduced motion it holds still. */
export function settle(card: Element | null | undefined) {
  if (!card || prefersReducedMotion()) return
  play(card, [{ translate: '0 8px' }, { translate: '0 0' }], { duration: '--duration-300', easing: '--ease-enter' })
}
