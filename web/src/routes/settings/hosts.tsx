import { type ReactNode, useId, useMemo, useRef, useState } from 'react'
import { Trash2 } from '@/components/icons'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import { Callout } from '@/components/ui/callout'
import { Checkbox } from '@/components/ui/checkbox'
import { Code } from '@/components/ui/code'
import { Collapsible, CollapsibleContent, CollapsibleTrigger } from '@/components/ui/collapsible'
import { CopyButton } from '@/components/ui/copy-button'
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from '@/components/ui/dialog'
import { Input } from '@/components/ui/input'
import { ChoiceCard, RadioGroup } from '@/components/ui/radio'
import { RelativeTime } from '@/components/ui/relative-time'
import type { NoticeTone } from '@/components/ui/status-dot'
import { Switch } from '@/components/ui/switch'
import { verbatim } from '@/components/update-banner-shared'
import { ApiError, type Api } from '@/lib/api'
import { message } from '@/lib/format'
import { runLabel } from '@/lib/status'
import type { Host, HostMode } from '@/lib/types'
import { cn } from '@/lib/utils'
import { lostWithMachine } from '@/routes/run/machine-callout'
import { MachinesOff } from '@/routes/settings/add-machine'
import { SettingRow, settingsCard, TryAgain } from '@/routes/settings/layout'
import { gib, Room } from '@/routes/settings/room'
import { useStore } from '@/store'
import { useIsSuperAdmin, useMachineManagement } from '@/store/hooks'
import { takesNoneShort } from '@/store/machines'
import { isTerminal, type RunRecord } from '@/store/runs'

export type HostsClient = Pick<Api, 'hostList' | 'hostSet' | 'hostRemove' | 'hostWorkspaceSet' | 'hostMemberSet'>

type Chosen = Exclude<HostMode, 'joined'>

const modes: Chosen[] = ['on', 'named', 'off']

const modeLabel: Record<HostMode, string> = { joined: 'Not turned on yet', off: 'Off', named: 'Only when picked', on: 'On' }

const modeMeaning: Record<Chosen, string> = {
  on: 'New sessions start here when it has the most room.',
  named: 'Takes a session only when its launch picks this machine.',
  off: 'Takes no new session. The ones on it stay until they end.',
}

/** What a super admin accepts by turning a machine on. */
const loginsReadable = 'The administrator of that machine can read the logins of the sessions it runs.'

const sessionCount = (n: number) => `${n} ${n === 1 ? 'session' : 'sessions'}`

const failure = cn(verbatim, 'max-h-48')

/** A call that changes a host: busy while it runs, its error kept until the next try. */
function useChange() {
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
  const [reason, setReason] = useState<unknown>()
  const run = async (call: () => Promise<unknown>, done: () => void) => {
    setBusy(true)
    setError('')
    try {
      await call()
      done()
    } catch (err) {
      setError(message(err))
      setReason(err instanceof ApiError ? err.data?.reason : undefined)
    } finally {
      setBusy(false)
    }
  }
  return { busy, error, reason, run }
}

export function Hosts({ hosts, error, client, refresh, readAt, live, patch }: {
  hosts: Host[] | null
  error: string
  readAt: string
  live: boolean
  client: HostsClient
  refresh: () => void
  /** Applies a saved change to the list before the next read; null drops the host. */
  patch: (id: string, change: Partial<Host> | null) => void
}) {
  const off = useStore((s) => s.machinesOff)
  return (
    <>
      <p className="text-ui-sm text-muted">
        Your sessions can run on the main machine and any machine you allow. The one with the most room takes the next session.
      </p>
      {error && (
        <Callout tone="failed" role="alert" title={hosts ? 'Could not read the machines; what is below is from the last good read' : 'Could not read the machines'} actions={<TryAgain onClick={refresh} />}>
          <p className="font-code text-ui-sm whitespace-pre-wrap [overflow-wrap:anywhere]">{error}</p>
        </Callout>
      )}
      {!live && readAt && <p role="status" className="text-ui-sm text-muted">Not connected to the main machine, so the machines below are as read <RelativeTime at={readAt} />.</p>}
      {off && <MachinesOff title="No session runs on these machines yet" text={off} />}
      {hosts && [...hosts].sort((a, b) => Number(stateOf(b).problem) - Number(stateOf(a).problem)).map((h) => <HostSection key={h.id} host={h} client={client} refresh={refresh} patch={(change) => patch(h.id, change)} />)}
    </>
  )
}

