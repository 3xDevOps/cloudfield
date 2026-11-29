import type { AttentionItem, Run, RunAccountPayload, RunHistory, RunInputRequest, RunReviewPayload, RunStatus, RunStatusPayload } from '@/lib/types'
import { nextActivity, type AgentPayload, type ToolActivity } from '@/store/activity'
import type { SliceCreator } from '@/store/slice'
import { closeRun, tilesAfter } from '@/store/tiles'

/**
 * A session's finished subsessions that the server counts and this store
 * does not hold. `before` continues them once a page was read, which `read`
 * records.
 */
export interface SubsessionsLeft {
  finished: number
  /** Of `finished`, those that ended failed or interrupted. */
  failed: number
  before?: string
  read: boolean
}

/** A run plus its last execution-status change time, for sorting and acknowledgments. */
export type RunRecord = Omit<Run, 'status_changed_at' | 'subsessions'> & {
  reason?: string
  /** Set from each `run.list` row; any other read of the run keeps it. */
  subsessionsLeft?: SubsessionsLeft
  /** The wire's `status_changed_at`, then kept current by `run.status` events. */
  stateChangedAt: string
  /** The snapshot had no `status_changed_at`, so this is the run's finish, start or creation. */
  stateChangedAtEstimated: boolean
  /** A pending kill's prediction wrote `stateChangedAt`, so the server's event replaces it. */
  stateChangedAtPredicted?: boolean
  /** Client-side only: what the agent did last, from `run.agent` events. */
  toolActivity?: ToolActivity
  /** Client-side only: the `status_seq` held when a `run.account` event last set the account fields. */
  accountSeq?: number
  /** Client-side only: the requests (`requestKey`) the snapshot that gave `needs_you_since` dated. */
  needsYouFor?: string[]
}

const accountFields = ['account_member_id', 'requested_account_member_id', 'account_login', 'account_login_name', 'account_login_per_use', 'accountSeq'] as const

export function toRecord(snapshot: Run, previous?: RunRecord): RunRecord {
  // A snapshot read before an applied status event must not undo what that event set.
  const run: Run = previous && snapshot.status_seq < previous.status_seq
    ? {
        ...snapshot,
        status: previous.status,
        reason: previous.reason,
        state: previous.state,
        cause: previous.cause,
        stalled: previous.stalled,
        wait: previous.wait,
        status_seq: previous.status_seq,
        outcome_unseen: previous.outcome_unseen,
        finish_unopened: previous.finish_unopened,
        review: previous.review,
        review_changed_at: previous.review_changed_at,
        finished_at: previous.finished_at,
        started_at: previous.started_at,
        status_changed_at: undefined,
        // Read when the status changed, since a snapshot carries them only while the session runs.
        auto_allow: previous.auto_allow,
        auto_allow_off: previous.auto_allow_off,
      }
    : previous && snapshot.status_seq === previous.status_seq
      // Only a status change sets an outcome flag; a read from before the owner opened the run must not set it again.
      ? {
          ...snapshot,
          outcome_unseen: snapshot.outcome_unseen === true && previous.outcome_unseen === true,
          finish_unopened: snapshot.finish_unopened === true && previous.finish_unopened === true,
        }
      : snapshot
  const { status_changed_at: snapshotAt, subsessions: _, ...wire } = run
  const carry = previous && previous.status === run.status
  // A snapshot can be older than the events already applied, so it never moves
  // a same-status run's change time backwards. The wire has whole seconds and
  // an event a finer time: they compare as instants, not as strings.
  const behind =
    carry &&
    !previous.stateChangedAtEstimated &&
    snapshotAt !== undefined &&
    Date.parse(snapshotAt) < Date.parse(previous.stateChangedAt)
  const changedAt = behind ? undefined : snapshotAt
  const record: RunRecord = {
    ...wire,
    reason: run.reason ?? (carry ? previous.reason : undefined),
    stateChangedAt:
      changedAt ??
      (carry ? previous.stateChangedAt : (run.finished_at ?? run.started_at ?? run.created_at)),
    stateChangedAtEstimated: !changedAt && (carry ? previous.stateChangedAtEstimated : !run.finished_at),
  }
  if (run.needs_you_since !== undefined) record.needsYouFor = datedKeys(run)
  // No snapshot carries tool activity, so a re-read must not erase it.
  if (carry && previous.toolActivity) record.toolActivity = previous.toolActivity
  if (previous?.subsessionsLeft) record.subsessionsLeft = previous.subsessionsLeft
  // A list row carries only the start of a long task; the whole task, once read, stays.
  if (record.task_bytes !== undefined && previous && previous.task_bytes === undefined && previous.task.startsWith(record.task)) {
    record.task = previous.task
    delete record.task_bytes
  }
  return record
}

