import { useEffect, useRef, useState } from 'react'
import { enhancedSupported, label, ready } from '@/components/agents/agent-copy'
import { ArrowRightLeft } from '@/components/icons'
import { launchable } from '@/components/launch/agent-picker'
import type { ExtraItem } from '@/components/run-actions'
import { AgentGlyph } from '@/components/ui/agent-glyph'
import { Button } from '@/components/ui/button'
import { Checkbox } from '@/components/ui/checkbox'
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from '@/components/ui/dialog'
import { Label } from '@/components/ui/label'
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from '@/components/ui/select'
import { api } from '@/lib/api'
import { errorSentence } from '@/lib/format'
import { allowed } from '@/lib/permissions'
import { runLoginName } from '@/lib/run-account'
import { useAgentList } from '@/routes/agents/use-agents'
import type { AgentTerminal } from '@/routes/run/agent-terminal'
import { useStore } from '@/store'
import { useCapability, useSelf, useStale } from '@/store/hooks'
import type { RunRecord } from '@/store/runs'
import { sessionLease } from '@/store/session-stream'

export function useHarnessSwitch(run: RunRecord, agent: AgentTerminal, agentName: string): { item: ExtraItem | null; dialog: React.ReactNode } {
  const supported = useStore((s) => s.info?.features?.includes('harness-switch'))
  const cap = useCapability()
  const self = useSelf(run.workspace_id)
  const stale = useStale()
  const paused = useStore((s) => s.pausedRuns[run.id])
  const [source, setSource] = useState<string>()
  const opener = useRef<HTMLElement | null>(null)
  const offered = supported && cap.hasMethod('run.harness.switch') && cap.hasMethod('agent.list') &&
    run.mode === 'acp' && agent.steerable && !run.parent_run_id && run.permission !== 'isolated' && self.id === run.member_id &&
    (!run.account_member_id || run.account_member_id === self.id) && !runLoginName(run) &&
    allowed('steer', self, { owner: run.member_id, protected: run.protected })
  useEffect(() => setSource(undefined), [run.id, run.harness, offered])
  const blocked = stale ? 'Reconnect to switch agents.'
    : paused || (run.sandbox && run.sandbox.state !== 'awake') ? 'Resume the session first.'
    : run.switching ? 'A switch is in progress.'
    : agent.leaseHolder && (!agent.localControl || agent.reopening || agent.leaseHolder !== self.id) ? 'Take control here to switch agents.'
    : undefined
  return {
    item: offered ? {
      id: 'harness-switch', label: 'Switch agent…', Icon: ArrowRightLeft,
      disabled: Boolean(blocked), description: blocked,
      onSelect: (returnTo) => {
        opener.current = returnTo
        setSource(run.harness)
      },
    } : null,
    dialog: offered && source === run.harness && (
      <HarnessSwitch run={run} agentName={agentName} blocked={blocked} close={() => setSource(undefined)} returnFocus={(event) => {
        event.preventDefault()
        opener.current?.focus()
      }} />
    ),
  }
}

function HarnessSwitch({ run, agentName, blocked, close, returnFocus }: {
  run: RunRecord
  agentName: string
  blocked?: string
  close: () => void
  returnFocus: (event: Event) => void
}) {
  const { agents, error: readError, reload } = useAgentList(api, true)
  const working = useStore((s) => s.acpSessions[run.id]?.state?.turn_in_flight ?? run.state === 'working')
  const choices = agents?.filter((entry) => entry.name !== run.harness && enhancedSupported(entry) && entry.enhanced_installed && ready(entry) && launchable(entry))
  const [target, setTarget] = useState('')
  const selected = choices?.find((entry) => entry.name === target && !entry.requires_new_vm)
  const [carry, setCarry] = useState(false)
  const [error, setError] = useState('')
  const [busy, setBusy] = useState(false)
  const submitting = useRef(false)
  const submit = async () => {
    if (!selected || blocked || readError || submitting.current) return
    submitting.current = true
    setBusy(true)
    setError('')
    try {
      const next = await api.runHarnessSwitch(run.id, selected.name, carry, sessionLease(useStore, run.id))
      useStore.getState().upsertRun(next)
      close()
    } catch (err) {
      setError(errorSentence(err))
    } finally {
      submitting.current = false
      setBusy(false)
    }
  }

  return (
    <Dialog open onOpenChange={(open) => { if (!open && !submitting.current) close() }}>
      <DialogContent showCloseButton={!busy} onCloseAutoFocus={returnFocus}>
        <DialogHeader icon={<ArrowRightLeft />}>
          <DialogTitle>Switch agent</DialogTitle>
          <DialogDescription>{working && `Switching stops ${agentName}’s current turn. `}Your files, branch and chat history stay here. Send a message to start the new conversation.</DialogDescription>
        </DialogHeader>
        {readError ? (
          <div className="flex flex-col items-start gap-2">
            <p role="alert" className="break-words text-ui-sm text-state-failed">{readError}</p>
            <Button variant="secondary" size="sm" onClick={reload}>Retry</Button>
          </div>
        ) : !choices ? <p role="status">Loading agents…</p> : !choices.length ? (
          <p className="text-ui-sm text-muted">No other Enhanced agent is ready. Install an Enhanced agent and sign in on the Agents page.</p>
        ) : (
          <>
            <div className="flex min-w-0 flex-col gap-2">
              <Label htmlFor="new-agent">New agent</Label>
              <Select value={selected?.name ?? ''} disabled={busy} onValueChange={(value) => {
                setTarget(value)
                setCarry(false)
                setError('')
              }}>
                <SelectTrigger id="new-agent"><SelectValue placeholder="Choose an Enhanced agent" /></SelectTrigger>
                <SelectContent>
                  {choices.map((entry) => (
                    <SelectItem key={entry.name} value={entry.name} disabled={entry.requires_new_vm}>
                      <span className="inline-flex items-center gap-2"><AgentGlyph agent={entry.glyph ?? entry.name} colored className="size-4" />{label(entry)}{entry.requires_new_vm && ' · Needs a new VM'}</span>
                    </SelectItem>
                  ))}
                </SelectContent>
              </Select>
              <p className="text-ui-sm text-muted">Uses your default login and the agent’s default model and effort.</p>
            </div>
            <div className="flex items-start gap-2">
              <Checkbox id="carry-context" className="mt-0.5" checked={carry} disabled={busy || !selected} onCheckedChange={(value) => setCarry(value === true)} aria-describedby="context-details" />
              <div className="space-y-1">
                <Label htmlFor="carry-context">Carry over context</Label>
                <p id="context-details" className="text-ui-sm text-muted">Add the task, last report, up to 10 recent messages from people and branch details to the first prompt. No tool output or system prompts.</p>
              </div>
            </div>
          </>
        )}
        {(error || (!busy && blocked)) && <p role="alert" className="break-words text-ui-sm text-state-failed">{error || blocked}</p>}
        <DialogFooter>
          <Button variant="secondary" disabled={busy} onClick={close}>Cancel</Button>
          {choices?.length === 0 && !readError ? (
            <Button onClick={() => { close(); useStore.getState().navigate('agents') }}>Set up agents</Button>
          ) : (
            <Button disabled={busy || !selected || Boolean(blocked || readError)} onClick={() => void submit()}>{busy ? 'Switching…' : 'Switch agent'}</Button>
          )}
        </DialogFooter>
      </DialogContent>
    </Dialog>
  )
}
