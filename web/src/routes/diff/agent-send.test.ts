import { renderHook } from '@testing-library/react'
import { describe, expect, it } from 'vitest'
import { receipt, useAgentSend } from '@/routes/diff/agent-send'
import type { AgentTerminal } from '@/routes/run/agent-terminal'
import { useStore } from '@/store'
import { toRecord } from '@/store/runs'
import { alice, roomMessage, run, serverInfo, workspace } from '@/test/fixtures'

describe('receipt', () => {
  it('says what a message the agent has not taken waits for', () => {
    const queued = roomMessage({ state: 'sent', agent_delivery: 'queued' })
    expect(receipt(queued, '2 comments', 'Claude').text).toBe('Sent 2 comments to Claude, queued behind its current turn.')
    expect(receipt({ ...queued, awaits_conversation: true }, '2 comments', 'Claude').text).toBe('Sent 2 comments to Claude, held until a conversation opens.')
    expect(receipt({ ...queued, cause: 'sandbox' }, '2 comments', 'Claude').text).toBe('Sent 2 comments to Claude, held until the session’s sandbox is up.')
    expect(receipt({ ...queued, cause: 'agent_not_running' }, '2 comments', 'Claude').text).toBe('Sent 2 comments to Claude, held until the agent runs again.')
    expect(receipt({ ...queued, cause: 'sandbox', agent_delivery: 'delivered' }, '2 comments', 'Claude').text).toBe('Sent 2 comments to Claude.')
  })
})

describe('useAgentSend', () => {
  it('sends nothing into an ended session, which only Chat resumes to send', () => {
    useStore.setState({
      info: { ...serverInfo, member: alice, features: ['sandbox'] },
      capabilities: { gateway: 'remote', methods: ['*'], ws: [] },
      workspaces: { [workspace.id]: workspace },
      members: { [alice.id]: alice },
    })
    const ended = toRecord(run({ status: 'merged', sandbox: { state: 'none' } }))
    const { result } = renderHook(() => useAgentSend(ended, { steerable: false } as AgentTerminal))
    expect(result.current.blocked).toBe('This session has ended. Resume it to send this.')
  })
})
