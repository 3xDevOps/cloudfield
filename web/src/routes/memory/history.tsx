import { useEffect, useMemo, useRef, useState } from 'react'
import { Callout } from '@/components/ui/callout'
import { FailureCallout } from '@/components/ui/failure-callout'
import type { Api } from '@/lib/api'
import { message } from '@/lib/format'
import type { MemoryItem, MemoryKind } from '@/lib/types'
import { Atlas } from '@/routes/memory/atlas'
import { listLimit, type Listing } from '@/routes/memory/model'
import { MemoryTimeline } from '@/routes/memory/timeline'

type Snapshot = { items: MemoryItem[]; partial: boolean }

// Mounted only for Map and Timeline, keyed by workspace. Finish a pass before
// starting another so frequent memory.change events cannot starve the view.
export function MemoryHistory({ client, workspaceID, revision, hidden, view, agents, initialKind, onOpen }: {
  client: Api
  workspaceID: string
  revision: Listing | null
  hidden: ReadonlySet<string>
  view: 'map' | 'timeline'
  agents: Record<string, string>
  initialKind?: MemoryKind
  onOpen: (item: MemoryItem) => void
}) {
  const [snapshot, setSnapshot] = useState<Snapshot>()
  const [error, setError] = useState('')
  const [retry, setRetry] = useState(0)
  const refresh = useRef<() => void>(undefined)
  const checking = !revision

  useEffect(() => {
    if (checking) {
      setSnapshot(undefined)
      return
    }
    let stopped = false
    let reading = false
    let queued = false
    async function read() {
      if (reading) {
        queued = true
        return
      }
      reading = true
      setError('')
      const items: MemoryItem[] = []
      let cursor = ''
      try {
        for (;;) {
          const page = await client.memorySearch({ workspace_id: workspaceID, all: true, limit: listLimit, cursor })
          if (stopped) return
          items.push(...page.items)
          if (!page.next_cursor) {
            setSnapshot({ items, partial: page.next_cursor === undefined && page.items.length === listLimit })
            break
          }
          cursor = page.next_cursor
        }
      } catch (err) {
        if (!stopped) setError(message(err))
      } finally {
        reading = false
        if (!stopped && queued) {
          queued = false
          void read()
        }
      }
    }
    refresh.current = () => void read()
    return () => { stopped = true }
  }, [client, workspaceID, checking])

  useEffect(() => {
    if (revision) refresh.current?.()
  }, [client, workspaceID, revision, retry])
  const items = useMemo(() => checking ? undefined : snapshot?.items.filter((note) => !hidden.has(note.id)), [checking, snapshot, hidden])
  if (error) return <FailureCallout error={error} onRetry={() => setRetry((n) => n + 1)} />
  return (
    <>
      {!items && <p role="status" className="py-6 text-center text-ui text-muted">Reading workspace notes…</p>}
      <div hidden={!items}>
        {snapshot?.partial && <Callout tone="neutral" className="my-3">This server only returned the newest {listLimit} notes. Update the server to explore the full history.</Callout>}
        {view === 'map'
          ? <Atlas items={items ?? []} initialKind={initialKind} onOpen={onOpen} />
          : <MemoryTimeline items={items ?? []} agents={agents} onOpen={onOpen} />}
      </div>
    </>
  )
}
