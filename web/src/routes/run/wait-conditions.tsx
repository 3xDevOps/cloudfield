import { useState, type ReactNode } from 'react'
import { toast } from 'sonner'
import { ChevronDown } from '@/components/icons'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import { Code } from '@/components/ui/code'
import { Collapsible, CollapsibleContent } from '@/components/ui/collapsible'
import { RelativeTime } from '@/components/ui/relative-time'
import { StatusMark, type Tone } from '@/components/ui/status-dot'
import { Tooltip } from '@/components/ui/tooltip'
import { api, type Api } from '@/lib/api'
import { useClock } from '@/lib/clock'
import { clockTime, message } from '@/lib/format'
import { commitOf, hiddenTarget, isCheckBack, terminalOf } from '@/lib/held-wait'
import { memberName } from '@/lib/member-name'
import { allowed } from '@/lib/permissions'
import { runLabel } from '@/lib/status'
import type { WaitCondition, WaitState } from '@/lib/types'
import { chevronTurn, cn } from '@/lib/utils'
import { useStore } from '@/store'
import { useFreshWaits } from '@/store/fresh-waits'
import { useCapability, useSelf } from '@/store/hooks'
import type { RunRecord } from '@/store/runs'

const stateLabel: Record<WaitState, string> = {
  pending: 'Pending',
  resolved: 'Resolved',
  cancelled: 'Cancelled',
  superseded: 'Replaced',
  expired: 'Expired',
  error: 'Unreadable',
}

const goodOutcomes = new Set(['merged', 'passed', 'completed', 'reported-success', 'reached'])
// The other session's own report, which says nothing went wrong.
const plainOutcomes = new Set(['reported-answered', 'reported-waiting'])

const verb: Record<WaitCondition['kind'], string> = {
  pr_merged: 'merges',
  pr_checks: 'checks finish',
  commit_checks: 'checks finish',
  run_finished: 'finishes',
  run_reported: 'reports',
  terminal_exited: 'exits',
  time: '',
}

function toneOf(w: WaitCondition): Tone {
  switch (w.state) {
    case 'pending':
      return 'waiting'
    case 'resolved':
      if (w.outcome === 'exited') return w.observed.exit_code === undefined ? 'closed' : w.observed.exit_code === 0 ? 'done' : 'failed'
      if (w.outcome && plainOutcomes.has(w.outcome)) return 'closed'
      return w.outcome && goodOutcomes.has(w.outcome) ? 'done' : 'failed'
    case 'error':
      return 'failed'
    default:
      return 'closed'
  }
}

function Target({ wait, repoName, name }: { wait: WaitCondition; repoName?: string; name: string }) {
  const navigate = useStore((s) => s.navigate)
  if (repoName && wait.number) {
    const ref = `${wait.repo}#${wait.number}`
    return (
      <Tooltip content={ref}>
        <a href={`https://github.com/${wait.repo}/pull/${wait.number}`} target="_blank" rel="noreferrer" aria-label={ref} className="flex min-w-0 text-accent underline-offset-2 hover:underline">
          <span className="truncate">{repoName}</span>
          <span className="whitespace-nowrap">#{wait.number}</span>
        </a>
      </Tooltip>
    )
  }
  if (wait.kind === 'time') return <time dateTime={wait.expires_at} title={new Date(wait.expires_at).toLocaleString()} className="min-w-0 break-words">{name}</time>
  if (hiddenTarget(wait)) return <span className="min-w-0 break-words">{name}</span>
  return (
    <span className="line-clamp-2 min-w-0 break-words">
      {wait.kind === 'terminal_exited' && 'Terminal '}
      {wait.run_id
        ? <Button variant="link" className="inline text-left whitespace-normal" onClick={() => navigate('run', { runId: wait.run_id! })}>{name}</Button>
        : <Code>{name}</Code>}
    </span>
  )
}

function Fact({ term, children, tone }: { term: string; children: ReactNode; tone?: 'failed' }) {
  return (
    <div className="contents">
      <dt className="text-muted">{term}</dt>
      <dd className={cn('min-w-0 break-words', tone === 'failed' && 'text-state-failed')}>{children}</dd>
    </div>
  )
}

function ClockTime({ at }: { at: string }) {
  return <time dateTime={at} title={new Date(at).toLocaleString()} className="tabular-nums">{clockTime(at, useClock())}</time>
}

