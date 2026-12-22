import { useEffect, useRef, useState } from 'react'
import { toast } from 'sonner'
import { CloseWarningLines } from '@/components/close-warnings'
import { ChevronRight } from '@/components/icons'
import { Button } from '@/components/ui/button'
import { Callout } from '@/components/ui/callout'
import { Checkbox } from '@/components/ui/checkbox'
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from '@/components/ui/dialog'
import { InsetList } from '@/components/ui/inset-list'
import { SectionLabel } from '@/components/ui/section-label'
import { Spinner } from '@/components/ui/spinner'
import { api } from '@/lib/api'
import { errorSentence } from '@/lib/format'
import { runLabel } from '@/lib/status'
import type { RunReviewFinished, RunReviewFinishedResult } from '@/lib/types'
import { chevronTurn, cn, focusRingShown } from '@/lib/utils'
import { useStore } from '@/store'

/** The sessions one `run.review_finished` call closes at most. */
const perCall = 200

const sessions = (n: number) => `${n} ${n === 1 ? 'session' : 'sessions'}`

/** Which sessions the check covers: `workspaceID` narrows it to one workspace, none takes every one the member reaches; `readyOnly` leaves out those put off for later, as Needs you does. */
export type MarkAllScope = { workspaceID?: string; readyOnly?: boolean }

/**
 * Mark all complete's button for a Finished: review header, and its dialog to render outside the group:
 * closing the group's last sessions removes the group, and the dialog must stay to show the result.
 */
export function useMarkAllComplete(scope: MarkAllScope) {
  const [open, setOpen] = useState(false)
  return {
    button: <Button variant="secondary" size="sm" onClick={() => setOpen(true)}>Mark all complete…</Button>,
    dialog: open && <MarkAllCompleteDialog {...scope} onClose={() => setOpen(false)} />,
  }
}

/** What the close did: how many it closed, how many of those are still ending, and the sessions the server refused. */
export type MarkAllResult = { closed: number; ending: number; failed: RunReviewFinished[] }

/** The sentence a close ends with, the same on the CLI and the connector. */
function markedSentence({ closed, ending }: Pick<MarkAllResult, 'closed' | 'ending'>): string {
  if (ending === 0) return `Marked ${closed} complete.`
  return `Marked ${closed} complete. ${ending} ${ending === 1 ? 'is' : 'are'} still closing.`
}

export function MarkAllCompleteDialog({ workspaceID, readyOnly, onClose }: MarkAllScope & { onClose: () => void }) {
  const [check, setCheck] = useState<RunReviewFinishedResult>()
  const [error, setError] = useState<string>()
  const [selected, setSelected] = useState<Set<string>>(new Set())
  const [running, setRunning] = useState(false)
  const [result, setResult] = useState<MarkAllResult>()
  const [attempt, setAttempt] = useState(0)
  const [rechecking, setRechecking] = useState(false)
  useEffect(() => {
    let live = true
    api.runReviewFinished({ ...(workspaceID ? { workspace_id: workspaceID } : {}), ...(readyOnly ? { ready_only: true } : {}) }).then(
      (read) => {
        if (!live) return
        setCheck(read)
        setError(undefined)
        // A choice was made against the warnings shown then.
        setSelected(new Set())
        setRechecking(false)
      },
      (err: unknown) => {
        if (!live) return
        setError(errorSentence(err))
        setRechecking(false)
      },
    )
    return () => {
      live = false
    }
  }, [workspaceID, readyOnly, attempt])

  const recheck = () => {
    setRechecking(true)
    setAttempt((n) => n + 1)
  }

  const confirm = async () => {
    if (!check) return
    // Each session goes as it was shown: the server refuses one that changed since, or has a warning not shown.
    const closes = check.runs.filter((row) => !warned(row) || selected.has(row.run_id)).map((row) => ({
      run_id: row.run_id,
      status_seq: row.status_seq,
      ...(selected.has(row.run_id) && row.acknowledge?.length ? { acknowledge: row.acknowledge } : {}),
    }))
    setRunning(true)
    setError(undefined)
    let closed = 0
    let ending = 0
    const failed: RunReviewFinished[] = []
    try {
      for (let start = 0; start < closes.length; start += perCall) {
        const res = await api.runReviewFinished({ close: closes.slice(start, start + perCall) })
        for (const row of res.runs) {
          if (!row.closed) failed.push(row)
          else {
            closed++
            if (row.ending) ending++
          }
        }
      }
    } catch (err) {
      setError(errorSentence(err))
      if (closed === 0) {
        setRunning(false)
        return
      }
    }
    setRunning(false)
    if (failed.length === 0 && closed === closes.length) {
      toast.success(markedSentence({ closed, ending }))
      onClose()
      return
    }
    setResult({ closed, ending, failed })
  }

  return (
    <MarkAllCompleteConfirm
      check={check}
      error={error}
      selected={selected}
      running={running}
      rechecking={rechecking}
      result={result}
      onSelect={setSelected}
      onRecheck={recheck}
      onConfirm={() => void confirm()}
      onCancel={onClose}
    />
  )
}

