import { type ReactElement, useCallback, useEffect, useRef, useState } from 'react'
import { toast } from 'sonner'
import { ChevronDown, GitHub, Trash2 } from '@/components/icons'
import { Confirm } from '@/components/confirm'
import { Avatar } from '@/components/ui/avatar'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import { Callout } from '@/components/ui/callout'
import { CountBadge } from '@/components/ui/count-badge'
import { FailureCallout } from '@/components/ui/failure-callout'
import { InsetList, InsetListItem } from '@/components/ui/inset-list'
import { RelativeTime } from '@/components/ui/relative-time'
import { SectionLabel } from '@/components/ui/section-label'
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from '@/components/ui/select'
import { Switch } from '@/components/ui/switch'
import { StatusMark } from '@/components/ui/status-dot'
import { ApiError, codeDenied, type Api } from '@/lib/api'
import { message } from '@/lib/format'
import { isAdminRole } from '@/lib/permissions'
import type { Member, MemberIdentities, WorkspaceAccess } from '@/lib/types'
import { cn, focusRingInset } from '@/lib/utils'
import { AccountSharingNote, useAccountSharing } from '@/routes/members/account-sharing'
import { SignedInDevices, signedIn } from '@/routes/members/devices'
import { MemberAccessDialog } from '@/routes/members/member-access'
import { AttachDialog, attachButtonID, cannotSignIn, NoGitHubNotice } from '@/routes/members/no-github'
import { administered } from '@/routes/members/workspace-picker'
import { useFailure } from '@/components/failure'
import { sameIdentity, useStore } from '@/store'
import { nextMemberOrder, type MemberPatch } from '@/store/members'
import { useCapability, useIsAdmin, useIsSuperAdmin, useSelfRole, useWorkspaceAccessServer } from '@/store/hooks'
import { optimistic } from '@/store/optimistic'
import { onlineMembers } from '@/store/presence'

export const roles: Member['role'][] = ['viewer', 'collaborator', 'admin', 'super_admin']

export const roleLabel: Record<Member['role'], string> = {
  viewer: 'Viewer',
  collaborator: 'Collaborator',
  admin: 'Admin',
  super_admin: 'Super admin',
}

export const roleDescription: Record<Member['role'], string> = {
  viewer: 'Can watch sessions.',
  collaborator: 'Can launch and steer sessions.',
  admin: 'Can create workspaces and manage the ones they own.',
  super_admin: 'Can manage every workspace, member and server setting.',
}

function useSignIns(client: Api, members: Member[]): [Record<string, MemberIdentities>, Record<string, string>, (id: string) => void] {
  const caps = useCapability()
  const isAdmin = useIsAdmin()
  const superAdmin = useIsSuperAdmin()
  const self = useStore((s) => s.info?.member.id)
  // Re-read whenever member.device or a wake re-reads the devices.
  const devices = useStore((s) => s.devices)
  const [read, setRead] = useState<Record<string, MemberIdentities>>({})
  const [errors, setErrors] = useState<Record<string, string>>({})
  const reads = useRef(new Map<string, number>())
  // As the server rules: an admin reads only the members below admin.
  const readable = caps.hasMethod('member.identity.list')
    ? members.filter((m) => m.id === self || superAdmin || (isAdmin && !isAdminRole(m.role))).map((m) => m.id)
    : []
  const key = readable.join(',')

  const load = useCallback((id: string) => {
    const n = (reads.current.get(id) ?? 0) + 1
    reads.current.set(id, n)
    const same = sameIdentity()
    const latest = () => same() && reads.current.get(id) === n
    const setError = (error: string | null) => setErrors(({ [id]: _, ...rest }) => (error === null ? rest : { ...rest, [id]: error }))
    client.memberIdentityList(id).then((list) => {
      if (!latest()) return
      setRead((r) => ({ ...r, [id]: list }))
      setError(null)
    }, (err: unknown) => {
      // A refusal means a role changed after the member list was read.
      if (latest()) setError(err instanceof ApiError && err.code === codeDenied ? null : message(err))
    })
  }, [client])

  useEffect(() => {
    if (key) key.split(',').forEach(load)
  }, [key, load, devices])
  return [read, errors, load]
}

