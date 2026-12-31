import { act, fireEvent, render, renderHook, screen, waitFor, within } from '@testing-library/react'
import { toast } from 'sonner'
import { Tabs } from '@/components/ui/tabs'
import { api } from '@/lib/api'
import { clockTime } from '@/lib/format'
import { headerStateName } from '@/lib/status'
import { HeaderNewConversation } from '@/routes/run/agent-callout'
import type { AgentTerminal } from '@/routes/run/agent-terminal'
import { composerDraft, saveComposerDraft } from '@/routes/run/composer-state'
import { StateLine, useHeaderActions, usePrimaryAction } from '@/routes/run/header'
import { PhoneRunHeader } from '@/routes/run/phone-header'
import { ResumeChoice } from '@/routes/run/resume-action'
import { WorkflowChip } from '@/routes/run/workflow-panel'
import { useStore } from '@/store'
import { diffSnapshot } from '@/store/diff'
import type { RunRecord } from '@/store/runs'
import { alice, run, runRecords, serverInfo } from '@/test/fixtures'

it('says Working in the header without the command the agent runs', () => {
  useStore.setState({ acpSessions: {}, startingRuns: {} })
  const working = { ...runRecords(run({ id: 'run_1', status: 'running', state: 'working', mode: 'acp', acp: true })).run_1!, toolActivity: { verb: 'Running', target: 'cd /srv/app && git checkout --theirs web', at: '2026-08-14T10:19:00Z' } }
  render(<StateLine run={working} agentName="Claude Code" narrow={false} compact={false} squeeze={false} controls />)
  expect(screen.getByRole('status').textContent).toBe('Working')
  expect(document.querySelector('[data-slot="state-reason"]')!.textContent).not.toContain('git checkout')
  expect(screen.getByRole('status').closest<HTMLElement>('[data-slot=state-badge]')!.title).not.toContain('git checkout')
})

describe('the header state of a launched Enhanced session', () => {
  const ack = { ok: true as const, seq: 0, replay: 0, epoch: 0, has_control: false }
  const record = runRecords(run({ id: 'run_1', status: 'running', state: undefined, mode: 'acp', acp: true })).run_1!

  beforeEach(() => {
    useStore.setState({ acpSessions: {}, startingRuns: {} })
    useStore.getState().acpStream('run_1', 'live')
  })

  it('reads Starting until its agent runs', () => {
    act(() => useStore.getState().acpAck('run_1', { ...ack, live: false, starting: true }))
    render(<StateLine run={record} agentName="Claude Code" narrow={false} compact={false} squeeze={false} controls />)
    expect(screen.getByRole('status').textContent).toBe('Starting')
    expect(screen.getByRole('status').closest<HTMLElement>('[data-slot=state-badge]')!.title).toMatch(/^Starting since .* A message you send now is delivered when the agent is ready\./)
    expect(screen.getByRole('status').closest('[data-slot=state-badge]')!.querySelector('[data-slot=status-mark]')!.getAttribute('data-mark')).toBe('start')

    act(() => useStore.getState().acpAck('run_1', { ...ack, live: true }))
    expect(screen.getByRole('status').textContent).toBe('Running')
  })

  it('drops a Starting its closed stream can no longer correct', () => {
    act(() => useStore.getState().acpAck('run_1', { ...ack, live: false, starting: true }))
    render(<StateLine run={record} agentName="Claude Code" narrow={false} compact={false} squeeze={false} controls />)
    act(() => useStore.getState().acpStream('run_1', 'connecting'))
    expect(screen.getByRole('status').textContent).toBe('Running')
  })

  it('reads Starting on the session tree chip that stands in for the state', () => {
    act(() => useStore.getState().acpAck('run_1', { ...ack, live: false, starting: true }))
    render(<WorkflowChip run={record} open={false} onToggle={vi.fn()} />)
    expect(screen.getByRole('button', { name: 'Session tree: Starting' })).toBeDefined()

    act(() => useStore.getState().acpAck('run_1', { ...ack, live: true }))
    expect(screen.getByRole('button', { name: 'Session tree: Running' })).toBeDefined()
  })

  it('reads Starting on a phone', () => {
    const nav = { go: vi.fn(), reveal: vi.fn(), focusComposer: vi.fn(), focusRequest: vi.fn() }
    act(() => useStore.getState().acpAck('run_1', { ...ack, live: false, starting: true }))
    render(
      <Tabs value="session">
        <PhoneRunHeader run={record} view="session" views={['session', 'terminal', 'changes']} nav={nav} agentName="Claude Code" keyboard={false} primary={null} detailsOpen={false} onDetails={vi.fn()} onWorkflow={vi.fn()} extra={[]} pullRequest={null} />
      </Tabs>,
    )
    expect(screen.getByRole('status').textContent).toBe('Starting')

    act(() => useStore.getState().acpAck('run_1', { ...ack, live: true }))
    expect(screen.getByRole('status').textContent).toBe('Running')
  })
})

