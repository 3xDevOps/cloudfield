import { isReread } from '@/lib/events'
import type { Event } from '@/lib/types'
import type { SliceCreator } from '@/store/slice'

export type LaneWindow = '1h' | '6h' | '24h' | '7d'
export type LaneGroup = 'status' | 'owner'
export type LaneEdgeKind = 'message' | 'overlap'

export const laneWindows: LaneWindow[] = ['1h', '6h', '24h', '7d']
export const laneEdgeKinds: LaneEdgeKind[] = ['message', 'overlap']

/** The event types Lanes reads: state changes for the bars and agent mail for the edges. */
export const laneEventTypes = ['run.status', 'coord.message', 'coord.message.acked']

/** Events held per workspace at least. A busy workspace's window can hold far more; past the budget the bars say history is not loaded. */
export const historyBudget = 5000
/** What **Load more** adds to the budget. */
export const historyStep = 10_000

const hour = 3_600_000

/**
 * The budget a window of `span` ms starts with. Held events cost the browser
 * about 0.3 KB of heap each and one re-derive of the view per 1,000-event
 * page, so 25,000 is about 8 MB a workspace.
 */
export function historyBudgetFor(span: number): number {
  if (span <= 6 * hour) return historyBudget
  return span <= 24 * hour ? 10_000 : 25_000
}

const arrivalsKept = 64
const foldsKept = 200

/** One scope's Lanes choices: disclosures by lane key, and whether finished sessions are hidden. */
export interface LaneScope {
  open: Record<string, boolean>
  finishedHidden?: true
}

/** One workspace's history, read backward from the log head. */
export interface LaneHistory {
  /** Oldest first, unique by seq. */
  events: Event[]
  /** The next page's `before_seq`; undefined once the log is exhausted. */
  olderSeq?: number
  /** The time of the oldest event read; -Infinity once nothing older exists. */
  floor: number
  loading: boolean
  error: string | null
  /** Paging stopped on its event budget with older history unread. */
  capped: boolean
}

export interface LanesSlice {
  laneHistory: Record<string, LaneHistory>
  /** Agent mail that arrived live while a Lanes view was mounted, newest last; history pages never add to it. */
  laneArrivals: string[]
  /** Live events are kept only while a Lanes view is mounted. */
  laneViews: number
  /** Events held per workspace now: the widest window's budget so far, plus what Load more added. */
  laneBudget: number
  /** Null follows the default: 1h while anything works, else 6h. */
  laneWindow: LaneWindow | null
  laneGroup: LaneGroup
  laneHidden: LaneEdgeKind[]
  /** The phone's Sessions tab shows lanes instead of the list. */
  sessionsLanes: boolean
  /** By scope: a workspace id, or '' for All workspaces. */
  laneScopes: Record<string, LaneScope>
  holdLanes: () => () => void
  /** Raises the budget to `budget`; it never falls while a view holds history. */
  raiseLaneBudget: (budget: number) => void
  appendLaneEvent: (event: Event) => void
  setLaneHistory: (workspaceID: string, patch: Partial<LaneHistory>, older?: Event[]) => void
  setLaneWindow: (window: LaneWindow | null) => void
  setLaneGroup: (group: LaneGroup) => void
  setLaneHidden: (hidden: LaneEdgeKind[]) => void
  setSessionsLanes: (lanes: boolean) => void
  setLaneOpen: (scope: string, key: string, open: boolean) => void
  setLaneFinishedHidden: (scope: string, hidden: boolean) => void
}

export const emptyLaneHistory: LaneHistory = { events: [], floor: Infinity, loading: false, error: null, capped: false }

export function normalizeLaneWindow(value: unknown): LaneWindow | null {
  return laneWindows.includes(value as LaneWindow) ? (value as LaneWindow) : null
}

export function normalizeLaneHidden(value: unknown): LaneEdgeKind[] {
  return Array.isArray(value) ? laneEdgeKinds.filter((kind) => value.includes(kind)) : []
}

