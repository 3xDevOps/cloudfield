import { useEffect, useState, useSyncExternalStore } from 'react'
import { ApiError, type Api } from '@/lib/api'
import { useStore } from '@/store'
import { useKept, useKeptAnswers } from '@/store/kept'
import { message } from '@/lib/format'
import type { SystemContainer, SystemHost, SystemOthers, SystemSample, SystemStatsResult } from '@/lib/types'
import { appendHistory, mergeSamples, type History } from '@/routes/insights/system/model'

const METHOD_NOT_FOUND = -32601
const defaultIntervalMs = 5000
const measuredAgainMs = 1500
const answerWithinMs = 15_000

export interface SystemStats {
  host: SystemHost
  hostError: string
  samples: SystemSample[]
  containers: SystemContainer[]
  containersAt: number
  containersError: string
  /** The containers are the last answer's again because the newest sample failed. */
  containersHeld: boolean
  others?: SystemOthers
  history: History
}

export interface SystemStatsState {
  stats: SystemStats | null
  /** The last poll's error text; the previous data stays in `stats`. */
  error: string
  unsupported: boolean
  paused: 'hidden' | 'offline' | null
  intervalMs: number
}

function fold(previous: SystemStats | null, result: SystemStatsResult): SystemStats {
  const at = result.containers_at_ms ?? 0
  const sameSnapshot = previous !== null && previous.containersAt === at
  return {
    host: result.host,
    hostError: result.host_error ?? '',
    samples: mergeSamples(previous?.samples ?? [], result.samples, result.retention_ms),
    containers: result.containers,
    containersAt: at,
    containersError: result.containers_error ?? '',
    // The same sample read twice repeats its own error; only a new error means a newer sample failed.
    containersHeld: sameSnapshot && Boolean(result.containers_error) && (previous.containersHeld || result.containers_error !== previous.containersError),
    others: result.others,
    history: at === 0 || sameSnapshot ? previous?.history ?? new Map() : appendHistory(previous?.history ?? new Map(), result.containers, at),
  }
}

function visible(): boolean {
  return document.visibilityState === 'visible'
}

type Shared = Omit<SystemStatsState, 'paused'>

const keptKey = 'insights:system'

// One reader for the page: every hook shows the same answers, and one loop polls while any of them asks.
const fresh: Shared = { stats: null, error: '', unsupported: false, intervalMs: defaultIntervalMs }
let shared = fresh
let owner: string | null | undefined
let newest = 0
let readers = 0
let stopPolling: (() => void) | undefined
const listeners = new Set<() => void>()

function publish(next: Shared) {
  shared = next
  for (const changed of listeners) changed()
}

function startOver(identity: string | null) {
  owner = identity
  newest = 0
  publish(fresh)
}

function subscribe(changed: () => void) {
  listeners.add(changed)
  return () => {
    listeners.delete(changed)
    // A keyed remount unsubscribes the old reader before the new one subscribes in the same commit.
    queueMicrotask(() => {
      if (listeners.size > 0) return
      shared = fresh
      newest = 0
    })
  }
}

function poll(client: Api): () => void {
  let stopped = false
  let timer: ReturnType<typeof setTimeout> | undefined
  let inFlight: AbortController | undefined
  const read = async (again: boolean) => {
    let wait = shared.intervalMs
    const controller = new AbortController()
    inFlight = controller
    const deadline = setTimeout(() => controller.abort(new Error(`system.stats did not answer within ${answerWithinMs / 1000}s`)), answerWithinMs)
    try {
      const result = await client.systemStats({ since_ms: newest }, controller.signal)
      if (stopped) return
      newest = Math.max(newest, result.samples.at(-1)?.t_ms ?? 0)
      wait = result.interval_ms || defaultIntervalMs
      publish({ stats: fold(shared.stats ?? (useKeptAnswers.getState()[keptKey] as SystemStats | undefined) ?? null, result), error: '', unsupported: false, intervalMs: wait })
      if (!again && result.containers.some((c) => c.cpu_cores === undefined)) {
        timer = setTimeout(() => void read(true), measuredAgainMs)
        return
      }
    } catch (e) {
      if (stopped) return
      if (e instanceof ApiError && (e.status === 404 || e.code === METHOD_NOT_FOUND)) {
        publish({ ...shared, unsupported: true })
        return
      }
      publish({ ...shared, error: message(e) })
    } finally {
      clearTimeout(deadline)
    }
    timer = setTimeout(() => void read(false), wait)
  }
  void read(false)
  return () => {
    stopped = true
    clearTimeout(timer)
    inFlight?.abort()
  }
}

function hold(client: Api): () => void {
  if (readers++ === 0) stopPolling = poll(client)
  return () => {
    if (--readers > 0) return
    stopPolling?.()
    stopPolling = undefined
  }
}

/** `on` false keeps the last answers on screen and asks for none. */
export function useSystemStats(client: Api, connection: string, on = true): SystemStatsState {
  const { stats, error, unsupported, intervalMs } = useSyncExternalStore(subscribe, () => shared)
  const [shown, setShown] = useState(visible)
  const identity = useStore((s) => s.identityKey)

  useEffect(() => {
    if (identity !== owner) startOver(identity)
  }, [identity])

  useEffect(() => {
    const onChange = () => setShown(visible())
    document.addEventListener('visibilitychange', onChange)
    return () => document.removeEventListener('visibilitychange', onChange)
  }, [])

  const polling = on && connection === 'live' && shown && !unsupported

  useEffect(() => (polling ? hold(client) : undefined), [client, polling, identity])

  return { stats, error, unsupported, paused: !shown ? 'hidden' : connection === 'live' ? null : 'offline', intervalMs }
}

/** A reader that opens again on the last numbers, as the System tab and a session do; the first answer folds into them. */
export function useKeptSystemStats(client: Api, connection: string, on = true): SystemStatsState {
  const state = useSystemStats(client, connection, on)
  const [kept, keep] = useKept<SystemStats | null>(keptKey, null)
  useEffect(() => {
    if (state.stats) keep(state.stats)
  }, [state.stats, keep])
  return state.stats ? state : { ...state, stats: kept }
}
