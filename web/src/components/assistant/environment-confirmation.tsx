import { useState } from 'react'
import { CircleX, Wrench } from '@/components/icons'
import { Code } from '@/components/ui/code'
import { IconTile } from '@/components/ui/icon-tile'
import { RelativeTime } from '@/components/ui/relative-time'
import { RequestCard, RequestTimeBar } from '@/components/ui/request-card'
import { RequestAction, RequestActions, RequestFooter } from '@/components/ui/request-choice'
import type { AssistantConfirmation } from '@/lib/assistant-types'
import { useSecondsUntil } from '@/lib/hooks'

const outcomes = {
  running: { tone: 'working', text: 'Approved. Installing in the draft…' },
  published: { tone: 'done', text: 'Published for future sessions. Existing sessions stay unchanged.' },
  failed: { tone: 'failed', text: 'Draft update failed.' },
  declined: { tone: 'closed', text: 'Declined. Nothing ran.' },
  expired: { tone: 'closed', text: 'Expired. Nothing ran.' },
  withdrawn: { tone: 'closed', text: 'Withdrawn. Nothing ran.' },
} as const

const failureReasons = new Map([
  ['stale', 'The draft changed.'],
  ['missing', 'Cloudfield couldn’t find the draft.'],
  ['busy', 'The draft is busy.'],
  ['inactive', 'The draft edit is no longer active.'],
  ['interrupted', 'The draft edit was interrupted.'],
  ['oversize', 'The draft exceeds the size limit.'],
  ['invalid', 'The draft failed validation.'],
])

/** The server's install details and outcome. Assistant prose is never part of the decision. */
type DraftInstall = Pick<AssistantConfirmation, 'id' | 'created_at' | 'expires_at'> & {
  draftName: string
  revision: number
  packageName: string
  version: string
  state: 'pending' | keyof typeof outcomes
  failure?: string
}

export function EnvironmentConfirmationCard({ confirmation, onDecide }: {
  confirmation: DraftInstall
  onDecide: (id: string, approve: boolean) => void
}) {
  const { id, created_at, expires_at, draftName, revision, packageName, version, state } = confirmation
  const [submitted, setSubmitted] = useState<string>()
  const pending = state === 'pending' && submitted !== id
  const remaining = useSecondsUntil(pending ? expires_at : undefined)
  const deadline = Date.parse(expires_at)
  const total = deadline - Date.parse(created_at)
  const open = pending && remaining > 0 && total > 0
  const outcome = state === 'pending' ? undefined : outcomes[state]
  const decide = (approve: boolean) => {
    if (!open || Date.now() >= deadline) return
    setSubmitted(id)
    onDecide(id, approve)
  }
  return (
    <RequestCard
      aria-label={`Install ${packageName} version ${version} in your Environment draft ${draftName}, revision ${revision}`}
      avatar={<IconTile aria-hidden><Wrench className="size-4" /></IconTile>}
      title={<>Install <Code dir="ltr">{packageName}</Code> version <Code dir="ltr">{version}</Code></>}
      source={<span className="min-w-0 text-muted [overflow-wrap:anywhere]">Environment draft <bdi className="font-medium text-text">{draftName}</bdi>, revision {revision}</span>}
      tone={open ? 'needs-you' : outcome?.tone ?? 'waiting'}
      badge={state === 'failed' ? <CircleX aria-hidden className="size-4 text-state-failed" /> : undefined}
      description={open && <span className="text-text">If validation passes, Cloudfield automatically publishes the draft for future sessions. Existing sessions stay unchanged.</span>}
      timeBar={open && <RequestTimeBar left={remaining * 1000} total={total} />}
      footer={
        <RequestFooter className="static">
          {open ? (
            <RequestActions extras={<span className="basis-full text-ui-sm text-muted @min-[24rem]:basis-auto">Expires <RelativeTime at={expires_at} /></span>}>
              <RequestAction type="button" label="Decline" onClick={() => decide(false)} />
              <RequestAction type="button" label="Approve once" variant="primary" onClick={() => decide(true)} />
            </RequestActions>
          ) : (
            <p role="status" className="text-ui-sm">
              {state === 'failed'
                ? <>{failureReasons.get(confirmation.failure ?? '') ?? outcomes.failed.text} This change wasn’t published. Review the draft in Environment.</>
                : outcome?.text ?? (pending ? 'Approval window closed. Waiting for the server…' : 'Waiting for the server…')}
            </p>
          )}
        </RequestFooter>
      }
    />
  )
}
