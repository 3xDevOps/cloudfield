import { dequal } from 'dequal'
import type { Tone } from '@/components/ui/status-dot'
import type { StateContext } from '@/lib/needs-you'
import { endedBadly, endedTurns, groupLabel, outcomeState, runLabel, stateTone, turnEnded, type PresentationState, type RunGroup } from '@/lib/status'
import type { Member } from '@/lib/types'
import { rootKey, runKey, runParents } from '@/routes/board/map-layout'
import type { TimeWindow } from '@/routes/board/lanes/axis'
import { runSegments, segmentTone, strongest, type Segment, type StatusChange, type Stretch } from '@/routes/board/lanes/segments'
import type { BoardCard } from '@/routes/board/selectors'
import type { LaneGroup } from '@/store/lanes'
import { agentLabel, agentState, type AgentIndex, type AgentState } from '@/store/subagents'

interface LaneBase {
  key: string
  /** The tree depth: sections are 1. */
  level: number
  parentKey?: string
}

export interface SectionLane extends LaneBase {
  kind: 'section'
  label: string
  count: number
  open: boolean
  /** Runs in this section that ended before the window. */
  before: number
  /** `before` is a lower bound: the server holds finished sessions of this section, with subsessions it has not counted, that were not read. */
  beforeAtLeast: boolean
  member?: Member
}

/** Finished sessions folded into one lane. */
export interface SummaryLane extends LaneBase {
  kind: 'summary'
  label: string
  strip: Stretch[]
  open: boolean
  /** The disclosure the lane toggles: its own, or the folded section it stands for. */
  fold: string
}

export interface FamilyLane extends LaneBase {
  kind: 'family'
  title: string
  detail: string
  open: boolean
  parentID: string
  strip: Stretch[]
  /** The parent run's bar, drawn while the family is folded. */
  segments: Segment[]
  outcome?: PresentationState
}

export interface RunLane extends LaneBase {
  kind: 'run'
  card: BoardCard
  title: string
  segments: Segment[]
  /** Set once the run ended, from its status: the viewer's state can read Finished: review instead. */
  outcome?: PresentationState
  start: number
  end: number
  /** Undefined when the run has no subagent sub-lanes to offer. */
  agentsOpen?: boolean
}

export interface AgentLane extends LaneBase {
  kind: 'agent'
  runID: string
  agentID: string
  label: string
  state: AgentState
  /** Unknown when the launch is older than the items read. */
  start?: number
  end: number
}

export interface NoteLane extends LaneBase {
  kind: 'note'
  runID: string
  text: string
  retry: boolean
}

export type Lane = SectionLane | SummaryLane | FamilyLane | RunLane | AgentLane | NoteLane

export type AgentLoad =
  | { status: 'loading' }
  | { status: 'error'; error: string }
  /** `partial` when the index came from one history page rather than the whole live session. */
  | { status: 'ready'; index: AgentIndex; partial: boolean }

export interface LanesInput {
  cards: BoardCard[]
  ctx: StateContext
  changes: Map<string, StatusChange[]>
  /** The time before which a workspace's history was not read. */
  floor: (workspaceID: string) => number
  window: TimeWindow
  now: number
  group: LaneGroup
  /** Disclosure choices by lane key; absent keys take their default. */
  open: ReadonlyMap<string, boolean>
  /** Run ids whose subagents are shown, with what is loaded for them. */
  agents: Readonly<Record<string, AgentLoad>>
  /** Enhanced runs can show subagents. */
  canShowAgents: (card: BoardCard) => boolean
  archived: boolean
  /** Finished sessions draw no lane at all. */
  hideFinished: boolean
  /** Finished rows in scope the server holds and `cards` leave out, and the viewer's own among them: each ended before any window read so far. */
  unread: { rows: number; mine: number }
}

export interface LanesModel {
  lanes: Lane[]
  /** The lane each run is drawn on: its own, or the folded family or section that holds it. */
  drawn: Map<string, string>
  /** Runs whose bars reach into the window and draw, folded or not. */
  inWindow: number
  /** Finished runs in the window that `hideFinished` leaves out. */
  hidden: number
}

const sectionOrder: RunGroup[] = ['needs-you', 'review', 'working', 'finished']
const groupRank = Object.fromEntries(sectionOrder.map((group, i) => [group, i])) as Record<RunGroup, number>
const familyChildrenOpen = 8
const agentDepth = 4

