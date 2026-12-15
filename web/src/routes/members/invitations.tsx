import { type ComponentProps, useEffect, useId, useRef, useState } from 'react'
import { flushSync } from 'react-dom'
import { toast } from 'sonner'
import { CopyableCommand } from '@/components/copyable-command'
import { Confirm } from '@/components/confirm'
import { Check, CircleCheck, Copy, TriangleAlert } from '@/components/icons'
import { Button } from '@/components/ui/button'
import { Callout } from '@/components/ui/callout'
import { CountBadge } from '@/components/ui/count-badge'
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle, stickyFooterClass } from '@/components/ui/dialog'
import { FailureCallout } from '@/components/ui/failure-callout'
import { FormField } from '@/components/ui/form-field'
import { Input } from '@/components/ui/input'
import { InsetList, InsetListItem } from '@/components/ui/inset-list'
import { Radio, RadioGroup } from '@/components/ui/radio'
import { SectionLabel } from '@/components/ui/section-label'
import { IconSwap } from '@/components/ui/text-swap'
import { ApiError, codeNotFound, type Api } from '@/lib/api'
import { copyText } from '@/lib/clipboard'
import { errorSentence, message, providerName, timeAgo } from '@/lib/format'
import { useReturnFocus, useTimedFlag } from '@/lib/hooks'
import { memberName } from '@/lib/member-name'
import type { Invitation, InvitationResult, Member, ServerEdge } from '@/lib/types'
import { cn } from '@/lib/utils'
import { draftKey, useFailure } from '@/components/failure'
import { roleDescription, roleLabel } from '@/routes/members/roster'
import { administered, invitableRoles, WorkspacePicker, workspacesValid } from '@/routes/members/workspace-picker'
import { sameIdentity, useStore } from '@/store'
import { useIsSuperAdmin, useSelfRole, useWorkspaceAccessServer } from '@/store/hooks'
import type { ListedInvitation } from '@/store/members'
import { optimistic, refusedByServer, stillWaiting, usePastDeadline } from '@/store/optimistic'

export function invitee(invitation: Invitation): string {
  if (invitation.login) return `@${invitation.login}`
  if (!invitation.provider || invitation.provider === 'github') return invitation.email ?? ''
  return `${invitation.email} on ${providerName[invitation.provider] ?? invitation.provider}`
}