describe('the header state of a session whose conversation the agent did not restore', () => {
  const record = runRecords(run({
    id: 'run_1', status: 'needs-attention', state: 'disconnected', mode: 'acp', acp: true,
    reason: 'enhanced session failed: open the agent conversation: restore conversation sess-1: Session not found',
    conversation_error: 'open the agent conversation: restore conversation sess-1: Session not found',
  })).run_1!

  it('names what is missing in place of Disconnected, once', () => {
    render(<StateLine run={record} agentName="Claude Code" narrow={false} compact={false} squeeze={false} controls />)
    expect(screen.getByRole('status').textContent).toBe('Conversation not restored')
    expect(document.querySelector('[data-slot="state-reason"]')!.textContent).toBe('/restore conversation sess-1: Session not found/Claude Code · Enhanced')
  })

  describe('for its owner, whom it asks', () => {
    beforeEach(() => useStore.setState({ info: { ...serverInfo, member: alice } }))
    afterEach(() => useStore.setState({ info: null }))

    it('names it on the session tree chip that stands in for the state', () => {
      render(<WorkflowChip run={record} open={false} onToggle={vi.fn()} />)
      expect(screen.getByRole('button', { name: 'Session tree: Conversation not restored' })).toBeDefined()
    })

    it('follows it with the agent\'s error alone', () => {
      render(<StateLine run={record} agentName="Claude Code" narrow={false} compact={false} squeeze={false} controls chip={<WorkflowChip run={record} open={false} onToggle={vi.fn()} />} />)
      expect(screen.getByRole('status').textContent).toBe('Conversation not restored')
      expect(document.querySelector('[data-slot="state-reason"]')!.textContent).toBe('/restore conversation sess-1: Session not found/Claude Code · Enhanced')
    })
  })

  it('names it on a phone', () => {
    const nav = { go: vi.fn(), reveal: vi.fn(), focusComposer: vi.fn(), focusRequest: vi.fn() }
    render(
      <Tabs value="session">
        <PhoneRunHeader run={record} view="session" views={['session', 'changes']} nav={nav} agentName="Claude Code" keyboard={false} primary={null} detailsOpen={false} onDetails={vi.fn()} onWorkflow={vi.fn()} extra={[]} pullRequest={null} />
      </Tabs>,
    )
    expect(screen.getByRole('status').textContent).toBe('Conversation not restored')
  })

  it('keeps Agent not running for a Standard session, once', () => {
    const exited = 'the agent exited with code 0'
    const shell = { ...record, mode: 'tui', acp: false, state: 'waiting', reason: `agent not running: ${exited}`, conversation_error: exited } as const
    render(<StateLine run={shell} agentName="Claude Code" narrow={false} compact={false} squeeze={false} controls />)
    expect(screen.getByRole('status').textContent).toBe('Agent not running')
    expect(document.querySelector('[data-slot="state-reason"]')!.textContent).not.toContain('Agent not running')
    expect(headerStateName(shell, { state: 'disconnected' })).toBe('Disconnected')
  })
})

