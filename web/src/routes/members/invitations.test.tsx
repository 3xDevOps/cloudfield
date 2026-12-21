import { act, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { toast } from 'sonner'
import { ApiError, codeNotFound } from '@/lib/api'
import type { Invitation, InvitationResult, ServerEdge } from '@/lib/types'
import { MembersRoute } from '@/routes/members'
import { githubLoginOf } from '@/routes/members/invitations'
import { useStore } from '@/store'
import { optimisticDeadlineMs } from '@/store/optimistic'
import { alice, bob, fakeApi, serverInfo, workspace } from '@/test/fixtures'

function invitation(over: Partial<Invitation> = {}): Invitation {
  return {
    id: 'inv_octocat',
    provider: 'github',
    login: 'octocat',
    role: 'collaborator',
    created_by: alice.id,
    created_at: '2026-09-27T10:00:00Z',
    expires_at: new Date(Date.now() + 7 * 86_400_000 + 3_600_000).toISOString(),
    ...over,
  }
}

const heading = "Couldn't create the invite"

const directoryFull = 'the edge directory already holds 500 members and open invitations, the most an edge accepts; revoke an open invitation first'

const joinLink = 'https://edge.example/join/wqc4lsjvzdzrwq3k5dabdtajwj/inv-7k2m9q4xbd#abcdefghijklmnop'

function result(inv: Invitation, link = joinLink): InvitationResult {
  return { invitation: inv, link, server_id: 'wqc4lsjvzdzrwq3k5dabdtajwj' }
}

function seed(self = alice) {
  useStore.setState({
    workspaces: { [workspace.id]: workspace },
    members: { [alice.id]: alice, [bob.id]: bob },
    invitations: null,
    revokingInvitations: [],
    presence: [],
    edge: null,
    info: { ...serverInfo, member: self },
    capabilities: { gateway: 'local', methods: ['*'], ws: ['events'] },
    route: { name: 'members', params: {} },
  })
}

/** Found while a dialog hides the page from assistive technology, too. */
async function section() {
  return within(await screen.findByRole('region', { name: 'Invitations', hidden: true }))
}

async function inviteDialog() {
  fireEvent.click(await screen.findByRole('button', { name: 'Invite member' }))
  return within(await screen.findByRole('dialog', { name: 'Invite a member' }))
}

function invite(dialog: ReturnType<typeof within>, login: string) {
  fireEvent.change(dialog.getByLabelText('GitHub username'), { target: { value: login } })
  fireEvent.click(dialog.getByRole('button', { name: 'Create invite' }))
}

describe('GitHub usernames', () => {
  it('takes a login, an @login or a profile link, and nothing else', () => {
    expect(githubLoginOf(' octocat ')).toBe('octocat')
    expect(githubLoginOf('@dana-lee')).toBe('dana-lee')
    expect(githubLoginOf('https://github.com/dana-lee')).toBe('dana-lee')
    expect(githubLoginOf('github.com/Dana-Lee/')).toBe('Dana-Lee')
    expect(githubLoginOf('https://www.github.com/dana?tab=repositories')).toBe('dana')
    expect(githubLoginOf('https://github.com/dana/repo')).toBeNull()
    expect(githubLoginOf('dana lee')).toBeNull()
    expect(githubLoginOf('-dana')).toBeNull()
    expect(githubLoginOf('@ octocat')).toBeNull()
    expect(githubLoginOf('@@x')).toBeNull()
  })

  it('takes logins GitHub allows beyond its sign-up rules, such as managed users with an underscore', () => {
    expect(githubLoginOf('dana_acme')).toBe('dana_acme')
    expect(githubLoginOf('https://github.com/dana_acme')).toBe('dana_acme')
    expect(githubLoginOf('octocat-')).toBe('octocat-')
  })
})

describe('invitations', () => {
  it('is an admin view', async () => {
    seed(bob)
    const client = fakeApi()
    render(<MembersRoute params={{}} client={client} />)

    await screen.findByRole('region', { name: 'People' })
    expect(screen.queryByRole('region', { name: 'Invitations' })).toBeNull()
    expect(client.memberInvitationList).not.toHaveBeenCalled()
  })

  it('shows no Invitations section while none is open', async () => {
    seed()
    const client = fakeApi()
    render(<MembersRoute params={{}} client={client} />)

    await vi.waitFor(() => expect(client.memberInvitationList).toHaveBeenCalled())
    expect(screen.queryByRole('region', { name: 'Invitations' })).toBeNull()
  })

  it('counts the invitations that expire within a day, in the singular for one', async () => {
    seed()
    const client = fakeApi({
      memberInvitationList: vi.fn(async () => [invitation(), invitation({ id: 'inv_soon', login: 'soon', expires_at: new Date(Date.now() + 3_600_000).toISOString() })]),
    })
    render(<MembersRoute params={{}} client={client} />)

    expect(await within(await screen.findByRole('group', { name: 'Invitations' })).findByText('1 expires within a day')).toBeDefined()
  })

  it('lists who each open invitation admits, with its role, workspaces, author and expiry', async () => {
    seed()
    const client = fakeApi({
      memberInvitationList: vi.fn(async () => [
        invitation({ workspace_ids: [workspace.id] }),
        invitation({ id: 'inv_dev', login: undefined, email: 'dev@example.com', role: 'viewer', created_by: bob.id }),
        // One v0.5.2-alpha.3 stored for Google, which admits nobody now.
        invitation({ id: 'inv_old', provider: 'google', login: undefined, email: 'old@example.com', role: 'viewer' }),
        invitation({ id: 'inv_link', role: undefined, login: 'bob-gh', member_id: bob.id }),
      ]),
    })
    render(<MembersRoute params={{}} client={client} />)

    const list = within((await section()).getByRole('list', { name: 'Open invitations' }))
    expect(list.getByText('@octocat').closest('li')!.textContent).toContain('expires in 7 days / invited by youCollaboratormain-repo')
    expect(list.getByText('main-repo').className).not.toContain('truncate')
    expect(list.getByText('dev@example.com').closest('li')!.textContent).toContain('expires in 7 days / invited by BobViewer')
    expect(list.getByText('old@example.com on google')).toBeDefined()
    // A phone has no tooltip, so the line wraps there and is cut only in the table layout.
    expect(list.getByText(/^Links to Bob/).className.split(' ')).not.toContain('truncate')
    expect(list.getByRole('button', { name: 'New link for @octocat' })).toBeDefined()
    expect(list.getByRole('button', { name: 'New link for dev@example.com' })).toBeDefined()
    expect(list.queryByRole('button', { name: 'New link for @bob-gh' })).toBeNull()
  })

  it('invites a GitHub username and says they can join by signing in, with the link to send too', async () => {
    seed()
    const writeText = vi.fn(async () => {})
    Object.defineProperty(navigator, 'clipboard', { value: { writeText }, configurable: true })
    const client = fakeApi({ memberInvitationCreate: vi.fn(async () => result(invitation())) })
    render(<MembersRoute params={{}} client={client} />)
    const dialog = await inviteDialog()

    invite(dialog, ' octocat ')

    const done = within(await screen.findByRole('dialog', { name: '@octocat is invited' }))
    expect(client.memberInvitationCreate).toHaveBeenCalledWith({ login: 'octocat', role: 'collaborator' })
    expect(
      done.getByText('Send them this link, or ask them to sign in to Cloudfield with GitHub and select Join.'),
    ).toBeDefined()
    expect((done.getByLabelText('Invite link') as HTMLInputElement).value).toBe(joinLink)
    expect(done.getByText('Collaborator')).toBeDefined()
    expect(done.getByText('It opens this server directly, with no ID to check. The invitation expires in 7 days and stays under Invited until they join.')).toBeDefined()
    fireEvent.click(done.getByRole('button', { name: 'Copy link' }))
    await vi.waitFor(() => expect(writeText).toHaveBeenCalledWith(joinLink))
    expect(await done.findByRole('button', { name: 'Copied' })).toBeDefined()

    fireEvent.click(done.getByRole('button', { name: 'Done' }))
    await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull())
    // This tab holds the link, so the row copies it.
    const list = within((await section()).getByRole('list', { name: 'Open invitations' }))
    fireEvent.click(list.getByRole('button', { name: 'Copy link for @octocat' }))
    await vi.waitFor(() => expect(writeText).toHaveBeenCalledTimes(2))
  })

  it('reads the login out of a pasted profile link or @name', async () => {
    seed()
    render(<MembersRoute params={{}} client={fakeApi()} />)
    const dialog = await inviteDialog()
    const field = dialog.getByLabelText('GitHub username') as HTMLInputElement

    fireEvent.change(field, { target: { value: 'https://github.com/dana-lee' } })
    expect(field.value).toBe('dana-lee')
    fireEvent.change(field, { target: { value: '@octocat' } })
    expect(field.value).toBe('octocat')
  })

  it('says what is wrong with a username before sending it', async () => {
    seed()
    const client = fakeApi()
    render(<MembersRoute params={{}} client={client} />)
    const dialog = await inviteDialog()
    // The field holds a help line from the start, so an error that comes on leaving it moves nothing under it.
    const help = dialog.getByText('Such as octocat, or paste their profile link.')
    expect(dialog.getByLabelText('GitHub username').getAttribute('aria-describedby')).toBe(help.id)

    invite(dialog, 'dana lee')

    expect(dialog.getByText('Enter a GitHub username, such as octocat, or paste their profile link.')).toBeDefined()
    expect(dialog.queryByText('Such as octocat, or paste their profile link.')).toBeNull()
    expect(dialog.getByLabelText('GitHub username').getAttribute('aria-invalid')).toBe('true')
    expect(client.memberInvitationCreate).not.toHaveBeenCalled()
    expect((dialog.getByRole('button', { name: 'Create invite' }) as HTMLButtonElement).disabled).toBe(false)
  })

  it('invites by email instead, with the chosen role', async () => {
    seed()
    const created = invitation({ id: 'inv_new', login: undefined, email: 'new@example.com', role: 'viewer' })
    const client = fakeApi({ memberInvitationCreate: vi.fn(async () => result(created)) })
    render(<MembersRoute params={{}} client={client} />)
    const dialog = await inviteDialog()

    fireEvent.click(dialog.getByRole('radio', { name: 'Email' }))
    fireEvent.change(dialog.getByLabelText('Email of their GitHub account'), { target: { value: 'new@example.com' } })
    fireEvent.click(dialog.getByRole('radio', { name: /^Viewer/ }))
    fireEvent.click(dialog.getByRole('button', { name: 'Create invite' }))

    expect(await screen.findByRole('dialog', { name: 'new@example.com is invited' })).toBeDefined()
    expect(client.memberInvitationCreate).toHaveBeenCalledWith({ email: 'new@example.com', role: 'viewer' })
  })

  it('opens with focus in the username field, so typing at once fills it', async () => {
    seed()
    render(<MembersRoute params={{}} client={fakeApi()} />)
    const dialog = await inviteDialog()

    await waitFor(() => expect(document.activeElement).toBe(dialog.getByLabelText('GitHub username')))
  })

  it('moves focus to the email field when switching to invite by email, and back', async () => {
    seed()
    render(<MembersRoute params={{}} client={fakeApi()} />)
    const dialog = await inviteDialog()

    fireEvent.click(dialog.getByRole('radio', { name: 'Email' }))
    expect(document.activeElement).toBe(dialog.getByLabelText('Email of their GitHub account'))
    fireEvent.click(dialog.getByRole('radio', { name: 'Username' }))
    expect(document.activeElement).toBe(dialog.getByLabelText('GitHub username'))
  })

  it('says what the result grants: the role and its workspaces', async () => {
    seed()
    const client = fakeApi({ memberInvitationCreate: vi.fn(async () => result(invitation({ role: 'viewer', workspace_ids: [workspace.id] }))) })
    render(<MembersRoute params={{}} client={client} />)
    const dialog = await inviteDialog()
    fireEvent.click(dialog.getByRole('checkbox', { name: 'main-repo' }))
    invite(dialog, 'octocat')

    const done = within(await screen.findByRole('dialog', { name: '@octocat is invited' }))
    expect(done.getByText('Viewer')).toBeDefined()
    expect(done.getByText('main-repo')).toBeDefined()
  })

  it('describes each role in one line', async () => {
    seed()
    render(<MembersRoute params={{}} client={fakeApi()} />)
    const dialog = await inviteDialog()

    expect(within(dialog.getByRole('radiogroup', { name: 'Role' })).getAllByRole('radio').map((r) => r.textContent)).toEqual([
      'ViewerCan watch sessions.',
      'CollaboratorCan launch and steer sessions.',
      'AdminCan create workspaces and manage the ones they own.',
      'Super adminCan manage every workspace, member and server setting.',
    ])
    expect(dialog.getByRole('radio', { name: /^Collaborator/ }).getAttribute('aria-checked')).toBe('true')
  })

  it('starts another invitation with the same role and workspaces', async () => {
    seed()
    const client = fakeApi({ memberInvitationCreate: vi.fn(async () => result(invitation({ role: 'viewer' }))) })
    render(<MembersRoute params={{}} client={client} />)
    const dialog = await inviteDialog()
    fireEvent.click(dialog.getByRole('radio', { name: /^Viewer/ }))
    fireEvent.click(dialog.getByRole('checkbox', { name: 'main-repo' }))
    invite(dialog, 'octocat')

    fireEvent.click(within(await screen.findByRole('dialog', { name: '@octocat is invited' })).getByRole('button', { name: 'Invite another' }))

    const next = within(await screen.findByRole('dialog', { name: 'Invite a member' }))
    expect((next.getByLabelText('GitHub username') as HTMLInputElement).value).toBe('')
    expect(next.getByRole('radio', { name: /^Viewer/ }).getAttribute('aria-checked')).toBe('true')
    expect(next.getByRole('checkbox', { name: 'main-repo' }).getAttribute('aria-checked')).toBe('true')
  })

  it('lists a new invitation as creating and labels Create invite until the server answers, then the server row and its link', async () => {
    seed()
    let answer: (created: InvitationResult) => void = () => {}
    const client = fakeApi({ memberInvitationCreate: vi.fn(() => new Promise<InvitationResult>((resolve) => (answer = resolve))) })
    render(<MembersRoute params={{}} client={client} />)
    const dialog = await inviteDialog()

    invite(dialog, 'octocat')

    expect(dialog.getByRole('button', { name: 'Creating…' }).hasAttribute('disabled')).toBe(true)
    const invitations = await section()
    expect(invitations.getByText('@octocat').closest('li')!.textContent).toContain('invited by you / Creating…Collaborator')
    expect(invitations.queryByRole('button', { name: /^Revoke invitation/, hidden: true })).toBeNull()
    await act(async () => answer(result(invitation())))
    expect(invitations.getAllByText('@octocat')).toHaveLength(1)
    expect(invitations.queryByText(/Creating…/)).toBeNull()
    expect(invitations.getByRole('button', { name: 'Revoke invitation for @octocat', hidden: true })).toBeDefined()
    expect((within(screen.getByRole('dialog', { name: '@octocat is invited' })).getByLabelText('Invite link') as HTMLInputElement).value).toBe(joinLink)
  })

  it('offers the link in a toast when the dialog was closed before the server answered', async () => {
    seed()
    let answer: (created: InvitationResult) => void = () => {}
    const client = fakeApi({ memberInvitationCreate: vi.fn(() => new Promise<InvitationResult>((resolve) => (answer = resolve))) })
    const success = vi.spyOn(toast, 'success')
    try {
      render(<MembersRoute params={{}} client={client} />)
      const dialog = await inviteDialog()
      invite(dialog, 'octocat')
      fireEvent.click(dialog.getByRole('button', { name: 'Cancel' }))
      await waitFor(() => expect(screen.queryByRole('dialog', { name: 'Invite a member' })).toBeNull())

      await act(async () => answer(result(invitation())))
      expect(success).toHaveBeenLastCalledWith('Invited @octocat', expect.objectContaining({ action: expect.objectContaining({ label: 'Show link' }) }))
      const [, options] = success.mock.lastCall as unknown as [string, { action: { onClick: () => void } }]
      act(() => options.action.onClick())
      const reopened = within(await screen.findByRole('dialog', { name: '@octocat is invited' }))
      expect((reopened.getByLabelText('Invite link') as HTMLInputElement).value).toBe(joinLink)
    } finally {
      success.mockRestore()
    }
  })

  it('takes a refused invitation back and shows the server error word for word with what was typed', async () => {
    seed()
    const client = fakeApi({
      memberInvitationCreate: vi.fn(() => Promise.reject(new ApiError(200, `member.invitation.create: ${directoryFull}`, -32003))),
    })
    render(<MembersRoute params={{}} client={client} />)
    const dialog = await inviteDialog()

    invite(dialog, 'octocat')

    const reopened = within(await screen.findByRole('dialog', { name: 'Invite a member' }))
    expect((await reopened.findByRole('alert')).textContent).toBe(`${heading} ${directoryFull}`)
    expect((reopened.getByLabelText('GitHub username') as HTMLInputElement).value).toBe('octocat')
    expect(screen.queryByRole('region', { name: 'Invitations' })).toBeNull()
    expect(client.memberInvitationCreate).toHaveBeenCalledWith({ login: 'octocat', role: 'collaborator' })
  })

  it('dismisses an invitation\'s failure toast once the signed-in member changes, and its Reopen does nothing', async () => {
    seed()
    useStore.setState({ identityKey: 'alice' })
    let refuse: (cause: Error) => void = () => {}
    const client = fakeApi({ memberInvitationCreate: vi.fn(() => new Promise<InvitationResult>((_, reject) => (refuse = reject))) })
    const error = vi.spyOn(toast, 'error')
    const dismiss = vi.spyOn(toast, 'dismiss')
    try {
      render(<MembersRoute params={{}} client={client} />)
      const first = await inviteDialog()
      invite(first, 'octocat')
      fireEvent.click(first.getByRole('button', { name: 'Cancel' }))
      await waitFor(() => expect(screen.queryByRole('dialog', { name: 'Invite a member' })).toBeNull())
      await inviteDialog()
      await act(async () => refuse(new ApiError(200, 'member.invitation.create: octocat is already a member of this server', -32003)))
      expect(error).toHaveBeenLastCalledWith('octocat is already a member of this server', expect.objectContaining({ cancel: expect.objectContaining({ label: 'Reopen' }) }))
      const [, options] = error.mock.lastCall as unknown as [string, { cancel: { onClick: () => void } }]
      const shown = error.mock.results.at(-1)?.value

      act(() => useStore.setState({ identityKey: 'bob' }))
      expect(dismiss).toHaveBeenCalledWith(shown)
      act(() => options.cancel.onClick())
      expect(within(screen.getByRole('dialog', { name: 'Invite a member' })).queryByRole('alert')).toBeNull()
    } finally {
      error.mockRestore()
      dismiss.mockRestore()
    }
  })

  it('keeps an unanswered invitation listed as waiting, says so on Create invite, then swaps in the server row', async () => {
    seed()
    let answer: (created: InvitationResult) => void = () => {}
    const client = fakeApi({ memberInvitationCreate: vi.fn(() => new Promise<InvitationResult>((resolve) => (answer = resolve))) })
    render(<MembersRoute params={{}} client={client} />)
    const dialog = await inviteDialog()
    fireEvent.change(dialog.getByLabelText('GitHub username'), { target: { value: 'octocat' } })
    vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout'] })
    try {
      fireEvent.click(dialog.getByRole('button', { name: 'Create invite' }))
      act(() => vi.advanceTimersByTime(optimisticDeadlineMs))
      await act(async () => {})
    } finally {
      vi.useRealTimers()
    }

    expect(dialog.getByRole('button', { name: 'Still waiting for the server…' })).toBeDefined()
    const invitations = await section()
    expect(invitations.getByText('@octocat').closest('li')!.textContent).toContain('Still waiting for the server…')
    await act(async () => answer(result(invitation())))
    expect(invitations.getByRole('button', { name: 'Revoke invitation for @octocat', hidden: true })).toBeDefined()
    expect(client.memberInvitationCreate).toHaveBeenCalledTimes(1)
  })

  it('drops an invitation refused after the deadline and shows the error in the dialog', async () => {
    seed()
    let refuse: (cause: Error) => void = () => {}
    const client = fakeApi({ memberInvitationCreate: vi.fn(() => new Promise<InvitationResult>((_, reject) => (refuse = reject))) })
    render(<MembersRoute params={{}} client={client} />)
    const dialog = await inviteDialog()
    fireEvent.change(dialog.getByLabelText('GitHub username'), { target: { value: 'octocat' } })
    vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout'] })
    try {
      fireEvent.click(dialog.getByRole('button', { name: 'Create invite' }))
      act(() => vi.advanceTimersByTime(optimisticDeadlineMs))
      await act(async () => {})
    } finally {
      vi.useRealTimers()
    }
    await act(async () => refuse(new ApiError(200, 'member.invitation.create: octocat is already a member', -32003)))

    const reopened = within(await screen.findByRole('dialog', { name: 'Invite a member' }))
    expect(reopened.getByRole('alert').textContent).toBe(`${heading} octocat is already a member`)
    expect((reopened.getByLabelText('GitHub username') as HTMLInputElement).value).toBe('octocat')
    expect(screen.queryByRole('region', { name: 'Invitations' })).toBeNull()
  })

  it('re-reads the list after a create got no answer, then drops the row and shows the error with a warning', async () => {
    seed()
    const client = fakeApi({ memberInvitationCreate: vi.fn(() => Promise.reject(new TypeError('Failed to fetch'))) })
    render(<MembersRoute params={{}} client={client} />)
    const dialog = await inviteDialog()
    invite(dialog, 'octocat')

    const reopened = within(await screen.findByRole('dialog', { name: 'Invite a member' }))
    expect((await reopened.findByRole('alert')).textContent).toBe(`${heading} Failed to fetch The invitation may have been created; check Invitations before you invite again.`)
    expect((reopened.getByLabelText('GitHub username') as HTMLInputElement).value).toBe('octocat')
    expect(client.memberInvitationList).toHaveBeenCalledTimes(2)
    expect(screen.queryByRole('region', { name: 'Invitations' })).toBeNull()
  })

  it('keeps an invitation the server holds after a create got no answer, and says its link is lost', async () => {
    seed()
    const client = fakeApi({
      memberInvitationList: vi.fn().mockResolvedValueOnce([]).mockResolvedValue([invitation()]),
      memberInvitationCreate: vi.fn(() => Promise.reject(new TypeError('Failed to fetch'))),
    })
    render(<MembersRoute params={{}} client={client} />)
    await vi.waitFor(() => expect(client.memberInvitationList).toHaveBeenCalledTimes(1))
    const dialog = await inviteDialog()
    invite(dialog, 'octocat')

    expect((await dialog.findByRole('alert')).textContent).toBe(
      `${heading} Failed to fetch The server created the invitation, but its link came only in the answer that was lost; revoke it and invite again.`,
    )
    expect((await section()).getByRole('button', { name: 'Revoke invitation for @octocat', hidden: true })).toBeDefined()
  })

  it('leaves an invitation answered after the signed-in identity changed out of the new list', async () => {
    seed()
    useStore.setState({ identityKey: 'alice' })
    let answer: (created: InvitationResult) => void = () => {}
    const client = fakeApi({ memberInvitationCreate: vi.fn(() => new Promise<InvitationResult>((resolve) => (answer = resolve))) })
    render(<MembersRoute params={{}} client={client} />)
    const dialog = await inviteDialog()
    invite(dialog, 'octocat')
    act(() => useStore.setState({ identityKey: 'bob', invitations: null }))
    await act(async () => answer(result(invitation())))

    expect(useStore.getState().invitations).toBeNull()
  })

  it('keeps an invitation created while the first list read was pending, with its link', async () => {
    seed()
    let list: (invitations: Invitation[]) => void = () => {}
    const client = fakeApi({
      memberInvitationList: vi.fn(() => new Promise<Invitation[]>((resolve) => (list = resolve))),
      memberInvitationCreate: vi.fn(async () => result(invitation())),
    })
    render(<MembersRoute params={{}} client={client} />)
    const dialog = await inviteDialog()
    invite(dialog, 'octocat')
    const invitations = await section()
    await invitations.findByRole('button', { name: 'Revoke invitation for @octocat', hidden: true })

    await act(async () => list([invitation({ id: 'inv_dev', login: undefined, email: 'dev@example.com' })]))
    expect(invitations.getByText('@octocat')).toBeDefined()
    expect(invitations.getByText('dev@example.com')).toBeDefined()
    expect(invitations.getByRole('button', { name: 'Copy link for @octocat', hidden: true })).toBeDefined()
  })

  it('makes a new link by inviting the same account again and revoking the old invitation', async () => {
    seed()
    const old = invitation({ workspace_ids: [workspace.id], role: 'viewer' })
    const fresh = invitation({ id: 'inv_fresh', workspace_ids: [workspace.id], role: 'viewer' })
    const client = fakeApi({
      memberInvitationList: vi.fn(async () => [old]),
      memberInvitationCreate: vi.fn(async () => result(fresh, `${joinLink}2`)),
      memberInvitationRevoke: vi.fn(async () => ({})),
    })
    render(<MembersRoute params={{}} client={client} />)

    fireEvent.click(await (await section()).findByRole('button', { name: 'New link for @octocat' }))

    const done = within(await screen.findByRole('dialog', { name: '@octocat is invited' }))
    expect((done.getByLabelText('Invite link') as HTMLInputElement).value).toBe(`${joinLink}2`)
    expect(client.memberInvitationCreate).toHaveBeenCalledWith({ login: 'octocat', role: 'viewer', workspace_ids: [workspace.id] })
    await vi.waitFor(() => expect(client.memberInvitationRevoke).toHaveBeenCalledWith('inv_octocat'))
    await waitFor(() => expect(useStore.getState().invitations?.map((i) => i.id)).toEqual(['inv_fresh']))
  })

  it('moves focus to the new row’s Copy link when the new link’s dialog closes, since the old row is gone', async () => {
    seed()
    const client = fakeApi({
      memberInvitationList: vi.fn(async () => [invitation()]),
      memberInvitationCreate: vi.fn(async () => result(invitation({ id: 'inv_fresh' }), `${joinLink}2`)),
      memberInvitationRevoke: vi.fn(async () => ({})),
    })
    render(<MembersRoute params={{}} client={client} />)

    const copy = await (await section()).findByRole('button', { name: 'New link for @octocat' })
    copy.focus()
    fireEvent.click(copy)
    const done = within(await screen.findByRole('dialog', { name: '@octocat is invited' }))
    await waitFor(() => expect(useStore.getState().invitations?.map((i) => i.id)).toEqual(['inv_fresh']))
    fireEvent.click(done.getByRole('button', { name: 'Done' }))

    await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull())
    await waitFor(() => expect(document.activeElement).toBe(screen.getByRole('button', { name: 'Copy link for @octocat' })))
    expect(copy.isConnected).toBe(false)
  })

  it('sends a refused new link again from the dialog, and still revokes the old invitation', async () => {
    seed()
    const old = invitation({ role: 'viewer' })
    const client = fakeApi({
      memberInvitationList: vi.fn(async () => [old]),
      memberInvitationCreate: vi.fn()
        .mockRejectedValueOnce(new ApiError(200, `member.invitation.create: ${directoryFull}`, -32003))
        .mockResolvedValueOnce(result(invitation({ id: 'inv_fresh', role: 'viewer' }), `${joinLink}2`)),
      memberInvitationRevoke: vi.fn(async () => ({})),
    })
    render(<MembersRoute params={{}} client={client} />)

    fireEvent.click(await (await section()).findByRole('button', { name: 'New link for @octocat' }))
    const dialog = within(await screen.findByRole('dialog', { name: 'Invite a member' }))
    expect((await dialog.findByRole('alert')).textContent).toBe(`${heading} ${directoryFull}`)
    expect(dialog.getByText(/^@octocat already has an invitation/)).toBeDefined()
    fireEvent.click(dialog.getByRole('button', { name: 'Copy a new link' }))

    expect(await screen.findByRole('dialog', { name: '@octocat is invited' })).toBeDefined()
    await vi.waitFor(() => expect(client.memberInvitationRevoke).toHaveBeenCalledWith('inv_octocat'))
  })

  it('makes a new link, not a second invitation, for a username that already has one', async () => {
    seed()
    const old = invitation({ workspace_ids: [workspace.id], role: 'viewer' })
    const client = fakeApi({
      memberInvitationList: vi.fn(async () => [old]),
      memberInvitationCreate: vi.fn(async () => result(invitation({ id: 'inv_fresh', workspace_ids: [workspace.id], role: 'viewer' }), `${joinLink}2`)),
      memberInvitationRevoke: vi.fn(async () => ({})),
    })
    render(<MembersRoute params={{}} client={client} />)
    await (await section()).findByText('@octocat')
    const dialog = await inviteDialog()

    fireEvent.change(dialog.getByLabelText('GitHub username'), { target: { value: 'OctoCat' } })
    expect(dialog.getByText(/^@octocat already has an invitation/)).toBeDefined()
    expect((dialog.getByRole('button', { name: 'Create invite' }) as HTMLButtonElement).disabled).toBe(true)
    fireEvent.submit(dialog.getByRole('form', { name: 'Invite a member' }))
    expect(client.memberInvitationCreate).not.toHaveBeenCalled()
    fireEvent.click(dialog.getByRole('button', { name: 'Copy a new link' }))

    const done = within(await screen.findByRole('dialog', { name: '@octocat is invited' }))
    expect((done.getByLabelText('Invite link') as HTMLInputElement).value).toBe(`${joinLink}2`)
    expect(client.memberInvitationCreate).toHaveBeenCalledTimes(1)
    expect(client.memberInvitationCreate).toHaveBeenCalledWith({ login: 'octocat', role: 'viewer', workspace_ids: [workspace.id] })
    await vi.waitFor(() => expect(client.memberInvitationRevoke).toHaveBeenCalledWith('inv_octocat'))
  })

  it('keeps the old invitation when a refused new link is changed to invite someone else', async () => {
    seed()
    const client = fakeApi({
      memberInvitationList: vi.fn(async () => [invitation()]),
      memberInvitationCreate: vi.fn()
        .mockRejectedValueOnce(new ApiError(200, `member.invitation.create: ${directoryFull}`, -32003))
        .mockResolvedValueOnce(result(invitation({ id: 'inv_dana', login: 'dana' }))),
      memberInvitationRevoke: vi.fn(async () => ({})),
    })
    render(<MembersRoute params={{}} client={client} />)

    fireEvent.click(await (await section()).findByRole('button', { name: 'New link for @octocat' }))
    const dialog = within(await screen.findByRole('dialog', { name: 'Invite a member' }))
    await dialog.findByRole('alert')
    invite(dialog, 'dana')

    expect(await screen.findByRole('dialog', { name: '@dana is invited' })).toBeDefined()
    expect(client.memberInvitationRevoke).not.toHaveBeenCalled()
  })

  it('keeps a pending create and a pending revoke across a remount whose list read predates both', async () => {
    seed()
    const client = fakeApi({
      memberInvitationList: vi.fn(async () => [invitation({ id: 'inv_dev', login: undefined, email: 'dev@example.com' })]),
      memberInvitationCreate: vi.fn(() => new Promise<InvitationResult>(() => {})),
      memberInvitationRevoke: vi.fn(() => new Promise(() => {})),
    })
    const view = render(<MembersRoute params={{}} client={client} />)
    let invitations = await section()
    fireEvent.click(await invitations.findByRole('button', { name: 'Revoke invitation for dev@example.com' }))
    fireEvent.click(within(await screen.findByRole('alertdialog')).getByRole('button', { name: 'Revoke' }))
    await vi.waitFor(() => expect(client.memberInvitationRevoke).toHaveBeenCalledWith('inv_dev'))
    const dialog = await inviteDialog()
    invite(dialog, 'octocat')

    view.unmount()
    render(<MembersRoute params={{}} client={client} />)
    invitations = await section()
    await vi.waitFor(() => expect(client.memberInvitationList).toHaveBeenCalledTimes(2))
    await act(async () => {})
    expect(invitations.getByText('@octocat').closest('li')!.textContent).toContain('Creating…')
    expect(invitations.queryByText('dev@example.com')).toBeNull()
  })

  it('keeps a revoked row out of a list read sent after the revoke started and answered after it succeeded', async () => {
    seed()
    const revoke = Promise.withResolvers<unknown>()
    const read = Promise.withResolvers<Invitation[]>()
    const client = fakeApi({
      memberInvitationList: vi.fn().mockResolvedValueOnce([invitation()]).mockReturnValueOnce(read.promise),
      memberInvitationRevoke: vi.fn(() => revoke.promise),
    })
    const view = render(<MembersRoute params={{}} client={client} />)
    const invitations = await section()
    fireEvent.click(await invitations.findByRole('button', { name: 'Revoke invitation for @octocat' }))
    fireEvent.click(within(await screen.findByRole('alertdialog')).getByRole('button', { name: 'Revoke' }))
    await vi.waitFor(() => expect(client.memberInvitationRevoke).toHaveBeenCalledWith('inv_octocat'))

    view.unmount()
    render(<MembersRoute params={{}} client={client} />)
    await vi.waitFor(() => expect(client.memberInvitationList).toHaveBeenCalledTimes(2))
    await act(async () => revoke.resolve({}))
    await act(async () => read.resolve([invitation()]))

    expect(screen.queryByText('@octocat')).toBeNull()
  })

  it('confirms a revoke, saying what stops working, then removes the row before the server answers', async () => {
    seed()
    const client = fakeApi({
      memberInvitationList: vi.fn(async () => [invitation(), invitation({ id: 'inv_dev', login: undefined, email: 'dev@example.com' })]),
      memberInvitationRevoke: vi.fn(() => new Promise(() => {})),
    })
    render(<MembersRoute params={{}} client={client} />)
    const invitations = await section()

    fireEvent.click(await invitations.findByRole('button', { name: 'Revoke invitation for @octocat' }))
    const dialog = within(await screen.findByRole('alertdialog'))
    expect(dialog.getByText('@octocat can no longer join this server.')).toBeDefined()
    expect(client.memberInvitationRevoke).not.toHaveBeenCalled()

    fireEvent.click(dialog.getByRole('button', { name: 'Revoke' }))
    await vi.waitFor(() => expect(client.memberInvitationRevoke).toHaveBeenCalledWith('inv_octocat'))
    expect(invitations.queryByText('@octocat')).toBeNull()
    await waitFor(() => expect(screen.queryByRole('alertdialog')).toBeNull())
  })

  it('puts a refused revoke back in the list and shows the error', async () => {
    seed()
    const client = fakeApi({
      memberInvitationList: vi.fn(async () => [invitation()]),
      memberInvitationRevoke: vi.fn().mockRejectedValue(new ApiError(403, 'member.invitation.revoke: only its creator or an admin may revoke it', -32001)),
    })
    render(<MembersRoute params={{}} client={client} />)
    const invitations = await section()

    fireEvent.click(await invitations.findByRole('button', { name: 'Revoke invitation for @octocat' }))
    fireEvent.click(within(await screen.findByRole('alertdialog')).getByRole('button', { name: 'Revoke' }))

    const back = await section()
    expect((await back.findByRole('alert')).textContent).toBe('only its creator or an admin may revoke it')
    expect(back.getByText('@octocat')).toBeDefined()
  })

  it('puts back an invitation whose first revoke is refused as not found and shows the error', async () => {
    seed()
    const client = fakeApi({
      memberInvitationList: vi.fn(async () => [invitation()]),
      memberInvitationRevoke: vi.fn().mockRejectedValue(new ApiError(200, 'member.invitation.revoke: invitation not found', codeNotFound)),
    })
    render(<MembersRoute params={{}} client={client} />)
    const invitations = await section()

    fireEvent.click(await invitations.findByRole('button', { name: 'Revoke invitation for @octocat' }))
    fireEvent.click(within(await screen.findByRole('alertdialog')).getByRole('button', { name: 'Revoke' }))

    const back = await section()
    expect((await back.findByRole('alert')).textContent).toBe('invitation not found')
    expect(back.getByText('@octocat')).toBeDefined()
  })

  it('retries an unanswered revoke and reads a not-found answer as revoked', async () => {
    seed()
    const client = fakeApi({
      memberInvitationList: vi.fn(async () => [invitation()]),
      memberInvitationRevoke: vi.fn()
        .mockReturnValueOnce(new Promise(() => {}))
        .mockRejectedValueOnce(new ApiError(200, 'member.invitation.revoke: invitation not found', codeNotFound)),
    })
    render(<MembersRoute params={{}} client={client} />)
    const invitations = await section()
    fireEvent.click(await invitations.findByRole('button', { name: 'Revoke invitation for @octocat' }))
    const dialog = within(await screen.findByRole('alertdialog'))
    vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout'] })
    try {
      fireEvent.click(dialog.getByRole('button', { name: 'Revoke' }))
      await act(async () => {})
      act(() => vi.advanceTimersByTime(optimisticDeadlineMs))
      await act(async () => {})
    } finally {
      vi.useRealTimers()
    }

    const back = await section()
    expect(back.getByRole('alert').textContent).toContain('The server did not answer in 5 seconds.')
    expect(back.getByText('@octocat')).toBeDefined()
    fireEvent.click(back.getByRole('button', { name: 'Retry' }))

    await waitFor(() => expect(screen.queryByRole('region', { name: 'Invitations' })).toBeNull())
    expect(client.memberInvitationRevoke).toHaveBeenCalledTimes(2)
  })

  it('drops a revoke refused late once its retry was answered', async () => {
    seed()
    let refuse: (cause: Error) => void = () => {}
    const client = fakeApi({
      memberInvitationList: vi.fn(async () => [invitation()]),
      memberInvitationRevoke: vi.fn()
        .mockReturnValueOnce(new Promise((_, reject) => (refuse = reject)))
        .mockResolvedValueOnce({}),
    })
    render(<MembersRoute params={{}} client={client} />)
    const invitations = await section()
    fireEvent.click(await invitations.findByRole('button', { name: 'Revoke invitation for @octocat' }))
    const dialog = within(await screen.findByRole('alertdialog'))
    vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout'] })
    try {
      fireEvent.click(dialog.getByRole('button', { name: 'Revoke' }))
      await act(async () => {})
      act(() => vi.advanceTimersByTime(optimisticDeadlineMs))
      await act(async () => {})
    } finally {
      vi.useRealTimers()
    }
    // The section is drawn anew once the row is gone and only the failure is left.
    fireEvent.click((await section()).getByRole('button', { name: 'Retry' }))
    await waitFor(() => expect(screen.queryByText('@octocat')).toBeNull())
    await act(async () => refuse(new ApiError(403, 'member.invitation.revoke: only its creator or an admin may revoke it', -32001)))

    expect(screen.queryByRole('alert')).toBeNull()
  })

  it('removes a revoked invitation again when the server answers after the deadline', async () => {
    seed()
    let answer: () => void = () => {}
    const client = fakeApi({
      memberInvitationList: vi.fn(async () => [invitation()]),
      memberInvitationRevoke: vi.fn(() => new Promise<unknown>((resolve) => (answer = () => resolve({})))),
    })
    render(<MembersRoute params={{}} client={client} />)
    const invitations = await section()
    fireEvent.click(await invitations.findByRole('button', { name: 'Revoke invitation for @octocat' }))
    const dialog = within(await screen.findByRole('alertdialog'))
    vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout'] })
    try {
      fireEvent.click(dialog.getByRole('button', { name: 'Revoke' }))
      await act(async () => {})
      act(() => vi.advanceTimersByTime(optimisticDeadlineMs))
      await act(async () => {})
    } finally {
      vi.useRealTimers()
    }
    expect((await section()).getByText('@octocat')).toBeDefined()

    await act(async () => answer())
    expect(screen.queryByText('@octocat')).toBeNull()
    expect(screen.queryByRole('alert')).toBeNull()
  })
})