/** The one state a machine's header shows, and whether a person should look. */
function stateOf(h: Host): { tone: NoticeTone; word: string; problem: boolean } {
  if (h.mode === 'joined') return { tone: 'warning', word: 'Not checked yet', problem: true }
  if (h.link === 'unreachable') return { tone: 'warning', word: 'Unreachable', problem: true }
  if (h.link === 'never') return { tone: 'neutral', word: 'Not connected', problem: true }
  if (h.takes_none) return { tone: 'warning', word: 'No new sessions', problem: true }
  return { tone: 'done', word: 'Connected', problem: false }
}

/** "On", "On, disk full" while it takes no session, "Off, 2 sessions left" while it drains, and the sessions on it. */
function heading(h: Host): string {
  const sessions = h.sessions ? sessionCount(h.sessions) : ''
  if (h.mode === 'off') return sessions ? `Off, ${sessions} left` : 'Off'
  const mode = h.takes_none ? `${modeLabel[h.mode]}, ${takesNoneShort(h.takes_none).toLowerCase()}` : modeLabel[h.mode]
  return sessions ? `${mode} / ${sessions}` : mode
}

function HostSection({ host: h, client, refresh, patch }: { host: Host; client: HostsClient; refresh: () => void; patch: (change: Partial<Host> | null) => void }) {
  const management = useMachineManagement()
  const superAdmin = useIsSuperAdmin() && management
  const runs = useStore((s) => s.runs)
  const residents = useMemo(() => Object.values(runs).filter((run) =>
    run.machine?.id === h.id && !isTerminal(run.status) && run.sandbox && run.sandbox.state !== 'none',
  ).slice(0, h.sessions ?? 0), [runs, h.id, h.sessions])
  const id = useId()
  const joined = h.mode === 'joined'
  const { tone, word, problem } = stateOf(h)
  const [open, setOpen] = useState(problem)
  const [had, setHad] = useState(problem)
  const [removing, setRemoving] = useState(false)
  // A new problem opens its machine; one that ends leaves it as the person has it.
  if (had !== problem) {
    setHad(problem)
    if (problem) setOpen(true)
  }
  const saved = (change: Partial<Host> | null) => {
    patch(change)
    refresh()
  }
  return (
    <Collapsible asChild open={open} onOpenChange={setOpen}>
      <section aria-labelledby={id} className={settingsCard}>
        <h3>
          <CollapsibleTrigger className="min-h-12 gap-2 rounded-none px-3.5 py-2">
            <span className="flex min-w-0 flex-1 flex-wrap items-baseline gap-x-2.5">
              <span id={id} className="min-w-0 truncate text-title text-text">{h.name}</span>
              <span className="text-ui-sm text-muted">{heading(h)}</span>
            </span>
            <Badge tone={tone}>{word}</Badge>
          </CollapsibleTrigger>
        </h3>
        <CollapsibleContent className="flex min-w-0 flex-col divide-y divide-seam overflow-hidden">
          <LinkRow host={h} />
          {joined && <FingerprintRow host={h} superAdmin={superAdmin} />}
          {h.takes_none && <SettingRow label="Right now" help={h.takes_none} />}
          {superAdmin && <ModeRow host={h} client={client} saved={saved} onRemove={() => setRemoving(true)} />}
          <SessionsRow host={h} shown={residents} />
          <ReportRows host={h} />
          {superAdmin && <NameRow host={h} client={client} saved={saved} />}
          <CapRow host={h} client={client} saved={saved} superAdmin={superAdmin} />
          {management && <HomeRow host={h} client={client} saved={saved} />}
          {superAdmin && <WorkspacesRow host={h} client={client} saved={saved} />}
          <ReleaseRow host={h} />
          {!joined && <FingerprintRow host={h} superAdmin={superAdmin} />}
          {superAdmin && (
            <SettingRow
              label="Remove this machine"
              help={joined ? 'If the fingerprint does not match, remove it.' : 'For a machine that is gone or that you no longer want. To empty it first, turn it off.'}
              control={<Button size="sm" variant="secondary" onClick={() => setRemoving(true)}><Trash2 />Remove…</Button>}
            >
              {removing && (
                <RemoveDialog
                  // Removal itself turns off new sessions while it saves the existing ones.
                  key={JSON.stringify([h.name, h.fingerprint, h.link, h.link_since, h.session_link_down, h.sessions, residents.map((r) => r.id)])}
                  host={h}
                  client={client}
                  saved={() => saved(null)}
                  close={() => setRemoving(false)}
                />
              )}
            </SettingRow>
          )}
        </CollapsibleContent>
      </section>
    </Collapsible>
  )
}