interface Unit {
  key: string
  root: BoardCard
  members: RunLane[]
  group: RunGroup
}

const parse = (iso: string | null | undefined) => (iso ? Date.parse(iso) : undefined)

function runLane(card: BoardCard, input: LanesInput): RunLane {
  const { run } = card
  const outcome = outcomeState(run.status)
  const start = Date.parse(run.created_at)
  return {
    kind: 'run',
    key: `run:${run.workspace_id}:${run.id}`,
    level: 2,
    card,
    title: runLabel(run),
    segments: runSegments({
      run,
      shown: card.state,
      since: card.since,
      changes: input.changes.get(run.id) ?? [],
      now: input.now,
      floor: input.floor(run.workspace_id),
    }),
    outcome,
    start,
    end: Math.max(start, parse(run.finished_at) ?? input.now),
  }
}

function units(input: LanesInput): Unit[] {
  const parents = runParents(input.cards)
  const byKey = new Map(input.cards.map((card) => [runKey(card), card]))
  const families = new Map<BoardCard, RunLane[]>()
  const out: Unit[] = []
  for (const card of input.cards) {
    const root = byKey.get(rootKey(runKey(card), parents))!
    const lane = runLane(card, input)
    if (root === card) out.push({ key: lane.key, root: card, members: [lane], group: card.group })
    else families.set(root, [...(families.get(root) ?? []), lane])
  }
  for (const unit of out) {
    const children = families.get(unit.root)
    if (!children) continue
    children.sort((a, b) => a.start - b.start || a.key.localeCompare(b.key))
    unit.members.push(...children)
    unit.group = bestGroup(unit.members)
  }
  return out
}

const bestGroup = (members: RunLane[]) =>
  members.reduce<RunGroup>((best, lane) => (groupRank[lane.card.group] < groupRank[best] ? lane.card.group : best), 'finished')

const latest = (lanes: RunLane[], pick: (lane: RunLane) => number) => Math.max(...lanes.map(pick))

/** Needs you: oldest wait first. Working and review: newest start first. Finished: failed first, then the latest end. */
function unitOrder(a: Unit, b: Unit): number {
  if (a.group !== b.group) return groupRank[a.group] - groupRank[b.group]
  const by = (x: number, y: number) => x - y
  switch (a.group) {
    case 'needs-you': {
      const wait = (unit: Unit) => unit.members.filter((lane) => lane.card.group === 'needs-you').map((lane) => lane.card.waitingSince).sort()[0] ?? ''
      return wait(a).localeCompare(wait(b)) || a.key.localeCompare(b.key)
    }
    case 'finished':
      return Number(endedBadly(b.root.state)) - Number(endedBadly(a.root.state)) || by(latest(b.members, (l) => l.end), latest(a.members, (l) => l.end)) || a.key.localeCompare(b.key)
    default:
      return by(latest(b.members, (l) => l.start), latest(a.members, (l) => l.start)) || a.key.localeCompare(b.key)
  }
}

const reaches = (lane: RunLane, window: TimeWindow) => lane.end >= window.start && lane.start <= window.end

/** Every tone ranks, so each child run in the window shows on the strip. */
const familyRank: Record<Tone, number> = {
  'needs-you': 8,
  failed: 7,
  interrupted: 7,
  'wait-fault': 7,
  working: 6,
  review: 5,
  paused: 4,
  waiting: 3,
  'wait-unknown': 3,
  ended: 3,
  disconnected: 3,
  neutral: 3,
  done: 2,
  held: 1.5,
  closed: 1,
}
const outcomeRank: Partial<Record<Tone, number>> = { failed: 5, ended: 4, done: 3, held: 2, closed: 1 }

/** `least` widens short stretches so a brief failure still wins its pixels on the strip. */
function tonesOf(lane: RunLane, least: number): Stretch[] {
  return lane.segments.flatMap((segment) => {
    const tone = segmentTone(segment.state, lane.outcome)
    return tone === 'starting' || tone === 'unloaded' ? [] : [{ start: segment.start, end: Math.max(segment.end, segment.start + least), tone }]
  })
}

