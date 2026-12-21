import { useEffect, useRef, useState } from 'react'
import { toast } from 'sonner'
import { UserPlus, Users } from '@/components/icons'
import { Button } from '@/components/ui/button'
import { EmptyState } from '@/components/ui/empty-state'
import { PageBody } from '@/components/ui/page-body'
import { ViewHeader } from '@/components/view-header'
import { api, type Api } from '@/lib/api'
import type { Invitation, InvitationResult } from '@/lib/types'
import { errorSentence } from '@/lib/format'
import { dismissOnIdentityChange, reopen, toastFailure, useReopenHost } from '@/components/failure'
import { createInvitation, draftOf, invitee, InvitationsSection, InviteDialog, type InviteDraft } from '@/routes/members/invitations'
import { Roster } from '@/routes/members/roster'
import { registerRoute, type RouteProps } from '@/routes/registry'
import { sameIdentity, useStore } from '@/store'
import { loadEdge } from '@/store/edge'
import { useCapability, useIsAdmin, useIsSuperAdmin } from '@/store/hooks'

interface Inviting {
  draft?: InviteDraft
  error?: string
  pending?: boolean
  created?: InvitationResult
}

function MembersPage({ client }: { client: Api }) {
  const caps = useCapability()
  const isAdmin = useIsAdmin()
  const superAdmin = useIsSuperAdmin()
  const members = useStore((s) => s.members)
  const invitations = useStore((s) => s.invitations)
  const [inviting, setInviting] = useState<Inviting | null>(null)
  const canInvite = isAdmin && caps.hasMethod('member.invitation.create')
  const servesEdge = canInvite && caps.hasMethod('server.edge')
  const people = Object.values(members).filter((m) => !m.pending)
  const alone = canInvite && people.length <= 1 && people.length === Object.keys(members).length && !invitations?.length

  const open = useRef(inviting)
  const mounted = useRef(true)
  useEffect(() => {
    open.current = inviting
  })
  useEffect(() => {
    mounted.current = true
    return () => {
      mounted.current = false
    }
  }, [])
  useReopenHost('members', setInviting)

  // The invite dialog reads it to say what to do before an invitation could be created.
  useEffect(() => {
    if (servesEdge) loadEdge(useStore, client).catch(() => {})
  }, [client, servesEdge])

  const invite = async (draft: InviteDraft, replaces?: Invitation) => {
    const asked: Inviting = { ...open.current, draft: open.current ? open.current.draft : draft, error: undefined, pending: true }
    setInviting(asked)
    const same = sameIdentity()
    // The dialog that asked shows the answer; once it is closed or replaced, a toast does.
    const asking = () => mounted.current && open.current === asked
    try {
      const created = await createInvitation(client, draft)
      if (!same()) return
      if (replaces) {
        client.memberInvitationRevoke(replaces.id).then(
          () => same() && useStore.getState().dropInvitation(replaces.id),
          (cause: unknown) => same() && toastFailure(`The new link works, but revoking the old invitation failed: ${errorSentence(cause)}`, { same }),
        )
      }
      if (asking()) return setInviting({ draft, created })
      const shown = toast.success(`Invited ${invitee(created.invitation)}`, {
        action: { label: 'Show link', onClick: () => void (same() && reopen('members', { draft, created }, 'members')) },
      })
      dismissOnIdentityChange(shown, same)
    } catch (cause) {
      if (!same()) return
      const error = errorSentence(cause)
      if (asking()) setInviting({ ...asked, pending: false, error })
      else toastFailure(error, { reopen: () => void (same() && reopen('members', { draft, error }, 'members')), same })
    }
  }

  const newLink = (invitation: Invitation) => void invite(draftOf(invitation), invitation)

  const inviteButton = (size?: 'sm') => <Button size={size} onClick={() => setInviting({})}><UserPlus aria-hidden />Invite member</Button>

  return (
    <div className="flex h-full min-h-0 min-w-0 flex-col">
      <ViewHeader title="Members" actions={canInvite && !alone && inviteButton('sm')} />
      <div className="min-h-0 flex-1 overflow-y-auto md:[scrollbar-gutter:stable_both-edges]">
        <PageBody className="@container gap-4 md:pt-12">
          <div className="flex min-w-0 flex-col gap-1.5 pb-2">
            <p aria-hidden className="text-page-title text-text max-md:hidden">Members</p>
            <p className="max-w-145 text-ui text-muted">
              {superAdmin ? 'Who can use this server and what they may do.' : 'You see super admins and the members of workspaces you can use.'}
            </p>
          </div>
          <Roster
            client={client}
            alone={alone}
            invited={isAdmin && caps.hasMethod('member.invitation.list') && <InvitationsSection client={client} onNewLink={newLink} />}
          />
          {alone && (
            <EmptyState icon={<Users />} title="Invite your team" action={inviteButton()} className="py-10">
              Teammates sign in with GitHub. Invite them by their GitHub username.
            </EmptyState>
          )}
        </PageBody>
      </div>
      {inviting && (
        <InviteDialog
          draft={inviting.draft}
          error={inviting.error}
          pending={inviting.pending}
          created={inviting.created}
          onClose={() => setInviting(null)}
          onInvite={(draft) => void invite(draft)}
          onNewLink={newLink}
          onAnother={() => setInviting({ draft: inviting.draft && { ...inviting.draft, who: '' } })}
        />
      )}
    </div>
  )
}

export function MembersRoute({ client = api }: RouteProps & { client?: Api }) {
  return <MembersPage client={client} />
}

registerRoute('members', MembersRoute)
