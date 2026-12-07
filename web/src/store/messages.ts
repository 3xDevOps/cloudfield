import { useEffect } from 'react'
import type { Api } from '@/lib/api'
import { message } from '@/lib/format'
import type { RunMessage } from '@/lib/types'
import type { RootStore } from '@/store'
import { compareInstants } from '@/store/collaboration'
import type { SliceCreator } from '@/store/slice'

export type MessageScope =
  | { kind: 'workspace'; workspaceID: string }
  | { kind: 'run'; workspaceID: string; runID: string }
  | { kind: 'thread'; workspaceID: string; correlationID: string }

export function messageScopeKey(scope: MessageScope): string {
  switch (scope.kind) {
    case 'workspace':
      return `workspace:${scope.workspaceID}`
    case 'run':
      return `run:${scope.runID}`
    case 'thread':
      return `thread:${scope.correlationID}`
  }
}

type Participants = Pick<RunMessage, 'workspace_id' | 'from_run_id' | 'to_run_id' | 'correlation_id'>

/** A run scope covers mail on either side of the run. */
export function inMessageScope(scope: MessageScope, m: Participants): boolean {
  if (m.workspace_id !== scope.workspaceID) return false
  switch (scope.kind) {
    case 'workspace':
      return true
    case 'run':
      return m.from_run_id === scope.runID || m.to_run_id === scope.runID
    case 'thread':
      return m.correlation_id === scope.correlationID
  }
}

export interface MessageList {
  scope: MessageScope
  /** Oldest first. */
  ids: string[]
  /** Cursor for the next older page; null once history is exhausted. */
  nextBefore: string | null
}

export interface MessagesSlice {
  runMessages: Record<string, RunMessage>
  messageLists: Record<string, MessageList>
  messageErrors: Record<string, string | undefined>
  setMessagePage: (scope: MessageScope, messages: RunMessage[], nextBefore: string | undefined, older?: boolean) => void
  applyMessageAcked: (messageID: string, ackedAt: string) => void
  setMessageError: (scope: MessageScope, error?: string) => void
  dropMessageList: (key: string) => void
}

/** A list read can be older than an ack event already applied. */
function mergeMessage(prior: RunMessage | undefined, incoming: RunMessage): RunMessage {
  if (!prior) return incoming
  return {
    ...incoming,
    delivered_at: incoming.delivered_at ?? prior.delivered_at,
    acked_at: incoming.acked_at ?? prior.acked_at,
  }
}

export const createMessagesSlice: SliceCreator<MessagesSlice> = (set) => ({
  runMessages: {},
  messageLists: {},
  messageErrors: {},
  setMessagePage: (scope, messages, nextBefore, older = false) =>
    set((state) => {
      const key = messageScopeKey(scope)
      const runMessages = { ...state.runMessages }
      for (const m of messages) runMessages[m.id] = mergeMessage(runMessages[m.id], m)
      const held = state.messageLists[key]
      // A newest page that has more history behind it and shares no message
      // with what is held may have skipped messages in between.
      const gap = !older && nextBefore !== undefined && !messages.some((m) => held?.ids.includes(m.id))
      const keep = held && !gap ? held.ids : []
      // A page lists newest first; the stable sort keeps the server's insertion order among same-instant messages.
      const page = messages.map((m) => m.id).reverse()
      const rest = keep.filter((id) => !page.includes(id))
      const ids = [...new Set(older ? [...page, ...rest] : [...rest, ...page])]
        .map((id) => runMessages[id])
        .sort((a, b) => compareInstants(a.created_at, b.created_at))
        .map((m) => m.id)
      const cursor = older || !held || gap || nextBefore === undefined ? (nextBefore ?? null) : held.nextBefore
      return {
        runMessages,
        messageLists: { ...state.messageLists, [key]: { scope, ids, nextBefore: cursor } },
      }
    }),
  applyMessageAcked: (messageID, ackedAt) =>
    set((state) => {
      const prior = state.runMessages[messageID]
      if (!prior || prior.acked_at === ackedAt) return {}
      return { runMessages: { ...state.runMessages, [messageID]: { ...prior, acked_at: ackedAt } } }
    }),
  setMessageError: (scope, error) =>
    set((state) => ({ messageErrors: { ...state.messageErrors, [messageScopeKey(scope)]: error } })),
  dropMessageList: (key) =>
    set((state) => {
      const { [key]: dropped, ...messageLists } = state.messageLists
      const { [key]: _error, ...messageErrors } = state.messageErrors
      if (!dropped) return { messageErrors }
      const kept = new Set(Object.values(messageLists).flatMap((list) => list.ids))
      const runMessages = Object.fromEntries(Object.entries(state.runMessages).filter(([id]) => kept.has(id)))
      return { messageLists, messageErrors, runMessages }
    }),
})

