import { useEffect, useMemo, useState } from 'react'
import { create } from 'zustand'
import { api, ApiError, codeMethodNotFound } from '@/lib/api'
import { message } from '@/lib/format'
import { edgeNotice, type EdgeNeed, keptCheckout, needsYouConditions } from '@/lib/needs-you'
import { groupLabel } from '@/lib/status'
import type { AttentionItem, AttentionMention } from '@/lib/types'
import { sameIdentity, useStore } from '@/store'
import { queuedSteers } from '@/store/collaboration'
import { useCapability, useIsSuperAdmin } from '@/store/hooks'
import { useHeldRuns } from '@/store/run-history'
import { isTerminal } from '@/store/runs'
import { byChange, type RunTree, type SidebarGroup } from '@/store/selectors'

interface Attention {
  items: AttentionItem[] | null
  /** Questions of the viewer's sessions, live or ended, that went ahead on their default (`defaulted` of attention.list). */
  defaulted?: AttentionItem[]
  /** The viewer's unseen mentions as last read, oldest first; `useMentions` leaves out those marked seen here. */
  mentions: AttentionMention[]
  /**
   * The messages whose mentions were marked seen here, unless the server refused. Nothing makes a mention unseen again,
   * so a read that started before the mark and answers after it brings none back.
   */
  seen: ReadonlySet<string>
  /** Why a mention could not be marked seen, by message ID. */
  mentionErrors: Record<string, string>
  /** Server time at the start of the read these items came from (`read_at`), and the visit cutoff it sent. */
  readAt?: string
  readCutoff?: Cutoff
  error?: string
  /** The gateway answered method-not-found: a gateway that advertises every method may still lack this one. */
  unsupported?: boolean
}

const noMentions: Pick<Attention, 'mentions' | 'seen' | 'mentionErrors'> = { mentions: [], seen: new Set(), mentionErrors: {} }

export const useAttention = create<Attention>(() => ({ items: null, ...noMentions }))

useStore.subscribe((state, previous) => {
  if (state.identityKey !== previous.identityKey) useAttention.setState({ items: null, ...noMentions, defaulted: undefined, readAt: undefined, readCutoff: undefined, error: undefined, unsupported: false })
  // A reconnect may reach an upgraded server, so it asks for the list again.
  else if (state.connection !== previous.connection && state.connection === 'live') useAttention.setState({ unsupported: false })
})

useAttention.subscribe((state, previous) => {
  if (state.items === previous.items) return
  useStore.getState().setEndedItems(state.items && Object.fromEntries(state.items.filter((item) => item.kind === 'ended').map((item) => [item.run_id, item.reason])))
  useStore.getState().setKeptItems(state.items && Object.fromEntries(state.items.filter((item) => item.kind === 'checkout-kept').map((item) => [item.run_id, item.reason])))
  // The server lists a session's questions oldest first: the first one's words stand for them.
  useStore.getState().setAskItems(state.items && Object.fromEntries(state.items.filter((item) => item.kind === 'ask').reverse().map((item) => [item.run_id, { reason: item.reason, question: item.question!.id }])))
})

const unseen = ({ mentions, seen }: Pick<Attention, 'mentions' | 'seen'>) => mentions.filter((mention) => !seen.has(mention.message_id))

useAttention.subscribe((state, previous) => {
  if (state.mentions === previous.mentions && state.seen === previous.seen) return
  const count = unseen(state).length
  if (count !== useStore.getState().mentionCount) useStore.getState().setMentionCount(count)
})

/** The mentions that wait for the viewer, oldest first. */
export function useMentions(): AttentionMention[] {
  const mentions = useAttention((s) => s.mentions)
  const seen = useAttention((s) => s.seen)
  return useMemo(() => unseen({ mentions, seen }), [mentions, seen])
}

/** The most messages one run.room.mention_seen takes. */
const mostSeen = 100

