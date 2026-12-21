import { act, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import type { Api } from '@/lib/api'
import { ApiError } from '@/lib/api'
import type { Device, Invitation, Member, MemberIdentities, MemberList } from '@/lib/types'
import { MembersRoute } from '@/routes/members'
import { namesOf } from '@/routes/members/roster'
import { tableColumns } from '@/routes/members/table'
import { useStore, type RootState } from '@/store'
import { optimisticDeadlineMs } from '@/store/optimistic'
import { applyEvent } from '@/store/sync'
import { alice, bob, fakeApi, otherWorkspace, serverInfo, vera, workspace } from '@/test/fixtures'
import { openSelect, pickOption } from '@/test/select'

const pendingCara: Member = {
  id: 'mem_cara',
  display_name: 'Cara',
  color: '#4363d8',
  role: 'collaborator',
  pending: true,
}

const laptop = (member: string): Device => ({
  id: `dev_${member}`,
  member_id: member,
  provider: 'github',
  account: `${member}-gh`,
  label: 'laptop',
  status: 'registered',
  fingerprint: 'SHA256:example',
  created_at: '2026-08-01T10:00:00Z',
  last_seen_at: '2026-08-14T09:00:00Z',
})

/** Every member signed in with GitHub as `<id>-gh`, with one laptop. */
const signIns = (id: string): MemberIdentities => ({
  identities: [{ provider: 'github', subject: `1${id.length}`, login: `${id}-gh`, created_at: '2026-08-01T10:00:00Z' }],
  devices: [laptop(id)],
})

function api(over: Partial<Api> = {}): Api {
  return fakeApi({ memberIdentityList: vi.fn(async (id: string) => signIns(id)), ...over })
}

function seed(extra: Partial<RootState> = {}) {
  useStore.setState({
    workspaces: { [workspace.id]: workspace },
    activeWorkspace: workspace.id,
    members: { [alice.id]: alice, [bob.id]: bob },
    invitations: null,
    presence: [],
    info: serverInfo,
    capabilities: { gateway: 'remote', methods: ['*'], ws: ['events', 'attach'] },
    hydrated: true,
    hydrationError: null,
    route: { name: 'members', params: {} },
    ...extra,
  })
}

const pickRole = (member: string, role: string) => pickOption(screen.getByRole('combobox', { name: `Role of ${member}` }), new RegExp(`^${role}`))

const row = (name: string) => screen.getByRole('listitem', { name })

describe('members page', () => {
  it('heads the page with the member count and an Invite member button, and labels the member list', async () => {
    seed()
    render(<MembersRoute params={{}} client={api()} />)

    expect(within(screen.getByRole('group', { name: 'Members' })).getByText('2')).toBeDefined()
    expect(screen.getByRole('button', { name: 'Invite member' })).toBeDefined()
    expect(within(screen.getByRole('region', { name: 'People' })).getByRole('heading', { level: 2 }).textContent).toBe('Members 2')
    expect(await within(row('Bob')).findByText('@mem_bob-gh')).toBeDefined()
  })

  it('lists each member with login, role, account sharing and when they were last seen', async () => {
    const client = api({
      accountList: vi.fn(async () => ({ accounts: [alice, bob], shared_with: [] })),
      memberList: vi.fn(async () => ({ members: [alice, bob, vera] })),
    })
    seed({
      members: { [alice.id]: alice, [bob.id]: bob, [vera.id]: vera },
      presence: [
        { member_id: bob.id, state: 'watching', watching: [], last_seen: '2026-08-14T10:04:00Z' },
        { member_id: vera.id, state: 'offline', last_seen: '2026-08-14T10:04:00Z' },
      ],
    })
    render(<MembersRoute params={{}} client={client} />)

    await waitFor(() => expect(within(row('Bob')).getByText('Shares with you')).toBeDefined())
    expect(within(row('Bob')).getByText('Online')).toBeDefined()
    expect(within(row('Bob')).getByRole('combobox', { name: 'Role of Bob' }).textContent).toBe('Collaborator')
    expect(within(row('Bob')).getByRole('switch', { name: 'Bob can use my agent logins' }).getAttribute('aria-checked')).toBe('false')
    expect(within(row('Bob')).getByText('Can use my agent logins')).toBeDefined()
    expect(row('Vera').textContent).toMatch(/seen .+ ago/)
    expect(within(row('Vera')).queryByText('Shares with you')).toBeNull()
    expect(within(row('Alice')).getByText('(you)')).toBeDefined()
    expect(within(row('Alice')).queryByRole('switch')).toBeNull()
    expect(within(row('Alice')).queryByRole('button', { name: 'Remove Alice' })).toBeNull()
    expect(screen.queryByRole('tab')).toBeNull()
  })

  it('counts the workspaces each member reaches, for a super admin', async () => {
    seed({ workspaces: { [workspace.id]: workspace, [otherWorkspace.id]: otherWorkspace } })
    const client = api({
      workspaceAccessList: vi.fn(async (id: string) => ({ workspace_id: id, owner_member_id: alice.id, grants: id === workspace.id ? [{ member_id: bob.id, created_at: '' }] : [] })),
    })
    render(<MembersRoute params={{}} client={client} />)

    await waitFor(() => expect(within(row('Bob')).getByRole('button', { name: '1 workspace of Bob' }).textContent).toBe('1 workspace'))
    expect(screen.getByText('Workspaces')).toBeDefined()
    expect(within(row('Bob')).getAllByText('1 workspace')).toHaveLength(1)
    expect(within(row('Alice')).getByText('Every workspace')).toBeDefined()
  })

  it('opens a member’s signed-in devices on their row, each with Sign out', async () => {
    seed()
    const client = api({ memberDeviceRevoke: vi.fn(async () => ({ device: { ...laptop(bob.id), status: 'revoked' as const } })) })
    render(<MembersRoute params={{}} client={client} />)

    const toggle = await within(row('Bob')).findByRole('button', { name: '1 device of Bob' })
    expect(toggle.textContent).toBe('1 device')
    expect(toggle.getAttribute('aria-expanded')).toBe('false')
    fireEvent.click(toggle)
    const devices = within(screen.getByRole('list', { name: 'Signed-in devices of Bob' }))
    fireEvent.click(devices.getByRole('button', { name: 'Sign out laptop' }))
    fireEvent.click(within(await screen.findByRole('alertdialog', { name: 'Sign out laptop of Bob?' })).getByRole('button', { name: 'Sign out' }))

    await vi.waitFor(() => expect(client.memberDeviceRevoke).toHaveBeenCalledWith(`dev_${bob.id}`))
    await vi.waitFor(() => expect(vi.mocked(client.memberIdentityList).mock.calls.filter(([id]) => id === bob.id).length).toBeGreaterThan(1))
  })

  it('closes the devices panel once its last device is signed out, and moves focus to the member’s row', async () => {
    seed()
    let devices = [laptop(bob.id)]
    const client = api({
      memberIdentityList: vi.fn(async (id: string) => ({ ...signIns(id), devices: id === bob.id ? devices : [laptop(id)] })),
      memberDeviceRevoke: vi.fn(async () => {
        devices = []
        return { device: { ...laptop(bob.id), status: 'revoked' as const } }
      }),
    })
    render(<MembersRoute params={{}} client={client} />)

    fireEvent.click(await within(row('Bob')).findByRole('button', { name: '1 device of Bob' }))
    fireEvent.click(within(screen.getByRole('list', { name: 'Signed-in devices of Bob' })).getByRole('button', { name: 'Sign out laptop' }))
    fireEvent.click(within(await screen.findByRole('alertdialog', { name: 'Sign out laptop of Bob?' })).getByRole('button', { name: 'Sign out' }))

    await waitFor(() => expect(screen.queryByRole('list', { name: 'Signed-in devices of Bob' })).toBeNull())
    expect(within(row('Bob')).queryByRole('button', { name: /device/ })).toBeNull()
    await waitFor(() => expect(document.activeElement).toBe(row('Bob')))
  })

  it('lists who accepted an invitation elsewhere and drops the invitation when their device signs in', async () => {
    seed()
    const dana: Member = { id: 'mem_dana', display_name: 'Dana', color: '#911eb4', role: 'collaborator' }
    const invitation: Invitation = { id: 'inv_dana', provider: 'github', login: 'dana', role: 'collaborator', created_by: alice.id, created_at: '2026-08-14T09:00:00Z', expires_at: '2099-01-01T00:00:00Z' }
    let accepted = false
    const client = api({
      memberList: vi.fn(async () => ({ members: accepted ? [alice, bob, dana] : [alice, bob] })),
      memberInvitationList: vi.fn(async () => (accepted ? [] : [invitation])),
      memberDeviceList: vi.fn(async () => (accepted ? [laptop(dana.id)] : [])),
    })
    render(<MembersRoute params={{}} client={client} />)
    expect(await within(await screen.findByRole('region', { name: 'Invitations' })).findByText('@dana')).toBeDefined()

    accepted = true
    await act(() => applyEvent(useStore, {
      id: 'evt_device', seq: 0, time: '2026-08-14T10:06:00Z', workspace_id: 'server', run_id: '', actor_id: '',
      type: 'member.device', payload: { device_id: `dev_${dana.id}`, status: 'registered', member_id: dana.id },
    }, client))

    expect(await screen.findByRole('listitem', { name: 'Dana' })).toBeDefined()
    await waitFor(() => expect(screen.queryByRole('region', { name: 'Invitations' })).toBeNull())
  })

  it('asks an admin only for the sign-ins of themself and the members below admin, as the server allows', async () => {
    const self: Member = { ...alice, role: 'admin' }
    const dan: Member = { id: 'mem_dan', display_name: 'Dan', color: '#911eb4', role: 'admin' }
    const sam: Member = { id: 'mem_sam', display_name: 'Sam', color: '#46f0f0', role: 'super_admin' }
    seed({ members: { [self.id]: self, [bob.id]: bob, [dan.id]: dan, [sam.id]: sam }, info: { ...serverInfo, member: self } })
    const client = api({ memberList: vi.fn(async () => ({ members: [self, bob, dan, sam] })) })
    render(<MembersRoute params={{}} client={client} />)

    expect(await within(row('Bob')).findByText('@mem_bob-gh')).toBeDefined()
    expect(new Set(vi.mocked(client.memberIdentityList).mock.calls.map(([id]) => id))).toEqual(new Set([self.id, bob.id]))
  })

  it('names the members whose sign-ins could not be read with the server error, and leaves out a refusal', async () => {
    seed({ members: { [alice.id]: alice, [bob.id]: bob, [vera.id]: vera } })
    const client = api({
      memberList: vi.fn(async () => ({ members: [alice, bob, vera] })),
      memberIdentityList: vi.fn(async (id: string) => {
        if (id === bob.id) throw new ApiError(200, 'member.identity.list: database is locked', -32603)
        if (id === vera.id) throw new ApiError(200, 'member.identity.list: only its own member, a super admin, or an admin for a member below admin may do this', -32001)
        return signIns(id)
      }),
    })
    render(<MembersRoute params={{}} client={client} />)

    const alert = await screen.findByRole('alert')
    expect(alert.textContent).toBe('Could not read the sign-ins of Bob member.identity.list: database is locked')
    expect(screen.getAllByRole('alert')).toHaveLength(1)
  })

  it('names at most three members whose sign-ins could not be read', () => {
    expect(namesOf(['Ann', 'Bob', 'Cai'])).toBe('Ann, Bob, Cai')
    expect(namesOf(['Ann', 'Bob', 'Cai', 'Dee', 'Eve'])).toBe('Ann, Bob, Cai and 2 more')
  })

  it('shows a team of one their own row and how to invite, with the same Invite member button', async () => {
    seed({ members: { [alice.id]: alice } })
    render(<MembersRoute params={{}} client={api({ memberList: vi.fn(async () => ({ members: [alice] })) })} />)

    expect(await screen.findByRole('heading', { name: 'Invite your team' })).toBeDefined()
    expect(screen.getByText('Teammates sign in with GitHub. Invite them by their GitHub username.')).toBeDefined()
    expect(screen.getAllByRole('button', { name: 'Invite member' })).toHaveLength(1)
    expect(screen.queryByRole('group', { name: 'Members' })).toBeNull()
    expect(await within(row('Alice')).findByRole('button', { name: '1 device of Alice' })).toBeDefined()
    fireEvent.click(screen.getByRole('button', { name: 'Invite member' }))
    expect(await screen.findByRole('dialog', { name: 'Invite a member' })).toBeDefined()
  })

  it('returns focus to Invite member when the dialog closes', async () => {
    seed()
    render(<MembersRoute params={{}} client={api()} />)

    const invite = screen.getByRole('button', { name: 'Invite member' })
    invite.focus()
    await userEvent.keyboard('{Enter}')
    await screen.findByRole('dialog', { name: 'Invite a member' })
    await userEvent.keyboard('{Escape}')

    await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull())
    await waitFor(() => expect(document.activeElement).toBe(invite))
  })

  it('gives a collaborator the roster as text, with no admin verbs and no Invite member', async () => {
    const client = api({ memberList: vi.fn(async () => ({ members: [alice, bob, vera, pendingCara] })) })
    // The local gateway forwards every method, so only the caller's role keeps the admin verbs off.
    seed({ info: { ...serverInfo, member: bob } })
    render(<MembersRoute params={{}} client={client} />)

    expect(await within(screen.getByRole('region', { name: 'People' })).findByText('Vera')).toBeDefined()
    expect(within(row('Vera')).getByText('Viewer')).toBeDefined()
    expect(screen.getByText('You see super admins and the members of workspaces you can use.')).toBeDefined()
    expect(screen.queryByRole('combobox', { name: /^Role of/ })).toBeNull()
    expect(screen.queryByRole('button', { name: /^Remove / })).toBeNull()
    expect(screen.queryByRole('button', { name: /^Access of/ })).toBeNull()
    expect(screen.queryByRole('button', { name: 'Invite member' })).toBeNull()
    expect(screen.queryByRole('button', { name: 'Attach a GitHub account to Cara' })).toBeNull()
    expect(screen.getByText('Waiting for a super admin')).toBeDefined()
    expect(screen.queryByRole('region', { name: 'Invitations' })).toBeNull()
    expect(screen.queryByText("Can't sign in")).toBeNull()
    expect(screen.queryByText('Workspaces')).toBeNull()
    // Only their own sign-ins are read.
    await vi.waitFor(() => expect(client.memberIdentityList).toHaveBeenCalledWith(bob.id))
    expect(vi.mocked(client.memberIdentityList).mock.calls.map(([id]) => id)).not.toContain(vera.id)
  })

  it('renders against a server that still offers invite codes and device approval, drawing neither', async () => {
    seed({
      capabilities: { gateway: 'remote', methods: ['member.list', 'member.invite', 'member.approve', 'member.device.list', 'member.device.approve', 'member.role', 'member.remove'], ws: ['events'] },
      info: { ...serverInfo, features: [] },
    })
    const client = api()
    render(<MembersRoute params={{}} client={client} />)

    expect(await within(row('Bob')).findByRole('combobox', { name: 'Role of Bob' })).toBeDefined()
    expect(screen.queryByRole('button', { name: 'Invite member' })).toBeNull()
    expect(screen.queryByRole('tab')).toBeNull()
    expect(screen.queryByText(/invite code/i)).toBeNull()
    expect(client.memberIdentityList).not.toHaveBeenCalled()
    expect(client.memberInvitationList).not.toHaveBeenCalled()
  })

  const pendingClient = () => api({
    memberList: vi.fn(async () => ({ members: [alice, bob, pendingCara] })),
    memberIdentityList: vi.fn(async (id: string) => (id === pendingCara.id ? { tailnet_login: 'cara@example.com', identities: [], devices: [] } : signIns(id))),
  })

  it('says a pending member waits for a GitHub account, with no Approve, and gives the command that attaches one', async () => {
    seed()
    render(<MembersRoute params={{}} client={pendingClient()} />)

    const waiting = within(await screen.findByRole('region', { name: 'Pending members' }))
    expect(await waiting.findByText('Tailscale login cara@example.com')).toBeDefined()
    expect(waiting.getByText('Waiting for GitHub')).toBeDefined()
    expect(within(waiting.getByRole('listitem', { name: 'Cara' })).getByText('Collaborator')).toBeDefined()
    expect(waiting.getByRole('heading', { name: /Needs an admin 1$/ })).toBeDefined()
    expect(waiting.getByRole('img', { name: 'Needs you' })).toBeDefined()
    expect(screen.queryByRole('button', { name: 'Approve' })).toBeNull()
    expect(within(screen.getByRole('region', { name: 'People' })).queryByText('Cara')).toBeNull()

    fireEvent.click(waiting.getByRole('button', { name: 'Attach a GitHub account to Cara' }))
    const dialog = within(await screen.findByRole('dialog', { name: 'Attach a GitHub account to Cara' }))
    expect(dialog.getByText(/When Cara opens it, they join as Collaborator\.$/)).toBeDefined()
    // An error replaces the standing help line in place, so typing never moves step 2.
    fireEvent.change(dialog.getByLabelText('Their GitHub username'), { target: { value: 'cara d' } })
    expect(dialog.getByLabelText('Their GitHub username').getAttribute('aria-invalid')).toBe('true')
    expect(dialog.queryByText('Such as octocat, or paste their profile link.')).toBeNull()
    fireEvent.change(dialog.getByLabelText('Their GitHub username'), { target: { value: '' } })
    expect(dialog.getByText('Such as octocat, or paste their profile link.')).toBeDefined()
    fireEvent.change(dialog.getByLabelText('Their GitHub username'), { target: { value: 'cara-d' } })
    expect(dialog.getByText('cloudfield member link --github cara-d --member mem_cara')).toBeDefined()
  })

  it('declines a pending member by removing the member', async () => {
    const client = pendingClient()
    seed()
    render(<MembersRoute params={{}} client={client} />)

    const waiting = within(await screen.findByRole('region', { name: 'Pending members' }))
    fireEvent.click(await waiting.findByRole('button', { name: 'Decline' }))
    const dialog = within(await screen.findByRole('alertdialog', { name: 'Decline Cara?' }))
    expect(dialog.getByText('Cara is removed, with their tailnet login. To let them in later, invite their GitHub account.')).toBeDefined()
    fireEvent.click(dialog.getByRole('button', { name: 'Decline' }))

    await vi.waitFor(() => expect(client.memberRemove).toHaveBeenCalledWith(pendingCara.id))
  })

  it('moves another member to a new role from their row before the server answers', async () => {
    let answer: (member: Member) => void = () => {}
    const client = api({ memberRole: vi.fn(() => new Promise<Member>((resolve) => (answer = resolve))) })
    seed()
    render(<MembersRoute params={{}} client={client} />)

    await pickRole('Bob', 'Admin')

    expect(within(row('Bob')).getByText('Admin')).toBeDefined()
    expect(client.memberRole).toHaveBeenCalledWith(bob.id, 'admin')
    await act(async () => answer({ ...bob, role: 'admin' }))
    expect(within(row('Bob')).getByText('Admin')).toBeDefined()
  })

  it('takes a refused role change back and renders the server refusal verbatim', async () => {
    const client = api({
      memberRole: vi.fn(async () => {
        throw new ApiError(409, 'refusing to demote the last admin')
      }),
    })
    seed()
    render(<MembersRoute params={{}} client={client} />)

    await pickRole('Bob', 'Viewer')

    expect(await screen.findByText('refusing to demote the last admin')).toBeDefined()
    expect(within(row('Bob')).getByText('Collaborator')).toBeDefined()
    // The refusal shows above the table, so the group goes straight from its head to its rows.
    expect(screen.getByRole('region', { name: 'People' }).children[1].tagName).toBe('UL')
  })

  it('keeps a role the server already sent when the change goes unanswered', async () => {
    const client = api({ memberRole: vi.fn(() => new Promise<Member>(() => {})) })
    seed()
    render(<MembersRoute params={{}} client={client} />)
    const list = await openSelect(screen.getByRole('combobox', { name: 'Role of Bob' }))
    vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout'] })
    try {
      const admin = within(list).getByRole('option', { name: /^Admin/ })
      admin.focus()
      fireEvent.keyDown(admin, { key: 'Enter' })
      act(() => useStore.getState().setMembers([alice, { ...bob, role: 'admin' }]))
      act(() => vi.advanceTimersByTime(optimisticDeadlineMs))
      await act(async () => {})
    } finally {
      vi.useRealTimers()
    }

    expect(within(row('Bob')).getByText('Admin')).toBeDefined()
  })

  it('keeps the newer role when an older role change is answered after it', async () => {
    let answerFirst: (member: Member) => void = () => {}
    const client = api({
      memberRole: vi.fn()
        .mockReturnValueOnce(new Promise<Member>((resolve) => (answerFirst = resolve)))
        .mockResolvedValueOnce({ ...bob, role: 'viewer' }),
    })
    seed()
    render(<MembersRoute params={{}} client={client} />)

    await pickRole('Bob', 'Admin')
    await waitFor(() => expect(screen.queryByRole('listbox')).toBeNull())
    await pickRole('Bob', 'Viewer')
    await waitFor(() => expect(client.memberRole).toHaveBeenCalledTimes(2))
    await act(async () => answerFirst({ ...bob, role: 'admin' }))

    expect(within(row('Bob')).getByText('Viewer')).toBeDefined()
  })

  it('keeps a confirmed role when the roster read sent before it answers later', async () => {
    let list: (list: MemberList) => void = () => {}
    const client = api({
      memberList: vi.fn(() => new Promise<MemberList>((resolve) => (list = resolve))),
      memberRole: vi.fn(async () => ({ ...bob, role: 'admin' as const })),
    })
    seed()
    render(<MembersRoute params={{}} client={client} />)

    await pickRole('Bob', 'Admin')
    await waitFor(() => expect(client.memberRole).toHaveBeenCalled())
    await act(async () => list({ members: [alice, bob] }))

    expect(within(row('Bob')).getByText('Admin')).toBeDefined()
  })

  it('keeps a colour Profile saved while a roster read was pending', async () => {
    let list: (list: MemberList) => void = () => {}
    const client = api({ memberList: vi.fn(() => new Promise<MemberList>((resolve) => (list = resolve))) })
    seed()
    render(<MembersRoute params={{}} client={client} />)
    await waitFor(() => expect(client.memberList).toHaveBeenCalled())

    const { patchMember, confirmMember } = useStore.getState()
    act(() => void confirmMember(alice.id, { color: '#3cb44b' }, patchMember(alice.id, { color: '#3cb44b' })))
    await act(async () => list({ members: [alice, bob] }))

    expect(useStore.getState().members[alice.id].color).toBe('#3cb44b')
  })

  it('keeps a pending role over the roster re-read after a removal', async () => {
    const client = api({
      memberList: vi.fn().mockResolvedValueOnce({ members: [alice, bob, vera] }).mockResolvedValue({ members: [alice, bob] }),
      memberRole: vi.fn(() => new Promise<Member>(() => {})),
    })
    seed({ members: { [alice.id]: alice, [bob.id]: bob, [vera.id]: vera } })
    render(<MembersRoute params={{}} client={client} />)
    await waitFor(() => expect(client.memberList).toHaveBeenCalledTimes(1))

    await pickRole('Bob', 'Admin')
    await waitFor(() => expect(screen.queryByRole('listbox')).toBeNull())
    fireEvent.click(screen.getByRole('button', { name: 'Remove Vera' }))
    fireEvent.click(within(await screen.findByRole('alertdialog', { name: 'Remove Vera?' })).getByRole('button', { name: 'Remove' }))
    await waitFor(() => expect(screen.queryByText('Vera')).toBeNull())

    expect(within(row('Bob')).getByText('Admin')).toBeDefined()
  })

  it('takes a member from a later roster read once its role change was answered', async () => {
    const client = api({ memberRole: vi.fn(async () => ({ ...bob, role: 'admin' as const })) })
    seed()
    const { rerender } = render(<MembersRoute params={{}} client={client} />)
    await waitFor(() => expect(client.memberList).toHaveBeenCalledTimes(1))

    await pickRole('Bob', 'Admin')
    await waitFor(() => expect(client.memberRole).toHaveBeenCalled())
    rerender(<MembersRoute params={{}} client={api({ memberList: vi.fn(async () => ({ members: [alice, { ...bob, role: 'viewer' as const }] })) })} />)

    await waitFor(() => expect(within(row('Bob')).getByText('Viewer')).toBeDefined())
  })

  it('takes a teammate\'s own rename from a roster read while their role change is pending, and still reverts the role', async () => {
    seed()
    const { patchMember, readMembers, setMemberList, revertMember } = useStore.getState()
    const patch = patchMember(bob.id, { role: 'admin' })
    setMemberList(await readMembers(Promise.resolve({ members: [alice, { ...bob, display_name: 'Robert' }] })))
    expect(useStore.getState().members[bob.id]).toMatchObject({ role: 'admin', display_name: 'Robert' })
    revertMember(bob.id, patch)

    expect(useStore.getState().members[bob.id]).toMatchObject({ role: bob.role, display_name: 'Robert' })
  })

  it('puts your own header name back from a roster read that landed while your refused rename was pending', () => {
    seed()
    const { patchMember, setMembers, revertMember } = useStore.getState()
    const patch = patchMember(alice.id, { display_name: 'Alicia' })
    setMembers([alice, bob])
    revertMember(alice.id, patch)

    expect(useStore.getState().info?.member.display_name).toBe('Alice')
  })

  it('goes back to the confirmed name when two overlapping renames are refused in the order they started', () => {
    seed()
    const { patchMember, revertMember } = useStore.getState()
    const first = patchMember(alice.id, { display_name: 'Alicia' })
    const second = patchMember(alice.id, { display_name: 'Ali' })
    revertMember(alice.id, first)
    expect(useStore.getState().members[alice.id].display_name).toBe('Ali')
    revertMember(alice.id, second)

    expect(useStore.getState().members[alice.id].display_name).toBe('Alice')
    expect(useStore.getState().info?.member.display_name).toBe('Alice')
  })

  it('says before a removal what has to go first, and labels the confirm while it answers', async () => {
    const client = api({ memberRemove: vi.fn(() => new Promise<never>(() => {})) })
    seed()
    render(<MembersRoute params={{}} client={client} />)

    fireEvent.click(screen.getByRole('button', { name: 'Remove Bob' }))
    const dialog = within(await screen.findByRole('alertdialog', { name: 'Remove Bob?' }))
    expect(dialog.getByText('Bob loses access at once. Their sessions and schedules must be deleted, and their workspaces handed to someone else, first.')).toBeDefined()
    expect(dialog.queryByText(/sessions and history stay/)).toBeNull()
    fireEvent.click(dialog.getByRole('button', { name: 'Remove' }))

    expect(dialog.getByRole('button', { name: 'Removing…' }).hasAttribute('disabled')).toBe(true)
  })

  it.each([
    ['sessions or schedules', 'member.remove: store: delete member: store: in use: constraint failed: FOREIGN KEY constraint failed (787)'],
    ['owned workspaces', 'member.remove: removing mem_bob is refused while they own workspaces main-repo (wsp_1); give each a new owner first: cloudfield workspace owner <workspace> <member-id>'],
  ])('shows a refusal for %s word for word, with what to do, Close and the way to their sessions', async (_, refusal) => {
    const client = api({
      memberRemove: vi.fn(async () => {
        throw new ApiError(200, refusal, -32003)
      }),
    })
    seed()
    render(<MembersRoute params={{}} client={client} />)

    fireEvent.click(screen.getByRole('button', { name: 'Remove Bob' }))
    const dialog = within(await screen.findByRole('alertdialog', { name: 'Remove Bob?' }))
    fireEvent.click(dialog.getByRole('button', { name: 'Remove' }))

    const refused = within(await screen.findByRole('alertdialog', { name: "Bob can't be removed yet" }))
    expect(refused.getByRole('alert').textContent).toBe(refusal)
    expect(refused.getByText('Their sessions and schedules must be deleted, and their workspaces handed to someone else, first.')).toBeDefined()
    expect(refused.queryByRole('button', { name: 'Remove' })).toBeNull()
    await waitFor(() => expect(document.activeElement).toBe(refused.getByRole('button', { name: 'Close' })))
    expect(client.memberRemove).toHaveBeenCalledWith(bob.id)

    fireEvent.click(refused.getByRole('button', { name: "Show Bob's sessions" }))
    expect(useStore.getState().ownerFilter).toBe(bob.id)
    expect(useStore.getState().route).toEqual({ name: 'sessions', params: {} })
    expect(screen.queryByRole('alertdialog')).toBeNull()
  })

  it('keeps a refusal that comes after its dialog closed away from the next member’s Remove', async () => {
    const refuse = Promise.withResolvers<never>()
    const client = api({
      memberList: vi.fn(async () => ({ members: [alice, bob, vera] })),
      memberRemove: vi.fn(() => refuse.promise),
    })
    seed({ members: { [alice.id]: alice, [bob.id]: bob, [vera.id]: vera } })
    render(<MembersRoute params={{}} client={client} />)

    fireEvent.click(screen.getByRole('button', { name: 'Remove Bob' }))
    const dialog = within(await screen.findByRole('alertdialog', { name: 'Remove Bob?' }))
    vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout'] })
    try {
      fireEvent.click(dialog.getByRole('button', { name: 'Remove' }))
      act(() => vi.advanceTimersByTime(optimisticDeadlineMs))
    } finally {
      vi.useRealTimers()
    }
    fireEvent.click(dialog.getByRole('button', { name: 'Close' }))
    await waitFor(() => expect(screen.queryByRole('alertdialog')).toBeNull())
    await act(async () => refuse.reject(new ApiError(200, 'member.remove: store: delete member: store: in use: constraint failed', -32003)))

    fireEvent.click(screen.getByRole('button', { name: 'Remove Vera' }))
    const next = within(await screen.findByRole('alertdialog', { name: 'Remove Vera?' }))
    expect(next.getByRole('button', { name: 'Remove' })).toBeDefined()
  })

  it('keeps any other refusal in the dialog word for word under the plain description', async () => {
    const refusal = 'member.remove: member.remove requires the super_admin role'
    const client = api({
      memberRemove: vi.fn(async () => {
        throw new ApiError(200, refusal, -32002)
      }),
    })
    seed()
    render(<MembersRoute params={{}} client={client} />)

    fireEvent.click(screen.getByRole('button', { name: 'Remove Bob' }))
    const dialog = within(await screen.findByRole('alertdialog', { name: 'Remove Bob?' }))
    fireEvent.click(dialog.getByRole('button', { name: 'Remove' }))

    expect((await dialog.findByRole('alert')).textContent).toBe(refusal)
    expect(dialog.getByText(/^Bob loses access at once/)).toBeDefined()
  })

  it('returns focus to the Remove button when the confirm it opened closes', async () => {
    seed()
    render(<MembersRoute params={{}} client={api()} />)

    const remove = screen.getByRole('button', { name: 'Remove Bob' })
    remove.focus()
    fireEvent.click(remove)
    await screen.findByRole('alertdialog', { name: 'Remove Bob?' })
    await userEvent.keyboard('{Escape}')

    await waitFor(() => expect(screen.queryByRole('alertdialog')).toBeNull())
    await waitFor(() => expect(document.activeElement).toBe(screen.getByRole('button', { name: 'Remove Bob' })))
  })

  it('confirms before an admin gives up their own admin role, and holds the confirm until the server answers', async () => {
    let refuse: (reason: Error) => void = () => {}
    const client = api({ memberRole: vi.fn(() => new Promise<never>((_, reject) => { refuse = reject })) })
    seed()
    render(<MembersRoute params={{}} client={client} />)

    await pickRole('Alice', 'Collaborator')
    expect(client.memberRole).not.toHaveBeenCalled()
    fireEvent.click(await screen.findByRole('button', { name: 'Become collaborator' }))
    expect(client.memberRole).toHaveBeenCalledWith(alice.id, 'collaborator')

    fireEvent.keyDown(screen.getByRole('alertdialog'), { key: 'Escape' })
    expect(screen.getByRole('alertdialog')).toBeDefined()
    refuse(new Error('member.role: last admin'))
    expect(await screen.findByText(/last admin/)).toBeDefined()
  })

  it('grants and revokes a member’s workspaces from Access, each change at once', async () => {
    seed({ workspaces: { [workspace.id]: { ...workspace, role: 'super_admin' }, [otherWorkspace.id]: { ...otherWorkspace, role: 'super_admin' } } })
    const grants: Record<string, string[]> = { [workspace.id]: [bob.id], [otherWorkspace.id]: [] }
    const client = api({
      workspaceAccessList: vi.fn(async (id: string) => ({ workspace_id: id, owner_member_id: alice.id, grants: grants[id].map((member_id) => ({ member_id, created_at: '' })) })),
      workspaceAccessGrant: vi.fn(async (id: string, ids: string[]) => {
        grants[id].push(...ids)
        return {}
      }),
      workspaceAccessRevoke: vi.fn(async () => {
        throw new ApiError(200, 'workspace.access.revoke: bob still has a running session in main-repo', -32002)
      }),
    })
    render(<MembersRoute params={{}} client={client} />)

    expect(within(row('Alice')).queryByRole('button', { name: /workspaces? of Alice$/i })).toBeNull()
    fireEvent.click(screen.getByRole('button', { name: /workspaces? of Bob$/i }))
    const dialog = within(await screen.findByRole('dialog', { name: "Bob's workspaces" }))
    await waitFor(() => expect(dialog.getByRole('checkbox', { name: 'main-repo' }).getAttribute('aria-checked')).toBe('true'))
    fireEvent.click(dialog.getByRole('checkbox', { name: 'docs-site' }))
    await waitFor(() => expect(dialog.getByRole('checkbox', { name: 'docs-site' }).getAttribute('aria-checked')).toBe('true'))
    expect(client.workspaceAccessGrant).toHaveBeenCalledWith(otherWorkspace.id, [bob.id])

    fireEvent.click(dialog.getByRole('checkbox', { name: 'main-repo' }))
    expect((await dialog.findByRole('alert')).textContent).toBe('workspace.access.revoke: bob still has a running session in main-repo')
    expect(dialog.getByRole('checkbox', { name: 'main-repo' }).getAttribute('aria-checked')).toBe('true')
  })

  it('keeps Enter in the workspace search from changing access or closing the dialog', async () => {
    const many = Object.fromEntries(['api', 'web', 'docs', 'infra', 'mobile', 'design', 'data'].map((name) => [`wsp_${name}`, { ...workspace, id: `wsp_${name}`, name, role: 'super_admin' as const }]))
    seed({ workspaces: many })
    const client = api({ workspaceAccessList: vi.fn(async (id: string) => ({ workspace_id: id, owner_member_id: alice.id, grants: [] })) })
    render(<MembersRoute params={{}} client={client} />)

    fireEvent.click(await screen.findByRole('button', { name: /workspaces? of Bob$/i }))
    const dialog = within(await screen.findByRole('dialog', { name: "Bob's workspaces" }))
    await userEvent.type(dialog.getByRole('searchbox', { name: 'Search workspaces' }), 'd{Enter}')

    expect(screen.getByRole('dialog', { name: "Bob's workspaces" })).toBeDefined()
    expect(dialog.getByRole('button', { name: 'Select all matching' })).toBeDefined()
    expect(client.workspaceAccessGrant).not.toHaveBeenCalled()
  })

  it('grants every workspace but the ones a member owns with Select all', async () => {
    seed({ workspaces: { [workspace.id]: { ...workspace, role: 'super_admin' }, [otherWorkspace.id]: { ...otherWorkspace, role: 'super_admin' } } })
    const client = api({
      workspaceAccessList: vi.fn(async (id: string) => ({ workspace_id: id, owner_member_id: id === workspace.id ? bob.id : alice.id, grants: [] })),
    })
    render(<MembersRoute params={{}} client={client} />)

    fireEvent.click(screen.getByRole('button', { name: /workspaces? of Bob$/i }))
    const dialog = within(await screen.findByRole('dialog', { name: "Bob's workspaces" }))
    await waitFor(() => expect(dialog.getByRole('checkbox', { name: /^main-repo/ }).getAttribute('aria-checked')).toBe('true'))
    fireEvent.click(dialog.getByRole('button', { name: 'Select all' }))

    await vi.waitFor(() => expect(client.workspaceAccessGrant).toHaveBeenCalledTimes(1))
    expect(client.workspaceAccessGrant).toHaveBeenCalledWith(otherWorkspace.id, [bob.id])
    expect(client.workspaceAccessRevoke).not.toHaveBeenCalled()
  })
})

