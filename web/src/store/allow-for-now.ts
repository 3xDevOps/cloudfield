import { useEffect } from 'react'
import { create } from 'zustand'
import { api, type Api } from '@/lib/api'
import { useClockText } from '@/lib/clock'
import { message } from '@/lib/format'
import type { AllowForNow, AllowForNowResult, Run } from '@/lib/types'
import { useStore } from '@/store'
import { useCapability } from '@/store/hooks'

interface State {
  result?: AllowForNowResult
  error?: string
  busy: boolean
  skew: number
}

export const useAllowForNow = create<State>(() => ({ busy: false, skew: 0 }))

// A read already in flight must never replace a save or another member's result.
let sequence = 0
useStore.subscribe((s, before) => {
  if (s.identityKey !== before.identityKey || (s.info !== before.info && !s.info?.features?.includes('allow-for-now'))) {
    sequence++
    useAllowForNow.setState(useAllowForNow.getInitialState(), true)
  }
})

export function useAllowForNowSupported() {
  const feature = useStore((s) => s.info?.features?.includes('allow-for-now'))
  return useCapability().hasMethod('member.allow_for_now') && !!feature
}

export function useAllowForNowPolicy() {
  const superAdmin = useStore((s) => s.info?.member.role === 'super_admin')
  const cap = useCapability()
  return useAllowForNowSupported() && superAdmin && cap.hasMethod('server.allow_for_now')
}

export function useAllowForNowUntil() {
  return useAllowForNow(({ result }) => result?.active ? result.expires_at : undefined)
}

// A session snapshot can lag behind a member read. Never use the revision
// of a newer timer to turn off the one displayed in Details.
export function timerRevision(timer: AllowForNow, result?: AllowForNowResult) {
  if (result?.active && !result.denied && result.set_by === timer.set_by && result.set_at === timer.set_at && result.expires_at === timer.expires_at) {
    return result.revision
  }
}

export function useRunAllowForNow(run: Run) {
  const viewer = useStore((s) => s.info?.member.id)
  const timer = run.allow_for_now
  const skew = useAllowForNow((s) => timer ? s.skew : 0)
  const ended = useAllowForNow(({ result }) => {
    if (!timer || !result || Date.parse(timer.set_at) > Date.parse(result.now)) return false
    return result.denied || (timer.set_by === viewer && !timerRevision(timer, result))
  })
  const expires = useClockText((now) => timer && Date.parse(timer.expires_at) > now + skew ? timer.expires_at : '')
  return !ended && expires ? timer : undefined
}

function receive(client: Api, result: AllowForNowResult) {
  const { result: previous, error } = useAllowForNow.getState()
  useAllowForNow.setState({ result, error: undefined, skew: Date.parse(result.now) - Date.now() })
  // Only the server knows which sessions qualify. Don't make Turn off now
  // wait for their badges to catch up.
  if (!error && (!previous || previous.revision === result.revision)) return
  const read = sequence
  const held = useStore.getState().runs
  void client.runList({ active_only: true }).then(({ runs }) => {
    if (read !== sequence) return
    useStore.setState((s) => {
      const next = { ...s.runs }
      for (const run of runs) {
        if (held[run.id] && held[run.id] === s.runs[run.id]) next[run.id] = { ...held[run.id], allow_for_now: run.allow_for_now }
      }
      return { runs: next }
    })
  }, (err: unknown) => {
    if (read === sequence) useAllowForNow.setState({ error: message(err) })
  })
}

export async function refreshAllowForNow(client: Api = api) {
  if (useAllowForNow.getState().busy) return
  const read = ++sequence
  try {
    const result = await client.allowForNow()
    if (read === sequence) receive(client, result)
  } catch (err) {
    if (read === sequence) useAllowForNow.setState({ error: message(err) })
  }
}

export async function changeAllowForNow(client: Api, change: () => Promise<AllowForNowResult>) {
  const save = ++sequence
  useAllowForNow.setState({ busy: true })
  try {
    const result = await change()
    if (save === sequence) receive(client, result)
  } catch (err) {
    if (save === sequence) {
      useAllowForNow.setState({ busy: false })
      void refreshAllowForNow(client)
    }
    throw err
  } finally {
    if (save === sequence) useAllowForNow.setState({ busy: false })
  }
}

export function turnOffAllowForNow(was: string) {
  return changeAllowForNow(api, () => api.allowForNow({ state: 'off', was }))
}

export function useAllowForNowWatch(live: boolean) {
  const supported = useAllowForNowSupported()
  const identity = useStore((s) => s.identityKey)
  const until = useAllowForNowUntil()
  const skew = useAllowForNow((s) => s.skew)
  useEffect(() => {
    if (!supported || !live) return
    const read = () => { if (!document.hidden) void refreshAllowForNow() }
    read()
    const timer = setInterval(read, 30_000)
    document.addEventListener('visibilitychange', read)
    return () => {
      clearInterval(timer)
      document.removeEventListener('visibilitychange', read)
    }
  }, [supported, live, identity])
  useEffect(() => {
    if (!until) return
    const timer = setTimeout(() => {
      const { result, busy } = useAllowForNow.getState()
      if (!result?.active || result.expires_at !== until) return
      if (!busy) sequence++
      useAllowForNow.setState({ result: undefined, error: undefined })
      if (supported && live) void refreshAllowForNow()
    }, Date.parse(until) - Date.now() - skew)
    return () => clearTimeout(timer)
  }, [until, skew, supported, live])
}