function childCounts(members: RunLane[]): string {
  const counts = { working: 0, needsYou: 0, ended: 0, done: 0, failed: 0 }
  for (const lane of members) {
    const { card } = lane
    if (card.group === 'needs-you') counts.needsYou++
    else if (card.group === 'working') counts.working++
    else if (turnEnded(card)) counts.ended++
    else if (endedBadly(card.state)) counts.failed++
    else counts.done++
  }
  return [
    counts.needsYou > 0 && `${counts.needsYou} needs you`,
    counts.working > 0 && `${counts.working} working`,
    counts.ended > 0 && endedTurns(counts.ended),
    counts.done > 0 && `${counts.done} finished`,
    counts.failed > 0 && `${counts.failed} failed`,
  ].filter(Boolean).join(' / ')
}

function agentLanes(run: RunLane, load: AgentLoad, now: number): Lane[] {
  const runID = run.card.run.id
  const note = (text: string, retry = false): NoteLane => ({ kind: 'note', key: `${run.key}:note`, level: run.level + 1, parentKey: run.key, runID, text, retry })
  if (load.status === 'loading') return [note('Loading agents…')]
  if (load.status === 'error') return [note(`Agents: ${load.error}`, true)]
  const { agents, roots } = load.index
  if (roots.length === 0) return [note(load.partial ? 'No subagents in the newest 1000 conversation items.' : 'No subagents.')]
  const out: Lane[] = []
  const count = (id: string): number => agents[id].children.reduce((n, child) => n + 1 + count(child), 0)
  const walk = (id: string, depth: number, parentKey: string) => {
    const agent = agents[id]
    if (!agent) return
    const key = `${run.key}:agent:${id}`
    const state = agentState(agent)
    out.push({
      kind: 'agent',
      key,
      level: run.level + depth,
      parentKey,
      runID,
      agentID: id,
      label: agentLabel(agent),
      state,
      start: parse(agent.startedAt),
      end: parse(agent.settledAt) ?? (state === 'running' ? now : parse(agent.turnEndedAt) ?? now),
    })
    if (depth === agentDepth && agent.children.length > 0) {
      out.push({ kind: 'note', key: `${key}:nested`, level: run.level + depth + 1, parentKey: key, runID, text: `Nested tree / ${count(id)} agents`, retry: false })
      return
    }
    for (const child of agent.children) walk(child, depth + 1, key)
  }
  for (const root of roots) walk(root, 1, run.key)
  return out
}

const isFinished = (lane: RunLane) => lane.card.group === 'finished'

function summaryOf(members: RunLane[], label: string, least: number): Pick<SummaryLane, 'label' | 'strip'> {
  let failed = 0, ended = 0
  for (const { card } of members) {
    if (endedBadly(card.state)) failed++
    else if (turnEnded(card)) ended++
  }
  const rest = members.length - failed - ended
  return {
    label: [ended > 0 && endedTurns(ended), rest > 0 && `${rest} ${label}`, failed > 0 && `${failed} failed`].filter(Boolean).join(' / '),
    strip: strongest(members.map((lane) => ({ start: lane.start, end: Math.max(lane.end, lane.start + least), tone: lane.outcome ? segmentTone('running', lane.outcome) as Tone : stateTone[lane.card.state] })), outcomeRank),
  }
}

function ownerKey(unit: Unit): string {
  return unit.root.run.member_id
}

