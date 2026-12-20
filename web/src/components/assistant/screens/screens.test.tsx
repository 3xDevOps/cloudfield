import { cleanup, render, screen } from '@testing-library/react'
import { ScreenStep } from '@/components/assistant/screens/screen-step'
import type * as apiModule from '@/lib/api'
import { api } from '@/lib/api'
import { drawKinds } from '@/lib/kinds'
import type { SessionItem, SessionScreen } from '@/lib/session-types'
import { latestScreens, rowsOfTurn, type SessionRow } from '@/store/session-rows'
import { item, resetItems } from '@/test/acp-stream'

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
    expect(screen.getByText('Rule saved / I apply this myself and can miss it')).toBeTruthy()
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
      'screen:recommend': { request_id: 'prs-2', kind: 'recommend', state: 'shown', workspace_id: 'ws-shop', question_ids: ['q-1'], option: 'a' },
      'screen:order': { request_id: 'prs-3', kind: 'order', state: 'shown', workspace_id: 'ws-shop', question_ids: ['q-1'], lines: ['Migration first'] },
      'screen:open': { request_id: 'prs-4', kind: 'open', state: 'shown', workspace_id: 'ws-shop', target: { kind: 'page', page: 'memory' } },
    }
    expect(drawKinds).toEqual(Object.keys(facts))
    for (const kind of drawKinds) {
      const { container } = render(<ScreenStep screen={facts[kind]!} />)
      expect(container.innerHTML).not.toBe('')
      cleanup()
    }
  })

  it('makes nothing for a screen kind it does not draw yet', () => {
    const { container } = render(<ScreenStep screen={{ kind: 'decide', state: 'shown', workspace_id: 'ws-shop' }} />)
    expect(container.innerHTML).toBe('')
  })
})

describe('a replacement screen item with replaces', () => {
  const replacements: Record<string, SessionScreen> = {
    dismissed: { request_id: 'prs-1', kind: 'rule', state: 'dismissed', workspace_id: 'ws-shop' },
    closed: { request_id: 'prs-1', kind: 'rule', state: 'closed', workspace_id: 'ws-shop' },
    saved: { request_id: 'prs-1', kind: 'rule', state: 'shown', workspace_id: 'ws-shop', rule_id: 'rul-1', rule: { words, enforcement: 'judged' } },
  }
  const screenRow = (later: SessionScreen) => {
    resetItems()
    const items: SessionItem[] = [item('turn_start', 1), item('screen', 1, { screen: parked }), item('screen', 1, { screen: later }), item('turn_end', 1)]
    const rows = latestScreens(rowsOfTurn({ turn: 1, items, closed: true }))
    return rows.filter((row): row is Extract<SessionRow, { kind: 'screen' }> => row.kind === 'screen')
  }

  for (const [name, later] of Object.entries(replacements)) {
    it(`makes the same row and draws the same ${name} chip as the item without it`, () => {
      const marked: SessionScreen = Object.assign({}, later, { replaces: true })
      const plain = screenRow(later)
      const withField = screenRow(marked)
      expect(plain).toHaveLength(1)
      expect(withField).toHaveLength(1)
      const { screen: plainScreen, ...plainRow } = plain[0]!
      const { screen: markedScreen, ...markedRow } = withField[0]!
      expect(markedRow).toEqual(plainRow)
      expect(markedScreen).toEqual({ ...plainScreen, replaces: true })
      const drawn = render(<ScreenStep screen={plainScreen} />).container.innerHTML
      cleanup()
      expect(render(<ScreenStep screen={markedScreen} />).container.innerHTML).toBe(drawn)
    })
  }
})