describe('a server that cannot invite yet', () => {
  const edge = (over: Partial<ServerEdge>): ServerEdge => ({ edge_url: 'https://edge.example', server_id: 'wqc4lsjvzdzrwq3k5dabdtajwj', owner: { provider: 'github', login: 'alice-gh' }, connected: true, claimed: true, ...over })

  it('says how to turn GitHub sign-in on instead of offering a form', async () => {
    seed()
    const client = fakeApi({ serverEdge: vi.fn(async () => edge({ edge_url: '', owner: null, connected: false, claimed: false })) })
    render(<MembersRoute params={{}} client={client} />)
    await vi.waitFor(() => expect(useStore.getState().edge?.edge_url).toBe(''))
    const dialog = await inviteDialog()

    expect(dialog.getByText('Teammates sign in with GitHub, and GitHub sign-in is off on this server.')).toBeDefined()
    expect(dialog.getByText('sudo cloudfield-server config set edge-url https://edge.cloudfield.ai').className).toContain('whitespace-pre-wrap')
    expect(dialog.queryByLabelText('GitHub username')).toBeNull()
  })

  it('sends a super admin to Remote access while no GitHub account is connected', async () => {
    seed()
    const client = fakeApi({ serverEdge: vi.fn(async () => edge({ owner: null, claimed: false })) })
    render(<MembersRoute params={{}} client={client} />)
    await vi.waitFor(() => expect(useStore.getState().edge?.claimed).toBe(false))
    const dialog = await inviteDialog()

    expect(dialog.getByText('Connect your GitHub account in Settings > Remote access, then invite.')).toBeDefined()
    fireEvent.click(dialog.getByRole('button', { name: 'Open Remote access' }))
    expect(useStore.getState().route).toEqual({ name: 'settings', params: { section: 'edge' } })
  })

  it('tells an admin a super admin connects it first', async () => {
    seed({ ...alice, role: 'admin' })
    useStore.setState({ workspaces: { [workspace.id]: { ...workspace, role: 'admin' } } })
    const client = fakeApi({ serverEdge: vi.fn(async () => edge({ owner: null, claimed: false })) })
    render(<MembersRoute params={{}} client={client} />)
    await vi.waitFor(() => expect(useStore.getState().edge?.claimed).toBe(false))
    const dialog = await inviteDialog()

    expect(dialog.getByText('A super admin connects their GitHub account in Settings > Remote access first.')).toBeDefined()
    expect(dialog.queryByRole('button', { name: 'Open Remote access' })).toBeNull()
  })

  it('offers the form once the server is connected', async () => {
    seed()
    const client = fakeApi({ serverEdge: vi.fn(async () => edge({})) })
    render(<MembersRoute params={{}} client={client} />)
    await vi.waitFor(() => expect(useStore.getState().edge?.claimed).toBe(true))
    const dialog = await inviteDialog()

    expect(dialog.getByLabelText('GitHub username')).toBeDefined()
  })
})
