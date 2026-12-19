import { useCallback, useEffect, useState, useSyncExternalStore } from 'react'
import { api } from '@/lib/api'
import { parkedCheckoutsFeature, type RunParks } from '@/lib/types'
import { useStore } from '@/store'
import { useCapability } from '@/store/hooks'
import { isTerminal, type RunRecord } from '@/store/runs'

// One answer per member and session, shared by the banner that reads it and the status words that follow it.
const answers = new Map<string, RunParks>()
const readers = new Map<string, number>()
const watchers = new Set<() => void>()

const watch = (changed: () => void) => {
  watchers.add(changed)
  return () => {
    watchers.delete(changed)
  }
}

function keep(key: string, parks: RunParks | undefined) {
  if (parks) answers.set(key, parks)
  else if (!answers.delete(key)) return
  for (const changed of watchers) changed()
}

/** The key of the session's answer, or undefined where nobody asks: another member, a server that parks nothing, a sandbox that is up. */
function useParksKey(run: RunRecord): string | undefined {
  const member = useStore((s) => s.info?.member.id)
  const serves = useStore((s) => !!s.info?.features?.includes(parkedCheckoutsFeature))
  const cap = useCapability()
  const sandbox = run.sandbox
  const on = serves && cap.hasMethod('run.parks') && member === run.member_id &&
    (sandbox?.state === 'none' || sandbox?.state === 'releasing' || sandbox?.state === 'ending' || (!sandbox && isTerminal(run.status)))
  return on ? `${member}:${run.id}` : undefined
}

/** What the server keeps parked for a session, as its banner last read it. Only the session's own member ever has an answer. */
export function useParks(run: RunRecord): RunParks | undefined {
  const key = useParksKey(run)
  return useSyncExternalStore(watch, () => (key ? answers.get(key) : undefined))
}

/**
 * Reads run.parks for the session's own member while the session has no sandbox or one being released or closed, and
 * again when the returned function is called. The answer goes when the last reader of that member and session does.
 */
export function useParksReader(run: RunRecord): () => void {
  const key = useParksKey(run)
  const [turn, setTurn] = useState(0)
  const { state, error, retry_at: retryAt } = run.sandbox ?? {}
  useEffect(() => {
    if (!key) return
    readers.set(key, (readers.get(key) ?? 0) + 1)
    return () => {
      const left = readers.get(key)! - 1
      if (left) {
        readers.set(key, left)
        return
      }
      readers.delete(key)
      keep(key, undefined)
    }
  }, [key])
  useEffect(() => {
    if (!key) return
    const stop = new AbortController()
    // A reply to a read this effect gave up belongs to an earlier session, member or sandbox state.
    void api.runParks(run.id, stop.signal).then(
      (parks) => { if (!stop.signal.aborted) keep(key, parks) },
      () => { if (!stop.signal.aborted) keep(key, undefined) },
    )
    return () => stop.abort()
  }, [key, run.id, state, error, retryAt, turn])
  return useCallback(() => setTurn((n) => n + 1), [])
}