/** `records` without the runs `keep` rejects; the same object when none is. */
export function pruneRuns<T>(
  records: Record<string, T>,
  keep: (runID: string) => boolean,
): Record<string, T> {
  let pruned = records
  for (const runID in records) {
    if (keep(runID)) continue
    if (pruned === records) pruned = { ...records }
    delete pruned[runID]
  }
  return pruned
}

export interface PredictionMarker {
  waiting?: boolean
}

/**
 * One workspace's finished sessions the server holds and this store does
 * not: `run.list` answers them a page at a time. `before` and
 * `archivedBefore` start the next pages; each is absent when nothing older
 * is left.
 */
export interface RunsLeft {
  finished: number
  finishedMine: number
  archived: number
  archivedMine: number
  /** Of the finished sessions of any depth that are not archived, and of the archived ones, those that ended failed or interrupted. */
  failed: number
  failedMine: number
  archivedFailed: number
  archivedFailedMine: number
  before?: string
  archivedBefore?: string
  /** The workspace's own newest finished sessions are read: a load answers one page across every workspace. */
  read: boolean
  /** The first page of archived sessions has been read. */
  archivedRead: boolean
}

/** Whether a finished session sits in the Archived list. */
export function shelved(run: Pick<Run, 'archived_at' | 'status'>): boolean {
  return Boolean(run.archived_at) && isTerminal(run.status)
}

/**
 * The held session a list shows `run` under: the parent of an attached
 * subsession that sits in the same list as it, Archived or not. It mirrors
 * `listedUnder` in internal/store/run_list.go, which decides what the
 * server pages and counts.
 */
export function listedUnder(run: Pick<Run, 'parent_run_id' | 'detached' | 'archived_at' | 'status'>, runs: Record<string, RunRecord>): RunRecord | undefined {
  if (!run.parent_run_id || run.detached) return undefined
  const parent = runs[run.parent_run_id]
  return parent && shelved(parent) === shelved(run) ? parent : undefined
}

/** For each held session, the finished ones held under it at any depth, and those of them that ended badly. */
function heldBelow(runs: Record<string, RunRecord>): Map<string, [finished: number, failed: number]> {
  const below = new Map<string, [number, number]>()
  for (const run of Object.values(runs)) {
    if (!isTerminal(run.status)) continue
    const failed = Number(endedBadly(run))
    const seen = new Set([run.id])
    for (let parent = listedUnder(run, runs); parent && !seen.has(parent.id); parent = listedUnder(parent, runs)) {
      seen.add(parent.id)
      const held = below.get(parent.id) ?? [0, 0]
      below.set(parent.id, [held[0] + 1, held[1] + failed])
    }
  }
  return below
}

/**
 * Sets what is left under each of `rows`, the rows of one `run.list`
 * answer: the server's count of a row's finished subsessions less the ones
 * `records` holds. `asked` are the sessions whose subsessions the answer
 * paged; `fresh` forgets how far earlier pages went.
 */
function countSubsessions(records: Record<string, RunRecord>, rows: Run[], asked: string[], fresh: boolean): void {
  const held = heldBelow(records)
  for (const row of rows) {
    const record = records[row.id]
    if (!record) continue
    const [finished, failed] = held.get(row.id) ?? [0, 0]
    const left = Math.max(0, (row.subsessions?.finished ?? 0) - finished)
    const previous = fresh ? undefined : record.subsessionsLeft
    const paged = asked.includes(row.id)
    if (left === 0) delete record.subsessionsLeft
    else {
      record.subsessionsLeft = {
        finished: left,
        failed: Math.min(left, Math.max(0, (row.subsessions?.failed ?? 0) - failed)),
        before: paged ? row.subsessions?.next_before : previous?.before,
        read: paged || previous?.read === true,
      }
    }
  }
}

