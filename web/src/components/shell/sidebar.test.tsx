import { act, cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { onTestFinished } from 'vitest'
import { AppShell } from '@/components/shell/app-shell'
import { openToSide } from '@/components/tiles/area'
import { SidebarRuns } from '@/components/shell/sidebar-runs'
import { AgentGlyph } from '@/components/ui/agent-glyph'
import { Toaster } from '@/components/ui/toast'
import type * as agentGlyph from '@/components/ui/agent-glyph'
import { api } from '@/lib/api'
import { clockTime } from '@/lib/format'
import { useAttention } from '@/routes/needs-you/attention'
import { useStore } from '@/store'
import { toRecord } from '@/store/runs'
import { applyEvent, hydrate } from '@/store/sync'
import type { AttentionKind, Event, ServerUpdateStatus } from '@/lib/types'
import { alice, attentionMention, bob, fakeApi, otherWorkspace, ownerCounts, run, runHistory, serverInfo, serverUpdateStatus, updateStatus, vera, workspace } from '@/test/fixtures'
import { openSelect, pickOption } from '@/test/select'
import { hintOn } from '@/test/tooltip'
import { atViewport } from '@/test/viewport'

vi.mock('@/components/ui/agent-glyph', async (importOriginal) => {
  const actual = await importOriginal<typeof agentGlyph>()
  return { ...actual, AgentGlyph: vi.fn(actual.AgentGlyph) }
})

Element.prototype.scrollIntoView = vi.fn()

const runs = [
  run(),
  run({ id: 'run_2', task: 'answer the schema question', status: 'needs-attention', state: 'needs-you', reason: 'needs input: Which schema?' }),
  run({ id: 'run_3', task: 'ship the invoice export', status: 'needs-attention', state: 'failed', outcome_unseen: true, workspace_id: otherWorkspace.id }),
  run({ id: 'run_4', task: 'tidy the readme', status: 'merged' }),
]

beforeEach(async () => {
  useStore.setState({
    sidebarCollapsed: false,
    sidebarDrawerOpen: false,
    sidebarWidth: 260,
    activeWorkspace: '',
    ownerFilter: '',
    paletteOpen: false,
    roomMessages: {},
    presence: [],
    route: { name: 'board', params: {} },
    update: null,
    serverUpdate: null,
    serverUpdateProgress: null,
    serverUpdateUnsupported: false,
    dismissedUpdates: { cli: '', server: '', shell: '' },
    updatesOpen: false,
    shortcutsOpen: false,
    singleKeyShortcuts: true,
  })
  useStore.getState().setOnboarded(true)
  await hydrate(useStore, fakeApi({ workspaceListFull: vi.fn(async () => [workspace, otherWorkspace]) }))
  useStore.setState({
    activeWorkspace: workspace.id,
    runs: Object.fromEntries(runs.map((r) => [r.id, toRecord(r)])),
    capabilities: { gateway: 'local', methods: ['*'], ws: ['events', 'attach', 'terminal'], local: ['update.check'] },
  })
})

const nav = () => within(screen.getByRole('navigation', { name: 'Cloudfield' }))
// jsdom counts a header inside main as a banner; a browser does not.
const topBanners = () => screen.queryAllByRole('banner').filter((header) => !header.closest('main'))
const runList = () => within(nav().getByRole('region', { name: 'Sessions' }))

describe('shell landmarks', () => {
  it('puts the skip link first, then the sidebar, then one main with one h1', async () => {
    render(<AppShell />)

    await userEvent.tab()
    expect(document.activeElement?.textContent).toBe('Skip to content')
    fireEvent.click(document.activeElement!)
    expect(document.activeElement).toBe(screen.getByRole('heading', { level: 1, name: 'Home' }))

    expect(screen.getAllByRole('main')).toHaveLength(1)
    expect(within(screen.getByRole('main')).getAllByRole('heading', { level: 1 })).toHaveLength(1)
    expect(screen.queryByRole('contentinfo')).toBeNull()
  })

  it('holds New run and shows no initials until the computer is linked', () => {
    useStore.setState({ info: null, linkStatus: { server_configured: false, linked: false, addr: '', user: '', repo: '' } })
    render(<AppShell />)

    const launch = nav().getByRole('button', { name: /New session/ })
    expect(launch.getAttribute('aria-disabled')).toBe('true')
    fireEvent.click(launch)
    expect(useStore.getState().paletteDialog).toBeNull()
    const footer = screen.getByRole('button', { name: /^Not connected/ })
    expect(within(footer).queryByText('NI')).toBeNull()
  })

  it('shows the New session keycap only while single-key shortcuts are on', () => {
    const view = render(<AppShell />)
    expect(nav().getByRole('button', { name: 'New session' }).querySelector('kbd')?.textContent).toBe('N')
    view.unmount()

    useStore.setState({ singleKeyShortcuts: false })
    render(<AppShell />)
    expect(nav().getByRole('button', { name: 'New session' }).querySelector('kbd')).toBeNull()
  })

  it('groups runs under an h2 each, every group expanded until its header is pressed', () => {
    render(<AppShell />)

    const groups = runList().getAllByRole('heading', { level: 2 })
    expect(groups.map((heading) => heading.textContent)).toEqual(['Needs you2', 'Working1', 'Finished1'])
    const finished = runList().getByRole('button', { name: /^Finished\s*\d+$/ })
    expect(finished.getAttribute('aria-expanded')).toBe('true')
    expect(runList().getByText('tidy the readme')).toBeDefined()
    const chevron = finished.querySelector('svg')!
    expect(chevron.getAttribute('class')).toContain('rotate-90')
    const list = document.getElementById(finished.getAttribute('aria-controls')!)!
    expect(list.getAttribute('class') ?? '').not.toContain('animate-fade-in')
    fireEvent.click(finished)
    expect(finished.getAttribute('aria-expanded')).toBe('false')
    expect(chevron.getAttribute('class')).not.toContain('rotate-90')
    expect(runList().queryByText('tidy the readme')).toBeNull()
    fireEvent.click(finished)
    expect(list.getAttribute('class')).toContain('animate-fade-in')
  })

  it('shows a shaped placeholder, not words, while the first runs load', () => {
    vi.useFakeTimers()
    try {
      useStore.setState({ runs: {}, hydrated: false, hydrationError: null })
      render(<AppShell />)
      expect(screen.queryByRole('status', { name: 'Loading sessions' })).toBeNull()
      act(() => void vi.advanceTimersByTime(250))
      expect(screen.getByRole('status', { name: 'Loading sessions' }).querySelectorAll('[data-slot="skeleton"]')).toHaveLength(18)
    } finally {
      vi.useRealTimers()
    }
  })
})

describe('run rows', () => {
  it('lists every Needs you row', () => {
    const waiting = Array.from({ length: 7 }, (_, i) =>
      run({ id: `run_wait_${i}`, task: `question ${i}`, status: 'needs-attention', state: 'needs-you' }))
    useStore.setState({ runs: Object.fromEntries(waiting.map((r) => [r.id, toRecord(r)])) })
    render(<AppShell />)

    expect(runList().getAllByRole('button', { name: /^Needs you · question/ })).toHaveLength(7)
  })

  it('shows three finished sessions awaiting review, names their state, and offers the rest', async () => {
    const finished = Array.from({ length: 5 }, (_, i) =>
      run({ id: `run_done_${i}`, task: `finished ${i}`, status: 'needs-attention', state: 'finished', review: 'ready' }))
    useStore.setState({ runs: Object.fromEntries(finished.map((r) => [r.id, toRecord(r)])) })
    render(<AppShell />)

    runList().getByRole('heading', { name: /^Finished: review/ })
    expect(runList().getAllByRole('button', { name: /^Finished: review · finished/ })).toHaveLength(3)
    await userEvent.click(runList().getByRole('button', { name: '2 more, Finished: review' }))
    expect(runList().getAllByRole('button', { name: /^Finished: review · finished/ })).toHaveLength(5)
  })

  it('lists quiet turns in a group above Finished: review, three at first, and leaves them out of Finished', async () => {
    const ended = Array.from({ length: 5 }, (_, i) => run({ id: `run_ended_${i}`, task: `quiet ${i}`, status: 'needs-attention', state: 'waiting' }))
    const others = [
      run({ id: 'run_ask', task: 'a question', status: 'needs-attention', state: 'needs-you' }),
      run({ id: 'run_ready', task: 'to review', status: 'needs-attention', state: 'finished', review: 'ready' }),
      run({ id: 'run_busy', task: 'busy' }),
      run({ id: 'run_done', task: 'done', status: 'completed' }),
    ]
    useStore.setState({ runs: Object.fromEntries([...ended, ...others].map((r) => [r.id, toRecord(r)])) })
    render(<AppShell />)

    expect(runList().getAllByRole('heading').map((heading) => heading.textContent)).toEqual(['Needs you1', 'Turn ended5', 'Finished: review1', 'Working1', 'Finished1'])
    expect(runList().getAllByRole('button', { name: /^Turn ended · quiet/ })).toHaveLength(3)
    await userEvent.click(runList().getByRole('button', { name: '2 more, Turn ended' }))
    expect(runList().getAllByRole('button', { name: /^Turn ended · quiet/ })).toHaveLength(5)
  })

  it('keeps a tab stop in the list when Show less removes the focused row', () => {
    const ended = Array.from({ length: 5 }, (_, i) => run({ id: `run_ended_${i}`, task: `quiet ${i}`, status: 'needs-attention', state: 'waiting' }))
    useStore.setState({ runs: Object.fromEntries(ended.map((r) => [r.id, toRecord(r)])) })
    render(<AppShell />)
    fireEvent.click(runList().getByRole('button', { name: '2 more, Turn ended' }))
    act(() => runList().getByText('quiet 4').closest<HTMLElement>('[data-run-row]')!.focus())
    fireEvent.click(runList().getByRole('button', { name: 'Show less, Turn ended' }))
    expect(runList().getAllByRole('button', { name: /^Turn ended · quiet/ }).map((row) => row.tabIndex)).toEqual([0, -1, -1])
  })

  it('keeps the open session listed past the first three quiet turns', () => {
    const ended = Array.from({ length: 5 }, (_, i) => run({ id: `run_ended_${i}`, task: `quiet ${i}`, status: 'needs-attention', state: 'waiting' }))
    useStore.setState({ runs: Object.fromEntries(ended.map((r) => [r.id, toRecord(r)])) })
    render(<AppShell />)
    expect(runList().queryByText('quiet 4')).toBeNull()

    act(() => useStore.getState().navigate('run', { runId: 'run_ended_4' }))
    expect(runList().getByText('quiet 4').closest('[data-run-row]')?.getAttribute('aria-current')).toBe('page')
    expect(runList().getAllByRole('button', { name: /^Turn ended · quiet/ })).toHaveLength(4)
    fireEvent.click(runList().getByRole('button', { name: '1 more, Turn ended' }))
    expect(runList().getByRole('button', { name: 'Show less, Turn ended' })).toBeDefined()
    // With every row past the cap on screen, Show less would hide none.
    act(() => useStore.setState((s) => {
      const { run_ended_3: _, ...runs } = s.runs
      return { runs }
    }))
    expect(runList().queryByRole('button', { name: 'Show less, Turn ended' })).toBeNull()
  })

  it('offers Resume in the hover slot of a row that can resume, in place of a plain Open', async () => {
    const resume = vi.spyOn(api, 'runResume').mockResolvedValue({})
    onTestFinished(() => resume.mockRestore())
    const exited = 'the agent exited with code 0'
    const stopped = run({ id: 'run_5', task: 'restart the agent', status: 'needs-attention', state: 'waiting', reason: `agent not running: ${exited}`, conversation_error: exited, conversation_resumable: true, sandbox: { state: 'awake' } })
    useStore.setState((s) => ({ info: { ...s.info!, features: ['sandbox'] }, runs: { ...s.runs, run_5: toRecord(stopped) } }))
    render(<AppShell />)
    const rowOf = (task: string) => within(runList().getByText(task).closest('[data-slot="list-row"]') as HTMLElement)

    for (const task of ['rewrite the checkout flow', 'answer the schema question']) expect(rowOf(task).queryByRole('button', { name: 'Resume' })).toBeNull()
    expect(rowOf('restart the agent').queryByRole('button', { name: 'Open' })).toBeNull()
    const finished = rowOf('tidy the readme').getByRole('button', { name: 'Resume' })
    // Drawn at rest, the button leaves a title no room in a narrow sidebar.
    expect(finished.closest('.w-0')).not.toBeNull()
    await userEvent.click(finished)
    expect(resume).toHaveBeenCalledWith('run_4')
    await userEvent.click(rowOf('restart the agent').getByRole('button', { name: 'Resume' }))
    expect(resume).toHaveBeenCalledWith('run_5')
  })

  it("says on a row's Resume since when its sandbox is gone", async () => {
    const released = '2026-08-14T10:40:00Z'
    const lost = run({ id: 'run_released', task: 'lost its sandbox', status: 'needs-attention', state: 'finished', review: 'ready', sandbox: { state: 'none', released_at: released } })
    useStore.setState((s) => ({ info: { ...s.info!, features: ['sandbox'] }, runs: { ...s.runs, run_released: toRecord(lost) } }))
    render(<AppShell />)

    const resume = within(runList().getByText('lost its sandbox').closest('[data-slot="list-row"]') as HTMLElement).getByRole('button', { name: 'Resume' })
    expect(await hintOn(resume)).toBe(`Resume / No sandbox since ${clockTime(released)}`)
  })

  it("dates a row's Resume hint once midnight passes while the row's own age holds", async () => {
    vi.useFakeTimers({ now: new Date(2026, 7, 14, 23, 50), shouldAdvanceTime: true })
    try {
      const released = new Date(2026, 7, 14, 23, 10).toISOString()
      const lost = run({
        id: 'run_released', task: 'lost its sandbox', started_at: new Date(2026, 7, 11, 22, 0).toISOString(), status: 'needs-attention', state: 'finished', review: 'ready',
        sandbox: { state: 'none', released_at: released },
      })
      useStore.setState((s) => ({ info: { ...s.info!, features: ['sandbox'] }, runs: { ...s.runs, run_released: toRecord(lost) } }))
      render(<AppShell />)
      act(() => {
        vi.advanceTimersByTime(20 * 60_000)
      })

      const resume = within(runList().getByText('lost its sandbox').closest('[data-slot="list-row"]') as HTMLElement).getByRole('button', { name: 'Resume' })
      expect(await hintOn(resume)).toBe(`Resume / No sandbox since ${clockTime(released)}`)
      expect(clockTime(released)).toContain(',')
    } finally {
      vi.useRealTimers()
    }
  })

  it('names the answer in words at rest on a coarse pointer, and draws it as an icon under a fine one', () => {
    render(<AppShell />)
    const answer = () => within(runList().getByText('answer the schema question').closest('[data-slot="list-row"]') as HTMLElement).getByRole('button', { name: 'Reply' })
    expect(answer().textContent).toBe('')
    cleanup()

    atViewport(1024, { pointer: 'coarse' })
    render(<AppShell />)
    expect(answer().textContent).toBe('Reply')
    // Drawn shorter than its 44px target, so the ink buttons of neighbouring rows stay apart.
    expect(answer().className).toContain('coarse:h-8')
    expect(answer().className).toContain('coarse:after:h-11')
  })

  it('shows Resume in place of the meta at rest on a coarse pointer', () => {
    atViewport(1024, { pointer: 'coarse' })
    useStore.setState((s) => ({ info: { ...s.info!, features: ['sandbox'] } }))
    render(<AppShell />)
    const rowOf = (task: string) => runList().getByText(task).closest('[data-slot="list-row"]') as HTMLElement

    expect(within(rowOf('tidy the readme')).getByRole('button', { name: 'Resume' })).toBeDefined()
    expect(rowOf('tidy the readme').querySelector('time')!.closest('.coarse\\:hidden')).not.toBeNull()
    expect(rowOf('rewrite the checkout flow').querySelector('time')!.closest('.coarse\\:hidden')).toBeNull()
  })

  it('marks a protected session row with a lock and no other', () => {
    const lock = { name: 'Protected: only its owner or an admin can steer, message or close it' }
    useStore.setState({ runs: { run_1: toRecord(run({ protected: true })), run_2: toRecord(run({ id: 'run_2', task: 'open session' })) } })
    render(<AppShell />)

    expect(runList().getAllByRole('img', lock)).toHaveLength(1)
  })

  it('sorts an Enhanced run by what it waits on', () => {
    const enhanced = { mode: 'acp', acp: true } as const
    useStore.setState({
      runs: Object.fromEntries([
        run({ ...enhanced, id: 'run_busy', task: 'busy agent', status: 'running', state: 'waiting-agents', reason: 'working in background: 2 tasks' }),
        run({ ...enhanced, id: 'run_asking', task: 'asking agent', status: 'needs-attention', state: 'needs-you', reason: 'needs input: Which database?' }),
      ].map((r) => [r.id, toRecord(r)])),
    })
    render(<AppShell />)

    expect(runList().getByRole('button', { name: /^Waiting for agents · busy agent · Working in background: 2 tasks/ })).toBeDefined()
    expect(runList().getByRole('button', { name: /^Needs you · asking agent · Agent asks: Which database\?/ })).toBeDefined()
  })

  it('names the state first, marks the open run, and opens its terminal', () => {
    render(<AppShell />)

    const row = runList().getByRole('button', { name: /^Working · rewrite the checkout flow/ })
    fireEvent.click(row)

    expect(useStore.getState().route).toEqual({ name: 'run', params: { runId: 'run_1' } })
    expect(row.getAttribute('aria-current')).toBe('page')
  })

  it('lights a row under the pointer with the frame hover, and glides one fill to the open run, which takes no hover', () => {
    render(<AppShell />)
    const row = (name: RegExp) => runList().getByRole('button', { name }).closest('[data-slot=list-row]')!.className

    fireEvent.click(runList().getByRole('button', { name: /^Working · rewrite the checkout flow/ }))

    expect(row(/^Working · rewrite the checkout flow/)).toContain('hover:bg-transparent')
    expect(row(/^Working · rewrite the checkout flow/)).not.toContain('bg-selection')
    expect(row(/answer the schema question/)).toContain('hover:bg-hover-chrome')
    expect(row(/answer the schema question/)).not.toMatch(/hover:bg-hover(?!-chrome)/)
    const indicator = runList().getByRole('button', { name: /^Working · rewrite/ }).closest('[data-indicator-key]')!
    expect(indicator.getAttribute('data-indicator-key')).toBe('run_1')
    expect(document.querySelector('#sidebar-runs [data-slot=sliding-indicator]')!.className).toContain('bg-selection')
  })

  it('keeps the selection fill under the pointer on a session open beside the open one', () => {
    render(<AppShell />)
    const row = (name: RegExp) => runList().getByRole('button', { name }).closest('[data-slot=list-row]')!.className

    fireEvent.click(runList().getByRole('button', { name: /^Working · rewrite the checkout flow/ }))
    act(() => openToSide('run_2'))

    expect(useStore.getState().route.params.runId).toBe('run_2')
    expect(row(/answer the schema question/)).toContain('hover:bg-transparent')
    expect(row(/^Working · rewrite the checkout flow/)).toContain('bg-selection')
    expect(row(/^Working · rewrite the checkout flow/)).not.toContain('hover:bg-transparent')
  })

  it('shows how long ago each row last changed and says it in full in its name', () => {
    vi.useFakeTimers({ now: new Date('2026-08-14T10:17:00Z') })
    try {
      useStore.setState((s) => ({
        runs: {
          ...s.runs,
          run_parent: toRecord(run({
            id: 'run_parent', task: 'coordinate', started_at: '2026-08-14T09:00:00Z',
          })),
        },
      }))
      render(<AppShell />)

      const row = runList().getByRole('button', { name: 'Working · rewrite the checkout flow · 15 minutes ago · your session' })
      const age = within(row).getByText('15m')
      expect(age.getAttribute('dateTime')).toBe('2026-08-14T10:02:00Z')
      // No native tooltip; the exact time is the row's description and is in its details box.
      const described = (button: HTMLElement) => document.getElementById(button.getAttribute('aria-describedby')!)?.textContent
      const parent = runList().getByRole('button', { name: /^Working · coordinate · / })
      expect(age.getAttribute('title')).toBeNull()
      expect(row.getAttribute('title')).toBeNull()
      expect(described(row)).toBe(new Date('2026-08-14T10:02:00Z').toLocaleString())
      expect(described(parent)).toBe(new Date('2026-08-14T09:00:00Z').toLocaleString())

      act(() => {
        vi.advanceTimersByTime(60_000)
      })
      expect(within(row).getByText('16m')).toBe(age)
      expect(row.getAttribute('aria-label')).toMatch(/ · 16 minutes ago · your session$/)
    } finally {
      vi.useRealTimers()
    }
  })

  it("ages a wait's last check in a row's name while the row's own age holds", () => {
    vi.useFakeTimers({ now: new Date('2026-08-14T11:00:00Z') })
    try {
      useStore.setState({
        runs: {
          run_ci: toRecord(run({
            id: 'run_ci', task: 'land the fix', started_at: '2026-08-14T08:00:00Z', status: 'needs-attention', state: 'waiting-ci', reason: 'CI on #12', cause: 'report',
            wait: { kind: 'condition', detail: 'pr:acme/web#12:checks: open', verified_at: '2026-08-14T10:58:00Z' },
          })),
        },
      })
      render(<AppShell />)

      const row = runList().getByRole('button', { name: /checked 2m ago · 3 hours ago · your session$/ })
      act(() => {
        vi.advanceTimersByTime(10 * 60_000)
      })
      expect(row.getAttribute('aria-label')).toMatch(/checked 12m ago · 3 hours ago · your session$/)
    } finally {
      vi.useRealTimers()
    }
  })

  it('keeps a finish nobody has opened at full strength, nested child runs too, and says so in its name', () => {
    const repos = [workspace, otherWorkspace].map((w, i) => ({ workspace_id: w.id, name: w.name, path: w.name, branch: 'main', primary: i === 0 }))
    useStore.setState((s) => ({
      runs: {
        ...s.runs,
        run_5: toRecord(run({ id: 'run_5', task: 'bump the linter', status: 'failed', finish_unopened: true, repos })),
        run_parent: toRecord(run({ id: 'run_parent', task: 'coordinate' })),
        run_child: toRecord(run({
          id: 'run_child', task: 'port the parser', status: 'completed', parent_run_id: 'run_parent', finish_unopened: true,
        })),
      },
    }))
    render(<AppShell />)
    const shown = (state: string, task: string) => {
      const row = runList().getByRole('button', { name: new RegExp(`^${state} · (.+ · )?${task} · `) })
      return {
        unopened: row.getAttribute('aria-label')!.includes(' · Not opened yet · '),
        muted: within(row).getByText(task).className.includes('text-recede'),
        weight: within(row).getByText(task).className.includes('font-semibold') ? 600 : within(row).getByText(task).className.includes('font-medium') ? 500 : 400,
        unread: within(row).getByText(task).className.includes('text-unread'),
      }
    }

    const context = () => {
      const row = runList().getByRole('button', { name: /^Failed · .* · bump the linter · / })
      const tone = (el: Element) => ['text-text', 'text-muted', 'text-recede', 'text-icon-faint'].find((c) => el.classList.contains(c))
      return { prefix: tone(within(row).getByText(/\+1$/)), meta: tone(row.querySelector('time')!.parentElement!) }
    }

    fireEvent.click(runList().getByRole('button', { name: '1 finished' }))
    expect(shown('Failed', 'bump the linter')).toEqual({ unopened: true, muted: false, weight: 600, unread: true })
    expect(context()).toEqual({ prefix: 'text-muted', meta: 'text-icon-faint' })
    expect(shown('Completed', 'port the parser')).toEqual({ unopened: true, muted: false, weight: 600, unread: true })
    expect(shown('Merged', 'tidy the readme')).toEqual({ unopened: false, muted: true, weight: 400, unread: false })

    act(() => useStore.getState().applyFinishOpened('run_5'))

    expect(shown('Failed', 'bump the linter')).toEqual({ unopened: false, muted: true, weight: 400, unread: false })
    expect(context()).toEqual({ prefix: 'text-recede', meta: 'text-recede' })

    act(() => useStore.getState().navigate('run', { runId: 'run_5' }))
    expect(shown('Failed', 'bump the linter')).toEqual({ unopened: false, muted: false, weight: 500, unread: false })
    expect(context()).toEqual({ prefix: 'text-muted', meta: 'text-muted' })
  })

  it('folds a session’s subsessions independently and keeps Needs you subsessions visible', () => {
    useStore.setState((s) => ({
      runs: {
        ...s.runs,
        run_parent: toRecord(run({ id: 'run_parent', task: 'coordinate' })),
        run_child: toRecord(run({ id: 'run_child', task: 'running check', parent_run_id: 'run_parent' })),
        run_waiting: toRecord(run({ id: 'run_waiting', task: 'question for you', status: 'needs-attention', state: 'needs-you', reason: 'needs input: Which schema?', parent_run_id: 'run_parent' })),
      },
    }))
    render(<AppShell />)

    const disclosure = runList().getByRole('button', { name: 'Collapse 1 subsession' })
    expect(disclosure.getAttribute('aria-expanded')).toBe('true')
    expect(disclosure.querySelector('[data-slot=chevron]')?.getAttribute('class')).toContain('rotate-90')
    fireEvent.click(disclosure)
    expect(disclosure.getAttribute('aria-expanded')).toBe('false')
    expect(runList().queryByText('running check')).toBeNull()
    expect(runList().getByText('question for you')).toBeDefined()
    fireEvent.click(runList().getByRole('button', { name: 'Expand 1 subsession' }))
    expect(runList().getByText('running check')).toBeDefined()
  })

  it('keeps the family folded and remembers the finished children across a turn boundary', () => {
    const lead = run({ id: 'lead', task: 'coordinate' })
    const child = toRecord(run({ id: 'child', parent_run_id: lead.id, task: 'explain the results', status: 'needs-attention', state: 'answered' }))
    const done = toRecord(run({ id: 'done', parent_run_id: lead.id, task: 'run the tests', status: 'completed' }))
    useStore.setState({ runs: { lead: toRecord(lead), child, done } })
    render(<AppShell />)
    fireEvent.click(runList().getByRole('button', { name: '1 finished' }))
    expect(runList().getByText(done.task)).toBeDefined()
    act(() => useStore.setState({ runs: { lead: toRecord({ ...lead, status: 'needs-attention', state: 'waiting' }), child, done } }))
    expect(runList().getByRole('heading', { name: /^Turn ended/ })).toBeDefined()
    expect(runList().getByText(done.task)).toBeDefined()
    fireEvent.click(runList().getByRole('button', { name: 'Collapse 1 subsession' }))
    act(() => useStore.setState({ runs: { lead: toRecord(lead), child, done } }))
    expect(runList().queryByText(child.task)).toBeNull()
    fireEvent.click(runList().getByRole('button', { name: 'Expand 1 subsession' }))
    expect(runList().getByText(done.task)).toBeDefined()
  })

  it('re-renders only the row whose agent used a tool, not a session with subsessions', () => {
    useStore.setState((s) => ({
      runs: {
        ...s.runs,
        run_parent: toRecord(run({ id: 'run_parent', task: 'coordinate', harness: 'codex' })),
        run_child: toRecord(run({ id: 'run_child', task: 'running check', parent_run_id: 'run_parent' })),
      },
    }))
    render(<SidebarRuns />)
    expect(screen.getByRole('button', { name: 'Collapse 1 subsession' })).toBeDefined()
    vi.mocked(AgentGlyph).mockClear()

    act(() => useStore.getState().applyAgentEvent('run_1', { kind: 'tool_call', tool: 'Read', tool_use_id: 'tool_1' }, new Date().toISOString()))

    expect(vi.mocked(AgentGlyph).mock.calls.map(([props]) => props.agent)).toEqual(['claude'])
  })

  // A lead that started hundreds of subsessions: the store holds the open ones, the server counts the rest.
  it('counts the finished subsessions the server holds, and reads them a page at a time when asked', async () => {
    const history = [runHistory({ finished: 140, next_before: '5.run_x' })]
    const lead = run({ id: 'run_lead', task: 'coordinate', subsessions: { finished: 298, failed: 2 } })
    const working = run({ id: 'run_working', task: 'still at it', parent_run_id: 'run_lead' })
    act(() => useStore.getState().setRuns([lead, working, run({ id: 'run_4', task: 'tidy the readme', status: 'merged' })], history))
    const page = (from: number, next?: string) => ({
      runs: [
        { ...lead, subsessions: { finished: 298, failed: 2, next_before: next } },
        ...Array.from({ length: 10 }, (_, i) => run({ id: `run_child_${from + i}`, task: `check ${from + i}`, status: 'merged', parent_run_id: 'run_lead' })),
      ],
    })
    const read = vi.spyOn(api, 'runList').mockImplementation(async (params = {}) => (params.before ? page(10) : page(0, '3.run_child_9')))
    render(<AppShell />)

    expect(runList().getByRole('button', { name: /^Working · coordinate · 299 subsessions \/ 1 working \/ 2 failed \/ 296 done · / })).toBeDefined()
    // The Finished group counts the rows not read yet, and offers them.
    expect(runList().getByRole('button', { name: /^Finished\s*140$/ })).toBeDefined()
    expect(runList().getByRole('button', { name: 'Show older (139)' })).toBeDefined()

    fireEvent.click(runList().getByRole('button', { name: '298 finished' }))
    expect(await runList().findByText('check 0')).toBeDefined()
    expect(read).toHaveBeenCalledExactlyOnceWith({ parents: ['run_lead'], ancestors: true })
    fireEvent.click(runList().getByRole('button', { name: 'Show older (288)' }))
    expect(await runList().findByText('check 19')).toBeDefined()
    expect(read).toHaveBeenLastCalledWith({ parents: ['run_lead'], ancestors: true, before: '3.run_child_9' })
    expect(runList().getByRole('button', { name: 'Show older (278)' })).toBeDefined()
    expect(runList().getByRole('button', { name: /^Working · coordinate · 299 subsessions \/ 1 working \/ 2 failed \/ 296 done · / })).toBeDefined()
  })

  it('keeps Finished, and the way to its older rows, when the owner filter hides every row it holds', () => {
    const history = [runHistory({ finished: 9, owners: [ownerCounts(alice, { finished: 4 }), ownerCounts(bob, { finished: 5 })], next_before: '5.run_x' })]
    act(() => useStore.getState().setRuns([run({ id: 'run_theirs', task: 'tidy the readme', status: 'merged', member_id: bob.id })], history))
    act(() => useStore.setState({ ownerFilter: alice.id }))
    render(<AppShell />)

    expect(runList().getByRole('button', { name: /^Finished\s*4$/ })).toBeDefined()
    expect(runList().getByRole('button', { name: 'Show older (4)' })).toBeDefined()
  })

  it('leaves finished subsessions out until asked, and keeps a failed one listed', () => {
    const child = (id: string, task: string, over: Parameters<typeof run>[0]) =>
      toRecord(run({ id, task, parent_run_id: 'run_parent', ...over }))
    useStore.setState((s) => ({
      runs: {
        ...s.runs,
        run_parent: toRecord(run({ id: 'run_parent', task: 'coordinate' })),
        run_reported: child('run_reported', 'reported check', { status: 'needs-attention', state: 'finished', review: 'ready' }),
        run_stopped: child('run_stopped', 'stopped check', { status: 'completed', reason: 'stopped by parent session run_parent' }),
        run_failed: child('run_failed', 'failed check', { status: 'needs-attention', state: 'failed', outcome_unseen: true }),
      },
    }))
    render(<AppShell />)

    expect(runList().getByRole('button', { name: /^Working · coordinate · 3 subsessions \/ 1 failed \/ 2 done · / })).toBeDefined()
    expect(runList().getByText('failed check')).toBeDefined()
    expect(runList().queryByText('reported check')).toBeNull()
    expect(runList().queryByText('stopped check')).toBeNull()
    const finished = runList().getByRole('button', { name: '2 finished' })
    expect(finished.getAttribute('aria-expanded')).toBe('false')
    fireEvent.click(finished)
    expect(runList().getByText('reported check')).toBeDefined()
    expect(runList().getByText('stopped check')).toBeDefined()
    fireEvent.click(runList().getByRole('button', { name: 'Hide finished' }))
    expect(runList().queryByText('reported check')).toBeNull()

    act(() => useStore.getState().navigate('run', { runId: 'run_stopped' }))
    expect(runList().getByRole('button', { name: /stopped check/ }).getAttribute('aria-current')).toBe('page')
    expect(runList().queryByText('reported check')).toBeNull()
    expect(runList().getByRole('button', { name: '2 finished' })).toBeDefined()

    fireEvent.click(runList().getByRole('button', { name: 'Collapse 1 subsession' }))
    expect(runList().queryByRole('button', { name: '2 finished' })).toBeNull()
    expect(runList().queryByText('failed check')).toBeNull()
  })

  it('opens and turns the subsession arrow when the first child arrives', async () => {
    useStore.setState((s) => ({ runs: { ...s.runs, run_parent: toRecord(run({ id: 'run_parent', task: 'coordinate' })) } }))
    render(<AppShell />)
    expect(runList().queryByRole('button', { name: /subsession/ })).toBeNull()

    act(() => useStore.setState((s) => ({
      runs: {
        ...s.runs,
        run_child: toRecord(run({ id: 'run_child', task: 'new check', parent_run_id: 'run_parent' })),
      },
    })))

    const disclosure = await runList().findByRole('button', { name: 'Collapse 1 subsession' })
    expect(disclosure.getAttribute('aria-expanded')).toBe('true')
    expect(disclosure.querySelector('[data-slot=chevron]')?.getAttribute('class')).toContain('rotate-90')
    expect(runList().getByText('new check')).toBeDefined()
  })

  describe('people', () => {
    const dan = { id: 'mem_dan', display_name: 'Dan', color: '#911eb4', role: 'viewer' as const }
    const on = (...members: { id: string }[]) => members.map((member) => ({
      member_id: member.id, state: 'watching' as const, watching: ['run_1'], last_seen: '2026-08-14T10:10:00Z',
    }))
    const seed = (over: Parameters<typeof run>[0], ...present: { id: string }[]) =>
      useStore.setState((s) => ({
        members: { [alice.id]: alice, [bob.id]: bob, [vera.id]: vera, [dan.id]: dan },
        presence: on(...present),
        runs: { ...s.runs, run_1: toRecord(run(over)) },
      }))
    const row = () => runList().getByRole('button', { name: /^Working · rewrite the checkout flow/ })
    const details = () => document.querySelector<HTMLElement>('[data-slot=run-details]')

    it("shows the owner's avatar in their colour on someone else's session, and none on yours", () => {
      seed({ member_id: bob.id, account_member_id: alice.id, controller_member_id: vera.id })
      render(<AppShell />)

      const owner = within(row()).getByRole('img', { name: 'Bob' })
      expect(owner.style.getPropertyValue('--member')).toBe('#3cb44b')
      expect(row().getAttribute('aria-label')).toContain(" · Bob's session · Vera controls")
      expect(within(runList().getByRole('button', { name: /answer the schema question/ })).queryByRole('img', { name: 'Alice' })).toBeNull()
    })

    it('names who is on the run, its controller first, and the last controller while nobody controls', () => {
      seed({ controller_member_id: vera.id }, bob, alice, vera)
      const { unmount } = render(<AppShell />)
      expect(row().getAttribute('aria-label')).toMatch(/ · your session · Vera controls · you and Bob watching$/)
      unmount()

      seed({ controller_member_id: '', last_controller_member_id: bob.id }, alice, bob)
      render(<AppShell />)
      expect(row().getAttribute('aria-label')).toMatch(/ · nobody controls · Bob and you watching$/)
    })

    it('holds the run details while a row menu is open, until the menu closes or its session is gone', () => {
      vi.useFakeTimers()
      try {
        seed({ member_id: bob.id })
        render(<AppShell />)
        const rest = () => {
          fireEvent.pointerMove(row())
          act(() => {
            vi.advanceTimersByTime(400)
          })
        }
        const other = runList().getByRole('button', { name: /tidy the readme/ })

        rest()
        expect(details()).not.toBeNull()
        fireEvent.contextMenu(other, { button: 2 })
        expect(screen.getByRole('menu')).toBeDefined()
        expect(details()).toBeNull()
        fireEvent.pointerLeave(row())
        fireEvent.keyDown(screen.getByRole('menu'), { key: 'Escape' })
        expect(screen.queryByRole('menu')).toBeNull()
        expect(details()).toBeNull()

        fireEvent.contextMenu(other, { button: 2 })
        act(() => useStore.getState().removeRun('run_4'))
        expect(screen.queryByRole('menu')).toBeNull()
        rest()
        expect(details()).not.toBeNull()
      } finally {
        vi.useRealTimers()
      }
    })

    it('opens the run details beside a row a mouse rests on, in place of a native tooltip', () => {
      vi.useFakeTimers()
      try {
        seed({ member_id: bob.id, controller_member_id: vera.id }, alice, vera)
        render(<AppShell />)

        fireEvent.pointerMove(row())
        expect(details()).toBeNull()
        act(() => {
          vi.advanceTimersByTime(400)
        })
        const shown = within(details()!)
        expect(shown.getByText('rewrite the checkout flow')).toBeDefined()
        expect(shown.getByText(/^Working since [^:]*\.$/)).toBeDefined()
        expect(shown.getByText('main-repo')).toBeDefined()
        expect(shown.getByText('cloudfield/run-1-checkout')).toBeDefined()
        expect(shown.getByText('Started').nextElementSibling?.textContent).toBe(
          new Date('2026-08-14T10:02:00Z').toLocaleString([], { dateStyle: 'medium', timeStyle: 'short' }),
        )
        expect(shown.getByText('Owner').nextElementSibling?.textContent).toBe('BBob')
        expect(shown.getByText('Controlling').parentElement?.textContent).toBe('VVeraControlling')
        expect(shown.getByText('Alice (you)')).toBeDefined()

        fireEvent.pointerLeave(row())
        expect(details()).toBeNull()

        act(() => useStore.getState().applyRunController('run_1', '', vera.id))
        fireEvent.pointerMove(row())
        expect(within(details()!).getByText('Nobody is controlling').textContent).toBe('Nobody is controllingVera had control last')
      } finally {
        vi.useRealTimers()
      }
    })

    it('shows the run\'s warning on its own line under the state in the details', () => {
      vi.useFakeTimers()
      try {
        const warning = 'Codex dismissed questions that could not be recorded for you to see: no space left on device'
        seed({ reason: 'working in background: 1 task', warning })
        render(<AppShell />)

        expect(row().getAttribute('aria-label')).toContain(`Working in background: 1 task · ${warning} · `)
        fireEvent.pointerMove(row())
        act(() => {
          vi.advanceTimersByTime(400)
        })
        const state = within(details()!).getByText(/^Working since .*Working in background: 1 task/)
        expect(state.textContent).not.toContain('Codex dismissed')
        const line = within(details()!).getByText(warning).parentElement!
        expect(line.previousElementSibling).toBe(state.parentElement)
        expect(line.className).not.toContain('text-state-needs-you')
        expect(line.querySelector('svg')?.getAttribute('class')).toContain('text-state-warning')
      } finally {
        vi.useRealTimers()
      }
    })

    it('names the account in the details only for a server with logins or a run that carries one', () => {
      vi.useFakeTimers()
      try {
        seed({ account_member_id: bob.id, requested_account_member_id: alice.id })
        const view = render(<AppShell />)
        const shownDetails = () => {
          fireEvent.pointerMove(row())
          act(() => {
            vi.advanceTimersByTime(400)
          })
          return within(details()!)
        }
        expect(shownDetails().queryByText('Account')).toBeNull()
        view.unmount()

        useStore.setState((s) => ({ info: s.info && { ...s.info, features: ['logins'] } }))
        render(<AppShell />)
        expect(shownDetails().getByText('Account').nextElementSibling?.textContent).toBe("On Bob's account")
      } finally {
        vi.useRealTimers()
      }
    })

    it('lists seven lines of people at most in the details, after the control line, and counts the rest', () => {
      vi.useFakeTimers()
      try {
        const crowd = Array.from({ length: 9 }, (_, i) => ({
          id: `mem_${i}`, display_name: `Member ${i}`, color: '#4363d8', role: 'viewer' as const,
        }))
        useStore.setState((s) => ({
          members: { [alice.id]: alice, ...Object.fromEntries(crowd.map((member) => [member.id, member])) },
          presence: on(...crowd),
          runs: { ...s.runs, run_1: toRecord(run({ controller_member_id: '', last_controller_member_id: crowd[8].id })) },
        }))
        render(<AppShell />)
        fireEvent.pointerMove(row())
        act(() => {
          vi.advanceTimersByTime(400)
        })
        const lines = () => [...within(details()!).getByText('On this session').parentElement!.children].map((line) => line.textContent)

        expect(lines()).toEqual([
          'On this session',
          'Nobody is controllingMember 8 had control last',
          'MMember 8', 'MMember 0', 'MMember 1', 'MMember 2', 'MMember 3', 'MMember 4',
          'and 3 more',
        ])

        act(() => useStore.getState().setPresence(on(...crowd.slice(0, 7))))
        expect(lines()).toEqual([
          'On this session',
          'Nobody is controllingMember 8 had control last',
          ...crowd.slice(0, 7).map((member) => `M${member.display_name}`),
        ])
      } finally {
        vi.useRealTimers()
      }
    })

    it('shows a 120-character title whole in the details, and holds a longer one to that length', () => {
      vi.useFakeTimers()
      try {
        const title = Array.from({ length: 11 }, (_, i) => `checkout${String(i).padStart(2, '0')}`).join(' ')
        expect(title).toHaveLength(120)
        seed({ title })
        render(<AppShell />)
        fireEvent.pointerMove(runList().getByRole('button', { name: /^Working · checkout00/ }))
        act(() => {
          vi.advanceTimersByTime(400)
        })
        const shown = () => details()!.querySelector('p')!

        expect(shown().textContent).toBe(title)
        expect(shown().className).not.toContain('line-clamp')

        act(() => useStore.getState().applyRunTitle('run_1', `${title} and a tail no surface promised to keep`))
        expect(shown().textContent).toBe(`${title.slice(0, title.lastIndexOf(' '))}\u2026`)
      } finally {
        vi.useRealTimers()
      }
    })

    it('opens no details for a finger', () => {
      atViewport(1024, { pointer: 'coarse' })
      vi.useFakeTimers()
      try {
        render(<AppShell />)
        fireEvent.pointerMove(row())
        act(() => {
          vi.advanceTimersByTime(1000)
        })
        expect(details()).toBeNull()
      } finally {
        vi.useRealTimers()
      }
    })
  })

  it('prefixes a Needs you row from another workspace and answers it where it waits', () => {
    render(<AppShell />)

    const row = runList().getByRole('button', { name: /^Failed · docs-site · ship the invoice export/ })
    const item = row.closest('[data-slot="list-row"]') as HTMLElement
    fireEvent.click(within(item).getByRole('button', { name: 'Review' }))

    expect(useStore.getState().route).toEqual({ name: 'run', params: { runId: 'run_3', view: 'changes', main: 'session' } })
  })

  it("replies to an agent's question from its Session composer", () => {
    render(<AppShell />)

    const row = runList().getByRole('button', { name: /^Needs you · answer the schema question/ })
    // The frame drops `focus` from the route as it serves it.
    const routed = vi.fn()
    const stop = useStore.subscribe((s) => routed(s.route))
    fireEvent.click(within(row.closest('[data-slot="list-row"]') as HTMLElement).getByRole('button', { name: 'Reply' }))
    stop()

    expect(routed).toHaveBeenCalledWith({ name: 'run', params: { runId: 'run_2', view: 'session', focus: 'composer' } })
    expect(useStore.getState().route).toEqual({ name: 'run', params: { runId: 'run_2', view: 'session' } })
  })

  it('keeps one tab stop in the list and walks it with j, k and the arrows', () => {
    render(<AppShell />)
    const rows = runList().getAllByRole('button').filter((b) => b.hasAttribute('data-run-row'))
    expect(rows.filter((row) => row.tabIndex === 0)).toHaveLength(1)

    fireEvent.keyDown(document.body, { key: 'j' })
    expect(document.activeElement).toBe(rows[0])
    fireEvent.keyDown(document.body, { key: 'j' })
    expect(document.activeElement).toBe(rows[1])
    fireEvent.keyDown(rows[1], { key: 'ArrowUp' })
    expect(document.activeElement).toBe(rows[0])
    expect(rows[0].tabIndex).toBe(0)
    expect(rows[1].tabIndex).toBe(-1)
  })

  it('opens a session\'s menu at a right-click on its row, the closing verbs first', async () => {
    atViewport(1280)
    useStore.setState({ pausedRuns: { run_1: false } })
    render(<AppShell />)
    const row = runList().getAllByRole('button').find((b) => b.hasAttribute('data-run-row') && b.textContent?.includes(runs[0].task))!
    expect(screen.queryByRole('button', { name: 'More' })).toBeNull()

    expect(fireEvent.contextMenu(row, { button: 2, shiftKey: true })).toBe(true)
    expect(screen.queryByRole('menu')).toBeNull()

    expect(fireEvent.contextMenu(row, { button: 2, clientX: 40, clientY: 200 })).toBe(false)
    const menu = within(await screen.findByRole('menu', { name: 'Session actions' }))
    const items = menu.getAllByRole('menuitem').map((item) => item.textContent)
    expect(items.slice(0, 4)).toEqual(['Close session…', 'Kill session', 'Delete session', 'Open to the side'])
    expect(items).toContain('Send a message to the agent…')
    expect(items.at(-1)).toBe('Copy session ID')
    expect(useStore.getState().route.name).toBe('board')

    fireEvent.click(menu.getByRole('menuitem', { name: 'Delete session' }))
    const dialog = within(await screen.findByRole('alertdialog'))
    // The agent asks something meanwhile, which redraws the row under Needs you.
    act(() => useStore.getState().upsertRun({ ...runs[0], status: 'needs-attention', state: 'needs-you', reason: 'needs input: Which port?' }))
    expect(row.isConnected).toBe(false)
    await userEvent.click(dialog.getByRole('button', { name: 'Cancel' }))
    await waitFor(() => expect(document.activeElement?.getAttribute('data-run-row')).toBe(runs[0].id))
  })

  it('opens a Needs you row on the last chosen view', () => {
    useStore.setState({ runViewMemory: { run_3: 'session' } })
    render(<AppShell />)
    fireEvent.click(runList().getByRole('button', { name: /^Failed · docs-site · ship the invoice export/ }))
    expect(useStore.getState().shownRunView).toEqual({ runId: 'run_3', view: 'session' })
  })

  it('replies without making Session the view the session reopens on', () => {
    useStore.setState({ runViewMemory: { run_2: 'changes' } })
    render(<AppShell />)
    const row = runList().getByRole('button', { name: /^Needs you · answer the schema question/ })
    fireEvent.click(within(row.closest('[data-slot="list-row"]') as HTMLElement).getByRole('button', { name: 'Reply' }))
    expect(useStore.getState().runViewMemory.run_2).toBe('changes')
    useStore.setState({ runViewMemory: {} })
  })

  it('reopens a disconnected session on the view the member chose', () => {
    useStore.getState().upsertRun(run({ id: 'run_5', task: 'lost its agent', status: 'needs-attention', state: 'disconnected' }))
    act(() => useStore.getState().navigate('run', { runId: 'run_5', view: 'session' }))
    render(<AppShell />)
    fireEvent.click(runList().getByRole('button', { name: /lost its agent/ }))
    expect(useStore.getState().shownRunView).toEqual({ runId: 'run_5', view: 'session' })
    expect(useStore.getState().runViewMemory.run_5).toBe('session')
    useStore.setState({ runViewMemory: {} })
  })

  it('walks on from the open run when focus is outside the list', () => {
    act(() => useStore.getState().navigate('run', { runId: 'run_2' }))
    render(<AppShell />)
    const rows = runList().getAllByRole('button').filter((b) => b.hasAttribute('data-run-row'))
    const open = rows.findIndex((row) => row.getAttribute('aria-current') === 'page')

    fireEvent.keyDown(document.body, { key: 'j' })

    expect(document.activeElement).toBe(rows[open + 1])
  })

  it('opens the next run that needs you on u, oldest first, and wraps', () => {
    render(<AppShell />)

    fireEvent.keyDown(document.body, { key: 'u' })
    const first = useStore.getState().route
    fireEvent.keyDown(document.body, { key: 'u' })
    const second = useStore.getState().route
    fireEvent.keyDown(document.body, { key: 'u' })

    expect(new Set([first.params.runId, second.params.runId])).toEqual(new Set(['run_2', 'run_3']))
    expect(useStore.getState().route).toEqual(first)
  })

  it('lists everyone, then the viewer, then teammates by name in the owner filter', async () => {
    act(() => useStore.getState().setMembers([vera, bob, alice, { ...vera, id: 'mem_pat', display_name: 'Pat', pending: true }]))
    render(<AppShell />)

    const list = await openSelect(nav().getByRole('combobox', { name: 'Session owner' }))

    const names = ['Everyone', 'Alice (you)', 'Bob', 'Vera']
    expect(within(list).getAllByRole('option')).toEqual(names.map((name) => within(list).getByRole('option', { name })))
    await userEvent.keyboard('{Escape}')
  })

  it('names no one in the owner filter until the chosen member is loaded', () => {
    useStore.setState({ members: {}, hydrated: false, ownerFilter: bob.id })
    render(<AppShell />)
    const owner = nav().getByRole('combobox', { name: 'Session owner' })
    expect(owner.textContent).not.toContain(bob.id)
    expect(owner.textContent).not.toContain('Everyone')

    act(() => useStore.setState({ members: { [alice.id]: alice, [bob.id]: bob } }))
    expect(within(owner).getByText('Bob')).toBeDefined()
  })

  it("narrows Working and Finished to the chosen person's sessions, never Needs you", async () => {
    useStore.getState().upsertRun(run({ id: 'run_bob', task: "bob's migration", member_id: bob.id }))
    useStore.getState().upsertRun(run({ id: 'run_bob_done', task: "bob's cleanup", member_id: bob.id, status: 'merged' }))
    render(<AppShell />)
    const owner = nav().getByRole('combobox', { name: 'Session owner' })
    expect(within(owner).getByText('Everyone')).toBeDefined()

    await pickOption(owner, 'Bob')

    expect(useStore.getState().ownerFilter).toBe(bob.id)
    await waitFor(() => expect(within(owner).getByText('Bob')).toBeDefined())
    expect(runList().getByText("bob's migration")).toBeDefined()
    expect(runList().getByText("bob's cleanup")).toBeDefined()
    expect(runList().queryByText('rewrite the checkout flow')).toBeNull()
    expect(runList().queryByText('tidy the readme')).toBeNull()
    expect(runList().getByText('answer the schema question')).toBeDefined()
  })

  it('says when the owner filter hides every session and offers everyone', () => {
    useStore.setState({ runs: {}, ownerFilter: bob.id })
    render(<AppShell />)
    expect(runList().getByText('No sessions yet.')).toBeDefined()

    act(() => useStore.setState({ runs: { mine: toRecord(run({ id: 'mine', task: 'my session', status: 'merged' })) } }))
    expect(runList().getByText(/^No sessions of Bob here\./)).toBeDefined()
    fireEvent.click(runList().getByRole('button', { name: 'Show everyone' }))

    expect(useStore.getState().ownerFilter).toBe('')
    expect(runList().getByText('my session')).toBeDefined()

    act(() => useStore.setState({
      ownerFilter: alice.id,
      runs: { teammate: toRecord(run({ id: 'teammate', task: 'teammate session', member_id: bob.id, status: 'merged' })) },
    }))
    expect(runList().getByText(/^No sessions of yours here\./)).toBeDefined()
  })

  it('says so under Needs you when the owner filter hides every other group', () => {
    useStore.setState({ ownerFilter: bob.id })
    render(<AppShell />)
    expect(runList().getByText('answer the schema question')).toBeDefined()
    expect(runList().getByText(/^No sessions of Bob here\./)).toBeDefined()
  })

  it("says nothing of the sort while Needs you lists one of the chosen person's sessions", () => {
    useStore.setState({
      ownerFilter: alice.id,
      runs: {
        run_mine: toRecord(run({ id: 'run_mine', task: 'my stuck migration', status: 'needs-attention', state: 'needs-you', reason: 'needs input: Which schema?' })),
        run_theirs: toRecord(run({ id: 'run_theirs', task: 'teammate session', member_id: bob.id })),
      },
    })
    render(<AppShell />)
    expect(runList().getByText('my stuck migration')).toBeDefined()
    expect(runList().queryByText(/^No sessions of yours here\./)).toBeNull()
  })

  it("still says so when the chosen person's only Needs you row is in another workspace", () => {
    useStore.setState({
      ownerFilter: alice.id,
      runs: {
        run_mine: toRecord(run({ id: 'run_mine', task: 'my stuck migration', status: 'needs-attention', state: 'needs-you', reason: 'needs input: Which schema?', workspace_id: otherWorkspace.id })),
        run_theirs: toRecord(run({ id: 'run_theirs', task: 'teammate session', member_id: bob.id })),
      },
    })
    render(<AppShell />)
    expect(runList().getByText('my stuck migration')).toBeDefined()
    expect(runList().getByText(/^No sessions of yours here\./)).toBeDefined()
  })

  it('opens the palette from the search bar', () => {
    render(<AppShell />)
    fireEvent.click(nav().getByRole('button', { name: 'Search' }))
    expect(useStore.getState().paletteOpen).toBe(true)
  })
})

describe('navigation', () => {
  it('marks the open page tab, keeps Members and Settings beside the account for every role, and Manage workspaces in the switcher', async () => {
    useStore.setState((s) => ({ info: s.info && { ...s.info, member: { ...s.info.member, role: 'collaborator' } } }))
    render(<AppShell />)

    const navigation = within(screen.getByRole('navigation', { name: 'Main navigation' }))
    fireEvent.click(navigation.getByRole('button', { name: 'Environment' }))
    expect(useStore.getState().route.name).toBe('environment')
    expect(navigation.getByRole('button', { name: 'Environment' }).getAttribute('aria-current')).toBe('page')
    expect(navigation.getByRole('button', { name: 'Home' }).getAttribute('aria-current')).toBeNull()

    for (const name of ['Members', 'Settings']) {
      const button = nav().getByRole('button', { name })
      expect(button.getAttribute('aria-current')).toBeNull()
      fireEvent.click(button)
      expect(useStore.getState().route.name).toBe(name.toLowerCase())
      expect(button.getAttribute('aria-current')).toBe('page')
    }
    fireEvent.keyDown(nav().getByRole('button', { name: /^Workspace:/ }), { key: 'Enter' })
    fireEvent.click(await screen.findByRole('menuitem', { name: 'Manage workspaces' }))
    expect(useStore.getState().route.name).toBe('workspaces')
  })
})

describe('workspace switcher', () => {
  it('shows the open workspace its own Needs you count closed, and each workspace its own in the menu', async () => {
    render(<AppShell />)

    const trigger = nav().getByRole('button', { name: 'Workspace: main-repo, 1 session needs you' })
    fireEvent.keyDown(trigger, { key: 'Enter' })

    expect(await screen.findByRole('menuitemradio', { name: 'main-repo, 1 session needs you' })).toBeDefined()
    fireEvent.click(screen.getByRole('menuitemradio', { name: 'docs-site, 1 session needs you' }))
    expect(useStore.getState().activeWorkspace).toBe(otherWorkspace.id)
  })

  it('opens every workspace from All workspaces', async () => {
    render(<AppShell />)
    fireEvent.keyDown(nav().getByRole('button', { name: /^Workspace:/ }), { key: 'Enter' })
    fireEvent.click(await screen.findByRole('menuitem', { name: 'All workspaces' }))
    expect(useStore.getState().route.name).toBe('overview')
  })

  it('opens the active workspace settings', async () => {
    render(<AppShell />)
    fireEvent.keyDown(nav().getByRole('button', { name: /^Workspace:/ }), { key: 'Enter' })
    fireEvent.click(await screen.findByRole('menuitem', { name: 'Workspace settings' }))
    expect(useStore.getState().route).toEqual({ name: 'workspace', params: { workspaceId: useStore.getState().activeWorkspace } })
  })
})

describe('sidebar visibility', () => {
  it('hides on Mod+B, leaves a terminal its keys, and reopens from the toolbar', async () => {
    render(<AppShell />)
    const terminal = document.createElement('div')
    terminal.className = 'xterm'
    document.body.append(terminal)
    onTestFinished(() => terminal.remove())

    fireEvent.keyDown(terminal, { key: 'b', ctrlKey: true })
    expect(useStore.getState().sidebarCollapsed).toBe(false)

    fireEvent.keyDown(window, { key: 'b', ctrlKey: true })
    // It glides shut, then leaves.
    await waitFor(() => expect(screen.queryByRole('navigation', { name: 'Cloudfield' })).toBeNull())

    fireEvent.click(within(screen.getByRole('main')).getByRole('button', { name: 'Show sidebar' }))
    expect(screen.getByRole('navigation', { name: 'Cloudfield' })).toBeDefined()
  })
})

/** The short line shows; a screen reader gets the whole sentence, which hover shows as the tooltip. */
function expectPromptLine(sentence: string) {
  const line = nav().getByTitle(sentence)
  expect(within(line).getByText('Server update available').getAttribute('aria-hidden')).toBe('true')
  expect(within(line).getByText(sentence).className).toContain('sr-only')
  expect(within(line).getByRole('button', { name: 'Update' })).toBeDefined()
}

describe('update notice and footer', () => {
  it('says what is available in one row and opens the updates dialog', async () => {
    useStore.setState({ update: updateStatus() })
    render(<AppShell />)

    expect(nav().getByText(/is available/)).toBeDefined()
    fireEvent.click(nav().getByRole('button', { name: 'Update' }))
    expect(await screen.findByRole('heading', { name: 'Updates' })).toBeDefined()
  })

  it('prompts only a super admin for a server release, and tells one that automatic updates are now off', () => {
    const behind = serverUpdateStatus({ update_available: true, prompt: 'v1.3.0' })
    useStore.setState({ info: { ...serverInfo, member: bob }, serverUpdate: behind })
    const member = render(<AppShell />)
    expect(nav().queryByText(/available/)).toBeNull()
    member.unmount()

    useStore.setState({ info: serverInfo, serverUpdate: behind })
    const admin = render(<AppShell />)
    expectPromptLine('Server 1.3.0 is available')
    admin.unmount()

    useStore.setState({ serverUpdate: { ...behind, prompt: undefined } })
    const declined = render(<AppShell />)
    expect(nav().queryByText(/available/)).toBeNull()
    declined.unmount()

    // Only an off server prompts; one that updates itself schedules what it takes.
    useStore.setState({ serverUpdate: { ...behind, auto_update: 'idle', prompt: undefined } })
    const idle = render(<AppShell />)
    expect(nav().queryByText(/available/)).toBeNull()
    idle.unmount()

    useStore.setState({ serverUpdate: { ...behind, prompt: undefined, auto_update_note: 'off' } })
    render(<AppShell />)
    const note = nav().getByRole('status')
    expect(within(note).getByText('Auto-updates are now off')).toBeDefined()
    expect(within(note).getByRole('button', { name: 'Choose' })).toBeDefined()
    expect(note.getAttribute('title')).toContain('Automatic server updates are now a choice and start off.')
  })

  it('names each release an upgraded server prompts for over its upgrade note, which the dialog it opens still shows', async () => {
    useStore.setState({ info: serverInfo, serverUpdate: serverUpdateStatus({ update_available: true, prompt: 'v1.3.0', auto_update_note: 'off' }) })
    render(<AppShell />)
    expectPromptLine('Server 1.3.0 is available')
    expect(nav().queryByText('Auto-updates are now off')).toBeNull()
    fireEvent.click(nav().getByRole('button', { name: 'Update' }))
    expect(await screen.findByText('Automatic server updates are now a choice')).toBeDefined()
  })

  it('names a scheduled server update as scheduled, not in progress', () => {
    const pending = { version: 'v1.3.0', requested_by: 'server', requested_at: '2026-11-29T10:00:00Z', by_server: true, rule: 'available' as const }
    useStore.setState({ info: serverInfo, serverUpdate: serverUpdateStatus({ update_available: true, auto_update: 'available', pending }) })
    render(<AppShell />)
    expect(nav().getByRole('status').textContent).toBe('Server update scheduled/ Details')
    expect(nav().queryByText(/in progress/)).toBeNull()
  })

  it('prompts a super admin of an off server from the status the available event re-reads, not once per copy', async () => {
    const current = serverUpdateStatus({ latest: 'v1.2.3' })
    const answers: ((status: ServerUpdateStatus) => void)[] = []
    const read = vi.fn(() => new Promise<ServerUpdateStatus>((resolve) => { answers.push(resolve) }))
    const prompted = serverUpdateStatus({ update_available: true, latest: 'v1.3.0', prompt: 'v1.3.0' })
    useStore.setState({ info: serverInfo, serverUpdate: current })
    render(<AppShell />)
    const event = (workspaceID: string) => ({ id: `ev-${workspaceID}`, seq: 0, run_id: '', workspace_id: workspaceID, type: 'server.update', actor_id: 'server', time: '2026-11-29T10:00:00Z', payload: { phase: 'available', version: 'v1.3.0', rule: 'off' } }) as Event
    const client = fakeApi({ serverUpdateStatus: read })
    await act(async () => {
      await applyEvent(useStore, event(workspace.id), client)
      await applyEvent(useStore, event(otherWorkspace.id), client)
    })
    expect(read).toHaveBeenCalledTimes(1)
    // A frame replayed on reconnect may name a release declined since: only the status prompts.
    expect(nav().queryByText(/available/)).toBeNull()
    // The second copy landed after the read was asked, so it is asked once more.
    await act(async () => answers[0](prompted))
    expect(read).toHaveBeenCalledTimes(2)
    await act(async () => answers[1](prompted))
    expect(nav().getByTitle('Server 1.3.0 is available')).toBeDefined()
  })

  it('re-reads the status when the server takes an attempt back, for the time of the next one', async () => {
    const read = vi.fn(async () => serverUpdateStatus({ update_available: true, auto_update: 'available' }))
    useStore.setState({ info: serverInfo, serverUpdate: serverUpdateStatus({ update_available: true, auto_update: 'available' }) })
    const event = { id: 'ev-back', seq: 0, run_id: '', workspace_id: workspace.id, type: 'server.update', actor_id: 'server', time: '2026-11-29T10:00:00Z', payload: { phase: 'scheduled', version: 'v1.3.0', rule: 'available', detail: 'a session was starting' } } as Event
    await act(async () => {
      await applyEvent(useStore, event, fakeApi({ serverUpdateStatus: read }))
    })
    expect(read).toHaveBeenCalledTimes(1)
  })

  it('prompts nobody before the status is read, nor for a server that cannot update itself', () => {
    useStore.setState({ info: serverInfo, update: updateStatus({ server_behind: true, cli: { ...updateStatus().cli, latest: 'v1.2.3', update_available: false } }) })
    const unread = render(<AppShell />)
    expect(nav().queryByText(/available/)).toBeNull()
    unread.unmount()

    useStore.setState({ serverUpdate: serverUpdateStatus({ update_available: true, capable: false, incapable: 'not running under systemd' }) })
    render(<AppShell />)
    expect(nav().queryByText(/available/)).toBeNull()
  })

  it('ends the prompt when its release is cancelled, and offers a prompted release over a failed attempt at another', () => {
    useStore.setState({ info: serverInfo, serverUpdate: serverUpdateStatus({ update_available: true, prompt: 'v1.3.0' }) })
    render(<AppShell />)
    expect(nav().getByTitle('Server 1.3.0 is available')).toBeDefined()
    act(() => useStore.getState().applyServerUpdate({ phase: 'cancelled', version: 'v1.3.0' }))
    expect(nav().queryByText(/available/)).toBeNull()

    act(() => useStore.setState({
      serverUpdateProgress: null,
      serverUpdate: serverUpdateStatus({ update_available: true, phase: 'failed', to_version: 'v1.2.5', error: 'download: 404', prompt: 'v1.3.0' }),
    }))
    expectPromptLine('Server 1.3.0 is available')
  })

  it('takes a cancel that says why for no decline, as when turning automatic updates off', () => {
    useStore.setState({ info: serverInfo, serverUpdate: serverUpdateStatus({ update_available: true, prompt: 'v1.3.0' }) })
    render(<AppShell />)
    act(() => useStore.getState().applyServerUpdate({ phase: 'cancelled', version: 'v1.3.0', actor_id: 'server', detail: 'automatic updates were turned off' }))
    expectPromptLine('Server 1.3.0 is available')
  })

  it('keeps the line of a server from before the setting for its super admins, and of one too old to serve the status', () => {
    useStore.setState({ info: serverInfo, serverUpdate: serverUpdateStatus({ update_available: true, auto_update: undefined }) })
    const admin = render(<AppShell />)
    expectPromptLine('Server 1.3.0 is available')
    admin.unmount()

    // Its status read was refused as an unknown method; update.check says it is behind.
    useStore.setState({ serverUpdate: null, serverUpdateUnsupported: true, update: updateStatus({ server_behind: true, cli: { ...updateStatus().cli, update_available: false } }) })
    render(<AppShell />)
    expectPromptLine('Server 1.3.0 is available')
  })

  it('offers no client update the gateway refuses until the server updates', () => {
    useStore.setState({ info: { ...serverInfo, member: bob }, serverUpdate: serverUpdateStatus({ update_available: true }), update: updateStatus({ server_behind: true, server_first: true }) })
    render(<AppShell />)
    expect(nav().queryByText(/available/)).toBeNull()
  })

  it('keeps the line of a server from before the setting for members too', () => {
    useStore.setState({ info: { ...serverInfo, member: bob }, serverUpdate: serverUpdateStatus({ update_available: true, auto_update: undefined }) })
    render(<AppShell />)
    expect(nav().getByRole('status').textContent).toBe('Server 1.3.0 is available, ask an admin/ Update')
  })

  it('leaves a packaged CLI to its app, with no row', () => {
    const update = updateStatus()
    useStore.setState({ update: { ...update, cli: { ...update.cli, packaged: 'Android app' } } })
    render(<AppShell />)

    expect(nav().queryByText(/is available/)).toBeNull()
  })

  it('checks for updates from the footer menu, bringing a dismissed one back', async () => {
    const update = updateStatus()
    useStore.setState({ update, dismissedUpdates: { cli: update.cli.latest ?? '', server: '', shell: '' } })
    render(<AppShell />)
    expect(nav().queryByText(/is available/)).toBeNull()

    fireEvent.keyDown(nav().getByRole('button', { name: 'Alice, Connecting' }), { key: 'Enter' })
    fireEvent.click(await screen.findByRole('menuitem', { name: 'Check for updates…' }))

    expect(useStore.getState().updatesOpen).toBe(true)
    expect(useStore.getState().dismissedUpdates.cli).toBe('')
  })

  describe('the footer menu on the local gateway', () => {
    const reload = vi.fn()
    beforeEach(() => {
      reload.mockClear()
      vi.stubGlobal('location', { ...window.location, reload })
      useStore.setState({
        capabilities: { gateway: 'local', methods: ['*'], ws: ['events'], local: ['link.status', 'link.switch', 'edge.link'] },
        linkStatus: {
          server_configured: true,
          linked: false,
          addr: 'lab:2222',
          user: 'alice',
          repo: '',
          default: { name: '', addr: 'lab:2222' },
          links: [{ name: 'home', addr: 'home:2222' }, { name: 'lab', addr: 'lab:2222' }],
        },
      })
    })
    afterEach(() => vi.unstubAllGlobals())
    const open = async () => {
      fireEvent.keyDown(nav().getByRole('button', { name: 'Alice, server lab, Connecting' }), { key: 'Enter' })
      return within(await screen.findByRole('menu'))
    }

    it('names the server in use on the account button', () => {
      render(<AppShell />)
      expect(nav().getByRole('button', { name: 'Alice, server lab, Connecting' }).textContent).toBe('AAlicelab')
    })

    it('lists each saved server once, checks the one in use, and switches to another', async () => {
      const spy = vi.spyOn(api, 'localLinkSwitch').mockResolvedValue({ active: 'home' })
      onTestFinished(() => spy.mockRestore())
      render(<AppShell />)
      const menu = await open()

      const servers = menu.getAllByRole('menuitemradio')
      expect(servers.map((item) => [item.textContent, item.getAttribute('aria-checked')])).toEqual([['homehome:2222', 'false'], ['lablab:2222', 'true']])
      fireEvent.click(servers[0])

      await waitFor(() => expect(reload).toHaveBeenCalled())
      expect(spy).toHaveBeenCalledWith('home')
    })

    it('stays put and says why when the other server cannot be reached', async () => {
      const spy = vi.spyOn(api, 'localLinkSwitch').mockRejectedValue(new Error('server unreachable: dial home:2222: connection refused'))
      onTestFinished(() => spy.mockRestore())
      render(<><AppShell /><Toaster /></>)

      fireEvent.click((await open()).getByRole('menuitemradio', { name: /^home/ }))

      expect(await screen.findByText('server unreachable: dial home:2222: connection refused')).toBeDefined()
      expect(reload).not.toHaveBeenCalled()
    })

    it('opens the sign-in screen from Link another server', async () => {
      render(<AppShell />)

      fireEvent.click((await open()).getByRole('menuitem', { name: 'Link another server' }))

      expect(useStore.getState().route).toEqual({ name: 'onboarding', params: { link: 'another' } })
    })
  })

  it('has no Server group on a dashboard the server serves itself', async () => {
    useStore.setState({ capabilities: { gateway: 'server', methods: ['*'], ws: ['events'] } })
    render(<AppShell />)

    fireEvent.keyDown(nav().getByRole('button', { name: 'Alice, Connecting' }), { key: 'Enter' })
    await screen.findByRole('menuitem', { name: 'Keyboard shortcuts' })

    expect(screen.queryByText('Server')).toBeNull()
    expect(screen.queryByRole('menuitemradio', { name: /:2222/ })).toBeNull()
  })

  it('opens the shortcuts and switches the theme from the footer menu', async () => {
    render(<AppShell />)
    const footer = nav().getByRole('button', { name: 'Alice, Connecting' })

    fireEvent.keyDown(footer, { key: 'Enter' })
    fireEvent.click(await screen.findByRole('menuitem', { name: 'Keyboard shortcuts' }))
    expect(useStore.getState().shortcutsOpen).toBe(true)
  })
})

describe('phone shell', () => {
  it('opens More from the tab bar and closes it on navigation, focusing the view', async () => {
    atViewport(390, { pointer: 'coarse' })
    render(<AppShell />)

    expect(screen.queryByRole('navigation', { name: 'Cloudfield' })).toBeNull()
    const tabs = within(screen.getByRole('navigation', { name: 'Main navigation' }))
    fireEvent.click(tabs.getByRole('button', { name: 'More pages' }))

    const more = within(await screen.findByRole('dialog', { name: 'More' }))
    fireEvent.click(more.getByRole('button', { name: 'Settings' }))

    await waitFor(() => expect(screen.queryByRole('dialog', { name: 'More' })).toBeNull())
    await waitFor(() => expect(document.activeElement).toBe(screen.getByRole('heading', { level: 1, name: 'Settings' })))
  })

  it('counts the sessions waiting in Review on its tile in More', async () => {
    atViewport(390, { pointer: 'coarse' })
    useStore.getState().upsertRun(run({ id: 'run_done', task: 'add retry to the export', status: 'needs-attention', state: 'finished', review: 'ready' }))
    render(<AppShell />)
    fireEvent.click(within(screen.getByRole('navigation', { name: 'Main navigation' })).getByRole('button', { name: 'More pages' }))
    const tile = within(await screen.findByRole('dialog', { name: 'More' })).getByRole('button', { name: 'Review, 1 to review' })
    expect(tile.querySelector('[data-slot="count-badge"]')!.className).toContain('text-state-done')
  })

  it("narrows the Sessions page to one person's sessions from its header", async () => {
    atViewport(390, { pointer: 'coarse' })
    useStore.getState().upsertRun(run({ id: 'run_bob', task: "bob's migration", member_id: bob.id }))
    act(() => useStore.getState().navigate('sessions'))
    render(<AppShell />)

    await pickOption(screen.getByRole('combobox', { name: 'Session owner' }), 'Bob')

    const list = within(screen.getByRole('region', { name: 'Sessions' }))
    await waitFor(() => expect(list.queryByText('rewrite the checkout flow')).toBeNull())
    expect(list.getByText("bob's migration")).toBeDefined()
  })

  it('names the update line inside More on its tab, as the dot shows it', () => {
    atViewport(390, { pointer: 'coarse' })
    useStore.setState({ info: serverInfo, serverUpdate: serverUpdateStatus({ update_available: true, prompt: 'v1.3.0' }) })
    render(<AppShell />)
    const tabs = within(screen.getByRole('navigation', { name: 'Main navigation' }))
    expect(tabs.getByRole('button', { name: 'More pages, Server 1.3.0 is available' })).toBeDefined()
  })

  it('opens a run page full screen, over the top bar and the tab bar', async () => {
    atViewport(390, { pointer: 'coarse' })
    useStore.setState({ route: { name: 'run', params: { runId: 'run_2' } } })
    render(<AppShell />)

    expect(await screen.findByRole('button', { name: 'Back' })).toBeDefined()
    expect(screen.queryByRole('navigation', { name: 'Main navigation' })).toBeNull()
    expect(topBanners()).toHaveLength(0)
  })

  it('counts only decisions on the Needs you tab even with history from an older server', async () => {
    atViewport(390, { pointer: 'coarse' })
    const item = { workspace_id: workspace.id, harness: 'claude', reason: '', since: '2026-08-14T10:02:00Z' }
    const spy = vi.spyOn(api, 'attentionList').mockResolvedValue({ items: [
      ...['ready', 'ended', 'checkout-kept'].map((kind) => ({ ...item, kind: kind as AttentionKind, run_id: `old_${kind}`, title: `history ${kind}` })),
      { ...item, kind: 'failed', run_id: 'run_2', title: 'failed one' },
      { ...item, kind: 'permission', run_id: 'run_3', title: 'asks one' },
    ] })
    onTestFinished(() => {
      spy.mockRestore()
      useAttention.setState({ items: null })
    })
    useStore.setState({ route: { name: 'needs-you', params: {} } })
    render(<AppShell />)

    const tabs = within(screen.getByRole('navigation', { name: 'Main navigation' }))
    expect(await tabs.findByRole('button', { name: 'Needs you, 2' })).toBeDefined()
    const cards = within(screen.getByRole('list', { name: 'Needs you' }))
    expect(cards.getAllByRole('group').map((card) => card.getAttribute('aria-label'))).toEqual(['asks one', 'failed one'])
    expect(screen.queryByText(/^history /)).toBeNull()
  })
})

describe('merge proposals', () => {
  const proposal = {
    id: 'prop_1', minted_id: alice.id, proposer_id: bob.id, keep_settings_of: bob.id, plan_digest: 'd',
    expires_at: '2026-10-14T00:10:00Z', refusal: 'the members changed since the proposal; cancel it with cloudfield member merge cancel and propose again',
  }

  it('opens Profile at Sign-ins from the board card with the sidebar collapsed', async () => {
    useStore.setState({ sidebarCollapsed: true, mergeProposals: [proposal], profileOpen: false })
    render(<AppShell />)

    const card = (await screen.findByText((_, el) => el?.tagName === 'H3' && el.textContent === 'Bob proposes merging their sign-ins into your member')).closest('[data-merge-proposal-id]') as HTMLElement
    // A right-to-left name keeps its own direction and does not pull the words after it along.
    expect(card.querySelector('h3 bdi')?.textContent).toBe('Bob')
    fireEvent.click(within(card).getByRole('button', { name: 'Review' }))
    const profile = await screen.findByRole('dialog', { name: 'Profile' })
    expect(within(profile).getByRole('region', { name: 'Sign-ins' })).toBeDefined()
  })

  it('counts a proposal to accept in the sidebar Needs you and opens Profile from its row', async () => {
    useStore.setState({ runs: {}, mergeProposals: [proposal], profileOpen: false })
    render(<AppShell />)

    fireEvent.click(runList().getByRole('button', { name: /A merge proposal waiting for you/ }))
    expect(await screen.findByRole('dialog', { name: 'Profile' })).toBeDefined()
  })
})

describe('mentions', () => {
  const setup = (over: Partial<ReturnType<typeof useStore.getState>>) => {
    useStore.setState({ profileOpen: false, ...over })
    act(() => useAttention.setState({ items: [], mentions: [attentionMention({ message_id: 'm1', workspace_id: otherWorkspace.id }), attentionMention({ message_id: 'm2' })] }))
    const seen = vi.spyOn(api, 'runRoomMentionSeen').mockResolvedValue({})
    const list = vi.spyOn(api, 'attentionList').mockReturnValue(new Promise(() => {}))
    onTestFinished(() => {
      seen.mockRestore()
      list.mockRestore()
      useAttention.setState({ items: null, mentions: [], seen: new Set(), mentionErrors: {} })
    })
    return seen
  }
  const group = () => runList().getByRole('button', { name: /^Needs you/ })
  const rows = () => within(runList().getByRole('list', { name: 'Mentions' }))

  it('keep Needs you on screen alone, whatever the workspace and owner filters, and count in it and in the top bar alike', () => {
    setup({ runs: {}, activeWorkspace: workspace.id, ownerFilter: bob.id })
    render(<AppShell />)
    expect(group().textContent).toBe('Needs you2')
    expect(runList().getByRole('heading', { name: 'Mentions' })).toBeDefined()
    expect(rows().getAllByRole('button', { name: /^Bob mentioned you in rewrite the checkout flow/ })).toHaveLength(2)
    expect(within(screen.getByRole('navigation', { name: 'Main navigation' })).getByRole('button', { name: 'Needs you, 2 waiting' })).toBeDefined()
  })

  it('join the arrow keys of the list and open the session at the message', () => {
    setup({ runs: {} })
    render(<AppShell />)
    const [first, second] = rows().getAllByRole('button', { name: /^Bob mentioned you/ })
    first!.focus()
    fireEvent.keyDown(first!, { key: 'ArrowDown' })
    expect(document.activeElement).toBe(second)
    fireEvent.click(second!)
    expect(useStore.getState().route.params).toMatchObject({ runId: 'run_1', message: 'm2', kind: 'comment' })
  })

  it('leave with Mark as read, and a refused one comes back and says why', async () => {
    const seen = setup({ runs: {} })
    render(<><AppShell /><Toaster /></>)
    fireEvent.click(rows().getAllByRole('button', { name: 'Mark as read' })[0]!)
    expect(group().textContent).toBe('Needs you1')
    seen.mockRejectedValueOnce(new Error('server unreachable'))
    fireEvent.click(rows().getByRole('button', { name: 'Mark as read' }))
    expect(runList().queryByRole('button', { name: /^Needs you/ })).toBeNull()
    expect(await screen.findByText('server unreachable')).toBeDefined()
    expect(group().textContent).toBe('Needs you1')
  })
})
