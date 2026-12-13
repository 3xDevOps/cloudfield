import { act, fireEvent, render, screen, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { api } from '@/lib/api'
import type { Run } from '@/lib/types'
import { Board } from '@/routes/board'
import { useStore } from '@/store'
import { toRecord } from '@/store/runs'
import { alice, otherWorkspace, run, serverInfo, workspace } from '@/test/fixtures'

vi.mock('@/lib/api', async (importOriginal) => {
  const actual = await importOriginal<typeof import('@/lib/api')>()
  const { fakeApi } = await import('@/test/fixtures')
  return { ...actual, api: fakeApi() }
})

function showLanes(runs: Run[], features = serverInfo.features) {
  useStore.setState({
    workspaces: { [workspace.id]: workspace, [otherWorkspace.id]: otherWorkspace },
    activeWorkspace: workspace.id,
    capabilities: { gateway: 'remote', methods: ['*'], ws: [] },
    info: { ...serverInfo, member: alice, features },
    members: { [alice.id]: alice },
    runs: Object.fromEntries(runs.map((r) => [r.id, toRecord(r)])),
    boardViews: { [workspace.id]: 'lanes' },
    hydrated: true,
    hydrationError: null,
    route: { name: 'board', params: {} },
  })
  render(<Board />)
  return screen.getByRole('tree', { name: 'Session lanes' })
}

describe('lane label', () => {
  it('marks a protected session with a lock and no other', () => {
    const tree = showLanes([run({ id: 'run_open', task: 'open session', status: 'running' }), run({ id: 'run_locked', task: 'locked session', status: 'running', protected: true })])

    const lock = { name: 'Protected: only its owner or an admin can steer, message or close it' }
    expect(within(tree).getAllByRole('img', lock)).toHaveLength(1)
  })

  it('shows Resume on a lane that can resume, without opening its card, and again in its card', async () => {
    const tree = showLanes([
      run({ id: 'run_open', task: 'open session', status: 'running' }),
      run({ id: 'run_released', task: 'lost its sandbox', status: 'needs-attention', state: 'finished', review: 'ready', sandbox: { state: 'none' } }),
    ], ['sandbox'])
    const lane = within(tree).getByRole('treeitem', { name: /^lost its sandbox/ })

    expect(within(within(tree).getByRole('treeitem', { name: /^open session/ })).queryByRole('button', { name: 'Resume' })).toBeNull()
    await userEvent.click(within(lane).getByRole('button', { name: 'Resume' }))
    expect(api.runResume).toHaveBeenCalledWith('run_released')
    expect(screen.queryByRole('dialog')).toBeNull()

    act(() => lane.focus())
    await userEvent.keyboard('{Enter}')
    expect(within(await screen.findByRole('dialog', { name: /^lost its sandbox/ })).getByRole('button', { name: 'Resume' })).toBeDefined()
  })

  it('shows Resume on a folded family for the session it stands for', async () => {
    const tree = showLanes([
      run({ id: 'run_lead', task: 'lead the work', status: 'running', sandbox: { state: 'none' } }),
      run({ id: 'run_part', task: 'one part', status: 'running', parent_run_id: 'run_lead' }),
    ], ['sandbox'])
    const family = within(tree).getByRole('treeitem', { name: /^Session lead the work/ })
    expect(within(family).queryByRole('button', { name: 'Resume' })).toBeNull()

    act(() => family.focus())
    await userEvent.keyboard('{ArrowLeft}')
    expect(family.getAttribute('aria-expanded')).toBe('false')
    // In the line under the title, where every other lane's Resume sits.
    expect(within(within(family).getByText('1 subsession · 1 working').parentElement!).getByRole('button', { name: 'Resume' })).toBeDefined()
    await userEvent.click(within(family).getByRole('button', { name: 'Resume' }))
    expect(api.runResume).toHaveBeenCalledWith('run_lead')
    fireEvent.click(family.querySelector('[data-lane-track]')!)
    expect(within(await screen.findByRole('dialog', { name: /^Session lead the work/ })).getByRole('button', { name: 'Resume' })).toBeDefined()
  })
})
