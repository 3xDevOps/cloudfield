import { useEffect, useRef, useState } from 'react'
import { toast } from 'sonner'
import { CloseWarningLines } from '@/components/close-warnings'
import { ChevronRight, TriangleAlert } from '@/components/icons'
import { Button } from '@/components/ui/button'
import { Checkbox } from '@/components/ui/checkbox'
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from '@/components/ui/dialog'
import { InsetList } from '@/components/ui/inset-list'
import { SectionLabel } from '@/components/ui/section-label'
import { Spinner } from '@/components/ui/spinner'
import { api } from '@/lib/api'
import { errorSentence } from '@/lib/format'
import { runLabel } from '@/lib/status'
import type { RunReviewFinished, RunReviewFinishedResult } from '@/lib/types'
import { cn, focusRingShown } from '@/lib/utils'
import { useStore } from '@/store'

/** The sessions one `run.review_finished` call closes at most. */
const perCall = 200

const sessions = (n: number) => `${n} ${n === 1 ? 'session' : 'sessions'}`

/** Mark all complete on a Finished: review header; `workspaceID` narrows it to one workspace, none to every one the member reaches. */
export function MarkAllComplete({ workspaceID }: { workspaceID?: string }) {
  const [open, setOpen] = useState(false)
  return (
    <>
      <Button variant="ghost" size="sm" onClick={() => setOpen(true)}>Mark all complete…</Button>
      {open && <MarkAllCompleteDialog workspaceID={workspaceID} onClose={() => setOpen(false)} />}
    </>
  )
}

/** Not closed: the sessions the server refused at the close, with how many it closed. */
export type MarkAllResult = { closed: number; failed: RunReviewFinished[] }

