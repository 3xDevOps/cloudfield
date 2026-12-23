import { act, cleanup, render, screen } from '@testing-library/react'
import { checkpointOf, LaunchTrack, PageTrack, useCheckpoint } from '@/components/launch/launch-track'
import type { Run } from '@/lib/types'
import { useStore } from '@/store'
import { alice, bob, run, serverInfo } from '@/test/fixtures'

const agent = { glyph: 'claude', name: 'Claude Code' }
const states = () => screen.getAllByRole('listitem').map((li) => li.dataset.state)
const times = () => [...document.querySelectorAll('[data-slot=launch-track-time]')].map((el) => el.textContent)
const wait = (ms: number) => act(() => vi.advanceTimersByTime(ms))

beforeEach(() => {
  vi.useFakeTimers({ now: new Date('2026-12-22T12:00:00Z') })
  useStore.setState({ runs: {}, info: serverInfo })
})

afterEach(() => {
  cleanup()
  vi.useRealTimers()
  useStore.setState(useStore.getInitialState(), true)
})

describe('checkpointOf', () => {
  const at = (step?: string) => checkpointOf(run({ status: 'provisioning', sandbox: { state: step ? 'starting' : 'awake', step } }), false)

  it('reads each step the server names, in order', () => {
    expect(['Checking out the branch', 'Starting sandbox', 'Running setup', 'Starting the agent'].map(at)).toEqual([0, 1, 2, 3])
  })

  it('stays at the sandbox with no step, or one it does not know', () => {
    expect(at()).toBe(1)
    expect(at('Something new')).toBe(1)
  })

  it('waits at the branch while queued, at the agent once the sandbox is up, and is over once the agent is', () => {
    expect(checkpointOf(run({ status: 'queued' }), false)).toBe(0)
    expect(checkpointOf(run({ status: 'running' }), true)).toBe(3)
    expect(checkpointOf(run({ status: 'running' }), false)).toBeNull()
    expect(checkpointOf(run({ status: 'failed' }), true)).toBeNull()
  })
})

describe('the checkpoints of a start', () => {
  it('marks what is passed, under way and ahead, and names the step', () => {
    render(<LaunchTrack at={2} agent={agent} />)
    expect(states()).toEqual(['done', 'done', 'active', 'next'])
    expect(document.querySelector('[aria-current=step]')?.textContent).toContain('Setup')
    expect(screen.getByRole('status').textContent).toBe('Running setup')
    expect(screen.getByText('Claude Code')).toBeDefined()
  })

  it('pops the check of a step passed while it shows, never of one passed before', () => {
    const view = render(<LaunchTrack at={1} agent={agent} />)
    view.rerender(<LaunchTrack at={2} agent={agent} />)
    const pops = screen.getAllByRole('listitem').map((li) => li.querySelector('svg')!.classList.contains('animate-pop-in'))
    expect(pops).toEqual([false, true, false, false])
  })

  it('counts the step under way from its first second and keeps the time of each one passed', () => {
    const view = render(<LaunchTrack at={0} began={Date.now()} agent={agent} />)
    expect(times()).toEqual(['', '', '', ''])
    wait(2400)
    expect(times()[0]).toMatch(/^[12]s$/)
    view.rerender(<LaunchTrack at={1} agent={agent} />)
    expect(times()).toEqual(['2.4s', '', '', ''])
    wait(12_000)
    view.rerender(<LaunchTrack at={3} agent={agent} />)
    // Setup was never seen, so it has no time of its own.
    expect(times()).toEqual(['2.4s', '12s', '', ''])
  })

  it('counts from the press of Launch when the session is already past its branch', () => {
    render(<LaunchTrack at={1} began={Date.now() - 300} agent={agent} />)
    expect(times()).toEqual(['0.3s', '', '', ''])
  })

  it('ends with all passed and the agent ready, under its own mark', () => {
    render(<LaunchTrack at={4} agent={agent} />)
    expect(states()).toEqual(['done', 'done', 'done', 'done'])
    expect(document.querySelector('[aria-current]')).toBeNull()
    expect(screen.getByRole('status').textContent).toBe('Claude Code is ready')
    expect(screen.getAllByRole('listitem')[3]!.querySelector('[data-slot=agent-glyph]')).not.toBeNull()
  })

  it('claims no time for steps passed before it was opened', () => {
    render(<LaunchTrack id="run_opened_late" at={1} agent={agent} />)
    wait(5000)
    expect(times()).toEqual(['', '', '', ''])
  })
})