describe('the header state of a reported success with open subsessions', () => {
  const record = runRecords(run({ id: 'run_1', status: 'needs-attention', state: 'finished', reason: 'agent reported success', review: 'ready', open_subsessions: 2 })).run_1!

  it('names the wait once, as the board and the sidebar do', () => {
    render(<StateLine run={record} agentName="Claude Code" narrow={false} compact={false} squeeze={false} controls />)
    expect(screen.getByRole('status').textContent).toBe('Waiting for 2 subsessions')
    expect(document.querySelector('[data-slot="state-reason"]')!.textContent).not.toContain('Waiting for')
    expect(document.body.textContent).not.toContain('Waiting for agents')
  })

  it('names it on the session tree chip that stands in for the state', () => {
    render(<WorkflowChip run={record} open={false} onToggle={vi.fn()} />)
    expect(screen.getByRole('button', { name: 'Session tree: Waiting for 2 subsessions' })).toBeDefined()
  })

  it('names it on a phone', () => {
    const nav = { go: vi.fn(), reveal: vi.fn(), focusComposer: vi.fn(), focusRequest: vi.fn() }
    render(
      <Tabs value="session">
        <PhoneRunHeader run={record} view="session" views={['session', 'changes']} nav={nav} agentName="Claude Code" keyboard={false} primary={null} detailsOpen={false} onDetails={vi.fn()} onWorkflow={vi.fn()} extra={[]} pullRequest={null} />
      </Tabs>,
    )
    expect(screen.getByRole('status').textContent).toBe('Waiting for 2 subsessions')
  })
})

describe('the header state of an open session with no sandbox', () => {
  const open = { id: 'run_1', status: 'needs-attention', state: 'waiting' } as const
  const released = '2026-08-14T09:30:00Z'

  it('says there is none, and since when', () => {
    expect(headerStateName(runRecords(run({ ...open, sandbox: { state: 'none' } })).run_1!, { state: 'ended' })).toBe('No sandbox')
    const gone = runRecords(run({ ...open, sandbox: { state: 'none', released_at: released } })).run_1!
    render(<StateLine run={gone} agentName="Claude Code" narrow={false} compact={false} squeeze={false} controls />)
    expect(screen.getByRole('status').textContent).toBe(`No sandbox since ${clockTime(released)}`)
    expect(headerStateName({ ...gone, status: 'merged' }, { state: 'merged' })).toBe('Merged')
  })

  it('names a failed start, followed by its error alone', () => {
    const failed = runRecords(run({ ...open, sandbox: { state: 'none', error: 'setup script exited with code 1' } })).run_1!
    render(<StateLine run={failed} agentName="Claude Code" narrow={false} compact={false} squeeze={false} controls />)
    expect(screen.getByRole('status').textContent).toBe('Sandbox did not start')
    expect(document.querySelector('[data-slot="state-reason"]')!.textContent).toBe('/setup script exited with code 1/Claude Code · Standard')
  })

  it('names a start that waits for room, followed by what is short alone', () => {
    const waits = runRecords(run({ ...open, sandbox: { state: 'none', error: 'too little disk', waits_for_room: true } })).run_1!
    render(<StateLine run={waits} agentName="Claude Code" narrow={false} compact={false} squeeze={false} controls />)
    expect(screen.getByRole('status').textContent).toBe('Waiting for room')
    expect(document.querySelector('[data-slot="state-reason"]')!.textContent).toBe('/too little disk/Claude Code · Standard')
  })

  it('names a session an older server parked at its disk limit as having no sandbox, followed by its reason as written', () => {
    useStore.setState({ info: { ...serverInfo, member: alice } })
    onTestFinished(() => void useStore.setState({ info: null }))
    const released = '2026-08-14T10:30:00Z'
    const parked = runRecords(run({ ...open, state: 'needs-you', reason: 'disk limit: 33.1 GB of 32.0 GB', sandbox: { state: 'none', released_at: released } })).run_1!
    render(<StateLine run={parked} agentName="Claude Code" narrow={false} compact={false} squeeze={false} controls />)
    expect(screen.getByRole('status').textContent).toBe(`No sandbox since ${clockTime(released)}`)
    expect(document.querySelector('[data-slot="state-reason"]')!.textContent).toBe('/disk limit: 33.1 GB of 32.0 GB/Claude Code · Standard')
  })
})

