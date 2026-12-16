import { cleanup, render, screen } from '@testing-library/react'
import { ScreenStep } from '@/components/assistant/screens/screen-step'
import type * as apiModule from '@/lib/api'
import { api } from '@/lib/api'
import { drawKinds } from '@/lib/kinds'
import type { SessionScreen } from '@/lib/session-types'

vi.mock('@/lib/api', async (importOriginal) => {
  const actual = await importOriginal<typeof apiModule>()
  const { fakeApi } = await import('@/test/fixtures')
  return { ...actual, api: fakeApi() }
})

afterEach(cleanup)

const words = 'ask me about database migrations first'
const parked: SessionScreen = { request_id: 'prs-1', kind: 'rule', state: 'parked', workspace_id: 'ws-shop',
  rule: { level: 'outside' } }

describe('ScreenStep', () => {
  it('draws a rule screen as the rule chip', async () => {
    vi.mocked(api.assistantMemoryRuleRequest).mockResolvedValue({ request_id: 'prs-1', state: 'parked', words, payload_hash: 'hash-1' })
    render(<ScreenStep screen={parked} />)
    expect(await screen.findByText(words)).toBeTruthy()
    expect(screen.getByRole('button', { name: 'Save rule' })).toBeTruthy()
  })

  it('draws a replaced item in its new state', () => {
    const { rerender } = render(<ScreenStep screen={parked} />)
    rerender(<ScreenStep screen={{ ...parked, state: 'shown', rule_id: 'rul-1', rule: { words, enforcement: 'judged' } }} />)
    expect(screen.getByText('Rule saved · I apply this myself and can miss it')).toBeTruthy()
    expect(screen.queryByRole('button', { name: 'Save rule' })).toBeNull()
  })

  it('draws a memory screen as the memory chip', () => {
    render(<ScreenStep screen={{ kind: 'memory', state: 'active', workspace_id: '',
      memory: { entry_id: 'mem-k3x9a2', path: 'lessons/merge-habits.md', version: 1, state: 'active' } }} />)
    expect(screen.getByText('lessons/merge-habits.md')).toBeTruthy()
    expect(screen.getByRole('button', { name: /Undo/ })).toBeTruthy()
  })

  it('draws every screen kind the dashboard declares, and declares no kind it makes nothing for', () => {
    const facts: Record<string, SessionScreen> = {
      'screen:rule': parked,
      'screen:memory': { kind: 'memory', state: 'active', workspace_id: '',
        memory: { entry_id: 'mem-k3x9a2', path: 'lessons/merge-habits.md', version: 1, state: 'active' } },
    }
    expect(drawKinds).toEqual(Object.keys(facts))
    for (const kind of drawKinds) {
      const { container } = render(<ScreenStep screen={facts[kind]!} />)
      expect(container.innerHTML).not.toBe('')
      cleanup()
    }
  })

  it('makes nothing for a screen kind it does not draw yet', () => {
    const { container } = render(<ScreenStep screen={{ kind: 'order', state: 'shown', workspace_id: 'ws-shop' }} />)
    expect(container.innerHTML).toBe('')
  })
})
