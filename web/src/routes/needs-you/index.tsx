import { useEffect, useRef, useState } from 'react'
import { useShallow } from 'zustand/react/shallow'
import { AtSign, CircleCheck, History as Since, Users } from '@/components/icons'
import { SysboxNudge } from '@/components/sysbox-nudge'
import { Button } from '@/components/ui/button'
import { Callout } from '@/components/ui/callout'
import { CountBadge } from '@/components/ui/count-badge'
import { EmptyState } from '@/components/ui/empty-state'
import { useMarkAllComplete } from '@/components/mark-all-complete'
import { ListRow } from '@/components/ui/list-row'
import { RelativeTime } from '@/components/ui/relative-time'
import { Skeleton } from '@/components/ui/skeleton'
import { StatusMark } from '@/components/ui/status-dot'
import { Tabs, TabsContent, TabsList, TabsTrigger } from '@/components/ui/tabs'
import { ViewHeader } from '@/components/view-header'
import { api } from '@/lib/api'
import { useIsMobile } from '@/lib/breakpoints'
import { clockTime } from '@/lib/format'
import { useDelayed } from '@/lib/hooks'
import { useKeybindings } from '@/lib/keybindings'
import { redirectRoute } from '@/lib/url-state'
import { useCanResume } from '@/lib/resume'
import { groupOf, presentRun } from '@/lib/status'
import type { AttentionItem } from '@/lib/types'
import { cn } from '@/lib/utils'
import { ResumeButton } from '@/routes/board/card-action'
import { runRoute } from '@/routes/run/views'
import { ProposalsReadError } from '@/routes/members/sign-ins'
import { asking, finished, refreshAttention, useAccountNeeds, useAskingCount, useAttention, useAttentionFeed, useAttentionSupported, useEdgeNeed, useLastLooked, useMarkLooked, useMentions, wentAhead } from '@/routes/needs-you/attention'
import { pinnedActions } from '@/components/focus/decision'
import { decisionGroupOf, decisionGroups, isDecision } from '@/components/focus/decisions'
import { OpenDecision, useAnsweredGroups, useSentNote } from '@/components/focus/group'
import { AnswerRefusals, answeredHere, AskCard } from '@/routes/needs-you/ask-card'
import { History } from '@/routes/needs-you/history'
import { MentionCard } from '@/routes/needs-you/mention-card'
import { Queue } from '@/routes/needs-you/queue'
import { DecisionCard, keyOf, WaitingCard } from '@/routes/needs-you/waiting-card'
import { MergeProposalCard } from '@/routes/board/merge-card'
import { registerRoute } from '@/routes/registry'
import { EdgeNoticeCard } from '@/routes/settings/remote-access-notice'
import { useStore } from '@/store'
import { loadEdge } from '@/store/edge'
import { useCapability, useIsSuperAdmin, usePageRoute } from '@/store/hooks'
import type { RunRecord } from '@/store/runs'
import { stateContextOf } from '@/store/selectors'
import { useHeldRuns } from '@/store/run-history'

/** The page's column: one list up to 800px, centred, with even gutters so a scrollbar never shifts it. */
const column = 'mx-auto w-full max-w-200 px-4 sm:px-6'

function SectionHead({ id, icon, children, count }: { id?: string; icon?: React.ReactNode; children: React.ReactNode; count?: number }) {
  return (
    <h2 id={id} className="flex h-10 min-w-0 items-center gap-2 px-0.5 text-ui font-medium text-text [&_svg]:size-3.5 [&_svg]:shrink-0 [&_svg]:text-icon-faint">
      {icon}
      <span className="min-w-0 truncate">{children}</span>
      {count !== undefined && <CountBadge>{count}</CountBadge>}
    </h2>
  )
}

function FinishedRow({ item, action }: { item: AttentionItem; action?: React.ReactNode }) {
  const navigate = useStore((s) => s.navigate)
  return (
    <li>
      <ListRow
        leading={<StatusMark tone="review" />}
        trailing={item.since && <RelativeTime at={item.since} compact className="text-ui-sm text-muted" />}
        action={action}
        onClick={() => navigate('run', { runId: item.run_id })}
      >
        {item.title}
      </ListRow>
    </li>
  )
}

