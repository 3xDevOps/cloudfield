import { isReread } from '@/lib/events'
import type { CoordMessagePayload, Event } from '@/lib/types'
import type { SliceCreator } from '@/store/slice'

/** Empty strings mean no filter. */
export interface FeedFilters {
  workspaceID: string
  runID: string
  memberID: string
  type: string
}

export const emptyFilters: FeedFilters = {
  workspaceID: '',
  runID: '',
  memberID: '',
  type: '',
}

export interface TimelineSlice {
  /** Oldest first. */
  feed: Event[]
  feedFilters: FeedFilters
  /** The filters `feed` was read for. */
  feedReadFor: FeedFilters
  /**
   * `feedFloor` is the `after_seq` the window opened at ("load older" walks it
   * back); `feedCursor` is where the next page and the live tail resume.
   */
  feedFloor: number
  feedCursor: number
  /** History remains before the floor. */
  feedOlder: boolean
  /**
   * How far the current opening read got: `head` once its probe found the
   * log head, `page` once a forward data page landed after that. Only at
   * `page` do rows on screen run up to `feedCursor`; before it the cursor is
   * an earlier read's or the bare floor, so "Load older" waits for `page`.
   */
  feedReached: 'nothing' | 'head' | 'page'
  /** Bumped per open; a read with a stale stamp writes nothing, so old-filter pages never land in the new feed. */
  feedRequest: number
  feedLoading: boolean
  /**
   * The forward read's failure. With `feedTruncated` it marks the stretch from
   * `feedCursor` to the head unread, so "Load older" leaves both standing and
   * only a read that reaches the head clears them.
   */
  feedError: string | null
  /** The read stopped on its page budget with history still unread. */
  feedTruncated: boolean
  /** The last "Load older" read's failure; its floor was put back. */
  feedOlderError: string | null
  /** Live events are added only while a feed view is mounted. */
  feedViews: number
  holdFeed: () => () => void
  /** Adds a live event the filters select, as the server's reader would page it. */
  appendLiveEvent: (event: Event) => void
  setFeedFilters: (filters: Partial<FeedFilters>) => void
  beginFeed: (open?: boolean) => void
  /** Opens the window at `floor`; rows already read inside it stay on screen while the read adds what is new. */
  resetFeed: (floor: number, older: boolean) => void
  /** Empties the list for new filters and keeps the read position. */
  clearFeed: () => void
  extendFeed: (floor: number, older: boolean) => void
  appendFeed: (events: Event[], cursor: number) => void
  setFeedLoading: (loading: boolean, error?: string | null) => void
  setFeedTruncated: (truncated: boolean) => void
  settleOlderFeed: (error: string | null) => void
}

export const createTimelineSlice: SliceCreator<TimelineSlice> = (set, get) => ({
  feed: [],
  feedFilters: emptyFilters,
  feedReadFor: emptyFilters,
  feedFloor: 0,
  feedCursor: 0,
  feedOlder: false,
  feedReached: 'nothing',
  feedRequest: 0,
  feedLoading: false,
  feedError: null,
  feedTruncated: false,
  feedOlderError: null,
  feedViews: 0,
  holdFeed: () => {
    set((s) => ({ feedViews: s.feedViews + 1 }))
    return () => set((s) => ({ feedViews: s.feedViews - 1 }))
  },
  appendLiveEvent: (event) => {
    // Even an empty set notifies listeners.
    const now = get()
    if (now.feedViews === 0 || !selects(now.feedFilters, event)) return
    if (now.feed.some((e) => e.seq === event.seq)) return
    set((s) => {
      const last = s.feed.at(-1)
      return {
        feed: !last || last.seq < event.seq
          ? [...s.feed, event]
          : [...s.feed, event].sort((a, b) => a.seq - b.seq),
        // The cursor may skip ahead only while the window is whole: a read in
        // flight, failed or cut short still has history before this event.
        feedCursor: s.feedLoading || s.feedError || s.feedTruncated
          ? s.feedCursor
          : Math.max(s.feedCursor, event.seq),
      }
    })
  },
  setFeedFilters: (filters) =>
    set((s) => ({ feedFilters: { ...s.feedFilters, ...filters } })),
  beginFeed: (open = false) =>
    set((s) => ({
      feedRequest: s.feedRequest + 1,
      feedLoading: true,
      feedError: open ? null : s.feedError,
      feedTruncated: open ? false : s.feedTruncated,
      feedOlderError: null,
      feedReached: open ? 'nothing' : s.feedReached,
    })),
  resetFeed: (floor, older) =>
    set((s) => ({ feed: s.feed.filter((e) => e.seq > floor), feedReadFor: s.feedFilters, feedFloor: floor, feedCursor: floor, feedOlder: older, feedReached: 'head' })),
  clearFeed: () =>
    set((s) => ({ feed: [], feedReadFor: s.feedFilters })),
  extendFeed: (floor, older) => set({ feedFloor: floor, feedOlder: older }),
  appendFeed: (events, cursor) =>
    set((s) => {
      const seen = new Set(s.feed.map((e) => e.seq))
      const fresh = events.filter((e) => !seen.has(e.seq))
      return {
        // "Load older" pages arrive out of log order; keep the feed oldest first.
        feed: fresh.length
          ? [...s.feed, ...fresh].sort((a, b) => a.seq - b.seq)
          : s.feed,
        feedCursor: Math.max(s.feedCursor, cursor),
        feedReached: 'page',
      }
    }),
  setFeedLoading: (feedLoading, feedError = null) =>
    set({ feedLoading, feedError }),
  setFeedTruncated: (feedTruncated) => set({ feedTruncated }),
  settleOlderFeed: (feedOlderError) => set({ feedLoading: false, feedOlderError }),
})

/** Firehoses the server's reader leaves out unless asked for by type. */
const detailTypes = new Set(['run.diff', 'run.title', 'run.agent', 'coord.message.acked', 'run.pr', 'workspace.presence'])

function mailTo(event: Event, runID: string): boolean {
  return event.type === 'coord.message' && (event.payload as CoordMessagePayload | undefined)?.to_run_id === runID
}

/** The server reader's filter (`internal/timeline`), applied to one event. */
function selects(f: FeedFilters, event: Event): boolean {
  if (!f.workspaceID || event.workspace_id !== f.workspaceID) return false
  if (f.runID && event.run_id !== f.runID && !mailTo(event, f.runID)) return false
  if (f.memberID && event.actor_id !== f.memberID) return false
  if (f.type) return event.type === f.type
  return !detailTypes.has(event.type) && !isReread(event)
}