function WaitRow({ wait, runID, mayCancel, client }: { wait: WaitCondition; runID: string; mayCancel: boolean; client: Api }) {
  const now = useClock()
  const self = useSelf()
  const cancelledBy = useStore((s) => (wait.ended_by_member_id ? memberName(s, wait.ended_by_member_id) : undefined))
  const asleepSince = useStore((s) => s.runs[runID]?.asleep_since)
  const wakeError = useStore((s) => s.runs[runID]?.wake_error)
  const wakeErrorSince = useStore((s) => s.runs[runID]?.wake_error_since)
  const runName = useStore((s) => {
    const target = wait.run_id ? s.runs[wait.run_id] : undefined
    return target && runLabel(target)
  })
  const [cancelling, setCancelling] = useState(false)
  const tone = toneOf(wait)
  const pending = wait.state === 'pending'
  const repoName = wait.repo?.slice(wait.repo.indexOf('/') + 1)
  const timed = wait.kind === 'time'
  const checkBack = isCheckBack(wait)
  const hidden = hiddenTarget(wait)
  const name = hidden ? hidden.charAt(0).toUpperCase() + hidden.slice(1) : repoName && wait.number ? `${repoName}#${wait.number}`
    : wait.kind === 'commit_checks' ? commitOf(wait, repoName)
      : wait.kind === 'terminal_exited' ? terminalOf(wait)
        : timed ? clockTime(wait.expires_at, now)
          : runName ?? wait.run_id ?? wait.spec
  const badge = wait.state === 'resolved' && wait.outcome
    ? wait.outcome.charAt(0).toUpperCase() + wait.outcome.slice(1).replaceAll('-', ' ')
    : stateLabel[wait.state]
  const verified = wait.source_checked_at
  const failures = wait.consecutive_failures
  const checks = wait.observed.checks
  const attempts = `${wait.delivery_attempts} ${wait.delivery_attempts === 1 ? 'attempt' : 'attempts'}`
  const woke = wait.state === 'resolved' || wait.state === 'expired' || wait.state === 'error'
  // A delivery with no attempt was returned in a report, not written to the
  // inbox.
  const untold = Boolean(wait.delivered_at && wait.delivery_attempts > 0 && asleepSince && Date.parse(wait.delivered_at) >= Date.parse(asleepSince))
  const delivery = wait.delivered_at
    ? untold
      ? <>Written to the inbox <RelativeTime at={wait.delivered_at} />; the session has not started yet{wakeError && <>: <span className="block text-state-failed">{wakeError}</span>{wakeErrorSince && <span className="block text-muted">failing since <RelativeTime at={wakeErrorSince} /></span>}</>}</>
      : <>Delivered to the agent <RelativeTime at={wait.delivered_at} /></>
    : woke && (wait.last_delivery_error
      ? `Not delivered after ${attempts}: ${wait.last_delivery_error}`
      : wait.delivery_attempts > 0 ? `Delivering, ${attempts} so far` : 'Waiting to be delivered')
  const folds = !pending && tone !== 'failed' && Boolean(wait.delivered_at) && !untold && failures === 0 && !wait.last_error
  const [toggled, setToggled] = useState<boolean>()
  const open = toggled ?? !folds
  // A session wait's summary adds who closed it as merged; otherwise it repeats the badge.
  const summaryRepeats = timed || (pending && wait.kind === 'terminal_exited' && wait.summary.endsWith(' is running')) || wait.state === 'resolved' && (wait.kind === 'run_finished' ? !wait.summary.includes(' by ') : tone === 'done')
  const cancel = () => {
    const identity = useStore.getState().identityKey
    setCancelling(true)
    client.runWaitCancel(runID, wait.id)
      .then(({ wait: ended }) => {
        toast.success('Wait cancelled')
        const s = useStore.getState()
        const waits = s.runs[runID]?.wait_conditions
        // A run.wait.changed reread may have landed first; only a still-pending copy is older than the cancel.
        if (s.identityKey !== identity || !waits?.some((w) => w.id === ended.id && w.state === 'pending')) return
        s.patchRun(runID, { wait_conditions: waits.map((w) => (w.id === ended.id ? ended : w)) })
      }, (err: unknown) => toast.error(`Cancel failed: ${message(err)}`))
      .finally(() => setCancelling(false))
  }
  return (
    <Collapsible asChild open={open}>
      <li className="flex min-w-0 flex-col py-2 first:pt-0 last:pb-0" aria-label={wait.spec}>
        <div className="flex min-w-0 items-start gap-2">
          <StatusMark tone={tone} label={stateLabel[wait.state]} className="mt-0.75" />
          <p className="flex min-w-0 flex-1 items-baseline gap-1 text-ui font-medium">
            <Target wait={wait} repoName={repoName} name={name} />
            {pending && !hidden && verb[wait.kind] && <span className="shrink-0">{verb[wait.kind]}</span>}
          </p>
          <Badge tone={tone} className="shrink-0">{badge}</Badge>
          {!pending && (
            <Button variant="ghost" size="icon-sm" label={`Details for ${name}`} aria-expanded={open} className="-my-0.5 coarse:-my-3" onClick={() => setToggled(!open)}>
              <ChevronDown className={cn(chevronTurn, open && 'rotate-180')} />
            </Button>
          )}
        </div>
        <CollapsibleContent className="flex flex-col gap-1.5 pt-1.5">
          {checkBack && <p className="text-ui-sm">Set by Cloudfield, so the agent looks at its subsessions again.</p>}
          {wait.summary && wait.summary !== wait.last_error && !summaryRepeats && <p className="text-ui-sm break-words">{wait.summary}</p>}
          {wait.detail && wait.detail !== wait.last_error && <p className="text-ui-sm text-muted break-words">{wait.detail}</p>}
          <dl className="grid grid-cols-[6.5rem_minmax(0,1fr)] gap-x-2 gap-y-0.5 text-ui-sm">
            {wait.observed.command && <Fact term="Command"><Code>{wait.observed.command}</Code>{wait.observed.started_at && <>, {pending ? 'running since' : 'started'} <ClockTime at={wait.observed.started_at} /></>}</Fact>}
            {wait.observed.exit_code !== undefined && <Fact term="Exit status">{wait.observed.exit_code}</Fact>}
            {wait.observed.pr_state && wait.observed.pr_state !== 'open' && wait.observed.pr_state !== wait.outcome && <Fact term="Pull request">{wait.observed.pr_state}</Fact>}
            {wait.observed.run_status && wait.observed.run_status !== wait.outcome && <Fact term="Session status">{wait.observed.run_status}</Fact>}
            {wait.observed.head_sha && <Fact term="Head commit"><Code title={wait.observed.head_sha}>{wait.observed.head_sha.slice(0, 8)}</Code></Fact>}
            {checks && (
              <Fact term={checks.required_only ? 'Required checks' : 'Checks'}>
                {checks.passed + checks.failed + checks.pending + checks.cancelled === 0
                  ? 'None reported yet'
                  : [`${checks.passed} passed`, checks.failed && `${checks.failed} failed`, checks.pending && `${checks.pending} running`, checks.cancelled && `${checks.cancelled} cancelled`].filter(Boolean).join(', ')}
              </Fact>
            )}
            {pending && <Fact term="Since"><ClockTime at={wait.created_at} /></Fact>}
            {pending && !timed && <Fact term="Last checked">{wait.last_checked_at ? <RelativeTime at={wait.last_checked_at} /> : 'Not yet'}</Fact>}
            {pending && !timed && <Fact term="Last verified">{verified ? <RelativeTime at={verified} /> : 'Not yet'}</Fact>}
            {pending && !timed && wait.next_check_at && Date.parse(wait.next_check_at) > now && (
              <Fact term="Next check"><RelativeTime at={wait.next_check_at} /></Fact>
            )}
            {failures > 0 && (
              <Fact term="Failures" tone="failed">
                {failures} in a row{wait.last_error && `: ${wait.last_error}`}
                {wait.last_error_at && <span className="text-muted"> / <RelativeTime at={wait.last_error_at} /></span>}
              </Fact>
            )}
            {failures === 0 && wait.last_error && <Fact term="Last error" tone="failed">{wait.last_error}</Fact>}
            {wait.resolved_at && <Fact term="Resolved"><RelativeTime at={wait.resolved_at} /></Fact>}
            {delivery && <Fact term="Delivery" tone={wait.last_delivery_error && !wait.delivered_at ? 'failed' : undefined}>{delivery}</Fact>}
            {wait.ended_by_member_id
              ? <Fact term="Ended">Cancelled by {wait.ended_by_member_id === self.id ? 'you' : cancelledBy}</Fact>
              : wait.ended_cause && <Fact term="Ended">{wait.ended_cause}</Fact>}
            {pending && <Fact term="Deadline"><ClockTime at={wait.expires_at} /></Fact>}
          </dl>
          {mayCancel && pending && (
            <Button size="sm" variant="ghost" className="self-start" disabled={cancelling} onClick={cancel}>{cancelling ? 'Cancelling…' : 'Cancel'}</Button>
          )}
        </CollapsibleContent>
      </li>
    </Collapsible>
  )
}