/** Marks the viewer's mentions in these messages seen: they leave every surface at once, and one the server refused comes back with its error. */
export async function markMentionsSeen(messageIDs: string[]): Promise<void> {
  const ids = messageIDs.filter((id) => !useAttention.getState().seen.has(id))
  if (ids.length === 0) return
  if (ids.length > mostSeen) return void (await Promise.all([markMentionsSeen(ids.slice(0, mostSeen)), markMentionsSeen(ids.slice(mostSeen))]))
  const same = sameIdentity()
  const without = (errors: Record<string, string>) => Object.fromEntries(Object.entries(errors).filter(([id]) => !ids.includes(id)))
  useAttention.setState((s) => ({ seen: new Set([...s.seen, ...ids]), mentionErrors: without(s.mentionErrors) }))
  try {
    await api.runRoomMentionSeen({ message_ids: ids })
  } catch (err) {
    if (!same()) return
    useAttention.setState((s) => ({
      seen: new Set([...s.seen].filter((id) => !ids.includes(id))),
      mentionErrors: { ...s.mentionErrors, ...Object.fromEntries(ids.map((id) => [id, message(err)])) },
    }))
  }
}

/** Opens the session at a message that mentions the viewer; one in the chat clears the panels that cover it. */
export function openMention({ run_id, message_id, kind }: Pick<AttentionMention, 'run_id' | 'message_id' | 'kind'>) {
  const chat = kind === 'steer_request' && { view: 'session', focus: 'view' }
  useStore.getState().navigate('run', { runId: run_id, ...chat, message: message_id, kind }, { remember: false })
}

const rank = (item: AttentionItem) => {
  const index = needsYouConditions.findIndex((condition) => condition.id === item.kind)
  return index === -1 ? needsYouConditions.length : index
}

/** What asks something of the viewer, requests first and failures last; the server lists oldest first within a kind. */
export function asking(items: AttentionItem[]): AttentionItem[] {
  return items.filter((item) => item.kind !== 'ready').sort((a, b) => rank(a) - rank(b))
}

/** Kept per member, so a shared browser holds no other member's time. */
const lookedKey = (member: string) => `cloudfield.needs-you.looked.${member}`

function readLooked(member: string): string | undefined {
  try {
    const looked = localStorage.getItem(lookedKey(member))
    return looked && !Number.isNaN(Date.parse(looked)) ? looked : undefined
  } catch {
    return undefined
  }
}

/** A Needs you visit's cutoff: whose look it is, and the time attention.list lists defaults after (`defaulted_since`); unset, the server's last day. */
interface Cutoff {
  member: string
  since?: string
}

/** The cutoff of the visit on screen; unset with none, or before the member is known. */
let cutoff: Cutoff | undefined

/**
 * When the viewer last saw Needs you read on this device, in server time, absent for never; kept for this
 * visit while the list reads the defaults after it, however long ago that was. A phone may show the page
 * before it knows the member, so the visit starts once it does.
 */
export function useLastLooked(member: string | undefined): string | undefined {
  const [visit, setVisit] = useState(() => ({ member, looked: member ? readLooked(member) : undefined }))
  let current = visit
  if (visit.member !== member) {
    current = { member, looked: member ? readLooked(member) : undefined }
    setVisit(current)
  }
  const { looked } = current
  useEffect(() => {
    if (!member) return
    cutoff = { member, since: looked }
    void refreshAttention()
    return () => {
      cutoff = undefined
    }
  }, [member, looked])
  return looked
}

/**
 * Records a successful read this visit showed as seen up to its start (`read_at`), with or without a default in it.
 * Only a read sent with this member's visit cutoff counts: one without it lists the server's last day, not all since.
 */
export function useMarkLooked(member: string | undefined, looked: string | undefined) {
  const readAt = useAttention((s) => (s.readCutoff && s.readCutoff.member === member && s.readCutoff.since === looked ? s.readAt : undefined))
  useEffect(() => {
    if (!member || !readAt) return
    const stored = readLooked(member)
    if (stored && Date.parse(stored) >= Date.parse(readAt)) return
    try {
      localStorage.setItem(lookedKey(member), readAt)
    } catch {
      // Without storage every visit lists the last day's.
    }
  }, [member, readAt])
}

