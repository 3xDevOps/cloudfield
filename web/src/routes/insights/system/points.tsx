import { useLayoutEffect, useRef, type FocusEvent, type KeyboardEvent, type ReactNode } from 'react'
import { presentRun, stateLabel } from '@/lib/status'
import { useNames } from '@/routes/insights/system/names'
import { useStore } from '@/store'
import { useStateContext } from '@/store/hooks'

const steps: Record<string, (at: number, count: number) => number> = {
  ArrowRight: (at, count) => Math.min(at + 1, count - 1),
  ArrowLeft: (at) => Math.max(at - 1, 0),
  Home: () => 0,
  End: (_, count) => count - 1,
}

/**
 * Keeps a chart of buttons to one tab stop: the arrow keys, Home and End move between its `data-point` buttons. A poll
 * that redraws the focused one elsewhere, which removes its button, moves focus along to the new one.
 */
export function usePoints() {
  const chart = useRef<HTMLElement>(null)
  const held = useRef('')
  useLayoutEffect(() => {
    if (!held.current || document.activeElement !== document.body) return
    const moved = chart.current?.querySelector<HTMLElement>(`[data-point="${CSS.escape(held.current)}"]`)
    // One no longer drawn must not take focus when a later poll brings it back.
    if (moved) moved.focus({ preventScroll: true })
    else held.current = ''
  })
  return {
    onFocus: (event: FocusEvent<HTMLElement>) => {
      chart.current = event.currentTarget
      held.current = event.target.dataset.point ?? ''
    },
    onBlur: () => {
      held.current = ''
    },
    onKeyDown: (event: KeyboardEvent<HTMLElement>) => {
      const step = steps[event.key]
      const points = [...event.currentTarget.querySelectorAll<HTMLElement>('[data-point]')]
      const at = points.indexOf(event.target as HTMLElement)
      if (!step || at < 0) return
      event.preventDefault()
      points[step(at, points.length)]!.focus()
    },
  }
}

/** A session's state, member and workspace in one line; empty for one the dashboard has not loaded. */
export function useRunFacts(): (runID: string) => string {
  const names = useNames()
  const ctx = useStateContext()
  const workspaces = useStore((s) => s.workspaces)
  return (runID) => {
    const run = names.runs[runID]
    return run ? [stateLabel[presentRun(run, ctx).state], names.member(run.member_id), workspaces[run.workspace_id]?.name].filter(Boolean).join(' / ') : ''
  }
}

export function PointTip({ name, lines }: { name: string; lines: ReactNode[] }) {
  return (
    <span className="flex max-w-64 min-w-0 flex-col gap-0.5 py-0.5">
      <span className="line-clamp-2 wrap-anywhere">{name}</span>
      {lines.filter(Boolean).map((line, i) => <span key={i} className="font-normal text-muted tabular-nums">{line}</span>)}
    </span>
  )
}
