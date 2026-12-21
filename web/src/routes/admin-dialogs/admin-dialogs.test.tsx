import { act, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { BudgetDialog, WorkspaceSettingsDialog } from '@/routes/admin-dialogs'
import { useStore } from '@/store'
import { budget, fakeApi, workspace } from '@/test/fixtures'
import { pickOption } from '@/test/select'

function seed() {
  useStore.setState({
    workspaces: { [workspace.id]: workspace },
    activeWorkspace: workspace.id,
  })
}

describe('workspace settings dialog', () => {
  it('saves settings with the wire steer_others value', async () => {
    const client = fakeApi({
      workspaceSettings: vi.fn(async () => ({
        ...workspace,
        steer_others: 'admins_only',
      })),
    })
    seed()
    render(
      <WorkspaceSettingsDialog
        workspaceID={workspace.id}
        client={client}
        onClose={() => {}}
      />,
    )

    const dialog = within(await screen.findByRole('dialog'))
    await pickOption(dialog.getByLabelText(/Who may message/), 'Admins only')
    fireEvent.click(dialog.getByRole('button', { name: 'Save' }))

    expect(client.workspaceSettings).toHaveBeenCalledWith({
      workspace_id: workspace.id,
      steer_others: 'admins_only',
    })
    // The updated workspace lands back in the store.
    await waitFor(() => {
      expect(useStore.getState().workspaces[workspace.id].steer_others).toBe(
        'admins_only',
      )
    })
  })

  // The branch runs fork from is what the steering policy governs, so the
  // dialog shows it beside the policy rather than making the reader guess.
  it('shows the workspace base branch as read-only context', async () => {
    seed()
    render(
      <WorkspaceSettingsDialog
        workspaceID={workspace.id}
        client={fakeApi()}
        onClose={() => {}}
      />,
    )

    const dialog = within(await screen.findByRole('dialog'))
    expect(dialog.getByText(workspace.base_branch)).toBeDefined()
  })
})

describe('workspace settings questions checkbox', () => {
  const withQuestions = { ...workspace, questions: true }

  function open(client = fakeApi(), record: typeof workspace = withQuestions) {
    useStore.setState({ workspaces: { [record.id]: record }, activeWorkspace: record.id })
    render(<WorkspaceSettingsDialog workspaceID={record.id} client={client} onClose={() => {}} />)
    return screen.findByRole('dialog').then(within)
  }

  it('shows the on line beside the checkbox', async () => {
    const dialog = await open()
    expect(dialog.getByRole('checkbox', { name: 'Questions' }).getAttribute('aria-checked')).toBe('true')
    expect(dialog.getByText(/take the default at its deadline if nobody answers\. Off: they report that they need input and wait\./)).toBeDefined()
    expect(
      dialog.getByText((_, el) => el?.id === 'workspace-questions-help' && el.textContent === 'Questions is on. Turn it off here or with cloudfield workspace settings --questions off.'),
    ).toBeDefined()
  })

  it('sends questions false after the checkbox is cleared', async () => {
    const client = fakeApi({ workspaceSettings: vi.fn(async () => ({ ...withQuestions, questions: false })) })
    const dialog = await open(client)
    fireEvent.click(dialog.getByRole('checkbox', { name: 'Questions' }))
    expect(dialog.getByText(/Questions is off\./)).toBeDefined()
    fireEvent.click(dialog.getByRole('button', { name: 'Save' }))
    await waitFor(() => expect(client.workspaceSettings).toHaveBeenCalled())
    // No steer_others: the server takes a call with it as a steering change and revokes control of live runs.
    expect(client.workspaceSettings).toHaveBeenCalledWith({
      workspace_id: workspace.id,
      questions: false,
    })
  })

  it('sends no questions key when only steering changed', async () => {
    const client = fakeApi({ workspaceSettings: vi.fn(async () => withQuestions) })
    const dialog = await open(client)
    await pickOption(dialog.getByLabelText(/Who may message/), 'Admins only')
    fireEvent.click(dialog.getByRole('button', { name: 'Save' }))
    await waitFor(() => expect(client.workspaceSettings).toHaveBeenCalled())
    expect(client.workspaceSettings).toHaveBeenCalledWith({
      workspace_id: workspace.id,
      steer_others: 'admins_only',
    })
  })

  it('saves nothing when no setting changed', async () => {
    const onClose = vi.fn()
    const client = fakeApi({ workspaceSettings: vi.fn(async () => withQuestions) })
    useStore.setState({ workspaces: { [withQuestions.id]: withQuestions }, activeWorkspace: withQuestions.id })
    render(<WorkspaceSettingsDialog workspaceID={withQuestions.id} client={client} onClose={onClose} />)
    const dialog = within(await screen.findByRole('dialog'))
    fireEvent.click(dialog.getByRole('button', { name: 'Save' }))
    await waitFor(() => expect(onClose).toHaveBeenCalled())
    expect(client.workspaceSettings).not.toHaveBeenCalled()
  })

  it('does not re-send questions another dashboard turned off while open', async () => {
    const client = fakeApi({ workspaceSettings: vi.fn(async () => ({ ...withQuestions, questions: false })) })
    const dialog = await open(client)
    act(() => useStore.getState().upsertWorkspace({ ...withQuestions, questions: false }))
    await pickOption(dialog.getByLabelText(/Who may message/), 'Admins only')
    fireEvent.click(dialog.getByRole('button', { name: 'Save' }))
    await waitFor(() => expect(client.workspaceSettings).toHaveBeenCalled())
    expect(client.workspaceSettings).toHaveBeenCalledWith({
      workspace_id: workspace.id,
      steer_others: 'admins_only',
    })
  })

  it('has no checkbox when the workspace lacks questions', async () => {
    const dialog = await open(fakeApi(), workspace)
    expect(dialog.queryByRole('checkbox')).toBeNull()
  })
})

describe('workspace settings branch prefix', () => {
  const withPrefix = { ...workspace, branch_prefix: 'cloudfield/' }

  function open(client = fakeApi(), record: typeof workspace = withPrefix) {
    useStore.setState({ workspaces: { [record.id]: record }, activeWorkspace: record.id })
    render(<WorkspaceSettingsDialog workspaceID={record.id} client={client} onClose={() => {}} />)
    return screen.findByRole('dialog').then(within)
  }

  it('shows the prefix, an example name and what it does', async () => {
    const dialog = await open()
    const field = dialog.getByLabelText('Session branch prefix') as HTMLInputElement
    expect(field.value).toBe('cloudfield/')
    // Inline, so the example stays one line as the prefix gains or loses its ending and the dialog does not resize.
    expect(dialog.getByText('cloudfield/fix-login-redirect').className).not.toMatch(/\bblock\b/)
    fireEvent.change(field, { target: { value: 'team/' } })
    expect(dialog.getByText('team/fix-login-redirect')).toBeDefined()
    expect(
      dialog.getByText((_, el) => el?.id === 'workspace-branch-prefix-help' && el.textContent === "Put in front of each new session's branch name. Must end in / or -. Leave empty for no prefix. Applies to names made after you save."),
    ).toBeDefined()
    fireEvent.change(field, { target: { value: 'team' } })
    expect(dialog.getByText((_, el) => el?.id === 'workspace-branch-prefix-example' && el.textContent === 'Add / or - at the end, for example team/.')).toBeDefined()
    fireEvent.change(field, { target: { value: '' } })
    expect(field.placeholder).toBe('No prefix')
    expect(dialog.getByText('fix-login-redirect')).toBeDefined()
  })

  it.each(['team/', ''])('sends branch_prefix %j alone', async (value) => {
    const client = fakeApi({ workspaceSettings: vi.fn(async () => ({ ...withPrefix, branch_prefix: value })) })
    const dialog = await open(client)
    fireEvent.change(dialog.getByLabelText('Session branch prefix'), { target: { value } })
    fireEvent.click(dialog.getByRole('button', { name: 'Save' }))
    await waitFor(() => expect(useStore.getState().workspaces[workspace.id].branch_prefix).toBe(value))
    expect(client.workspaceSettings).toHaveBeenCalledWith({ workspace_id: workspace.id, branch_prefix: value })
  })

  it('shows a prefix refusal at the field, focused and marked invalid, and stays open', async () => {
    const refusal = 'workspace.settings: invalid session branch prefix "team": it must end in / or -'
    const onClose = vi.fn()
    const client = fakeApi({ workspaceSettings: vi.fn(async () => { throw new Error(refusal) }) })
    useStore.setState({ workspaces: { [withPrefix.id]: withPrefix }, activeWorkspace: withPrefix.id })
    render(<WorkspaceSettingsDialog workspaceID={withPrefix.id} client={client} onClose={onClose} />)
    const dialog = within(await screen.findByRole('dialog'))
    const field = dialog.getByLabelText('Session branch prefix')
    fireEvent.change(field, { target: { value: 'team' } })
    fireEvent.click(dialog.getByRole('button', { name: 'Save' }))
    const alert = await dialog.findByRole('alert')
    expect(alert.textContent).toBe(refusal)
    expect(alert.id).toBe('workspace-branch-prefix-error')
    expect(field.getAttribute('aria-invalid')).toBe('true')
    expect(field.getAttribute('aria-describedby')).toContain('workspace-branch-prefix-error')
    expect(document.activeElement).toBe(field)
    expect(onClose).not.toHaveBeenCalled()
  })

  it('drops the example of a refused prefix, and clears the refusal once the field is edited', async () => {
    const refusal = 'workspace.settings: invalid session branch prefix "team $/": it contains $, which is not allowed in a session branch prefix'
    const client = fakeApi({ workspaceSettings: vi.fn(async () => { throw new Error(refusal) }) })
    const dialog = await open(client)
    const field = dialog.getByLabelText('Session branch prefix')
    fireEvent.change(field, { target: { value: 'team $/' } })
    expect(dialog.getByText('team $/fix-login-redirect')).toBeDefined()
    fireEvent.click(dialog.getByRole('button', { name: 'Save' }))
    await dialog.findByRole('alert')
    expect(dialog.queryByText('team $/fix-login-redirect')).toBeNull()
    expect(field.getAttribute('aria-describedby')).not.toContain('workspace-branch-prefix-example')
    fireEvent.change(field, { target: { value: 'team/' } })
    expect(dialog.getByText('team/fix-login-redirect')).toBeDefined()
    expect(dialog.queryByRole('alert')).toBeNull()
    expect(field.getAttribute('aria-invalid')).toBeNull()
    expect(field.getAttribute('aria-describedby')).not.toContain('workspace-branch-prefix-error')
  })

  it('keeps an error about another setting at the bottom', async () => {
    const refusal = 'workspace.settings: permission denied'
    const client = fakeApi({ workspaceSettings: vi.fn(async () => { throw new Error(refusal) }) })
    const dialog = await open(client)
    await pickOption(dialog.getByLabelText(/Who may message/), 'Admins only')
    fireEvent.click(dialog.getByRole('button', { name: 'Save' }))
    const alert = await dialog.findByRole('alert')
    expect(alert.textContent).toBe(refusal)
    expect(alert.id).toBe('')
    expect(dialog.getByLabelText('Session branch prefix').getAttribute('aria-invalid')).toBeNull()
  })

  it('has no field when the server sends no prefix', async () => {
    const dialog = await open(fakeApi(), workspace)
    expect(dialog.queryByLabelText('Session branch prefix')).toBeNull()
  })
})

describe('budget dialog', () => {
  it('opens on the budget it changes', async () => {
    seed()
    useStore.setState({ budgets: { [workspace.id]: budget(workspace.id, { budget: { workspace_id: workspace.id, limit_usd: 50, warn_usd: 40 } }) } })
    render(<BudgetDialog workspaceID={workspace.id} client={fakeApi()} onClose={() => {}} />)

    const dialog = within(await screen.findByRole('dialog'))
    expect((dialog.getByLabelText(/Limit/) as HTMLInputElement).value).toBe('50')
    expect((dialog.getByLabelText(/Warn/) as HTMLInputElement).value).toBe('40')
  })

  it('sets a cap on the workspace', async () => {
    const client = fakeApi({
      budgetSet: vi.fn(async () => budget(workspace.id)),
    })
    seed()
    render(
      <BudgetDialog workspaceID={workspace.id} client={client} onClose={() => {}} />,
    )

    const dialog = within(await screen.findByRole('dialog'))
    fireEvent.change(dialog.getByLabelText(/Limit/), { target: { value: '2' } })
    fireEvent.change(dialog.getByLabelText(/Warn/), { target: { value: '1' } })
    fireEvent.click(dialog.getByRole('button', { name: 'Set budget' }))

    expect(client.budgetSet).toHaveBeenCalledWith({
      workspace_id: workspace.id,
      limit_usd: 2,
      warn_usd: 1,
    })
  })

  it('clears the cap through the same verb', async () => {
    const client = fakeApi({
      budgetSet: vi.fn(async () => budget(workspace.id)),
    })
    seed()
    render(
      <BudgetDialog workspaceID={workspace.id} client={client} onClose={() => {}} />,
    )

    const dialog = within(await screen.findByRole('dialog'))
    fireEvent.click(dialog.getByRole('button', { name: 'Clear budget' }))

    expect(client.budgetSet).toHaveBeenCalledWith({
      workspace_id: workspace.id,
      clear: true,
    })
  })

  it('shows Clearing… on Clear budget alone while the server decides', async () => {
    const client = fakeApi({ budgetSet: vi.fn(() => new Promise<never>(() => {})) })
    seed()
    render(
      <BudgetDialog workspaceID={workspace.id} client={client} onClose={() => {}} />,
    )

    const dialog = within(await screen.findByRole('dialog'))
    fireEvent.change(dialog.getByLabelText(/Limit/), { target: { value: '2' } })
    fireEvent.click(dialog.getByRole('button', { name: 'Clear budget' }))

    expect(dialog.getByRole('button', { name: 'Clearing…' })).toHaveProperty('disabled', true)
    expect(dialog.getByRole('button', { name: 'Set budget' })).toHaveProperty('disabled', true)
    expect(dialog.getByRole('button', { name: 'Cancel' })).toHaveProperty('disabled', false)
  })
})