/** Flattens runs into sections of lanes; see docs/dashboard-frontend.md, Lanes. */
export function buildLanes(input: LanesInput): LanesModel {
  const { window, open, ctx, hideFinished } = input
  const least = (window.end - window.start) / 300
  const all = units(input).sort(unitOrder)
  // The rows the server left out are finished ones, so the switch hides them too.
  const unread = hideFinished ? { rows: 0, mine: 0 } : input.unread
  const sections = new Map<string, { label: string; member?: Member; units: Unit[]; before: number; atLeast: boolean; finished: boolean }>()
  const sectionKeys: string[] = []
  if (input.group === 'status') {
    for (const group of sectionOrder) {
      const finished = group === 'finished'
      if (finished && hideFinished) continue
      sections.set(group, {
        label: finished && input.archived ? 'Archived' : groupLabel[group], units: [], finished,
        before: finished ? unread.rows : 0, atLeast: finished && unread.rows > 0,
      })
      sectionKeys.push(group)
    }
  } else {
    const viewer = unread.mine > 0 && ctx.viewerID ? [ctx.viewerID] : []
    const owners = [...new Set([...all.filter((unit) => !hideFinished || unit.group !== 'finished').map(ownerKey), ...viewer])]
    const name = (id: string) => ctx.members[id]?.display_name ?? id
    owners.sort((a, b) => Number(b === ctx.viewerID) - Number(a === ctx.viewerID) || name(a).localeCompare(name(b)))
    for (const id of owners) {
      const own = id === ctx.viewerID
      sections.set(id, {
        label: own ? `${name(id)} (you)` : name(id), member: ctx.members[id], units: [], finished: false,
        // Rows the server left out are counted as the viewer's or not, never by which teammate owns them.
        before: own ? unread.mine : 0, atLeast: own ? unread.mine > 0 : unread.rows > unread.mine,
      })
      sectionKeys.push(id)
    }
  }
  let inWindow = 0
  let hidden = 0
  for (const unit of all) {
    // A live session heads its family even once it ended; its finished subsessions go.
    const kept = hideFinished ? unit.members.filter((lane, i) => (i === 0 && unit.group !== 'finished') || !isFinished(lane)) : unit.members
    hidden += unit.members.filter((lane) => !kept.includes(lane) && reaches(lane, window)).length
    if (kept.length === 0) continue
    const section = sections.get(input.group === 'status' ? unit.group : ownerKey(unit))!
    const reached = kept.filter((lane) => reaches(lane, window))
    // Kept only to head its family: alone in the window, an ended parent is finished like any other.
    const shown = hideFinished && reached.every(isFinished) ? [] : reached
    hidden += reached.length - shown.length
    section.before += kept.filter((lane) => lane.end < window.start).length + (hideFinished ? 0 : unit.root.run.subsessionsLeft?.finished ?? 0)
    inWindow += shown.length
    if (shown.length > 0) section.units.push({ ...unit, members: shown })
  }

  const lanes: Lane[] = []
  const drawn = new Map<string, string>()
  const withAgents = (lane: RunLane): Lane[] => {
    const load = input.agents[lane.card.run.id]
    const offer = input.canShowAgents(lane.card)
    const shown = { ...lane, agentsOpen: offer || load ? load !== undefined : undefined }
    drawn.set(lane.card.run.id, lane.key)
    return load ? [shown, ...agentLanes(shown, load, input.now)] : [shown]
  }
  const push = (lane: RunLane, level: number, parentKey: string) => lanes.push(...withAgents({ ...lane, level, parentKey }))
  /** Finished runs fold into one lane that opens on `list`. */
  const fold = (members: RunLane[], key: string, level: number, parentKey: string, list: () => void) => {
    if (members.length === 0) return
    const foldOpen = open.get(key) ?? false
    lanes.push({ kind: 'summary', key, level, parentKey, open: foldOpen, fold: key, ...summaryOf(members, 'finished', least) })
    if (foldOpen) list()
    else for (const lane of members) drawn.set(lane.card.run.id, key)
  }
  const unitLanes = (unit: Unit, level: number, parentKey: string) => {
    const [parent, ...children] = unit.members
    if (children.length === 0 || parent.card !== unit.root) {
      const listed = unit.group === 'finished' ? unit.members : unit.members.filter((lane) => !isFinished(lane) || lane.card === unit.root)
      const loose = unit.members.filter((lane) => !listed.includes(lane))
      for (const lane of listed) push(lane, level, parentKey)
      // The family's own key, so the choice holds while its parent is out of the window.
      const looseKey = `family:${unit.key}:finished`
      fold(loose, looseKey, level, parentKey, () => { for (const lane of loose) push(lane, level + 1, looseKey) })
      return
    }
    const familyKey = `family:${unit.key}`
    // A finished session folds as a whole; a live one folds its finished subsessions.
    const settled = unit.group === 'finished' ? [] : children.filter(isFinished)
    const listed = children.filter((lane) => !settled.includes(lane))
    const needs = unit.members.filter((lane) => lane.card.group === 'needs-you')
    const familyOpen = open.get(familyKey) ?? ((!parent.outcome && listed.length <= familyChildrenOpen) || needs.some((lane) => lane !== parent))
    lanes.push({
      kind: 'family',
      key: familyKey,
      level,
      parentKey,
      title: parent.title,
      detail: [`${children.length} ${children.length === 1 ? 'subsession' : 'subsessions'}`, childCounts(children)].join(' / '),
      open: familyOpen,
      parentID: parent.card.run.id,
      strip: strongest(children.flatMap((lane) => tonesOf(lane, least)), familyRank),
      segments: parent.segments,
      outcome: parent.outcome,
    })
    drawn.set(parent.card.run.id, familyKey)
    for (const lane of children) drawn.set(lane.card.run.id, familyKey)
    if (!familyOpen) {
      for (const lane of unit.members.filter((lane) => needs.includes(lane) || lane.card.group === 'review')) push(lane, level + 1, familyKey)
      return
    }
    for (const lane of [parent, ...listed]) push(lane, level + 1, familyKey)
    const settledKey = `${familyKey}:finished`
    fold(settled, settledKey, level + 1, familyKey, () => { for (const lane of settled) push(lane, level + 2, settledKey) })
  }
  for (const id of sectionKeys) {
    const section = sections.get(id)!
    if (section.units.length === 0 && section.before === 0) continue
    const key = `section:${id}`
    const count = section.units.reduce((n, unit) => n + unit.members.length, 0)
    const sectionOpen = open.get(key) ?? !section.finished
    // Like the sidebar and the board, a session counts with its subsessions as one.
    lanes.push({ kind: 'section', key, level: 1, label: section.label, count: section.units.length, open: sectionOpen, before: section.before, beforeAtLeast: section.atLeast, member: section.member })
    if (!sectionOpen) {
      if (section.finished && count > 0) {
        const members = section.units.flatMap((unit) => unit.members)
        const summary = `${key}:summary`
        for (const lane of members) drawn.set(lane.card.run.id, summary)
        lanes.push({ kind: 'summary', key: summary, level: 2, parentKey: key, open: false, fold: key, ...summaryOf(members, section.label.toLowerCase(), least) })
      }
      // An owner's folded section still lists the sessions that need you.
      if (input.group === 'owner') {
        for (const unit of section.units) for (const lane of unit.members) if (lane.card.group === 'needs-you') push(lane, 2, key)
      }
      continue
    }
    const done = input.group === 'owner' ? section.units.filter((unit) => unit.group === 'finished') : []
    for (const unit of section.units) if (!done.includes(unit)) unitLanes(unit, 2, key)
    const doneKey = `${key}:finished`
    fold(done.flatMap((unit) => unit.members), doneKey, 2, key, () => { for (const unit of done) unitLanes(unit, 3, doneKey) })
  }
  return { lanes, drawn, inWindow, hidden }
}

