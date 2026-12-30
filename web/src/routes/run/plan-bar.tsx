import { useId, useLayoutEffect, useRef } from 'react'
import { ChevronRight, ListTodo } from '@/components/icons'
import { Button } from '@/components/ui/button'
import { PlanEntries } from '@/components/ui/session-blocks'
import { StatusMark } from '@/components/ui/status-dot'
import { chevronTurn, cn } from '@/lib/utils'
import { useRunFinished } from '@/routes/run/agents-bar'
import { shelfFold } from '@/routes/run/composer-fold'
import { shelfItem, shelfList, toggleSessionBar } from '@/routes/run/session-bars'
import { useStore } from '@/store'

const rowID = 'plan-bar'

/** `brief`: something else needs the row, so it leaves the to-do in hand out. */
export function PlanBar({ runID, brief }: { runID: string; brief?: boolean }) {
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
  const live = Boolean(current && working)
  return (
    <section aria-label="To-dos" data-slot="plan-bar" className="contents">
      <div ref={box} id={listID} hidden={!open} className={cn(shelfList, 'px-1 pt-1.5 pb-1')}>
        {open && <PlanEntries entries={plan!} live={working} fold={false} />}
      </div>
      <Button variant="ghost" size="card" aria-expanded={open} aria-controls={listID} className={cn(shelfItem, 'col-start-1')} onClick={() => toggleSessionBar(runID, rowID, !open)}>
        {live ? <StatusMark tone="working" mark="slide" /> : <ListTodo className="text-icon-faint" />}
        <span className="sr-only">To-dos, {done} of {plan!.length} done{!open && `, ${live ? 'now' : 'next'}: ${shown.content}`}</span>
        <span aria-hidden className="shrink-0 tabular-nums">
          <span className={shelfFold.words}>To-dos </span>
          <span className="font-medium text-text">{done}</span> of {plan!.length}
        </span>
        {!open && !brief && <span aria-hidden className={cn('max-w-64 min-w-0 truncate text-text', shelfFold.entry)}>{shown.content}</span>}
        <ChevronRight aria-hidden className={cn('size-3 text-icon-faint', shelfFold.detail, chevronTurn, open && '-rotate-90')} />
      </Button>
    </section>
  )
}