/** Went ahead on their default: the questions that took their default after `looked`. */
export function wentAhead(defaulted: AttentionItem[] | undefined, looked: string | undefined): AttentionItem[] {
  const after = looked ? Date.parse(looked) : -Infinity
  return (defaulted ?? []).filter((item) => item.since !== undefined && Date.parse(item.since) > after)
}

/** Finished: review the result. Passive, so it never counts toward the badge. */
export function finished(items: AttentionItem[]): AttentionItem[] {
  return items.filter((item) => item.kind === 'ready')
}

/** Merge proposals to the viewer: not sessions, so not in attention.list. */
export function useAccountNeeds() {
  const proposals = useStore((s) => s.mergeProposals)
  const viewer = useStore((s) => s.info?.member.id)
  const merges = useMemo(() => proposals.filter((proposal) => proposal.minted_id === viewer), [proposals, viewer])
  return { merges }
}

/** The server's edge address is retiring or retired, for super admins, who move the server on its host.
 * A standing notice, not a request, so it is not counted in the badge. */
export function useEdgeNeed(): EdgeNeed | undefined {
  const edge = useStore((s) => s.edge)
  const superAdmin = useIsSuperAdmin()
  return useMemo(() => (superAdmin ? edgeNotice(edge) : undefined), [edge, superAdmin])
}

/** The badge: what asks the viewer in a session, plus merges and mentions, as the session list counts them. */
export function useAskingCount(): number {
  const { merges } = useAccountNeeds()
  return useAttention((s) => (s.items ? asking(s.items).length : 0)) + merges.length + useMentions().length
}

/** The viewer's Assistant cards that wait: not sessions, so the session groups do not count them. */
export function useWaitingCards(): number {
  return useAttention((s) => s.items?.filter((item) => item.kind === 'assistant_card').length ?? 0)
}

/** What asks the viewer in a session: an Assistant card is in no session. */
const sessionAsks = (items: AttentionItem[]) => asking(items).filter((item) => item.kind !== 'assistant_card')

/** Per workspace, what asks the viewer in a session; null until the list loads. */
export function askingByWorkspace(items: AttentionItem[] | null): Record<string, number> | undefined {
  if (!items) return undefined
  const counts: Record<string, number> = {}
  for (const item of sessionAsks(items)) counts[item.workspace_id] = (counts[item.workspace_id] ?? 0) + 1
  return counts
}

/**
 * The session list's groups in the server's terms, so a phone shows one Needs you count: requests
 * in the server's order under Needs you, and a session the server lists as finished under review.
 * A session only this dashboard thinks needs the viewer stays listed, last, but is not counted.
 * `accountNeeds` (merges and mentions) keeps the group and its count, as sidebarGroups does.
 */
