import type { Api } from '@/lib/api'
import type { RootStore } from '@/store'

/**
 * Reads again every loaded session of runID's tree, which one mark and one lift cover. It rejects when runID itself
 * cannot be read; another session of the tree that cannot be read keeps what it showed. A read that lands after the
 * page changed who is signed in is dropped.
 */
export async function readCarryTree(store: RootStore, client: Api, runID: string): Promise<void> {
  const s = store.getState()
  const identity = s.identityKey
  const root = s.runs[runID]?.root_run_id || runID
  const others = Object.values(s.runs).filter((r) => r.id !== runID && (r.id === root || r.root_run_id === root)).map((r) => r.id)
  const upsert = (next: Awaited<ReturnType<Api['runGet']>>) => {
    const now = store.getState()
    if (now.identityKey === identity) now.upsertRun(next)
  }
  const [own] = await Promise.allSettled([client.runGet(runID).then(upsert), ...others.map((id) => client.runGet(id).then(upsert))])
  if (own.status === 'rejected') throw own.reason
}