function useAccessLists(client: Api): [Record<string, WorkspaceAccess>, (workspaceID: string) => Promise<void>] {
  const caps = useCapability()
  const scoped = useWorkspaceAccessServer()
  const selfRole = useSelfRole()
  const workspaces = useStore((s) => s.workspaces)
  const [lists, setLists] = useState<Record<string, WorkspaceAccess>>({})
  const ids = scoped && caps.hasMethod('workspace.access.list') ? administered(workspaces, selfRole).map((w) => w.id) : []
  const key = ids.join(',')

  const load = useCallback(async (workspaceID: string) => {
    const same = sameIdentity()
    const list = await client.workspaceAccessList(workspaceID)
    if (same()) setLists((l) => ({ ...l, [workspaceID]: list }))
  }, [client])

  useEffect(() => {
    if (key) key.split(',').forEach((id) => void load(id).catch(() => {}))
  }, [key, load])
  return [lists, load]
}

const blockers = 'Their sessions and schedules must be deleted, and their workspaces handed to someone else, first.'

// The server says `in use` for sessions or schedules left; neither refusal changes on a retry.
const stillHeld = (refusal: string) => /\bin use\b|\bwhile they own workspaces\b/.test(refusal)

function removal(member: Member, held: boolean) {
  const name = member.display_name
  if (member.pending) return { title: `Decline ${name}?`, description: `${name} is removed, with their tailnet login. To let them in later, invite their GitHub account.`, action: 'Decline', pending: 'Declining…' }
  if (held) return { title: `${name} can't be removed yet`, description: blockers }
  return { title: `Remove ${name}?`, description: `${name} loses access at once. ${blockers}`, action: 'Remove', pending: 'Removing…' }
}

const reaches = (access: WorkspaceAccess, id: string) => access.owner_member_id === id || access.grants.some((g) => g.member_id === id)

const rowID = (member: Member) => `member-${member.id}`

