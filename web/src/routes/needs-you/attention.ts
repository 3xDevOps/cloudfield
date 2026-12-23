import { useEffect, useMemo, useState } from 'react'
import { toast } from 'sonner'
import { create } from 'zustand'
import { desktopBridge } from '@/components/shell/window-bar'
import { api, ApiError, codeMethodNotFound } from '@/lib/api'
import { message } from '@/lib/format'
import { edgeNotice, type EdgeNeed, needsYouConditions } from '@/lib/needs-you'
import { groupLabel } from '@/lib/status'
import type { AttentionItem, AttentionMention } from '@/lib/types'
import { sameIdentity, useStore } from '@/store'
import { queuedSteers } from '@/store/collaboration'
import { useAccountNeeds, useCapability, useIsSuperAdmin } from '@/store/hooks'
import type { RunTree, SidebarGroup } from '@/store/selectors'

interface Attention {
  items: AttentionItem[] | null
  optional?: AttentionItem[]
  ignored?: AttentionItem[]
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

// Persist identifiers, never the text, schema or proposed answers. A new
// request (or a replacement version) on the same session is a new decision.
const noticeKey = (it: AttentionItem) => JSON.stringify([it.run_id, it.kind, it.question?.id ?? it.request?.id ?? it.message?.id ?? it.card?.id, it.question?.version, it.status_changed_at ?? it.since])
const historyKinds = new Set(['ready', 'ended', 'checkout-kept'])
const ignoredKey = (identity: string) => `cloudfield.needs-you.ignored.${identity}`

function readIgnored(identity: string, fallback: ReadonlySet<string> = new Set()): Set<string> {
  try {
    const saved = desktopBridge()?.readIgnored?.(identity)
    if (saved) return new Set(saved)
    return new Set(JSON.parse(localStorage.getItem(ignoredKey(identity)) ?? '[]'))
  } catch {
    return new Set(fallback)
  }
}

function partition(items: AttentionItem[], keys: ReadonlySet<string>) {
  if (!keys.size) return { items, ignored: undefined }
  const ignored: AttentionItem[] = []
  const visible = items.filter((item) => {
    if (!keys.has(noticeKey(item))) return true
    ignored.push(item)
    return false
  })
  return { items: visible, ignored }
}

function applyIgnored(keys: Set<string>) {
  useStore.setState({ ignoredKeys: keys })
  const { items, ignored } = useAttention.getState()
  if (items) useAttention.setState(partition(ignored?.length ? items.concat(ignored) : items, keys))
}

export function setIgnored(notice: AttentionItem | string, ignore: boolean) {
  const { identityKey, ignoredKeys } = useStore.getState()
  const keys = identityKey ? readIgnored(identityKey, ignoredKeys) : new Set(ignoredKeys)
  const key = typeof notice === 'string' ? `merge:${notice}` : noticeKey(notice)
  if (ignore) keys.add(key)
  else keys.delete(key)
  if (identityKey) {
    try {
      const save = desktopBridge()?.saveIgnored
      if (save) save(identityKey, [...keys])
      else localStorage.setItem(ignoredKey(identityKey), JSON.stringify([...keys]))
    } catch {
      // Private browsing may only allow this tab to remember the choice.
    }
  }
  applyIgnored(keys)
  if (ignore) {
    const same = sameIdentity()
    toast.info('Ignored on this device. The request is still open.', {
      action: { label: 'Undo', onClick: () => { if (same()) setIgnored(notice, false) } },
    })
  }
}

if (typeof window !== 'undefined') window.addEventListener('storage', (event) => {
  const { identityKey } = useStore.getState()
  if (identityKey && event.key === ignoredKey(identityKey)) applyIgnored(readIgnored(identityKey))
})

useStore.subscribe((state, previous) => {
  if (state.identityKey !== previous.identityKey) {
    useStore.setState({ ignoredKeys: state.identityKey ? readIgnored(state.identityKey) : new Set() })
    useAttention.setState({ items: null, ...noMentions }, true)
  } else if (state.connection !== previous.connection && state.connection === 'live') useAttention.setState({ unsupported: false })
})

useAttention.subscribe(({ items, ignored }, previous) => {
  if (items === previous.items && ignored === previous.ignored) return
  const askItems: Record<string, { reason: string; question: string }> = {}
  const blockedItems: Record<string, AttentionItem> = {}
  const ignoredItems: Record<string, AttentionItem[]> = {}
  const attentionCounts: Record<string, number> = {}
  for (const item of items ?? []) {
    if (item.run_id) attentionCounts[item.run_id] = (attentionCounts[item.run_id] ?? 0) + 1
    if (item.question) askItems[item.run_id] ??= { reason: item.reason, question: item.question.id }
    if (item.kind === 'blocked') blockedItems[item.run_id] = item
  }
  for (const item of ignored ?? []) (ignoredItems[item.run_id] ??= []).push(item)
  useStore.setState({ attentionCounts, askItems: items && askItems, blockedItems: items && blockedItems, ignoredItems: items && ignoredItems })
})

/** Explicit question lookups include optional and ignored decisions without counting them. */
export function useOpenQuestions() {
  const items = useAttention((s) => s.items)
  const optional = useAttention((s) => s.optional)
  const ignored = useAttention((s) => s.ignored)
  return useMemo(() => items && (optional?.length || ignored?.length ? items.concat(optional ?? [], ignored ?? []) : items), [items, optional, ignored])
}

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
  return items.length < 2 ? items : items.slice().sort((a, b) => rank(a) - rank(b))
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

/** The server's edge address is retiring or retired, for super admins, who move the server on its host.
 * A standing notice, not a request, so it is not counted in the badge. */
export function useEdgeNeed(): EdgeNeed | undefined {
  const edge = useStore((s) => s.edge)
  const superAdmin = useIsSuperAdmin()
  return useMemo(() => (superAdmin ? edgeNotice(edge) : undefined), [edge, superAdmin])
}

export { useAccountNeeds }

/** The badge counts requests, merge proposals and unseen mentions. */
export function useAskingCount(): number {
  const { merges } = useAccountNeeds()
  return useAttention((s) => s.items?.length ?? 0) + merges.length + useStore((s) => s.mentionCount)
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
 * in the server's order under Needs you.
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
  const at = (tree: RunTree) => Math.min(...[tree, ...tree.children].map((row) => order.get(row.run.id) ?? Number.MAX_SAFE_INTEGER))
  needs.runs.sort((a, b) => at(a) - at(b))
  const review = groups.find((group) => group.key === 'review')?.runs.filter((tree) => !asked(tree)) ?? []
  return [
    ...(needs.runs.length || accountNeeds ? [{ ...needs, count: asks.length + accountNeeds }] : []),
    ...(review.length ? [{ key: 'review' as const, label: groupLabel.review, runs: review, count: review.length }] : []),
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
    const { items, optional, defaulted, mentions = [], read_at: readAt } = await Promise.race([
      api.attentionList(used?.since ? { defaulted_since: used.since } : {}),
      new Promise<never>((_, reject) => setTimeout(() => reject(new Error(`attention.list: no answer in ${readTimeoutMs / 1000}s`)), readTimeoutMs)),
    ])
    if (!current()) return false
    // A gateway can still be serving an earlier server's combined review list.
    const active = items.some((it) => historyKinds.has(it.kind)) ? items.filter((it) => !historyKinds.has(it.kind)) : items
    useAttention.setState({ ...partition(active, useStore.getState().ignoredKeys), optional, defaulted, mentions, readAt, readCutoff: used, error: undefined })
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
export async function readOnce(): Promise<{ items: AttentionItem[]; optional?: AttentionItem[]; defaulted?: AttentionItem[] } | undefined> {
  try {
    const { items, optional, defaulted } = await api.attentionList(cutoff?.since ? { defaulted_since: cutoff.since } : {})
    return { items, optional, defaulted }
  } catch {
    return undefined
  }
}

/** Whether a read that starts after this call succeeds: one already in flight began before it and does not count. */
export async function freshAttention(): Promise<boolean> {
  while (inFlight) await inFlight
  return refreshAttention()
}

// Open requests, room decisions, checkout refusals and ownership can change without a status event.
const changeKey = (s: ReturnType<typeof useStore.getState>) => {
  let key = `${s.identityKey}|${s.connection}|${s.roomEvents}|${s.questionEvents}|${s.cardEvents}|${s.mentionEvents}|${s.accessChanges}`
  for (const item of useAttention.getState().items ?? []) key += `|${item.run_id}:${s.openedSeq[item.run_id]}:${s.prSeq[item.run_id]}`
  for (const run of Object.values(s.runs)) {
    const messages = s.roomMessages[run.id]
    key += `|${run.id}:${run.member_id}:${run.status_seq}:${run.state}:${run.outcome_unseen}:${run.unanswered_questions}:${run.controller_member_id}:${run.archived_at}:${run.finish_unopened}:${run.open_subsessions}:${s.pausedRuns[run.id] ?? run.paused}`
    key += `:${run.pending_inputs?.map((input) => input.id).join(',')}:${messages && queuedSteers(messages).length}:${messages?.length}:${s.roomStatus[run.id]?.queued_steers}`
    key += `:${run.checkout_refused?.since}:${run.checkout_refused?.error}:${run.checkout_refused?.reported}`
  }
  return key
}

/** A gateway older than attention.list has no Needs you page; the phone lands on the board. */
export function useAttentionSupported(): boolean {
  const unsupported = useAttention((s) => s.unsupported === true)
  return useCapability().hasMethod('attention.list') && !unsupported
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
