import { useId, useLayoutEffect, useRef } from 'react'
import { PlanEntries } from '@/components/ui/session-blocks'
import { StatusDot } from '@/components/ui/status-dot'
import { WorkGroup } from '@/components/ui/timeline'
import { useRunFinished } from '@/routes/run/agents-bar'
import { toggleSessionBar } from '@/routes/run/session-bars'
import { useStore } from '@/store'

const rowID = 'plan-bar'

export function PlanBar({ runID }: { runID: string }) {
  const plan = useStore((s) => s.acpSessions[runID]?.state?.plan)
  const working = useStore((s) => s.acpSessions[runID]?.state?.turn_in_flight === true)
  const open = useStore((s) => s.expandedRows[runID]?.[rowID] === true)
  const finished = useRunFinished(runID)
  const listID = useId()
  const box = useRef<HTMLDivElement>(null)
  const done = plan?.filter((entry) => entry.status === 'completed').length ?? 0
  const current = plan?.find((entry) => entry.status === 'in_progress')
  const shown = current ?? plan?.find((entry) => entry.status !== 'completed')
  const at = plan?.findIndex((entry) => entry === shown) ?? -1
  const hidden = !shown || finished
  // Only as the list opens or the bar appears, so a person's own scrolling is not fought.
  useLayoutEffect(() => {
    const row = box.current?.querySelectorAll('li')[at]
    if (!open || !row) return
    const list = box.current!.getBoundingClientRect()
    const entry = row.getBoundingClientRect()
    box.current!.scrollTop += entry.top - list.top - (list.height - entry.height) / 2
  }, [open, hidden])
  if (hidden) return null
  return (
    <section aria-label="To-dos" data-slot="plan-bar" className="contents">
      <div ref={box} id={listID} hidden={!open} className="order-first max-h-48 overflow-y-auto border-b border-seam pt-1 pl-5 max-md:max-h-[30dvh]">
        {open && <PlanEntries entries={plan!} live={working} fold={false} />}
      </div>
      <div data-bar-row>
        <WorkGroup
          summary={(
            <span className="flex min-w-0 items-center gap-2">
              <StatusDot tone={current && working ? 'working' : 'neutral'} pulse={Boolean(current) && working} />
              <span className="sr-only">To-dos, {done} of {plan!.length} done{!open && `, ${current && working ? 'now' : 'next'}:`}</span>
              <span aria-hidden="true" className="shrink-0">To-dos <span className="tabular-nums">{done}/{plan!.length}</span></span>
              {!open && <>{' '}<span className="truncate text-text">{shown.content}</span></>}
            </span>
          )}
          expanded={open}
          controls={listID}
          opensUp
          onToggle={() => toggleSessionBar(runID, rowID, !open)}
        />
      </div>
    </section>
  )
}
