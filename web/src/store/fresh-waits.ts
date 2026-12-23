import { useEffect } from 'react'
import { api, type Api } from '@/lib/api'
import { useClock } from '@/lib/clock'
import { pendingWaits } from '@/lib/held-wait'
import { useStore } from '@/store'
import { serverOffset } from '@/store/assistant-notice'
import { readRunsByID } from '@/store/run-history'
import { isTerminal, type RunRecord } from '@/store/runs'

const settle = 30_000

/** The server has checked a condition again since this copy was read, and said nothing: what it found did not change. */
function outdated(run: RunRecord, now: number): boolean {
  return !isTerminal(run.status) && pendingWaits(run).some((w) =>
    w.kind !== 'time' && w.next_check_at !== undefined && now - Date.parse(w.next_check_at) > settle &&
    now - Date.parse(w.last_checked_at ?? w.created_at) > 4 * settle)
}

/**
 * Reads the sessions whose wait conditions show an old check time again, each half minute while the page is in sight.
 * Without `runID` it leaves out a session whose reported wait the server keeps current with status events.
 */
export function useFreshWaits(runID?: string, client: Api = api) {
  const tick = useClock()
  useEffect(() => {
    if (document.hidden) return
    const now = Date.now() + serverOffset(useStore)
    const { runs } = useStore.getState()
    const old = (runID ? [runs[runID]] : Object.values(runs)).filter((run) => run && (runID || !run.wait) && outdated(run, now))
    if (old.length === 0) return
    const left = new AbortController()
    // The next tick tries again, and the connection line reports a server that does not answer.
    readRunsByID(useStore, old.map((run) => run!.id), client, left.signal).catch(() => {})
    return () => left.abort()
  }, [tick, runID, client])
}
