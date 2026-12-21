import { useEffect, useMemo, useState } from 'react'
import { useShallow } from 'zustand/react/shallow'
import { Ellipsis } from '@/components/icons'
import { Button } from '@/components/ui/button'
import { SearchField } from '@/components/ui/input'
import { Menu, MenuCheckboxItem, MenuContent, MenuTrigger } from '@/components/ui/menu'
import { ViewHeader } from '@/components/view-header'
import { api, type Api } from '@/lib/api'
import { runLabel } from '@/lib/status'
import { EventFeed, feedItems } from '@/routes/activity/event-feed'
import { ActivityFilter, ActivityHead, agentMessages, FilterChips, type FilterField, type Option } from '@/routes/activity/filter'
import { MessageHistory, type MessageFilters, noMessageFilters, useMessageResults } from '@/routes/activity/message-history'
import { registerRoute, type RouteProps } from '@/routes/registry'
import { openFeed, useLiveFeed } from '@/routes/team/sync'
import { useStore } from '@/store'
import { useRunIDs } from '@/store/hooks'
import { scopeMessages } from '@/store/messages'

function threadTitle(body: string): string {
  const line = body.split('\n')[0] ?? ''
  return line.length > 48 ? `${line.slice(0, 48)}…` : line || 'Untitled'
}

export function ActivityRoute({ params, client = api }: RouteProps & { client?: Api }) {
  const workspaces = useStore(useShallow((s) => Object.values(s.workspaces)))
  const activeWorkspace = useStore((s) => s.activeWorkspace)
  const members = useStore(useShallow((s) => Object.values(s.members)))
  const filters = useStore((s) => s.feedFilters)
  const setFilters = useStore((s) => s.setFeedFilters)
  const [messages, setMessages] = useState(false)
  const [messageFilters, setMessageFilters] = useState<MessageFilters>(noMessageFilters)
  const [raw, setRaw] = useState(false)
  const [query, setQuery] = useState('')
  const count = useStore((s) => feedItems(s.feed, raw).length)
  const failed = useStore((s) => s.feedError !== null)
  const finished = useStore((s) => s.feedReached === 'page' && !s.feedLoading)
  // Zero is a claim only once a read for these filters finished; rows on screen are counted as they stand.
  const feedSubtitle = count > 0 || (finished && !failed)
    ? `${count} ${count === 1 ? 'entry' : 'entries'}`
    : failed || !filters.workspaceID ? undefined : 'Loading…'

  useEffect(() => {
    if (filters.workspaceID) return
    const first = params.workspaceId || activeWorkspace || workspaces[0]?.id
    if (first) setFilters({ workspaceID: first })
  }, [filters.workspaceID, params.workspaceId, activeWorkspace, workspaces, setFilters])

  useEffect(() => {
    if (!messages) void openFeed(useStore, client)
  }, [filters, client, messages])

  useLiveFeed(!messages, client)

  const runIDs = useRunIDs(filters.workspaceID)
  const runLabels = useStore(useShallow((s) => runIDs.map((id) => (s.runs[id] ? runLabel(s.runs[id]) : id))))
  const runOptions = useMemo(() => runIDs.map((id, i): Option => [id, runLabels[i]]), [runIDs, runLabels])
  const workspaceMessages = useStore(useShallow((s) => (messages ? scopeMessages(s, { kind: 'workspace', workspaceID: filters.workspaceID }) : [])))
  const threads = useMemo(
    () => workspaceMessages.filter((m) => m.kind === 'question' || m.kind === 'report').map((m): Option => [m.correlation_id || m.id, threadTitle(m.body)]),
    [workspaceMessages],
  )
  const results = useMessageResults(messages ? filters.workspaceID : '', messageFilters, query)
  const setMessageFilter = (patch: Partial<MessageFilters>) => setMessageFilters((current) => ({ ...current, ...patch }))

  const workspaceField: FilterField | undefined = workspaces.length > 1
    ? {
        label: 'Workspace',
        value: filters.workspaceID,
        onChange: (workspaceID) => {
          // A run belongs to one workspace, so a kept run filter would match nothing.
          setFilters({ workspaceID, runID: '' })
          setMessageFilters(noMessageFilters)
        },
        options: workspaces.map((w): Option => [w.id, w.name]),
      }
    : undefined

  const fields: FilterField[] = messages
    ? [
        { label: 'Sender', value: messageFilters.sender, onChange: (sender) => setMessageFilter({ sender }), options: [['', 'Any session'], ...runOptions] },
        { label: 'Recipient', value: messageFilters.recipient, onChange: (recipient) => setMessageFilter({ recipient }), options: [['', 'Any session'], ...runOptions] },
        { label: 'Thread', value: messageFilters.thread, onChange: (thread) => setMessageFilter({ thread }), options: [['', 'Every thread'], ...threads] },
      ]
    : [
        { label: 'Session', value: filters.runID, onChange: (runID) => setFilters({ runID }), options: [['', 'Every session'], ...runOptions] },
        { label: 'Member', value: filters.memberID, onChange: (memberID) => setFilters({ memberID }), options: [['', 'Everyone'], ...members.map((m): Option => [m.id, m.display_name])] },
      ]

  const kind = messages ? agentMessages : filters.type
  const onKind = (next: string) => {
    setMessages(next === agentMessages)
    if (next !== agentMessages) {
      setFilters({ type: next })
      setQuery('')
    }
  }
  const controls = (
    <>
      <ActivityFilter
        workspace={workspaceField}
        kind={kind}
        onKind={onKind}
        fields={fields}
        onClear={() => {
          setMessages(false)
          setMessageFilters(noMessageFilters)
          setQuery('')
          setFilters({ runID: '', memberID: '', type: '' })
        }}
      />
      <FilterChips kind={kind} onKind={onKind} fields={fields} />
    </>
  )

  return (
    <div className="flex h-full min-h-0 flex-col">
      <ViewHeader
        title="Activity"
        subtitle={messages ? 'Agent messages' : feedSubtitle}
        actions={!messages && (
          <Menu>
            <MenuTrigger asChild>
              <Button variant="ghost" size="icon" label="More activity options">
                <Ellipsis />
              </Button>
            </MenuTrigger>
            <MenuContent align="end">
              <MenuCheckboxItem checked={raw} onCheckedChange={setRaw}>Raw events</MenuCheckboxItem>
            </MenuContent>
          </Menu>
        )}
      />
      <ActivityHead>
        {messages && (
          <SearchField
            aria-label="Search agent messages"
            placeholder="Search messages"
            value={query}
            onChange={(event) => setQuery(event.target.value)}
            size="sm"
            className="w-62 max-sm:w-full"
          />
        )}
        {controls}
        {messages && (
          <span className="ml-auto shrink-0 text-ui-sm text-icon-faint tabular-nums">
            {results.shown.length} of {results.messages.length}{results.more ? '+' : ''}
          </span>
        )}
      </ActivityHead>
      {messages && filters.workspaceID ? (
        <MessageHistory
          client={client}
          workspaceID={filters.workspaceID}
          results={results}
          thread={messageFilters.thread}
          onThread={(thread) => setMessageFilters({ ...noMessageFilters, thread })}
        />
      ) : (
        <EventFeed client={client} raw={raw} />
      )}
    </div>
  )
}

registerRoute('timeline', ActivityRoute)
