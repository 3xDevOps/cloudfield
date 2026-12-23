import { useEffect, useRef } from 'react'
import { api, type Api } from '@/lib/api'
import { useClock } from '@/lib/clock'
import { pendingWaits } from '@/lib/held-wait'
import { useStore } from '@/store'
import { serverOffset } from '@/store/assistant-notice'
import { readRunsByID } from '@/store/run-history'
import { isTerminal, type RunRecord } from '@/store/runs'

const settle = 30_000

/** The check of `run`'s that this copy misses: the server made it and published nothing, since what it found did not change. */
function missedCheck(run: RunRecord | undefined, now: number): string | undefined {
  if (!run || isTerminal(run.status)) return undefined
  return pendingWaits(run)
    .filter((w) => w.kind !== 'time' && w.next_check_at !== undefined && now - Date.parse(w.next_check_at) > settle &&
      now - Date.parse(w.last_checked_at ?? w.created_at) > 4 * settle)
    .map((w) => w.next_check_at!).sort().at(-1)
}

/**
 * Reads the sessions whose wait conditions show an old check time again, once for each check they miss and never while
 * the page is hidden. Without `runID` it leaves out a session whose reported wait the server keeps current with status events.
 */
export function useFreshWaits(runID?: string, client: Api = api) {
  const tick = useClock()
  const identity = useStore((s) => s.identityKey)
  const reads = useRef({ asked: new Map<string, string>(), signal: new AbortController().signal })
  useEffect(() => {
    const left = new AbortController()
    reads.current = { asked: new Map(), signal: left.signal }
    return () => left.abort()
  }, [identity, client])
  useEffect(() => {
    if (document.hidden) return
    const now = Date.now() + serverOffset(useStore)
    const { runs } = useStore.getState()
    const { asked, signal } = reads.current
    const old = (runID ? [runID] : Object.keys(runs).filter((id) => !runs[id].wait)).filter((id) => {
      const missed = missedCheck(runs[id], now)
      if (missed === undefined || asked.get(id) === missed) return false
      asked.set(id, missed)
      return true
    })
    // The connection line reports a server that does not answer, and a reconnect reads every session again.
    if (old.length > 0) readRunsByID(useStore, old, client, signal).catch(() => {})
  }, [tick, runID, client, identity])
}
