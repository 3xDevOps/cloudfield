import { act, fireEvent, render, screen, waitFor } from '@testing-library/react'
import { api } from '@/lib/api'
import { SubsessionsNotice } from '@/routes/run/subsessions-notice'
import { useStore } from '@/store'
import { run } from '@/test/fixtures'

describe('SubsessionsNotice', () => {
  beforeEach(() => useStore.setState(useStore.getInitialState(), true))

  // The Session tree and the Trace list the subsessions the store holds: the line says some are missing and reads them.
  it('reads the first page when shown, then counts what is left and reads on request', async () => {
    const lead = run({ id: 'run_lead', subsessions: { finished: 250, failed: 1 } })
    const page = (from: number, next?: string) => ({
      runs: [
        { ...lead, subsessions: { finished: 250, failed: 1, next_before: next } },
        ...Array.from({ length: 100 }, (_, i) => run({ id: `run_child_${from + i}`, status: 'merged', parent_run_id: 'run_lead' })),
      ],
    })
    const read = vi.spyOn(api, 'runList').mockImplementation(async (params = {}) => (params.before ? page(100) : page(0, '3.run_child_99')))
    act(() => useStore.getState().setRuns([lead], []))
    render(<SubsessionsNotice run={useStore.getState().runs.run_lead} />)

    // The count renders with the page; the button is enabled once the read settles, and a click before that is ignored.
    const more = await waitFor(() => {
      const button = screen.getByRole('button', { name: 'Show older (150)' })
      expect(button).toHaveProperty('disabled', false)
      return button
    })
    expect(read).toHaveBeenCalledExactlyOnceWith({ parents: ['run_lead'], ancestors: true })
    expect(screen.getByRole('status').textContent).toContain('Older subsessions not loaded')

    fireEvent.click(more)
    expect(await screen.findByRole('button', { name: 'Show older (50)' })).toBeDefined()
    expect(read).toHaveBeenLastCalledWith({ parents: ['run_lead'], ancestors: true, before: '3.run_child_99' })
  })

  it('shows nothing once every subsession is held', () => {
    act(() => useStore.getState().setRuns([run({ id: 'run_lead' }), run({ id: 'run_child', status: 'merged', parent_run_id: 'run_lead' })], []))
    render(<SubsessionsNotice run={useStore.getState().runs.run_lead} />)
    expect(screen.queryByRole('status')).toBeNull()
  })
})
