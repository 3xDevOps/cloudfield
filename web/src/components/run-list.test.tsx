import { fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { toast } from 'sonner'
import { RunList } from '@/components/run-list'
import { api } from '@/lib/api'
import { listedRuns } from '@/store/selectors'
import { useStore } from '@/store'
import { toRecord } from '@/store/runs'
import { alice, run, runRecords, serverInfo, stateContext, workspace } from '@/test/fixtures'

vi.mock('@/lib/api', async (importOriginal) => {
  const actual = await importOriginal<typeof import('@/lib/api')>()
  const { fakeApi } = await import('@/test/fixtures')
  return { ...actual, api: fakeApi() }
})

describe('run list', () => {
  it('marks a working row and opens it', () => {
    useStore.setState({ hydrated: true, hydrationError: null, streamDead: false })
    const listed = toRecord(run())
    const rows = listedRuns('', stateContext({ runs: runRecords(run()) }))
    const { container } = render(<RunList runs={rows} empty="No sessions yet" />)

    expect(within(container).getByText('Working').closest('[data-slot="state-badge"]')?.getAttribute('data-tone')).toBe('working')

    fireEvent.click(screen.getByText('rewrite the checkout flow'))

    expect(useStore.getState().route).toEqual({
      name: 'run',
      params: { runId: listed.id },
    })
  })

  it('shows the whole state detail and a two-line title, with the detail above the open overlay', () => {
    useStore.setState({ hydrated: true, hydrationError: null, streamDead: false })
    const asking = run({ task: 'ask about the schema', mode: 'headless', status: 'needs-attention', state: 'needs-you', reason: 'blocked: no database access' })
    render(<RunList runs={listedRuns('', stateContext({ runs: runRecords(asking) }))} empty="No sessions yet" />)
    const detail = screen.getByText('Blocked: no database access')

    // jsdom has no layout: the detail wraps rather than truncates, and only its own text sits above the overlay, so
    // its tooltip shows and a click beside it still opens the session.
    expect(detail.closest('[data-slot="card-controls"]')).not.toBeNull()
    expect(detail.className).not.toMatch(/(^|\s)truncate(\s|$)/)
    expect(detail.className).toContain('w-fit')
    expect(screen.getByRole('button', { name: 'ask about the schema' }).className).toContain('line-clamp-2')
  })

  it('opens the session from its state, detail, time and missing branch, but not from a branch', () => {
    const away = { name: 'overview', params: {} } as const
    useStore.setState({ hydrated: true, hydrationError: null, streamDead: false, route: away })
    const asking = run({ task: 'ask about the schema', mode: 'headless', status: 'needs-attention', state: 'needs-you', reason: 'blocked: no database access' })
    const branchless = run({ id: 'run_branchless', task: 'sketch a plan', branch: '' })
    const { container } = render(<RunList runs={listedRuns('', stateContext({ runs: runRecords(asking, branchless) }))} empty="No sessions yet" />)

    fireEvent.click(screen.getByText(asking.branch))
    expect(useStore.getState().route).toEqual(away)

    const row = screen.getByText('ask about the schema').closest('li')!
    for (const target of [
      screen.getByText('Blocked: no database access'),
      within(row).getByText('Needs you'),
      row.querySelector('time')!,
    ]) {
      useStore.setState({ route: away })
      fireEvent.click(target)
      expect(useStore.getState().route).toEqual({ name: 'run', params: { runId: asking.id } })
    }
    useStore.setState({ route: away })
    fireEvent.click(within(container).getByText('No branch assigned'))
    expect(useStore.getState().route).toEqual({ name: 'run', params: { runId: branchless.id } })
  })
})

describe('run list Resume', () => {
  it('shows Resume on a row that can resume, resumes from it, and toasts a refusal in the server\'s words', async () => {
    const ended = run({ id: 'run_ended', task: 'tidy the readme', status: 'merged', sandbox: { state: 'none' } })
    useStore.setState({
      hydrated: true,
      hydrationError: null,
      streamDead: false,
      route: { name: 'overview', params: {} },
      info: { ...serverInfo, member: alice, features: ['sandbox'] },
      workspaces: { [workspace.id]: workspace },
      capabilities: { gateway: 'remote', methods: ['*'], ws: [] },
    })
    render(<RunList runs={listedRuns('', stateContext({ runs: runRecords(run(), ended) }))} empty="No sessions yet" />)
    const rowOf = (task: string) => within(screen.getByRole('button', { name: task }).closest('li')!)

    expect(rowOf('rewrite the checkout flow').queryByRole('button', { name: 'Resume' })).toBeNull()
    await userEvent.click(rowOf('tidy the readme').getByRole('button', { name: 'Resume' }))
    expect(api.runResume).toHaveBeenCalledWith('run_ended')
    expect(useStore.getState().route.name).toBe('overview')

    vi.mocked(api.runResume).mockRejectedValueOnce(new Error('run.resume: live session limit reached'))
    const failed = vi.spyOn(toast, 'error')
    await userEvent.click(rowOf('tidy the readme').getByRole('button', { name: 'Resume' }))
    await waitFor(() => expect(failed).toHaveBeenCalledWith('Resume failed: live session limit reached'))
  })
})

describe('run list child runs', () => {
  const family = [
    run({ id: 'run_parent', task: 'integrate' }),
    run({ id: 'run_c1', task: 'child one', parent_run_id: 'run_parent' }),
    run({ id: 'run_c2', task: 'child two', parent_run_id: 'run_parent' }),
    run({ id: 'run_solo', task: 'unrelated' }),
    run({ id: 'run_orphan', task: 'orphan child', parent_run_id: 'run_gone' }),
  ]

  function renderFamily() {
    useStore.setState({ hydrated: true, hydrationError: null, streamDead: false, route: { name: 'overview', params: {} } })
    const rows = listedRuns('', stateContext({ runs: runRecords(...family) }))
    return render(<RunList runs={rows} empty="No sessions yet" />)
  }

  it('nests child runs under their parent and keeps every other run top-level', () => {
    renderFamily()
    const children = screen.getByRole('list', { name: 'Subsessions of integrate' })

    expect(within(children).getByText('child one')).toBeDefined()
    expect(within(children).getByText('child two')).toBeDefined()
    expect(within(children).queryByText('orphan child')).toBeNull()
    expect(within(children).queryByText('unrelated')).toBeNull()
    for (const task of ['integrate', 'child one', 'child two', 'unrelated', 'orphan child']) {
      expect(screen.getByText(task)).toBeDefined()
    }
  })

  it('collapses and expands the child runs of one parent', () => {
    renderFamily()
    fireEvent.click(screen.getByRole('button', { name: 'Hide 2 subsessions' }))

    expect(screen.queryByRole('list', { name: 'Subsessions of integrate' })).toBeNull()
    expect(screen.getByText('orphan child')).toBeDefined()
    expect(useStore.getState().route.name).not.toBe('run')

    fireEvent.click(screen.getByRole('button', { name: 'Show 2 subsessions' }))
    expect(screen.getByRole('list', { name: 'Subsessions of integrate' })).toBeDefined()
  })

  it('opens a nested child run', () => {
    renderFamily()
    fireEvent.click(screen.getByText('child two'))

    expect(useStore.getState().route).toEqual({ name: 'run', params: { runId: 'run_c2' } })
  })
})

describe('run list family ordering', () => {
  const runs = [
    run({ id: 'run_solo', task: 'solo', created_at: '2026-08-14T10:00:00Z' }),
    run({ id: 'run_parent', task: 'integrate', created_at: '2026-08-14T10:01:00Z' }),
    run({ id: 'run_ask', task: 'asking child', parent_run_id: 'run_parent', mode: 'headless', status: 'needs-attention', state: 'needs-you', reason: 'blocked: no database access', created_at: '2026-08-14T10:02:00Z' }),
    run({ id: 'run_busy', task: 'busy child', parent_run_id: 'run_parent', created_at: '2026-08-14T10:03:00Z' }),
  ]

  function renderAsking() {
    useStore.setState({ hydrated: true, hydrationError: null, streamDead: false, route: { name: 'overview', params: {} } })
    const ctx = stateContext({ runs: runRecords(...runs) })
    return render(<RunList runs={listedRuns('', ctx)} empty="No sessions yet" />)
  }

  it('places a tree where its earliest member sits', () => {
    renderAsking()
    const top = screen.getAllByRole('listitem').filter((item) => item.parentElement?.getAttribute('aria-label') === null)

    expect(within(top[0]).getByText('integrate')).toBeDefined()
    expect(within(top[1]).getByText('solo')).toBeDefined()
  })

  it('keeps a child run that needs you visible when its parent is folded', () => {
    renderAsking()
    fireEvent.click(screen.getByRole('button', { name: 'Hide 1 subsession' }))

    expect(screen.getByText('asking child')).toBeDefined()
    expect(screen.queryByText('busy child')).toBeNull()
    expect(screen.getByRole('button', { name: 'Show 1 subsession' }).getAttribute('aria-expanded')).toBe('false')
  })

  it('offers no fold when every child run needs you', () => {
    useStore.setState({ hydrated: true, hydrationError: null, streamDead: false, route: { name: 'overview', params: {} } })
    const asking = runs.filter((item) => item.id !== 'run_busy')
    render(<RunList runs={listedRuns('', stateContext({ runs: runRecords(...asking) }))} empty="No sessions yet" />)

    expect(screen.getByText('asking child')).toBeDefined()
    expect(screen.queryByRole('button', { name: /^(Hide|Show) / })).toBeNull()
  })
})

describe('run list empty states', () => {
  it('claims a retry while one is actually coming', () => {
    useStore.setState({
      hydrated: false,
      hydrationError: 'fetch failed',
      streamDead: false,
    })
    render(<RunList runs={[]} empty="No sessions yet" />)
    expect(screen.getByText('Cannot reach the server. Retrying.')).toBeDefined()
  })

  it('names the dead token once the stream has stopped for good', () => {
    useStore.setState({
      hydrated: false,
      hydrationError:
        'a valid gateway token is required; restart `cloudfield gui` for a fresh URL',
      streamDead: true,
    })
    render(<RunList runs={[]} empty="No sessions yet" />)
    expect(screen.getByText(/cloudfield gui/)).toBeDefined()
    expect(screen.queryByText(/Retrying/)).toBeNull()
  })

  it('offers no launch of its own when there are no sessions', () => {
    useStore.setState({ hydrated: true, hydrationError: null, streamDead: false })
    render(<RunList runs={[]} empty="No sessions yet" />)
    expect(screen.getByRole('heading', { name: 'No sessions yet' })).toBeDefined()
    expect(screen.queryByRole('button', { name: 'New session' })).toBeNull()
  })

  it('gives a taskless TUI run a placeholder title', () => {
    useStore.setState({ hydrated: true, hydrationError: null, streamDead: false })
    render(
      <RunList
        runs={listedRuns('', stateContext({ runs: runRecords(run({ task: '' })) }))}
        empty="No sessions yet"
      />,
    )
    expect(screen.getByText('Untitled session')).toBeDefined()
  })
})