describe('on the session\'s own page', () => {
  function At({ id }: { id: string }) {
    return <output>{String(useCheckpoint(useStore((s) => s.runs[id])!))}</output>
  }
  const at = () => document.querySelector('output')!.textContent
  let seq = 1
  const ack = (live: boolean, starting: boolean) => {
    useStore.getState().acpAck('run_page', { ok: true, seq: 0, replay: 0, epoch: 0, live, starting, has_control: false })
    useStore.getState().acpStream('run_page', 'live')
  }
  const set = (patch: Partial<Run>, stream: 'none' | 'starting' | 'live') => act(() => {
    useStore.getState().upsertRun(run({ id: 'run_page', status: 'running', task: 'Round the totals', status_seq: ++seq, ...patch }))
    if (stream !== 'none') ack(stream === 'live', stream === 'starting')
  })

  it('stays, all passed, until the first message has had its moment', () => {
    set({}, 'starting')
    render(<At id="run_page" />)
    expect(at()).toBe('3')
    set({}, 'live')
    expect(at()).toBe('4')
    // A quick turn ends before its first message is read.
    set({ status: 'needs-attention' }, 'none')
    expect(at()).toBe('4')
    wait(2100)
    expect(at()).toBe('null')
  })

  it('waits at the agent for a session opened while its sandbox was made, whose stream says so only once it is live', () => {
    set({ status: 'provisioning', sandbox: { state: 'starting', step: 'Running setup' } }, 'none')
    render(<At id="run_page" />)
    expect(at()).toBe('2')
    set({ sandbox: { state: 'awake' } }, 'none')
    wait(10_000)
    expect(at()).toBe('3')
    set({}, 'live')
    expect(at()).toBe('4')
  })

  it('is over at once with no task to wait for, or for a session that ended, and does not come back', () => {
    set({ task: '' }, 'starting')
    const view = render(<At id="run_page" />)
    set({ task: '' }, 'live')
    expect(at()).toBe('null')
    act(() => ack(false, false))
    expect(at()).toBe('null')
    view.unmount()
    set({}, 'starting')
    render(<At id="run_page" />)
    set({ status: 'failed' }, 'none')
    expect(at()).toBe('null')
  })

  it('lets go of an agent that did not start', () => {
    set({}, 'starting')
    render(<At id="run_page" />)
    act(() => ack(false, false))
    set({ status: 'needs-attention' }, 'none')
    wait(2100)
    expect(at()).toBe('null')
  })

  it('never shows for a session opened after its start', () => {
    set({}, 'live')
    render(<At id="run_page" />)
    expect(at()).toBe('null')
  })
})

describe('on New session', () => {
  const page = (task = 'Round the totals', press = { began: Date.now(), known: useStore.getState().runs }) => <PageTrack press={press} task={task} workspaceID="ws_1" harness="claude" mode="acp" agent={agent} />
  const mine = () => run({ id: 'run_new', member_id: alice.id, workspace_id: 'ws_1', harness: 'claude', mode: 'acp', task: 'Round the totals', status: 'provisioning', sandbox: { state: 'starting', step: 'Running setup' } })

  it('shows only once a launch takes a moment', () => {
    render(page())
    expect(screen.queryByRole('list')).toBeNull()
    wait(250)
    expect(states()).toEqual(['active', 'next', 'next', 'next'])
  })

  it('follows the session it launched, not an older one or a teammate\'s with the same task', () => {
    useStore.getState().upsertRun({ ...mine(), id: 'run_old' })
    render(page())
    wait(250)
    act(() => useStore.getState().upsertRun({ ...mine(), id: 'run_bob', member_id: bob.id }))
    expect(states()[0]).toBe('active')
    act(() => useStore.getState().upsertRun(mine()))
    expect(states()).toEqual(['done', 'done', 'active', 'next'])
    act(() => useStore.getState().upsertRun({ ...mine(), status: 'running', status_seq: 9, sandbox: { state: 'awake' } }))
    expect(states()).toEqual(['done', 'done', 'done', 'active'])
  })

  it('goes on in the session with the same times', () => {
    render(page())
    wait(1500)
    act(() => useStore.getState().upsertRun(mine()))
    cleanup()
    render(<LaunchTrack id="run_new" at={3} agent={agent} />)
    expect(times()[0]).toBe('1.5s')
  })

  it('finds a session listed with only the start of a long task', () => {
    const task = 'Round the totals. '.repeat(40).trim()
    render(page(task))
    act(() => useStore.getState().upsertRun({ ...mine(), task: task.slice(0, 512), task_bytes: task.length }))
    wait(250)
    expect(states()).toEqual(['done', 'done', 'active', 'next'])
  })

  it('finds its session again when New session is left and opened while it starts, with no time for what went by', () => {
    const press = { began: Date.now(), known: useStore.getState().runs }
    render(page(undefined, press))
    wait(1500)
    const id = 'run_left'
    act(() => useStore.getState().upsertRun({ ...mine(), id, sandbox: { state: 'starting', step: 'Starting sandbox' } }))
    wait(2000)
    cleanup()
    wait(30_000)
    act(() => useStore.getState().upsertRun({ ...mine(), id }))
    render(page(undefined, press))
    wait(250)
    expect(states()).toEqual(['done', 'done', 'active', 'next'])
    expect(times()).toEqual(['1.5s', '', '', ''])
  })

  it('comes into view, as Launch can be pressed with its place scrolled away', () => {
    render(page())
    wait(250)
    expect(vi.mocked(Element.prototype.scrollIntoView).mock.contexts).toContain(document.querySelector('[data-slot=launch-track]'))
  })
})