function When({ at }: { at: string }) {
  const when = new Date(at)
  return (
    <>
      <RelativeTime at={at} className="text-text" /> <span className="tabular-nums">({Number.isNaN(when.getTime()) ? at : when.toLocaleString(undefined, { timeZoneName: 'short' })})</span>
    </>
  )
}

function LinkRow({ host: h }: { host: Host }) {
  const badge = h.link === 'connected' ? <Badge tone="done">Connected</Badge> : h.link === 'unreachable' ? <Badge tone="warning">Unreachable</Badge> : <Badge>Not connected</Badge>
  const help: ReactNode = h.link === 'connected'
    ? <>Round trip {h.round_trip_ms === undefined ? 'not measured yet' : `${h.round_trip_ms < 10 ? h.round_trip_ms.toFixed(1) : Math.round(h.round_trip_ms)} ms`}.</>
    : h.link === 'unreachable'
      ? (h.link_since ? <>Unreachable since <When at={h.link_since} />.</> : 'Unreachable.')
      : 'Has not connected since the main machine started.'
  return (
    <SettingRow label="Connection" help={help} control={badge}>
      {h.refusal && (
        <div className="flex min-w-0 flex-col gap-1">
          <p className="text-ui-sm text-muted">The main machine refused its last connection{h.refusal_at && <>, <RelativeTime at={h.refusal_at} /></>}:</p>
          <p role="alert" className={failure}>{h.refusal}</p>
        </div>
      )}
      {h.second_connection_at && (
        <p role="alert" className="text-ui-sm text-state-failed">
          Another machine connected with this machine&apos;s key <RelativeTime at={h.second_connection_at} />, while this one was connected; the main machine closed it.
        </p>
      )}
    </SettingRow>
  )
}

function FingerprintRow({ host: h, superAdmin }: { host: Host; superAdmin: boolean }) {
  const text = useRef<HTMLElement>(null)
  return (
    <SettingRow
      label="Fingerprint"
      help={h.mode === 'joined'
        ? superAdmin
          ? 'Compare it with the one the join command printed, then turn the machine on.'
          : 'A super admin compares it with the one the join command printed, then turns the machine on.'
        : <>Of this machine&apos;s key, as the join command printed it.</>}
      control={(
        <>
          {h.mode === 'joined' && superAdmin && <Badge tone="warning">Not checked yet</Badge>}
          <CopyButton text={h.fingerprint} label={`Copy the fingerprint of ${h.name}`} source={text} />
        </>
      )}
    >
      <Code ref={text} className="max-w-full self-start text-ui-sm break-all">{h.fingerprint}</Code>
    </SettingRow>
  )
}