describe('the header state of a session marked complete', () => {
  it('says Completed once', () => {
    const done = runRecords(run({ id: 'run_1', status: 'completed', state: 'finished', review: 'accepted', mode: 'acp', acp: true })).run_1!
    render(<StateLine run={done} agentName="Claude Code" narrow={false} compact={false} squeeze={false} controls />)
    expect(screen.getByRole('status').textContent).toBe('Completed')
    expect(document.querySelector('[data-slot="state-reason"]')!.textContent).toBe('/Claude Code · Enhanced')
  })
})

describe('the phone Changes tab', () => {
  const record = runRecords(run({ id: 'run_1', status: 'running' })).run_1!
  const nav = { go: vi.fn(), reveal: vi.fn(), focusComposer: vi.fn(), focusRequest: vi.fn() }

  it('says not current in place of the last counts, until a snapshot succeeds', () => {
    useStore.setState({ diffs: {} })
    useStore.getState().noteDiffSnapshot('run_1', diffSnapshot('2026-08-14T10:05:00Z', { files: [{ path: 'a.ts', additions: 4, deletions: 1 }] }))
    useStore.getState().noteDiffSnapshot('run_1', diffSnapshot('2026-08-14T10:06:00Z', {
      files: [], not_current: { since: '2026-08-14T10:06:00Z', error: 'git diff: exit status 128' },
    }))
    render(
      <Tabs value="session">
        <PhoneRunHeader run={record} view="session" views={['session', 'changes']} nav={nav} agentName="Claude Code" keyboard={false} primary={null} detailsOpen={false} onDetails={vi.fn()} onWorkflow={vi.fn()} extra={[]} pullRequest={null} />
      </Tabs>,
    )
    const tab = screen.getByRole('tab', { name: /Changes/ })
    expect(tab.textContent).toContain('not current')
    expect(tab.textContent).not.toContain('+4')

    act(() => useStore.getState().noteDiffSnapshot('run_1', diffSnapshot('2026-08-14T10:07:00Z', { files: [{ path: 'a.ts', additions: 4, deletions: 1 }] })))
    expect(tab.textContent).not.toContain('not current')
    expect(tab.textContent).toContain('+4')
  })
})

describe('the phone view tabs', () => {
  const every = ['session', 'trace', 'terminal', 'changes', 'files', 'browser'] as const
  const nav = { go: vi.fn(), reveal: vi.fn(), focusComposer: vi.fn(), focusRequest: vi.fn() }
  const header = (record: RunRecord, view: (typeof every)[number], views: (typeof every)[number][]) => {
    useStore.setState({ diffs: {} })
    render(
      <Tabs value={view}>
        <PhoneRunHeader run={record} view={view} views={views} nav={nav} agentName="Claude Code" keyboard={false} primary={null} detailsOpen={false} onDetails={vi.fn()} onWorkflow={vi.fn()} extra={[]} pullRequest={null} />
      </Tabs>,
    )
  }
  const tabs = () => screen.getAllByRole('tab').map((tab) => tab.textContent)
  const enhanced = runRecords(run({ id: 'run_1', status: 'running', mode: 'acp', acp: true })).run_1!

  it('offers every view the session has, Chat first and Changes beside it', () => {
    header(enhanced, 'session', [...every])
    expect(tabs()).toEqual(['Chat', 'Changes', 'Terminal', 'Trace', 'Files', 'Browser'])
  })

  it('leads a Standard session with Terminal and keeps a view the link named', () => {
    header(runRecords(run({ id: 'run_1', status: 'running' })).run_1!, 'files', ['terminal', 'session', 'changes'])
    expect(tabs()).toEqual(['Terminal', 'Chat', 'Changes', 'Files'])
  })

  it('offers the views past the first two tabs in the menu too', async () => {
    header(enhanced, 'session', [...every])
    fireEvent.pointerDown(screen.getByRole('button', { name: 'More' }), { button: 0, ctrlKey: false })
    const menu = await screen.findByRole('menu')
    const items = within(menu).getAllByRole('menuitem').map((item) => item.textContent)
    expect(items).toEqual(expect.arrayContaining(['Terminal', 'Trace', 'Files', 'Browser']))
    expect(items).not.toContain('Changes')
    fireEvent.click(within(menu).getByRole('menuitem', { name: 'Browser' }))
    expect(nav.go).toHaveBeenCalledWith('browser')
  })

  const resized = (slot: string) => {
    const observers = new Map<Element, ResizeObserverCallback[]>()
    vi.stubGlobal('ResizeObserver', class {
      constructor(private readonly callback: ResizeObserverCallback) {}
      observe(target: Element) { observers.set(target, [...(observers.get(target) ?? []), this.callback]) }
      disconnect() {}
    })
    onTestFinished(() => void vi.unstubAllGlobals())
    header(enhanced, 'browser', [...every])
    const chosen = screen.getByRole('tab', { name: 'Browser' })
    chosen.scrollIntoView = vi.fn()
    const target = document.querySelector(slot)!
    act(() => observers.get(target)?.forEach((callback) => callback([], {} as ResizeObserver)))
    return chosen.scrollIntoView
  }

  it('brings the chosen tab back in sight when a rotate narrows the strip', () => {
    expect(resized('[data-slot=fade-strip]')).toHaveBeenCalledWith({ block: 'nearest', inline: 'nearest' })
  })

  it('brings the chosen tab back in sight when the Changes counts widen the list', () => {
    expect(resized('[role=tablist]')).toHaveBeenCalledWith({ block: 'nearest', inline: 'nearest' })
  })
})

