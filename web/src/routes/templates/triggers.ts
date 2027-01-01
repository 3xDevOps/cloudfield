import { useCallback, useEffect, useRef, useState } from 'react'
import type { Api } from '@/lib/api'
import { message } from '@/lib/format'
import type { Trigger, TriggerRequest } from '@/lib/types'
import { sameIdentity } from '@/store'

export type Triggers = {
  list: Trigger[]
  /** Whether the server has answered: until then an empty list says nothing. */
  known: boolean
  /** Why no tool can reach this server, its own words as a sentence. */
  unavailable?: string
  error?: string
  reload: () => Promise<void>
}

const none: Trigger[] = []

/** Calls `read` now and every `ms` while the window is visible; `read` takes whether its answer is still wanted. */
function usePolled(read: (wanted: () => boolean) => Promise<void>, ms: number) {
  useEffect(() => {
    let live = true
    const ask = () => {
      const same = sameIdentity()
      void read(() => live && same())
    }
    ask()
    const timer = setInterval(() => document.visibilityState === 'visible' && ask(), ms)
    return () => {
      live = false
      clearInterval(timer)
    }
  }, [read, ms])
}

/** A workspace's web request triggers, read again every `ms`, as while a person waits for a tool's first request. */
export function useTriggers(client: Api, workspaceID: string, offered: boolean, ms: number): Triggers {
  const [state, setState] = useState<{ workspaceID: string; list?: Trigger[]; unavailable?: string; error?: string }>()
  const read = useCallback(async (wanted: () => boolean) => {
    if (!workspaceID || !offered) return
    try {
      const { triggers, unavailable } = await client.triggerList(workspaceID)
      if (wanted()) setState({ workspaceID, list: triggers, unavailable: unavailable && `${unavailable[0]!.toUpperCase()}${unavailable.slice(1)}.` })
    } catch (err) {
      if (wanted()) setState((s) => ({ ...(s?.workspaceID === workspaceID && s), workspaceID, error: message(err) }))
    }
  }, [client, workspaceID, offered])
  usePolled(read, ms)
  const shown = useRef(workspaceID)
  useEffect(() => {
    shown.current = workspaceID
  })
  const reload = useCallback(() => read(() => shown.current === workspaceID), [read, workspaceID])
  const current = state?.workspaceID === workspaceID ? state : undefined
  return { list: current?.list ?? none, known: !!current?.list, unavailable: current?.unavailable, error: current?.error, reload }
}

/** The newest requests a template took; null until the first answer. */
export function useTriggerRequests(client: Api, workspaceID: string, template: string): { requests: TriggerRequest[] | null; error?: string } {
  const key = JSON.stringify([workspaceID, template])
  const [state, setState] = useState<{ key: string; requests: TriggerRequest[] | null; error?: string }>()
  const read = useCallback(async (wanted: () => boolean) => {
    try {
      const requests = await client.triggerRequests(workspaceID, template)
      if (wanted()) setState({ key, requests })
    } catch (err) {
      if (wanted()) setState((s) => ({ key, requests: s?.key === key ? s.requests : null, error: message(err) }))
    }
  }, [client, workspaceID, template, key])
  usePolled(read, 10_000)
  return state?.key === key ? state : { requests: null }
}