function HeldFinishedRow({ item, run }: { item: AttentionItem; run: RunRecord }) {
  return <FinishedRow item={item} action={useCanResume(run) && <ResumeButton run={run} />} />
}

/** A finished session the store holds shows Resume where its other rows do. */
function FinishedItem({ item }: { item: AttentionItem }) {
  const run = useStore((s) => s.runs[item.run_id])
  return run ? <HeldFinishedRow item={item} run={run} /> : <FinishedRow item={item} />
}

/** While the page shows a saved snapshot, the sessions it says need you; answering waits for the server. */
function SavedNeeds() {
  const runs = useStore(useShallow((s) => {
    const ctx = stateContextOf(s, Date.now())
    return Object.values(s.runs).filter((run) => groupOf(presentRun(run, ctx)) === 'needs-you')
  }))
  const navigate = useStore((s) => s.navigate)
  if (runs.length === 0) return null
  return (
    <section aria-label="Saved: needs you" className="flex flex-col gap-2">
      <p className="text-ui-sm text-muted">Saved before the connection dropped. Reconnect to answer.</p>
      <ul className="rounded-card p-1 shadow-card">
        {runs.map((run) => (
          <li key={run.id}>
            <ListRow
              leading={<StatusMark tone="needs-you" />}
              onClick={() => {
                const route = runRoute(run.id)
                navigate(route.name, route.params)
              }}
            >
              {run.title || run.task}
            </ListRow>
          </li>
        ))}
      </ul>
    </section>
  )
}

/** A question that went ahead on its default, with what an answer sent from Focus did to it. */
function WentAhead(props: React.ComponentProps<typeof AskCard>) {
  const sent = useSentNote(props.item.question!.id)
  return <AskCard {...props} sent={sent} />
}

/** A phone's shell keeps the list in step; a wider window reached by link does it here. */
function Feed() {
  useAttentionFeed()
  return null
}

/**
 * The Waiting list's order and keys: what the person put off goes last, `J` and `K` move the request the keys act on,
 * digits answer it and `Esc` puts it off. When the request in hand leaves the list, the one now in its place takes
 * the keys.
 */
function useQueue(keys: string[], live: boolean) {
  const [later, setLater] = useState<string[]>([])
  const [pick, setPick] = useState<{ key: string; index: number }>()
  const list = useRef<HTMLUListElement>(null)
  const ordered = [...keys.filter((key) => !later.includes(key)), ...later.filter((key) => keys.includes(key))]
  const current = pick && ordered.includes(pick.key) ? pick.key : ordered[Math.min(pick?.index ?? 0, ordered.length - 1)]
  const hold = (key: string) => setPick({ key, index: ordered.indexOf(key) })
  const card = (key: string) => [...list.current?.querySelectorAll<HTMLElement>('[data-queue-key]') ?? []].find((element) => element.dataset.queueKey === key)
  const show = (key: string | undefined) => {
    if (key === undefined) return
    hold(key)
    const item = card(key)
    item?.focus({ preventScroll: true })
    item?.scrollIntoView?.({ block: 'nearest' })
  }
  const move = (step: number) => show(ordered[Math.min(Math.max(ordered.indexOf(current ?? '') + step, 0), ordered.length - 1)])
  const putOff = (key: string) => {
    const rest = ordered.filter((other) => other !== key)
    const next = rest[ordered.indexOf(key)] ?? rest[0] ?? key
    setLater((all) => [...all.filter((other) => other !== key), key])
    if (card(key)?.contains(document.activeElement)) show(next)
    setPick({ key: next, index: ordered.indexOf(key) })
  }
  useKeybindings('needs-you', live && current !== undefined ? {
    'needs-you-next': () => move(1),
    'needs-you-previous': () => move(-1),
    'needs-you-later': () => putOff(current),
  } : {})
  // Hidden under Past questions or an open decision, no card holds the keys, so a digit never answers one out of sight.
  return { ordered, list, queue: { current: live ? current : undefined, onCurrent: hold, onLater: putOff } }
}

