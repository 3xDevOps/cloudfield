import { act, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { AppShell } from '@/components/shell/app-shell'
import { api } from '@/lib/api'
import type { AttentionItem, RoomPostResult } from '@/lib/types'
import { useAttention } from '@/routes/needs-you/attention'
import { useStore } from '@/store'
import { hydrate } from '@/store/sync'
import { fakeApi, roomMessage, run, serverInfo, workspace } from '@/test/fixtures'
import { atViewport } from '@/test/viewport'

Element.prototype.scrollIntoView = vi.fn()

const base = { workspace_id: workspace.id, harness: 'claude', since: '2026-08-14T10:02:00Z' }

async function showNeedsYou(items: AttentionItem[]) {
  atViewport(390, { pointer: 'coarse' })
  useStore.getState().setOnboarded(true)
  await hydrate(useStore, fakeApi({ workspaceListFull: vi.fn(async () => [workspace]) }))
  useStore.setState({
    runs: {},
    route: { name: 'needs-you', params: {} },
    capabilities: { gateway: 'local', methods: ['*'], ws: ['events'], local: [] },
  })
  const list = vi.spyOn(api, 'attentionList').mockResolvedValue({ items })
  onTestFinished(() => {
    list.mockRestore()
    useAttention.setState({ items: null })
  })
  render(<AppShell />)
  return within(await screen.findByRole('list', { name: 'Needs you' }))
}

describe('Needs you cards', () => {
  it('opens a session title on its last chosen tab', async () => {
    const cards = await showNeedsYou([{
      ...base, kind: 'disconnected', run_id: 'run_q', title: 'lost connection', reason: 'Agent disconnected',
    }])
    useStore.getState().upsertRun(run({ id: 'run_q', task: 'lost connection', state: 'disconnected' }))
    useStore.setState({ runViewMemory: { run_q: 'changes' } })
    fireEvent.click(cards.getByRole('button', { name: 'lost connection' }))
    expect(useStore.getState().shownRunView).toEqual({ runId: 'run_q', view: 'changes' })
  })

  it('opens a disconnected session on Terminal before its run loads', async () => {
    const cards = await showNeedsYou([{
      ...base, kind: 'disconnected', run_id: 'run_q', title: 'lost connection', reason: 'Agent disconnected',
    }])
    useStore.setState({ runViewMemory: { run_q: 'changes' } })
    fireEvent.click(cards.getByRole('button', { name: 'Open' }))
    expect(useStore.getState().route).toEqual({ name: 'run', params: { runId: 'run_q', view: 'terminal' } })
  })

  it('opens a Standard request on Terminal and keeps the chosen tab', async () => {
    const cards = await showNeedsYou([{
      ...base, kind: 'question', run_id: 'run_q', title: 'pick a port', reason: 'Question: answer in the terminal',
      request: { id: 'req_q', kind: 'question', title: 'Which port?' },
    }])
    useStore.getState().upsertRun(run({ id: 'run_q', task: 'pick a port' }))
    useStore.setState({ runViewMemory: { run_q: 'changes' } })
    fireEvent.click(await cards.findByRole('button', { name: 'Open terminal' }))
    expect(useStore.getState().shownRunView).toEqual({ runId: 'run_q', view: 'terminal' })
    expect(useStore.getState().runViewMemory.run_q).toBe('changes')
  })

  it('offers what a stalled item\'s rule answers, and says to reply only beside Reply', async () => {
    const cards = await showNeedsYou([{
      ...base, kind: 'needs-input', run_id: 'run_q', title: 'wait for CI', stalled: 'message-behind-turn',
      reason: 'Stalled: a message has waited since 2026-11-29 03:12 UTC behind a turn that shows no progress: interrupt the turn, or wait for it · reply to continue',
    }, {
      ...base, kind: 'needs-input', run_id: 'run_r', title: 'read the report', stalled: 'owed-wake',
      reason: 'Stalled: a Cloudfield notice arrived at 2026-11-29 03:12 UTC and started no turn · reply to continue',
    }, {
      ...base, kind: 'needs-input', run_id: 'run_s', title: 'merge the fix', stalled: 'ready-not-queued',
      reason: 'Stalled: a pull request this session waits on can merge and is not queued: merge or queue it',
    }])
    // The store still holds an older status for the first; the others are not loaded.
    useStore.getState().upsertRun(run({ id: 'run_q', task: 'wait for CI', mode: 'acp', acp: true, status: 'needs-attention', state: 'needs-you', stalled: 'owed-wake', reason: 'wait broken: a Cloudfield notice arrived at 2026-11-29 03:12 UTC and started no turn' }))
    const behind = within(cards.getByLabelText('wait for CI'))
    await waitFor(() => expect(behind.getByRole('button', { name: 'Open' })).toBeDefined())
    expect(behind.queryByRole('button', { name: 'Reply…' })).toBeNull()
    expect(behind.getByText('Stalled: a message has waited since 2026-11-29 03:12 UTC behind a turn that shows no progress: interrupt the turn, or wait for it')).toBeDefined()
    expect(within(cards.getByLabelText('read the report')).getByRole('button', { name: 'Reply…' })).toBeDefined()
    // The item does not say whether its session takes input.
    expect(within(cards.getByLabelText('merge the fix')).getByRole('button', { name: 'Open' })).toBeDefined()
  })

  it('offers no reply on an older stalled item once its session is held where a message does not help, and says none', async () => {
    const cards = await showNeedsYou([{
      ...base, kind: 'needs-input', run_id: 'run_q', title: 'read the report', stalled: 'owed-wake',
      reason: 'Stalled: a Cloudfield notice arrived at 2026-11-29 03:12 UTC and started no turn · reply to continue',
    }])
    useStore.getState().upsertRun(run({ id: 'run_q', task: 'read the report', mode: 'acp', acp: true, status: 'needs-attention', state: 'needs-you', stalled: 'message-behind-turn', reason: 'wait broken: a message has waited since 2026-11-29 03:12 UTC behind a turn that shows no progress: interrupt the turn, or wait for it' }))
    const card = within(cards.getByLabelText('read the report'))
    await waitFor(() => expect(card.getByRole('button', { name: 'Open' })).toBeDefined())
    expect(card.queryByRole('button', { name: 'Reply…' })).toBeNull()
    expect(card.getByText('Stalled: a Cloudfield notice arrived at 2026-11-29 03:12 UTC and started no turn')).toBeDefined()
  })

  it('lets an item that names no stall choose its own action over a stall its session last had', async () => {
    const cards = await showNeedsYou([{ ...base, kind: 'needs-input', run_id: 'run_q', title: 'wait for CI', reason: 'Turn interrupted · reply to continue' }])
    useStore.getState().upsertRun(run({ id: 'run_q', task: 'wait for CI', mode: 'acp', acp: true, status: 'needs-attention', state: 'needs-you', stalled: 'message-behind-turn', reason: 'wait broken: a message has waited since 2026-11-29 03:12 UTC behind a turn that shows no progress: interrupt the turn, or wait for it' }))
    await waitFor(() => expect(within(cards.getByLabelText('wait for CI')).getByRole('button', { name: 'Reply…' })).toBeDefined())
  })

  it('keeps a typed reply in sight, unsent, when its row turns to a stall a message does not answer', async () => {
    const cards = await showNeedsYou([{
      ...base, kind: 'needs-input', run_id: 'run_q', title: 'read the report', stalled: 'owed-wake',
      reason: 'Stalled: a Cloudfield notice arrived at 2026-11-29 03:12 UTC and started no turn · reply to continue',
    }])
    useStore.getState().upsertRun(run({ id: 'run_q', task: 'read the report', mode: 'acp', acp: true, status: 'needs-attention', state: 'needs-you', stalled: 'owed-wake', status_seq: 2, reason: 'wait broken: a Cloudfield notice arrived at 2026-11-29 03:12 UTC and started no turn' }))
    const card = within(cards.getByLabelText('read the report'))
    fireEvent.click(await card.findByRole('button', { name: 'Reply…' }))
    fireEvent.change(card.getByRole('textbox'), { target: { value: 'carry on' } })
    act(() => useStore.getState().applyRunStatus('run_q', { to: 'needs-attention', state: 'needs-you', cause: 'stall', stalled: 'message-behind-turn', reason: 'wait broken: a message has waited since 2026-11-29 03:12 UTC behind a turn that shows no progress: interrupt the turn, or wait for it', status_seq: 3 }, '2026-11-29T03:45:00Z'))
    expect(card.getByRole('textbox')).toHaveProperty('value', 'carry on')
    expect(card.getByRole('button', { name: 'Send' })).toHaveProperty('disabled', true)
    expect(card.getByText('A message no longer answers what this session needs. Open it instead.')).toBeDefined()
  })

  it('reviews a permission in Chat and keeps the chosen tab', async () => {
    const cards = await showNeedsYou([{
      ...base, kind: 'permission', run_id: 'run_q', title: 'edit a file', reason: 'Permission requested',
      request: {
        id: 'req_q', kind: 'permission', title: 'Edit main.go',
        options: [{ id: 'allow', label: 'Allow', kind: 'allow_once' }, { id: 'deny', label: 'Deny', kind: 'reject_once' }],
      },
    }])
    useStore.getState().upsertRun(run({ id: 'run_q', task: 'edit a file', mode: 'acp', acp: true }))
    useStore.setState({ runViewMemory: { run_q: 'changes' } })
    fireEvent.click(cards.getByRole('button', { name: 'Review' }))
    expect(useStore.getState().shownRunView).toEqual({ runId: 'run_q', view: 'session' })
    expect(useStore.getState().runViewMemory.run_q).toBe('changes')
  })

  it('replies to a room question with run.room.post, correlated to the question', async () => {
    const posted: RoomPostResult = { message: roomMessage({ kind: 'reply', body: 'Use port 8080', state: 'sent' }) }
    const post = vi.spyOn(api, 'runRoomPost').mockResolvedValue(posted)
    onTestFinished(() => post.mockRestore())
    const cards = await showNeedsYou([{
      ...base, kind: 'room-question', run_id: 'run_q', title: 'pick a port', reason: 'Bob asked you: Which port?',
      message: { id: 'msg_q', body: 'Which port?', from: 'mem_bob' },
    }])

    fireEvent.click(cards.getByRole('button', { name: 'Reply…' }))
    const field = cards.getByRole('textbox', { name: 'Reply to pick a port' })
    fireEvent.change(field, { target: { value: 'Use port 8080' } })
    fireEvent.keyDown(field, { key: 'Enter', ctrlKey: true })

    await waitFor(() => expect(post).toHaveBeenCalledOnce())
    expect(post.mock.calls[0]![0]).toMatchObject({ run_id: 'run_q', kind: 'reply', body: 'Use port 8080', correlation_id: 'msg_q' })
    // The question's text is the reason already, so it is not repeated below it.
    expect(cards.getAllByText(/Which port\?/)).toHaveLength(1)
  })

  it('answers an Enhanced question form, sending values only with Accept', async () => {
    const respond = vi.spyOn(api, 'runInputRespond').mockResolvedValue({ status: 'answered' })
    onTestFinished(() => respond.mockRestore())
    const cards = await showNeedsYou([{
      ...base, kind: 'question', run_id: 'run_f', title: 'set up the database', reason: 'Question from the agent',
      request: {
        id: 'req_f', kind: 'question', title: 'Which database?',
        options: [{ id: 'accept', label: 'Accept' }, { id: 'decline', label: 'Decline' }],
        schema: { type: 'object', properties: { db: { type: 'string' } }, required: ['db'] },
      },
    }])

    const accept = cards.getByRole('button', { name: 'Accept' })
    expect(accept).toHaveProperty('disabled', true)
    fireEvent.change(cards.getByRole('textbox', { name: /db/ }), { target: { value: 'postgres' } })
    fireEvent.click(accept)

    await waitFor(() => expect(respond).toHaveBeenCalledWith('run_f', 'req_f', 'accept', { db: 'postgres' }))
    // A second tap could only be refused, so the answered card offers none.
    expect(await cards.findByText('Answered')).toBeDefined()
    expect(cards.queryByRole('button', { name: 'Decline' })).toBeNull()
  })
})

describe('a retiring edge address', () => {
  const edge = {
    edge_url: 'https://edge-old.example.test', server_id: 'wqc4lsjvzdzrwq3k5dabdtajwj', access_policy: 'approved-devices' as const,
    owner: null, connected: true, claimed: true,
  }
  const replacement = 'https://edge-new.example.test'

  type Notice = { state: 'retiring' | 'retired'; replacement: string; date?: string; restart_pending?: boolean; moved_to?: string }
  /** `later`, when given, is what the read on entering Needs you answers; a rejected promise is a failed read. */
  async function show(role: 'super_admin' | 'collaborator', notice?: Notice, later?: () => Promise<typeof edge & { notice?: Notice }>) {
    atViewport(390, { pointer: 'coarse' })
    useStore.getState().setOnboarded(true)
    await hydrate(useStore, fakeApi({
      workspaceListFull: vi.fn(async () => [workspace]),
      serverInfo: vi.fn(async () => ({ ...serverInfo, member: { ...serverInfo.member, role } })),
      serverEdge: vi.fn(async () => ({ ...edge, notice })),
    }))
    expect(useStore.getState().edge?.notice).toEqual(notice)
    const read = vi.spyOn(api, 'serverEdge').mockImplementation(later ?? (async () => ({ ...edge, notice })))
    onTestFinished(() => read.mockRestore())
    useStore.setState({ runs: {}, route: { name: 'needs-you', params: {} }, capabilities: { gateway: 'local', methods: ['*'], ws: ['events'], local: [] } })
    const list = vi.spyOn(api, 'attentionList').mockResolvedValue({ items: [] })
    onTestFinished(() => {
      list.mockRestore()
      useAttention.setState({ items: null })
    })
    render(<AppShell />)
  }

  it('asks a super admin to move the server, with the command', async () => {
    await show('super_admin', { state: 'retiring', replacement, date: '2027-03-01' })
    const card = (await screen.findByText('https://edge-old.example.test is retiring on 2027-03-01')).closest('[data-edge-notice]') as HTMLElement
    expect(within(card).getByText(`sudo cloudfield-server edge move ${replacement}`)).toBeTruthy()
    expect(within(card).getByText(`Move this server to ${replacement}, another address of the same edge. Run on the server's host, adding the service's --config <file> if it has one.`)).toBeTruthy()
    expect(screen.queryByText('Nothing needs you')).toBeNull()
    fireEvent.click(within(card).getByRole('button', { name: 'Remote access' }))
    expect(useStore.getState().route).toEqual({ name: 'settings', params: { section: 'edge' } })
  })

  it('reads server.edge again on entering, so a notice that arrived since shows', async () => {
    await show('super_admin', undefined, async () => ({ ...edge, notice: { state: 'retiring', replacement } }))
    await screen.findByText('https://edge-old.example.test is retiring')
    expect(api.serverEdge).toHaveBeenCalled()
  })

  it('keeps the last notice and offers Retry when the read on entering fails', async () => {
    await show('super_admin', { state: 'retiring', replacement }, async () => {
      throw new Error('server.edge: connection reset')
    })
    const alert = await screen.findByRole('alert')
    expect(within(alert).getByText("Showing the last answer: reading the server's edge again failed")).toBeTruthy()
    expect(within(alert).getByText('server.edge: connection reset')).toBeTruthy()
    expect(screen.getByText('https://edge-old.example.test is retiring')).toBeTruthy()
    expect(screen.queryByText('Nothing needs you')).toBeNull()
    vi.mocked(api.serverEdge).mockResolvedValue({ ...edge })
    fireEvent.click(within(alert).getByRole('button', { name: 'Retry' }))
    await screen.findByText('Nothing needs you')
    expect(document.querySelector('[data-edge-notice]')).toBeNull()
  })

  it('leaves a failed edge read to the banner while saved state shows', async () => {
    await show('super_admin', { state: 'retiring', replacement }, async () => {
      throw new Error('server.edge: connection reset')
    })
    await screen.findByRole('alert')
    act(() => useStore.setState({ staleSince: 1 }))
    expect(screen.queryByText("Showing the last answer: reading the server's edge again failed")).toBeNull()
    expect(screen.getAllByRole('button', { name: 'Retry' })).toHaveLength(1)
    expect(screen.getByText('https://edge-old.example.test is retiring')).toBeTruthy()
  })

  it('says to restart once the options file names the new address', async () => {
    await show('super_admin', { state: 'retired', replacement, restart_pending: true, moved_to: replacement })
    const card = (await screen.findByText('https://edge-old.example.test is retired')).closest('[data-edge-notice]') as HTMLElement
    expect(within(card).getByText('sudo systemctl restart aether-server')).toBeTruthy()
    expect(within(card).queryByText(/edge move/)).toBeNull()
  })

  it('shows a retired address the same way', async () => {
    await show('super_admin', { state: 'retired', replacement })
    const card = (await screen.findByText('https://edge-old.example.test is retired')).closest('[data-edge-notice]') as HTMLElement
    expect(within(card).getByText(`sudo cloudfield-server edge move ${replacement}`)).toBeTruthy()
  })

  it.each([
    ['a super admin with no notice', 'super_admin', undefined],
    ['another member', 'collaborator', { state: 'retiring' as const, replacement }],
  ] as const)('shows nothing to %s', async (_, role, notice) => {
    await show(role, notice)
    await screen.findByText('Nothing needs you')
    expect(document.querySelector('[data-edge-notice]')).toBeNull()
    expect(screen.queryByText(/cloudfield-server/)).toBeNull()
  })
})
