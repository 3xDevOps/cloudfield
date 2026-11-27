import { useEffect, useState } from 'react'
import { Button } from '@/components/ui/button'
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle, DialogTrigger } from '@/components/ui/dialog'
import { Label } from '@/components/ui/label'
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from '@/components/ui/select'
import { Textarea } from '@/components/ui/textarea'
import { api } from '@/lib/api'
import { errorSentence } from '@/lib/format'
import type { AgentInfo, Member } from '@/lib/types'
import type { AgentTerminal } from '@/routes/run/agent-terminal'
import { useStore } from '@/store'
import { useCapability } from '@/store/hooks'
import type { RunRecord } from '@/store/runs'

export function AgentSwitch({ run, terminal }: { run: RunRecord; terminal: AgentTerminal }) {
  const owner = useStore((s) => s.info?.member.id) === run.member_id
  const supported = useCapability().hasMethod('run.agent.switch')
  const [open, setOpen] = useState(false)
  if (!owner || !supported || (run.mode !== 'acp' && run.mode !== 'tui') ||
    (run.status !== 'running' && run.status !== 'needs-attention')) return null
  const title = run.mode === 'acp' ? 'Switch agent or account' : 'Switch account'
  return (
    <Dialog open={open} onOpenChange={setOpen}>
      <DialogTrigger asChild><Button size="sm" variant="secondary">{title}</Button></DialogTrigger>
      {open && <SwitchDialog run={run} terminal={terminal} title={title} close={() => setOpen(false)} />}
    </Dialog>
  )
}

function SwitchDialog({ run, terminal, title, close }: { run: RunRecord; terminal: AgentTerminal; title: string; close: () => void }) {
  const current = run.account_member_id || run.member_id
  const [accounts, setAccounts] = useState<Member[]>([])
  const [account, setAccount] = useState(current)
  const [agent, setAgent] = useState('')
  const [agents, setAgents] = useState<AgentInfo[]>([])
  const [handoff, setHandoff] = useState('')
  const [accountError, setAccountError] = useState('')
  const [agentError, setAgentError] = useState('')
  const [error, setError] = useState('')
  const [retry, setRetry] = useState(0)
  const [loading, setLoading] = useState(true)
  const [busy, setBusy] = useState(false)

  useEffect(() => {
    let active = true
    void api.accountList().then(({ accounts }) => {
      if (active) setAccounts(accounts)
    }, (err: unknown) => {
      if (active) setAccountError(errorSentence(err))
    })
    return () => { active = false }
  }, [])

  useEffect(() => {
    let active = true
    void api.agentList(account).then((agents) => {
      if (!active) return
      const available = agents.filter((item) => !item.own_account_only && !item.login_missing && !item.unavailable &&
        (run.mode === 'acp' ? item.enhanced_installed === true : item.installed === true && item.name === run.harness))
      setAgents(available)
      setAgent(available.some((item) => item.name === run.harness) ? run.harness : '')
      setLoading(false)
    }, (err: unknown) => {
      if (!active) return
      setAgentError(errorSentence(err))
      setLoading(false)
    })
    return () => { active = false }
  }, [account, retry, run.harness, run.mode])

  const changeAccount = (next: string) => {
    if (next === account) return
    setLoading(true)
    setAgent('')
    setAgents([])
    setAgentError('')
    setError('')
    setAccount(next)
  }
  const submit = async () => {
    const held = terminal.roomControl
    setBusy(true)
    setError('')
    try {
      const next = await api.runAgentSwitch(run.id, account, agent, handoff, held?.has_control
        ? { control_session_id: held.control_session_id, control_generation: held.control_generation }
        : undefined)
      useStore.getState().upsertRun(next)
      close()
    } catch (err) {
      setError(errorSentence(err))
      setBusy(false)
    }
  }

  return (
    <DialogContent
      showCloseButton={!busy}
      onEscapeKeyDown={(event) => { if (busy) event.preventDefault() }}
      onPointerDownOutside={(event) => { if (busy) event.preventDefault() }}
    >
      <DialogHeader>
        <DialogTitle>{title}</DialogTitle>
        <DialogDescription>The sandbox restarts and running processes stop. Your checkout stays in place.
          {run.mode === 'acp' && ' A different agent starts a new conversation.'}
        </DialogDescription>
      </DialogHeader>
      <div className="flex flex-col gap-3">
        <div>
          <Label htmlFor="switch-account">Account</Label>
          <Select value={accounts.some((item) => item.id === account) ? account : ''} onValueChange={changeAccount} disabled={busy || accounts.length === 0}>
            <SelectTrigger id="switch-account"><SelectValue placeholder="Choose an account" /></SelectTrigger>
            <SelectContent>{accounts.map((item) => <SelectItem key={item.id} value={item.id}>{item.display_name}</SelectItem>)}</SelectContent>
          </Select>
        </div>
        {run.mode === 'acp' && (
          <>
            <div>
              <Label htmlFor="switch-agent">Agent</Label>
              <Select value={agent} onValueChange={setAgent} disabled={busy || loading || agents.length === 0}>
                <SelectTrigger id="switch-agent"><SelectValue placeholder={loading ? 'Loading agents…' : agents.length > 0 ? 'Choose an agent' : 'No available agents'} /></SelectTrigger>
                <SelectContent>{agents.map((item) => <SelectItem key={item.name} value={item.name}>{item.display_name ?? item.name}</SelectItem>)}</SelectContent>
              </Select>
            </div>
            <div>
              <Label htmlFor="switch-handoff">Handoff notes (optional)</Label>
              <Textarea id="switch-handoff" value={handoff} onChange={(event) => setHandoff(event.target.value)} disabled={busy} />
            </div>
          </>
        )}
        {(accountError || error) && <p role="alert" className="text-ui-sm text-state-failed">{accountError || error}</p>}
        {agentError && (
          <div className="flex items-start gap-2">
            <p role="alert" className="min-w-0 flex-1 break-words text-ui-sm text-state-failed">{agentError}</p>
            <Button size="sm" variant="secondary" onClick={() => {
              setLoading(true)
              setAgentError('')
              setRetry((attempt) => attempt + 1)
            }}>Retry</Button>
          </div>
        )}
        {!loading && !agentError && agents.length === 0 && <p className="text-ui-sm text-muted">No available agents on this account.</p>}
      </div>
      <DialogFooter>
        <Button variant="secondary" disabled={busy} onClick={close}>Cancel</Button>
        <Button disabled={busy || loading || !agent || !accounts.some((item) => item.id === account) || (account === current && agent === run.harness)} onClick={() => void submit()}>
          {busy ? 'Switching…' : 'Switch'}
        </Button>
      </DialogFooter>
    </DialogContent>
  )
}