describe('the header of a Standard session whose agent is not running', () => {
  const exited = 'the agent exited with code 0'
  const nav = { go: vi.fn(), reveal: vi.fn(), focusComposer: vi.fn(), focusRequest: vi.fn() }
  const agent = { hasAgentTerminal: true } as AgentTerminal
  let identity = 0

  beforeEach(() => {
    useStore.setState({ info: { member: { id: alice.id, role: 'collaborator' } }, pausedRuns: {} } as never)
    nav.go.mockClear()
  })
  afterEach(() => {
    vi.restoreAllMocks()
    act(() => useStore.setState({ identityKey: `header-${++identity}` }))
  })

  const seed = (fields: Parameters<typeof run>[0] = {}) => act(() => useStore.getState().upsertRun(run({
    id: 'run_1', mode: 'tui', status: 'needs-attention', state: 'waiting', reason: `agent not running: ${exited}`,
    conversation_error: exited, conversation_resumable: true, ...fields,
  })))
  const primary = (shown: Parameters<typeof usePrimaryAction>[1] = ['terminal']) =>
    renderHook(() => usePrimaryAction(useStore((s) => s.runs.run_1)!, shown, agent, nav))

  it('leaves the terminal to a manual CLI until the shell returns', () => {
    seed()
    render(<StateLine run={useStore.getState().runs.run_1!} agentName="Claude Code" narrow={false} compact={false} squeeze={false} controls />)
    const header = primary()
    act(() => useStore.getState().setTerminal('run_1', { connection: 'live', foregroundProgram: true }))
    expect(screen.getByRole('status').textContent).toBe('Terminal in use')
    expect(header.result.current).toBeNull()
    act(() => useStore.getState().setTerminal('run_1', { foregroundProgram: false }))
    expect(screen.getByRole('status').textContent).toBe('Agent not running')
    expect(header.result.current?.label).toBe('Resume')
  })

  it('reads Agent not running and offers Resume, which shows the terminal from another view and is held while it runs', async () => {
    const resume = vi.spyOn(api, 'runResume').mockReturnValue(new Promise(() => {}))
    seed()
    render(<StateLine run={useStore.getState().runs.run_1!} agentName="Claude Code" narrow={false} compact={false} squeeze={false} controls />)
    expect(screen.getByRole('status').textContent).toBe('Agent not running')
    const header = primary(['changes'])
    expect(header.result.current).toMatchObject({ label: 'Resume', disabled: false })
    act(() => header.result.current!.act())
    expect(nav.go).toHaveBeenCalledWith('terminal', { remember: false })
    expect(resume).toHaveBeenCalledWith('run_1')
    await waitFor(() => expect(header.result.current).toMatchObject({ label: 'Resume', disabled: true }))
  })

  it('offers New conversation where Cloudfield cannot bring the conversation back, after the person confirms it', async () => {
    const start = vi.spyOn(api, 'runConversation').mockResolvedValue({})
    seed({ conversation_resumable: undefined })
    const header = primary()
    expect(header.result.current?.label).toBe('New conversation')
    render(<HeaderNewConversation run={useStore.getState().runs.run_1!} />)
    act(() => header.result.current!.act())
    expect(nav.go).not.toHaveBeenCalled()
    const dialog = await screen.findByRole('alertdialog', { name: 'Start a new conversation?' })
    expect(dialog.textContent).toContain("This ends the shell in the agent's terminal")
    expect(dialog.textContent).not.toContain('timeline')
    expect(start).not.toHaveBeenCalled()
    fireEvent.click(within(dialog).getByRole('button', { name: 'Start a new conversation' }))
    await waitFor(() => expect(start).toHaveBeenCalledWith('run_1', 'new'))
  })

  it("offers Resume on a paused session, whose server refuses a new conversation, and nothing to a member who cannot steer", () => {
    seed({ conversation_resumable: undefined, paused: true })
    expect(primary().result.current?.label).toBe('Resume')
    useStore.setState({ info: { member: { id: 'mem_viewer', role: 'viewer' } } } as never)
    expect(primary().result.current).toBeNull()
  })

  it('puts the action on the phone header, held while it runs', () => {
    seed()
    render(
      <Tabs value="terminal">
        <PhoneRunHeader run={useStore.getState().runs.run_1!} view="terminal" views={['terminal', 'session', 'changes']} nav={nav} agentName="Claude Code" keyboard={false} primary={{ label: 'Resume', act: vi.fn(), disabled: true }} detailsOpen={false} onDetails={vi.fn()} onWorkflow={vi.fn()} extra={[]} pullRequest={null} />
      </Tabs>,
    )
    expect(screen.getByRole('status').textContent).toBe('Agent not running')
    expect(screen.getByRole('button', { name: 'Resume' }).hasAttribute('disabled')).toBe(true)
  })
})

