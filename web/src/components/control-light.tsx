import { useLayoutEffect, useRef, type CSSProperties } from 'react'
import { useReducedMotion } from '@/lib/hooks'
import { easing, time } from '@/lib/motion'

export type ControlAppearance = 'active' | 'release' | 'takeover' | 'hidden'

/**
 * The light behind a control bar while this tab holds control: it pours from the bar's right end, where the control
 * button sits, and drains back into it. Decoration only: lease and input fencing never wait for it.
 */
export function ControlLight({ appearance, takeoverProgress }: { appearance: ControlAppearance; takeoverProgress?: number }) {
  const ref = useRef<HTMLDivElement>(null)
  const previousTakeoverProgress = useRef<number | undefined>(undefined)
  const reducedMotion = useReducedMotion()

  useLayoutEffect(() => {
    const light = ref.current
    if (!light) return
    const style = getComputedStyle(light)
    const from = Number.parseFloat(style.getPropertyValue('--control-reach')) || 0
    const primary = style.getPropertyValue('--control-light').trim()
    const danger = style.getPropertyValue('--state-failed').trim()
    const color = appearance === 'takeover' && previousTakeoverProgress.current === 1
      ? danger : from === 1 ? primary : style.color
    const target = appearance === 'active' ? 0 : 1
    const targetColor = appearance === 'takeover' ? danger : primary
    light.style.setProperty('--control-reach', String(target))
    light.style.color = targetColor
    if (reducedMotion || appearance === 'hidden' || !light.animate) return

    const distance = Math.abs(target - from)
    // The curve starts at 1.5x speed, so the travel time matches a linear start at two thirds of it.
    const closingCurve = easing('--ease-control-close')
    const travel = distance * time(appearance === 'takeover' ? '--duration-control-takeover' : '--duration-control-travel')
    const fade = appearance === 'takeover' && from < 1 ? time('--duration-control-fade') : 0
    const duration = fade + travel
    if (duration === 0) return
    const frames: Keyframe[] = [{ '--control-reach': from, color, offset: 0, easing: fade ? 'linear' : closingCurve }]
    if (fade) frames.push({ '--control-reach': from, color: danger, offset: fade / duration, easing: closingCurve })
    frames.push({ '--control-reach': target, color: targetColor, offset: 1 })
    const animation = light.animate(frames, { duration, easing: 'linear' })
    return () => {
      // Freeze the visible point before reversing or reacquiring.
      const current = getComputedStyle(light)
      light.style.setProperty('--control-reach', current.getPropertyValue('--control-reach'))
      light.style.color = current.color
      animation.cancel()
    }
  }, [appearance, reducedMotion])

  useLayoutEffect(() => {
    previousTakeoverProgress.current = takeoverProgress
  }, [takeoverProgress])

  const holding = appearance === 'active' && takeoverProgress !== undefined
  const progress = reducedMotion ? 1 : Math.min(1, Math.max(0, takeoverProgress ?? 0))
  return (
    <div aria-hidden="true" className="control-light" data-control-appearance={appearance}>
      <div ref={ref} className="control-light-colour" style={holding ? { '--control-hold': progress } as CSSProperties : undefined}>
        <div className="control-light-reach" />
        {holding && <div data-takeover-hold className="control-light-hold" />}
      </div>
    </div>
  )
}
