import { useCallback, useLayoutEffect, useRef, useState } from 'react'
import { type Api, ApiError, codeMethodNotFound } from '@/lib/api'
import type { AgentInfo } from '@/lib/types'
import { type RootState, useStore } from '@/store'

export const serverChanged = 'Cloudfield could not confirm the same server and account. Reload Cloudfield and check both before signing in.'

export function savedCodexKind(agent: AgentInfo) {
  if (agent.source !== 'shipped' || agent.name !== 'codex' || !agent.login_found) return
  const kind = agent.saved_login_kind
  if (kind === 'API key' || kind === 'ChatGPT sign-in') return kind
}

export function loginInUse(error: unknown) {
  if (error instanceof ApiError && error.code === -32003 &&
    (error.message.includes('your Codex login path is in use') || error.message.includes('your default login is in use'))) {
    return 'End sessions using your Codex login files and free any sandboxes they kept. Include sessions using your home on another account.'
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

// A reconnect can update link.status before it refreshes the displayed member.
export function useCodexLogin(client: Api, enabled: boolean) {
  const [opening] = useState(() => {
    const { identityKey, capabilities, linkStatus, info } = useStore.getState()
    return { identityKey, gateway: capabilities?.gateway, link: linkStatus?.link_key, member: info?.member.id, host: info?.tailnet_hostname }
  })
  const local = opening.gateway === 'local'
  const [changed, setChanged] = useState(false)
  const invalid = useRef(false)
  const invalidate = useCallback(() => {
    invalid.current = true
    setChanged(true)
  }, [])
  useLayoutEffect(() => {
    if (!enabled) return
    const observe = (s: RootState) => {
      if (s.identityKey !== opening.identityKey || s.capabilities?.gateway !== opening.gateway || s.staleSince !== null
        || s.info?.member.id !== opening.member || s.info?.tailnet_hostname !== opening.host
        || (local && s.linkStatus?.link_key !== opening.link)) invalidate()
    }
    observe(useStore.getState())
    return useStore.subscribe(observe)
  }, [enabled, opening, local, invalidate])
  const stillHere = useCallback(() => !invalid.current, [])

  const read = useCallback(async (checkSwitch = false) => {
    const list = await client.agentList()
    if (invalid.current) return
    const agent = list.find((item) => item.name === 'codex')
    if (checkSwitch && agent?.source === 'shipped' && agent.installed && agent.login_found && !agent.login_problem) {
      await client.agentLoginCheck('codex')
    }
    if (invalid.current) return
    const info = await client.serverInfo()
    const link = local ? (await client.localLinkStatus()).link_key : undefined
    if ((local && link !== opening.link) || info.member.id !== opening.member || info.tailnet_hostname !== opening.host) {
      invalidate()
      return
    }
    if (!invalid.current) return list
  }, [client, local, opening, invalidate])
  return { read, stillHere, changed, invalidate, link: local ? opening.link : undefined, local }
}
