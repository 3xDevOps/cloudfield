import { act, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { ApiError } from '@/lib/api'
import type { Api } from '@/lib/api'
import type { InsightsParams, InsightsResult } from '@/lib/types'
import { InsightsRoute } from '@/routes/insights'
import { Heatmap } from '@/routes/insights/heatmap'
import { useStore } from '@/store'
import { useKeptAnswers } from '@/store/kept'
import { alice, fakeApi, insights, insightsRun, otherWorkspace, serverInfo, teamInsights, workspace } from '@/test/fixtures'
import { atViewport } from '@/test/viewport'

function seed() {
  useKeptAnswers.setState({}, true)
  useStore.setState({
    workspaces: { [workspace.id]: workspace, [otherWorkspace.id]: otherWorkspace },
    activeWorkspace: '',
    info: { ...serverInfo, member: alice },
    capabilities: { gateway: 'remote', methods: ['*'], ws: ['events', 'attach'] },
    connection: 'live',
    hydrated: true,
  })
}

const empty = { launched: 0, completed: 0, merged: 0, failed: 0, interrupted: 0, abandoned: 0, killed: 0, active: 0, finished: 0 }

const sections = { mine: 'My statistics', everyone: 'Team statistics' } as const

function byScope(params: InsightsParams) {
  return params.scope === 'mine' ? insights() : teamInsights()
}

function renderPage(over: Partial<Api> = {}) {
  seed()
  return render(<InsightsRoute params={{}} client={fakeApi({ insightsGet: vi.fn(async (p: InsightsParams) => byScope(p)), ...over })} />)
}

describe('insights page', () => {
  beforeEach(() => vi.useFakeTimers({ toFake: ['Date'], now: new Date(2026, 9, 16, 12) }))
  afterEach(() => vi.useRealTimers())

  it('reads the last seven days for me and for everyone in the browser zone', async () => {
    const insightsGet = vi.fn(async (params: InsightsParams) => byScope(params))
    renderPage({ insightsGet })
    await screen.findByRole('region', { name: 'Finished work' })

    const calls = insightsGet.mock.calls.map(([p]) => p)
    expect(calls.map((p) => p.scope).sort()).toEqual(['everyone', 'mine'])
    for (const call of calls) {
      expect(call.workspace_id).toBe('')
      expect(call.time_zone).toBe(Intl.DateTimeFormat().resolvedOptions().timeZone)
      expect(Date.parse(call.to) - Date.parse(call.from)).toBeGreaterThanOrEqual(7 * 86_400_000 - 3_600_000)
    }
    const headings = screen.getAllByRole('heading', { level: 2 }).map((h) => h.textContent)
    expect(headings.slice(0, 2)).toEqual(['My statistics', 'Team statistics'])
  })

  it('opens again with the numbers it read last time while it reads them again', async () => {
    const first = renderPage()
    await within(await screen.findByRole('region', { name: sections.mine })).findByRole('article', { name: 'Sessions completed' })
    first.unmount()
    render(<InsightsRoute params={{}} client={fakeApi({ insightsGet: vi.fn(() => new Promise<never>(() => {})) })} />)
    const mine = screen.getByRole('region', { name: sections.mine })
    expect(within(mine).getByRole('article', { name: 'Sessions completed' }).textContent).toBe('Sessions completed7 sessions1 failed / 1 abandoned')
  })

  it('shows the three boxes for me and for the team from the server numbers', async () => {
    renderPage()
    const mine = await screen.findByRole('region', { name: sections.mine })
    const completed = within(mine).getByRole('article', { name: 'Sessions completed' })
    expect(completed.textContent).toBe('Sessions completed7 sessions1 failed / 1 abandoned')
    expect(completed.textContent).not.toContain('launched')
    const rate = within(mine).getByRole('article', { name: 'Success rate' })
    expect(rate.textContent).toBe('Success rate33%3 of 9 sessions merged a pull request or were marked complete')
    const used = within(mine).getByRole('article', { name: 'Total tokens used' })
    expect(used.textContent).toContain('129K tokens')
    expect(within(used).getByText('Claude Code used 77% of the 129K tokens')).toBeDefined()
    expect(within(used).getByText('6 sessions did not report tokens')).toBeDefined()

    const team = screen.getByRole('region', { name: sections.everyone })
    expect(within(team).getByRole('article', { name: 'Sessions completed' }).textContent).toContain('10 sessions')
    expect(within(within(team).getByRole('article', { name: 'Success rate' })).getByText('38%')).toBeDefined()
  })

  it('draws seven days, and dims the others on hover', async () => {
    renderPage()
    const mine = await screen.findByRole('region', { name: sections.mine })
    const days = within(mine).getAllByRole('img')
    expect(days).toHaveLength(7)
    const wed = within(mine).getByRole('img', { name: 'Wed, Oct 14: sessions 5 done, 1 failed, 0 abandoned' })

    fireEvent.mouseEnter(wed)
    expect(wed.hasAttribute('data-active')).toBe(true)
    expect(days.filter((d) => d.hasAttribute('data-dimmed'))).toHaveLength(6)
    expect(within(mine).getByRole('tooltip').textContent).toContain('Wed, Oct 14')
    fireEvent.mouseLeave(wed.parentElement!.parentElement!)
    expect(days.some((d) => d.hasAttribute('data-dimmed') || d.hasAttribute('data-active'))).toBe(false)
    expect(within(mine).queryByRole('tooltip')).toBeNull()
  })

  it('swaps the legend for the members and their counts when the team chart stacks by member', async () => {
    renderPage()
    const team = await screen.findByRole('region', { name: sections.everyone })
    expect(within(team).queryByRole('list', { name: 'Members' })).toBeNull()
    fireEvent.click(within(team).getByRole('radio', { name: 'By member' }))
    const legend = within(team).getByRole('list', { name: 'Members' })
    expect(within(legend).getAllByRole('listitem').map((li) => li.textContent)).toEqual(['ALAlice9', 'BOBob4'])
    expect(within(team).queryByRole('list', { name: 'Legend' })).toBeNull()

    const wed = within(team).getByRole('img', { name: 'Wed, Oct 14: sessions 7 done (Alice 5, Bob 2), 2 failed (Alice 1, Bob 1), 0 abandoned' })
    fireEvent.focus(wed)
    const tip = within(team).getByRole('tooltip')
    expect(within(tip).getAllByText('Bob')).toHaveLength(2)
    expect(within(tip).getAllByText('BO')).toHaveLength(2)
  })

  it('stacks each day by outcome, or by member on the team chart', async () => {
    renderPage()
    const team = await screen.findByRole('region', { name: sections.everyone })
    const wed = within(team).getByRole('img', { name: /^Wed, Oct 14/ })
    const parts = () => Array.from(wed.querySelectorAll<HTMLElement>('[data-part]')).map((d) => [d.dataset.part, parseFloat(d.style.height)])
    expect(parts()).toEqual([['done', expect.closeTo((7 / 9) * 100, 3)], ['failed', expect.closeTo((2 / 9) * 100, 3)]])
    expect(wed.querySelector<HTMLElement>('[data-part="failed"]')!.style.backgroundImage).toContain('repeating-linear-gradient')
    expect(wed.querySelector('[data-part="failed"]')!.textContent).toBe('2')

    fireEvent.click(within(team).getByRole('radio', { name: 'By member' }))
    expect(parts()).toEqual([[alice.id, expect.closeTo((6 / 9) * 100, 3)], ['mem_bob', expect.closeTo((3 / 9) * 100, 3)]])
    expect(wed.querySelector<HTMLElement>('[data-part="mem_bob"]')!.style.backgroundColor).toBe('rgb(60, 180, 75)')
  })

  it('gives each member of a large team their own colour', async () => {
    const base = teamInsights()
    const member = (id: string, color: string) => ({ ...base.outcomes.members[1], member_id: id, display_name: id, color })
    const big = { ...base, outcomes: { ...base.outcomes, members: [...base.outcomes.members, member('mem_c', '#4363d8'), member('mem_d', '#f58231')] } }
    renderPage({ insightsGet: vi.fn(async (p: InsightsParams) => p.scope === 'mine' ? insights() : big) })
    const team = await screen.findByRole('region', { name: sections.everyone })
    fireEvent.click(within(team).getByRole('radio', { name: 'By member' }))
    const swatches = Array.from(within(team).getByRole('list', { name: 'Members' }).querySelectorAll<HTMLElement>('li > span:first-child'))
    expect(new Set(swatches.map((s) => s.style.backgroundColor)).size).toBe(4)
  })

  it('counts each outcome in the legend, with no letters under the bars', async () => {
    renderPage()
    const team = await screen.findByRole('region', { name: sections.everyone })
    expect(within(within(team).getByRole('list', { name: 'Legend' })).getAllByRole('listitem').map((li) => li.textContent)).toEqual(['Done10', 'Failed2', 'Abandoned1'])
    expect(within(team).queryByText('F', { exact: true })).toBeNull()
  })

  it('moves between days with the arrow keys from one tab stop', async () => {
    renderPage()
    const mine = await screen.findByRole('region', { name: sections.mine })
    const days = within(mine).getAllByRole('img')
    expect(days.map((d) => d.tabIndex)).toEqual([-1, -1, -1, -1, -1, -1, 0])
    expect(days[6].className).not.toContain('outline-none')
    act(() => days[6].focus())
    fireEvent.keyDown(days[6], { key: 'ArrowLeft' })
    expect(document.activeElement).toBe(days[5])
    fireEvent.keyDown(days[5], { key: 'Home' })
    expect(document.activeElement).toBe(days[0])
    expect(days.map((d) => d.tabIndex)).toEqual([0, -1, -1, -1, -1, -1, -1])
  })

  it('moves the tooltip with the arrow keys while the pointer rests on the day it left', async () => {
    renderPage()
    const mine = await screen.findByRole('region', { name: sections.mine })
    const days = within(mine).getAllByRole('img')
    fireEvent.mouseEnter(days[2])
    act(() => days[2].focus())
    fireEvent.keyDown(days[2], { key: 'ArrowRight' })
    expect(days[3].hasAttribute('data-active')).toBe(true)
    expect(within(mine).getByRole('tooltip').textContent).toContain('Mon, Oct 12')
  })

  it('lets a long member name shorten instead of widening the team chart', async () => {
    renderPage()
    const team = await screen.findByRole('region', { name: sections.everyone })
    fireEvent.click(within(team).getByRole('radio', { name: 'By member' }))
    expect(within(team).getByRole('list', { name: 'Members' }).parentElement!.className).toContain('min-w-0')
  })

  it('keeps a hovered day active when another day loses focus', async () => {
    renderPage()
    const mine = await screen.findByRole('region', { name: sections.mine })
    const [first, second] = within(mine).getAllByRole('img')
    fireEvent.focus(first)
    fireEvent.mouseEnter(second)
    fireEvent.blur(first)
    expect(second.hasAttribute('data-active')).toBe(true)
    expect(within(mine).getByRole('tooltip')).toBeDefined()
    fireEvent.mouseLeave(second.parentElement!.parentElement!)
    expect(within(mine).queryByRole('tooltip')).toBeNull()
    fireEvent.focus(first)
    expect(first.hasAttribute('data-active')).toBe(true)
    fireEvent.blur(first)
    expect(within(mine).queryByRole('tooltip')).toBeNull()
  })

  it('never shows 100% for a token share that is not exactly all of it', async () => {
    const base = insights()
    const almost = insights({ cost: { ...base.cost, total_tokens: 100_000, by_agent: [{ ...base.cost.by_agent[0], total_tokens: 99_999 }] } })
    renderPage({ insightsGet: vi.fn(async () => almost) })
    const mine = await screen.findByRole('region', { name: sections.mine })
    expect(within(mine).getByText('Claude Code used 99% of the 100K tokens')).toBeDefined()
  })

  it('shows the unsupported notice instead of throwing when the server lacks the new fields', async () => {
    seed()
    const old = { ...insights(), outcomes: undefined, success: undefined, cost: { metered_runs: 0, unmetered_runs: 0, cost_usd: 0, input_tokens: 0, output_tokens: 0 } } as unknown as ReturnType<typeof insights>
    render(<InsightsRoute params={{}} client={fakeApi({ insightsGet: vi.fn(async () => old) })} />)
    expect((await screen.findByRole('status')).textContent).toBe('This server does not report insights. Update the server to see them.')
    expect(screen.queryByRole('region', { name: sections.mine })).toBeNull()
  })

  it('sends a window that starts at the local midnight seven days back', async () => {
    vi.useFakeTimers({ toFake: ['Date'], now: new Date(2026, 9, 16, 0, 0, 0) })
    try {
      const insightsGet = vi.fn(async (params: InsightsParams) => byScope(params))
      renderPage({ insightsGet })
      await screen.findByRole('region', { name: 'Finished work' })
      for (const [call] of insightsGet.mock.calls) {
        expect(Date.parse(call.from)).toBe(new Date(2026, 9, 10).getTime())
        expect(Date.parse(call.to)).toBe(new Date(2026, 9, 17).getTime())
      }
    } finally {
      vi.useRealTimers()
    }
    const mine = screen.getByRole('region', { name: sections.mine })
    expect(within(mine).queryByRole('list', { name: 'Members' })).toBeNull()
  })

  it('says so when nothing ended and still draws the week', async () => {
    const zero = { done: 0, failed: 0, abandoned: 0 }
    const quiet = insights({
      totals: empty,
      recent: [],
      needs_you: 0,
      heatmap: [],
      cost: { metered_runs: 0, unmetered_runs: 0, cost_usd: 0, input_tokens: 0, output_tokens: 0, total_tokens: 0, by_agent: [] },
      success: { runs: { succeeded: 0, finished: 0 } },
      outcomes: { runs: zero, members: [], series: insights().outcomes.series.map((d) => ({ ...d, runs: zero })) },
    })
    renderPage({ insightsGet: vi.fn(async () => quiet) })
    const mine = await screen.findByRole('region', { name: sections.mine })
    expect(within(mine).getByRole('article', { name: 'Sessions completed' }).textContent).toContain('0 sessions')
    expect(within(within(mine).getByRole('article', { name: 'Success rate' })).getByText('-')).toBeDefined()
    expect(within(mine).getByRole('article', { name: 'Total tokens used' }).textContent).toContain('0 tokens')
    expect(within(mine).getByText('No sessions ended in the last 7 days.')).toBeDefined()
    expect(within(mine).getAllByRole('img')).toHaveLength(7)
    expect(screen.getByRole('region', { name: 'Time' }).parentElement!.className).not.toContain('grid-cols-[auto')
  })

  it('links the runs that need you to the board, with the Needs you mark moving', async () => {
    renderPage()
    const button = await screen.findByRole('button', { name: '2 sessions need you' })
    expect(button.querySelector('[data-slot="status-mark"] .motion-safe\\:animate-mark-nod')).not.toBeNull()
    fireEvent.click(button)
    expect(useStore.getState().route.name).toBe('board')
  })

  it('waits for the connection instead of loading forever', () => {
    seed()
    useStore.setState({ connection: 'reconnecting' })
    const client = fakeApi()
    render(<InsightsRoute params={{}} client={client} />)
    expect(screen.getByRole('status').textContent).toBe('Reconnecting. Insights load once the server connection is live.')
    expect(client.insightsGet).not.toHaveBeenCalled()
  })

  it('opens a finished run and names its outcome, agent and pull request', async () => {
    seed()
    render(<InsightsRoute params={{}} client={fakeApi()} />)
    const list = await screen.findByRole('region', { name: 'Finished work' })
    expect(within(list).getByRole('button', { name: 'Add the export button' }).className).not.toContain('line-clamp-1')
    const merged = within(list).getByRole('button', { name: 'Add the export button' }).closest('li')!
    expect(within(merged).getByText('Merged', { selector: '[data-slot="badge"]' })).toBeDefined()
    expect(within(merged).getByRole('link', { name: 'PR #42 (merged)' }).getAttribute('href')).toBe('https://github.com/acme/app/pull/42')
    const interrupted = within(list).getByRole('button', { name: 'Retry flaky upload' }).closest('li')!
    expect(within(interrupted).getByText('Interrupted')).toBeDefined()
    expect(within(interrupted).getByText('docs-site')).toBeDefined()

    fireEvent.click(within(list).getByRole('button', { name: 'Fix the checkout flow' }))
    expect(useStore.getState().route).toEqual({ name: 'run', params: { runId: 'run_1' } })
  })

  it('labels every heatmap day with its date and count', async () => {
    seed()
    render(<InsightsRoute params={{}} client={fakeApi()} />)
    const day = await screen.findByRole('img', { name: 'Thursday, October 15, 2026: 3 sessions' })
    expect(screen.getByRole('img', { name: 'Friday, April 17, 2026: 0 sessions' })).toBeDefined()
    expect(screen.getAllByRole('img', { name: /2026: \d+ sessions?$/ })).toHaveLength(182)
    expect(day.getAttribute('tabindex')).toBe('0')
    fireEvent.keyDown(day, { key: 'ArrowUp' })
    expect(document.activeElement).toBe(screen.getByRole('img', { name: 'Wednesday, October 14, 2026: 6 sessions' }))
  })

  it.each([
    ['in the last week', 1280, '2027-01-01'],
    ['a week earlier, on a phone', 390, '2027-01-08'],
  ])('keeps the name of a month that starts %s inside the heatmap', (_, width, end) => {
    atViewport(width)
    render(<Heatmap days={Array.from({ length: 21 }, (_, i) => ({ date: new Date(Date.parse(end) - (20 - i) * 86_400_000).toISOString().slice(0, 10), runs: 0 }))} />)
    const name = screen.getByText('Jan')
    const [left, , size] = name.closest('svg')!.getAttribute('viewBox')!.split(' ').map(Number)
    expect(name.getAttribute('text-anchor')).toBe('end')
    expect(Number(name.getAttribute('x'))).toBe(left + size)
  })

  it('shows the cost floor on the Usage fold and its detail inside', async () => {
    seed()
    render(<InsightsRoute params={{}} client={fakeApi()} />)
    const toggle = await screen.findByRole('button', { name: 'Usage' })
    expect(toggle.getAttribute('aria-expanded')).toBe('false')
    expect(screen.getByText('at least $4.12')).toBeDefined()
    expect(screen.queryByText(/metered for 3 of 9 sessions/)).toBeNull()
    fireEvent.click(toggle)
    expect(screen.getByText(/metered for 3 of 9 sessions \(headless Claude reports cost; other agents do not\)/)).toBeDefined()
  })

  it('reads each breakdown count with its word', async () => {
    seed()
    render(<InsightsRoute params={{}} client={fakeApi()} />)
    const byAgent = await screen.findByRole('region', { name: 'By agent' })
    expect(within(byAgent).getAllByRole('listitem')[0].textContent).toMatch(/\d+ launched\d+ finished\d+ failed$/)
  })

  it('says how much of the time is measured', async () => {
    seed()
    render(<InsightsRoute params={{}} client={fakeApi()} />)
    const time = await screen.findByRole('region', { name: 'Time' })
    expect(time.parentElement!.className).toContain('grid-cols-[auto')
    expect(within(time).getByText('21m')).toBeDefined()
    expect(within(time).getByText('1h 8m')).toBeDefined()
    expect(within(time).getByText(/measured for 6 of 9 sessions; Cloudfield records this from Oct 12, 2026 on\./)).toBeDefined()
  })

  it('shows the server error and retries', async () => {
    seed()
    let failed = false
    const insightsGet = vi.fn(async (params: InsightsParams) => {
      if (params.scope === 'everyone' && !failed) {
        failed = true
        throw new ApiError(500, 'insights.get: database is locked')
      }
      return byScope(params)
    })
    render(<InsightsRoute params={{}} client={fakeApi({ insightsGet })} />)
    expect((await screen.findByRole('alert')).textContent).toContain('insights.get: database is locked')
    fireEvent.click(screen.getByRole('button', { name: 'Retry' }))
    expect(await within(screen.getByRole('region', { name: sections.everyone })).findByRole('list', { name: 'Legend' })).toBeDefined()
    expect(screen.queryByRole('alert')).toBeNull()
    expect(within(screen.getByRole('region', { name: sections.mine })).getAllByRole('article')).toHaveLength(3)
  })

  it('says so neutrally when the server predates insights', async () => {
    seed()
    render(<InsightsRoute params={{}} client={fakeApi({ insightsGet: vi.fn(async () => { throw new ApiError(404, 'insights.get: not found') }) })} />)
    expect((await screen.findByRole('status')).textContent).toBe('This server does not report insights. Update the server to see them.')
    expect(screen.queryByRole('alert')).toBeNull()
  })

  it('refreshes open pull requests one at a time and re-reads once when one merged', async () => {
    seed()
    const open = [
      insightsRun({ run_id: 'run_a', title: 'Merged since', pr_url: 'https://github.com/acme/app/pull/7', pr_state: 'open' }),
      insightsRun({ run_id: 'run_b', title: 'Token expired', pr_url: 'https://github.com/acme/app/pull/8', pr_state: 'open' }),
    ]
    const merged = insightsRun({ ...open[0], pr_state: 'merged' })
    let mineReads = 0
    const insightsGet = vi.fn(async (params: InsightsParams) => {
      if (params.scope === 'everyone') return teamInsights()
      return insights({ recent: mineReads++ === 0 ? open : [merged, open[1]] })
    })
    const runPRStatus = vi.fn<Api['runPRStatus']>(async ({ run_id }) => {
      if (run_id === 'run_b') throw new ApiError(502, 'run.pr.status: github: 401 Bad credentials')
      return { identity: 'alice', account_member_id: alice.id, pull_request: { number: 7, url: open[0].pr_url, state: 'merged', title: '', draft: false, repository: 'acme/app', base_branch: '', head_repository: '', head_branch: '', head_oid: '' }, output: { exit_code: 0, truncated: false } }
    })
    render(<InsightsRoute params={{}} client={fakeApi({ insightsGet, runPRStatus })} />)

    expect(await screen.findByRole('link', { name: 'PR #7 (merged)' })).toBeDefined()
    expect(runPRStatus.mock.calls.map(([p]) => p)).toEqual([{ run_id: 'run_a' }, { run_id: 'run_b' }])
    await waitFor(() => expect(insightsGet.mock.calls.map(([p]) => p.scope).sort()).toEqual(['everyone', 'everyone', 'mine', 'mine']))
    await userEvent.hover(screen.getByRole('link', { name: 'PR #8 (open)' }))
    expect((await screen.findByRole('tooltip')).textContent).toBe('Could not refresh this pull request: run.pr.status: github: 401 Bad credentials')
  })

  it('refreshes a teammate\'s open pull request once and re-reads the team when it merged', async () => {
    seed()
    const shared = insightsRun({ run_id: 'run_a', pr_url: 'https://github.com/acme/app/pull/7', pr_state: 'open' })
    const theirs = insightsRun({ run_id: 'run_t', pr_url: 'https://github.com/acme/app/pull/9', pr_state: 'open' })
    const insightsGet = vi.fn(async (params: InsightsParams) => params.scope === 'mine' ? insights({ recent: [shared] }) : { ...teamInsights(), recent: [shared, theirs] })
    const runPRStatus = vi.fn<Api['runPRStatus']>(async ({ run_id }) => ({
      identity: 'alice', account_member_id: alice.id, output: { exit_code: 0, truncated: false },
      pull_request: { number: run_id === 'run_t' ? 9 : 7, url: '', state: run_id === 'run_t' ? 'merged' : 'open', title: '', draft: false, repository: 'acme/app', base_branch: '', head_repository: '', head_branch: '', head_oid: '' },
    }))
    render(<InsightsRoute params={{}} client={fakeApi({ insightsGet, runPRStatus })} />)

    await waitFor(() => expect(insightsGet.mock.calls.filter(([p]) => p.scope === 'everyone')).toHaveLength(2))
    expect(runPRStatus.mock.calls.map(([p]) => p.run_id).sort()).toEqual(['run_a', 'run_t'])
  })

  it('says no tokens were reported, not that no runs ended, when runs finished without any', async () => {
    const base = insights()
    const quiet = insights({ cost: { ...base.cost, total_tokens: 0, unmetered_runs: 0, by_agent: [] } })
    renderPage({ insightsGet: vi.fn(async () => quiet) })
    const box = await screen.findAllByRole('article', { name: 'Total tokens used' })
    expect(within(box[0]).getByText('No tokens reported')).toBeDefined()
  })

  it('shows a failed pull request check on the row whichever list checked it', async () => {
    seed()
    const run = insightsRun({ run_id: 'run_a', pr_url: 'https://github.com/acme/app/pull/7', pr_state: 'open' })
    const insightsGet = vi.fn(async (params: InsightsParams) => params.scope === 'mine' ? insights({ recent: [run] }) : { ...teamInsights(), recent: [run] })
    const runPRStatus = vi.fn<Api['runPRStatus']>(async () => { throw new ApiError(502, 'run.pr.status: github: 401 Bad credentials') })
    render(<InsightsRoute params={{}} client={fakeApi({ insightsGet, runPRStatus })} />)

    // The link takes its tooltip once the failed check lands; a hover before that is on a link without one.
    await waitFor(() => expect(screen.getByRole('link', { name: 'PR #7 (open)' }).hasAttribute('data-state')).toBe(true))
    await userEvent.hover(screen.getByRole('link', { name: 'PR #7 (open)' }))
    expect((await screen.findByRole('tooltip')).textContent).toBe('Could not refresh this pull request: run.pr.status: github: 401 Bad credentials')
    expect(runPRStatus).toHaveBeenCalledTimes(1)
  })

  it('keeps statistics a newer read already showed when the first read fails late', async () => {
    seed()
    const run = insightsRun({ run_id: 'run_t', pr_url: 'https://github.com/acme/app/pull/9', pr_state: 'open' })
    let failFirst: (error: Error) => void = () => {}
    let mineReads = 0
    const insightsGet = vi.fn(async (params: InsightsParams) => {
      if (params.scope === 'everyone') return { ...teamInsights(), recent: [run] }
      return mineReads++ === 0 ? new Promise<InsightsResult>((_, reject) => { failFirst = reject }) : insights()
    })
    const runPRStatus = vi.fn<Api['runPRStatus']>(async () => ({
      identity: 'alice', account_member_id: alice.id, output: { exit_code: 0, truncated: false },
      pull_request: { number: 9, url: '', state: 'merged', title: '', draft: false, repository: 'acme/app', base_branch: '', head_repository: '', head_branch: '', head_oid: '' },
    }))
    render(<InsightsRoute params={{}} client={fakeApi({ insightsGet, runPRStatus })} />)

    await waitFor(() => expect(mineReads).toBe(2))
    expect(await screen.findAllByRole('article', { name: 'Success rate' })).toHaveLength(2)
    failFirst(new Error('late failure'))
    await new Promise((resolve) => setTimeout(resolve, 0))
    expect(screen.queryByRole('button', { name: 'Retry' })).toBeNull()
    expect(screen.getAllByRole('article', { name: 'Success rate' })).toHaveLength(2)
  })
})
