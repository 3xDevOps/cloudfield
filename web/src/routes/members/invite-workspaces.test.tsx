import { fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import type { Member } from '@/lib/types'
import { MembersRoute } from '@/routes/members'
import { administered, invitableRoles, workspacesValid } from '@/routes/members/workspace-picker'
import { useStore } from '@/store'
import { alice, bob, fakeApi, otherWorkspace, serverInfo, workspace } from '@/test/fixtures'

const admin: Member = { ...alice, role: 'admin' }
const root: Member = { ...alice, id: 'mem_root', display_name: 'Root', role: 'super_admin' }
const ownedByAlice = { ...workspace, role: 'admin' as const }
const grantedToAlice = { ...otherWorkspace, role: 'collaborator' as const }

function seed(self: Member) {
  useStore.setState({
    workspaces: { [ownedByAlice.id]: ownedByAlice, [grantedToAlice.id]: grantedToAlice },
    members: { [alice.id]: admin, [bob.id]: bob, [root.id]: root },
    invitations: null,
    revokingInvitations: [],
    presence: [],
    edge: null,
    info: { ...serverInfo, member: self },
    capabilities: { gateway: 'local', methods: ['*'], ws: ['events'] },
    route: { name: 'members', params: {} },
  })
}

async function inviteDialog() {
  fireEvent.click(await screen.findByRole('button', { name: 'Invite member' }))
  return within(await screen.findByRole('dialog', { name: 'Invite a member' }))
}

const roles = (dialog: ReturnType<typeof within>) => within(dialog.getByRole('radiogroup', { name: 'Role' })).getAllByRole('radio').map((r: HTMLElement) => r.getAttribute('value'))

describe('invite workspace rules', () => {
  it('lists the workspaces the inviter administers and the roles they may hand out', () => {
    expect(administered({ [ownedByAlice.id]: ownedByAlice, [grantedToAlice.id]: grantedToAlice }, 'admin').map((w) => w.id)).toEqual([ownedByAlice.id])
    expect(administered({ [grantedToAlice.id]: { ...grantedToAlice, role: undefined } }, 'admin')).toHaveLength(1)
    expect(invitableRoles('admin')).toEqual(['viewer', 'collaborator'])
    expect(invitableRoles('super_admin')).toContain('super_admin')
    expect(workspacesValid('admin', [])).toBe(false)
    expect(workspacesValid('admin', ['w'])).toBe(true)
    expect(workspacesValid('super_admin', [])).toBe(true)
  })

  it('makes an admin pick a workspace, says why, and sends only administered ones with a collaborator or viewer role', async () => {
    seed(admin)
    const created = { invitation: { id: 'inv_1', login: 'octocat', role: 'viewer' as const, created_by: alice.id, created_at: '', expires_at: '' }, link: 'https://edge.example/j', server_id: 's' }
    const client = fakeApi({ memberInvitationCreate: vi.fn(async () => created) })
    render(<MembersRoute params={{}} client={client} />)
    const dialog = await inviteDialog()

    expect(dialog.queryByRole('checkbox', { name: 'docs-site' })).toBeNull()
    const picker = dialog.getByRole('checkbox', { name: 'main-repo' })
    // The only workspace an admin owns starts ticked.
    expect(picker.getAttribute('aria-checked')).toBe('true')
    fireEvent.click(picker)
    expect(picker.getAttribute('aria-checked')).toBe('false')
    expect(dialog.getByRole('group', { name: 'Workspaces' }).getAttribute('aria-describedby')).toBeTruthy()
    expect(dialog.getByText('Pick at least one: you invite people into workspaces you own.')).toBeDefined()
    fireEvent.change(dialog.getByLabelText('GitHub username'), { target: { value: 'octocat' } })
    expect((dialog.getByRole('button', { name: 'Create invite' }) as HTMLButtonElement).disabled).toBe(true)
    expect(roles(dialog)).toEqual(['viewer', 'collaborator'])

    fireEvent.click(picker)
    fireEvent.click(dialog.getByRole('button', { name: 'Create invite' }))
    await waitFor(() => expect(client.memberInvitationCreate).toHaveBeenCalledWith({ login: 'octocat', role: 'collaborator', workspace_ids: [workspace.id] }))
  })

  it('lets a super admin pick every workspace at once, or none', async () => {
    seed(root)
    const created = { invitation: { id: 'inv_1', login: 'octocat', role: 'admin' as const, created_by: root.id, created_at: '', expires_at: '' }, link: 'https://edge.example/j', server_id: 's' }
    const client = fakeApi({ memberInvitationCreate: vi.fn(async () => created) })
    useStore.setState({ workspaces: { [workspace.id]: { ...workspace, role: 'super_admin' }, [otherWorkspace.id]: { ...otherWorkspace, role: 'super_admin' } } })
    render(<MembersRoute params={{}} client={client} />)
    const dialog = await inviteDialog()

    const scope = 'They reach only the workspaces you pick. Pick none to decide later.'
    const warning = "No workspaces selected. They can join, but can't start a session until you grant one."
    expect(roles(dialog)).toEqual(['viewer', 'collaborator', 'admin', 'super_admin'])
    expect(dialog.getByText(warning).parentElement!.querySelector('.text-state-warning')).not.toBeNull()
    fireEvent.click(dialog.getByRole('button', { name: 'Select all' }))
    expect(dialog.getAllByRole('checkbox').map((c) => c.getAttribute('aria-checked'))).toEqual(['true', 'true'])
    expect(dialog.getByText(scope).querySelector('.text-state-warning')).toBeNull()
    fireEvent.click(dialog.getByRole('button', { name: 'Clear all' }))
    expect(dialog.getAllByRole('checkbox').map((c) => c.getAttribute('aria-checked'))).toEqual(['false', 'false'])
    expect(dialog.getByText(warning)).toBeDefined()
    fireEvent.click(dialog.getByRole('radio', { name: /Viewer/ }))
    expect(dialog.getByText(scope)).toBeDefined()
    fireEvent.click(dialog.getByRole('radio', { name: /Collaborator/ }))

    fireEvent.change(dialog.getByLabelText('GitHub username'), { target: { value: 'octocat' } })
    fireEvent.click(dialog.getByRole('button', { name: 'Create invite' }))
    await waitFor(() => expect(client.memberInvitationCreate).toHaveBeenCalledWith({ login: 'octocat', role: 'collaborator', workspace_ids: undefined }))
  })

  it('searches a long workspace list, and Select all picks only the matches', async () => {
    seed(root)
    const many = Object.fromEntries(['api', 'web', 'docs', 'infra', 'mobile', 'design', 'data'].map((name) => [`wsp_${name}`, { ...workspace, id: `wsp_${name}`, name, role: 'super_admin' as const }]))
    useStore.setState({ workspaces: many })
    render(<MembersRoute params={{}} client={fakeApi()} />)
    const dialog = await inviteDialog()

    fireEvent.change(dialog.getByRole('searchbox', { name: 'Search workspaces' }), { target: { value: 'D' } })
    expect(dialog.getAllByRole('checkbox').map((c) => c.closest('label')!.textContent)).toEqual(['docs', 'design', 'data'])
    fireEvent.click(dialog.getByRole('button', { name: 'Select all matching' }))
    fireEvent.change(dialog.getByRole('searchbox', { name: 'Search workspaces' }), { target: { value: '' } })

    expect(dialog.getAllByRole('checkbox', { checked: true }).map((c) => c.closest('label')!.textContent)).toEqual(['docs', 'design', 'data'])
  })

  it('keeps Enter in the workspace search from sending the invitation', async () => {
    seed(root)
    useStore.setState({ workspaces: Object.fromEntries(['api', 'web', 'docs', 'infra', 'mobile', 'design', 'data'].map((name) => [`wsp_${name}`, { ...workspace, id: `wsp_${name}`, name, role: 'super_admin' as const }])) })
    const client = fakeApi()
    render(<MembersRoute params={{}} client={client} />)
    const dialog = await inviteDialog()

    fireEvent.change(dialog.getByLabelText('GitHub username'), { target: { value: 'octocat' } })
    await userEvent.type(dialog.getByRole('searchbox', { name: 'Search workspaces' }), 'do{Enter}')

    expect(dialog.getAllByRole('checkbox').map((c) => c.closest('label')!.textContent)).toEqual(['docs'])
    expect(client.memberInvitationCreate).not.toHaveBeenCalled()
  })

  it('hides the workspace picker for a super admin invitee and sends no workspaces', async () => {
    seed(root)
    const created = { invitation: { id: 'inv_1', login: 'octocat', role: 'super_admin' as const, created_by: root.id, created_at: '', expires_at: '' }, link: 'https://edge.example/j', server_id: 's' }
    const client = fakeApi({ memberInvitationCreate: vi.fn(async () => created) })
    render(<MembersRoute params={{}} client={client} />)
    const dialog = await inviteDialog()

    fireEvent.change(dialog.getByLabelText('GitHub username'), { target: { value: 'octocat' } })
    fireEvent.click(dialog.getByRole('checkbox', { name: 'main-repo' }))
    fireEvent.click(dialog.getByRole('radio', { name: /^Super admin/ }))
    expect(dialog.queryByRole('checkbox', { name: 'main-repo' })).toBeNull()
    expect(dialog.getByText('A super admin can use every workspace.')).toBeTruthy()
    fireEvent.click(dialog.getByRole('button', { name: 'Create invite' }))
    await waitFor(() => expect(client.memberInvitationCreate).toHaveBeenCalledWith({ login: 'octocat', role: 'super_admin', workspace_ids: undefined }))
  })

  it('tells an admin who owns no workspace to ask a super admin', async () => {
    seed(admin)
    useStore.setState({ workspaces: { [grantedToAlice.id]: grantedToAlice } })
    render(<MembersRoute params={{}} client={fakeApi()} />)
    const dialog = await inviteDialog()
    expect(dialog.getByText('You can invite once you own a workspace. Ask a super admin.')).toBeTruthy()
    expect((dialog.getByRole('button', { name: 'Create invite' }) as HTMLButtonElement).disabled).toBe(true)
  })
})

describe('invites to a server without workspace access', () => {
  it('keep the old admin choices: any role but super admin, and no workspace picker', async () => {
    seed(admin)
    useStore.setState({ info: { ...serverInfo, member: admin, features: [] } })
    render(<MembersRoute params={{}} client={fakeApi()} />)
    const dialog = await inviteDialog()

    expect(dialog.queryByRole('group', { name: 'Workspaces' })).toBeNull()
    fireEvent.change(dialog.getByLabelText('GitHub username'), { target: { value: 'octocat' } })
    expect((dialog.getByRole('button', { name: 'Create invite' }) as HTMLButtonElement).disabled).toBe(false)
    expect(roles(dialog)).toEqual(['viewer', 'collaborator', 'admin'])
  })
})
