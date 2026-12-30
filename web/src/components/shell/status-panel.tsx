import { useEffect } from 'react'
import { AtSign, CircleCheck, Users } from '@/components/icons'
import { AllowForNowRow } from '@/components/shell/allow-for-now'
import { statusCounts, waitingRows, workingTree } from '@/components/shell/status-counts'
import { decisionGroupOf, decisionGroups } from '@/components/focus/decisions'
import { Button } from '@/components/ui/button'
import { Callout } from '@/components/ui/callout'
import { EmptyState } from '@/components/ui/empty-state'
import { Kbd } from '@/components/ui/kbd'
import { ListRow } from '@/components/ui/list-row'
import { RelativeTime } from '@/components/ui/relative-time'
import { SectionLabel } from '@/components/ui/section-label'
import { Skeleton } from '@/components/ui/skeleton'
import { StatusMark } from '@/components/ui/status-dot'
import { useDelayed } from '@/lib/hooks'
import { shortcutLabel } from '@/lib/keybindings'
import { markOf, runLabel, stateDetail, stateTone } from '@/lib/status'
import { MergeProposalCard } from '@/routes/board/merge-card'
import { AnswerRefusals, useAnswerRefusals } from '@/routes/needs-you/ask-card'
import { asking, refreshAttention, useAccountNeeds, useAttention, useAttentionSupported, useMentions, useWaitingCards } from '@/routes/needs-you/attention'
import { HeadedList } from '@/routes/needs-you/headed-list'
import { MentionCard } from '@/routes/needs-you/mention-card'
import { keyOf, WaitingCard } from '@/routes/needs-you/waiting-card'
import { useStore } from '@/store'
import { useSidebarGroups } from '@/store/hooks'
import { byChange, type RunRow } from '@/store/selectors'

function Section({ title, count, children }: { title: string; count: number; children: React.ReactNode }) {
  return (
    <div className="flex flex-col gap-1.5">
      <SectionLabel as="h3" className="flex h-6 items-center gap-1.5 px-1">
        {title}
        <span className="text-muted tabular-nums">{count}</span>
      </SectionLabel>
      {children}
    </div>
  )
}

function open(runId: string) {
  useStore.getState().navigate('run', { runId })
}

/** A Working row: its state, its title, the to-dos it reports done and how long it has been at it. */
function WorkingRow({ row }: { row: RunRow }) {
  const todos = useStore((s) => {
    const plan = s.acpSessions[row.run.id]?.state?.plan
    return plan?.length ? `${plan.filter((entry) => entry.status === 'completed').length}/${plan.length}` : undefined
  })
  return (
    <li>
      <ListRow
        leading={<StatusMark tone={stateTone[row.state]} mark={markOf(row)} />}
        trailing={(
          <span className="flex items-center gap-2">
            {todos && <span aria-label={`To-dos ${todos.replace('/', ' of ')} done`}>{todos}</span>}
            <RelativeTime compact at={row.since} />
          </span>
        )}
        onClick={() => open(row.run.id)}
      >
        {runLabel(row.run)}
      </ListRow>
    </li>
  )
}

/** A session that finished, or failed, and that nobody has opened yet. */
function SinceRow({ row }: { row: RunRow }) {
  const detail = stateDetail(row)
  return (
    <li>
      <ListRow
        leading={<StatusMark tone={stateTone[row.state]} mark={markOf(row)} />}
        trailing={<RelativeTime compact at={row.run.stateChangedAt} />}
        action={<Button size="card" variant="secondary" onClick={() => open(row.run.id)}>Open</Button>}
        title={row.reason}
        onClick={() => open(row.run.id)}
      >
        <span className="flex min-w-0 items-baseline gap-1.5">
          <span className="truncate">{runLabel(row.run)}</span>
          {detail && <span className="max-w-1/2 shrink-0 truncate text-ui-sm text-muted">{detail}</span>}
        </span>
      </ListRow>
    </li>
  )
}