export function WaitConditions({ run, inset, client = api }: { run: RunRecord; inset: boolean; client?: Api }) {
  const cap = useCapability()
  const self = useSelf(run.workspace_id)
  const steerOthers = useStore((s) => s.workspaces[run.workspace_id]?.steer_others)
  const waits = run.wait_conditions
  useFreshWaits(run.id, client)
  if (!waits?.length) return null
  const mayCancel = cap.hasMethod('run.wait.cancel') && allowed('steer', self, { owner: run.member_id, protected: run.protected, steerOthers })
  const pending = waits.filter((w) => w.state === 'pending').length
  const ordered = [...waits].sort((a, b) =>
    Number(b.state === 'pending') - Number(a.state === 'pending') || (a.state === 'pending' ? Date.parse(a.expires_at) - Date.parse(b.expires_at) : 0) || b.revision - a.revision || b.created_at.localeCompare(a.created_at))
  return (
    <section id="details-waiting" aria-label="Waiting until" className={cn('flex flex-col gap-2 border-b border-seam py-3 last:border-b-0', inset && 'px-4')}>
      <h2 className="flex items-center gap-1.5 text-ui-sm font-medium text-muted">
        Waiting until
        {pending > 0 && <span className="text-text tabular-nums">{pending}</span>}
      </h2>
      <p className="text-ui-sm text-muted">
        {pending > 0 ? 'The server checks these and wakes the agent when one resolves.' : 'Nothing is pending. The agent last waited on:'}
      </p>
      <ul className="flex flex-col divide-y divide-seam">
        {ordered.map((wait) => <WaitRow key={wait.id} wait={wait} runID={run.id} mayCancel={mayCancel} client={client} />)}
      </ul>
    </section>
  )
}