/** A request as the server keys its opening: agent session, kind and id. */
export const requestKey = (request: RunInputRequest) => `${request.session_id}\u0000${request.kind}\u0000${request.id}`

// The requests `needs_you_since` covers: nobody can answer a Background session's question.
const datedKeys = (run: Pick<Run, 'mode' | 'pending_inputs'>) =>
  (run.pending_inputs ?? []).filter((request) => run.mode !== 'headless' || request.kind === 'permission').map(requestKey)

/**
 * The snapshot's `needs_you_since` while the requests it dated are the ones
 * the record shows; once an event changes them, the oldest open may be
 * another, or a request may have opened again, so it says nothing more.
 */
export function requestsSince(run: Pick<RunRecord, 'mode' | 'needs_you_since' | 'needsYouFor' | 'pending_inputs'>): string | undefined {
  const read = run.needsYouFor
  const shown = datedKeys(run)
  return run.needs_you_since !== undefined && read !== undefined && read.length > 0 && read.length === shown.length && read.every((key) => shown.includes(key))
    ? run.needs_you_since
    : undefined
}

const datesRequests = (run: Run) => run.needs_you_since !== undefined || run.stalled !== undefined

/** When the oldest of `requests` opened, from the snapshot: known when every request it dated is one of them. */
export function openedAmong(run: RunRecord, requests: RunInputRequest[]): string | undefined {
  const keys = new Set(requests.map(requestKey))
  return (run.needsYouFor ?? []).every((key) => keys.has(key)) ? requestsSince(run) : undefined
}

/** A read's row over what the store holds. Events keep a held session's requests current, so a late read must not resurrect a resolved one. */
function merged(run: Run, current: RunRecord | undefined): RunRecord {
  const next = toRecord(run, current)
  next.pending_inputs = isTerminal(next.status) ? [] : current?.pending_inputs ?? run.pending_inputs
  // The requests stay the events', so the read's time for its own requests does not apply to them.
  if (current) {
    delete next.needs_you_since
    delete next.needsYouFor
    if (current.needs_you_since !== undefined) Object.assign(next, { needs_you_since: current.needs_you_since, needsYouFor: current.needsYouFor })
  }
  // A move bumps no sequence, so a snapshot read before an applied run.account
  // event can be told only by a status change since; until then the event stands.
  if (current?.accountSeq !== undefined && run.status_seq <= current.accountSeq) {
    for (const field of accountFields) Object.assign(next, { [field]: current[field] })
  }
  return next
}

type Counts = Omit<RunsLeft, 'before' | 'archivedBefore' | 'read' | 'archivedRead'>

function endedBadly(run: Pick<Run, 'status'>): boolean {
  return run.status === 'failed' || run.status === 'interrupted'
}

/** `left` less one finished session the store now holds; `runs` are the sessions held with it. */
function fewer(left: Counts, run: RunRecord, runs: Record<string, RunRecord>, viewerID: string | undefined): Counts {
  const next = { ...left }
  const take = (all: keyof Counts, mine: keyof Counts) => {
    next[all] = Math.max(0, next[all] - 1)
    if (run.member_id === viewerID) next[mine] = Math.max(0, next[mine] - 1)
  }
  // A held subsession is no row, and still one of the sessions that failed.
  if (!listedUnder(run, runs)) {
    if (run.archived_at) take('archived', 'archivedMine')
    else take('finished', 'finishedMine')
  }
  if (endedBadly(run)) {
    if (run.archived_at) take('archivedFailed', 'archivedFailedMine')
    else take('failed', 'failedMine')
  }
  return next
}

