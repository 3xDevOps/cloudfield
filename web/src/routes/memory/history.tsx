import { useEffect, useMemo, useRef, useState } from 'react'
import { Callout } from '@/components/ui/callout'
import { FailureCallout } from '@/components/ui/failure-callout'
import { Skeleton } from '@/components/ui/skeleton'
import type { Api } from '@/lib/api'
import { useDelayed } from '@/lib/hooks'
import { message } from '@/lib/format'
import type { MemoryItem } from '@/lib/types'
import { listLimit, type Listing } from '@/routes/memory/model'
import { MemoryMap } from '@/routes/memory/map'
import { useStore } from '@/store'
import { useKept } from '@/store/kept'

type Snapshot = { items: MemoryItem[]; partial: boolean }

export const partialHistory = `This server only returned the newest ${listLimit} notes. Update the server to explore the full history.`

/**
 * Every note, replaced ones too, read again for each new `revision`; none
 * while `revision` is null. Finish a pass before starting another so
 * frequent memory.change events cannot starve the view.
 */
export function useHistory(client: Api, workspaceID: string, revision: Listing | null, hidden: ReadonlySet<string>) {
  const reach = useStore((s) => s.reachChanges)
  // Kept per workspace, so the Map opened again draws at once; notes read before a session or access went are not.
  const [snapshot, setSnapshot] = useKept<Snapshot | undefined>(`memory:history:${reach}:${workspaceID}`, undefined)
  const [error, setError] = useState('')
  const [retries, setRetries] = useState(0)
  const refresh = useRef<() => void>(undefined)
  const checking = !revision

  useEffect(() => {
    if (checking) return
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
  }, [client, workspaceID, checking, setSnapshot])

  useEffect(() => {
    if (revision) refresh.current?.()
  }, [client, workspaceID, revision, retries])
  const items = useMemo(() => checking ? undefined : snapshot?.items.filter((note) => !hidden.has(note.id)), [checking, snapshot, hidden])
  return { items, partial: Boolean(snapshot?.partial), error, retry: () => setRetries((n) => n + 1) }
}

/** The Map over every note, keyed by workspace. */
export function MemoryHistory({ client, workspaceID, revision, hidden, selected, agents, onOpen, onItems }: {
  client: Api
  workspaceID: string
  revision: Listing | null
  hidden: ReadonlySet<string>
  selected: string | null
  agents: Record<string, string>
  onOpen: (item: MemoryItem) => void
  /** Every note the map holds, for the open note's Related. */
  onItems: (items: MemoryItem[]) => void
}) {
  const { items, partial, error, retry } = useHistory(client, workspaceID, revision, hidden)
  const waiting = useDelayed(!items)
  useEffect(() => onItems(items ?? []), [items, onItems])
  if (error) return <FailureCallout error={error} onRetry={retry} />
  if (!items) {
    return waiting && (
      <div role="status" aria-label="Reading workspace notes" className="grid grid-cols-3 gap-6 pt-4">
        {[0, 1, 2].map((n) => <Skeleton key={n} className="h-64 rounded-card" />)}
      </div>
    )
  }
  return (
    <>
      {partial && <Callout tone="neutral" className="mb-3">{partialHistory}</Callout>}
      <MemoryMap items={items} selected={selected} agents={agents} onOpen={onOpen} />
    </>
  )
}