const emailPattern = /^[^\s@]+@[^\s@]+$/
// Loose on purpose: managed GitHub users have an underscore in their login, and the server takes any login.
const loginPattern = /^[a-z\d][a-z\d_-]*$/i
const profileLink = /^(?:https?:\/\/)?(?:www\.)?github\.com\/([^/?#\s]+)\/?(?:[?#]\S*)?$/i

/** The GitHub login in a typed login, an @login or a pasted profile link; null when there is none. */
export function githubLoginOf(input: string): string | null {
  const text = input.trim().replace(/^@/, '')
  const login = profileLink.exec(text)?.[1] ?? text
  return loginPattern.test(login) ? login : null
}

export interface InviteDraft {
  by: 'login' | 'email'
  who: string
  role: Member['role']
  workspaceIDs: string[]
}

/** `member.invitation.create` carries no idempotency key, so an unanswered create is never resent. */
export function createInvitation(client: Api, draft: InviteDraft): Promise<InvitationResult> {
  const { addInvitation, dropInvitation, info } = useStore.getState()
  const same = sameIdentity()
  const target = draft.by === 'login' ? { login: draft.who.trim() } : { email: draft.who.trim() }
  const now = new Date().toISOString()
  const provisional: ListedInvitation = {
    id: crypto.randomUUID(),
    provider: 'github',
    ...target,
    role: draft.role,
    workspace_ids: draft.workspaceIDs,
    created_by: info?.member.id ?? '',
    created_at: now,
    expires_at: now,
    provisional: true,
  }
  addInvitation(provisional)
  const drop = () => same() && dropInvitation(provisional.id)
  return client.memberInvitationCreate({ ...target, role: draft.role, workspace_ids: draft.workspaceIDs.length > 0 ? draft.workspaceIDs : undefined }).then(
    (created) => {
      if (same()) addInvitation({ ...created.invitation, link: created.link }, provisional.id)
      return created
    },
    (cause: unknown) => {
      if (refusedByServer(cause)) {
        drop()
        throw cause
      }
      const unsure = new Error(`${errorSentence(cause)} The invitation may have been created; check Invitations before you invite again.`)
      return client.memberInvitationList().then(
        (list) => {
          const held = list.find((i) => i.login === target.login && i.email === target.email && i.role === draft.role)
          if (!held) {
            drop()
            throw unsure
          }
          if (same()) addInvitation(held, provisional.id)
          throw new Error(`${errorSentence(cause)} The server created the invitation, but its link came only in the answer that was lost; revoke it and invite again.`)
        },
        () => {
          drop()
          throw unsure
        },
      )
    },
  )
}

export function draftOf(invitation: Invitation): InviteDraft {
  return {
    by: invitation.login ? 'login' : 'email',
    who: invitation.login ?? invitation.email ?? '',
    role: invitation.role ?? 'collaborator',
    workspaceIDs: invitation.workspace_ids ?? [],
  }
}

/** "in 6 days"; under a day, as timeAgo words it. */
function expiresIn(at: string): string {
  const left = Date.parse(at) - Date.now()
  const days = Math.round(left / 86_400_000)
  return left >= 86_400_000 ? `in ${days} ${days === 1 ? 'day' : 'days'}` : timeAgo(at)
}

function Creating() {
  return usePastDeadline(true) ? stillWaiting : 'Creating…'
}

const invitationsID = 'invitations'
const copyLinkID = (invitation: Invitation) => `copy-link-${invitation.id}`

function CopyLink({ id, text, label = 'Copy link', variant }: { id?: string; text: string; label?: string; variant?: 'secondary' }) {
  const [copied, confirm] = useTimedFlag(1800)
  return (
    <Button
      id={id}
      type="button"
      variant={variant}
      aria-label={copied ? 'Copied' : label}
      onClick={() => void copyText(text, null, { quiet: true }).then((done) => done && confirm())}
    >
      <IconSwap swapped={copied} from={<Copy />} to={<Check />} />
      {copied ? 'Copied' : 'Copy link'}
    </Button>
  )
}

export function InvitationsSection({ client, onNewLink }: { client: Api; onNewLink: (invitation: Invitation) => void }) {
  const members = useStore((s) => s.members)
  const mergedInto = useStore((s) => s.mergedInto)
  const invitations = useStore((s) => s.invitations)
  const workspaces = useStore((s) => s.workspaces)
  const self = useStore((s) => s.info?.member.id)
  // Accepting an invitation closes it and registers the new member's device.
  const devices = useStore((s) => s.devices)
  const [error, setError] = useState<string | null>(null)
  const [revoking, setRevoking] = useState<Invitation | null>(null)
  const { failures, run } = useFailure()

  useEffect(() => {
    let live = true
    const { invitations: since, readInvitations } = useStore.getState()
    readInvitations(client.memberInvitationList()).then(
      (list) => {
        if (!live) return
        setError(null)
        useStore.getState().setInvitations(list, since)
      },
      (err: unknown) => live && setError(message(err)),
    )
    return () => {
      live = false
    }
  }, [client, devices])

  const revoke = (invitation: Invitation) => {
    const { addInvitation, dropInvitation, setRevokingInvitation } = useStore.getState()
    const same = sameIdentity()
    let attempts = 0
    void run((answered) => optimistic({
      apply: () => {
        setRevokingInvitation(invitation.id, true)
        dropInvitation(invitation.id)
      },
      send: () => {
        const retried = attempts++ > 0
        return client.memberInvitationRevoke(invitation.id).catch((cause: unknown) => {
          if (!(retried && cause instanceof ApiError && cause.code === codeNotFound)) throw cause
        })
      },
      confirm: () => {
        answered()
        setRevokingInvitation(invitation.id, false)
        if (same()) dropInvitation(invitation.id)
      },
      revert: () => {
        setRevokingInvitation(invitation.id, false)
        if (same()) addInvitation(invitation)
      },
    }), { onDone: () => toast.success(`Invitation for ${invitee(invitation)} revoked`), key: invitation.id })
  }

  const nameOf = (id: string) => memberName({ members, mergedInto }, id)
  const shown = invitations ?? []
  if (!error && failures.length === 0 && shown.length === 0) return null

  return (
    <section aria-label="Invitations" className="flex min-w-0 flex-col gap-2">
      <SectionLabel as="h2" id={invitationsID} tabIndex={-1} className="flex items-center gap-1.5 outline-none">Invitations <CountBadge>{shown.length}</CountBadge></SectionLabel>
      {error && <Callout tone="failed" role="alert">{error}</Callout>}
      {failures.map((failure) => <FailureCallout key={failure.id} error={failure.error} onRetry={failure.retry} />)}
      {shown.length > 0 && (
        <InsetList aria-label="Open invitations">
          {shown.map((invitation) => {
            const details = [
              invitation.member_id ? `Links to ${nameOf(invitation.member_id)}` : invitation.role && roleLabel[invitation.role],
              invitation.workspace_ids?.length ? invitation.workspace_ids.map((id) => workspaces[id]?.name ?? id).join(', ') : null,
              `invited by ${invitation.created_by === self ? 'you' : nameOf(invitation.created_by)}`,
            ].filter(Boolean).join(' · ')
            return (
              <InsetListItem key={invitation.id} className="flex-wrap gap-y-2">
                <span className="flex min-w-0 flex-[1_1_14rem] flex-col">
                  <span className="truncate text-ui font-medium text-text">{invitee(invitation)}</span>
                  <span className="text-ui-sm break-words text-muted">
                    {details}
                    {' · '}
                    {invitation.provisional ? <Creating /> : `expires ${expiresIn(invitation.expires_at)}`}
                  </span>
                </span>
                {!invitation.provisional && (
                  <span className="ml-auto flex shrink-0 items-center gap-2">
                    {invitation.link
                      ? <CopyLink id={copyLinkID(invitation)} variant="secondary" text={invitation.link} label={`Copy link for ${invitee(invitation)}`} />
                      : !invitation.member_id && (
                        <Button variant="secondary" aria-label={`Copy link for ${invitee(invitation)}`}
                          hint="Makes a new link; the old one stops working."
                          onClick={() => onNewLink(invitation)}>
                          <Copy aria-hidden />
                          Copy link
                        </Button>
                      )}
                    <Button variant="ghost" aria-label={`Revoke invitation for ${invitee(invitation)}`} onClick={() => setRevoking(invitation)}>
                      Revoke
                    </Button>
                  </span>
                )}
              </InsetListItem>
            )
          })}
        </InsetList>
      )}
      {revoking && (
        <Confirm
          title={`Revoke the invitation for ${invitee(revoking)}?`}
          description={revoking.member_id
            ? `${invitee(revoking)} can no longer sign in as ${nameOf(revoking.member_id)} with this link.`
            : `${invitee(revoking)} can no longer join this server.`}
          action="Revoke"
          onConfirm={async () => revoke(revoking)}
          onDone={() => {}}
          onClose={() => setRevoking(null)}
        />
      )}
    </section>
  )
}

function blocked(edge: ServerEdge | null): 'off' | 'unclaimed' | null {
  if (!edge) return null
  if (edge.edge_url === '') return 'off'
  return !edge.claimed && edge.owner === null ? 'unclaimed' : null
}

export function InviteDialog({ draft, error, pending = false, created, onClose, onInvite, onNewLink, onAnother }: {
  draft?: InviteDraft
  error?: string
  pending?: boolean
  created?: InvitationResult
  onClose: () => void
  onInvite: (draft: InviteDraft) => void
  onNewLink: (invitation: Invitation) => void
  onAnother: () => void
}) {
  const returnFocus = useReturnFocus()
  const reason = blocked(useStore((s) => s.edge))
  return (
    <Dialog open onOpenChange={onClose}>
      <DialogContent
        className="sm:max-w-md"
        {...returnFocus}
        onCloseAutoFocus={(event) => {
          returnFocus.onCloseAutoFocus(event)
          if (event.defaultPrevented) return
          // A new link revokes the invitation whose Copy link opened the dialog, and that button with it.
          event.preventDefault()
          ;((created && document.getElementById(copyLinkID(created.invitation))) || document.getElementById(invitationsID))?.focus()
        }}
      >
        {created
          ? <Invited created={created} onClose={onClose} onAnother={onAnother} />
          : reason
            ? <CannotInvite reason={reason} onClose={onClose} />
            : <InviteForm key={draftKey(draft)} draft={draft} error={error} pending={pending} onClose={onClose} onInvite={onInvite} onNewLink={onNewLink} />}
      </DialogContent>
    </Dialog>
  )
}

function CannotInvite({ reason, onClose }: { reason: 'off' | 'unclaimed'; onClose: () => void }) {
  const superAdmin = useIsSuperAdmin()
  const open = () => {
    onClose()
    useStore.getState().navigate('settings', { section: 'edge' })
  }
  return (
    <>
      <DialogHeader>
        <DialogTitle>Invite a member</DialogTitle>
        <DialogDescription>
          {reason === 'off'
            ? 'Teammates sign in with GitHub, and GitHub sign-in is off on this server.'
            : 'Teammates sign in with GitHub, and this server is not connected to a GitHub account yet.'}
        </DialogDescription>
      </DialogHeader>
      {!superAdmin ? (
        <p className="text-ui text-text">
          {reason === 'off' ? 'A super admin turns it on first.' : 'A super admin connects their GitHub account in Settings › Remote access first.'}
        </p>
      ) : reason === 'off' ? (
        <div className="flex min-w-0 flex-col gap-2 text-ui text-text">
          <p>Run on the server:</p>
          <CopyableCommand command="sudo cloudfield-server config set edge-url https://edge.cloudfield.ai" wrap />
          <CopyableCommand command="sudo systemctl restart cloudfield-server" wrap />
          <p>Then connect your GitHub account in Settings › Remote access.</p>
        </div>
      ) : (
        <p className="text-ui text-text">Connect your GitHub account in Settings › Remote access, then invite.</p>
      )}
      <DialogFooter>
        <Button variant="secondary" onClick={onClose}>Close</Button>
        {superAdmin && <Button onClick={open}>Open Remote access</Button>}
      </DialogFooter>
    </>
  )
}

function InviteForm({ draft, error, pending, onClose, onInvite, onNewLink }: {
  draft?: InviteDraft
  error?: string
  pending: boolean
  onClose: () => void
  onInvite: (draft: InviteDraft) => void
  onNewLink: (invitation: Invitation) => void
}) {
  const [by, setBy] = useState(draft?.by ?? 'login')
  const [who, setWho] = useState(draft?.who ?? '')
  const [touched, setTouched] = useState(false)
  const [role, setRole] = useState<Member['role']>(draft?.role ?? 'collaborator')
  const selfRole = useSelfRole()
  const scoped = useWorkspaceAccessServer()
  const choices = administered(useStore((s) => s.workspaces), selfRole)
  const invitations = useStore((s) => s.invitations)
  const [picked, setPicked] = useState(draft?.workspaceIDs ?? (choices.length === 1 && selfRole !== 'super_admin' ? [choices[0].id] : []))
  const late = usePastDeadline(pending)
  const roleID = useId()
  const field = useRef<HTMLInputElement>(null)

  const login = githubLoginOf(who)
  const target = by === 'login' ? login : emailPattern.test(who.trim()) ? who.trim() : null
  const invalid = touched && who.trim() !== '' && target === null
  const held = target && invitations?.find((i) => {
    const prior = draftOf(i)
    return !i.member_id && !i.provisional && prior.by === by && prior.who.toLowerCase() === target.toLowerCase()
  })
  const workspacesOK = role === 'super_admin' || workspacesValid(selfRole, picked, scoped)

  const switchBy = () => {
    flushSync(() => {
      setBy(by === 'login' ? 'email' : 'login')
      setWho('')
      setTouched(false)
    })
    field.current?.focus()
  }

  return (
    <form
      aria-label="Invite a member"
      className="flex min-w-0 flex-col gap-4"
      noValidate
      onSubmit={(e) => {
        e.preventDefault()
        setTouched(true)
        if (!target || !workspacesOK || held) return
        onInvite({ by, who: target, role, workspaceIDs: role === 'super_admin' || !scoped ? [] : picked })
      }}
    >
      <DialogHeader>
        <DialogTitle>Invite a member</DialogTitle>
        <DialogDescription>They join by signing in with GitHub. You also get a link to send them.</DialogDescription>
      </DialogHeader>
      <div className="flex min-w-0 flex-col gap-2">
        <FormField
          label={by === 'login' ? 'GitHub username' : 'Email of their GitHub account'}
          error={invalid ? (by === 'login' ? 'Enter a GitHub username, such as octocat, or paste their profile link.' : 'Enter an email address.') : undefined}
          help={held && (
            <>
              {invitee(held)} already has an invitation.{' '}
              <Button type="button" variant="link" className="text-ui-sm" disabled={pending} onClick={() => onNewLink(held)}>Copy a new link</Button>
            </>
          )}
        >
          {by === 'login' ? (
            <AtInput ref={field} value={who} onChange={setWho} onBlur={() => setTouched(true)} />
          ) : (
            <Input ref={field} type="email" autoComplete="off" placeholder="dana@example.com" value={who} onChange={(e) => setWho(e.target.value)} onBlur={() => setTouched(true)} />
          )}
        </FormField>
        <Button type="button" variant="link" className="self-start text-ui-sm" onClick={switchBy}>
          {by === 'login' ? 'Invite by email instead' : 'Invite by GitHub username instead'}
        </Button>
      </div>
      <div className="flex min-w-0 flex-col gap-1">
        <span id={roleID} className="text-ui font-medium text-text">Role</span>
        <RadioGroup aria-labelledby={roleID} value={role} onValueChange={(value) => setRole(value as Member['role'])} className="gap-0">
          {invitableRoles(selfRole, scoped).map((r) => (
            <label key={r} htmlFor={`${roleID}-${r}`} className="flex min-w-0 cursor-pointer items-start gap-2.5 py-1 coarse:py-2">
              <Radio id={`${roleID}-${r}`} value={r} className="mt-0.5" />
              <span className="flex min-w-0 flex-col">
                <span className="text-ui text-text">{roleLabel[r]}</span>
                <span className="text-ui-sm text-muted">{roleDescription[r]}</span>
              </span>
            </label>
          ))}
        </RadioGroup>
      </div>
      {!scoped ? null : role === 'super_admin'
        ? <p className="text-ui-sm text-muted">A super admin can use every workspace.</p>
        : (
          <WorkspacePicker
            workspaces={choices}
            picked={picked}
            why={choices.length === 0
              ? 'You can invite once you own a workspace. Ask a super admin.'
              : selfRole !== 'super_admin'
                ? 'Pick at least one: you invite people into workspaces you own.'
                : role === 'collaborator' && picked.length === 0
                  ? (
                      <span className="inline-flex gap-1.5 text-state-needs-you">
                        <TriangleAlert aria-hidden className="mt-0.5 size-3.5 shrink-0" />
                        <span>No workspaces selected. They can join, but they need access to a workspace to start a session. You can grant access later.</span>
                      </span>
                    )
                  : 'They reach only the workspaces you pick. Leave all unchecked to choose later.'}
            onChange={setPicked}
          />
        )}
      {/* In the pinned footer, a refusal shows beside Create invite however far the form is scrolled. */}
      <div className={cn(stickyFooterClass, 'flex flex-col gap-3')}>
        {error && <Callout tone="failed" role="alert" title="Couldn't create the invite">{error}</Callout>}
        <DialogFooter>
          <Button type="button" variant="secondary" onClick={onClose}>Cancel</Button>
          <Button type="submit" disabled={pending || who.trim() === '' || !workspacesOK || !!held}>{late ? stillWaiting : pending ? 'Creating…' : 'Create invite'}</Button>
        </DialogFooter>
      </div>
    </form>
  )
}

export function AtInput({ ref, value, onChange, onBlur, ...props }: Omit<ComponentProps<'input'>, 'onChange' | 'value'> & { value: string; onChange: (value: string) => void }) {
  return (
    <span className="relative flex min-w-0">
      <span aria-hidden className="pointer-events-none absolute inset-y-0 left-2 flex items-center text-ui text-muted">@</span>
      <Input
        ref={ref}
        {...props}
        autoComplete="off"
        autoCapitalize="none"
        spellCheck={false}
        placeholder="octocat"
        className="pl-5"
        value={value}
        onBlur={onBlur}
        onChange={(e) => onChange(/^@|github\.com\//i.test(e.target.value.trim()) ? githubLoginOf(e.target.value) ?? e.target.value : e.target.value)}
      />
    </span>
  )
}

function Invited({ created, onClose, onAnother }: { created: InvitationResult; onClose: () => void; onAnother: () => void }) {
  const linkID = useId()
  const workspaces = useStore((s) => s.workspaces)
  const { invitation } = created
  const who = invitee(invitation)
  const granted = [
    invitation.role && roleLabel[invitation.role],
    invitation.workspace_ids?.map((id) => workspaces[id]?.name ?? id).join(', '),
  ].filter(Boolean).join(' · ')
  return (
    <>
      <DialogHeader className="gap-2">
        <CircleCheck aria-hidden className="size-6 text-state-done" />
        <DialogTitle>{who} is invited</DialogTitle>
        {granted && <p className="text-ui-sm text-muted">{granted}</p>}
        <DialogDescription className="text-text">
          Tell {who} to sign in to Cloudfield with GitHub and select Join. Or send them this link: it opens this server directly, with no ID to check.
        </DialogDescription>
      </DialogHeader>
      <div className="flex min-w-0 flex-col gap-1">
        <label htmlFor={linkID} className="sr-only">Invite link</label>
        <div className="flex min-w-0 flex-col gap-2 sm:flex-row">
          <Input id={linkID} readOnly value={created.link} className="min-w-0 font-code text-ui-sm sm:flex-1" onFocus={(e) => e.currentTarget.select()} />
          <CopyLink text={created.link} variant="secondary" />
        </div>
        <p className="text-ui-sm text-muted">The invitation expires {expiresIn(invitation.expires_at)}. It stays under Invitations until they join.</p>
      </div>
      <DialogFooter>
        <Button variant="secondary" onClick={onAnother}>Invite another</Button>
        <Button onClick={onClose}>Done</Button>
      </DialogFooter>
    </>
  )
}