export function byAttention(groups: SidebarGroup[], items: AttentionItem[] | null, accountNeeds: number): SidebarGroup[] {
  if (!items) return groups
  const asks = sessionAsks(items)
  const order = new Map(asks.map((item, index) => [item.run_id, index]))
  const asked = (tree: RunTree) => [tree, ...tree.children].some((row) => order.has(row.run.id))
  // A session the server lists as asking joins Needs you from whichever group the dashboard put it in.
  const pulled = groups.filter((group) => group.key !== 'needs-you').flatMap((group) => group.runs.filter(asked))
  const found = groups.find((group) => group.key === 'needs-you')
  if (!found && pulled.length === 0 && accountNeeds === 0) return groups
  const needs: SidebarGroup = { ...(found ?? { key: 'needs-you', label: groupLabel['needs-you'], count: 0 }), runs: [...(found?.runs ?? []), ...pulled] }
  const rest = groups
    .filter((group) => group.key !== 'needs-you' && group.key !== 'review')
    .map((group) => ({ ...group, runs: group.runs.filter((tree) => !asked(tree)) }))
    .map((group) => ({ ...group, count: group.runs.length }))
    .filter((group) => group.runs.length > 0)
  const done = new Set(finished(items).map((item) => item.run_id))
  const at = (tree: RunTree) => Math.min(...[tree, ...tree.children].map((row) => order.get(row.run.id) ?? Number.MAX_SAFE_INTEGER))
  // A family moves when nothing in it asks and some member, the root or a subsession, is finished.
  const moved = needs.runs.filter((tree) => {
    const rows = [tree, ...tree.children]
    return rows.every((row) => !order.has(row.run.id)) && rows.some((row) => done.has(row.run.id))
  })
  const kept = needs.runs.filter((tree) => !moved.includes(tree)).sort((a, b) => at(a) - at(b))
  const review = groups.find((group) => group.key === 'review')
  const reviewRuns = [...moved, ...(review?.runs.filter((tree) => !asked(tree)) ?? [])].sort(byChange)
  return [
    ...(kept.length > 0 || accountNeeds > 0 ? [{ ...needs, runs: kept, count: asks.length + accountNeeds }] : []),
    ...(reviewRuns.length > 0 ? [{ key: 'review' as const, label: groupLabel.review, runs: reviewRuns, count: reviewRuns.length }] : []),
    ...rest,
  ]
}

/** A stalled read must not hold every later refresh behind it. */
const readTimeoutMs = 15_000

let fetches = 0
let inFlight: Promise<boolean> | null = null
let again = false

/** True when this read's items are the ones the page now shows. */
async function read(): Promise<boolean> {
  const attempt = ++fetches
  const same = sameIdentity()
  const current = () => attempt === fetches && same()
  const used = cutoff
  try {
    const { items, defaulted, mentions = [], read_at: readAt } = await Promise.race([
      api.attentionList(used?.since ? { defaulted_since: used.since } : {}),
      new Promise<never>((_, reject) => setTimeout(() => reject(new Error(`attention.list: no answer in ${readTimeoutMs / 1000}s`)), readTimeoutMs)),
    ])
    if (!current()) return false
    useAttention.setState({ items, defaulted, mentions, readAt, readCutoff: used, error: undefined })
    return true
  } catch (err) {
    if (!current()) return false
    if (err instanceof ApiError && err.code === codeMethodNotFound) useAttention.setState({ unsupported: true })
    else useAttention.setState({ error: message(err) })
    return false
  }
}

/** One read at a time; a call during a read asks for one more after it. */
export function refreshAttention(): Promise<boolean> {
  if (inFlight) {
    again = true
    return inFlight
  }
  inFlight = read().finally(() => {
    inFlight = null
    if (again) {
      again = false
      void refreshAttention()
    }
  })
  return inFlight
}

/** One list read whose result goes only to its caller: it neither takes nor waits for the shared read, and writes nothing. */
export async function readOnce(): Promise<{ items: AttentionItem[]; defaulted?: AttentionItem[] } | undefined> {
  try {
    const { items, defaulted } = await api.attentionList(cutoff?.since ? { defaulted_since: cutoff.since } : {})
    return { items, defaulted }
  } catch {
    return undefined
  }
}

/** Whether a read that starts after this call succeeds: one already in flight began before it and does not count. */
export async function freshAttention(): Promise<boolean> {
  while (inFlight) await inFlight
  return refreshAttention()
}