function ModeRow({ host: h, client, saved, onRemove }: { host: Host; client: HostsClient; saved: (change: Partial<Host>) => void; onRemove: () => void }) {
  const change = useChange()
  const [asking, setAsking] = useState<Chosen | null>(null)
  const set = (mode: Chosen) => void change.run(() => client.hostSet(h.id, { mode }), () => saved({ mode }))
  const choose = (mode: Chosen) => {
    if (change.busy || mode === h.mode) return
    if (h.mode === 'joined') setAsking(mode)
    else set(mode)
  }
  return (
    <SettingRow label="New sessions" help={h.mode === 'joined' ? 'Pick one once the fingerprint matches.' : undefined}>
      <div className="@container">
        <RadioGroup aria-label={`New sessions on ${h.name}`} value={h.mode === 'joined' ? '' : h.mode} aria-busy={change.busy} className="@min-[34rem]:grid-cols-3" onValueChange={(v) => choose(v as Chosen)}>
          {modes.map((m) => (
            <ChoiceCard
              key={m}
              value={m}
              aria-disabled={change.busy}
              label={modeLabel[m]}
              description={modeMeaning[m]}
              className="aria-disabled:cursor-not-allowed aria-disabled:opacity-muted"
            />
          ))}
        </RadioGroup>
      </div>
      {change.error && <p role="alert" className={failure}>{change.error}</p>}
      <Dialog open={asking !== null} onOpenChange={(open) => !open && setAsking(null)}>
        <DialogContent>
          <DialogHeader>
            <DialogTitle>Is this {h.name}?</DialogTitle>
            <DialogDescription>
              Compare this fingerprint with the one the join command printed on that machine. If they differ, remove this machine instead.
            </DialogDescription>
          </DialogHeader>
          <Code className="max-w-full self-start text-ui break-all">{h.fingerprint}</Code>
          {asking !== 'off' && <p className="text-ui text-text">{loginsReadable}</p>}
          <DialogFooter>
            <Button variant="secondary" onClick={() => setAsking(null)}>Cancel</Button>
            <Button
              variant="secondary"
              onClick={() => {
                setAsking(null)
                onRemove()
              }}
            >
              Remove machine…
            </Button>
            <Button
              onClick={() => {
                if (asking) set(asking)
                setAsking(null)
              }}
            >
              {asking === 'off' ? 'They match: keep it off' : 'They match: turn on'}
            </Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>
    </SettingRow>
  )
}

function HomeRow({ host: h, client, saved }: { host: Host; client: HostsClient; saved: (change: Partial<Host>) => void }) {
  const change = useChange()
  const id = useId()
  const joined = h.mode === 'joined'
  return (
    <SettingRow
      label="Run my sessions on this machine"
      labelFor={id}
      help="The administrator of this machine can read your agent logins. Turning this off keeps new sessions here from starting. Existing sessions keep running."
      control={(
        <Switch
          id={id}
          checked={h.home_allowed}
          disabled={joined || change.busy}
          onCheckedChange={(allowed) => void change.run(() => client.hostMemberSet(h.id, allowed), () => saved({ home_allowed: allowed }))}
        />
      )}
    >
      {change.error && <p role="alert" className={failure}>{change.error}</p>}
    </SettingRow>
  )
}

function CapRow({ host: h, client, saved, superAdmin }: { host: Host; client: HostsClient; saved: (change: Partial<Host>) => void; superAdmin: boolean }) {
  const change = useChange()
  const [draft, setDraft] = useState<string | null>(null)
  const id = useId()
  const help = 'The most sessions this machine may hold at once. 0 is no limit.'
  if (!superAdmin) return <SettingRow label="Session limit" help={help} control={<span className="text-ui tabular-nums">{h.session_cap || 'No limit'}</span>} />
  const value = draft ?? String(h.session_cap)
  const cap = Number(value)
  const valid = value.trim() !== '' && Number.isInteger(cap) && cap >= 0
  const save = () => void change.run(() => client.hostSet(h.id, { session_cap: cap }), () => {
    setDraft(null)
    saved({ session_cap: cap })
  })
  return (
    <SettingRow
      label="Session limit"
      labelFor={id}
      help={h.mode === 'joined' ? `${help} You can set it once the machine is on.` : help}
      control={(
        <form
          className="flex items-center gap-2"
          onSubmit={(e) => {
            e.preventDefault()
            if (valid) save()
          }}
        >
          <Input id={id} type="number" min={0} step={1} inputMode="numeric" className="w-20 tabular-nums" value={value} disabled={h.mode === 'joined' || change.busy} onChange={(e) => setDraft(e.target.value)} />
          <Button type="submit" size="sm" variant="secondary" disabled={!valid || cap === h.session_cap || change.busy}>Save</Button>
        </form>
      )}
    >
      {change.error && <p role="alert" className={failure}>{change.error}</p>}
    </SettingRow>
  )
}

