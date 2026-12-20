import { act, fireEvent, render, renderHook, screen, waitFor, within } from '@testing-library/react'
import { toast } from 'sonner'
import { ApiError, type Api } from '@/lib/api'
import type { KnowledgeItem, KnowledgeState } from '@/lib/knowledge-types'
import { surfaces, withheld } from '@/lib/surfaces'
import type { Member } from '@/lib/types'
import { CenterView } from '@/components/shell/center-view'
import { MemoryRoute } from '@/routes/memory'
import { useStore } from '@/store'
import { useCapability } from '@/store/hooks'
import { alice, bob, fakeApi, otherWorkspace, run, serverInfo, vera, workspace } from '@/test/fixtures'

const on = { ...workspace, knowledge: true }

function seed(member: Member, role: Member['role'], active = on.id) {
  useStore.setState({
    workspaces: { [on.id]: { ...on, role }, [otherWorkspace.id]: otherWorkspace },
    activeWorkspace: active,
    members: { [alice.id]: alice, [bob.id]: bob, [vera.id]: vera },
    info: { ...serverInfo, member },
    identityKey: member.id,
    capabilities: { gateway: 'remote', methods: ['*'], ws: ['events', 'attach'] },
    connection: 'live',
    hydrated: true,
    staleSince: null,
    runs: {},
    route: { name: 'memory', params: { tab: 'knowledge' } },
  })
}

/** Knowledge is a view of Memory. */
const KnowledgeRoute = ({ client }: { params: object; client: Api }) => <MemoryRoute params={{}} client={client} />

const item = (over: Partial<KnowledgeItem>): KnowledgeItem => ({
  id: 'kn-x', type: 'rule', workspace_id: on.id, scope: 'workspace', state: 'active', version: 1, title: '', body: '',
  source: 'member', created_at: '2026-12-05T08:00:00Z', updated_at: '2026-12-05T08:00:00Z', ...over,
})
const longRule = item({
  id: 'kn-rule000001', version: 3, approved_by: alice.id, author_id: alice.id,
  body: 'Before you push:\n1. Run make lint.\n\tThen make test.\n```sh\nmake fmt-check\n```',
})
const hold = item({ id: 'kn-hold000001', directive: true, version: 1, approved_by: alice.id, body: 'Hold merges to main.', expires_at: '2099-12-05T20:00:00.75Z' })
const proposal = item({ id: 'kn-prop000001', state: 'proposed', version: 2, author_id: bob.id, owner_id: bob.id, scope: 'path', scope_ref: 'internal/scheduler/**\ndocs/*.md', body: 'Name the lock in every scheduler change.' })

function client(over: Partial<Api> = {}, lists: Record<string, KnowledgeItem[]> = { active: [longRule, hold], proposed: [proposal] }) {
  return fakeApi({ knowledgeRules: vi.fn(async (_ws: string, state: KnowledgeState) => ({ items: lists[state] ?? [] })), ...over })
}

const row = (text: string) => screen.getAllByRole('article').find((a) => a.textContent?.includes(text))!
const form = () => within(screen.getByRole('dialog', { name: /a rule$/ }))
const buttons = (text: string) => within(row(text)).queryAllByRole('button').map((b) => b.textContent)

