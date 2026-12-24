import { useEffect, useRef } from 'react'
import { api, type Api } from '@/lib/api'
import { useClock } from '@/lib/clock'
import { pendingWaits } from '@/lib/held-wait'
import { useStore } from '@/store'
import { serverOffset } from '@/store/assistant-notice'
import { readRunsByID, runListPage } from '@/store/run-history'
import { isTerminal, type RunRecord } from '@/store/runs'

const settle = 30_000
const cooldown = 2 * 60_000

/** A check of `run`'s is due since this copy was read: the server publishes nothing for one that finds no change. */
function outdated(run: RunRecord, now: number): boolean {
  return !isTerminal(run.status) && pendingWaits(run).some((w) =>
    w.kind !== 'time' && w.next_check_at !== undefined && now - Date.parse(w.next_check_at) > settle &&
    now - Date.parse(w.last_checked_at ?? w.created_at) > cooldown)
}

/**
 * Reads the sessions whose wait conditions show an old check time again. Each half minute at most one request goes out,
 * none while the page is hidden, and a session is asked for again only after the cooldown: its read may fail, or come
 * before the server's own check.
 */
export function useFreshWaits(client: Api = api) {
  const tick = useClock()
  const identity = useStore((s) => s.identityKey)
  const reads = useRef({ asked: new Map<string, number>(), signal: new AbortController().signal })
  useEffect(() => {
    const left = new AbortController()
    reads.current = { asked: new Map(), signal: left.signal }
    return () => left.abort()
  }, [identity, client])
  useEffect(() => {
    if (document.hidden) return
    const now = Date.now()
    const { runs, runsPaged } = useStore.getState()
    const { asked, signal } = reads.current
    const askedAt = (run: RunRecord) => asked.get(run.id) ?? 0
    const old = Object.values(runs)
      .filter((run) => now - askedAt(run) >= cooldown && outdated(run, now + serverOffset(useStore)))
      // The longest unasked first, so that none waits behind sessions that are due again.
      .sort((a, b) => askedAt(a) - askedAt(b))
      // One request takes this many; a server without pages is asked for one session at a time.
      .slice(0, runsPaged ? runListPage : 1)
      .map((run) => run.id)
    if (old.length === 0) return
    for (const id of old) asked.set(id, now)
    readRunsByID(useStore, old, client, signal).catch(() => {})
  }, [tick, client, identity])
}
