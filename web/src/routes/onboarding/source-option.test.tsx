import { act, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import type { WorkspaceMirrorResult } from '@/lib/types'
import { OnboardingSourceOption } from '@/routes/onboarding/source-option'
import { fakeApi, serverInfo, workspace } from '@/test/fixtures'
import { useStore } from '@/store'

const suggestedSource = 'https://github.com/acme/project.git'
const current: WorkspaceMirrorResult = {
  enabled: true, source_url: suggestedSource, branch: 'develop', auth: 'public', generation: 4,
  status: 'ready', observed_commit: 'a'.repeat(40), accepted_commit: 'a'.repeat(40),
}

beforeEach(() => {
  useStore.setState({ info: serverInfo, workspaces: { [workspace.id]: { ...workspace, origin: 'https://github.com/acme/legacy.git' } } })
})

describe('repository source', () => {
  it('shows the configured source, branch and review action instead of the suggested source', async () => {
    const client = fakeApi({ workspaceMirrorStatus: vi.fn(async () => ({ ...current, source_url: 'ssh://git@example.com/acme/project.git', status: 'pending' as const, accepted_commit: undefined })) })
    render(<OnboardingSourceOption client={client} workspaceID={workspace.id} canManageSource suggestedSource={suggestedSource} />)
    fireEvent.click(await screen.findByRole('button', { name: 'Review commit' }))
    const dialog = within(await screen.findByRole('dialog'))
    expect(await dialog.findByText('ssh://git@example.com/acme/project.git')).toBeDefined()
    expect(dialog.getByText('develop')).toBeDefined()
    expect(dialog.getByText(current.observed_commit!)).toBeDefined()
    expect(dialog.queryByLabelText('Source URL')).toBeNull()
  })

  it.each(['resolve', 'reject'] as const)('keeps the result of connecting a URL when the earlier inline read ends late: %s', async (outcome) => {
    const inline = Promise.withResolvers<WorkspaceMirrorResult>()
    const client = fakeApi({
      workspaceMirrorStatus: vi.fn().mockReturnValueOnce(inline.promise).mockResolvedValueOnce({ enabled: false }),
      workspaceMirrorConfigure: vi.fn(async () => ({ ...current, status: 'pending' as const })),
      workspaceMirrorRefresh: vi.fn(async () => current),
    })
    render(<OnboardingSourceOption client={client} workspaceID={workspace.id} canManageSource suggestedSource={suggestedSource} />)
    await waitFor(() => expect(client.workspaceMirrorStatus).toHaveBeenCalledTimes(1))
    fireEvent.click(screen.getByRole('button', { name: 'Use Git URL' }))
    const dialog = within(await screen.findByRole('dialog'))
    expect(await dialog.findByLabelText('Source URL')).toHaveProperty('value', suggestedSource)
    fireEvent.click(dialog.getByRole('button', { name: 'Connect and fetch' }))
    await dialog.findByText('Ready for sessions')
    fireEvent.click(dialog.getByRole('button', { name: 'Close' }))
    await act(async () => {
      if (outcome === 'resolve') inline.resolve({ enabled: false })
      else inline.reject(new Error('stale failure'))
    })
    const status = screen.getByRole('status', { name: 'Source mirror status' })
    expect(status.textContent).toContain('Ready for sessions')
    expect(status.textContent).toContain('acme/project')
    expect(status.textContent).not.toContain('stale failure')
    expect(client.workspaceMirrorAdopt).not.toHaveBeenCalled()
  })

  it('shows a new commit after fetching without trying to reconfigure or adopt it', async () => {
    const client = fakeApi({
      workspaceMirrorStatus: vi.fn().mockResolvedValueOnce(current).mockResolvedValue({ ...current, status: 'rewritten', observed_commit: 'b'.repeat(40), last_error: 'gitengine: mirror rewritten' }),
      workspaceMirrorRefresh: vi.fn().mockRejectedValue(new Error('gitengine: mirror rewritten')),
    })
    render(<OnboardingSourceOption client={client} workspaceID={workspace.id} canManageSource />)
    fireEvent.click(await screen.findByRole('button', { name: 'Fetch latest' }))
    await screen.findByRole('button', { name: 'Review commit' })
    expect(client.workspaceMirrorConfigure).not.toHaveBeenCalled()
    expect(client.workspaceMirrorAdopt).not.toHaveBeenCalled()
  })

  it('retries a failed status read without replacing an existing source', async () => {
    const client = fakeApi({ workspaceMirrorStatus: vi.fn().mockRejectedValueOnce(new Error('status unavailable')).mockResolvedValue(current) })
    render(<OnboardingSourceOption client={client} workspaceID={workspace.id} canManageSource />)
    expect((await screen.findByRole('alert')).textContent).toContain('status unavailable')
    fireEvent.click(screen.getByRole('button', { name: 'Retry' }))
    await screen.findByText('Ready for sessions')
    expect(client.workspaceMirrorConfigure).not.toHaveBeenCalled()
  })

  it.each([false, true])('publishes enabled=%s status without exposing management to nonadmins', async (enabled) => {
    const source = enabled ? current : { enabled: false }
    const client = fakeApi({ workspaceMirrorStatus: vi.fn(async () => source) })
    const onStatusChange = vi.fn()
    render(<OnboardingSourceOption client={client} workspaceID={workspace.id} canManageSource={false} githubAvailable onStatusChange={onStatusChange} />)
    await waitFor(() => expect(onStatusChange).toHaveBeenCalledWith(source))
    expect(screen.getByRole('status', { name: 'Source mirror status' }).textContent).toContain(enabled ? 'Ready for sessions' : 'No remote repository connected')
    expect(screen.queryByRole('button')).toBeNull()
    expect(client.githubOAuthStatus).not.toHaveBeenCalled()
    expect(client.workspaceMirrorConfigure).not.toHaveBeenCalled()
    expect(client.workspaceMirrorRefresh).not.toHaveBeenCalled()
    expect(client.workspaceMirrorAdopt).not.toHaveBeenCalled()
    expect(client.workspaceMirrorDisable).not.toHaveBeenCalled()
  })

  it('hides an open management dialog when permission is revoked', async () => {
    const client = fakeApi()
    const view = render(<OnboardingSourceOption client={client} workspaceID={workspace.id} canManageSource />)
    fireEvent.click(screen.getByRole('button', { name: 'Use Git URL' }))
    await screen.findByRole('dialog')
    view.rerender(<OnboardingSourceOption client={client} workspaceID={workspace.id} canManageSource={false} />)
    expect(screen.queryByRole('dialog')).toBeNull()
    expect(screen.queryByRole('button')).toBeNull()
    expect(client.workspaceMirrorConfigure).not.toHaveBeenCalled()
  })
})