export function scopeMessages(state: MessagesSlice, scope: MessageScope): RunMessage[] {
  const list = state.messageLists[messageScopeKey(scope)]
  return list ? list.ids.map((id) => state.runMessages[id]) : []
}

const viewers = new Map<string, { scope: MessageScope; count: number }>()

/** Lists on screen whose first read has not answered: mail that arrives meanwhile may not be in that answer. */
export function unreadMessageScopes(state: MessagesSlice): MessageScope[] {
  return [...viewers].filter(([key]) => !state.messageLists[key]).map(([, viewer]) => viewer.scope)
}

/** Whether something on screen shows this list. */
export function messageListViewed(key: string): boolean {
  return viewers.has(key)
}

let reads = 0
/** Per list, the newest-page read that answered last. */
const answered = new Map<string, number>()

export async function loadMessagePage(store: RootStore, client: Api, scope: MessageScope, older = false): Promise<void> {
  const key = messageScopeKey(scope)
  const before = store.getState().messageLists[key]?.nextBefore
  if (older && !before) return
  const read = ++reads
  // An older page continues a cursor the list may have replaced meanwhile;
  // a newest page may answer after one that was read later. Neither its rows
  // nor its failure say anything about the list as it is now.
  const outdated = () => (older ? store.getState().messageLists[key]?.nextBefore !== before : (answered.get(key) ?? 0) > read)
  try {
    const page = await client.coordMessagesList({
      workspace_id: scope.workspaceID,
      run_id: scope.kind === 'run' ? scope.runID : undefined,
      correlation_id: scope.kind === 'thread' ? scope.correlationID : undefined,
      before: older ? (before ?? undefined) : undefined,
    })
    if (outdated()) return
    if (!older) answered.set(key, read)
    store.getState().setMessagePage(scope, page.messages ?? [], page.next_before, older)
    store.getState().setMessageError(scope)
  } catch (err) {
    if (outdated()) return
    // A kept list re-read with no viewer would show a stale error to its next one.
    if (viewers.has(key)) store.getState().setMessageError(scope, message(err))
    // An empty list still hears coord.message events, which re-read it.
    if (!store.getState().messageLists[key]) store.getState().setMessagePage(scope, [], undefined)
  }
}

/** A session's list outlives its viewers, so its Chat returns with the rows it
 * left with; coord.message keeps it current, and it goes when the session
 * leaves the store. Workspace and thread lists are dropped with their last viewer. */
export function useMessageList(store: RootStore, client: Api, scope: MessageScope): void {
  const key = messageScopeKey(scope)
  useEffect(() => {
    const release = () => {
      if (viewers.has(key)) return
      const state = store.getState()
      if (scope.kind !== 'run' || !(scope.runID in state.runs)) state.dropMessageList(key)
      else if (state.messageErrors[key]) state.setMessageError(scope)
    }
    const held = viewers.get(key)
    viewers.set(key, { scope, count: (held?.count ?? 0) + 1 })
    if (!held) void loadMessagePage(store, client, scope).then(release)
    return () => {
      const left = viewers.get(key)!.count - 1
      if (left > 0) viewers.set(key, { scope, count: left })
      else viewers.delete(key)
      release()
    }
  }, [store, client, key])
}