function NeedsYou() {
  const mobile = useIsMobile()
  const supported = useAttentionSupported()
  const hydrated = useStore((s) => s.hydrated)
  useEffect(() => {
    if (!supported) {
      if (hydrated) redirectRoute(useStore, { name: 'board', params: {} })
      return
    }
    void refreshAttention()
    void loadEdge(useStore, api).catch(() => undefined)
  }, [supported, hydrated])
  const items = useAttention((s) => s.items)
  const error = useAttention((s) => s.error)
  const asks = items ? asking(items) : []
  const done = items ? finished(items) : []
  // The group lists each reported success awaiting review, not those put off for later.
  const markAll = useMarkAllComplete({ readyOnly: true })
  const member = useStore((s) => s.info?.member.id)
  const looked = useLastLooked(member)
  const defaulted = useAttention((s) => s.defaulted)
  const went = wentAhead(defaulted, looked)
  const focus = usePageRoute((route) => (route.name === 'needs-you' ? route.params.question : undefined))
  // A start request's push links to it here, where it is answered.
  const linked = usePageRoute((route) => (route.name === 'needs-you' && route.params.request ? route : undefined))
  const { merges } = useAccountNeeds()
  const mentions = useMentions()
  const count = useAskingCount()
  const edge = useEdgeNeed()
  const edgeError = useStore((s) => s.edgeError)
  const superAdmin = useIsSuperAdmin()
  const mergeError = useStore((s) => s.mergeProposalsError)
  const stale = useStore((s) => s.staleSince !== null)
  // While saved data shows, the banner's own error already says the server is unreachable.
  const bannerError = useStore((s) => s.staleSince !== null && s.hydrationError !== null)
  const loading = useDelayed(items === null && !error && !stale)
  const history = useCapability().hasMethod('question.history')
  // A link to a question opens it where it waits.
  const tab = usePageRoute((route) => (route.name === 'needs-you' && route.params.tab === 'history' && !route.params.question ? 'history' : 'waiting'))
  const identity = useStore((s) => s.identityKey)
  const navigate = useStore((s) => s.navigate)
  const decisions = decisionGroups(asks)
  // A decision that took its default is answered again in Focus, where its pictures are reviewed first.
  const opened = decisionGroupOf(decisions, focus) ?? decisionGroupOf(decisionGroups(went.filter((item) => item.question?.answers === true)), focus)
  // Read only while the list shows: Past questions or a decision open in Focus hides what went ahead since the last look.
  useMarkLooked(opened || tab !== 'waiting' ? undefined : member, looked)
  const listed = [...asks, ...went].flatMap((item) => (item.question ? [item.question.id] : []))
  // A load leaves out finished subsessions, whose questions and kept checkouts still list here.
  useHeldRuns([...asks, ...went].flatMap((item) => (item.question ? [item.run_id] : (item.kept ?? []).map((kept) => kept.run_id))))
  const link = focus && !opened ? (items === null ? (error ? 'failed' : 'loading') : !listed.includes(focus) && !answeredHere.has(focus) ? 'closed' : undefined) : undefined
  const answeredGroups = useAnsweredGroups(decisions)
  // Each decision group shows once, as its first question; the rest of its questions are inside it.
  const shown = asks.filter((item) => {
    const group = decisionGroupOf(decisions, item.question?.id)
    return !group || group.item === item
  })
  const { ordered, list, queue } = useQueue(shown.map((item) => decisionGroupOf(decisions, item.question?.id)?.key ?? keyOf(item)), tab === 'waiting' && !opened)
  const byKey = new Map(shown.map((item) => [decisionGroupOf(decisions, item.question?.id)?.key ?? keyOf(item), item]))
  const readError = link === 'failed' ? (
    <Callout
      tone="failed"
      role="alert"
      title="Could not load this decision"
      actions={<Button size="sm" variant="secondary" onClick={() => void refreshAttention()}>Retry</Button>}
    >
      {error}
    </Callout>
  ) : error && !bannerError && (
    <Callout
      tone="failed"
      role="alert"
      title="Could not read what needs you"
      actions={<Button size="sm" variant="secondary" onClick={() => void refreshAttention()}>Retry</Button>}
    >
      {error}
    </Callout>
  )
  const empty = items && !error && !mergeError && !stale && asks.length === 0 && answeredGroups.length === 0 && mentions.length === 0 && merges.length === 0 && !edge && !(superAdmin && edgeError)
  // The list stays mounted under an open decision, so what was typed on its cards survives a look at one.
  const waiting = (
    <>
      {opened && (
        <div className="flex flex-col gap-3">
          {readError}
          <OpenDecision group={opened} questionID={focus!} onBack={() => navigate('needs-you', {})} onOpen={(question) => navigate('needs-you', { question })} />
        </div>
      )}
      <div hidden={opened !== undefined} className="flex flex-col gap-3">
        <div className="empty:hidden"><SysboxNudge /></div>
        {stale && items === null && <SavedNeeds />}
        {readError}
        {link === 'loading' && <p role="status" className="text-ui-sm text-muted">Loading decisions…</p>}
        {link === 'closed' && <Callout tone="neutral" role="status">This decision is no longer waiting for an answer.</Callout>}
        {mergeError && <ProposalsReadError />}
        {superAdmin && edgeError && !stale && (
          <Callout
            tone="failed"
            role="alert"
            title={edge ? "Showing the last answer: reading the server's edge again failed" : "Could not read the server's edge"}
            actions={<Button size="sm" variant="secondary" onClick={() => void loadEdge(useStore, api).catch(() => undefined)}>Retry</Button>}
          >
            {edgeError}
          </Callout>
        )}
        {edge && <EdgeNoticeCard need={edge} />}
        {loading && (
          <div aria-label="Loading" className="flex flex-col gap-3">
            <Skeleton className="h-32 rounded-card" />
            <Skeleton className="h-32 rounded-card" />
          </div>
        )}
        {empty && (
          <EmptyState
            icon={<CircleCheck className="text-state-done" />}
            title="Nothing needs you"
            className="py-12"
            action={history && <Button size="sm" variant="secondary" onClick={() => navigate('needs-you', { tab: 'history' })}>See past questions</Button>}
          >
            Requests from your sessions, mentions and sign-in merges show up here.
          </EmptyState>
        )}
        <AnswerRefusals listed={listed} />
        {answeredGroups.length > 0 && (
          <ul aria-label="Answered decisions" className="flex flex-col gap-3">
            {answeredGroups.map((group) => <DecisionCard key={group.key} group={group} />)}
          </ul>
        )}
        {ordered.length > 0 && (
          <Queue.Provider value={queue}>
            <ul ref={list} aria-label="Needs you" className="flex flex-col gap-2">
              {ordered.map((key) => {
                const item = byKey.get(key)!
                return <WaitingCard key={key} item={item} group={decisionGroupOf(decisions, item.question?.id)} focused={focus} linked={linked} />
              })}
            </ul>
          </Queue.Provider>
        )}
        {mentions.length > 0 && (
          <section aria-labelledby="needs-you-mentions" className="mt-3">
            <SectionHead id="needs-you-mentions" icon={<AtSign aria-hidden />} count={mentions.length}>Mentions</SectionHead>
            <ul aria-label="Mentions" className="flex flex-col gap-2">
              {mentions.map((mention) => <MentionCard key={mention.message_id} mention={mention} />)}
            </ul>
          </section>
        )}
        {merges.length > 0 && (
          <section aria-labelledby="needs-you-approvals" className="mt-3">
            <SectionHead id="needs-you-approvals" icon={<Users aria-hidden />} count={merges.length}>Approvals</SectionHead>
            <ul aria-label="Approvals" className="flex flex-col gap-2">
              {merges.map((proposal) => <li key={proposal.id}><MergeProposalCard proposal={proposal} /></li>)}
            </ul>
          </section>
        )}
        {(went.length > 0 || done.length > 0) && (
          <section aria-labelledby="needs-you-away" className="mt-3 flex flex-col gap-2">
            <h2 id="needs-you-away" className="flex h-10 min-w-0 items-center gap-2 px-0.5 text-ui font-medium text-text">
              <Since aria-hidden className="size-3.5 shrink-0 text-icon-faint" />
              While you were away
              {looked && <span className="truncate text-ui-sm font-normal text-icon-faint">Since {clockTime(looked)}</span>}
            </h2>
            {went.length > 0 && (
              <section aria-labelledby="needs-you-went-ahead">
                <h3 id="needs-you-went-ahead" className="flex h-7 items-center gap-2 px-0.5 text-ui-sm text-muted">
                  Went ahead on their default
                  <CountBadge>{went.length}</CountBadge>
                </h3>
                <ul className="flex flex-col gap-2">
                  {went.map((item) => (
                    <WentAhead
                      key={item.question!.id}
                      item={item}
                      wentAhead
                      focused={item.question!.id === focus}
                      onAnswerAgain={isDecision(item.question) ? () => navigate('needs-you', { question: item.question!.id }) : undefined}
                    />
                  ))}
                </ul>
              </section>
            )}
            {done.length > 0 && (
              <section aria-labelledby="needs-you-finished">
                <div className="flex min-h-7 items-center gap-2 px-0.5">
                  <h3 id="needs-you-finished" className="flex min-w-0 items-center gap-2 text-ui-sm whitespace-nowrap text-muted">
                    Finished: review
                    <CountBadge>{done.length}</CountBadge>
                  </h3>
                  <div className="ml-auto flex">{markAll.button}</div>
                </div>
                <ul className="rounded-card p-1 shadow-card">{done.map((item) => <FinishedItem key={item.run_id} item={item} />)}</ul>
              </section>
            )}
          </section>
        )}
      </div>
      {markAll.dialog}
    </>
  )
  // One scroller for both views; while a decision is open its actions stay pinned to the scroller's foot.
  const page = (top: React.ReactNode, body: React.ReactNode) => (
    <div
      data-pinned-actions={opened ? true : undefined}
      className={cn(
        'min-h-0 flex-1 overflow-y-auto pb-[calc(1.5rem+var(--keyboard-inset,0px))] [scrollbar-gutter:stable_both-edges]',
        opened && cn('[&_[data-actions]]:bg-canvas [&_[data-actions]]:shadow-scrim-up', pinnedActions, '[&_[data-actions]]:-bottom-6 [&_[data-actions]]:pb-9'),
      )}
    >
      {/* An open decision takes the panel's width: its options sit beside the pictures from 48rem. */}
      <div className={cn(column, opened && 'max-w-none', 'flex flex-col gap-3 pt-3')}>
        {top}
        {body}
      </div>
    </div>
  )
  return (
    <div className="flex h-full min-w-0 flex-col">
      {!mobile && <Feed />}
      <ViewHeader title="Needs you" />
      {history ? (
        <Tabs value={tab} onValueChange={(value) => navigate('needs-you', value === 'history' ? { tab: 'history' } : {})} className="flex min-h-0 flex-1 flex-col">
          {page(
            <TabsList look="segmented" aria-label="Needs you view" className="self-start">
              <TabsTrigger value="waiting">Waiting{count > 0 && <>{' '}<span className="rounded-full bg-soft"><CountBadge tone="needs-you">{count}</CountBadge></span></>}</TabsTrigger>
              <TabsTrigger value="history">Past questions</TabsTrigger>
            </TabsList>,
            <>
              {/* Mounted under Past questions too, so an answer typed on a card survives a look at them. */}
              <TabsContent value="waiting" forceMount className="flex flex-col gap-3 data-[state=inactive]:hidden">{waiting}</TabsContent>
              <TabsContent value="history"><History key={identity} /></TabsContent>
            </>,
          )}
        </Tabs>
      ) : page(null, waiting)}
    </div>
  )
}

registerRoute('needs-you', NeedsYou)
