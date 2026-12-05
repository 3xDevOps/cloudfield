import { fireEvent, render, renderHook, screen, waitFor, within } from '@testing-library/react'
import { ApiError, type Api } from '@/lib/api'
import type { KnowledgeItem, KnowledgeState } from '@/lib/knowledge-types'
import { surfaces, withheld } from '@/lib/surfaces'
import type { Member } from '@/lib/types'
import { KnowledgeRoute } from '@/routes/knowledge'
import { useStore } from '@/store'
import { useCapability } from '@/store/hooks'
import { alice, bob, fakeApi, otherWorkspace, serverInfo, vera, workspace } from '@/test/fixtures'

const on = { ...workspace, knowledge: true }

function seed(member: Member, role: Member['role']) {
  useStore.setState({
    workspaces: { [on.id]: { ...on, role }, [otherWorkspace.id]: otherWorkspace },
    activeWorkspace: on.id,
    members: { [alice.id]: alice, [bob.id]: bob, [vera.id]: vera },
    info: { ...serverInfo, member },
    capabilities: { gateway: 'remote', methods: ['*'], ws: ['events', 'attach'] },
    connection: 'live',
    hydrated: true,
  })
}

const item = (over: Partial<KnowledgeItem>): KnowledgeItem => ({
  id: 'kn-x', type: 'rule', workspace_id: on.id, scope: 'workspace', state: 'active', version: 1, title: '', body: '',
  source: 'member', created_at: '2026-12-05T08:00:00Z', updated_at: '2026-12-05T08:00:00Z', ...over,
})
const longRule = item({
  id: 'kn-rule000001', version: 3, approved_by: alice.id, author_id: alice.id,
  body: 'Before you push:\n1. Run make lint.\n\tThen make test.\n```sh\nmake fmt-check\n```',
})
const hold = item({ id: 'kn-hold000001', directive: true, version: 1, approved_by: alice.id, body: 'Hold merges to main.', expires_at: '2026-12-05T20:00:00Z' })
const proposal = item({ id: 'kn-prop000001', state: 'proposed', version: 2, author_id: bob.id, owner_id: bob.id, scope: 'path', scope_ref: 'internal/scheduler/**\ndocs/*.md', body: 'Name the lock in every scheduler change.' })

function client(over: Partial<Api> = {}) {
  const lists: Record<string, KnowledgeItem[]> = { active: [longRule, hold], proposed: [proposal] }
  return fakeApi({ knowledgeRules: vi.fn(async (_ws: string, state: KnowledgeState) => ({ items: lists[state] ?? [] })), ...over })
}

const row = (text: string) => screen.getAllByRole('article').find((a) => a.textContent?.includes(text))!
const buttons = (text: string) => within(row(text)).queryAllByRole('button').map((b) => b.textContent)