export function normalizeLaneScopes(value: unknown): Record<string, LaneScope> {
  if (!value || typeof value !== 'object' || Array.isArray(value)) return {}
  const scopes: [string, LaneScope][] = []
  for (const [scope, candidate] of Object.entries(value)) {
    if (!candidate || typeof candidate !== 'object') continue
    const { open, finishedHidden } = candidate as { open?: unknown; finishedHidden?: unknown }
    const folds = open && typeof open === 'object' ? Object.entries(open).filter((entry): entry is [string, boolean] => typeof entry[1] === 'boolean') : []
    scopes.push([scope, { open: Object.fromEntries(folds), ...(finishedHidden === true && { finishedHidden: true as const }) }])
  }
  return Object.fromEntries(scopes)
}

function merged(events: Event[], more: Event[]): Event[] {
  const seen = new Set(events.map((event) => event.seq))
  const fresh = more.filter((event) => !seen.has(event.seq))
  return fresh.length ? [...events, ...fresh].sort((a, b) => a.seq - b.seq) : events
}

export const createLanesSlice: SliceCreator<LanesSlice> = (set, get) => ({
  laneHistory: {},
  laneArrivals: [],
  laneViews: 0,
  laneBudget: historyBudget,
  laneWindow: null,
  laneGroup: 'status',
  laneHidden: [],
  sessionsLanes: false,
  laneScopes: {},
  // The last view to leave drops the history: nothing appends to it unheld.
  holdLanes: () => {
    set((s) => ({ laneViews: s.laneViews + 1 }))
    return () => set((s) => (s.laneViews === 1 ? { laneViews: 0, laneHistory: {}, laneArrivals: [], laneBudget: historyBudget } : { laneViews: s.laneViews - 1 }))
  },
  raiseLaneBudget: (budget) => set((s) => (budget > s.laneBudget ? { laneBudget: budget } : s)),
  appendLaneEvent: (event) => {
    const s = get()
    if (s.laneViews === 0 || !laneEventTypes.includes(event.type) || isReread(event)) return
    const history = s.laneHistory[event.workspace_id]
    if (!history) return
    if (history.events.some((e) => e.seq === event.seq)) return
    const events = merged(history.events, [event])
    const drop = events.length - s.laneBudget
    // Dropping the oldest moves the boundary up to the oldest kept, so bars before it read History not loaded.
    const next = drop > 0 ? { events: events.slice(drop), floor: Date.parse(events[drop].time), olderSeq: events[drop].seq, capped: true } : { events }
    const id = event.type === 'coord.message' ? (event.payload as { message_id?: string }).message_id : undefined
    set((state) => ({
      laneHistory: { ...state.laneHistory, [event.workspace_id]: { ...history, ...next } },
      ...(id && { laneArrivals: [...state.laneArrivals.slice(1 - arrivalsKept), id] }),
    }))
  },
  setLaneHistory: (workspaceID, patch, older = []) =>
    set((s) => {
      const history = s.laneHistory[workspaceID] ?? emptyLaneHistory
      return {
        laneHistory: {
          ...s.laneHistory,
          [workspaceID]: { ...history, ...patch, events: merged(history.events, older) },
        },
      }
    }),
  setLaneWindow: (laneWindow) => set({ laneWindow }),
  setLaneGroup: (laneGroup) => set({ laneGroup }),
  setLaneHidden: (laneHidden) => set({ laneHidden }),
  setSessionsLanes: (sessionsLanes) => set({ sessionsLanes }),
  // Section keys are few and stay; other keys name sessions that come and go, so only the latest are kept.
  setLaneOpen: (scope, key, open) =>
    set((s) => {
      const current = s.laneScopes[scope] ?? { open: {} }
      const others = Object.entries(current.open).filter(([k]) => k !== key)
      const sections = others.filter(([k]) => k.startsWith('section:'))
      const sessions = others.filter(([k]) => !k.startsWith('section:')).slice(1 - foldsKept)
      return { laneScopes: { ...s.laneScopes, [scope]: { ...current, open: Object.fromEntries([...sections, ...sessions, [key, open]]) } } }
    }),
  setLaneFinishedHidden: (scope, hidden) =>
    set((s) => {
      const open = s.laneScopes[scope]?.open ?? {}
      return { laneScopes: { ...s.laneScopes, [scope]: { open, ...(hidden && { finishedHidden: true as const }) } } }
    }),
})
