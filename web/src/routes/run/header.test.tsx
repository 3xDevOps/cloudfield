import { act, render, screen } from '@testing-library/react'
import { Tabs } from '@/components/ui/tabs'
import { StateLine } from '@/routes/run/header'
import { PhoneRunHeader } from '@/routes/run/phone-header'
import { WorkflowChip } from '@/routes/run/workflow-panel'
import { useStore } from '@/store'
import { diffSnapshot } from '@/store/diff'
import { alice, run, runRecords, serverInfo } from '@/test/fixtures'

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
    expect(screen.getByRole('status').parentElement!.title).toMatch(/^Starting since .* A message you send now is delivered when the agent is ready\./)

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
    expect(document.querySelector('[data-slot="state-reason"]')!.textContent).toBe('·restore conversation sess-1: Session not found·Claude Code · Enhanced')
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
      expect(document.querySelector('[data-slot="state-reason"]')!.textContent).toBe('·restore conversation sess-1: Session not found·Claude Code · Enhanced')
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
