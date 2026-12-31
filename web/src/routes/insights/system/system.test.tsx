import { act, cleanup, fireEvent, render, screen, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { preloadChunks } from '@/components/lazy-chunk'
import { ApiError } from '@/lib/api'
import type { Api } from '@/lib/api'
import { InsightsRoute } from '@/routes/insights'
import { useStore } from '@/store'
import { useKeptAnswers } from '@/store/kept'
import { alice, fakeApi, run, serverInfo, systemContainer, systemStats, workspace } from '@/test/fixtures'

function renderSystem(over: Partial<Api> = {}) {
  useKeptAnswers.setState({}, true)
  useStore.setState({
    workspaces: { [workspace.id]: workspace },
    info: { ...serverInfo, member: alice },
    capabilities: { gateway: 'remote', methods: ['*'], ws: ['events', 'attach'] },
    connection: 'live',
    hydrated: true,
    route: { name: 'insights', params: { tab: 'system' } },
  })
  const client = fakeApi({ systemStats: vi.fn(async () => systemStats()), ...over })
  render(<InsightsRoute params={{ tab: 'system' }} client={client} />)
  return client
}

const rows = () => within(screen.getByRole('list', { name: 'Sandboxes by usage' })).getAllByRole('listitem')

beforeAll(() => preloadChunks())
beforeEach(() => {
  vi.spyOn(HTMLElement.prototype, 'getBoundingClientRect').mockReturnValue({ width: 900, height: 340, x: 0, y: 0, top: 0, left: 0, right: 900, bottom: 340, toJSON: () => ({}) })
})
afterEach(() => vi.restoreAllMocks())

describe('system tab', () => {
  it('shows six tile placeholders and keeps the sentence for assistive technology', async () => {
    renderSystem({ systemStats: vi.fn(() => new Promise<never>(() => {})) })

    const sentence = await screen.findByText('Reading system stats…')
    expect(sentence.parentElement!.querySelectorAll('[data-slot="skeleton"]')).toHaveLength(6)
  })

  it('shows the host figures as tiles', async () => {
    const client = renderSystem()
    const cpu = await screen.findByRole('group', { name: 'CPU' })

    expect(cpu.textContent).toContain('41%')
    expect(cpu.textContent).toContain('8 cores / load 3.25')
    const memory = screen.getByRole('group', { name: 'Memory' })
    expect(memory.textContent).toContain('50%')
    expect(memory.textContent).toContain('8.0 GB of 16 GB / swap 0 B of 2.0 GB')
    expect(screen.getByRole('group', { name: 'Disk' }).textContent).toContain('25%')
    expect(screen.getByRole('group', { name: 'Network' }).textContent).toContain('↓ 117 KB/s ↑ 29 KB/s')
    expect(screen.getByRole('group', { name: 'Sandboxes' }).textContent).toContain('9 running8 sessions / 1 environment / up 3d 4h')
    expect(screen.getByRole('group', { name: 'Pressure' }).textContent).toContain('Pressure2.0%CPU 2.0%, memory 0.0%, I/O 0.5%')
    expect(screen.getByRole('status').textContent).toBe('Live / every 5 s')
    expect(client.systemStats).toHaveBeenCalledWith({ since_ms: 0 }, expect.any(AbortSignal))
  })

  it('filters the ranked list to the Other runs slice and clears it', async () => {
    renderSystem()
    await screen.findByRole('list', { name: 'Sandboxes by usage' })
    expect(rows()).toHaveLength(9)
    expect(rows()[0]!.textContent).toContain('rewrite the checkout flow')

    fireEvent.click(within(screen.getByRole('list', { name: 'Slices' })).getByRole('button', { name: /Other sessions/ }))

    expect(screen.getByText('Showing 7 sessions in Other sessions')).toBeDefined()
    expect(rows()).toHaveLength(7)
    expect(screen.queryByText('Cloudfield server, Docker and host processes')).toBeNull()

    fireEvent.click(screen.getByRole('button', { name: 'Show all' }))
    expect(rows()).toHaveLength(9)
  })

  it('piles sandboxes by the memory they use, with no share of the machine, and narrows the list to a range', async () => {
    const gib = 1024 ** 3
    renderSystem({
      systemStats: vi.fn(async () => systemStats({
        containers: [
          systemContainer({ memory_bytes: 7 * gib }),
          systemContainer({ owner_id: 'run_vm', title: 'session in a VM', memory_bytes: gib / 2, host_memory_bytes: 4 * gib }),
        ],
      })),
    })
    await screen.findByRole('list', { name: 'Sandboxes by usage' })
    await userEvent.click(screen.getByRole('tab', { name: 'Memory' }))

    const panel = screen.getByRole('region', { name: 'Resources by session' })
    expect(panel.textContent).toContain('7.5 GBin use by 2 sandboxes')
    expect(panel.textContent).not.toContain('of host')
    expect(panel.textContent).not.toContain('16 GB')
    expect(rows()[0]!.textContent).toContain('7.0 GB of 8.0 GB limitNear limit')
    expect(rows()[1]!.textContent).toContain('512 MB of 8.0 GB limitVM holds 4.0 GB on the server')
    expect(rows()[1]!.querySelector('[data-slot="progress-fill"]')!.className, 'a polled value never glides').toContain('transition-none')

    const piles = within(screen.getByRole('group', { name: 'Sandboxes by memory used' }))
    await userEvent.click(piles.getByRole('button', { name: '0-1 GB, 1 sandbox' }))
    expect(screen.getByText('Showing 1 sandbox using 0-1 GB')).toBeDefined()
    expect(rows().map((row) => row.textContent)).toEqual([expect.stringContaining('session in a VM')])
    await userEvent.click(screen.getByRole('button', { name: 'Show all' }))
    expect(rows()).toHaveLength(2)

    await userEvent.hover(piles.getByRole('button', { name: /^session in a VM, / }))
    fireEvent.click((await screen.findByRole('tooltip')).parentElement!)
    expect(screen.queryByText(/^Showing 1 sandbox/), 'a click on a tooltip picks no range').toBeNull()

    await userEvent.click(piles.getByRole('button', { name: /^session in a VM, / }))
    expect(useStore.getState().route).toEqual({ name: 'run', params: { runId: 'run_vm' } })
  })

  it('drops a picked range the next poll leaves out of the scale, and keeps focus on a dot that moves', async () => {
    vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout'] })
    try {
      const mib = 1024 ** 2
      let use = [100, 200, 1400]
      renderSystem({
        systemStats: vi.fn(async () => systemStats({ containers: use.map((mb, i) => systemContainer({ owner_id: `run_${i}`, title: `task ${i}`, memory_bytes: mb * mib })) })),
      })
      await act(() => vi.advanceTimersByTimeAsync(0))
      fireEvent.mouseDown(screen.getByRole('tab', { name: 'Memory' }))
      const plot = within(screen.getByRole('group', { name: 'Sandboxes by memory used' }))
      fireEvent.click(plot.getByRole('button', { name: '0-128 MB, 1 sandbox' }))
      expect(rows()).toHaveLength(1)
      act(() => plot.getByRole('button', { name: /^task 1, / }).focus())

      use = [100, 700, 1600]
      await act(() => vi.advanceTimersByTimeAsync(5000))

      expect(plot.getByRole('button', { name: '0-256 MB, 1 sandbox' }).getAttribute('aria-pressed')).toBe('false')
      expect(rows()).toHaveLength(3)
      expect(document.activeElement).toBe(plot.getByRole('button', { name: /^task 1, / }))

      use = [100, 200, 1400]
      await act(() => vi.advanceTimersByTimeAsync(5000))
      expect(rows(), 'the old range does not come back on its own').toHaveLength(3)

      use = [100]
      await act(() => vi.advanceTimersByTimeAsync(5000))
      use = [100, 200]
      await act(() => vi.advanceTimersByTimeAsync(5000))
      expect(plot.getByRole('button', { name: /^task 1, / })).toBeDefined()
      expect(document.activeElement, 'a dot that left takes no focus when it returns').toBe(document.body)
    } finally {
      vi.useRealTimers()
    }
  })

  it('says how many sandboxes a full pile had no room to draw', async () => {
    vi.mocked(HTMLElement.prototype.getBoundingClientRect).mockReturnValue({ width: 90, height: 200 } as DOMRect)
    renderSystem({
      systemStats: vi.fn(async () => systemStats({ containers: Array.from({ length: 200 }, (_, i) => systemContainer({ owner_id: `run_${i}`, title: `idle ${i}`, memory_bytes: 1024 ** 2 * (i % 100) })) })),
    })
    await userEvent.click(await screen.findByRole('tab', { name: 'Memory' }))
    const plot = await screen.findByRole('group', { name: 'Sandboxes by memory used' })
    const more = Number(within(plot).getByText(/^\+\d+ more$/).textContent!.match(/\d+/)![0])
    expect(more).toBeGreaterThan(0)
    expect(plot.querySelectorAll('[data-point]')).toHaveLength(200 - more)
    expect(plot.querySelectorAll('[data-point][tabindex="0"]'), 'the chart stays one tab stop').toHaveLength(1)
    expect(within(plot).getByRole('button', { name: '0-128 MB, 200 sandboxes' })).toBeDefined()
  })

  it('opens the run behind a row', async () => {
    renderSystem()
    await screen.findByRole('list', { name: 'Sandboxes by usage' })

    fireEvent.click(within(rows()[0]!).getByRole('button'))

    expect(useStore.getState().route).toEqual({ name: 'run', params: { runId: 'run_1' } })
  })

  it("opens only the viewer's own environment", async () => {
    renderSystem()
    await screen.findByRole('list', { name: 'Sandboxes by usage' })
    expect(rows()[1]!.textContent).toContain('Environment sandbox')
    expect(within(rows()[1]!).queryByRole('button')).toBeNull()
    cleanup()

    renderSystem({
      systemStats: vi.fn(async () => systemStats({
        containers: [systemContainer({ owner_kind: 'member', owner_id: alice.id, member_id: alice.id, title: undefined, status: undefined })],
      })),
    })
    await screen.findByRole('list', { name: 'Sandboxes by usage' })
    fireEvent.click(within(rows()[0]!).getByRole('button'))
    expect(useStore.getState().route).toEqual({ name: 'environment', params: {} })
  })

  it('opens again on the last numbers while it reads them again', async () => {
    renderSystem()
    await screen.findByRole('group', { name: 'CPU' })
    cleanup()
    render(<InsightsRoute params={{ tab: 'system' }} client={fakeApi({ systemStats: vi.fn(() => new Promise<never>(() => {})) })} />)
    expect(screen.getByRole('group', { name: 'CPU' }).textContent).toContain('41%')
  })

  it('starts over when the signed-in identity changes', async () => {
    const client = renderSystem()
    await screen.findByRole('list', { name: 'Sandboxes by usage' })
    const read = vi.mocked(client.systemStats)
    read.mockClear()
    read.mockImplementation(async () => systemStats({ containers: [], others: undefined }))

    act(() => useStore.setState({ identityKey: 'another-server' }))

    expect(await screen.findByText('No sandboxes are running.')).toBeDefined()
    expect(read).toHaveBeenCalledWith({ since_ms: 0 }, expect.any(AbortSignal))
  })

  it('says so when the server cannot report stats, and still shows storage', async () => {
    renderSystem({ systemStats: vi.fn(async () => { throw new ApiError(404, 'system.stats: not found') }) })

    expect(await screen.findByText('This server does not report system stats. Update the server to see them.')).toBeDefined()
    expect(screen.getByRole('region', { name: 'Storage' })).toBeDefined()
  })

  it("lists each session's size in a closed list in Storage to a tenth, largest first, with its limit or as a kept checkout, and opens it", async () => {
    const gib = 1024 ** 3
    renderSystem()
    act(() => {
      useStore.getState().upsertRun(run({ id: 'run_1' }))
      useStore.setState((s) => ({ info: { ...s.info!, disk: { ...serverInfo.disk!, sessions: [
        { run_id: 'run_near', bytes: 27.6 * gib, limit_bytes: 32 * gib },
        { run_id: 'run_1', bytes: 20 * gib, limit_bytes: 32 * gib },
        { run_id: 'run_kept', bytes: 3 * gib, kept: true },
      ] } } }))
    })
    expect(screen.queryByRole('list', { name: 'Sessions by size' })).toBeNull()
    fireEvent.click(screen.getByRole('button', { name: 'All 3 sessions' }))
    const sessions = within(await screen.findByRole('list', { name: 'Sessions by size' })).getAllByRole('listitem')
    expect(sessions.map((row) => row.textContent)).toEqual(['run_near27.6 GB of 32.0 GB', 'rewrite the checkout flow20.0 GB of 32.0 GB', 'run_kept3.0 GB checkout, sandbox removed'])
    const size = (row: HTMLElement) => within(row).getByText(/ GB/).parentElement!
    expect(size(sessions[0]!).className, 'from 80 percent of its limit').toContain('text-state-warning')
    expect(size(sessions[0]!).querySelector('svg')).not.toBeNull()
    expect(size(sessions[1]!).className).not.toContain('text-state-warning')
    expect(size(sessions[1]!).querySelector('svg')).toBeNull()
    expect(within(sessions[1]!).getByText('rewrite the checkout flow').className, 'a long name wraps').toContain('break-words')

    fireEvent.click(within(sessions[2]!).getByRole('button'))

    expect(useStore.getState().route).toEqual({ name: 'run', params: { runId: 'run_kept' } })
  })

  it('draws a block for each session that opens it, and one for the sessions too small that filters the list', async () => {
    const gib = 1024 ** 3
    renderSystem()
    act(() => {
      useStore.getState().upsertRun(run({ id: 'run_1' }))
      useStore.setState((s) => ({ info: { ...s.info!, disk: { ...serverInfo.disk!, sessions: [
        { run_id: 'run_1', bytes: 30 * gib, limit_bytes: 32 * gib },
        { run_id: 'run_2', bytes: 20 * gib, limit_bytes: 32 * gib },
        { run_id: 'run_tiny', bytes: gib / 100 },
        { run_id: 'run_empty', bytes: 0, kept: true },
      ] } } }))
    })
    const map = within(await screen.findByRole('group', { name: 'Map of sessions by size' }))
    expect(map.getAllByRole('button').map((b) => b.getAttribute('aria-label'))).toEqual([
      expect.stringMatching(/^rewrite the checkout flow, .+, 30\.0 GB of 32\.0 GB, Near its limit$/),
      'run_2, 20.0 GB of 32.0 GB',
      '2 smaller sessions, 10 MB. Show them in the list',
    ])

    map.getAllByRole('button')[0]!.focus()
    await userEvent.keyboard('{ArrowRight}')
    expect(document.activeElement).toBe(map.getAllByRole('button')[1])

    fireEvent.click(map.getAllByRole('button')[2]!)
    const listed = () => within(screen.getByRole('list', { name: 'Sessions by size' })).getAllByRole('listitem').map((row) => row.textContent)
    expect(listed()).toEqual(['run_tiny10 MB', 'run_empty0 B checkout, sandbox removed'])
    fireEvent.click(map.getAllByRole('button')[2]!)
    expect(listed(), 'a second press shows all again').toHaveLength(4)

    fireEvent.click(map.getAllByRole('button')[2]!)
    fireEvent.click(screen.getByRole('button', { name: '2 smaller sessions' }))
    expect(screen.queryByRole('list', { name: 'Sessions by size' })).toBeNull()
    fireEvent.click(map.getAllByRole('button')[2]!)
    expect(listed(), 'it opens the list again once that was closed').toHaveLength(2)

    fireEvent.click(map.getAllByRole('button')[1]!)
    expect(useStore.getState().route).toEqual({ name: 'run', params: { runId: 'run_2' } })
  })

  it('keeps the last data and shows the real error when a poll fails', async () => {
    vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout'] })
    try {
      let calls = 0
      renderSystem({
        systemStats: vi.fn(async () => {
          if (calls++ === 0) return systemStats()
          throw new Error('system.stats: gateway timeout')
        }),
      })
      await act(() => vi.advanceTimersByTimeAsync(0))
      expect(screen.getByRole('group', { name: 'CPU' })).toBeDefined()

      await act(() => vi.advanceTimersByTimeAsync(5000))

      expect(screen.getByRole('status').textContent).toBe('system.stats: gateway timeout')
      expect(screen.getByRole('group', { name: 'CPU' })).toBeDefined()
    } finally {
      vi.useRealTimers()
    }
  })
})