// Every field the server's Needs you rows read: status_seq moves with status, state and reason;
// requests, outcome flags, pause, owner, room messages (opened here or not) and their decisions,
// review, control, whether a finished one was opened, whether the server keeps its checkout,
// which refusal stopped its diff and whether its end started move apart from it. A listed session
// the store does not hold changes only by its events, and a pull request changes an ended
// session's words. A reconnect retries a failed read.
const changeKey = (s: ReturnType<typeof useStore.getState>) => {
  let key = `${s.identityKey}|${s.connection}|${s.roomEvents}|${s.questionEvents}|${s.cardEvents}|${s.mentionEvents}|${s.accessChanges}`
  for (const item of useAttention.getState().items ?? []) key += `|${item.run_id}:${s.openedSeq[item.run_id]}:${s.prSeq[item.run_id]}`
  for (const run of Object.values(s.runs)) {
    const messages = s.roomMessages[run.id]
    key += `|${run.id}:${run.member_id}:${run.status_seq}:${run.state}:${run.review}:${run.outcome_unseen}:${run.unanswered_questions}:${run.controller_member_id}:${run.archived_at}:${run.finish_unopened}:${run.open_subsessions}:${s.pausedRuns[run.id] ?? run.paused}`
    key += `:${run.pending_inputs?.map((input) => input.id).join(',')}:${messages && queuedSteers(messages).length}:${messages?.length}:${s.roomStatus[run.id]?.queued_steers}`
    key += `:${run.publish_refusals?.some((refusal) => refusal.kept)}:${run.checkout_refused?.since}:${run.checkout_refused?.error}:${run.checkout_refused?.reported}`
    key += `:${run.sandbox?.state === 'ending'}`
  }
  return key
}

/**
 * Holds the session of each `ended` and `checkout-kept` item and those it lists, with the sessions they are under, so the session
 * list shows it, and Resume and Discard on its row: one that ended may be older than the finished sessions a load
 * reads, or a subsession. A desktop window reads the list for this once when nothing has.
 */
export function useEndedRuns() {
  const supported = useAttentionSupported()
  const items = useAttention((s) => s.items)
  useEffect(() => {
    if (supported && items === null) void refreshAttention()
  }, [supported, items])
  useHeldRuns(useMemo(() => (items ?? []).filter((item) => item.kind === 'ended' || item.kind === 'checkout-kept').flatMap((item) => [item.run_id, ...(item.kept ?? []).map((kept) => kept.run_id)]), [items]))
}

/** A gateway older than attention.list has no Needs you page; the phone lands on the board. */
export function useAttentionSupported(): boolean {
  const unsupported = useAttention((s) => s.unsupported === true)
  return useCapability().hasMethod('attention.list') && !unsupported
}

/**
 * Reads the list again on each `run.question`, `assistant.cards` and `room.mention` event, which move no session, so the
 * board and a session's header offer a new question's Answer and the Needs you count holds a raised card and a mention;
 * and when access changes, which takes the mentions in a session along.
 */
export function useQuestionRefresh() {
  const supported = useAttentionSupported()
  const events = useStore((s) => s.questionEvents + s.cardEvents + s.mentionEvents + s.accessChanges)
  useEffect(() => {
    if (supported && events > 0) void refreshAttention()
  }, [supported, events])
}

/**
 * Reads the list again when a session ends, reopens or is archived, or the server keeps or drops its checkout: only the
 * list says which ended parent stands for its subsessions' kept checkouts.
 */
export function useKeptRefresh() {
  const supported = useAttentionSupported()
  const runs = useStore((s) => s.runs)
  const key = useMemo(() => Object.values(runs).flatMap((run) => (isTerminal(run.status) || keptCheckout(run) ? `${run.id}:${run.status}:${run.archived_at}:${keptCheckout(run) !== undefined}` : [])).join('|'), [runs])
  useEffect(() => {
    if (supported) void refreshAttention()
  }, [supported, key])
}

let feedTimer: ReturnType<typeof setTimeout> | null = null
let feeds = 0

/** Keeps the list in step with the event feed. Any number of mounted feeds share one throttle, so the shell's and a page's read it once. */
export function useAttentionFeed() {
  const supported = useAttentionSupported()
  const key = useStore(changeKey)
  // A throttle, not a debounce: a busy event feed still reads at least every 250ms.
  useEffect(() => {
    if (!supported || feedTimer) return
    feedTimer = setTimeout(() => {
      feedTimer = null
      void refreshAttention()
    }, 250)
  }, [key, supported])
  useEffect(() => {
    feeds++
    return () => {
      if (--feeds > 0 || !feedTimer) return
      clearTimeout(feedTimer)
      feedTimer = null
    }
  }, [])
}
