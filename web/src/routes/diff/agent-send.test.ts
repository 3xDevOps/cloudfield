import { describe, expect, it } from 'vitest'
import { receipt } from '@/routes/diff/agent-send'
import { roomMessage } from '@/test/fixtures'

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
