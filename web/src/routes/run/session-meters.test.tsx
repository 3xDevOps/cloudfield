import { act, fireEvent, render, screen } from '@testing-library/react'
import { api, ApiError } from '@/lib/api'
import type { RunDisk, RunSandbox } from '@/lib/types'
import { SandboxUse } from '@/routes/run/details'
import { meterTone, sessionMeters, SessionMeters } from '@/routes/run/session-meters'
import { useStore } from '@/store'
import { toRecord } from '@/store/runs'
import { run, systemContainer, systemStats } from '@/test/fixtures'

vi.mock('@/lib/api', async () => {
  const actual = await vi.importActual<typeof import('@/lib/api')>('@/lib/api')
  const { fakeApi } = await import('@/test/fixtures')
  return { ...actual, api: fakeApi() }
})

const gib = 1024 ** 3
const disk: RunDisk = { bytes: 3.4 * gib, limit_bytes: 32 * gib, parts: { root: 3.4 * gib }, measured_at: '2026-08-14T10:04:00Z' }
const stats = vi.mocked(api.systemStats)

function session(id: string, sandbox: RunSandbox | undefined, status: 'running' | 'completed' = 'running') {
  return toRecord(run({ id, mode: 'acp', acp: true, status, sandbox }))
}

beforeEach(() => {
  vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout'] })
  stats.mockReset()
  stats.mockImplementation(async () => systemStats({ containers: [systemContainer(), systemContainer({ owner_id: 'run_2', memory_bytes: 7 * gib })] }))
  useStore.setState({ connection: 'live' })
})

afterEach(() => vi.useRealTimers())

const resources = () => screen.queryByRole('button', { name: /^Memory|^CPU|^Disk/ })