function WorkspacesRow({ host: h, client, saved }: { host: Host; client: HostsClient; saved: (change: Partial<Host>) => void }) {
  const change = useChange()
  const known = useStore((s) => s.workspaces)
  const allowed = h.workspaces ?? []
  // A workspace this member does not reach still shows, by its id, so it can be withdrawn.
  const rows = [
    ...Object.values(known).map((w) => ({ id: w.id, name: w.name })).sort((a, b) => a.name.localeCompare(b.name)),
    ...allowed.filter((id) => !known[id]).map((id) => ({ id, name: id })),
  ]
  const joined = h.mode === 'joined'
  const set = (workspace: string, on: boolean) =>
    void change.run(() => client.hostWorkspaceSet(h.id, workspace, on), () => saved({ workspaces: on ? [...allowed, workspace] : allowed.filter((w) => w !== workspace) }))
  return (
    <SettingRow
      label="Workspaces"
      help={joined
        ? 'Every workspace may use this machine. You can change that once it is on.'
        : `Untick a workspace to keep its new sessions off this machine. ${allowed.length} of ${rows.length} ticked.`}
    >
      {rows.length === 0
        ? <p className="text-ui-sm text-muted">The main machine has no workspace yet.</p>
        : (
            <ul className="flex max-h-60 flex-col gap-2 overflow-y-auto">
              {rows.map((w) => (
                <li key={w.id}>
                  <label className="flex min-w-0 items-center gap-2 text-ui">
                    <Checkbox checked={allowed.includes(w.id)} disabled={joined || change.busy} onCheckedChange={(on) => set(w.id, on === true)} />
                    <span className="min-w-0 truncate">{w.name}</span>
                  </label>
                </li>
              ))}
            </ul>
          )}
      {change.error && <p role="alert" className={failure}>{change.error}</p>}
    </SettingRow>
  )
}

function ReportRows({ host: h }: { host: Host }) {
  const r = h.report
  if (!r) {
    return (
      <SettingRow
        label="Memory and disk"
        help={h.report_at ? <>Not current: the last report arrived <When at={h.report_at} />.</> : 'This machine has not reported since the main machine started.'}
        control={<Badge>No report</Badge>}
      />
    )
  }
  const reported = h.report_at && <> Reported <RelativeTime at={h.report_at} />.</>
  return (
    <>
      <SettingRow label="CPU" help={`${r.cpu_count} CPUs. Load ${r.load1.toFixed(1)} over the last minute.`} />
      <SettingRow label="Memory" help={<>{gib(r.mem_available_bytes)} available of {gib(r.mem_total_bytes)}.{reported}</>}>
        <Room label={`Memory available on ${h.name}`} free={r.mem_available_bytes} total={r.mem_total_bytes} keep={r.mem_floor_bytes} />
      </SettingRow>
      <SettingRow label="Disk" help={`${gib(r.disk_free_bytes)} free of ${gib(r.disk_total_bytes)}.`}>
        <Room label={`Disk free on ${h.name}`} free={r.disk_free_bytes} total={r.disk_total_bytes} keep={r.disk_floor_bytes} />
      </SettingRow>
      {(r.vm_host_error || !r.kvm) && (
        <SettingRow
          label="Session VMs"
          help={r.vm_host_error ? 'This machine cannot run sessions:' : 'This machine has no KVM, so it cannot run sessions.'}
          control={<Badge tone="failed">Cannot run sessions</Badge>}
        >
          {r.vm_host_error && <p className={failure}>{r.vm_host_error}</p>}
        </SettingRow>
      )}
    </>
  )
}

function ReleaseRow({ host: h }: { host: Host }) {
  if (!h.release) return <SettingRow label="Release" help="Not known until this machine connects." />
  return (
    <SettingRow
      label="Release"
      help={h.needs_update ? "Older than the main machine's release." : undefined}
      control={h.needs_update ? <Badge tone="warning">Needs update</Badge> : null}
    >
      <Code className="self-start">{h.release}</Code>
    </SettingRow>
  )
}

function SessionsRow({ host: h, shown }: { host: Host; shown: RunRecord[] }) {
  const navigate = useStore((s) => s.navigate)
  const unseen = Math.max(0, (h.sessions ?? 0) - shown.length)
  return (
    <SettingRow label="Sessions" help={shown.length + unseen === 0 ? 'None on this machine.' : `${sessionCount(shown.length + unseen)} on this machine.`}>
      {shown.length > 0 && (
        <ul className="flex max-h-60 flex-col items-start gap-1 overflow-y-auto">
          {shown.map((run) => (
            <li key={run.id} className="max-w-full">
              <Button variant="link" size="sm" className="max-w-full min-w-0" onClick={() => navigate('run', { runId: run.id })}>
                <span className="truncate">{runLabel(run)}</span>
              </Button>
            </li>
          ))}
        </ul>
      )}
      {unseen > 0 && <p className="text-ui-sm text-muted">{shown.length > 0 ? `And ${unseen}` : sessionCount(unseen)} in workspaces you do not reach.</p>}
    </SettingRow>
  )
}

