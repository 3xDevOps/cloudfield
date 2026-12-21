import { useState } from 'react'
import { Confirm } from '@/components/confirm'
import { TriangleAlert } from '@/components/icons'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import { api } from '@/lib/api'
import type { AssistantSettings } from '@/lib/assistant-types'
import { carryAnswersFeature } from '@/lib/assistant-setup'
import { errorSentence } from '@/lib/format'
import { cn } from '@/lib/utils'
import { autoApproveWarning } from '@/routes/settings/assistant'
import { useStore } from '@/store'

/** Merges settings read for the member signed in as `identity`, unless another member signed in since. */
export function showSettings(identity: string | null, s: AssistantSettings) {
  const store = useStore.getState()
  if (store.identityKey === identity && store.assistantStatus) store.setAssistantStatus({ ...store.assistantStatus, ...s })
}

/** Asks once, after sign-in, whether the assistant asks before acting; either answer is stored as the member's choice. */
export function ApprovalChoice({ className }: { className?: string }) {
  // A failed status carries zero settings, not the stored choice.
  // With carried answers on, the setup questions take this card's place.
  const unasked = useStore((s) => s.assistantStatus?.approval_chosen === false && s.assistantStatus.state !== 'failed' &&
    !s.info?.features?.includes(carryAnswersFeature))
  const [sending, setSending] = useState<'ask' | 'act' | null>(null)
  const [error, setError] = useState<string | null>(null)
  if (!unasked) return null
  const choose = (choice: 'ask' | 'act') => {
    const identity = useStore.getState().identityKey
    setSending(choice)
    setError(null)
    api.assistantSettings({ auto_approve: choice === 'act' }).then((s) => showSettings(identity, s), (err: unknown) => {
      if (useStore.getState().identityKey === identity) setError(errorSentence(err))
    }).finally(() => setSending(null))
  }
  const option = 'flex min-w-0 flex-col items-start gap-1.5 rounded-control p-3 ring-1 ring-seam ring-inset'
  return (
    <section
      role="group"
      aria-label="How should your assistant act?"
      className={cn('mx-3 mt-3 flex shrink-0 flex-col gap-3 overflow-y-auto rounded-card bg-canvas p-3.5 shadow-card forced-colors:outline-1 forced-colors:outline-solid', className)}
    >
      <p className="text-ui font-medium text-text">How should your assistant act?</p>
      <div className={option}>
        <div className="flex flex-wrap items-center gap-2">
          <Button size="sm" variant="primary" disabled={sending !== null} onClick={() => choose('ask')}>
            {sending === 'ask' ? 'Saving…' : 'Ask before acting'}
          </Button>
          <Badge>Recommended</Badge>
        </div>
        <p className="text-ui-sm text-muted">It shows a card before it launches, messages or stops a session, or saves your environment.</p>
      </div>
      <div className={option}>
        <Button size="sm" variant="secondary" disabled={sending !== null} onClick={() => choose('act')}>
          {sending === 'act' ? 'Turning on…' : 'Act without asking'}
        </Button>
        <p className="flex gap-1.5 text-ui-sm text-muted">
          <span className="flex h-lh shrink-0 items-center"><TriangleAlert aria-hidden className="size-3.5 shrink-0 text-state-warning" /></span>
          <span className="min-w-0">{autoApproveWarning} Messaging or stopping another member’s session still asks.</span>
        </p>
      </div>
      <p className="text-ui-sm text-muted">Until you choose, it asks before acting. Change this in {'Settings > Assistant'}.</p>
      {error && <p role="alert" className="text-ui-sm text-state-failed">{error}</p>}
    </section>
  )
}

/** Today's confirm for turning auto-approval on, opened by a card's Approve everything from now on after it approved the card. */
export function AutoApproveConfirm() {
  const open = useStore((s) => s.assistantConfirmAutoApprove)
  const close = useStore((s) => s.setAssistantConfirmAutoApprove)
  if (!open) return null
  return (
    <Confirm
      title="Let the assistant act without asking?"
      description={`This card is approved. ${autoApproveWarning} Messaging or stopping another member’s session still asks.`}
      action="Turn on"
      pending="Turning on…"
      onConfirm={() => {
        const identity = useStore.getState().identityKey
        return api.assistantSettings({ auto_approve: true }).then((s) => showSettings(identity, s))
      }}
      onClose={() => close(false)}
    />
  )
}