describe('SessionMeters', () => {
  it('reads once for every tile on the page, every 5 seconds', async () => {
    render(
      <>
        <SessionMeters run={session('run_1', { state: 'awake', disk })} active onOpen={() => {}} />
        <SessionMeters run={session('run_2', { state: 'awake' })} active onOpen={() => {}} />
      </>,
    )
    await act(() => vi.advanceTimersByTimeAsync(0))
    expect(stats).toHaveBeenCalledTimes(1)
    expect(screen.getByRole('button', { name: 'Memory 4.0 GB of 8.0 GB, CPU 2.50 of 4 cores, Disk 3.4 GB of 32.0 GB' })).toBeDefined()
    expect(screen.getByRole('button', { name: 'Memory 7.0 GB of 8.0 GB, CPU 2.50 of 4 cores' })).toBeDefined()

    await act(() => vi.advanceTimersByTimeAsync(5000))
    expect(stats).toHaveBeenCalledTimes(2)
  })

  it('asks nothing for a sandbox that sleeps, a session that ended or a Chat off screen, and keeps the last disk figure', async () => {
    const { unmount } = render(
      <>
        <SessionMeters run={session('run_1', { state: 'asleep', disk })} active onOpen={() => {}} />
        <SessionMeters run={session('run_2', { state: 'awake' }, 'completed')} active onOpen={() => {}} />
        <SessionMeters run={session('run_3', { state: 'awake' })} active={false} onOpen={() => {}} />
      </>,
    )
    await act(() => vi.advanceTimersByTimeAsync(10_000))
    expect(stats).not.toHaveBeenCalled()
    expect(screen.getAllByRole('button').map((b) => b.getAttribute('aria-label'))).toEqual(['Disk 3.4 GB of 32.0 GB'])
    unmount()
  })

  it('shows nothing before the first answer, and nothing for a server that cannot report stats', async () => {
    let fail: (error: unknown) => void = () => {}
    stats.mockImplementation(() => new Promise<never>((_, reject) => { fail = reject }))
    render(<SessionMeters run={session('run_1', { state: 'awake' })} active onOpen={() => {}} />)
    await act(() => vi.advanceTimersByTimeAsync(0))
    expect(resources()).toBeNull()

    await act(async () => fail(new ApiError(404, 'system.stats: not found')))
    await act(() => vi.advanceTimersByTimeAsync(10_000))
    expect(resources()).toBeNull()
    expect(stats).toHaveBeenCalledTimes(1)
  })

  it('keeps the last figures dimmed with the real error when a read fails, and opens Details on a press', async () => {
    const onOpen = vi.fn()
    render(<SessionMeters run={session('run_1', { state: 'awake' })} active onOpen={onOpen} />)
    await act(() => vi.advanceTimersByTimeAsync(0))
    stats.mockRejectedValue(new Error('system.stats: gateway timeout'))
    await act(() => vi.advanceTimersByTimeAsync(5000))

    const button = resources()!
    expect(button.getAttribute('aria-label')).toBe('Memory 4.0 GB of 8.0 GB, CPU 2.50 of 4 cores, system.stats: gateway timeout')
    expect([...button.querySelectorAll(':scope > span')].map((group) => group.className)).toEqual([expect.stringContaining('opacity-muted'), expect.stringContaining('opacity-muted')])
    fireEvent.click(button)
    expect(onOpen).toHaveBeenCalledOnce()
  })

  it('marks the bars and Details rows failed while the server holds a sample over a failed one, until a sample succeeds', async () => {
    const answer = (at: number, error?: string) => stats.mockImplementation(async () => systemStats({ containers_at_ms: at, containers: [systemContainer()], containers_error: error }))
    render(
      <>
        <SessionMeters run={session('run_1', { state: 'awake' })} active onOpen={() => {}} />
        <dl><SandboxUse run={session('run_1', { state: 'awake' })} active /></dl>
      </>,
    )
    await act(() => vi.advanceTimersByTimeAsync(0))
    const figures = 'Memory 4.0 GB of 8.0 GB, CPU 2.50 of 4 cores'
    const failed = () => document.querySelector('dl .text-state-failed')?.textContent
    const marked = () => resources()!.querySelector('svg.text-state-failed') !== null

    answer(2, '1 of 3 containers could not be sampled: container stats: No such container: c3')
    await act(() => vi.advanceTimersByTimeAsync(5000))
    expect([resources()!.getAttribute('aria-label'), failed(), marked()]).toEqual([figures, undefined, false])

    const daemon = 'container stats: Cannot connect to the Docker daemon'
    answer(2, daemon)
    await act(() => vi.advanceTimersByTimeAsync(5000))
    expect([resources()!.getAttribute('aria-label'), failed(), marked()]).toEqual([`${figures}, ${daemon}`, daemon, true])

    answer(3)
    await act(() => vi.advanceTimersByTimeAsync(5000))
    expect([resources()!.getAttribute('aria-label'), failed(), marked()]).toEqual([figures, undefined, false])
  })

  it('marks nothing when the page reads a fresh sample twice and only another container failed', async () => {
    const partial = '1 of 3 containers could not be sampled: container stats: No such container: c3'
    stats.mockImplementation(async () => systemStats({ containers_at_ms: 2, containers: [systemContainer(), systemContainer({ owner_id: 'run_2', cpu_cores: undefined })], containers_error: partial }))
    render(<SessionMeters run={session('run_1', { state: 'awake' })} active onOpen={() => {}} />)
    await act(() => vi.advanceTimersByTimeAsync(1500))
    expect(stats).toHaveBeenCalledTimes(2)
    expect([resources()!.getAttribute('aria-label'), resources()!.querySelector('svg.text-state-failed')]).toEqual(['Memory 4.0 GB of 8.0 GB, CPU 2.50 of 4 cores', null])
  })

  it('keeps the bars the page already read when another session replaces this one', async () => {
    const { rerender } = render(<SessionMeters key="run_1" run={session('run_1', { state: 'awake' })} active onOpen={() => {}} />)
    await act(() => vi.advanceTimersByTimeAsync(0))
    stats.mockImplementation(() => new Promise<never>(() => {}))
    rerender(<SessionMeters key="run_2" run={session('run_2', { state: 'awake' })} active onOpen={() => {}} />)
    await act(() => vi.advanceTimersByTimeAsync(0))
    expect(resources()!.getAttribute('aria-label')).toBe('Memory 7.0 GB of 8.0 GB, CPU 2.50 of 4 cores')
  })

  it('lists Memory and CPU in Details, where a press on the bars lands, while the sandbox is awake', async () => {
    const { rerender } = render(<dl><SandboxUse run={session('run_1', { state: 'awake', disk })} active /></dl>)
    await act(() => vi.advanceTimersByTimeAsync(0))
    const rows = () => [...document.querySelectorAll('dl > div')].map((row) => row.textContent)
    expect(rows()).toEqual(['Memory4.0 GB of 8.0 GB', 'CPU2.50 of 4 cores'])

    rerender(<dl><SandboxUse run={session('run_1', { state: 'asleep', disk })} active /></dl>)
    expect(rows()).toEqual([])
  })

  it('draws the figures it read last at once when the session opens again, while it reads again', async () => {
    const rows = () => [...document.querySelectorAll('dl > div')].map((row) => row.textContent)
    const first = render(<dl><SandboxUse run={session('run_1', { state: 'awake' })} active /></dl>)
    await act(() => vi.advanceTimersByTimeAsync(0))
    first.unmount()
    await act(() => vi.advanceTimersByTimeAsync(0))
    stats.mockImplementation(() => new Promise<never>(() => {}))
    render(<dl><SandboxUse run={session('run_1', { state: 'awake' })} active /></dl>)
    await act(() => vi.advanceTimersByTimeAsync(0))
    expect(rows()).toEqual(['Memory4.0 GB of 8.0 GB', 'CPU2.50 of 4 cores'])
  })

  it('folds the words first, then the bars into one mark, then shows nothing, by the width of its own cell', async () => {
    render(<SessionMeters run={session('run_1', { state: 'awake' })} active onOpen={() => {}} />)
    await act(() => vi.advanceTimersByTimeAsync(0))
    const button = resources()!
    expect(screen.queryByRole('region')).toBeNull()
    expect(button.parentElement!.className).toContain('@container/meters')
    expect(button.className).toMatch(/(^| )hidden .*@min-\[28px\]\/meters:inline-flex/)
    expect(button.querySelector('svg')!.getAttribute('class')).toContain('@min-[144px]/meters:hidden')
    const groups = [...button.querySelectorAll(':scope > span')]
    expect(groups.map((group) => group.className)).toEqual(groups.map(() => expect.stringContaining('hidden items-center gap-1.5 @min-[144px]/meters:flex')))
    expect(groups.map((group) => group.firstElementChild!.className)).toEqual(groups.map(() => expect.stringContaining('hidden @min-[21em]/meters:inline')))
    expect(groups.map((group) => group.textContent)).toEqual(['Memory', 'CPU'])
  })
  it('folds the words and the bars 26px sooner while the failed mark shows, so the button stays inside its cell', async () => {
    render(<SessionMeters run={session('run_1', { state: 'awake' })} active onOpen={() => {}} />)
    await act(() => vi.advanceTimersByTimeAsync(0))
    stats.mockRejectedValue(new Error('system.stats: gateway timeout'))
    await act(() => vi.advanceTimersByTimeAsync(5000))
    const button = resources()!
    expect(button.className).toContain('@max-[170px]/meters:px-1.5')
    const groups = [...button.querySelectorAll(':scope > span')]
    expect(groups.map((group) => group.className)).toEqual(groups.map(() => expect.stringContaining('hidden items-center gap-1.5 @min-[170px]/meters:flex')))
    expect(groups.map((group) => group.firstElementChild!.className)).toEqual(groups.map(() => expect.stringContaining('hidden @min-[23.25em]/meters:inline')))
  })
})

describe('sessionMeters', () => {
  it('warns from 80 percent and fails from 95 percent of a limit', () => {
    expect([0.79, 0.8, 0.94, 0.95, 1.2].map(meterTone)).toEqual(['muted', 'warning', 'warning', 'failed', 'failed'])
    const meters = sessionMeters(systemContainer({ memory_bytes: 7.7 * gib, cpu_cores: 3.3 }), { ...disk, bytes: 32 * gib })
    expect(meters.map((m) => [m.line, m.tone])).toEqual([
      ['Memory 7.7 GB of 8.0 GB', 'failed'],
      ['CPU 3.30 of 4 cores', 'warning'],
      ['Disk 32.0 GB of 32.0 GB', 'failed'],
    ])
  })

  it('draws no meter for a resource without a limit or a reading', () => {
    expect(sessionMeters(systemContainer({ cpu_limit_cores: undefined }), { ...disk, limit_bytes: undefined }).map((m) => m.label)).toEqual(['Memory'])
    expect(sessionMeters(systemContainer({ cpu_cores: undefined, memory_limit_bytes: 0 }), undefined)).toEqual([])
  })
})
