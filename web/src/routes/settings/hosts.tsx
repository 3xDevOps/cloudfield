import { type ReactNode, useId, useRef, useState } from 'react'
import { Trash2 } from '@/components/icons'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import { Callout } from '@/components/ui/callout'
import { Checkbox } from '@/components/ui/checkbox'
import { Code } from '@/components/ui/code'
import { CopyButton } from '@/components/ui/copy-button'
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from '@/components/ui/dialog'
import { Input } from '@/components/ui/input'
import { RadioPills, RadioPillsItem } from '@/components/ui/radio-pills'
import { RelativeTime } from '@/components/ui/relative-time'
import { Switch } from '@/components/ui/switch'
import { verbatim } from '@/components/update-banner-shared'
import type { Api } from '@/lib/api'
import { message } from '@/lib/format'
import type { Host, HostMode } from '@/lib/types'
import { cn } from '@/lib/utils'
import { SettingRow, SettingsSection, TryAgain } from '@/routes/settings/layout'
import { gib, Room } from '@/routes/settings/room'
import { useStore } from '@/store'
import { useIsSuperAdmin } from '@/store/hooks'

export type HostsClient = Pick<Api, 'hostList' | 'hostSet' | 'hostRemove' | 'hostWorkspaceSet' | 'hostMemberSet'>

type Chosen = Exclude<HostMode, 'joined'>

const modes: Chosen[] = ['off', 'named', 'on']

const modeLabel: Record<HostMode, string> = { joined: 'Joined, not taking sessions', off: 'Off', named: 'Only when named', on: 'On' }

const modeMeaning: Record<Chosen, string> = {
  off: 'Takes no new session. Sessions already on it stay.',
  named: 'Will take a session only when its launch names this machine.',
  on: 'Will take a session when its launch names this machine, and later also when Cloudfield picks it.',
}

/** Shown under the list until hosts run sessions; the pull request that makes it false removes it. */
export const noSessionsYet = 'A host runs no sessions in this release. Turning one on does not start sessions there yet.'

const failure = cn(verbatim, 'max-h-48 text-state-failed')

/** A call that changes a host: busy while it runs, its error kept until the next try. */
function useChange() {
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
  const run = async (call: () => Promise<unknown>, done: () => void) => {
    setBusy(true)
    setError('')
    try {
      await call()
      done()
    } catch (err) {
      setError(message(err))
    } finally {
      setBusy(false)
    }
  }
  return { busy, error, run }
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
  return (
    <>
      <p className="text-ui-sm text-muted">
        A host is a machine that joined this server with <Code>cloudfield-server host join</Code> to run its session VMs.
      </p>
      {error && (
        <Callout tone="failed" role="alert" title={hosts ? 'Could not read the hosts; what is below is from the last good read' : 'Could not read the hosts'} actions={<TryAgain onClick={refresh} />}>
          <p className="font-code text-ui-sm whitespace-pre-wrap [overflow-wrap:anywhere]">{error}</p>
        </Callout>
      )}
      {!live && readAt && <p role="status" className="text-ui-sm text-muted">Not connected to the server, so the hosts below are as read <RelativeTime at={readAt} />.</p>}
      {hosts?.map((h) => <HostSection key={h.id} host={h} client={client} refresh={refresh} patch={(change) => patch(h.id, change)} />)}
      <p className="text-ui-sm text-muted">{noSessionsYet}</p>
    </>
  )
}

