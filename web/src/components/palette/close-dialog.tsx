import { useRef, useState } from 'react'
import { toast } from 'sonner'
import { CloseWarnings, useCloseCheck } from '@/components/close-warnings'
import { Archive, Check, CircleCheck, GitMerge } from '@/components/icons'
import { Button } from '@/components/ui/button'
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from '@/components/ui/dialog'
import { closeChangedText, closeState, closeWarned } from '@/lib/close-check'
import { canResumeEnded, closeCommand, useCommandRunner } from '@/lib/commands'
import { runLabel } from '@/lib/status'
import { useReturnFocus } from '@/lib/hooks'
import { focusRingShown } from '@/lib/utils'
import { useStore } from '@/store'
import { useCapability } from '@/store/hooks'
import { isTerminal } from '@/store/runs'

type Outcome = 'completed' | 'merged' | 'abandoned'

export function CloseDialog() {
  const returnFocus = useReturnFocus()
  const runID = useStore((s) => s.paletteRunID)
  const run = useStore((s) => (s.paletteRunID ? s.runs[s.paletteRunID] : undefined))
  const close = useStore((s) => s.closePaletteDialog)
  const perform = useCommandRunner()
  const cap = useCapability()
  // The session as the check is asked about it: a change while it runs makes
  // its warnings stale, so the close is dropped.
  const [asked] = useState(() => (runID ? closeState(useStore.getState().runs[runID]) : ''))
  const check = useCloseCheck(runID)
  const cancel = useRef<HTMLButtonElement>(null)

  // The page shows the end's progress from the server's sandbox state, and the runner the server's answer.
  const finish = (outcome: Outcome) => {
    if (!runID) return
    close()
    if (closeState(useStore.getState().runs[runID]) !== asked) {
      toast.info(closeChangedText)
      return
    }
    if (outcome === 'completed') {
      void perform({ id: 'complete', label: 'Mark complete', Icon: Check, done: 'Marked complete', perform: (d) => d.api.runReview(runID, 'complete') })
    } else {
      void perform(closeCommand(runID, outcome))
    }
  }

  const canComplete = cap.hasMethod('run.review') && (run?.status === 'running' || run?.status === 'needs-attention')
  const warned = closeWarned(check, 'completed')
  const primary = canComplete ? 'completed' : 'merged'
  const variant = (outcome: Outcome) => (outcome === 'abandoned' && warned ? 'danger' : warned || primary !== outcome ? 'secondary' : 'primary')
  const label = (outcome: Outcome) => (check ? `Close as ${outcome}` : 'Checking…')

  return (
    <Dialog open onOpenChange={close}>
      <DialogContent
        {...returnFocus}
        onOpenAutoFocus={(event) => {
          returnFocus.onOpenAutoFocus()
          event.preventDefault()
          cancel.current?.focus()
        }}
        size="lg"
        className="grid-rows-[auto_minmax(0,1fr)_auto] gap-0 overflow-hidden p-0">
        <DialogHeader className="min-w-0 border-b px-3 py-3 pr-10 sm:px-4" icon={<CircleCheck />}>
          <DialogTitle>Close this session?</DialogTitle>
          {run && <p className="truncate text-ui font-medium text-text" title={runLabel(run)}>{runLabel(run)}</p>}
          <DialogDescription>
            Closing does not push, merge or close a pull request.
            {canComplete && ' Mark complete to finish without reporting a merge or abandoning the task.'}
            {run && !isTerminal(run.status) && ` Cloudfield saves the work, then removes the sandbox, including ignored files and running processes.${canResumeEnded({ mode: run.mode, status: 'abandoned' }, cap) ? ' Resume starts a new sandbox from the saved work.' : ''}`}
          </DialogDescription>
        </DialogHeader>
        <div className="flex min-h-0 min-w-0 flex-col gap-2 overflow-y-auto px-3 py-3 empty:hidden sm:px-4">
          {!check && <p className="text-ui-sm text-muted">Checking what closing affects…</p>}
          {check && run && <CloseWarnings check={check} run={run} onLeave={close} />}
        </div>
        <DialogFooter className="flex-col border-t px-3 py-3 sm:px-4 md:flex-row md:flex-wrap">
          <Button ref={cancel} variant="secondary" className={focusRingShown} onClick={close}>
            Cancel
          </Button>
          <Button variant={variant('abandoned')} disabled={!check} onClick={() => finish('abandoned')}>
            <Archive aria-hidden />
            {label('abandoned')}
          </Button>
          <Button variant={variant('merged')} disabled={!check} onClick={() => finish('merged')}>
            <GitMerge aria-hidden />
            {label('merged')}
          </Button>
          {canComplete && (
            <Button variant={variant('completed')} disabled={!check} onClick={() => finish('completed')}>
              <Check aria-hidden /> Mark complete
            </Button>
          )}
        </DialogFooter>
      </DialogContent>
    </Dialog>
  )
}
