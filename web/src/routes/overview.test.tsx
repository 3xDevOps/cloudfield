import { act, fireEvent, render, screen } from '@testing-library/react'
import '@/routes/overview'
import { api } from '@/lib/api'
import { lookupRoute } from '@/routes/registry'
import { useStore } from '@/store'
import { alice, run, runHistory, serverInfo, workspace } from '@/test/fixtures'

describe('All workspaces', () => {
  beforeEach(() => {
    useStore.setState({ ...useStore.getInitialState(), info: serverInfo, members: { [alice.id]: alice }, workspaces: { [workspace.id]: workspace } }, true)
  })

  // The page lists the sessions the store holds: its count says so while the server has more, and the footer reads them.
  it('marks its count as partial and reads older sessions on request', async () => {
    const page = { runs: [run({ id: 'run_old', task: 'landed last month', status: 'merged' })], history: [runHistory({ finished: 2 })] }
    const read = vi.spyOn(api, 'runList').mockResolvedValue(page)
    act(() => useStore.getState().setRuns([run(), run({ id: 'run_done', status: 'merged' })], [runHistory({ finished: 2, next_before: '5.run_done' })]))
    const Overview = lookupRoute('overview')!
    render(<Overview params={{}} />)

    expect(screen.getByText('2 sessions shown')).toBeDefined()
    fireEvent.click(screen.getByRole('button', { name: 'Show older (1)' }))
    expect(await screen.findByText('landed last month')).toBeDefined()
    expect(read).toHaveBeenCalledExactlyOnceWith({ workspace_id: workspace.id, archived: false, top_level: true, ancestors: true, before: '5.run_done' })
    // The page read was the last: the count is whole again.
    expect(screen.getByText('3 sessions')).toBeDefined()
    expect(screen.queryByRole('button', { name: /Show older/ })).toBeNull()
  })
})
