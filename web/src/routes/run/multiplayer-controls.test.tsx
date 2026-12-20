import { render, screen } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { afterEach, expect, it, vi } from 'vitest'
import type { AgentTerminal } from '@/routes/run/agent-terminal'
import { MultiplayerControls } from '@/routes/run/multiplayer-controls'
import type { RunRecord } from '@/store/runs'
import { useStore } from '@/store'

const run = { id: 'run_1', workspace_id: 'ws_1', member_id: 'mem_1' } as RunRecord

function agent(release: () => void, holderProgress?: number): AgentTerminal {
  return {
    localControl: true,
    steerable: true,
    starting: false,
    controlUnavailable: false,
    takeover: { interaction: {}, holderProgress },
    session: { takeControl: vi.fn(), releaseControl: release, state: { connection: 'live' } },
  } as unknown as AgentTerminal
}

afterEach(() => {
  vi.restoreAllMocks()
})

it('lights the strip without dots and keeps its controls working', async () => {
  const user = userEvent.setup()
  const release = vi.fn()
  const people = vi.fn()
  render(<MultiplayerControls run={run} agent={agent(release, 0.4)} onPeople={people} />)
  const group = screen.getByRole('group', { name: 'Multiplayer controls' })
  expect(group.querySelector('.control-light')?.getAttribute('data-control-appearance')).toBe('active')
  expect(group.querySelector('[data-takeover-hold]')).not.toBeNull()
  expect(group.querySelector('[class*="control-matrix"]')).toBeNull()

  screen.getByRole('button', { name: /Release/ }).focus()
  await user.keyboard('{Enter}')
  expect(release).toHaveBeenCalledTimes(1)
  screen.getByRole('button', { name: /Multiplayer/ }).focus()
  await user.keyboard('{Enter}')
  expect(people).toHaveBeenCalledTimes(1)
})

it('fades the watcher row’s right edge while a watcher is scrolled out of it', () => {
  useStore.setState({
    roomStatus: {
      [run.id]: { workspace_id: run.workspace_id, run_id: run.id, protected: false, watchers: ['mem_2', 'mem_3', 'mem_4'], queued_steers: 0 },
    },
  })
  vi.spyOn(Element.prototype, 'scrollWidth', 'get').mockReturnValue(72)
  vi.spyOn(Element.prototype, 'clientWidth', 'get').mockReturnValue(63)
  render(<MultiplayerControls run={run} agent={agent(vi.fn())} onPeople={vi.fn()} />)
  const row = screen.getByRole('group', { name: 'Session watchers' })
  expect(row.tabIndex).toBe(0)
  expect(row.style.maskImage).toMatch(/, transparent\)$/)
})
