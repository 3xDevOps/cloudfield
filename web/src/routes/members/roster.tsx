import { type ReactNode, useCallback, useEffect, useRef, useState } from 'react'
import { toast } from 'sonner'
import { ChevronRight, GitHub, Trash2 } from '@/components/icons'
import { Confirm } from '@/components/confirm'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import { Callout } from '@/components/ui/callout'
import { Collapsible, CollapsibleContent } from '@/components/ui/collapsible'
import { FailureCallout } from '@/components/ui/failure-callout'
import { RelativeTime } from '@/components/ui/relative-time'
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from '@/components/ui/select'
import { Switch } from '@/components/ui/switch'
import { StatusMark } from '@/components/ui/status-dot'
import { ApiError, codeDenied, type Api } from '@/lib/api'
import { message } from '@/lib/format'
import { isAdminRole } from '@/lib/permissions'
import type { Member, MemberIdentities, WorkspaceAccess } from '@/lib/types'
import { chevronTurn, cn } from '@/lib/utils'
import { AccountSharingNote, SharingInfo, useAccountSharing } from '@/routes/members/account-sharing'
import { SignedInDevices, signedIn } from '@/routes/members/devices'
import { MemberAccessDialog } from '@/routes/members/member-access'
import { AttachDialog, cannotSignIn } from '@/routes/members/no-github'
import { LinkDialog } from '@/routes/members/sign-ins'
import { cell, Face, Group, MembersTable, roleIcon, Stats, tableRow, Who } from '@/routes/members/table'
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

export function RoleText({ role }: { role: Member['role'] }) {
  const Icon = roleIcon[role]
  return (
    <span className="flex min-w-0 items-center gap-1.5 @min-[50rem]:px-2">
      <Icon aria-hidden className="size-3.5 shrink-0 text-icon-faint" />
      <span className="truncate">{roleLabel[role]}</span>
    </span>
  )
}

/** "1 to let in / 1 can't sign in", leaving out a part that is zero. */
const waitingLine = (pending: number, stranded: number) =>
  [pending > 0 && `${pending} to let in`, stranded > 0 && `${stranded} can't sign in`].filter(Boolean).join(' / ') || 'Nobody waiting'

const expiresSoon = (at: string) => Date.parse(at) - Date.now() < 86_400_000

const counted = (n: number, one: string, many: string) => `${n} ${n === 1 ? one : many}`

/** Up to three names, then how many more, so an error that reaches every member stays one line. */
export const namesOf = (names: string[]) => (names.length <= 3 ? names.join(', ') : `${names.slice(0, 3).join(', ')} and ${names.length - 3} more`)

