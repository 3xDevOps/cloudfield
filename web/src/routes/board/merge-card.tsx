import { Users } from '@/components/icons'
import { Avatar } from '@/components/ui/avatar'
import { Button } from '@/components/ui/button'
import { Card } from '@/components/ui/card'
import { reopen } from '@/components/failure'
import { memberName } from '@/lib/member-name'
import type { MergeProposal } from '@/lib/types'
import { useStore } from '@/store'

export function MergeProposalCard({ proposal, action }: { proposal: MergeProposal; action?: React.ReactNode }) {
  const proposer = useStore((s) => proposal.plan?.proposer.display_name ?? memberName(s, proposal.proposer_id))
  const member = useStore((s) => s.members[proposal.proposer_id])
  return (
    <Card data-merge-proposal-id={proposal.id}>
      <div className="flex items-start gap-2">
        <span className="flex h-5 shrink-0 items-center"><Users aria-hidden className="size-3.25 text-state-needs-you" /></span>
        <h3 className="line-clamp-2 min-w-0 text-ui font-medium break-words text-text"><bdi>{proposer}</bdi> proposes merging their sign-ins into your member</h3>
      </div>
      <p className="line-clamp-2 pl-5.25 text-ui-sm break-words text-text">
        {proposal.refusal ?? 'Review the settings they chose to keep, then accept or cancel.'}
      </p>
      <div className="mt-0.5 flex min-h-6.5 min-w-0 flex-wrap items-center justify-end gap-2 pl-5.25">
        {action}
        <Avatar name={proposer} member={member} size="header" />
        <Button size="card" onClick={() => reopen('sign-ins', null)}>Review</Button>
      </div>
    </Card>
  )
}
