import { useEffect, useState } from 'react'
import type { Api } from '@/lib/api'
import { message } from '@/lib/format'
import type { ResourceMapResult } from '@/lib/types'
import { useStore } from '@/store'

const defaultIntervalMs = 10_000
const answerWithinMs = 15_000

export interface ResourceMapState {
  result: ResourceMapResult | null
  /** The last read's error text; the reading before it stays in `result`. */
  error: string
}

/** Reads the map while the page is visible and the server reachable, as often as the server asks. */
export function useResourceMap(client: Api, connection: string): ResourceMapState {
  const [result, setResult] = useState<ResourceMapResult | null>(null)
  const [error, setError] = useState('')
  const [shown, setShown] = useState(() => document.visibilityState === 'visible')
  const identity = useStore((s) => s.identityKey)

  useEffect(() => {
    setResult(null)
    setError('')
  }, [identity])

  useEffect(() => {
    const onChange = () => setShown(document.visibilityState === 'visible')
    document.addEventListener('visibilitychange', onChange)
    return () => document.removeEventListener('visibilitychange', onChange)
  }, [])

  const polling = connection === 'live' && shown

  useEffect(() => {
    if (!polling) return
    let stopped = false
    let timer: ReturnType<typeof setTimeout> | undefined
    let inFlight: AbortController | undefined
    const poll = async () => {
      let wait = defaultIntervalMs
      const controller = new AbortController()
      inFlight = controller
      const deadline = setTimeout(() => controller.abort(new Error(`system.resource_map did not answer within ${answerWithinMs / 1000}s`)), answerWithinMs)
      try {
        const next = await client.resourceMap(controller.signal)
        if (stopped) return
        setResult(next)
        setError('')
        wait = next.interval_ms || defaultIntervalMs
      } catch (e) {
        if (stopped) return
        setError(message(e))
      } finally {
        clearTimeout(deadline)
      }
      timer = setTimeout(() => void poll(), wait)
    }
    void poll()
    return () => {
      stopped = true
      clearTimeout(timer)
      inFlight?.abort()
    }
  }, [client, polling, identity])

  return { result, error }
}