/** `alone` leaves out the counts: a team of one has nothing to count yet. */
export function Roster({ client, invited, alone }: { client: Api; invited?: ReactNode; alone: boolean }) {
  const members = useStore((s) => s.members)
  const setMemberList = useStore((s) => s.setMemberList)
  const presence = useStore((s) => s.presence)
  const invitations = useStore((s) => s.invitations)
  const self = useStore((s) => s.info?.member)
  const tailnetSignIn = useStore((s) => !!s.info?.tailnet_identity_auth)
  const caps = useCapability()
  const isAdmin = useIsAdmin()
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
  const stranded = (member: Member) => superAdmin && !!signIns[member.id] && cannotSignIn(signIns[member.id], tailnetSignIn)
  const workspaceCount = (member: Member) => {
    if (!superAdmin || !scoped || Object.keys(access).length === 0) return null
    if (member.role === 'super_admin') return 'Every workspace'
    const n = Object.values(access).filter((a) => reaches(a, member.id)).length
    return n === 1 ? '1 workspace' : `${n} workspaces`
  }
  const workspacesShown = canAccess || (superAdmin && scoped && Object.keys(access).length > 0) || !!invitations?.some((i) => i.workspace_ids?.length)
  const sharable = canShare && people.length > 1
  const strandedCount = people.filter(stranded).length

  const memberRow = (member: Member) => {
    const you = member.id === self?.id
    const seen = lastSeen.get(member.id)
    const github = signIns[member.id]?.identities.find((i) => i.provider === 'github')?.login
    const devices = signIns[member.id] ? signedIn(signIns[member.id].devices) : null
    const devicesLabel = devices?.length === 1 ? '1 device' : `${devices?.length} devices`
    const expanded = open.has(member.id) && !!devices?.length
    const count = workspaceCount(member)
    const editsAccess = canAccess && !you && member.role !== 'super_admin' && (superAdmin || member.role !== 'admin')
    const cannot = stranded(member)
    const presenceWord = online.has(member.id)
      ? <span className="text-text">Online</span>
      : <span>{seen ? <>seen <RelativeTime at={seen} /></> : 'Offline'}</span>
    return (
      <Collapsible key={member.id} asChild open={expanded}>
        <li id={rowID(member)} tabIndex={-1} aria-label={member.display_name} data-flow className={cn(tableRow, expanded && 'bg-hover')}>
          <Who
            face={<Face member={member} presence={online.has(member.id) ? undefined : 'offline'} />}
            name={member.display_name}
            you={you}
            line={cannot
              ? (
                <>
                  <Badge tone="warning">Can&apos;t sign in</Badge>
                  <Button size="sm" variant="quiet" aria-label={`Attach a GitHub account to ${member.display_name}`} onClick={() => setAttaching(member)}>
                    <GitHub aria-hidden />
                    Attach
                  </Button>
                </>
              )
              : <>{github && <><span className="min-w-0 truncate">@{github}</span><span aria-hidden>/</span></>}<span className="shrink-0">{presenceWord}</span></>}
          />
          <span data-flow className="flex w-full min-w-0 flex-wrap items-center gap-x-3 gap-y-2 pl-10.5 @min-[50rem]:contents">
            <span className={cn(cell, 'empty:@max-[50rem]:hidden')}>
              {canRole
                ? (
                  <Select value={member.role} onValueChange={(role) => changeRole(member, role as Member['role'])}>
                    <SelectTrigger look="quiet" aria-label={`Role of ${member.display_name}`} className="w-full @max-[50rem]:w-36">
                      <SelectValue />
                    </SelectTrigger>
                    <SelectContent>
                      {roles.filter((role) => scoped || role !== 'super_admin').map((role) => {
                        const Icon = roleIcon[role]
                        return (
                          <SelectItem key={role} value={role} description={roleDescription[role]}>
                            <span className="flex min-w-0 items-center gap-1.5"><Icon aria-hidden className="size-3.5 shrink-0 text-icon-faint" /><span className="truncate">{roleLabel[role]}</span></span>
                          </SelectItem>
                        )
                      })}
                    </SelectContent>
                  </Select>
                )
                : <RoleText role={member.role} />}
            </span>
            <span className={cn(cell, 'empty:@max-[50rem]:hidden')}>
              {editsAccess
                ? (
                  <Button size="sm" variant="ghost" className="max-w-full justify-start px-2" aria-label={`${count ?? 'Workspaces'} of ${member.display_name}`} onClick={() => setAccessing(member)}>
                    <span className="truncate">{count ?? 'Workspaces'}</span>
                  </Button>
                )
                : count && <span className="truncate @min-[50rem]:px-2">{count}</span>}
            </span>
            <span className={cn(cell, 'empty:@max-[50rem]:hidden')}>
              {devices && (devices.length > 0
                ? (
                  <Button size="sm" variant="ghost" className="px-2" aria-expanded={expanded} aria-controls={`devices-${member.id}`}
                    aria-label={`${devicesLabel} of ${member.display_name}`} onClick={() => toggle(member.id)}>
                    {devicesLabel}
                    <ChevronRight aria-hidden className={cn('size-3.5', chevronTurn, expanded && 'rotate-90')} />
                  </Button>
                )
                : <span className="@min-[50rem]:px-2">No devices</span>)}
            </span>
            <span className={cn(cell, 'gap-2 empty:@max-[50rem]:hidden')}>
              {canShare && !you && (
                <>
                  <Switch
                    size="compact"
                    id={`share-${member.id}`}
                    aria-label={`${member.display_name} can use my agent logins`}
                    checked={sharing.shares(member.id)}
                    disabled={sharing.pending.has(member.id)}
                    onCheckedChange={() => sharing.toggle(member)}
                  />
                  <label htmlFor={`share-${member.id}`} className="whitespace-nowrap text-text @min-[50rem]:sr-only">Can use my agent logins</label>
                </>
              )}
              {!you && sharing.sharesWithMe(member.id) && <Badge className="min-w-0">Shares with you</Badge>}
            </span>
          </span>
          <span className="@max-[50rem]:absolute @max-[50rem]:top-2 @max-[50rem]:right-2">
            {canRemove && !you && (
              <Button variant="ghost" size="icon" className="text-icon-faint group-hover/row:text-muted" label={`Remove ${member.display_name}`} onClick={() => askRemove(member)}>
                <Trash2 />
              </Button>
            )}
          </span>
          <CollapsibleContent id={`devices-${member.id}`} className="w-full min-w-0 @min-[50rem]:col-span-full">
            {devices && (
              <div className="pt-1 pb-2 pl-10.5">
                <SignedInDevices client={client} devices={devices} owner={you ? undefined : member.display_name}
                  onRevoked={() => reloadSignIns(member.id)} focusAfter={() => document.getElementById(rowID(member))?.focus()} />
              </div>
            )}
          </CollapsibleContent>
        </li>
      </Collapsible>
    )
  }

  return (
    <>
      {isAdmin && !alone && (
        <Stats cells={[
          { label: 'Members', value: people.length, line: `${people.filter((m) => online.has(m.id)).length} online now` },
          { label: 'Needs an admin', value: pending.length + strandedCount, needsYou: superAdmin, line: waitingLine(pending.length, strandedCount) },
          invitations && caps.hasMethod('member.invitation.list') && {
            label: 'Invitations',
            value: invitations.length,
            line: invitations.length === 0
              ? 'None open'
              : `${counted(invitations.filter((i) => !i.provisional && expiresSoon(i.expires_at)).length, 'expires', 'expire')} within a day`,
          },
          sharable && {
            label: 'Use your agent logins',
            value: people.filter((m) => m.id !== self?.id && sharing.shares(m.id)).length,
            line: `${counted(people.filter((m) => m.id !== self?.id && sharing.sharesWithMe(m.id)).length, 'shares', 'share')} theirs with you`,
          },
        ]} />
      )}
      {failures.map((failure) => <FailureCallout key={failure.id} error={failure.error} onRetry={failure.retry} />)}
      {[...new Set(Object.values(signInErrors))].map((error) => (
        <Callout key={error} tone="failed" role="alert" title={`Could not read the sign-ins of ${namesOf(all.filter((m) => signInErrors[m.id] === error).map((m) => m.display_name))}`}>
          {error}
        </Callout>
      ))}
      {sharable && <AccountSharingNote className="@min-[50rem]:hidden" />}
      <MembersTable sharing={sharable && <>Uses my logins<SharingInfo /></>} workspaces={workspacesShown}>
        {pending.length > 0 && (
          <Group aria-label="Pending members" label="Needs an admin" count={pending.length} note="Asked to join from the tailnet."
            mark={superAdmin && <StatusMark tone="needs-you" size={12} label="Needs you" />}>
            <ul className="flex min-w-0 flex-col">
              {pending.map((member) => {
                const login = signIns[member.id]?.tailnet_login
                return (
                  <li key={member.id} aria-label={member.display_name} data-flow className={tableRow}>
                    <Who
                      face={<Face member={member} />}
                      name={member.display_name}
                      line={<><Badge tone={superAdmin ? 'needs-you' : undefined}>Waiting for GitHub</Badge>{login && <span className="truncate">Tailscale login {login}</span>}</>}
                    />
                    <span className={cn(cell, '@max-[50rem]:pl-10.5')}><RoleText role={member.role} /></span>
                    <span className="flex min-w-0 items-center justify-end gap-2 @max-[50rem]:w-full @min-[50rem]:col-span-4">
                      {canRemove && <Button size="sm" variant="ghost" onClick={() => askRemove(member)}>Decline</Button>}
                      {superAdmin
                        ? (
                          <Button size="sm" variant="secondary" aria-label={`Attach a GitHub account to ${member.display_name}`} onClick={() => setAttaching(member)}>
                            <GitHub aria-hidden />
                            Attach GitHub account
                          </Button>
                        )
                        : <span className="truncate text-ui-sm text-muted">Waiting for a super admin</span>}
                    </span>
                  </li>
                )
              })}
            </ul>
          </Group>
        )}
        <Group aria-label="People" label="Members" count={people.length}>
          {sharing.hasNotices && <div className="flex min-w-0 flex-col gap-2 px-3.5 pb-2">{sharing.notices}</div>}
          <ul className="flex min-w-0 flex-col">
            {[...people].sort((a, b) => Number(stranded(b)) - Number(stranded(a))).map(memberRow)}
          </ul>
        </Group>
        {invited}
      </MembersTable>
      {attaching && (attaching.id === self?.id
        ? <LinkDialog client={client} self={attaching} onClose={() => setAttaching(null)} />
        : <AttachDialog member={attaching} onClose={() => setAttaching(null)} />)}
      {accessing && (
        <MemberAccessDialog client={client} member={accessing} access={access} onChanged={reloadAccess} onClose={() => setAccessing(null)} />
      )}
      {removing && (
        <Confirm
          {...removal(removing, held)}
          tone="danger"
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
          tone="danger"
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