describe('knowledge page, Rules tab', () => {
  it('is a view of Memory, reachable only while a workspace has the switch on', () => {
    seed(alice, 'admin')
    const cap = renderHook(() => useCapability()).result.current
    const nav = surfaces(cap).filter((s) => s.place === 'nav').map((s) => s.name)
    expect(nav).toContain('memory')
    expect(nav).not.toContain('knowledge')
    expect(surfaces(cap).find((s) => s.name === 'knowledge')?.place).toBe('view')
    expect(withheld('knowledge', cap)).toBe(false)

    useStore.setState({ workspaces: { [workspace.id]: workspace, [otherWorkspace.id]: otherWorkspace } })
    const off = renderHook(() => useCapability()).result.current
    expect(surfaces(off).map((s) => s.name)).not.toContain('knowledge')
    expect(surfaces(off).map((s) => s.name)).toContain('memory')
    expect(withheld('knowledge', off)).toBe(true)
  })

  it('opens as a view of Memory and reads only the workspace it names', async () => {
    seed(alice, 'admin')
    const api = client()
    render(<KnowledgeRoute params={{}} client={api} />)
    expect(screen.getByRole('radio', { name: 'Knowledge' }).getAttribute('aria-checked')).toBe('true')
    await screen.findByRole('list', { name: 'Rules' })
    expect(screen.getByRole('combobox', { name: 'Workspace' }).textContent).toBe(on.name)
    expect(api.knowledgeRules).toHaveBeenCalledWith(on.id, 'active')
    expect(api.knowledgeRules).toHaveBeenCalledWith(on.id, 'proposed')
    expect(api.knowledgeRules).not.toHaveBeenCalledWith(otherWorkspace.id, expect.anything())
  })

  it('renders and reads nothing while the workspace state is a painted snapshot', () => {
    seed(alice, 'admin')
    useStore.setState({ staleSince: Date.now() })
    const api = client()
    render(<KnowledgeRoute params={{}} client={api} />)
    expect(screen.queryByRole('radio', { name: 'Knowledge' })).toBeNull()
    expect(screen.queryByRole('list', { name: 'Rules' })).toBeNull()
    expect(api.knowledgeRules).not.toHaveBeenCalled()
  })

  it('never picks another workspace silently when the active one has the switch off', async () => {
    seed(alice, 'admin', otherWorkspace.id)
    const api = client()
    render(<KnowledgeRoute params={{}} client={api} />)
    expect((await screen.findByText(`Knowledge is not switched on in ${otherWorkspace.name}. Choose a workspace where it is on.`)).closest('[role=status]')).not.toBeNull()
    expect(api.knowledgeRules).not.toHaveBeenCalled()
    act(() => useStore.getState().setActiveWorkspace(on.id))
    await screen.findByRole('list', { name: 'Rules' })
    expect(api.knowledgeRules).toHaveBeenCalledWith(on.id, 'active')
  })

  it('shows each rule and directive exactly as stored, with its scope, version and approver', async () => {
    seed(alice, 'admin')
    const edited = { ...proposal, author_id: alice.id, run_id: 'run_x' }
    render(<KnowledgeRoute params={{}} client={client({}, { active: [longRule, hold], proposed: [edited] })} />)
    await screen.findByRole('list', { name: 'Rules' })
    const body = document.getElementById('rule-kn-rule000001')!
    expect(body.tagName).toBe('PRE')
    expect(body.textContent).toBe(longRule.body)
    expect(row('make fmt-check').textContent).toContain('Whole workspace')
    expect(row('make fmt-check').textContent).toContain('v3')
    expect(row('make fmt-check').textContent).toContain('Approved by you')
    expect(within(screen.getByRole('list', { name: 'Directives' })).getByText('Hold merges to main.')).toBeDefined()
    expect(screen.getByText('Temporary orders that expire within a day, such as a hold on merges. A go is a directive that lifts a hold before it expires.')).toBeDefined()
    expect(screen.getByText('Standing instructions every session in their scope follows.')).toBeDefined()
    const prop = row('Name the lock')
    expect(prop.textContent).toContain('Paths internal/scheduler/**, docs/*.md')
    expect(prop.textContent).toContain('v2')
    expect(prop.textContent).toContain('Proposed by Bob, last edited by you')
  })

  it('puts the actions on the rows for an admin, proposals first', async () => {
    seed(alice, 'admin')
    render(<KnowledgeRoute params={{}} client={client()} />)
    await screen.findByRole('list', { name: 'Rules' })
    expect(screen.getByRole('button', { name: 'Write rule' })).toBeDefined()
    expect(screen.getAllByRole('heading', { level: 2 }).map((h) => h.textContent?.replace(/\d+$/, ''))).toEqual(['Proposals', 'Directives', 'Rules'])
    expect(buttons('make fmt-check')).toEqual(['Edit', 'Withdraw'])
    expect(buttons('Hold merges')).toEqual(['Send a go', 'Edit', 'Withdraw'])
    expect(buttons('Name the lock')).toEqual(['Approve', 'Edit', 'Reject'])
  })

  it('shows a collaborator only what the server lets them do, and a viewer nothing', async () => {
    seed(bob, 'collaborator')
    const { unmount } = render(<KnowledgeRoute params={{}} client={client()} />)
    await screen.findByRole('list', { name: 'Rules' })
    expect(screen.getByRole('button', { name: 'Propose rule' })).toBeDefined()
    expect(screen.getAllByRole('heading', { level: 2 }).map((h) => h.textContent?.replace(/\d+$/, ''))).toEqual(['Directives', 'Rules', 'Proposals'])
    expect(buttons('make fmt-check')).toEqual([])
    expect(buttons('Hold merges')).toEqual([])
    expect(buttons('Name the lock')).toEqual(['Edit', 'Withdraw'])
    expect(row('Name the lock').textContent).toContain('Waiting for a workspace admin to approve it.')
    unmount()

    seed(vera, 'viewer')
    render(<KnowledgeRoute params={{}} client={client()} />)
    await screen.findByRole('list', { name: 'Rules' })
    expect(screen.queryByRole('button', { name: /rule$/ })).toBeNull()
    expect(screen.getAllByRole('article').flatMap((a) => within(a).queryAllByRole('button'))).toEqual([])
  })

  it("shows the owner's buttons on a rule for a session the page has not loaded", async () => {
    seed(bob, 'collaborator')
    const archived = item({ id: 'kn-run0000001', scope: 'run', scope_ref: 'run_old', approved_by: bob.id, body: 'Keep the old branch.' })
    const runGet = vi.fn<Api['runGet']>(async (id) => run({ id, member_id: bob.id }))
    render(<KnowledgeRoute params={{}} client={client({ runGet }, { active: [archived], proposed: [] })} />)
    await screen.findByRole('list', { name: 'Rules' })
    await waitFor(() => expect(buttons('Keep the old branch.')).toEqual(['Edit', 'Withdraw']))
    expect(runGet).toHaveBeenCalledWith('run_old')
  })

  it('approves the reviewed version, and rejects only a proposal still as shown', async () => {
    seed(alice, 'admin')
    const success = vi.spyOn(toast, 'success')
    const knowledgeActivate = vi.fn<Api['knowledgeActivate']>(async () => ({ item: { ...proposal, state: 'active' } }))
    const knowledgeInvalidate = vi.fn<Api['knowledgeInvalidate']>(async () => ({ item: { ...proposal, state: 'invalidated' } }))
    const knowledgeShow = vi.fn<Api['knowledgeShow']>(async () => ({ item: proposal }))
    const api = client({ knowledgeActivate, knowledgeInvalidate, knowledgeShow })
    render(<KnowledgeRoute params={{}} client={api} />)
    await screen.findByRole('list', { name: 'Proposals' })
    fireEvent.click(within(row('Name the lock')).getByRole('button', { name: 'Approve' }))
    await waitFor(() => expect(knowledgeActivate).toHaveBeenCalledWith(on.id, proposal.id, 2))
    await waitFor(() => expect(success).toHaveBeenCalledWith(`Approved ${proposal.id} at v2`))

    fireEvent.click(within(row('Name the lock')).getByRole('button', { name: 'Reject' }))
    fireEvent.change(within(row('Name the lock')).getByRole('textbox', { name: 'Reason (optional)' }), { target: { value: 'too broad' } })
    knowledgeShow.mockResolvedValueOnce({ item: { ...proposal, state: 'active' } })
    fireEvent.click(within(row('Name the lock')).getByRole('button', { name: 'Reject' }))
    expect((await within(row('Name the lock')).findByRole('alert')).textContent).toContain(`${proposal.id} changed since this page read it: it is now active at v2. Reload to see it before you act.`)
    expect(knowledgeInvalidate).not.toHaveBeenCalled()
    const reads = vi.mocked(api.knowledgeRules).mock.calls.length
    fireEvent.click(within(row('Name the lock')).getByRole('button', { name: 'Reload' }))
    await waitFor(() => expect(vi.mocked(api.knowledgeRules).mock.calls.length).toBe(reads + 2))

    fireEvent.click(within(row('Name the lock')).getByRole('button', { name: 'Reject' }))
    fireEvent.click(within(row('Name the lock')).getByRole('button', { name: 'Reject' }))
    await waitFor(() => expect(knowledgeInvalidate).toHaveBeenCalledWith(on.id, proposal.id, ''))
  })

  it('replaces a directive with a go that keeps its expiry to the digit, once it is still as shown', async () => {
    seed(alice, 'admin')
    const success = vi.spyOn(toast, 'success')
    const go = item({ id: 'kn-go00000001', directive: true, body: 'Go: merges are open.' })
    const knowledgeSupersede = vi.fn<Api['knowledgeSupersede']>(async () => ({ item: go, superseded: { ...hold, state: 'superseded' } }))
    const knowledgeShow = vi.fn<Api['knowledgeShow']>(async () => ({ item: hold }))
    render(<KnowledgeRoute params={{}} client={client({ knowledgeSupersede, knowledgeShow })} />)
    await screen.findByRole('list', { name: 'Directives' })
    fireEvent.click(within(row('Hold merges')).getByRole('button', { name: 'Send a go' }))
    fireEvent.change(within(row('Hold merges')).getByRole('textbox', { name: 'Go' }), { target: { value: 'Go: merges are open.' } })
    fireEvent.click(within(row('Hold merges')).getByRole('button', { name: 'Send a go' }))
    await waitFor(() => expect(knowledgeSupersede).toHaveBeenCalledWith({
      workspace_id: on.id, id: hold.id, text: 'Go: merges are open.', directive: true, expires_at: '2099-12-05T20:00:00.75Z',
    }))
    expect(knowledgeShow).toHaveBeenCalledWith(on.id, hold.id)
    await waitFor(() => expect(success).toHaveBeenCalledWith(`Replaced ${hold.id} with ${go.id}`))
  })

  it("edits an active rule with write and a proposal with propose, at the version shown, and shows the server's refusal word for word", async () => {
    seed(alice, 'admin')
    const refusal = 'store: not found'
    const knowledgeWrite = vi.fn<Api['knowledgeWrite']>(async () => { throw new ApiError(404, refusal, -32004) })
    const knowledgePropose = vi.fn<Api['knowledgePropose']>(async () => ({ item: { ...proposal, version: 3 } }))
    render(<KnowledgeRoute params={{}} client={client({ knowledgeWrite, knowledgePropose })} />)
    await screen.findByRole('list', { name: 'Rules' })
    const rule = within(row('make fmt-check'))
    fireEvent.click(rule.getByRole('button', { name: 'Edit' }))
    const box = rule.getByRole('textbox', { name: 'Rule text' })
    expect((box as HTMLTextAreaElement).value).toBe(longRule.body)
    fireEvent.change(box, { target: { value: 'Run make lint first.' } })
    fireEvent.click(rule.getByRole('button', { name: 'Save' }))
    expect((await rule.findByRole('alert')).textContent).toBe(`Refused ${refusal}`)
    expect(knowledgeWrite).toHaveBeenCalledWith({ workspace_id: on.id, type: 'rule', id: longRule.id, expected_version: 3, text: 'Run make lint first.' })
    expect((box as HTMLTextAreaElement).value).toBe('Run make lint first.')

    const prop = within(row('Name the lock'))
    fireEvent.click(prop.getByRole('button', { name: 'Edit' }))
    fireEvent.change(prop.getByRole('textbox', { name: 'Rule text' }), { target: { value: 'Name the lock.' } })
    fireEvent.click(prop.getByRole('button', { name: 'Save' }))
    await waitFor(() => expect(knowledgePropose).toHaveBeenCalledWith({ workspace_id: on.id, type: 'rule', id: proposal.id, expected_version: 2, text: 'Name the lock.' }))
    expect(knowledgeWrite).toHaveBeenCalledTimes(1)
  })

  it('sends a collaborator\'s workspace directive as a proposal, never a write', async () => {
    seed(bob, 'collaborator')
    const success = vi.spyOn(toast, 'success')
    const knowledgeWrite = vi.fn<Api['knowledgeWrite']>()
    const knowledgePropose = vi.fn<Api['knowledgePropose']>(async () => ({ item: item({ id: 'kn-new0000001', state: 'proposed' }) }))
    render(<KnowledgeRoute params={{}} client={client({ knowledgeWrite, knowledgePropose })} />)
    fireEvent.click(await screen.findByRole('button', { name: 'Propose rule' }))
    expect(form().getByText(on.name)).toBeDefined()
    fireEvent.change(form().getByRole('textbox', { name: 'Rule' }), { target: { value: 'Hold releases.' } })
    fireEvent.click(form().getByRole('checkbox', { name: 'Make it a directive that expires' }))
    fireEvent.click(form().getByRole('button', { name: 'Propose rule' }))
    await waitFor(() => expect(knowledgePropose).toHaveBeenCalled())
    expect(knowledgeWrite).not.toHaveBeenCalled()
    const params = knowledgePropose.mock.calls[0]![0]
    expect(params).toMatchObject({ workspace_id: on.id, type: 'rule', text: 'Hold releases.', scope: 'workspace', directive: true })
    expect(Date.parse(params.expires_at!) - Date.now()).toBeGreaterThan(3.9 * 3_600_000)
    await waitFor(() => expect(success).toHaveBeenCalledWith('Proposed kn-new0000001; a person who may make it active approves it'))
  })

  it('keeps a rule being written when a click lands outside its dialog', async () => {
    seed(alice, 'admin')
    render(<KnowledgeRoute params={{}} client={client()} />)
    fireEvent.click(await screen.findByRole('button', { name: 'Write rule' }))
    fireEvent.change(form().getByRole('textbox', { name: 'Rule' }), { target: { value: 'Half a rule' } })
    await act(async () => new Promise((resolve) => setTimeout(resolve, 0)))
    fireEvent.pointerDown(document.body)
    fireEvent.click(document.body)
    expect(form().getByRole('textbox', { name: 'Rule' })).toHaveProperty('value', 'Half a rule')
  })

  it('says when a list stops at the 100 knowledge.list returns', async () => {
    seed(alice, 'admin')
    const many = Array.from({ length: 100 }, (_, i) => item({ id: `kn-p${i}`, state: 'proposed', owner_id: bob.id, body: `Proposal ${i}` }))
    render(<KnowledgeRoute params={{}} client={client({}, { active: [longRule], proposed: many })} />)
    const proposals = await screen.findByRole('region', { name: 'Proposals' })
    expect(within(proposals).getByRole('status').textContent).toContain('Showing the newest 100 proposals.')
    expect(within(screen.getByRole('region', { name: 'Rules' })).queryByRole('status')).toBeNull()
  })

  it('drops rows and drafts and reads again when the signed-in member or their reach changes', async () => {
    seed(alice, 'admin')
    const api = client()
    render(<KnowledgeRoute params={{}} client={api} />)
    await screen.findByRole('list', { name: 'Rules' })
    fireEvent.click(within(row('make fmt-check')).getByRole('button', { name: 'Edit' }))
    expect(screen.getByRole('textbox', { name: 'Rule text' })).toBeDefined()
    const reads = vi.mocked(api.knowledgeRules).mock.calls.length
    act(() => useStore.setState({ identityKey: 'someone-else' }))
    await waitFor(() => expect(vi.mocked(api.knowledgeRules).mock.calls.length).toBe(reads + 2))
    await screen.findByRole('list', { name: 'Rules' })
    expect(screen.queryByRole('textbox', { name: 'Rule text' })).toBeNull()

    act(() => useStore.setState((s) => ({ workspaces: { [on.id]: s.workspaces[on.id]! } })))
    await waitFor(() => expect(vi.mocked(api.knowledgeRules).mock.calls.length).toBe(reads + 4))
  })

  it('reads again when a directive expires and when the tab comes back into view', async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true })
    try {
      seed(alice, 'admin')
      const soon = { ...hold, expires_at: new Date(Date.now() + 60_000).toISOString() }
      const api = client({}, { active: [soon], proposed: [] })
      render(<KnowledgeRoute params={{}} client={api} />)
      await screen.findByRole('list', { name: 'Directives' })
      const reads = vi.mocked(api.knowledgeRules).mock.calls.length
      await act(async () => { await vi.advanceTimersByTimeAsync(62_000) })
      expect(vi.mocked(api.knowledgeRules).mock.calls.length).toBe(reads + 2)

      act(() => { document.dispatchEvent(new Event('visibilitychange')) })
      await act(async () => { await vi.advanceTimersByTimeAsync(0) })
      expect(vi.mocked(api.knowledgeRules).mock.calls.length).toBe(reads + 4)
    } finally {
      vi.useRealTimers()
    }
  })
  it('proposes a session rule when the page cannot tell the session is yours, and writes it once run.get says so', async () => {
    seed(bob, 'collaborator')
    const knowledgeWrite = vi.fn<Api['knowledgeWrite']>(async () => ({ item: item({ id: 'kn-w' }) }))
    const knowledgePropose = vi.fn<Api['knowledgePropose']>(async () => ({ item: item({ id: 'kn-p', state: 'proposed' }) }))
    const runGet = vi.fn<Api['runGet']>(async (id) => {
      if (id === 'run_mine') return run({ id, member_id: bob.id })
      throw new ApiError(404, 'store: not found', -32004)
    })
    render(<KnowledgeRoute params={{}} client={client({ knowledgeWrite, knowledgePropose, runGet })} />)
    fireEvent.click(await screen.findByRole('button', { name: 'Propose rule' }))
    const first = form()
    fireEvent.change(first.getByRole('textbox', { name: 'Rule' }), { target: { value: 'Keep the old branch.' } })
    fireEvent.click(first.getByRole('combobox', { name: 'Applies to' }))
    fireEvent.click(await screen.findByRole('option', { name: 'One session' }))
    fireEvent.change(first.getByRole('textbox', { name: 'Session id' }), { target: { value: 'run_unknown' } })
    await waitFor(() => expect(runGet).toHaveBeenCalledWith('run_unknown'))
    fireEvent.click(first.getByRole('button', { name: 'Propose rule' }))
    await waitFor(() => expect(knowledgePropose).toHaveBeenCalledWith(expect.objectContaining({ scope: 'run', scope_ref: 'run_unknown' })))
    expect(knowledgeWrite).not.toHaveBeenCalled()

    fireEvent.click(await screen.findByRole('button', { name: 'Propose rule' }))
    const again = form()
    fireEvent.change(again.getByRole('textbox', { name: 'Rule' }), { target: { value: 'Keep my branch.' } })
    fireEvent.click(again.getByRole('combobox', { name: 'Applies to' }))
    fireEvent.click(await screen.findByRole('option', { name: 'One session' }))
    fireEvent.change(again.getByRole('textbox', { name: 'Session id' }), { target: { value: 'run_mine' } })
    fireEvent.click(await again.findByRole('button', { name: 'Write rule' }))
    await waitFor(() => expect(knowledgeWrite).toHaveBeenCalledWith(expect.objectContaining({ scope: 'run', scope_ref: 'run_mine' })))
  })

  it('reads again soon for a directive that was already due when the list arrived, and again while it stays', async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true })
    try {
      seed(alice, 'admin')
      const due = { ...hold, expires_at: new Date(Date.now() - 1000).toISOString() }
      const api = client({}, { active: [due], proposed: [] })
      render(<KnowledgeRoute params={{}} client={api} />)
      await screen.findByRole('list', { name: 'Directives' })
      const reads = vi.mocked(api.knowledgeRules).mock.calls.length
      await act(async () => { await vi.advanceTimersByTimeAsync(10_000) })
      expect(vi.mocked(api.knowledgeRules).mock.calls.length).toBe(reads + 2)
      await act(async () => { await vi.advanceTimersByTimeAsync(10_000) })
      expect(vi.mocked(api.knowledgeRules).mock.calls.length).toBe(reads + 4)
    } finally {
      vi.useRealTimers()
    }
  })

  it('offers the Knowledge page only once live workspace state is known, and keeps a deep link until then', async () => {
    seed(alice, 'admin')
    useStore.setState({ staleSince: Date.now() })
    expect(surfaces(renderHook(() => useCapability()).result.current).map((s) => s.name)).not.toContain('knowledge')

    useStore.setState({ workspaces: { [workspace.id]: workspace }, route: { name: 'knowledge', params: {} } })
    render(<CenterView />)
    expect(useStore.getState().route).toEqual({ name: 'memory', params: { tab: 'knowledge' } })
    expect(screen.queryByRole('list', { name: 'Rules' })).toBeNull()
  })

  it('asks run.get again at the next read when a session owner lookup failed', async () => {
    seed(bob, 'collaborator')
    const archived = item({ id: 'kn-run0000001', scope: 'run', scope_ref: 'run_old', approved_by: bob.id, body: 'Keep the old branch.' })
    const runGet = vi.fn<Api['runGet']>()
      .mockRejectedValueOnce(new Error('server unreachable'))
      .mockResolvedValue(run({ id: 'run_old', member_id: bob.id }))
    render(<KnowledgeRoute params={{}} client={client({ runGet }, { active: [archived], proposed: [] })} />)
    await screen.findByRole('list', { name: 'Rules' })
    await waitFor(() => expect(runGet).toHaveBeenCalledTimes(1))
    expect(buttons('Keep the old branch.')).toEqual([])
    act(() => { document.dispatchEvent(new Event('visibilitychange')) })
    await waitFor(() => expect(buttons('Keep the old branch.')).toEqual(['Edit', 'Withdraw']))
  })

  it('says the active list stops at 100 before splitting it, and claims no absence then', async () => {
    seed(alice, 'admin')
    const directives = Array.from({ length: 100 }, (_, i) => item({ id: `kn-d${i}`, directive: true, expires_at: '2099-01-01T00:00:00Z', body: `Directive ${i}` }))
    render(<KnowledgeRoute params={{}} client={client({}, { active: directives, proposed: [] })} />)
    await screen.findByRole('list', { name: 'Directives' })
    expect(screen.getByText(/Showing the newest 100 active rules and directives\./)).toBeDefined()
    expect(screen.queryByText('No active rules in this workspace.')).toBeNull()
  })

  it('says what a go is, and puts Send a go beside Edit and Withdraw as their equal', async () => {
    seed(alice, 'admin')
    render(<KnowledgeRoute params={{}} client={client()} />)
    await screen.findByRole('list', { name: 'Directives' })
    expect(within(screen.getByRole('region', { name: 'Directives' })).getByText(/A go is a directive that lifts a hold before it expires\./)).toBeDefined()
    const replace = within(row('Hold merges')).getByRole('button', { name: 'Send a go' })
    expect(replace.className).toBe(within(row('Hold merges')).getByRole('button', { name: 'Edit' }).className)
  })

  it('sends no further run.get for a failed session lookup while run events arrive, on the page or in the form', async () => {
    seed(bob, 'collaborator')
    const gone = item({ id: 'kn-run0000002', scope: 'run', scope_ref: 'run_gone', approved_by: alice.id, body: 'Keep the deleted branch.' })
    const runGet = vi.fn<Api['runGet']>(async () => { throw new ApiError(404, 'store: not found', -32004) })
    render(<KnowledgeRoute params={{}} client={client({ runGet }, { active: [gone], proposed: [] })} />)
    await screen.findByRole('list', { name: 'Rules' })
    await waitFor(() => expect(runGet).toHaveBeenCalledWith('run_gone'))
    const storm = async () => {
      for (let i = 0; i < 3; i++) {
        act(() => useStore.getState().upsertRun(run({ id: `run_busy${i}`, member_id: alice.id })))
        await act(async () => { await new Promise((r) => setTimeout(r, 350)) })
      }
    }
    await storm()
    expect(runGet.mock.calls.filter(([id]) => id === 'run_gone')).toHaveLength(1)

    fireEvent.click(screen.getByRole('button', { name: 'Propose rule' }))
    const dialog = form()
    fireEvent.click(dialog.getByRole('combobox', { name: 'Applies to' }))
    fireEvent.click(await screen.findByRole('option', { name: 'One session' }))
    fireEvent.change(dialog.getByRole('textbox', { name: 'Session id' }), { target: { value: 'run_typo' } })
    await waitFor(() => expect(runGet).toHaveBeenCalledWith('run_typo'))
    await storm()
    expect(runGet.mock.calls.filter(([id]) => id === 'run_typo')).toHaveLength(1)
    expect(dialog.getByRole('button', { name: 'Propose rule' })).toBeDefined()
  }, 10_000)
})