describe('members who cannot sign in', () => {
  const erin: Member = { id: 'mem_erin', display_name: 'Erin', color: '#911eb4', role: 'collaborator' }
  const tess: Member = { id: 'mem_tess', display_name: 'Tess', color: '#46f0f0', role: 'viewer' }
  const reads: Record<string, MemberIdentities> = {
    [erin.id]: { identities: [], devices: [] },
    [tess.id]: { tailnet_login: 'tess@example.com', identities: [], devices: [] },
  }
  const client = () => api({
    memberList: vi.fn(async () => ({ members: [alice, bob, erin, tess] })),
    memberIdentityList: vi.fn(async (id: string) => reads[id] ?? signIns(id)),
  })

  const tailnetOn = { ...serverInfo, tailnet_identity_auth: true }

  it('marks the rows of members with no GitHub account, leaving out tailnet members where tailnet sign-in is on', async () => {
    seed({ members: { [alice.id]: alice, [bob.id]: bob, [erin.id]: erin, [tess.id]: tess }, info: tailnetOn })
    render(<MembersRoute params={{}} client={client()} />)

    expect(await within(row('Erin')).findByText("Can't sign in")).toBeDefined()
    expect(within(row('Erin')).getByRole('button', { name: 'Attach a GitHub account to Erin' })).toBeDefined()
    expect(within(row('Erin')).queryByText(/^@/)).toBeNull()
    expect(within(row('Erin')).queryByText('Offline')).toBeNull()
    expect(within(row('Tess')).queryByText("Can't sign in")).toBeNull()
    expect(within(screen.getByRole('group', { name: 'Needs an admin' })).getByText("1 can't sign in")).toBeDefined()
  })

  it('counts a tailnet member who has no GitHub account where tailnet sign-in is off', async () => {
    seed({ members: { [alice.id]: alice, [bob.id]: bob, [erin.id]: erin, [tess.id]: tess } })
    render(<MembersRoute params={{}} client={client()} />)

    expect(await within(row('Tess')).findByText("Can't sign in")).toBeDefined()
    expect(within(row('Tess')).getByRole('button', { name: 'Attach a GitHub account to Tess' })).toBeDefined()
    expect(within(screen.getByRole('group', { name: 'Needs an admin' })).getByText("2 can't sign in")).toBeDefined()
  })

  it('puts members who cannot sign in first, and keeps their signed-in devices with Sign out', async () => {
    seed({ members: { [alice.id]: alice, [bob.id]: bob, [erin.id]: erin, [tess.id]: tess } })
    render(<MembersRoute params={{}} client={api({
      memberList: vi.fn(async () => ({ members: [alice, bob, erin, tess] })),
      memberIdentityList: vi.fn(async (id: string) => (id === erin.id ? { identities: [], devices: [laptop(erin.id)] } : reads[id] ?? signIns(id))),
    })} />)

    const toggle = await within(row('Erin')).findByRole('button', { name: '1 device of Erin' })
    expect(within(row('Erin')).getByRole('button', { name: 'Attach a GitHub account to Erin' })).toBeDefined()
    expect(await within(row('Tess')).findByText('No devices')).toBeDefined()
    const people = within(screen.getByRole('region', { name: 'People' })).getAllByRole('listitem').map((item) => item.getAttribute('aria-label'))
    expect(people).toEqual(['Erin', 'Tess', 'Alice', 'Bob'])
    fireEvent.click(toggle)
    expect(within(screen.getByRole('list', { name: 'Signed-in devices of Erin' })).getByRole('button', { name: 'Sign out laptop' })).toBeDefined()
  })

  it('gives the command that attaches a GitHub account to another member', async () => {
    seed({ members: { [alice.id]: alice, [bob.id]: bob, [erin.id]: erin, [tess.id]: tess } })
    render(<MembersRoute params={{}} client={client()} />)

    fireEvent.click(await screen.findByRole('button', { name: 'Attach a GitHub account to Erin' }))
    const dialog = within(await screen.findByRole('dialog', { name: 'Attach a GitHub account to Erin' }))
    expect(dialog.getByText('The command prints a link for Erin to open while signed in to GitHub. When Erin opens it, they can sign in again.')).toBeDefined()
    expect(dialog.getByText('The command shows once the username is valid.')).toBeDefined()
    fireEvent.change(dialog.getByLabelText('Their GitHub username'), { target: { value: 'https://github.com/erin-s' } })

    expect(dialog.getByText('cloudfield member link --github erin-s --member mem_erin')).toBeDefined()
  })

  it('opens the link flow for your own member', async () => {
    seed({ members: { [alice.id]: alice, [bob.id]: bob } })
    render(<MembersRoute params={{}} client={api({ memberIdentityList: vi.fn(async (id: string) => (id === alice.id ? { identities: [], devices: [] } : signIns(id))) })} />)

    fireEvent.click(await screen.findByRole('button', { name: 'Attach a GitHub account to Alice' }))
    expect(await screen.findByRole('dialog', { name: 'Link a GitHub account' })).toBeDefined()
  })

  it('says nothing to an admin who is not a super admin', async () => {
    seed({ members: { [alice.id]: alice, [bob.id]: bob, [erin.id]: erin }, info: { ...serverInfo, member: { ...alice, role: 'admin' } } })
    render(<MembersRoute params={{}} client={client()} />)

    await within(screen.getByRole('region', { name: 'People' })).findByText('Erin')
    expect(screen.queryByText("Can't sign in")).toBeNull()
  })
})

test('the role and workspaces columns grow with the text size, so a role is not cut at Larger', () => {
  expect(tableColumns).toContain('_calc(var(--text-ui-sm)*11.7)_var(--workspaces-column)_')
})