/** What `h` counts less the finished sessions of its workspace that `runs` holds. */
function runsLeft(h: RunHistory, runs: Record<string, RunRecord>, viewerID: string | undefined): Counts {
  let left: Counts = {
    finished: h.finished, finishedMine: h.finished_mine, archived: h.archived, archivedMine: h.archived_mine,
    failed: h.failed, failedMine: h.failed_mine, archivedFailed: h.archived_failed, archivedFailedMine: h.archived_failed_mine,
  }
  for (const run of Object.values(runs)) {
    if (run.workspace_id === h.workspace_id && isTerminal(run.status)) left = fewer(left, run, runs, viewerID)
  }
  return left
}

export interface RequestOpened {
  id: string
  kind: string
  since: string
}

export interface RunsSlice {
  runs: Record<string, RunRecord>
  /** Counts `setRuns` calls, so a view can tell a snapshot re-read from a live event. */
  runSnapshots: number
  /** By workspace; empty until a server that pages its finished sessions has answered. */
  runsLeft: Record<string, RunsLeft>
  /** The server pages its finished sessions, so it also takes `query` and `ids`; one from before answers every session whatever is asked. */
  runsPaged: boolean
  /**
   * An event moved a session, or the finished subsessions under one, that
   * the store has not read between lists: only the server knows where each
   * now sits, so the lists are read again. `setRuns` clears it.
   */
  runsStale: boolean
  /** `history` is the answer's own, absent from a server that does not page; `archived` that of each first page of archived sessions read with it. */
  setRuns: (runs: Run[], history?: RunHistory[], archived?: RunHistory[]) => void
  /** Adds a later page of a list's rows: finished sessions, or with `archived` archived ones. */
  addRunPage: (runs: Run[], history: RunHistory[], archived: boolean) => void
  /** Adds the rows of any other `run.list` answer. `asked` are the sessions whose subsessions it paged. */
  addRuns: (runs: Run[], asked?: string[]) => void
  upsertRun: (run: Run) => void
  removeRun: (runID: string) => void
  /** Merges a verb's predicted fields; see "Actions" in docs/dashboard-frontend.md. */
  patchRun: (runID: string, fields: Partial<RunRecord>) => void
  /**
   * Runs with a predicted verb awaiting its answer, each held by that verb's
   * marker; `waiting` marks a slow verb past the deadline. See "Actions" in
   * docs/dashboard-frontend.md.
   */
  predicting: Record<string, PredictionMarker>
  /** Clearing leaves alone a lock another verb's marker holds. */
  setPredicting: (runID: string, marker: PredictionMarker, pending: boolean) => void
  /**
   * Runs a pending Delete took off screen, each with the record to put back
   * if the server refuses. A snapshot or event re-read cannot bring one back
   * meanwhile. See "Commands and the palette" in docs/dashboard-frontend.md.
   */
  deletingRuns: Record<string, RunRecord>
  /** Putting back leaves a run re-added since in place; `removeRun` drops the held record. */
  setDeleting: (runID: string, deleting: boolean) => void
  applyRunInput: (runID: string, requests: RunInputRequest[]) => void
  /** By session, the request its `attention.list` item shows and when that request opened, per viewer. */
  requestOpened: Record<string, RequestOpened>
  /** A session record has carried `needs_you_since` or `stalled`: this server dates requests. Until then it may be one older than both, and every surface keeps the ages it had before. */
  requestTimesSent: boolean
  setAttention: (items: AttentionItem[] | null) => void
  /** Ignores an event whose `status_seq` is not past the held one. */
  applyRunStatus: (runID: string, payload: RunStatusPayload, time: string) => void
  /** Ignores an event whose `status_seq` is not past the held one, as `applyRunStatus` does. */
  applyRunReview: (runID: string, payload: RunReviewPayload, time: string) => void
  /** Clears `outcome_unseen`: the owner has opened the run. */
  applyOutcomeSeen: (runID: string) => void
  /** Clears `finish_unopened`: a member has opened the run. */
  applyFinishOpened: (runID: string) => void
  applyLastCommit: (runID: string, commit: string, time: string) => void
  applyAgentEvent: (runID: string, payload: AgentPayload, time: string) => void
  applyRunTitle: (runID: string, title: string) => void
  applyRunModel: (runID: string, model: string) => void
  applyRunEffort: (runID: string, effort: string) => void
  applyRunProtected: (runID: string, isProtected: boolean) => void
  applyRunController: (runID: string, memberID: string, lastMemberID?: string) => void
  applyRunAccount: (runID: string, p: RunAccountPayload) => void
  applyRunArchived: (
    runID: string,
    archivedAt: string | null,
  ) => void
}

