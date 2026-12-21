import { useEffect, useRef, useState } from 'react'
import { ArrowRightLeft } from '@/components/icons'
import type { ExtraItem } from '@/components/run-actions'
import { Button } from '@/components/ui/button'
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from '@/components/ui/dialog'
import { Label } from '@/components/ui/label'
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from '@/components/ui/select'
import { api } from '@/lib/api'
import type { RunSubscription } from '@/lib/api'
import { errorSentence } from '@/lib/format'
import { memberName } from '@/lib/member-name'
import { runLoginName } from '@/lib/run-account'
import { useStore } from '@/store'
import type { SessionLease } from '@/lib/session-types'
import type { AgentTerminal } from '@/routes/run/agent-terminal'
import { useCapability, useSelf, useStale } from '@/store/hooks'
import type { RunRecord } from '@/store/runs'

export function useSubscriptionSwitch(run: RunRecord, agent: AgentTerminal): { item: ExtraItem | null; dialog: React.ReactNode } {
  const [open, setOpen] = useState(false)
  const opener = useRef<HTMLElement | null>(null)
  const cap = useCapability()
  const supported = useStore((s) => s.info?.features?.includes('subscription-switch'))
  const self = useSelf(run.workspace_id)
  const stale = useStale()
  const paused = useStore((s) => s.pausedRuns[run.id])
  const held = agent.roomControl
  const lease = held?.has_control
    ? { control_session_id: held.control_session_id, control_generation: held.control_generation }
    : undefined
  const offered = supported && self.id === run.member_id &&
    cap.hasMethod('run.subscription.list') && cap.hasMethod('run.subscription.switch') &&
    (run.status === 'running' || run.status === 'needs-attention') &&
    (run.mode === 'acp' || run.mode === 'tui') && (run.harness === 'claude' || run.harness === 'codex')
  return {
    item: offered ? {
      id: 'subscription-switch',
      label: 'Switch subscription…',
      Icon: ArrowRightLeft,
      disabled: stale || paused || Boolean(run.switching),
      onSelect: (returnTo) => {
        opener.current = returnTo
        setOpen(true)
      },
    } : null,
    dialog: open && (
      <SubscriptionSwitch run={run} lease={lease} close={() => setOpen(false)} returnFocus={(event) => {
        event.preventDefault()
        opener.current?.focus()
      }} />
    ),
  }
}

function SubscriptionSwitch({ run, lease, close, returnFocus }: {
  run: RunRecord
  lease?: SessionLease
  close: () => void
  returnFocus: (event: Event) => void
}) {
  const currentOwner = useStore((s) => memberName(s, run.account_member_id || run.member_id))
  const login = runLoginName(run)
  const current = login ? `${currentOwner} (${login})` : currentOwner
  const [choices, setChoices] = useState<RunSubscription[] | null>(null)
  const [readError, setReadError] = useState('')
  const [error, setError] = useState('')
  const [attempt, setAttempt] = useState(0)
  const [value, setValue] = useState('')
  const [busy, setBusy] = useState(false)
  const submitting = useRef(false)

  useEffect(() => {
    let live = true
    void api.runSubscriptionList(run.id).then((items) => {
      if (live) setChoices(items)
    }, (err: unknown) => {
      if (live) setReadError(errorSentence(err))
    })
    return () => { live = false }
  }, [run.id, attempt])

  const key = (choice: RunSubscription) => JSON.stringify([choice.account_member_id, choice.login])
  const selected = choices?.find((choice) => key(choice) === value && !choice.refusal)
  const submit = async () => {
    if (!selected || submitting.current) return
    submitting.current = true
    setBusy(true)
    setError('')
    try {
      const next = await api.runSubscriptionSwitch(run.id, selected, lease)
      useStore.getState().upsertRun(next)
      close()
    } catch (err: unknown) {
      setError(errorSentence(err))
    } finally {
      submitting.current = false
      setBusy(false)
    }
  }

  return (
    <Dialog open onOpenChange={(open) => { if (!open && !submitting.current) close() }}>
      <DialogContent
        showCloseButton={!busy}
        onCloseAutoFocus={returnFocus}
        onEscapeKeyDown={(event) => { if (busy) event.preventDefault() }}
        onPointerDownOutside={(event) => { if (busy) event.preventDefault() }}
      >
        <DialogHeader icon={<ArrowRightLeft />}>
          <DialogTitle>Switch subscription</DialogTitle>
          <DialogDescription>The agent continues this conversation on the subscription you pick. The sandbox restarts and running processes stop; your checkout stays.</DialogDescription>
        </DialogHeader>
        <div className="flex min-w-0 flex-col gap-2">
          <div className="mb-2 flex flex-col gap-1">
            <p className="text-ui-sm text-muted">Current subscription</p>
            <p className="text-ui">{current}</p>
          </div>
          {readError ? (
            <>
              <p role="alert" className="break-words text-ui-sm text-state-failed">{readError}</p>
              <Button variant="secondary" size="sm" className="self-start" onClick={() => {
                setReadError('')
                setAttempt((n) => n + 1)
              }}>Retry</Button>
            </>
          ) : (
            <>
              <Label htmlFor="subscription-choice">New subscription</Label>
              <Select value={value} onValueChange={setValue} disabled={busy || !choices?.length}>
                <SelectTrigger id="subscription-choice"><SelectValue placeholder={choices === null ? 'Loading subscriptions…' : 'Choose a subscription'} /></SelectTrigger>
                <SelectContent>
                  {choices?.map((choice) => (
                    <SelectItem key={key(choice)} value={key(choice)} disabled={Boolean(choice.refusal)} description={choice.refusal}>{choice.label}</SelectItem>
                  ))}
                </SelectContent>
              </Select>
              {choices?.every((choice) => choice.refusal) && <p className="text-ui-sm text-muted">No other subscription is available for this session. Add one with <strong className="font-medium text-text">Add login</strong> on the Agents page.</p>}
            </>
          )}
          {error && <p role="alert" className="break-words text-ui-sm text-state-failed">{error}</p>}
        </div>
        <DialogFooter>
          <Button variant="secondary" disabled={busy} onClick={close}>Cancel</Button>
          <Button disabled={!selected || busy} onClick={() => void submit()}>{busy ? 'Switching…' : 'Switch subscription'}</Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  )
}