describe('knowledge page, Rules tab', () => {
  it('is in the navigation and reachable only while a workspace has the switch on, beside Memory', () => {
    seed(alice, 'admin')
    const cap = renderHook(() => useCapability()).result.current
    const nav = surfaces(cap).filter((s) => s.place === 'nav').map((s) => s.name)
    expect(nav).toContain('memory')
    expect(nav.indexOf('knowledge')).toBe(nav.indexOf('memory') + 1)
    expect(withheld('knowledge', cap)).toBe(false)

    useStore.setState({ workspaces: { [workspace.id]: workspace, [otherWorkspace.id]: otherWorkspace } })
    const off = renderHook(() => useCapability()).result.current
    expect(surfaces(off).map((s) => s.name)).not.toContain('knowledge')
    expect(surfaces(off).map((s) => s.name)).toContain('memory')
    expect(withheld('knowledge', off)).toBe(true)
  })

  it('has only the Rules tab and lists only workspaces with the switch on', async () => {
    seed(alice, 'admin')
    const api = client()
    render(<KnowledgeRoute params={{}} client={api} />)
    expect(screen.getAllByRole('tab').map((t) => t.textContent)).toEqual(['Rules'])
    await screen.findByRole('list', { name: 'Rules' })
    expect(api.knowledgeRules).toHaveBeenCalledWith(on.id, 'active')
    expect(api.knowledgeRules).toHaveBeenCalledWith(on.id, 'proposed')
    expect(api.knowledgeRules).not.toHaveBeenCalledWith(otherWorkspace.id, expect.anything())
  })

  it('shows each rule and directive in full with its scope, version and approver', async () => {
    seed(alice, 'admin')
    render(<KnowledgeRoute params={{}} client={client()} />)
    await screen.findByRole('list', { name: 'Rules' })
    expect(screen.getByText((_, el) => el?.id === 'rule-kn-rule000001')).toHaveProperty('textContent', longRule.body)
    expect(row('make fmt-check').textContent).toContain('Whole workspace')
    expect(row('make fmt-check').textContent).toContain('v3')
    expect(row('make fmt-check').textContent).toContain('Approved by you')
    expect(within(screen.getByRole('list', { name: 'Directives' })).getByText('Hold merges to main.')).toBeDefined()
    expect(row('Hold merges').textContent).toContain('Directive')
    const prop = row('Name the lock')
    expect(prop.textContent).toContain('Paths internal/scheduler/**, docs/*.md')
    expect(prop.textContent).toContain('v2')
    expect(prop.textContent).toContain('Proposed by Bob')
  })

  it('puts Write, Edit, Withdraw, Lift hold, Approve and Reject on the rows for an admin', async () => {
    seed(alice, 'admin')
    render(<KnowledgeRoute params={{}} client={client()} />)
    await screen.findByRole('list', { name: 'Rules' })
    expect(screen.getByRole('button', { name: 'Write rule' })).toBeDefined()
    expect(buttons('make fmt-check')).toEqual(['Edit', 'Withdraw'])
    expect(buttons('Hold merges')).toEqual(['Lift hold', 'Edit', 'Withdraw'])
    expect(buttons('Name the lock')).toEqual(['Approve', 'Edit', 'Reject'])
  })

  it('shows a collaborator only what the server lets them do, and a viewer nothing', async () => {
    seed(bob, 'collaborator')
    const { unmount } = render(<KnowledgeRoute params={{}} client={client()} />)
    await screen.findByRole('list', { name: 'Rules' })
    expect(screen.getByRole('button', { name: 'Write rule' })).toBeDefined()
    expect(buttons('make fmt-check')).toEqual([])
    expect(buttons('Hold merges')).toEqual([])
    expect(buttons('Name the lock')).toEqual(['Edit', 'Reject'])
    unmount()

    seed(vera, 'viewer')
    render(<KnowledgeRoute params={{}} client={client()} />)
    await screen.findByRole('list', { name: 'Rules' })
    expect(screen.queryByRole('button', { name: 'Write rule' })).toBeNull()
    expect(screen.getAllByRole('article').flatMap((a) => within(a).queryAllByRole('button'))).toEqual([])
  })

  it('approves the reviewed version and rejects with a reason', async () => {
    seed(alice, 'admin')
    const knowledgeActivate = vi.fn<Api['knowledgeActivate']>(async () => ({ item: { ...proposal, state: 'active' } }))
    const knowledgeInvalidate = vi.fn<Api['knowledgeInvalidate']>(async () => ({ item: { ...proposal, state: 'invalidated' } }))
    render(<KnowledgeRoute params={{}} client={client({ knowledgeActivate, knowledgeInvalidate })} />)
    await screen.findByRole('list', { name: 'Proposals' })
    fireEvent.click(within(row('Name the lock')).getByRole('button', { name: 'Approve' }))
    await waitFor(() => expect(knowledgeActivate).toHaveBeenCalledWith(on.id, proposal.id, 2))
    expect(await screen.findByText(`Approved ${proposal.id} at v2`)).toBeDefined()

    fireEvent.click(within(row('Name the lock')).getByRole('button', { name: 'Reject' }))
    fireEvent.change(within(row('Name the lock')).getByRole('textbox', { name: 'Reason (optional)' }), { target: { value: 'too broad' } })
    fireEvent.click(within(row('Name the lock')).getByRole('button', { name: 'Reject' }))
    await waitFor(() => expect(knowledgeInvalidate).toHaveBeenCalledWith(on.id, proposal.id, 'too broad'))
  })

  it('lifts a hold with a go that supersedes it by id and expires with it', async () => {
    seed(alice, 'admin')
    const go = item({ id: 'kn-go00000001', directive: true, body: 'Go: merges are open.' })
    const knowledgeSupersede = vi.fn<Api['knowledgeSupersede']>(async () => ({ item: go, superseded: { ...hold, state: 'superseded' } }))
    render(<KnowledgeRoute params={{}} client={client({ knowledgeSupersede })} />)
    await screen.findByRole('list', { name: 'Directives' })
    fireEvent.click(within(row('Hold merges')).getByRole('button', { name: 'Lift hold' }))
    fireEvent.change(within(row('Hold merges')).getByRole('textbox', { name: 'Go' }), { target: { value: 'Go: merges are open.' } })
    fireEvent.click(within(row('Hold merges')).getByRole('button', { name: 'Lift hold' }))
    await waitFor(() => expect(knowledgeSupersede).toHaveBeenCalledWith({
      workspace_id: on.id, id: hold.id, text: 'Go: merges are open.', directive: true, expires_at: hold.expires_at,
    }))
    expect(await screen.findByText(`Lifted ${hold.id}; ${go.id} replaces it`)).toBeDefined()
  })

  it("edits at the version shown and shows the server's refusal word for word", async () => {
    seed(alice, 'admin')
    const refusal = `knowledge.write: ${longRule.id} changed since version 3; read it again`
    const knowledgeWrite = vi.fn<Api['knowledgeWrite']>(async () => { throw new ApiError(409, refusal, -32003) })
    render(<KnowledgeRoute params={{}} client={client({ knowledgeWrite })} />)
    await screen.findByRole('list', { name: 'Rules' })
    const rule = within(row('make fmt-check'))
    fireEvent.click(rule.getByRole('button', { name: 'Edit' }))
    const box = rule.getByRole('textbox', { name: 'Rule text' })
    expect((box as HTMLTextAreaElement).value).toBe(longRule.body)
    fireEvent.change(box, { target: { value: 'Run make lint first.' } })
    fireEvent.click(rule.getByRole('button', { name: 'Save' }))
    expect((await screen.findByRole('alert')).textContent).toBe(refusal)
    expect(knowledgeWrite).toHaveBeenCalledWith({ workspace_id: on.id, type: 'rule', id: longRule.id, expected_version: 3, text: 'Run make lint first.' })
    expect((box as HTMLTextAreaElement).value).toBe('Run make lint first.')
  })

  it('writes a directive and says when the server keeps it as a proposal', async () => {
    seed(bob, 'collaborator')
    const knowledgeWrite = vi.fn<Api['knowledgeWrite']>(async () => ({ item: item({ id: 'kn-new0000001', state: 'proposed' }) }))
    render(<KnowledgeRoute params={{}} client={client({ knowledgeWrite })} />)
    fireEvent.click(await screen.findByRole('button', { name: 'Write rule' }))
    const form = within(screen.getByRole('region', { name: 'Write a rule' }))
    fireEvent.change(form.getByRole('textbox', { name: 'Rule' }), { target: { value: 'Hold releases.' } })
    fireEvent.click(form.getByRole('checkbox'))
    fireEvent.click(form.getByRole('button', { name: 'Write rule' }))
    await waitFor(() => expect(knowledgeWrite).toHaveBeenCalled())
    const params = knowledgeWrite.mock.calls[0]![0]
    expect(params).toMatchObject({ workspace_id: on.id, type: 'rule', text: 'Hold releases.', scope: 'workspace', directive: true })
    expect(Date.parse(params.expires_at!) - Date.now()).toBeGreaterThan(3.9 * 3_600_000)
    expect(await screen.findByText('Proposed kn-new0000001; it waits for a person who may make it active')).toBeDefined()
  })
})