export function MarkAllCompleteDialog({ workspaceID, onClose }: { workspaceID?: string; onClose: () => void }) {
  const [check, setCheck] = useState<RunReviewFinishedResult>()
  const [error, setError] = useState<string>()
  const [selected, setSelected] = useState<Set<string>>(new Set())
  const [running, setRunning] = useState(false)
  const [result, setResult] = useState<MarkAllResult>()
  useEffect(() => {
    let live = true
    api.runReviewFinished(workspaceID ? { workspace_id: workspaceID } : {}).then(
      (read) => live && setCheck(read),
      (err: unknown) => live && setError(errorSentence(err)),
    )
    return () => {
      live = false
    }
  }, [workspaceID])

  const confirm = async () => {
    if (!check) return
    const ids = check.runs.filter((row) => !warned(row) || selected.has(row.run_id)).map((row) => row.run_id)
    setRunning(true)
    setError(undefined)
    let closed = 0
    const failed: RunReviewFinished[] = []
    try {
      for (let start = 0; start < ids.length; start += perCall) {
        const close = ids.slice(start, start + perCall)
        const res = await api.runReviewFinished({ close, acknowledge: close.filter((id) => selected.has(id)) })
        for (const row of res.runs) {
          if (row.closed) closed++
          else failed.push(row)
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
    if (failed.length === 0 && closed === ids.length) {
      toast.success(`Marked ${closed} complete`)
      onClose()
      return
    }
    setResult({ closed, failed })
  }

  return (
    <MarkAllCompleteConfirm
      check={check}
      error={error}
      selected={selected}
      running={running}
      result={result}
      onSelect={setSelected}
      onConfirm={() => void confirm()}
      onCancel={onClose}
    />
  )
}

const warned = (row: RunReviewFinished) => Boolean(row.error) || row.warnings.length > 0

export function MarkAllCompleteConfirm({ check, error, selected, running, result, onSelect, onConfirm, onCancel }: {
  /** Undefined while the server checks. */
  check: RunReviewFinishedResult | undefined
  error?: string
  /** Warned sessions the member chose to close anyway. */
  selected: Set<string>
  running: boolean
  result?: MarkAllResult
  onSelect: (selected: Set<string>) => void
  onConfirm: () => void
  onCancel: () => void
}) {
  const cancel = useRef<HTMLButtonElement>(null)
  const [listed, setListed] = useState(false)
  const runs = useStore((s) => s.runs)
  const label = (row: RunReviewFinished) => (runs[row.run_id] ? runLabel(runs[row.run_id]) : row.title || row.run_id)
  const clean = check?.runs.filter((row) => !warned(row)) ?? []
  const left = check?.runs.filter(warned) ?? []
  const n = clean.length + left.filter((row) => selected.has(row.run_id)).length
  const toggle = (id: string) => {
    const next = new Set(selected)
    if (!next.delete(id)) next.add(id)
    onSelect(next)
  }
  return (
    <Dialog open onOpenChange={(next) => !running && !next && onCancel()}>
      <DialogContent
        className="max-w-[min(480px,calc(100%-2rem))] grid-rows-[auto_minmax(0,1fr)_auto]"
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
              <Spinner className="size-3" /> Checking sessions for close warnings
            </p>
          )}
          {check && check.others > 0 && (
            <p className="text-ui leading-5 text-muted">
              {check.others === 1 ? '1 session of another member is not included.' : `${check.others} sessions of other members are not included.`}
            </p>
          )}
          {result && (
            <div role="alert" className="flex flex-col gap-1.5 text-ui-sm">
              <p className="text-text">
                Marked {result.closed} complete.{' '}
                {result.failed.length > 0 && `${result.failed.length} ${result.failed.length === 1 ? 'was' : 'were'} not closed:`}
              </p>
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
          {error && <p role="alert" className="break-words text-ui-sm text-state-failed">{error}</p>}
          {check && !result && (
            <div className="flex min-w-0 flex-col divide-y divide-seam [&>section]:py-4 [&>section:first-child]:pt-0 [&>section:last-child]:pb-0">
              {left.length > 0 && (
                <section className="flex flex-col gap-1.5">
                  <SectionLabel as="h3">
                    {left.length === 1 ? '1 has a close warning and is left out' : `${left.length} have a close warning and are left out`}
                  </SectionLabel>
                  <InsetList aria-label="Sessions with a close warning" className="max-h-64 overflow-y-auto">
                    {left.map((row) => {
                      const id = `mark-all-${row.run_id}`
                      const on = selected.has(row.run_id)
                      return (
                        <li key={row.run_id} className="flex min-w-0 shrink-0 gap-2.5 px-3 py-2">
                          <Checkbox id={id} className="mt-0.5" checked={on} disabled={running} onCheckedChange={() => toggle(row.run_id)} />
                          <div className="flex min-w-0 flex-col gap-1">
                            <label htmlFor={id} className="truncate text-ui">{label(row)}</label>
                            <CloseWarningLines check={row} run={runs[row.run_id]} onLeave={onCancel} />
                            <span className={cn('flex gap-2 text-ui-sm', on ? 'text-text' : 'text-muted')}>
                              <TriangleAlert aria-hidden className="mt-0.5 size-3.5 shrink-0 text-state-needs-you" />
                              {on ? 'Closing anyway.' : 'Check to close anyway.'}
                            </span>
                          </div>
                        </li>
                      )
                    })}
                  </InsetList>
                </section>
              )}
              {clean.length > 0 && (
                <section className="flex flex-col gap-1.5">
                  <Button variant="quiet" size="sm" className="self-start text-ui-sm" aria-expanded={listed} onClick={() => setListed(!listed)}>
                    <ChevronRight aria-hidden className={cn('size-3.5 transition-transform motion-reduce:transition-none', listed && 'rotate-90')} />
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
        </div>
        <DialogFooter>
          <Button ref={cancel} variant="secondary" className={focusRingShown} disabled={running} onClick={onCancel}>
            {result ? 'Close' : 'Cancel'}
          </Button>
          {!result && (
            <Button disabled={running || !check || n === 0} aria-busy={running} onClick={onConfirm}>
              {running && <Spinner className="size-3 text-current" />}
              Mark {n} complete
            </Button>
          )}
        </DialogFooter>
      </DialogContent>
    </Dialog>
  )
}
