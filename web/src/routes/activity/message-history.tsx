import { useMemo, useRef, useState } from 'react'
import { useShallow } from 'zustand/react/shallow'
import { MessageSquare } from '@/components/icons'
import { MessageRow } from '@/components/messages/message-row'
import { Button } from '@/components/ui/button'
import { Callout } from '@/components/ui/callout'
import { EmptyState } from '@/components/ui/empty-state'
import type { Api } from '@/lib/api'
import { useDelayed } from '@/lib/hooks'
import type { RunMessage } from '@/lib/types'
import { cn, focusRingInset } from '@/lib/utils'
import { MessageSkeleton } from '@/routes/activity/feed-skeleton'
import { VirtualList } from '@/routes/activity/virtual-list'
import { useStore } from '@/store'
import { loadMessagePage, type MessageScope, messageScopeKey, scopeMessages, useMessageList } from '@/store/messages'

export interface MessageFilters {
  sender: string
  recipient: string
  thread: string
}

export const noMessageFilters: MessageFilters = { sender: '', recipient: '', thread: '' }

/** Pages one "Show all" may read, so a huge history cannot pin the tab. */
const showAllPages = 20

function messageScope(workspaceID: string, filters: MessageFilters): MessageScope {
  if (filters.thread) return { kind: 'thread', workspaceID, correlationID: filters.thread }
  const runID = filters.sender || filters.recipient
  return runID ? { kind: 'run', workspaceID, runID } : { kind: 'workspace', workspaceID }
}

function matches(message: RunMessage, filters: MessageFilters, query: string): boolean {
  if (filters.sender && message.from_run_id !== filters.sender) return false
  if (filters.recipient && message.to_run_id !== filters.recipient) return false
  if (!query) return true
  return [message.body, message.summary, message.outcome, message.next_action].some((text) => text?.toLowerCase().includes(query))
}

export function useMessageResults(workspaceID: string, filters: MessageFilters, query: string) {
  const scope = useMemo(() => messageScope(workspaceID, filters), [workspaceID, filters])
  const key = messageScopeKey(scope)
  const messages = useStore(useShallow((s) => scopeMessages(s, scope)))
  const more = useStore((s) => Boolean(s.messageLists[key]?.nextBefore))
  const needle = query.trim().toLowerCase()
  const shown = useMemo(
    () => messages.filter((message) => matches(message, filters, needle)).reverse(),
    [messages, filters, needle],
  )
  return { scope, key, messages, shown, more, searching: needle !== '' }
}

export function MessageHistory({
  client,
  workspaceID,
  results: { scope, key, messages, shown, more, searching },
  thread,
  onThread,
}: {
  client: Api
  workspaceID: string
  results: ReturnType<typeof useMessageResults>
  thread: string
  onThread: (thread: string) => void
}) {
  const loaded = useStore((s) => Boolean(s.messageLists[key]))
  const error = useStore((s) => s.messageErrors[key])
  const waiting = useDelayed(!loaded && !error)
  const [reading, setReading] = useState(false)
  const scroller = useRef<HTMLDivElement>(null)

  useMessageList(useStore, client, { kind: 'workspace', workspaceID })
  useMessageList(useStore, client, scope)

  const showAll = async () => {
    setReading(true)
    for (let page = 0; page < showAllPages && useStore.getState().messageLists[key]?.nextBefore; page++) {
      await loadMessagePage(useStore, client, scope, true)
      if (useStore.getState().messageErrors[key]) break
    }
    setReading(false)
  }

  return (
    <>
      {error && <div className="mx-auto w-full max-w-260 shrink-0 px-4 pb-3 sm:px-6"><Callout tone="failed" role="alert">{error}</Callout></div>}
      <div ref={scroller} role="region" aria-label="Agent messages" className={cn(focusRingInset, 'min-h-0 flex-1 overflow-y-auto [scrollbar-gutter:stable_both-edges]')}>
        <div className="mx-auto w-full max-w-260 min-w-0 px-1 pb-8 sm:px-3">
          {waiting && <MessageSkeleton label="Loading agent messages" />}
          {loaded && shown.length === 0 && !error && (
            <EmptyState icon={<MessageSquare />} title={messages.length === 0 ? 'No agent messages yet' : 'No messages match'}>
              {messages.length === 0
                ? 'Sessions message each other here: questions, replies and reports.'
                : 'Change the search or the filters.'}
            </EmptyState>
          )}
          <VirtualList data={shown} scrollRef={scroller}>
            {(message) => <MessageRow key={message.id} message={message} onThread={thread ? undefined : onThread} />}
          </VirtualList>
          {more && (
            <div className="flex flex-col items-start gap-2 px-3 py-3">
              {searching && <p className="text-ui-sm text-muted">The search covers the messages loaded so far.</p>}
              <Button variant="secondary" size="sm" disabled={reading} onClick={() => void showAll()}>
                {reading ? 'Loading…' : 'Show all'}
              </Button>
            </div>
          )}
        </div>
      </div>
    </>
  )
}