/** Keeps unchanged lanes, and the whole model when nothing changed, so memoized rows and edges skip the render. */
export function reuseLanes(next: LanesModel, previous: LanesModel | null): LanesModel {
  if (!previous) return next
  const old = new Map(previous.lanes.map((lane) => [lane.key, lane]))
  let same = next.lanes.length === previous.lanes.length
  const lanes = next.lanes.map((lane, i) => {
    const was = old.get(lane.key)
    const kept = was && dequal(was, lane) ? was : lane
    if (kept !== previous.lanes[i]) same = false
    return kept
  })
  const drawn = dequal(previous.drawn, next.drawn) ? previous.drawn : next.drawn
  if (same && drawn === previous.drawn && next.inWindow === previous.inWindow && next.hidden === previous.hidden) return previous
  return { lanes: same ? previous.lanes : lanes, drawn, inWindow: next.inWindow, hidden: next.hidden }
}

export interface LaneMetrics {
  lane: number
  bar: number
  section: number
  sub: number
}

export const fineMetrics: LaneMetrics = { lane: 36, bar: 24, section: 28, sub: 28 }
export const coarseMetrics: LaneMetrics = { lane: 44, bar: 32, section: 44, sub: 36 }

export function laneHeight(lane: Lane, metrics: LaneMetrics): number {
  if (lane.kind === 'section') return metrics.section
  if (lane.kind === 'agent' || lane.kind === 'note') return metrics.sub
  return metrics.lane
}

/** Each lane's top, from fixed heights, so edges and windowing never measure the DOM. */
export function layoutLanes(lanes: Lane[], metrics: LaneMetrics): { top: Map<string, number>; height: number } {
  const top = new Map<string, number>()
  let y = 0
  for (const lane of lanes) {
    top.set(lane.key, y)
    y += laneHeight(lane, metrics)
  }
  return { top, height: y }
}
