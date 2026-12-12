import { useState } from 'react'
import { useLoginUsage } from '@/components/agents/agent-usage'
import { codexMethod, useCodexLogin, useNamedCodex } from '@/components/agents/codex-login'
import { RemainingMeters } from '@/components/agents/remaining-meters'
import { Button } from '@/components/ui/button'
import { Callout } from '@/components/ui/callout'
import { Label } from '@/components/ui/label'
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from '@/components/ui/select'
import { api } from '@/lib/api'
import type { AgentInfo, Permission } from '@/lib/types'
import { currentWindows } from '@/routes/settings/usage'
import { useCapability } from '@/store/hooks'
import type { LaunchDraft } from './draft'
import { useOwnLogins } from './login-picker'

export function useCodexPicker({ agent, owner, account, permission, open, initial, disabled, onChange }: {
  agent?: AgentInfo
  owner: string
  account: string
  permission: Permission
  open: boolean
  initial: LaunchDraft['codexLogin']
  disabled: boolean
  onChange: () => void
}) {
  const caps = useCapability()
  const [pick, setPick] = useState(initial)
  const [attempt, setAttempt] = useState(0)
  const supported = useNamedCodex() && caps.hasMethod('run.launch')
  const binding = useCodexLogin(api, !!pick, 'picker')
  const offered = open && !binding.waiting && supported && account === owner && agent?.name === 'codex' && agent.source === 'shipped' && agent.installed === true
  const read = useOwnLogins(api, offered, attempt, 'codex')
  const named = read?.logins?.filter((item) => item.id.startsWith('lgn-')) ?? []
  const selected = named.find((item) => item.id === pick?.id && item.kind === pick.kind && item.name === pick.name)
  const incompatible = !!pick && (!offered || binding.changed || pick.owner !== owner)
  const reason = !pick ? undefined
    : binding.changed ? 'The connection or account changed. Reload Cloudfield to check this login or clear it.'
    : binding.waiting ? 'Waiting for the live Cloudfield connection to check this login.'
    : incompatible ? 'A private Codex login requires the same server, your account and the shipped Codex agent. Restore that selection or clear the login.'
      : permission === 'isolated' ? 'Private Codex logins require Default or Root permission. Change Permission or choose the default login.'
        : read?.addedRefused || selected?.problem || (read?.logins && !selected ? `Login ${pick.name} was removed or changed. Pick another login.` : undefined)
  const blocked = !!pick && (!binding.bound || !!reason || !selected)
  const metered = !blocked && caps.hasMethod('account.usage') && selected?.kind === 'subscription' ? selected : undefined
  const usage = useLoginUsage(api, metered ? [metered] : undefined, false, 'codex')
  const row = metered && usage[metered.id]
  const windows = currentWindows(row?.provider, Date.now())

  const verify = async () => {
    if (!pick || blocked) throw new Error('Check the selected Codex login before launching.')
    const list = await api.agentLoginState('codex')
    const agents = await binding.read()
    if (!binding.stillHere() || !agents?.some((item) => item.name === 'codex' && item.installed && item.source === 'shipped')) {
      throw new Error('Cloudfield could not confirm the same server, account and Codex agent. Reload before launching.')
    }
    const current = list.logins.find((item) => item.id === pick.id)
    if (list.agent !== 'codex' || list.added_refused || !current || current.kind !== pick.kind || current.name !== pick.name || current.problem) {
      setAttempt((n) => n + 1)
      throw new Error(list.added_refused || current?.problem || `Login ${pick.name} was removed or changed. Check your Codex logins.`)
    }
  }
  const clear = () => {
    if (binding.changed) setAttempt((n) => n + 1)
    setPick(undefined)
    onChange()
  }
  const field = (pick || offered && (named.length || read?.error)) ? (
    <div className="flex min-w-0 flex-col gap-1">
      {incompatible || !read?.logins ? (
        <div className="flex flex-wrap items-center justify-between gap-1">
          <span className="text-ui font-medium">Login {pick && !incompatible && pick.name}</span>
          {pick && <Button type="button" size="sm" variant="secondary" disabled={disabled} onClick={clear}>Clear private Codex login</Button>}
        </div>
      ) : (
        <>
          <Label htmlFor="launch-codex-login">Login</Label>
          <Select disabled={disabled} value={pick ? selected?.id ?? '' : 'default'} onValueChange={(id) => {
            if (id === 'default') return clear()
            const item = named.find((login) => login.id === id)
            if (item?.kind !== 'subscription' && item?.kind !== 'api_key') return
            setPick({ id, name: item.name, owner, kind: item.kind })
            onChange()
          }}>
            <SelectTrigger id="launch-codex-login" className="w-full min-w-0"><SelectValue placeholder="Pick a login" /></SelectTrigger>
            <SelectContent className="max-w-(--radix-select-trigger-width)">
              <SelectItem value="default">Default login</SelectItem>
              {named.map((item) => (
                <SelectItem key={item.id} value={item.id} description={`Private · ${codexMethod(item)}`}
                  disabled={!!read.addedRefused || !['api_key', 'subscription'].includes(item.kind ?? '')}>{item.name}</SelectItem>
              ))}
            </SelectContent>
          </Select>
        </>
      )}
      {read?.error ? (
        <Callout tone="failed" role="alert" actions={<Button type="button" variant="secondary" size="sm" onClick={() => setAttempt((n) => n + 1)}>Retry login read</Button>}>
          Your Codex logins could not be read. {read.error}
        </Callout>
      ) : reason || read?.addedRefused ? (
        <p role="alert" className="text-ui-sm wrap-anywhere text-state-failed">{reason || read?.addedRefused}</p>
      ) : pick && !read ? <p role="status">Reading your Codex logins…</p> : selected && (
        <>
          <p className="text-ui-sm text-muted">Private login · {codexMethod(selected)}. {selected.kind === 'subscription' && 'One session at a time. '}This session stays on this login without fallback.</p>
          {row && (row.error || row.provider?.error) && <p className="text-ui-sm wrap-anywhere text-muted">{windows.length ? 'Last read, not current' : 'Usage unavailable'}: {row.error || row.provider?.error}</p>}
          {windows.length > 0 && <RemainingMeters label={`Login ${selected.name}`} windows={windows} now={Date.now()} compact />}
        </>
      )}
    </div>
  ) : null
  return { pick, selected, blocked, field, verify }
}
