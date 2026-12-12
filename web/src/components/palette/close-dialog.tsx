import { useRef, useState } from 'react'
import { toast } from 'sonner'
import { CloseWarnings, useCloseCheck } from '@/components/close-warnings'
import { Archive, GitMerge } from '@/components/icons'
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

type Outcome = 'merged' | 'abandoned'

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
    void perform(closeCommand(runID, outcome))
  }

  const warned = closeWarned(check)
  const variant = (outcome: Outcome) => (outcome === 'abandoned' ? (warned ? 'danger' : 'secondary') : warned ? 'secondary' : 'primary')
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
        className="max-h-[calc(100dvh-2rem)] max-w-[min(560px,calc(100%-2rem))] grid-rows-[auto_minmax(0,1fr)_auto] gap-0 overflow-hidden p-0">
        <DialogHeader className="min-w-0 border-b px-3 py-3 pr-10 sm:px-4">
          <DialogTitle>Close this session?</DialogTitle>
          {run && <p className="truncate text-ui-sm font-medium" title={runLabel(run)}>{runLabel(run)}</p>}
          <DialogDescription>
            The outcome is recorded and the session leaves the board. Its branch stays.
            {run && !isTerminal(run.status) && ` Its work is committed to the branch, then its sandbox is removed with the files git ignores and the processes in it.${canResumeEnded({ mode: run.mode, status: 'abandoned' }, cap) ? ' Resume starts a new sandbox on the branch.' : ''}`}
          </DialogDescription>
        </DialogHeader>
        <div className="flex min-h-0 min-w-0 flex-col gap-2 overflow-y-auto px-3 py-3 empty:hidden sm:px-4">
          {!check && <p className="text-ui-sm text-muted">Checking what closing affects…</p>}
          {check && run && <CloseWarnings check={check} run={run} onLeave={close} />}
        </div>
        <DialogFooter className="flex-col border-t px-3 py-3 sm:flex-row sm:flex-wrap sm:px-4">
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
        </DialogFooter>
      </DialogContent>
    </Dialog>
  )
}