export const createRunsSlice: SliceCreator<RunsSlice> = (set) => ({
  requestOpened: {},
  requestTimesSent: false,
  setAttention: (items) => set((s) => ({
    requestTimesSent: s.requestTimesSent || (items ?? []).some((item) => item.stalled !== undefined),
    requestOpened: Object.fromEntries((items ?? []).flatMap((item) =>
      item.request && item.since ? [[item.run_id, { id: item.request.id, kind: item.request.kind, since: item.since }]] : [])),
  })),
  runs: {},
  runSnapshots: 0,
  runsLeft: {},
  runsPaged: false,
  runsStale: false,
  setRuns: (runs, history, archived = []) =>
    set((s) => {
      const records = Object.fromEntries(
        runs.filter((r) => !s.deletingRuns[r.id]).map((r) => [r.id, toRecord(r, s.runs[r.id])]),
      )
      countSubsessions(records, runs, [], true)
      const listed = (runID: string) => runID in records || runID in s.deletingRuns
      const viewerID = s.info?.member.id
      const left: Record<string, RunsLeft> = {}
      for (const h of history ?? []) left[h.workspace_id] = { ...runsLeft(h, records, viewerID), before: h.next_before, read: h.next_before === undefined, archivedRead: false }
      for (const h of archived) {
        const finished = left[h.workspace_id]
        left[h.workspace_id] = { before: finished?.before, read: finished?.read === true, ...runsLeft(h, records, viewerID), archivedBefore: h.next_before, archivedRead: true }
      }
      return {
        runs: records,
        requestTimesSent: s.requestTimesSent || runs.some(datesRequests),
        runsLeft: left,
        runsPaged: history !== undefined,
        runsStale: false,
        runSnapshots: s.runSnapshots + 1,
        terminalWriteIntents: pruneRuns(s.terminalWriteIntents, listed),
        terminalControlSessions: pruneRuns(s.terminalControlSessions, listed),
      }
    }),
  addRunPage: (runs, history, archived) =>
    set((s) => {
      const records = { ...s.runs }
      for (const run of runs) if (!s.deletingRuns[run.id]) records[run.id] = merged(run, s.runs[run.id])
      countSubsessions(records, runs, [], false)
      const left = { ...s.runsLeft }
      for (const h of history) {
        const previous = s.runsLeft[h.workspace_id]
        left[h.workspace_id] = {
          ...runsLeft(h, records, s.info?.member.id),
          before: archived ? previous?.before : h.next_before,
          archivedBefore: archived ? h.next_before : previous?.archivedBefore,
          read: !archived || previous?.read === true,
          archivedRead: archived || previous?.archivedRead === true,
        }
      }
      return { runs: records, runsLeft: left, requestTimesSent: s.requestTimesSent || runs.some(datesRequests) }
    }),
  addRuns: (runs, asked = []) =>
    set((s) => {
      const records = { ...s.runs }
      for (const run of runs) if (!s.deletingRuns[run.id]) records[run.id] = merged(run, s.runs[run.id])
      countSubsessions(records, runs, asked, false)
      const left = { ...s.runsLeft }
      for (const { id } of runs) {
        const run = records[id]
        const counted = run && left[run.workspace_id]
        // A finished session read outside its page was one the server counted and the store did not hold.
        if (counted && !s.runs[id] && isTerminal(run.status)) left[run.workspace_id] = { ...counted, ...fewer(counted, run, records, s.info?.member.id) }
      }
      return { runs: records, runsLeft: left, requestTimesSent: s.requestTimesSent || runs.some(datesRequests) }
    }),
  upsertRun: (run) =>
    set((s) => {
      if (s.deletingRuns[run.id]) return {}
      const current = s.runs[run.id]
      const next = merged(run, current)
      const runs = { ...s.runs, [run.id]: next }
      const requestTimesSent = s.requestTimesSent || datesRequests(run)
      const left = s.runsLeft[next.workspace_id]
      if (current || !left || !isTerminal(next.status)) return { runs, requestTimesSent }
      return { runs, requestTimesSent, runsLeft: { ...s.runsLeft, [next.workspace_id]: { ...left, ...fewer(left, next, runs, s.info?.member.id) } } }
    }),
  removeRun: (runID) =>
    set((s) => {
      const other = (id: string) => id !== runID
      const { [runID]: _, ...runViewMemory } = s.runViewMemory
      return {
        runViewMemory,
        ...tilesAfter(s, (layout) => closeRun(layout, runID)),
        savedRunViews: Object.fromEntries(Object.entries(s.savedRunViews).map(([who, { [runID]: __, ...views }]) => [who, views])),
        runs: pruneRuns(s.runs, other),
        deletingRuns: pruneRuns(s.deletingRuns, other),
        terminalWriteIntents: pruneRuns(s.terminalWriteIntents, other),
        terminalControlSessions: pruneRuns(s.terminalControlSessions, other),
      }
    }),
  patchRun: (runID, fields) =>
    set((s) => {
      const current = s.runs[runID]
      if (!current) return {}
      return { runs: { ...s.runs, [runID]: { ...current, ...fields } } }
    }),
  predicting: {},
  setPredicting: (runID, marker, pending) =>
    set((s) => {
      if (pending) return { predicting: { ...s.predicting, [runID]: marker } }
      return s.predicting[runID] === marker ? { predicting: pruneRuns(s.predicting, (id) => id !== runID) } : {}
    }),
  deletingRuns: {},
  setDeleting: (runID, deleting) =>
    set((s) => {
      const other = (id: string) => id !== runID
      if (deleting) {
        const current = s.runs[runID]
        return current ? { runs: pruneRuns(s.runs, other), deletingRuns: { ...s.deletingRuns, [runID]: current } } : {}
      }
      const held = s.deletingRuns[runID]
      if (!held) return {}
      return {
        runs: s.runs[runID] ? s.runs : { ...s.runs, [runID]: held },
        deletingRuns: pruneRuns(s.deletingRuns, other),
      }
    }),
  applyRunStatus: (runID, { to, reason, state, cause, stalled, wait, status_seq, outcome_unseen = false, finish_unopened = false, review = '', review_changed_at }, time) =>
    set((s) => {
      const current = s.runs[runID]
      if (!current || status_seq <= current.status_seq) return {}
      // The server moves `status_changed_at` on the same changes and no others.
      const changed = to !== current.status || (to === 'needs-attention' && reason !== current.reason)
      const timed = changed || current.stateChangedAtPredicted
      const next: RunRecord = {
        ...current,
        status: to,
        reason,
        state,
        cause,
        stalled,
        wait,
        status_seq,
        stateChangedAt: timed ? time : current.stateChangedAt,
        stateChangedAtEstimated: !timed && current.stateChangedAtEstimated,
        outcome_unseen,
        finish_unopened,
        review,
        review_changed_at: review_changed_at ?? (review === (current.review ?? '') ? current.review_changed_at : time),
      }
      delete next.stateChangedAtPredicted
      if (to !== current.status) delete next.toolActivity
      if (to === 'running' && (!next.started_at || isTerminal(current.status))) next.started_at = time
      if (isTerminal(to)) {
        next.finished_at = time
        next.pending_inputs = []
      }
      if (!isTerminal(to)) {
        next.finished_at = null
        delete next.container_retained_until
        delete next.cleanup_pending
        delete next.cleanup_error
      }
      return { runs: { ...s.runs, [runID]: next } }
    }),
  applyRunReview: (runID, { review, review_changed_at, status_seq }, time) =>
    set((s) => {
      const current = s.runs[runID]
      if (!current || status_seq <= current.status_seq) return {}
      return { runs: { ...s.runs, [runID]: { ...current, review, review_changed_at: review_changed_at ?? time, status_seq } } }
    }),
  applyOutcomeSeen: (runID) =>
    set((s) => {
      const current = s.runs[runID]
      if (!current?.outcome_unseen) return {}
      return { runs: { ...s.runs, [runID]: { ...current, outcome_unseen: false } } }
    }),
  applyFinishOpened: (runID) =>
    set((s) => {
      const current = s.runs[runID]
      if (!current?.finish_unopened) return {}
      return { runs: { ...s.runs, [runID]: { ...current, finish_unopened: false } } }
    }),

  applyRunInput: (runID, requests) =>
    set((s) => {
      const current = s.runs[runID]
      if (!current || isTerminal(current.status)) return {}
      const next: RunRecord = { ...current, pending_inputs: requests }
      const keys = (list: RunInputRequest[] | undefined) => (list ?? []).map(requestKey).sort().join('\n')
      if (keys(requests) === keys(current.pending_inputs)) return { runs: { ...s.runs, [runID]: next } }
      // A request that closed may open again: neither time held is its own until the server says so again.
      delete next.needs_you_since
      delete next.needsYouFor
      return { runs: { ...s.runs, [runID]: next }, requestOpened: pruneRuns(s.requestOpened, (id) => id !== runID) }
    }),

  applyLastCommit: (runID, commit, time) =>
    set((s) => {
      const current = s.runs[runID]
      if (!current) return {}
      return {
        runs: {
          ...s.runs,
          [runID]: { ...current, last_commit: commit, last_commit_at: time },
        },
      }
    }),

  applyAgentEvent: (runID, payload, time) =>
    set((s) => {
      const current = s.runs[runID]
      if (!current) return {}
      const toolActivity = nextActivity(current.toolActivity, payload, time)
      if (toolActivity === current.toolActivity) return {}
      return { runs: { ...s.runs, [runID]: { ...current, toolActivity } } }
    }),

  applyRunTitle: (runID, title) =>
    set((s) => {
      const current = s.runs[runID]
      if (!current || current.title === title) return {}
      return { runs: { ...s.runs, [runID]: { ...current, title } } }
    }),
  applyRunModel: (runID, model) =>
    set((s) => {
      const current = s.runs[runID]
      if (!current || current.model === model) return {}
      return { runs: { ...s.runs, [runID]: { ...current, model } } }
    }),
  applyRunEffort: (runID, effort) =>
    set((s) => {
      const current = s.runs[runID]
      if (!current || current.effort === effort) return {}
      return { runs: { ...s.runs, [runID]: { ...current, effort } } }
    }),
  applyRunProtected: (runID, isProtected) =>
    set((s) => {
      const current = s.runs[runID]
      if (!current || current.protected === isProtected) return {}
      return { runs: { ...s.runs, [runID]: { ...current, protected: isProtected } } }
    }),
  applyRunController: (runID, memberID, lastMemberID) =>
    set((s) => {
      const current = s.runs[runID]
      if (!current || (current.controller_member_id === memberID && current.last_controller_member_id === lastMemberID)) return {}
      return {
        runs: {
          ...s.runs,
          [runID]: { ...current, controller_member_id: memberID, last_controller_member_id: lastMemberID },
        },
      }
    }),
  applyRunAccount: (runID, p) =>
    set((s) => {
      const current = s.runs[runID]
      if (!current) return {}
      return {
        runs: {
          ...s.runs,
          [runID]: {
            ...current,
            account_member_id: p.account_member_id,
            requested_account_member_id: p.requested_account_member_id,
            account_login: p.login,
            account_login_name: p.login_name,
            account_login_per_use: p.per_use,
            accountSeq: current.status_seq,
          },
        },
      }
    }),
  applyRunArchived: (runID, archivedAt) =>
    set((s) => {
      const current = s.runs[runID]
      if (!current) return {}
      const next = {
        ...current,
        archived_at: archivedAt ?? undefined,
      }
      if (current.archived_at === next.archived_at) {
        return {}
      }
      return { runs: { ...s.runs, [runID]: next } }
    }),
})

/**
 * A finished run: completed or a final disposition. `finished_at` freezes here,
 * and it is the archive gate and every hide guard. Mirrors domain.RunStatus.Archivable.
 */
export function isTerminal(status: RunStatus): boolean {
  return (
    status === 'completed' ||
    status === 'merged' ||
    status === 'abandoned' ||
    status === 'failed' ||
    status === 'interrupted'
  )
}
