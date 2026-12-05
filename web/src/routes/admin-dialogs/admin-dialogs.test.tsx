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
    await pickOption(dialog.getByLabelText(/Who may message/), 'admins only')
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

describe('workspace settings questions switch', () => {
  const withQuestions = { ...workspace, questions: true }

  function open(client = fakeApi(), record: typeof workspace = withQuestions) {
    useStore.setState({ workspaces: { [record.id]: record }, activeWorkspace: record.id })
    render(<WorkspaceSettingsDialog workspaceID={record.id} client={client} onClose={() => {}} />)
    return screen.findByRole('dialog').then(within)
  }

  it('shows the on line beside the switch', async () => {
    const dialog = await open()
    expect(dialog.getByRole('switch', { name: 'Questions' }).getAttribute('aria-checked')).toBe('true')
    expect(dialog.getByText(/take the default at its deadline if nobody answers\. Off: they report that they need input and wait\./)).toBeDefined()
    expect(
      dialog.getByText((_, el) => el?.id === 'workspace-questions-help' && el.textContent === 'Questions is on. Turn it off here or with cloudfield workspace settings --questions off.'),
    ).toBeDefined()
  })

  it('sends questions false after the switch is turned off', async () => {
    const client = fakeApi({ workspaceSettings: vi.fn(async () => ({ ...withQuestions, questions: false })) })
    const dialog = await open(client)
    fireEvent.click(dialog.getByRole('switch', { name: 'Questions' }))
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
    await pickOption(dialog.getByLabelText(/Who may message/), 'admins only')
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
    await pickOption(dialog.getByLabelText(/Who may message/), 'admins only')
    fireEvent.click(dialog.getByRole('button', { name: 'Save' }))
    await waitFor(() => expect(client.workspaceSettings).toHaveBeenCalled())
    expect(client.workspaceSettings).toHaveBeenCalledWith({
      workspace_id: workspace.id,
      steer_others: 'admins_only',
    })
  })

  it('has no switch when the workspace lacks questions', async () => {
    const dialog = await open(fakeApi(), workspace)
    expect(dialog.queryByRole('switch')).toBeNull()
  })
})

describe('budget dialog', () => {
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
    fireEvent.click(dialog.getByRole('button', { name: 'Set' }))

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
    expect(dialog.getByRole('button', { name: 'Set' })).toHaveProperty('disabled', true)
    expect(dialog.getByRole('button', { name: 'Cancel' })).toHaveProperty('disabled', false)
  })
})
