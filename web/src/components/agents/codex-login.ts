import { useCallback, useLayoutEffect, useRef, useState } from 'react'
import { type Api, ApiError, codeMethodNotFound } from '@/lib/api'
import { type Capability, capability } from '@/lib/capability'
import { allowed } from '@/lib/permissions'
import type { AgentInfo, AgentLogin, ServerInfo } from '@/lib/types'
import { type RootState, useStore } from '@/store'

export const serverChanged = 'Cloudfield could not confirm the same server and account. Reload Cloudfield and check both before signing in.'

function namedSupported(info: ServerInfo | null) {
  return !!info?.member.id && info.features?.includes('codex-logins') === true && allowed('launch', info.member)
}

export function useNamedCodex() {
  return useStore((s) => namedSupported(s.info) && s.staleSince === null && capability(s.capabilities).hasMethod('agent.login.list'))
}

export function codexDevice(caps: Capability) {
  return caps.hasWS('terminal') && caps.hasMethod('agent.login.add') && caps.hasMethod('agent.login.result') && caps.hasMethod('agent.login.cancel')
}

export function codexMethod(login: AgentLogin) {
  if (login.kind === 'api_key') return 'API key / billed per use'
  if (login.kind === 'subscription') return 'ChatGPT'
  return 'Unknown sign-in method'
}

export const codexBusy = 'End sessions using this login and wait for their sandboxes to be removed. Check queued subsessions too. List active sessions with cloudfield agent logins codex --json.'

export function savedCodexKind(agent: AgentInfo) {
  if (agent.source !== 'shipped' || agent.name !== 'codex' || !agent.login_found) return
  const kind = agent.saved_login_kind
  if (kind === 'API key' || kind === 'ChatGPT sign-in') return kind
}

export function loginInUse(error: unknown) {
  if (error instanceof ApiError && error.code === -32003 &&
    (error.message.includes('your Codex login path is in use') || error.message.includes('your default login is in use'))) {
    return 'End sessions using your Codex login files. Include sessions using your home on another account.'
  }
}

export const codexCheckUnsupported = 'Ask an admin to update the Cloudfield server before replacing your Codex login. This version cannot check which sessions use it.'

export function codexCheckFailure(error: unknown) {
  if (error instanceof ApiError && (
    (error.code === -32602 && error.message.includes('agent must be claude')) ||
    (error.code === codeMethodNotFound && error.message.includes('agent.login.check'))
  )) return codexCheckUnsupported
  return loginInUse(error) ?? 'Could not check the current Codex login. Check your connection and retry.'
}

export function sameCodexLogin(a: AgentInfo, b: AgentInfo) {
  return b.source === 'shipped' && b.installed === true && a.login_found === b.login_found
    && a.login_problem === b.login_problem && savedCodexKind(a) === savedCodexKind(b)
    && a.api_key_login === b.api_key_login && a.login_command === b.login_command
}

function captureBinding() {
  const { identityKey, connectionEpoch, capabilities, linkStatus, info } = useStore.getState()
  return { identityKey, connectionEpoch, gateway: capabilities?.gateway, link: linkStatus?.link_key, member: info?.member.id, host: info?.tailnet_hostname }
}

// A restored draft can mount before live hydration supplies the local link.
export function useCodexLogin(client: Api, enabled: boolean, mode: 'default' | 'named' | 'picker' = 'default') {
  const named = mode !== 'default'
  const waiting = useStore((s) => mode === 'picker' && (s.staleSince !== null || !s.info || !s.capabilities
    || (s.capabilities.gateway === 'local' && !s.linkStatus?.link_key)))
  const [opening, setOpening] = useState(() => mode === 'picker' ? undefined : captureBinding())
  const local = opening?.gateway === 'local'
  const [changed, setChanged] = useState(false)
  const invalid = useRef(false)
  const invalidate = useCallback(() => {
    invalid.current = true
    setChanged(true)
  }, [])
  useLayoutEffect(() => {
    if (!enabled) {
      if (mode === 'picker') {
        setOpening(undefined)
        invalid.current = false
        setChanged(false)
      }
      return
    }
    if (!opening) {
      if (!waiting) setOpening(captureBinding())
      return
    }
    const observe = (s: RootState) => {
      if (named && (s.connectionEpoch !== opening.connectionEpoch || !namedSupported(s.info) || !capability(s.capabilities).hasMethod('agent.login.list'))) invalidate()
      if (s.identityKey !== opening.identityKey || s.capabilities?.gateway !== opening.gateway || s.staleSince !== null
        || s.info?.member.id !== opening.member || s.info?.tailnet_hostname !== opening.host
        || (local && s.linkStatus?.link_key !== opening.link)) invalidate()
    }
    observe(useStore.getState())
    return useStore.subscribe(observe)
  }, [enabled, opening, local, invalidate, named, mode, waiting])
  const stillHere = useCallback(() => !invalid.current, [])

  const read = useCallback(async (checkSwitch = false) => {
    if (!opening || invalid.current) return
    const list = await client.agentList()
    if (invalid.current) return
    const agent = list.find((item) => item.name === 'codex')
    if (checkSwitch && agent?.source === 'shipped' && agent.installed && agent.login_found && !agent.login_problem) {
      await client.agentLoginCheck('codex')
    }
    if (invalid.current) return
    const info = await client.serverInfo()
    const link = local ? (await client.localLinkStatus()).link_key : undefined
    if ((named && !namedSupported(info)) || (local && link !== opening.link) || info.member.id !== opening.member || info.tailnet_hostname !== opening.host) {
      invalidate()
      return
    }
    if (!invalid.current) return list
  }, [client, local, opening, invalidate, named])
  return { read, stillHere, changed, invalidate, link: local ? opening?.link : undefined, local, waiting, bound: !!opening }
}