describe('Resume in the header of an ended session or one with no sandbox', () => {
  const nav = { go: vi.fn(), reveal: vi.fn(), focusComposer: vi.fn(), focusRequest: vi.fn() }
  const agent = { hasAgentTerminal: true } as AgentTerminal
  let identity = 0

  beforeEach(() => {
    useStore.setState({ info: { ...serverInfo, member: alice, features: ['sandbox'] }, pausedRuns: {} })
  })
  afterEach(() => {
    vi.restoreAllMocks()
    act(() => useStore.setState({ identityKey: `resume-${++identity}` }))
  })

  const seed = (...records: Parameters<typeof run>[0][]) => act(() => {
    for (const record of records) useStore.getState().upsertRun(run({ id: 'run_1', ...record }))
  })
  const actions = () => renderHook(() => useHeaderActions(useStore((s) => s.runs.run_1)!, ['session'], agent, nav))

  it('is the filled action of an ended session, kept sandbox or not, and reopens it', async () => {
    const resume = vi.spyOn(api, 'runResume').mockResolvedValue({})
    for (const state of ['none', 'asleep'] as const) {
      seed({ status: 'merged', state: 'finished', sandbox: { state } })
      const header = actions()
      expect(header.result.current.primary).toMatchObject({ label: 'Resume', disabled: false })
      expect(header.result.current.beside).toBeNull()
      header.unmount()
    }
    const header = actions()
    act(() => header.result.current.primary!.act())
    await waitFor(() => expect(resume).toHaveBeenCalledWith('run_1'))
  })

  it('stays plain beside a filled Review', () => {
    seed({ status: 'completed', state: 'finished', review: 'ready', sandbox: { state: 'none' } })
    const header = actions()
    expect(header.result.current.primary?.label).toBe('Review')
    expect(header.result.current.beside?.label).toBe('Resume')
  })

  it('starts a new sandbox for an open session whose sandbox is gone, and offers nothing while one starts or to a member who cannot steer', async () => {
    const resume = vi.spyOn(api, 'runResume').mockResolvedValue({})
    seed({ status: 'needs-attention', state: 'waiting', sandbox: { state: 'none' } })
    const header = actions()
    expect(header.result.current.primary?.label).toBe('Resume')
    seed({ status: 'needs-attention', state: 'waiting', sandbox: { state: 'none', error: 'setup script exited with code 1' } })
    expect(header.result.current.primary?.label).toBe('Retry')
    act(() => header.result.current.primary!.act())
    await waitFor(() => expect(resume).toHaveBeenCalledWith('run_1'))

    seed({ status: 'needs-attention', state: 'waiting', sandbox: { state: 'starting', step: 'Running setup' } })
    expect(header.result.current.primary).toBeNull()
    seed({ status: 'merged', state: 'finished', sandbox: { state: 'none' } })
    useStore.setState({ info: { ...serverInfo, member: { ...alice, id: 'mem_viewer', role: 'viewer' } } })
    expect(actions().result.current.primary).toBeNull()
  })

  it("goes plain while Chat's box holds a message, whose Resume and send is then the filled one", () => {
    seed({ status: 'needs-attention', state: 'waiting', sandbox: { state: 'none' } })
    act(() => saveComposerDraft('run_1', { body: 'carry on' }))
    const header = actions()
    expect(header.result.current.primary).toBeNull()
    expect(header.result.current.beside?.label).toBe('Resume')
    const elsewhere = renderHook(() => useHeaderActions(useStore((s) => s.runs.run_1)!, ['terminal'], agent, nav))
    expect(elsewhere.result.current.primary?.label).toBe('Resume')
    act(() => saveComposerDraft('run_1', { body: '' }))
    expect(header.result.current.primary?.label).toBe('Resume')
  })

  it('is a plain Retry while the sandbox waits for room, since it starts by itself', () => {
    seed({ status: 'needs-attention', state: 'waiting', sandbox: { state: 'none', error: 'too little disk', waits_for_room: true } })
    const header = actions()
    expect(header.result.current.primary).toBeNull()
    expect(header.result.current.beside?.label).toBe('Retry')
  })

  it('goes plain while the box of an ended session, or the box docked under Changes, holds a message', () => {
    seed({ status: 'merged', state: 'finished', sandbox: { state: 'none' } })
    act(() => saveComposerDraft('run_1', { body: 'carry on' }))
    const ended = actions()
    expect(ended.result.current.primary).toBeNull()
    expect(ended.result.current.beside?.label).toBe('Resume')
    seed({ status: 'needs-attention', state: 'waiting', mode: 'acp', acp: true, sandbox: { state: 'none' } })
    const docked = renderHook(() => useHeaderActions(useStore((s) => s.runs.run_1)!, ['changes'], { ...agent, steerable: true }, nav))
    expect(docked.result.current.primary).toBeNull()
    expect(docked.result.current.beside?.label).toBe('Resume')
  })

  it('keeps a refusal above the message box in place of a toast, until the next press', async () => {
    const failed = vi.spyOn(toast, 'error')
    const resume = vi.spyOn(api, 'runResume').mockRejectedValueOnce(new Error('run.resume: live session limit reached')).mockReturnValue(new Promise(() => {}))
    seed({ status: 'merged', state: 'finished', sandbox: { state: 'none' } })
    const header = actions()
    act(() => header.result.current.primary!.act())
    await waitFor(() => expect(composerDraft('run_1').error).toBe('Resume failed: live session limit reached'))
    expect(failed).not.toHaveBeenCalled()
    await waitFor(() => expect(header.result.current.primary?.disabled).toBe(false))
    act(() => header.result.current.primary!.act())
    expect(composerDraft('run_1').error).toBeUndefined()
    expect(resume).toHaveBeenCalledTimes(2)
  })

  it('toasts a refusal where no message box or Terminal row is on screen to hold it', async () => {
    const failed = vi.spyOn(toast, 'error')
    vi.spyOn(api, 'runResume').mockRejectedValue(new Error('run.resume: live session limit reached'))
    seed({ status: 'merged', state: 'finished', sandbox: { state: 'none' } })
    const header = renderHook(() => useHeaderActions(useStore((s) => s.runs.run_1)!, ['changes'], agent, nav))
    act(() => header.result.current.primary!.act())
    await waitFor(() => expect(failed).toHaveBeenCalledWith('Resume failed: live session limit reached'))
    expect(composerDraft('run_1').error).toBeUndefined()
  })

  it('names a refused Retry after a failed start', async () => {
    vi.spyOn(api, 'runResume').mockRejectedValue(new Error('live session limit reached'))
    seed({ status: 'needs-attention', state: 'waiting', sandbox: { state: 'none', error: 'setup script exited with code 1' } })
    const header = actions()
    act(() => header.result.current.primary!.act())
    await waitFor(() => expect(composerDraft('run_1').error).toBe('Retry failed: live session limit reached'))
  })

  it("lets Resume of a Standard session with no sandbox build one, in place of the agent's New conversation", () => {
    seed({ status: 'needs-attention', state: 'waiting', conversation_error: 'the agent exited with code 0', sandbox: { state: 'none' } })
    expect(actions().result.current.primary?.label).toBe('Resume')
  })

  it('asks a subsession whose parent ended whether to resume the parent too or it on its own', async () => {
    const resume = vi.spyOn(api, 'runResume').mockResolvedValue({})
    act(() => useStore.getState().upsertRun(run({ id: 'run_parent', task: 'ship the release', status: 'completed', state: 'finished', sandbox: { state: 'none' } })))
    seed({ status: 'abandoned', state: 'finished', parent_run_id: 'run_parent', sandbox: { state: 'none' } })
    function Header() {
      const { primary } = useHeaderActions(useStore((s) => s.runs.run_1)!, ['session'], agent, nav)
      return <>{primary && <button onClick={primary.act}>{primary.label}</button>}<ResumeChoice /></>
    }
    render(<Header />)
    fireEvent.click(screen.getByRole('button', { name: 'Resume' }))
    let dialog = await screen.findByRole('alertdialog', { name: 'Resume this subsession?' })
    expect(within(dialog).getByText('Resume with its parent: resumes ship the release first; this session keeps reporting to it.\nResume on its own: this session stops reporting to any parent. This cannot be undone.', { normalizer: (text) => text })).toBeDefined()
    expect(resume).not.toHaveBeenCalled()
    fireEvent.click(within(dialog).getByRole('button', { name: 'Resume with its parent' }))
    await waitFor(() => expect(resume.mock.calls).toEqual([['run_parent'], ['run_1']]))

    resume.mockClear()
    fireEvent.click(screen.getByRole('button', { name: 'Resume' }))
    dialog = await screen.findByRole('alertdialog', { name: 'Resume this subsession?' })
    fireEvent.click(within(dialog).getByRole('button', { name: 'Resume on its own' }))
    await waitFor(() => expect(resume).toHaveBeenCalledWith('run_1', { detach: true }))
    expect(resume).toHaveBeenCalledTimes(1)
  })
})

describe('the phone header of a session that awaits review and has ended', () => {
  it('draws Resume plain before the filled Review', () => {
    const nav = { go: vi.fn(), reveal: vi.fn(), focusComposer: vi.fn(), focusRequest: vi.fn() }
    render(
      <Tabs value="session">
        <PhoneRunHeader run={runRecords(run({ id: 'run_1', status: 'completed', state: 'finished' })).run_1!} view="session" views={['session', 'changes']} nav={nav} agentName="Claude Code" keyboard={false} primary={{ label: 'Review', act: vi.fn() }} beside={{ label: 'Resume', act: vi.fn() }} detailsOpen={false} onDetails={vi.fn()} onWorkflow={vi.fn()} extra={[]} pullRequest={null} />
      </Tabs>,
    )
    const [resume, review] = [screen.getByRole('button', { name: 'Resume' }), screen.getByRole('button', { name: 'Review' })]
    expect(resume.compareDocumentPosition(review) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy()
    expect(resume.className).not.toContain('bg-action')
    expect(review.className).toContain('bg-action')
  })
})
