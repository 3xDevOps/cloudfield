import { CircleX, Wrench } from '@/components/icons'
import { Code } from '@/components/ui/code'
import { IconTile } from '@/components/ui/icon-tile'
import { RelativeTime } from '@/components/ui/relative-time'
import { RequestCard, RequestTimeBar } from '@/components/ui/request-card'
import { RequestAction, RequestActions, RequestFooter } from '@/components/ui/request-choice'
import { environmentInstall } from '@/lib/assistant-install'
import type { AssistantConfirmation } from '@/lib/assistant-types'
import { useSecondsUntil } from '@/lib/hooks'
import { useStore } from '@/store'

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

export function EnvironmentConfirmationCard({ confirmation, busy, error, onDecide }: {
  confirmation: AssistantConfirmation
  busy: boolean
  error?: string
  onDecide: (approve: boolean) => void
}) {
  const { created_at, expires_at } = confirmation
  const member = useStore((s) => s.info?.member.id)
  const operation = environmentInstall(confirmation)
  const install = operation?.member === member ? operation : undefined
  const pending = install?.state === 'pending' && !busy
  const remaining = useSecondsUntil(pending ? expires_at : undefined)
  if (!install) return <p role="status" className="text-ui-sm">Waiting for the server…</p>
  const { label, draftName, revision, packageName, version, state } = install
  const deadline = Date.parse(expires_at)
  const total = deadline - Date.parse(created_at)
  const open = pending && remaining > 0 && total > 0
  const outcome = state && state !== 'pending' ? outcomes[state] : undefined
  const decide = (approve: boolean) => {
    if (!open || Date.now() >= deadline) return
    onDecide(approve)
  }
  return (
    <RequestCard
      aria-label={label}
      avatar={<IconTile aria-hidden><Wrench className="size-4" /></IconTile>}
      title={<>Install <Code dir="ltr">{packageName}</Code> version <Code dir="ltr">{version}</Code></>}
      source={<span className="min-w-0 text-muted [overflow-wrap:anywhere]">Environment draft <bdi className="font-medium whitespace-pre-wrap text-text">{draftName}</bdi>, revision {revision}</span>}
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
                ? <>{failureReasons.get(confirmation.environment_result?.failure ?? '') ?? outcomes.failed.text} This change wasn’t published. Review the draft in Environment.</>
                : outcome?.text ?? (pending ? 'Approval window closed. Waiting for the server…' : 'Waiting for the server…')}
            </p>
          )}
          {pending && error && <p role="alert" className="text-ui-sm break-words text-state-failed">{error}</p>}
        </RequestFooter>
      }
    />
  )
}