function NameRow({ host: h, client, saved }: { host: Host; client: HostsClient; saved: (change: Partial<Host>) => void }) {
  const change = useChange()
  const [draft, setDraft] = useState<string | null>(null)
  const id = useId()
  const name = (draft ?? h.name).trim()
  const save = () => void change.run(() => client.hostSet(h.id, { name }), () => {
    setDraft(null)
    saved({ name })
  })
  return (
    <SettingRow
      label="Name"
      labelFor={id}
      help="Shown on every session this machine runs."
      control={(
        <form
          className="flex max-w-full items-center gap-2"
          onSubmit={(e) => {
            e.preventDefault()
            if (name && name !== h.name) save()
          }}
        >
          <Input id={id} maxLength={64} autoComplete="off" spellCheck={false} className="w-48 min-w-0" value={draft ?? h.name} disabled={change.busy} onChange={(e) => setDraft(e.target.value)} />
          <Button type="submit" size="sm" variant="secondary" disabled={!name || name === h.name || change.busy}>Rename</Button>
        </form>
      )}
    >
      {change.error && <p role="alert" className={failure}>{change.error}</p>}
    </SettingRow>
  )
}

function RemoveDialog({ host: h, client, saved, close }: { host: Host; client: HostsClient; saved: () => void; close: () => void }) {
  const change = useChange()
  const sessions = h.sessions ?? 0
  const [poweredOff, setPoweredOff] = useState(false)
  const confirmPower = change.reason === 'machine_running'
  const force = confirmPower || change.reason === 'unsaved_sessions'
  const remove = () => {
    if (confirmPower && !poweredOff) return
    setPoweredOff(false)
    void change.run(() => confirmPower ? client.hostRemove(h.id, true, true) : client.hostRemove(h.id, force), saved)
  }
  return (
    <Dialog open onOpenChange={(open) => !open && !change.busy && close()}>
      <DialogContent>
        <DialogHeader>
          <DialogTitle>Remove {h.name}?</DialogTitle>
          <DialogDescription>
            {sessions === 0
              ? 'No session is on it. The main machine refuses its key from now on.'
              : h.link === 'connected'
                ? `The ${sessionCount(sessions)} on it stop. The main machine saves each one first. Lost: ${lostWithMachine}.`
                : `It is not connected, so the ${sessionCount(sessions)} on it cannot be saved now. Lost: work after each one's last save, ${lostWithMachine}.`}
          </DialogDescription>
        </DialogHeader>
        <ul className="list-disc space-y-1.5 pl-5 text-ui text-muted">
          {sessions > 0 && <li>Each session goes to its owner's Needs you. <b className="font-medium text-text">Start again</b> there goes on from its last save, on the main machine.</li>}
          {sessions > 0 && h.link === 'connected' && <li>To lose nothing, turn the machine off instead and remove it once its sessions have ended.</li>}
          <li>Nothing on that machine is erased. To use it again, join it with a new code.</li>
        </ul>
        {change.error && <p role="alert" className={failure}>{change.error}</p>}
        {force && <p className="text-ui text-text">Remove anyway gives up what could not be saved. That cannot be undone.</p>}
        {confirmPower && (
          <label className="flex items-start gap-2.5 text-ui">
            <Checkbox className="mt-0.5 shrink-0" checked={poweredOff} disabled={change.busy} onCheckedChange={(checked) => setPoweredOff(checked === true)} />
            I’ve powered off this machine and won’t resume its old VMs.
          </label>
        )}
        <DialogFooter>
          <Button variant="secondary" disabled={change.busy} onClick={close}>Cancel</Button>
          <Button variant="danger" busy={change.busy} disabled={confirmPower && !poweredOff} onClick={remove}>{force ? 'Remove anyway' : 'Remove machine'}</Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  )
}
