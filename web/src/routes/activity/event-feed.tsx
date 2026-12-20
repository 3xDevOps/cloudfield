import { useMemo, useRef } from 'react'
import { Button } from '@/components/ui/button'
import { Callout } from '@/components/ui/callout'
import { History } from '@/components/icons'
import { EmptyState } from '@/components/ui/empty-state'
import type { Api } from '@/lib/api'
import { useDelayed } from '@/lib/hooks'
import type { Event } from '@/lib/types'
import { cn, focusRingInset } from '@/lib/utils'
import { EventRow, isAgentMessage, VisitRow } from '@/routes/activity/event-row'
import { FeedSkeleton } from '@/routes/activity/feed-skeleton'
import { runTypes } from '@/routes/activity/filter'
import { VirtualList } from '@/routes/activity/virtual-list'
import { type FeedItem, foldVisits } from '@/routes/activity/visits'
import { olderFeed, pageBudget, retryFeed } from '@/routes/team/sync'
import { useStore } from '@/store'
import { useHeldRuns } from '@/store/run-history'

export function feedItems(feed: readonly Event[], raw: boolean): FeedItem[] {
  return raw ? feed.map((event) => ({ kind: 'event', event })) : foldVisits(feed)
}

export function EventFeed({ client, raw }: { client: Api; raw: boolean }) {
  const feed = useStore((s) => s.feed)
  const older = useStore((s) => s.feedOlder)
  const loading = useStore((s) => s.feedLoading)
  const error = useStore((s) => s.feedError)
  const olderError = useStore((s) => s.feedOlderError)
  const truncated = useStore((s) => s.feedTruncated)
  const paged = useStore((s) => s.feedReached === 'page')
  const runLink = useStore(({ feedFilters: { runID, type } }) => (runID !== '' || runTypes.has(type)) && (raw || !isAgentMessage(type)))
  const newestFirst = useMemo(() => feedItems(feed, raw).reverse(), [feed, raw])
  useHeldRuns(useMemo(() => [...new Set(feed.flatMap((event) => event.run_id || []))], [feed]))
  const scroller = useRef<HTMLDivElement>(null)
  const waiting = useDelayed(loading && feed.length === 0 && !error)
  const narrowed = useStore(({ feedFilters: { runID, memberID, type } }) => Boolean(runID || memberID || type))
  const setFilters = useStore((s) => s.setFeedFilters)

  return (
    <>
    {(error || olderError) && (
      <div className="mx-auto w-full max-w-200 shrink-0 px-4 pb-3 sm:px-6">
        <Callout
          tone="failed"
          role="alert"
          actions={<Button variant="secondary" size="sm" disabled={loading} onClick={() => void retryFeed(useStore, client)}>Retry</Button>}
        >
          {error && <p>{error}</p>}
          {olderError && <p>Load older failed: {olderError}</p>}
        </Callout>
      </div>
    )}
    <div ref={scroller} role="region" aria-label="Activity feed" className={cn(focusRingInset, 'min-h-0 flex-1 overflow-y-auto [scrollbar-gutter:stable_both-edges]')}>
      <div className="mx-auto w-full max-w-200 min-w-0 px-1 pb-8 sm:px-3">
        {waiting && <FeedSkeleton label="Loading activity" runLink={runLink} />}
        {feed.length === 0 && !loading && !error && !olderError && (narrowed ? (
          <EmptyState title="No events match" action={<Button variant="quiet" onClick={() => setFilters({ runID: '', memberID: '', type: '' })}>Clear filters</Button>} />
        ) : (
          <EmptyState icon={<History />} title="Nothing here yet">Activity appears here as your team works in this workspace.</EmptyState>
        ))}
        <VirtualList data={newestFirst} scrollRef={scroller}>
          {(item) => (item.kind === 'visit' ? <VisitRow key={item.id} visit={item} /> : <EventRow key={item.event.id} event={item.event} raw={raw} />)}
        </VirtualList>
        {(truncated || older) && (
          <div className="flex flex-col items-start gap-2 px-3 py-3">
            {truncated && (
              <p className="text-ui-sm text-muted">
                Stopped after {pageBudget} entries, so part of this stretch of history is not shown. Narrow the filters to see it.
              </p>
            )}
            {older && (
              <Button variant="secondary" size="sm" disabled={loading || !paged} onClick={() => void olderFeed(useStore, client)}>
                Load older
              </Button>
            )}
          </div>
        )}
      </div>
    </div>
    </>
  )
}