/** What needs the viewer, answered in place with the cards Needs you shows. */
function Waiting({ fallback }: { fallback: RunRow[] }) {
  const supported = useAttentionSupported()
  const items = useAttention((s) => s.items)
  const error = useAttention((s) => s.error)
  const { merges } = useAccountNeeds()
  const mentions = useMentions()
  const loading = useDelayed(supported && items === null && !error)
  const asks = items ? asking(items) : []
  const decisions = decisionGroups(asks)
  const shown = asks.flatMap((item) => {
    const group = decisionGroupOf(decisions, item.question?.id)
    return group && group.item !== item ? [] : [{ key: group?.key ?? keyOf(item), item, group }]
  })
  const rows = supported ? [] : fallback
  const count = asks.length + mentions.length + merges.length + rows.length
  useEffect(() => {
    if (supported) void refreshAttention()
  }, [supported])
  const refusals = <AnswerRefusals listed={shown.flatMap(({ item }) => (item.question ? [item.question.id] : []))} />
  if (count === 0 && !loading && !error) return refusals
  return (
    <Section title="Needs you" count={count}>
      {error && (
        <Callout tone="failed" role="alert" title="Could not read what needs you" actions={<Button size="sm" variant="secondary" onClick={() => void refreshAttention()}>Retry</Button>}>
          {error}
        </Callout>
      )}
      {loading && <Skeleton aria-label="Loading" className="h-24 rounded-card" />}
      {refusals}
      {shown.length > 0 && (
        <ul className="flex flex-col gap-2">
          {shown.map(({ key, item, group }) => <WaitingCard key={key} item={item} group={group} />)}
        </ul>
      )}
      {mentions.length > 0 && (
        <HeadedList as="h4" title="Mentions" icon={<AtSign aria-hidden />} count={mentions.length}>
          {mentions.map((mention) => <MentionCard key={mention.message_id} mention={mention} />)}
        </HeadedList>
      )}
      {merges.length > 0 && (
        <HeadedList as="h4" title="Approvals" icon={<Users aria-hidden />} count={merges.length}>
          {merges.map((proposal) => <li key={proposal.id}><MergeProposalCard proposal={proposal} /></li>)}
        </HeadedList>
      )}
      {rows.length > 0 && (
        <ul>
          {rows.map((row) => (
            <li key={row.run.id}>
              <ListRow leading={<StatusMark tone={stateTone[row.state]} mark={markOf(row)} />} trailing={<RelativeTime compact at={row.since} />} title={row.reason} onClick={() => open(row.run.id)}>
                {runLabel(row.run)}
              </ListRow>
            </li>
          ))}
        </ul>
      )}
    </Section>
  )
}

/**
 * The status panel: what needs the viewer, answered here; the sessions at work, with their to-dos where they report
 * them; what failed or finished since anyone opened it. Its links lead to Needs you and Home.
 */
export function StatusPanel() {
  const groups = useSidebarGroups()
  const attention = useAttentionSupported()
  const navigate = useStore((s) => s.navigate)
  const waiting = waitingRows(groups)
  const working = groups.find((group) => group.key === 'working')?.runs.filter(workingTree) ?? []
  const ignored = useAttention((s) => s.ignored?.length ?? 0)
  const since = groups.flatMap((group) => (group.key === 'review' || group.key === 'finished' ? group.runs : [])).filter((tree) => tree.run.finish_unopened === true).sort(byChange)
  const counts = statusCounts(groups, useWaitingCards())
  const hydrated = useStore((s) => s.hydrated)
  const error = useStore((s) => (s.hydrated ? null : s.hydrationError))
  const refusing = useAnswerRefusals((s) => Object.keys(s).length > 0)
  const empty = !refusing && counts.needs + counts.working + since.length + ignored === 0
  return (
    <div className="flex flex-col">
      <div className="flex flex-col gap-4 p-3">
        <AllowForNowRow />
        {error ? (
          <Callout tone="failed" role="alert" title="Could not load sessions">{error}</Callout>
        ) : !hydrated && empty ? (
          <Skeleton aria-label="Loading sessions" className="h-24 rounded-card" />
        ) : empty ? (
          <EmptyState icon={<CircleCheck className="text-state-done" />} title="All quiet" className="py-8">
            Nothing is working or waiting on you.
          </EmptyState>
        ) : (
          <>
            <Waiting fallback={waiting} />
            {ignored > 0 && (
              <Button size="sm" variant="quiet" onClick={() => navigate('needs-you', { tab: 'ignored' })}>View ignored ({ignored})</Button>
            )}
            {working.length > 0 && (
              <Section title="Working" count={working.length}>
                <ul>{working.map((row) => <WorkingRow key={row.run.id} row={row} />)}</ul>
              </Section>
            )}
            {since.length > 0 && (
              <Section title="Since you looked" count={since.length}>
                <ul>{since.map((row) => <SinceRow key={row.run.id} row={row} />)}</ul>
              </Section>
            )}
          </>
        )}
      </div>
      <div className="sticky bottom-0 flex min-h-11 items-center gap-4 border-t border-seam bg-raised px-4 coarse:pb-[env(safe-area-inset-bottom)]">
        {attention && <Button variant="quiet" size="sm" onClick={() => navigate('needs-you')}>Open Needs you</Button>}
        <Button variant="quiet" size="sm" onClick={() => navigate('board')}>Open Home</Button>
        <span className="ml-auto flex items-center gap-1.5 text-ui-sm text-muted coarse:hidden">
          <Kbd>{shortcutLabel('status-panel')}</Kbd>
          opens this anywhere
        </span>
      </div>
    </div>
  )
}
