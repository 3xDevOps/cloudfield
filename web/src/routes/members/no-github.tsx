import { useState } from 'react'
import { CopyableCommand } from '@/components/copyable-command'
import { GitHub } from '@/components/icons'
import { Avatar } from '@/components/ui/avatar'
import { Button } from '@/components/ui/button'
import { Callout } from '@/components/ui/callout'
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from '@/components/ui/dialog'
import { FormField } from '@/components/ui/form-field'
import type { Api } from '@/lib/api'
import { useReturnFocus } from '@/lib/hooks'
import type { Member, MemberIdentities } from '@/lib/types'
import { AtInput, githubLoginOf } from '@/routes/members/invitations'
import { roleLabel } from '@/routes/members/roster'
import { LinkDialog } from '@/routes/members/sign-ins'
import { useStore } from '@/store'

// GitHub is how members sign in; a tailnet login lets one in only where the
// server signs members in by it (server.info tailnet_identity_auth).
export const cannotSignIn = (signIns: MemberIdentities, tailnetSignIn: boolean) =>
  !(tailnetSignIn && signIns.tailnet_login) && !signIns.identities.some((i) => i.provider === 'github')

export const attachButtonID = (member: Member) => `attach-github-${member.id}`

export function NoGitHubNotice({ client, members, signIns }: { client: Api; members: Member[]; signIns: Record<string, MemberIdentities> }) {
  const self = useStore((s) => s.info?.member)
  const [attaching, setAttaching] = useState<Member | null>(null)
  const tailnetSignIn = useStore((s) => !!s.info?.tailnet_identity_auth)
  const stranded = members.filter((m) => cannotSignIn(signIns[m.id], tailnetSignIn))
  if (stranded.length === 0) return null
  return (
    <Callout
      tone="needs-you"
      role="region"
      aria-label="Members without a GitHub account"
      title={stranded.length === 1 ? `${stranded[0].display_name} can't sign in` : `${stranded.length} members can't sign in`}
    >
      <p className="text-muted">Members sign in with GitHub, and {stranded.length === 1 ? 'this member has' : 'these members have'} no GitHub account yet.</p>
      <ul className="mt-2 flex min-w-0 flex-col gap-1.5">
        {stranded.map((member) => (
          <li key={member.id} className="flex min-w-0 flex-wrap items-center gap-x-2 gap-y-1">
            <Avatar name={member.display_name} color={member.color} size="header" />
            <span className="min-w-0 flex-[1_1_4rem] truncate">{member.display_name}{member.id === self?.id && <span className="text-muted"> (you)</span>}</span>
            <Button id={attachButtonID(member)} variant="secondary" aria-label={`Attach a GitHub account to ${member.display_name}`} onClick={() => setAttaching(member)}>
              <GitHub aria-hidden />
              Attach GitHub account
            </Button>
          </li>
        ))}
      </ul>
      {attaching && (attaching.id === self?.id
        ? <LinkDialog client={client} self={attaching} onClose={() => setAttaching(null)} />
        : <AttachDialog member={attaching} onClose={() => setAttaching(null)} />)}
    </Callout>
  )
}

/** The dashboard links only your own member; a super admin links another's with the CLI's --member. */
export function AttachDialog({ member, onClose }: { member: Member; onClose: () => void }) {
  const [who, setWho] = useState('')
  const login = githubLoginOf(who)
  const returnFocus = useReturnFocus()
  return (
    <Dialog open onOpenChange={(open) => !open && onClose()}>
      <DialogContent className="sm:max-w-md" {...returnFocus}>
        <DialogHeader>
          <DialogTitle>Attach a GitHub account to {member.display_name}</DialogTitle>
          <DialogDescription>
            Enter {member.display_name}&apos;s GitHub username, then run this in a terminal where cloudfield is linked to this server. It prints a
            link for {member.display_name} to open while signed in to GitHub. When {member.display_name} opens it, they{' '}
            {member.pending ? `join as ${roleLabel[member.role]}` : 'can sign in again'}.
          </DialogDescription>
        </DialogHeader>
        <FormField label="Their GitHub username" error={who.trim() && !login ? 'Enter a GitHub username, such as octocat, or paste their profile link.' : undefined}>
          <AtInput value={who} onChange={setWho} />
        </FormField>
        {login && <CopyableCommand command={`cloudfield member link --github ${login} --member ${member.id}`} />}
        <DialogFooter>
          <Button variant="secondary" onClick={onClose}>Done</Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  )
}
