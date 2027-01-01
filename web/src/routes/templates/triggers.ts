import { useCallback, useEffect } from 'react'
import type { Api } from '@/lib/api'
import { message } from '@/lib/format'
import type { Trigger, TriggerRequest } from '@/lib/types'
import { sameIdentity } from '@/store'
import { useKept } from '@/store/kept'

export type Triggers = {
  list: Trigger[]
  /** Whether the server has answered: until then an empty list says nothing. */
  known: boolean
  /** Why no tool can reach this server, its own words as a sentence. */
  unavailable?: string
  error?: string
  reload: () => Promise<void>
}

type Read<T> = { answer?: T; error?: string }

/**
 * Reads now and every `ms` while the window is visible. The last answer stays under `key`, so the page draws it at once
 * when it opens again; a read that fails keeps it beside the error.
 */
function usePolled<T>(key: string, ask: (() => Promise<T>) | undefined, ms: number): [Read<T>, () => Promise<void>] {
  const [kept, setKept] = useKept<Read<T>>(key, {})
  const read = useCallback(async () => {
    if (!ask) return
    const same = sameIdentity()
    try {
      const answer = await ask()
      if (same()) setKept({ answer })
    } catch (err) {
      if (same()) setKept(({ answer }) => ({ answer, error: message(err) }))
    }
  }, [ask, setKept])
  useEffect(() => {
    void read()
    const timer = setInterval(() => document.visibilityState === 'visible' && void read(), ms)
    return () => clearInterval(timer)
  }, [read, ms])
  return [kept, read]
}

const none: Trigger[] = []

/** A workspace's web request triggers, read again every `ms`, as while a person waits for a tool's first request. */
export function useTriggers(client: Api, workspaceID: string, offered: boolean, ms: number): Triggers {
  const ask = useCallback(() => client.triggerList(workspaceID), [client, workspaceID])
  const [{ answer, error }, reload] = usePolled(`triggers:${workspaceID}`, workspaceID && offered ? ask : undefined, ms)
  const why = answer?.unavailable
  return { list: answer?.triggers ?? none, known: !!answer, unavailable: why && `${why[0]!.toUpperCase()}${why.slice(1)}.`, error, reload }
}

/** The newest requests a template took; undefined until the first answer. */
export function useTriggerRequests(client: Api, workspaceID: string, template: string): { requests?: TriggerRequest[]; error?: string } {
  const ask = useCallback(() => client.triggerRequests(workspaceID, template), [client, workspaceID, template])
  const [{ answer, error }] = usePolled(`trigger-requests:${JSON.stringify([workspaceID, template])}`, ask, 10_000)
  return { requests: answer, error }
}