export function Roster({ client }: { client: Api }) {
  const members = useStore((s) => s.members)
  const setMemberList = useStore((s) => s.setMemberList)
  const presence = useStore((s) => s.presence)
  const self = useStore((s) => s.info?.member)
  const tailnetSignIn = useStore((s) => !!s.info?.tailnet_identity_auth)
  const caps = useCapability()
  const superAdmin = useIsSuperAdmin()
  const scoped = useWorkspaceAccessServer()
  const selfRole = useSelfRole()
  const workspaces = useStore((s) => s.workspaces)
  const [removing, setRemoving] = useState<Member | null>(null)
  const [refused, setRefused] = useState<{ id: string; error: string } | null>(null)
  const [demoting, setDemoting] = useState<Member['role'] | null>(null)
  const [accessing, setAccessing] = useState<Member | null>(null)
  const [attaching, setAttaching] = useState<Member | null>(null)
  const [open, setOpen] = useState<ReadonlySet<string>>(new Set())
  const { failures, run } = useFailure()
  const sharing = useAccountSharing(client)
  const canShare = caps.hasMethod('account.share') && caps.hasMethod('account.revoke')

  const readMembers = useCallback(() => useStore.getState().readMembers(client.memberList()), [client])
  // Accepting an invitation publishes no member event, only the new member's device.
  const deviceList = useStore((s) => s.devices)

  useEffect(() => {
    let live = true
    readMembers().then((list) => live && setMemberList(list), () => {})
    return () => {
      live = false
    }
  }, [readMembers, setMemberList, deviceList])

  const refetch = async () => setMemberList(await readMembers())

  const all = Object.values(members)
  const people = all.filter((m) => !m.pending)
  const pending = all.filter((m) => m.pending)
  const [signIns, signInErrors, reloadSignIns] = useSignIns(client, all)
  const [access, reloadAccess] = useAccessLists(client)

  const update = (member: Member, next: Partial<Member>, send: () => Promise<Member>, done: string) => {
    const { patchMember, revertMember, confirmMember } = useStore.getState()
    let patch: MemberPatch | undefined
    const order = nextMemberOrder()
    void run((answered) => optimistic({
      apply: () => {
        patch = patchMember(member.id, next, order)
      },
      send,
      confirm: (result) => {
        answered()
        confirmMember(member.id, Object.fromEntries(Object.keys(next).map((key) => [key, result[key as keyof Member]])), patch)
      },
      revert: () => revertMember(member.id, patch),
    }), { onDone: () => toast.success(done), key: member.id })
  }

  const changeRole = (member: Member, role: Member['role']) => {
    if (role === member.role) return
    // Losing your own super admin role locks you out at once; the server guards the rest.
    if (member.id === self?.id && role !== 'super_admin') {
      setDemoting(role)
      return
    }
    update(member, { role }, () => client.memberRole(member.id, role), `${member.display_name} is now ${roleLabel[role].toLowerCase()}`)
  }

  const askRemove = (member: Member) => {
    setRefused(null)
    setRemoving(member)
  }

  const closeRemove = () => {
    setRemoving(null)
    setRefused(null)
  }

  const showSessions = (member: Member) => {
    closeRemove()
    const { setOwnerFilter, navigate } = useStore.getState()
    setOwnerFilter(member.id)
    navigate('sessions')
  }

  const toggle = (id: string) => setOpen((ids) => {
    const next = new Set(ids)
    if (!next.delete(id)) next.add(id)
    return next
  })

  const online = new Set(onlineMembers(presence))
  const lastSeen = new Map(presence.map((entry) => [entry.member_id, entry.last_seen]))
  const canRole = superAdmin && caps.hasMethod('member.role')
  const canRemove = superAdmin && caps.hasMethod('member.remove')
  const canAccess = scoped && caps.hasMethod('workspace.access.grant') && caps.hasMethod('workspace.access.revoke') && administered(workspaces, selfRole).length > 0
  const held = removing !== null && refused?.id === removing.id && stillHeld(refused.error)
  const workspaceCount = (member: Member) => {
    if (!superAdmin || !scoped || Object.keys(access).length === 0) return null
    if (member.role === 'super_admin') return 'every workspace'
    const n = Object.values(access).filter((a) => reaches(a, member.id)).length
    return n === 1 ? '1 workspace' : `${n} workspaces`
  }

  return (
    <>
      {failures.map((failure) => <FailureCallout key={failure.id} error={failure.error} onRetry={failure.retry} />)}
      {[...new Set(Object.values(signInErrors))].map((error) => (
        <Callout key={error} tone="failed" role="alert" title={`Could not read the sign-ins of ${all.filter((m) => signInErrors[m.id] === error).map((m) => m.display_name).join(', ')}`}>
          {error}
        </Callout>
      ))}
      {pending.length > 0 && (
        <section aria-label="Pending members" className="flex min-w-0 flex-col gap-2">
          <SectionLabel as="h2" className="flex items-center gap-1.5">Waiting for a GitHub account <CountBadge>{pending.length}</CountBadge></SectionLabel>
          <InsetList>
            {pending.map((member) => {
              const login = signIns[member.id]?.tailnet_login
              return (
                <InsetListItem key={member.id} className="flex-wrap gap-y-2">
                  <Avatar name={member.display_name} color={member.color} size="header" className="size-7" />
                  <span className="flex min-w-0 flex-[1_1_14rem] flex-col max-sm:basis-0">
                    <span className="flex min-w-0 items-center gap-1.5">
                      {superAdmin && <StatusMark tone="needs-you" label="Needs you" />}
                      <span className="truncate text-ui font-medium text-text">{member.display_name}</span>
                    </span>
                    <span className="text-ui-sm break-words text-muted">
                      {login && `Tailscale login ${login} · `}not a member yet · joins as {roleLabel[member.role]}
                    </span>
                  </span>
                  <span className="ml-auto flex shrink-0 items-center justify-end gap-2 max-sm:w-full">
                    {canRemove && <Button variant="ghost" onClick={() => askRemove(member)}>Decline</Button>}
                    {superAdmin
                      ? (
                        <Button variant="secondary" aria-label={`Attach a GitHub account to ${member.display_name}`} onClick={() => setAttaching(member)}>
                          <GitHub aria-hidden />
                          Attach GitHub account
                        </Button>
                      )
                      : <span className="text-ui-sm text-muted">Waiting for a super admin</span>}
                  </span>
                </InsetListItem>
              )
            })}
          </InsetList>
        </section>
      )}
      {superAdmin && <NoGitHubNotice client={client} members={people.filter((m) => signIns[m.id])} signIns={signIns} />}
      <section aria-label="People" className="flex min-w-0 flex-col gap-2">
        <SectionLabel as="h2" className="flex items-center gap-1.5">Members <CountBadge>{people.length}</CountBadge></SectionLabel>
        {!superAdmin && <p className="text-ui-sm text-muted">You see super admins and the members of workspaces you can use.</p>}
        {canShare && people.length > 1 && <AccountSharingNote />}
        {sharing.notices}
        <ul className="flex min-w-0 flex-col divide-y divide-seam rounded-panel border border-seam">
          {people.map((member) => {
            const you = member.id === self?.id
            const seen = lastSeen.get(member.id)
            const github = signIns[member.id]?.identities.find((i) => i.provider === 'github')?.login
            const devices = signIns[member.id] ? signedIn(signIns[member.id].devices) : []
            const devicesLabel = devices.length === 1 ? '1 device' : `${devices.length} devices`
            const expanded = open.has(member.id) && devices.length > 0
            const count = workspaceCount(member)
            const editsAccess = canAccess && !you && member.role !== 'super_admin' && (superAdmin || member.role !== 'admin')
            const stranded = superAdmin && !!signIns[member.id] && cannotSignIn(signIns[member.id], tailnetSignIn)
            const meta = [
              github && <span key="login" className="truncate">@{github}</span>,
              !canRole && <span key="role">{roleLabel[member.role]}</span>,
              count && !editsAccess && <span key="count">{count}</span>,
              stranded
                ? (
                  <Button key="seen" variant="quiet" className="rounded-chip" onClick={() => document.getElementById(attachButtonID(member))?.focus()}>
                    <Badge tone="needs-you">Can&apos;t sign in</Badge>
                  </Button>
                )
                : online.has(member.id)
                  ? <span key="seen" className="text-text">Online</span>
                  : <span key="seen">{seen ? <>seen <RelativeTime at={seen} /></> : 'Offline'}</span>,
              !you && sharing.sharesWithMe(member.id) && <span key="shares">shares their agent logins with you</span>,
              devices.length > 0 && (
                <Button key="devices" variant="quiet" className="text-ui-sm" aria-expanded={expanded} aria-controls={`devices-${member.id}`}
                  aria-label={`${devicesLabel} of ${member.display_name}`} onClick={() => toggle(member.id)}>
                  {devicesLabel}
                  <ChevronDown aria-hidden className={cn('size-3.5 transition-transform duration-200 motion-reduce:transition-none', expanded && 'rotate-180')} />
                </Button>
              ),
            ].filter((part): part is ReactElement => !!part)
            return (
              <li key={member.id} id={rowID(member)} tabIndex={-1} aria-label={member.display_name} className={cn(focusRingInset, 'relative flex min-w-0 flex-col')}>
                <div className="flex min-w-0 flex-wrap items-center gap-3 px-3 py-2.5">
                  <Avatar name={member.display_name} color={member.color} presence={online.has(member.id) ? undefined : 'offline'} size="header" className="size-7" />
                  <span className={cn('flex min-w-0 flex-[1_1_14rem] flex-col max-sm:basis-0', canRemove && 'max-sm:pr-10')}>
                    <span className="flex min-w-0 items-baseline gap-1">
                      <span className="min-w-0 truncate text-ui font-medium text-text">{member.display_name}</span>
                      {you && <span className="shrink-0 text-ui-sm text-muted">(you)</span>}
                    </span>
                    {/* A dot that starts a wrapped line falls outside the clip. */}
                    <span className="flex min-w-0 flex-wrap items-center gap-x-4 text-ui-sm text-muted [clip-path:inset(-4px)]">
                      {meta.map((part, i) => (
                        <span key={part.key} className="relative flex min-w-0 items-center">
                          {i > 0 && <span aria-hidden className="absolute -left-2.5 w-1 text-center">·</span>}
                          {part}
                        </span>
                      ))}
                    </span>
                  </span>
                  {((canShare && !you) || canRole || canAccess || canRemove) && (
                    <span className="ml-auto flex shrink-0 flex-wrap items-center gap-x-2 gap-y-3 max-sm:order-last max-sm:w-full max-sm:pl-10">
                      {canShare && !you && (
                        <span className="flex items-center gap-2 max-sm:w-full sm:mr-2">
                          <Switch
                            id={`share-${member.id}`}
                            aria-label={`${member.display_name} can use my agent logins`}
                            checked={sharing.shares(member.id)}
                            disabled={sharing.pending.has(member.id)}
                            onCheckedChange={() => sharing.toggle(member)}
                          />
                          <label htmlFor={`share-${member.id}`} className="text-ui-sm whitespace-nowrap text-text">Can use my agent logins</label>
                        </span>
                      )}
                      {canRole && (
                        <Select value={member.role} onValueChange={(role) => changeRole(member, role as Member['role'])}>
                          <SelectTrigger aria-label={`Role of ${member.display_name}`} className="h-7 w-32 max-sm:flex-1">
                            <SelectValue />
                          </SelectTrigger>
                          <SelectContent>
                            {roles.filter((role) => scoped || role !== 'super_admin').map((role) => (
                              <SelectItem key={role} value={role} description={roleDescription[role]}>{roleLabel[role]}</SelectItem>
                            ))}
                          </SelectContent>
                        </Select>
                      )}
                      {canAccess && (editsAccess
                        ? <Button variant="secondary" className="w-30" aria-label={`${count ?? 'Workspaces'} of ${member.display_name}`} onClick={() => setAccessing(member)}>{count ?? 'Workspaces'}</Button>
                        : <span aria-hidden className="w-30" />)}
                      {/* On a phone the trash button moves to the row's corner, so the role select and the workspaces button fit on one line. */}
                      {canRemove && (you
                        ? <span aria-hidden className="w-7 max-sm:hidden coarse:w-11" />
                        : (
                          <Button variant="ghost" size="icon" className="max-sm:absolute max-sm:top-1.5 max-sm:right-1.5" label={`Remove ${member.display_name}`} onClick={() => askRemove(member)}>
                            <Trash2 />
                          </Button>
                        ))}
                    </span>
                  )}
                  {expanded && (
                    <div id={`devices-${member.id}`} className="flex w-full min-w-0 flex-col gap-1.5 pl-10">
                      <SignedInDevices client={client} devices={devices} owner={you ? undefined : member.display_name}
                        onRevoked={() => reloadSignIns(member.id)} focusAfter={() => document.getElementById(rowID(member))?.focus()} />
                    </div>
                  )}
                </div>
              </li>
            )
          })}
        </ul>
      </section>
      {attaching && <AttachDialog member={attaching} onClose={() => setAttaching(null)} />}
      {accessing && (
        <MemberAccessDialog client={client} member={accessing} access={access} onChanged={reloadAccess} onClose={() => setAccessing(null)} />
      )}
      {removing && (
        <Confirm
          {...removal(removing, held)}
          secondary={held && <Button variant="secondary" onClick={() => showSessions(removing)}>Show {removing.display_name}&apos;s sessions</Button>}
          onConfirm={() => client.memberRemove(removing.id).catch((err: unknown) => {
            setRefused({ id: removing.id, error: message(err) })
            throw err
          })}
          onDone={() => {
            toast.success(`${removing.display_name} ${removing.pending ? 'declined' : 'removed'}`)
            void refetch()
          }}
          onClose={closeRemove}
        />
      )}
      {demoting && self && (
        <Confirm
          title="Give up your super admin role?"
          description={`You become ${roleLabel[demoting].toLowerCase()} and lose server-wide admin access at once. Another super admin has to hand it back.`}
          action={`Become ${roleLabel[demoting].toLowerCase()}`}
          pending={`Becoming ${roleLabel[demoting].toLowerCase()}…`}
          onConfirm={() => client.memberRole(self.id, demoting)}
          onDone={() => {
            toast.success(`You are now ${roleLabel[demoting].toLowerCase()}`)
            void refetch()
          }}
          onClose={() => setDemoting(null)}
        />
      )}
    </>
  )
}