function HostSection({ host: h, client, refresh, patch }: { host: Host; client: HostsClient; refresh: () => void; patch: (change: Partial<Host> | null) => void }) {
  const superAdmin = useIsSuperAdmin()
  const joined = h.mode === 'joined'
  const saved = (change: Partial<Host> | null) => {
    patch(change)
    refresh()
  }
  return (
    <SettingsSection title={h.name} scope={modeLabel[h.mode]}>
      <LinkRow host={h} />
      <ReleaseRow host={h} />
      <FingerprintRow host={h} superAdmin={superAdmin} />
      {superAdmin ? <ModeRow host={h} client={client} saved={saved} /> : null}
      <HomeRow host={h} client={client} saved={saved} />
      <CapRow host={h} client={client} saved={saved} superAdmin={superAdmin} />
      {superAdmin && <WorkspacesRow host={h} client={client} saved={saved} />}
      <ReportRows host={h} />
      {superAdmin && <RemoveRow host={h} client={client} saved={saved} joined={joined} />}
    </SettingsSection>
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
  const badge = h.link === 'connected' ? <Badge tone="done">Connected</Badge> : h.link === 'unreachable' ? <Badge tone="failed">Unreachable</Badge> : <Badge>Not connected</Badge>
  const help: ReactNode = h.link === 'connected'
    ? <>Round trip {h.round_trip_ms === undefined ? 'not measured yet' : `${h.round_trip_ms < 10 ? h.round_trip_ms.toFixed(1) : Math.round(h.round_trip_ms)} ms`}.</>
    : h.link === 'unreachable'
      ? (h.link_since ? <>Unreachable since <When at={h.link_since} />.</> : 'Unreachable.')
      : 'Has not connected since this server started.'
  return (
    <SettingRow label="Link" help={help} control={badge}>
      {h.refusal && (
        <div className="flex min-w-0 flex-col gap-1">
          <p className="text-ui-sm text-muted">This server refused its last connection{h.refusal_at && <>, <RelativeTime at={h.refusal_at} /></>}:</p>
          <p role="alert" className={failure}>{h.refusal}</p>
        </div>
      )}
      {h.second_connection_at && (
        <p role="alert" className="text-ui-sm text-state-failed">
          Another machine connected with this host&apos;s key <RelativeTime at={h.second_connection_at} />, while this one was connected; this server closed it.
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
          ? 'Joined, not taking sessions. Compare this fingerprint with the one the command printed, then turn the machine on.'
          : 'Joined, not taking sessions. A super admin compares this fingerprint with the one the command printed, then turns the machine on.'
        : <>Of this machine&apos;s key, as <Code>cloudfield-server host join</Code> printed it.</>}
      control={(
        <>
          {h.mode === 'joined' && superAdmin && <Badge tone="needs-you" className="bg-transparent ring-1 ring-current ring-inset">Not checked yet</Badge>}
          <CopyButton text={h.fingerprint} label={`Copy the fingerprint of ${h.name}`} source={text} />
        </>
      )}
    >
      <Code ref={text} className="self-start text-ui-sm [overflow-wrap:anywhere]">{h.fingerprint}</Code>
    </SettingRow>
  )
}

function ModeRow({ host: h, client, saved }: { host: Host; client: HostsClient; saved: (change: Partial<Host>) => void }) {
  const change = useChange()
  const [asking, setAsking] = useState<Chosen | null>(null)
  const set = (mode: Chosen) => void change.run(() => client.hostSet(h.id, { mode }), () => saved({ mode }))
  const choose = (mode: Chosen) => {
    if (change.busy || mode === h.mode) return
    if (h.mode === 'joined') setAsking(mode)
    else set(mode)
  }
  return (
    <SettingRow label="Mode" help={h.mode === 'joined' ? 'Pick one once the fingerprint matches.' : undefined} stackControl>
      <RadioPills aria-label={`Mode of ${h.name}`} value={h.mode === 'joined' ? '' : h.mode} aria-busy={change.busy} className="max-w-full flex-wrap" onValueChange={(v) => choose(v as Chosen)}>
        {modes.map((m) => (
          <RadioPillsItem key={m} value={m} aria-disabled={change.busy} className="aria-disabled:cursor-not-allowed aria-disabled:opacity-50">
            {modeLabel[m]}
          </RadioPillsItem>
        ))}
      </RadioPills>
      <dl className="grid grid-cols-[auto_minmax(0,1fr)] gap-x-3 gap-y-1 text-ui-sm">
        {modes.map((m) => (
          <div key={m} className="contents">
            <dt className={m === h.mode ? 'font-medium text-text' : 'text-muted'}>{modeLabel[m]}</dt>
            <dd className="text-muted">{modeMeaning[m]}</dd>
          </div>
        ))}
      </dl>
      {change.error && <p role="alert" className={failure}>{change.error}</p>}
      <Dialog open={asking !== null} onOpenChange={(open) => !open && setAsking(null)}>
        <DialogContent>
          <DialogHeader>
            <DialogTitle>Is this the machine you joined?</DialogTitle>
            <DialogDescription>
              Compare this fingerprint with the one <Code>cloudfield-server host join</Code> printed on that machine. If they differ, another machine holds this place: remove it instead.
            </DialogDescription>
          </DialogHeader>
          <Code className="self-start text-ui [overflow-wrap:anywhere]">{h.fingerprint}</Code>
          <DialogFooter>
            <Button variant="secondary" onClick={() => setAsking(null)}>Cancel</Button>
            <Button
              onClick={() => {
                if (asking) set(asking)
                setAsking(null)
              }}
            >
              They match: set to {asking ? modeLabel[asking] : ''}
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
      label="Let this machine serve my home"
      labelFor={id}
      help={joined
        ? 'A machine that serves your home can read and write all of it: your agent logins, your gh token, and files your sessions on every machine use. You can allow it once a super admin picks its mode.'
        : 'A machine that serves your home can read and write all of it: your agent logins, your gh token, and files your sessions on every machine use.'}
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
  const help = 'The most sessions this machine may hold at once. 0 means none.'
  if (!superAdmin) return <SettingRow label="Session cap" help={help} control={<span className="text-ui tabular-nums">{h.session_cap}</span>} />
  const value = draft ?? String(h.session_cap)
  const cap = Number(value)
  const valid = value.trim() !== '' && Number.isInteger(cap) && cap >= 0
  const save = () => void change.run(() => client.hostSet(h.id, { session_cap: cap }), () => {
    setDraft(null)
    saved({ session_cap: cap })
  })
  return (
    <SettingRow
      label="Session cap"
      labelFor={id}
      help={h.mode === 'joined' ? `${help} You can set it once a mode is picked.` : help}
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
        ? 'Sessions of a ticked workspace may run on this machine. You can tick them once a mode is picked.'
        : `Sessions of a ticked workspace may run on this machine. ${allowed.length === 0 ? 'None is ticked, so none may.' : `${allowed.length} of ${rows.length} ticked.`}`}
    >
      {rows.length === 0
        ? <p className="text-ui-sm text-muted">This server has no workspace yet.</p>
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
        help={h.report_at ? <>Not current: the last report arrived <When at={h.report_at} />.</> : 'This machine has not reported since this server started.'}
        control={<Badge>No report</Badge>}
      />
    )
  }
  const reported = h.report_at && <> Reported <RelativeTime at={h.report_at} />.</>
  return (
    <>
      <SettingRow label="Memory" help={<>{gib(r.mem_available_bytes)} available of {gib(r.mem_total_bytes)}.{reported}</>}>
        <Room label={`Memory available on ${h.name}`} free={r.mem_available_bytes} total={r.mem_total_bytes} keep={r.mem_floor_bytes} />
      </SettingRow>
      <SettingRow label="Disk" help={`${gib(r.disk_free_bytes)} free of ${gib(r.disk_total_bytes)}.`}>
        <Room label={`Disk free on ${h.name}`} free={r.disk_free_bytes} total={r.disk_total_bytes} keep={r.disk_floor_bytes} />
      </SettingRow>
      <SettingRow
        label="Session VMs"
        help={r.vm_host_error ? 'This machine cannot run session VMs:' : r.kvm ? 'This machine has what session VMs need.' : 'This machine has no KVM, so it cannot run session VMs.'}
        control={r.vm_host_error || !r.kvm ? <Badge tone="failed">Cannot run VMs</Badge> : null}
      >
        {r.vm_host_error && <p className={failure}>{r.vm_host_error}</p>}
      </SettingRow>
    </>
  )
}

function ReleaseRow({ host: h }: { host: Host }) {
  if (!h.release) return <SettingRow label="Release" help="Not known until this machine connects." />
  return (
    <SettingRow
      label="Release"
      help={h.needs_update ? "Older than this server's release." : undefined}
      control={h.needs_update ? <Badge tone="needs-you" className="bg-transparent ring-1 ring-current ring-inset">Needs update</Badge> : null}
    >
      <Code className="self-start">{h.release}</Code>
    </SettingRow>
  )
}

function RemoveRow({ host: h, client, saved, joined }: { host: Host; client: HostsClient; saved: (change: null) => void; joined: boolean }) {
  const change = useChange()
  const [asking, setAsking] = useState(false)
  return (
    <SettingRow
      label="Remove this machine"
      help={joined ? 'If the fingerprint does not match, remove it.' : 'Revokes its key and closes its connections.'}
      control={<Button size="sm" variant="secondary" onClick={() => setAsking(true)}><Trash2 />Remove</Button>}
    >
      <Dialog open={asking} onOpenChange={(open) => !change.busy && setAsking(open)}>
        <DialogContent>
          <DialogHeader>
            <DialogTitle>Remove {h.name}?</DialogTitle>
            <DialogDescription>This server refuses its key from now on and closes its connections.</DialogDescription>
          </DialogHeader>
          <ul className="list-disc space-y-1.5 pl-5 text-ui text-muted">
            <li>Hosts run no sessions in this release, so this server sent it no session, home, login or secret.</li>
            <li>Nothing on that machine is erased: the <Code>aether-host</Code> service, its data directory and its key stay there until you remove them on that machine.</li>
          </ul>
          {change.error && <p role="alert" className={failure}>{change.error}</p>}
          <DialogFooter>
            <Button variant="secondary" disabled={change.busy} onClick={() => setAsking(false)}>Cancel</Button>
            <Button variant="danger" disabled={change.busy} onClick={() => void change.run(() => client.hostRemove(h.id), () => saved(null))}>Remove machine</Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>
    </SettingRow>
  )
}
