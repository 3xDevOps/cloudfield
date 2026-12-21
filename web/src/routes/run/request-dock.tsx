import { useLayoutEffect, useRef, useState } from 'react'
import { ChevronLeft, ChevronRight } from '@/components/icons'
import { Button } from '@/components/ui/button'
import { requestLift } from '@/components/ui/request-card'
import { glideHeight } from '@/lib/flip'
import { prefersReducedMotion } from '@/lib/hooks'
import { type Motion, play, playEntrance } from '@/lib/motion'
import type { SessionRequest } from '@/lib/session-types'
import { cn } from '@/lib/utils'
import type { AgentTerminal } from '@/routes/run/agent-terminal'
import { SessionRequestCard } from '@/routes/run/session-requests'
import { useStore } from '@/store'
import type { RunRecord } from '@/store/runs'

export const dockedRequestID = (runID: string) => `session-request-docked-${runID}`

const fadeOut: Motion = { duration: '--duration-200', easing: '--ease-standard' }
const fadeIn: Motion = { duration: '--duration-250', easing: '--ease-standard' }
const glide: Motion = { duration: '--duration-glide', easing: '--ease-glide' }

type Shown = { request?: SessionRequest; enter: boolean; from?: number }

/**
 * The open run's requests, one at a time. The card on screen is held by id,
 * so an arrival or another answer never swaps it. A request that leaves
 * `pending` fades out where it stood before the next one, if any, glides in:
 * the exit follows the server, never the click, so a refused answer keeps its
 * card. Until `caughtUp` the dock stays empty, so a run opened with requests
 * waiting shows them without an entrance; a run whose requests were read on an
 * earlier visit (`seen`) shows them at once while its stream catches up.
 */
export function RequestDock({ run, requests, caughtUp, seen, agent, className }: {
  run: RunRecord
  requests: SessionRequest[]
  caughtUp: boolean
  seen: boolean
  agent: AgentTerminal
  className?: string
}) {
  // A Needs you card's Review names the request it showed: the dock starts on it, and says when it has ended.
  const asked = useStore((s) => (s.route.name === 'run' && s.route.params.runId === run.id ? s.route.params.request : undefined))
  const [selected, setSelected] = useState<{ id?: string; index: number }>(() => ({ id: asked, index: 0 }))
  const ended = asked !== undefined && caughtUp && !requests.some((request) => request.id === asked)
  const found = requests.findIndex((request) => request.id === selected.id)
  const current = found >= 0 ? found : Math.min(selected.index, requests.length - 1)
  const target = requests[current]
  // The named request is kept until the stream has caught up: a cached list from before may not hold it yet.
  const waiting = !caughtUp && selected.id !== undefined && selected.id === asked
  if (!waiting && (target?.id !== selected.id || (target && current !== selected.index))) {
    setSelected(target ? { id: target.id, index: current } : { index: 0 })
  }
  const [ready, setReady] = useState(caughtUp || seen)
  const [shown, setShown] = useState<Shown>({ request: caughtUp || seen ? target : undefined, enter: false })
  if (!ready && caughtUp) {
    setReady(true)
    setShown({ request: target, enter: false })
  }
  const live = shown.request && requests.find((request) => request.id === shown.request!.id)
  const leaving = shown.request !== undefined && !live
  if (ready && !leaving && shown.request?.id !== target?.id) {
    setShown({ request: target, enter: target !== undefined, from: shown.request ? undefined : 0 })
  }
  const latest = useRef(target)
  latest.current = target
  const box = useRef<HTMLDivElement>(null)
  const content = useRef<HTMLDivElement>(null)

  useLayoutEffect(() => {
    const el = content.current
    const frame = box.current
    if (!leaving || !el || !frame) return
    if (document.activeElement instanceof HTMLElement && el.contains(document.activeElement)) document.activeElement.blur()
    const height = frame.getBoundingClientRect().height
    const settle = () => {
      const next = latest.current
      setShown({ request: next, enter: next !== undefined, from: next ? height : undefined })
    }
    if (prefersReducedMotion()) {
      settle()
      return
    }
    const animations = [play(el, [{ opacity: 1 }, { opacity: 0 }], fadeOut, { fill: 'forwards' })]
    if (!latest.current) {
      frame.style.overflow = 'clip'
      animations.push(play(frame, [{ height: `${height}px` }, { height: '0px' }], glide, { fill: 'forwards' }))
    }
    let cancelled = false
    void Promise.all(animations.map((animation) => animation.finished)).then(() => {
      if (!cancelled) settle()
    }, () => {})
    return () => {
      cancelled = true
      frame.style.overflow = ''
      animations.forEach((animation) => animation.cancel())
    }
  }, [leaving, shown.request?.id])

  useLayoutEffect(() => {
    const el = content.current
    const frame = box.current
    if (!shown.enter || !el || !frame) return
    if (shown.from !== undefined) glideHeight(frame, shown.from, glide)
    const animations = playEntrance(el, { motion: fadeIn })
    return () => animations.forEach((animation) => animation.cancel())
  }, [shown])

  const request = live ?? shown.request
  const note = ended && <p role="status" className="px-1 pb-2 text-ui-sm text-muted">The request you opened from Needs you is no longer waiting.</p>
  if (!ready || !request) return note || null
  const position = leaving ? -1 : current
  const step = (by: number) => {
    const index = (position + by + requests.length) % requests.length
    setSelected({ id: requests[index]!.id, index })
  }
  return (
    <>
      {note}
      {/* The box scrolls a long card and carries its ring, so the ring stays whole while the card scrolls under it. */}
      <div ref={box} className={cn('max-h-[50dvh] overflow-y-auto rounded-card bg-canvas', requestLift, className)}>
        <div ref={content} key={request.id} inert={leaving || undefined}>
          <SessionRequestCard
            id={dockedRequestID(run.id)}
            className="rounded-none shadow-none"
            run={run}
            request={request}
            agent={agent}
            meta={requests.length > 1 && position >= 0 && (
              <>
                <Button variant="ghost" size="icon-sm" label="Previous request" onClick={() => step(-1)}><ChevronLeft /></Button>
                <span>{position + 1} of {requests.length}</span>
                <Button variant="ghost" size="icon-sm" label="Next request" onClick={() => step(1)}><ChevronRight /></Button>
              </>
            )}
          />
        </div>
      </div>
    </>
  )
}