const warned = (row: RunReviewFinished) => Boolean(row.error) || row.warnings.length > 0

export function MarkAllCompleteConfirm({ check, error, selected, running, rechecking, result, onSelect, onRecheck, onConfirm, onCancel }: {
  /** Undefined while the server checks. */
  check: RunReviewFinishedResult | undefined
  error?: string
  /** Warned sessions the member chose to close anyway. */
  selected: Set<string>
  running: boolean
  /** A repeat of the check is on its way; what the last one said stays on screen. */
  rechecking: boolean
  result?: MarkAllResult
  onSelect: (selected: Set<string>) => void
  onRecheck: () => void
  onConfirm: () => void
  onCancel: () => void
}) {
  const cancel = useRef<HTMLButtonElement>(null)
  const [listed, setListed] = useState(false)
  const runs = useStore((s) => s.runs)
  const label = (row: RunReviewFinished) => (runs[row.run_id] ? runLabel(runs[row.run_id]) : row.title || row.run_id)
  const clean = check?.runs.filter((row) => !warned(row)) ?? []
  const left = check?.runs.filter(warned) ?? []
  const leftOut = left.filter((row) => !selected.has(row.run_id)).length
  const n = clean.length + left.length - leftOut
  // A failed check of every session, or of one, or one that ran out of time.
  const unchecked = check ? left.some((row) => row.error || row.warnings.some((w) => w.unconfirmed)) : Boolean(error)
  const checkAgain = unchecked && (
    <Button variant="quiet" size="sm" className="self-start text-ui-sm" busy={rechecking} disabled={running} onClick={onRecheck}>
      Check again
    </Button>
  )
  const toggle = (id: string) => {
    const next = new Set(selected)
    if (!next.delete(id)) next.add(id)
    onSelect(next)
  }
  return (
    <Dialog open onOpenChange={(next) => !running && !next && onCancel()}>
      <DialogContent
        className="grid-rows-[auto_minmax(0,1fr)_auto]"
        showCloseButton={!running}
        onOpenAutoFocus={(event) => {
          event.preventDefault()
          cancel.current?.focus()
        }}
      >
        <DialogHeader>
          <DialogTitle>{check ? `Mark ${sessions(n)} complete?` : error ? 'Mark all complete' : 'Checking sessions…'}</DialogTitle>
          <DialogDescription>
            Each is closed as completed, the same as Mark complete on its page. Only your own sessions are included.
          </DialogDescription>
        </DialogHeader>
        <div className="-mx-1 flex min-h-0 flex-col gap-3 overflow-y-auto px-1">
          {!check && !error && (
            <p className="flex items-center gap-2 text-ui text-muted">
              <Spinner size={12} /> Checking sessions for close warnings
            </p>
          )}
          {check && check.others > 0 && (
            <p className="text-ui leading-5 text-muted">
              {check.others === 1 ? '1 session of another member is not included.' : `${check.others} sessions of other members are not included.`}
            </p>
          )}
          {result && (
            <div role="alert" className="flex flex-col gap-1.5 text-ui-sm">
              {result.failed.length > 0
                ? <Callout tone="failed">{markedSentence(result)} {`${result.failed.length} ${result.failed.length === 1 ? 'was' : 'were'} not closed:`}</Callout>
                : <p className="text-text">{markedSentence(result)}</p>}
              {result.failed.length > 0 && (
                <InsetList aria-label="Sessions not closed" className="max-h-48 overflow-y-auto">
                  {result.failed.map((row) => (
                    <li key={row.run_id} className="flex min-w-0 shrink-0 flex-col gap-0.5 px-3 py-1.5">
                      <span className="truncate text-ui">{label(row)}</span>
                      <span className="break-words text-state-failed">{row.error?.message ?? 'Not closed'}</span>
                    </li>
                  ))}
                </InsetList>
              )}
            </div>
          )}
          {error && <Callout tone="failed" role="alert">{error}</Callout>}
          {check && !result && (
            <div className="flex min-w-0 flex-col divide-y divide-seam [&>section]:py-4 [&>section:first-child]:pt-0 [&>section:last-child]:pb-0">
              {left.length > 0 && (
                <section className="flex flex-col gap-1.5">
                  <SectionLabel as="h3">
                    {leftOut > 0
                      ? leftOut === 1 ? '1 has a close warning and is left out' : `${leftOut} have a close warning and are left out`
                      : left.length === 1 ? '1 has a close warning and is closing anyway' : `${left.length} have a close warning and are closing anyway`}
                  </SectionLabel>
                  <p className="text-ui-sm text-muted">Check a session to close it anyway.</p>
                  <InsetList aria-label="Sessions with a close warning" className="max-h-64 overflow-y-auto">
                    {left.map((row) => {
                      const id = `mark-all-${row.run_id}`
                      return (
                        <li key={row.run_id} className="flex min-w-0 shrink-0 gap-2.5 px-3 py-2">
                          <Checkbox id={id} className="mt-0.5" checked={selected.has(row.run_id)} disabled={running || rechecking} onCheckedChange={() => toggle(row.run_id)} />
                          <div className="flex min-w-0 flex-col gap-1">
                            <label htmlFor={id} className="truncate text-ui">{label(row)}</label>
                            <CloseWarningLines check={row} run={runs[row.run_id]} onLeave={onCancel} />
                          </div>
                        </li>
                      )
                    })}
                  </InsetList>
                  {checkAgain}
                </section>
              )}
              {clean.length > 0 && (
                <section className="flex flex-col gap-1.5">
                  <Button variant="quiet" size="sm" className="self-start text-ui-sm" aria-expanded={listed} onClick={() => setListed(!listed)}>
                    <ChevronRight aria-hidden className={cn('size-3.5', chevronTurn, listed && 'rotate-90')} />
                    {clean.length} without warnings
                  </Button>
                  {listed && (
                    <InsetList aria-label="Sessions without warnings" className="max-h-48 overflow-y-auto">
                      {clean.map((row) => (
                        <li key={row.run_id} className="flex min-w-0 shrink-0 px-3 py-1.5">
                          <span className="truncate text-ui">{label(row)}</span>
                        </li>
                      ))}
                    </InsetList>
                  )}
                </section>
              )}
            </div>
          )}
          {!check && checkAgain}
        </div>
        <DialogFooter>
          <Button ref={cancel} variant="secondary" className={focusRingShown} disabled={running} onClick={onCancel}>
            {result ? 'Close' : 'Cancel'}
          </Button>
          {!result && (
            <Button busy={running} disabled={!check || rechecking || n === 0} onClick={onConfirm}>
              Mark {n} complete
            </Button>
          )}
        </DialogFooter>
      </DialogContent>
    </Dialog>
  )
}
