import { useState } from 'react'
import { AnswerRows, RequestAction, StaleReason } from '@/components/ui/request-choice'
import { useStale } from '@/store/hooks'
import { stillWaiting, usePastDeadline } from '@/store/optimistic'

export interface DecisionAnswers {
  /** Each answer's label, at rest and while it is sent. */
  approve: [string, string]
  deny: [string, string]
  /** An approval is `primary`, unless this connection cannot give it, which takes `secondary`. */
  approveVariant?: 'primary' | 'secondary'
  /** The id of the line saying why this connection cannot approve: the approval is shown disabled, described by it. */
  approveBlockedBy?: string
}

const approveOrDeny: DecisionAnswers = { approve: ['Approve', 'Approving…'], deny: ['Deny', 'Denying…'] }

/** With `rows`, the answers are numbered rows, approval first, named by `rows.label`; `rows.keys` lets digits pick them. */
export function DecisionButtons({ decide, answers = approveOrDeny, rows }: {
  decide: (approve: boolean) => Promise<unknown>
  answers?: DecisionAnswers
  rows?: { label: string; keys: boolean }
}) {
  const [pending, setPending] = useState<{ approve: boolean } | null>(null)
  // A painted snapshot may be minutes old: the request could be answered already.
  const stale = useStale()
  const late = usePastDeadline(pending !== null)
  const press = (approve: boolean) => {
    const mine = { approve }
    setPending(mine)
    void decide(approve).finally(() => setPending((current) => (current === mine ? null : current)))
  }
  const label = (approve: boolean) => {
    const [rest, sending] = approve ? answers.approve : answers.deny
    return stale || pending?.approve !== approve ? rest : late ? stillWaiting : sending
  }
  if (rows) {
    return (
      <AnswerRows
        label={rows.label}
        keys={rows.keys}
        answers={[
          { key: 'approve', label: label(true), disabled: pending !== null || answers.approveBlockedBy !== undefined, describedBy: answers.approveBlockedBy, onPick: () => press(true) },
          { key: 'deny', label: label(false), disabled: pending !== null, onPick: () => press(false) },
        ]}
      />
    )
  }
  return (
    <>
      <StaleReason />
      <RequestAction label={label(false)} disabled={pending !== null} onClick={() => press(false)} />
      <RequestAction label={label(true)} variant={answers.approveVariant ?? 'primary'} disabled={pending !== null || answers.approveBlockedBy !== undefined}
        aria-describedby={answers.approveBlockedBy} onClick={() => press(true)} />
    </>
  )
}
