import { useEffect, useState } from 'react'
import { toast } from 'sonner'
import { api, type Api, type LocalForward, type LocalForwardStatusResult } from '@/lib/api'
import { errorSentence } from '@/lib/format'
import type { DevPort } from '@/lib/types'
import type { RootState, RootStore } from '@/store'

/** The gateway owns discovery, including when no Browser pane is open. */
export function watchForwards(store: RootStore, client: Api): () => void {
  const watching = new Set<string>()
  const sync = (state: RootState) => {
    const owner = state.info?.member.id
    if (!owner || !state.hydrated || state.staleSince !== null || state.connection !== 'live' || !state.capabilities?.local?.includes('forward.watch')) {
      watching.clear()
      return
    }
    for (const id of watching) if (!state.runs[id]) watching.delete(id)
    for (const id in state.runs) {
      const run = state.runs[id]!
      if (run.member_id !== owner || (run.status !== 'running' && run.status !== 'needs-attention') ||
          (state.pausedRuns[id] ?? run.paused) || run.asleep_since || run.waking || (run.sandbox && run.sandbox.state !== 'awake')) {
        watching.delete(id)
        continue
      }
      if (watching.has(id)) continue
      watching.add(id)
      void client.localForwardWatch(id).catch((err) => {
        if (watching.has(id)) toast.error(`Could not automatically forward websites for ${id}: ${errorSentence(err)}`)
      })
    }
  }
  sync(store.getState())
  const unsubscribe = store.subscribe((state, previous) => {
    if (state.runs !== previous.runs || state.pausedRuns !== previous.pausedRuns || state.connection !== previous.connection ||
        state.hydrated !== previous.hydrated || state.staleSince !== previous.staleSince || state.info !== previous.info || state.capabilities !== previous.capabilities) sync(state)
  })
  return () => {
    watching.clear()
    unsubscribe()
  }
}

export function forwardURL(forward: LocalForward): string {
  return `${forward.scheme ?? 'http'}://localhost:${forward.local_port}`
}

const forwardsChanged = 'cloudfield:forwards-changed'

/** A change in the dialog also updates an open Browser pane and vice versa. */
export function refreshForwards() {
  window.dispatchEvent(new Event(forwardsChanged))
}

export function useForwards(target: string | null) {
  const [status, setStatus] = useState<{ target: string; forwards?: LocalForwardStatusResult['forwards']; error?: string }>()
  useEffect(() => {
    if (!target) return
    let version = 0
    let reading = false
    const read = async () => {
      const request = ++version
      reading = true
      try {
        const { forwards } = await api.localForwardStatus()
        if (request === version) setStatus({ target, forwards: forwards.filter((forward) => forward.target === target) })
      } catch (cause) {
        if (request === version) setStatus({ target, error: `Forward status failed: ${errorSentence(cause)}` })
      } finally {
        if (request === version) reading = false
      }
    }
    const poll = () => { if (!reading && !document.hidden) void read() }
    poll()
    const timer = setInterval(poll, 3000)
    window.addEventListener(forwardsChanged, read)
    return () => {
      version++
      clearInterval(timer)
      window.removeEventListener(forwardsChanged, read)
    }
  }, [target])
  return status?.target === target ? status : undefined
}

/** Gateways without forward.site cannot relay a session's loopback. */
export function runOnly(port: DevPort): boolean {
  return port.address === '::1' || port.address.startsWith('127.')
}

export function runOnlyReason(port: DevPort): string {
  return `Port ${port.port} is bound to ${port.address} inside the session, so only the session can reach it. Start the server on 0.0.0.0 to open it on this computer.`
}

/** The address that reaches the port from inside the run. */
export function portAddress(port: DevPort): string {
  const everywhere = port.address === '0.0.0.0' || port.address === '::'
  const host = everywhere || port.address === '127.0.0.1' || port.address === '::1' ? 'localhost' : port.address.includes(':') ? `[${port.address}]` : port.address
  return `${host}:${port.port}`
}

/** What forwards the port to the machine it is typed on. */
export function forwardCommand(runID: string, port: number): string {
  return `cloudfield forward ${runID} ${port}`
}

/** Forwards a run's port to this computer and opens it in the person's own
 * browser. Call it from the click itself: the tab has to be opened before the
 * first await or a popup blocker refuses it. Resolves with the address opened
 * and rejects with the reason nothing was. */
export async function openOnThisComputer(client: Pick<Api, 'devPortList' | 'localForwardStart'>, runID: string, port: number): Promise<string> {
  let url: string
  const tab = window.open('about:blank', '_blank')
  if (tab) tab.opener = null
  try {
    const { ports } = await client.devPortList({ run_id: runID })
    const found = ports.find((item) => item.port === port)
    if (!found) throw new Error(`Nothing in the session is listening on port ${port}.`)
    if (runOnly(found)) throw new Error(runOnlyReason(found))
    url = forwardURL(await client.localForwardStart(`run:${runID}`, port))
  } catch (cause) {
    tab?.close()
    throw cause
  }
  if (tab) tab.location.replace(url)
  else window.open(url, '_blank', 'noopener,noreferrer')
  return url
}
