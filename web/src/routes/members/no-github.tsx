import { useState } from 'react'
import { CopyableCommand } from '@/components/copyable-command'
import { Button } from '@/components/ui/button'
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from '@/components/ui/dialog'
import { FormField } from '@/components/ui/form-field'
import { useReturnFocus } from '@/lib/hooks'
import type { Member, MemberIdentities } from '@/lib/types'
import { AtInput, githubLoginOf } from '@/routes/members/invitations'
import { roleLabel } from '@/routes/members/roster'

// GitHub is how members sign in; a tailnet login lets one in only where the
// server signs members in by it (server.info tailnet_identity_auth).
export const cannotSignIn = (signIns: MemberIdentities, tailnetSignIn: boolean) =>
  !(tailnetSignIn && signIns.tailnet_login) && !signIns.identities.some((i) => i.provider === 'github')

export const attachButtonID = (member: Member) => `attach-github-${member.id}`

const step = 'grid size-5 shrink-0 place-items-center rounded-full bg-soft text-ui-xs font-semibold text-muted tabular-nums'

/** The dashboard links only your own member; a super admin links another's with the CLI's --member. */
export function AttachDialog({ member, onClose }: { member: Member; onClose: () => void }) {
  const [who, setWho] = useState('')
  const login = githubLoginOf(who)
  const returnFocus = useReturnFocus()
  const name = member.display_name
  return (
    <Dialog open onOpenChange={(open) => !open && onClose()}>
      <DialogContent {...returnFocus}>
        <DialogHeader>
          <DialogTitle>Attach a GitHub account to {name}</DialogTitle>
          <DialogDescription>
            The command prints a link for {name} to open while signed in to GitHub. When {name} opens it, they{' '}
            {member.pending ? `join as ${roleLabel[member.role]}` : 'can sign in again'}.
          </DialogDescription>
        </DialogHeader>
        <ol className="flex min-w-0 flex-col gap-4">
          <li className="flex min-w-0 gap-3">
            <span aria-hidden className={step}>1</span>
            <FormField className="min-w-0 flex-1" label="Their GitHub username" error={who.trim() && !login ? 'Enter a GitHub username, such as octocat, or paste their profile link.' : undefined}>
              <AtInput value={who} onChange={setWho} />
            </FormField>
          </li>
          <li className="flex min-w-0 gap-3">
            <span aria-hidden className={step}>2</span>
            <div className="flex min-w-0 flex-1 flex-col gap-1.5">
              <p className="text-ui font-medium text-text">Run it in a terminal where cloudfield is linked to this server</p>
              {login
                ? <CopyableCommand command={`cloudfield member link --github ${login} --member ${member.id}`} />
                : <p className="text-ui-sm text-muted">The command shows once the username is valid.</p>}
            </div>
          </li>
        </ol>
        <DialogFooter>
          <Button onClick={onClose}>Done</Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  )
}
