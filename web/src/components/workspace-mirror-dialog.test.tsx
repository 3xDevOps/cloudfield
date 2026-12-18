import { act, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { WorkspaceMirrorDialog } from '@/components/workspace-mirror-dialog'
import { fakeApi, serverInfo, workspace } from '@/test/fixtures'
import { useStore } from '@/store'
import type { WorkspaceMirrorResult } from '@/lib/types'

const accepted = 'a'.repeat(40)
const candidate = 'b'.repeat(40)
const url = 'https://github.com/acme/project.git'
const saved: WorkspaceMirrorResult = {
  enabled: true, source_url: url, branch: 'main', auth: 'public', generation: 4, status: 'pending',
}
const pending: WorkspaceMirrorResult = { ...saved, observed_commit: candidate }
const ready: WorkspaceMirrorResult = {
  ...saved, status: 'ready', observed_commit: accepted, accepted_commit: accepted, last_attempt_at: '2026-09-11T10:00:00Z',
}
const rewritten: WorkspaceMirrorResult = {
  ...ready, status: 'rewritten', observed_commit: candidate, last_error: 'source history was rewritten',
}

beforeEach(() => {
  useStore.setState({ info: serverInfo, workspaces: { [workspace.id]: { ...workspace, origin: url } } })
})
afterEach(() => vi.unstubAllGlobals())

describe('workspace repository source', () => {
  it('connects a public URL, fetches once and accepts only the reviewed commit without reconfiguring', async () => {
    const onClose = vi.fn()
    const client = fakeApi({
      workspaceMirrorConfigure: vi.fn(async () => saved),
      workspaceMirrorRefresh: vi.fn(async () => pending),
      workspaceMirrorAdopt: vi.fn(async () => ({ ...pending, status: 'ready' as const, accepted_commit: candidate })),
    })
    render(<WorkspaceMirrorDialog workspaceID={workspace.id} client={client} onClose={onClose} />)
    expect(await screen.findByLabelText('Source URL')).toHaveProperty('value', url)
    expect(screen.getByLabelText('Source branch')).toHaveProperty('value', 'main')
    fireEvent.click(screen.getByRole('button', { name: 'Connect and fetch' }))
    await screen.findByText(candidate)
    expect(client.workspaceMirrorConfigure).toHaveBeenCalledExactlyOnceWith({ workspace_id: workspace.id, source_url: url, branch: 'main', auth: 'public' })
    expect(client.workspaceMirrorRefresh).toHaveBeenCalledExactlyOnceWith(workspace.id)
    expect(client.workspaceMirrorAdopt).not.toHaveBeenCalled()
    expect(screen.getByRole('link', { name: 'View commit on GitHub' }).getAttribute('href')).toBe(`https://github.com/acme/project/commit/${candidate}`)
    fireEvent.click(screen.getByRole('button', { name: 'Use this commit' }))
    await waitFor(() => expect(onClose).toHaveBeenCalledOnce())
    expect(client.workspaceMirrorAdopt).toHaveBeenCalledExactlyOnceWith(workspace.id, 4, candidate)
    expect(client.workspaceMirrorConfigure).toHaveBeenCalledTimes(1)
  })

  it('prefers the supplied checkout URL, and retries a failed fetch without resetting the source', async () => {
    const failed = { ...saved, status: 'offline' as const, last_error: 'fetch timed out' }
    const client = fakeApi({
      workspaceMirrorStatus: vi.fn().mockResolvedValueOnce({ enabled: false }).mockResolvedValue(failed),
      workspaceMirrorConfigure: vi.fn(async () => saved),
      workspaceMirrorRefresh: vi.fn().mockRejectedValueOnce(new Error('fetch timed out')).mockResolvedValue(pending),
    })
    render(<WorkspaceMirrorDialog workspaceID={workspace.id} client={client} suggestedSource="https://github.com/acme/other.git" onClose={vi.fn()} />)
    expect(await screen.findByLabelText('Source URL')).toHaveProperty('value', 'https://github.com/acme/other.git')
    fireEvent.click(screen.getByRole('button', { name: 'Connect and fetch' }))
    expect((await screen.findByRole('alert')).textContent).toContain('fetch timed out')
    fireEvent.click(await screen.findByRole('button', { name: 'Retry fetch' }))
    await screen.findByText(candidate)
    expect(client.workspaceMirrorConfigure).toHaveBeenCalledTimes(1)
    expect(client.workspaceMirrorRefresh).toHaveBeenCalledTimes(2)
    expect(client.workspaceMirrorAdopt).not.toHaveBeenCalled()
  })

  it.each(['ssh://github.com/acme/project.git', 'ssh://git@github.com:22/acme/project.git'])('uses the pinned host key for %s', async (source) => {
    const client = fakeApi({ workspaceMirrorConfigure: vi.fn(async () => ({ ...saved, auth: 'deploy-key' as const })) })
    render(<WorkspaceMirrorDialog workspaceID={workspace.id} client={client} suggestedSource={source} onClose={vi.fn()} />)
    fireEvent.click(await screen.findByRole('radio', { name: 'Deploy key' }))
    expect(screen.queryByLabelText('Pinned known_hosts')).toBeNull()
    fireEvent.click(screen.getByRole('button', { name: 'Generate deploy key' }))
    await screen.findByRole('button', { name: 'Fetch branch' })
    expect(client.workspaceMirrorConfigure).toHaveBeenCalledExactlyOnceWith({ workspace_id: workspace.id, auth: 'deploy-key', source_url: source, branch: 'main' })
  })

  it('keeps the generated key through installation, copying and fetching', async () => {
    const deploy = { ...saved, auth: 'deploy-key' as const, source_url: 'ssh://git@github.com/acme/project.git', public_key: 'ssh-ed25519 AAAA test' }
    const client = fakeApi({ workspaceMirrorConfigure: vi.fn(async () => deploy), workspaceMirrorRefresh: vi.fn(async () => ({ ...deploy, observed_commit: candidate })) })
    const writeText = vi.fn(async () => {})
    vi.stubGlobal('navigator', { ...navigator, clipboard: { writeText } })
    render(<WorkspaceMirrorDialog workspaceID={workspace.id} client={client} onClose={vi.fn()} />)
    fireEvent.click(await screen.findByRole('radio', { name: 'Deploy key' }))
    fireEvent.click(screen.getByRole('button', { name: 'Generate deploy key' }))
    await screen.findByText(deploy.public_key)
    expect(client.workspaceMirrorRefresh).not.toHaveBeenCalled()
    fireEvent.click(screen.getByRole('button', { name: 'Copy public key' }))
    await waitFor(() => expect(writeText).toHaveBeenCalledWith(deploy.public_key))
    expect(screen.getByRole('link', { name: 'Open GitHub deploy keys' }).getAttribute('href')).toBe('https://github.com/acme/project/settings/keys')
    fireEvent.click(screen.getByRole('button', { name: 'Fetch branch' }))
    await screen.findByText(candidate)
    expect(client.workspaceMirrorConfigure).toHaveBeenCalledTimes(1)
    expect(client.workspaceMirrorRefresh).toHaveBeenCalledExactlyOnceWith(workspace.id)
  })

  it('shows the authorizing account and reconnect flow without offering a stale observation after an auth failure', async () => {
    const client = fakeApi({
      workspaceMirrorStatus: vi.fn(async () => ({ ...pending, auth: 'github' as const, github_member_id: serverInfo.member.id, github_user_id: 42, status: 'auth-failed' as const, last_error: 'GitHub account changed; reconfigure source' })),
      githubOAuthStatus: vi.fn(async () => ({ state: 'connected' as const, login: 'alice-gh' })),
    })
    render(<WorkspaceMirrorDialog workspaceID={workspace.id} client={client} onClose={vi.fn()} />)
    await screen.findByText('Connected as alice-gh')
    expect(screen.getByText(/account ID 42/)).toBeTruthy()
    expect(screen.getByText('GitHub account changed; reconfigure source')).toBeTruthy()
    expect(screen.queryByRole('button', { name: 'Copy public key' })).toBeNull()
    expect(screen.queryByRole('button', { name: 'Use this commit' })).toBeNull()
  })

  it('rebinds a GitHub source to the new member without switching a custom branch to the default', async () => {
    const repo = { id: 42, full_name: 'acme/project', name: 'project', default_branch: 'main', clone_url: url, private: true, can_push: true }
    const previous = { ...saved, auth: 'github' as const, github_member_id: 'previous', branch: 'release', status: 'auth-failed' as const }
    const client = fakeApi({
      workspaceMirrorStatus: vi.fn(async () => previous),
      githubOAuthStatus: vi.fn(async () => ({ state: 'connected' as const, login: 'new-admin' })),
      githubRepositories: vi.fn(async () => ({ account: { id: 13, login: 'new-admin' }, repositories: [repo] })),
      workspaceMirrorConfigure: vi.fn(async () => ({ ...previous, generation: 5 })),
      workspaceMirrorRefresh: vi.fn(async () => ({ ...pending, generation: 5 })),
    })
    render(<WorkspaceMirrorDialog workspaceID={workspace.id} client={client} githubAvailable onClose={vi.fn()} />)
    await screen.findByText(/Ask the original member/)
    expect(client.githubOAuthStatus).not.toHaveBeenCalled()
    fireEvent.click(screen.getByRole('button', { name: 'Change source' }))
    fireEvent.click(await screen.findByRole('button', { name: 'acme/project · Private' }))
    expect(screen.getByLabelText('Source branch')).toHaveProperty('value', 'release')
    fireEvent.click(screen.getByRole('button', { name: 'Replace and fetch' }))
    await screen.findByText(candidate)
    expect(client.workspaceMirrorConfigure).toHaveBeenCalledExactlyOnceWith({ workspace_id: workspace.id, source_url: url, auth: 'github', branch: 'release', github_account_id: 13 })
  })

  it('lets the user dismiss a slow status read without publishing its late result', async () => {
    const read = Promise.withResolvers<WorkspaceMirrorResult>()
    const client = fakeApi({ workspaceMirrorStatus: vi.fn(() => read.promise) })
    const onStatusChange = vi.fn()
    const view = render(<WorkspaceMirrorDialog workspaceID={workspace.id} client={client} onStatusChange={onStatusChange} onClose={() => view.unmount()} />)
    fireEvent.click(await screen.findByRole('button', { name: 'Close' }))
    expect(screen.queryByRole('dialog')).toBeNull()
    await act(async () => read.resolve(pending))
    expect(onStatusChange).not.toHaveBeenCalled()
  })

  it('requires renewed confirmation after a rewritten commit changes during review', async () => {
    const nextCommit = 'c'.repeat(40)
    const onClose = vi.fn()
    const client = fakeApi({
      workspaceMirrorStatus: vi.fn().mockResolvedValueOnce(rewritten).mockResolvedValue({ ...rewritten, status: 'error', last_error: 'gitengine: mirror cas-conflict for branch "main"', observed_commit: nextCommit }),
      workspaceMirrorAdopt: vi.fn().mockRejectedValueOnce(new Error('source candidate changed')).mockResolvedValue({ ...ready, accepted_commit: nextCommit, observed_commit: nextCommit }),
    })
    render(<WorkspaceMirrorDialog workspaceID={workspace.id} client={client} onClose={onClose} />)
    await screen.findByText('source history was rewritten')
    fireEvent.click(screen.getByRole('button', { name: 'Use this commit' }))
    const confirmation = within(await screen.findByRole('alertdialog'))
    expect(confirmation.getByText(candidate)).toBeTruthy()
    expect(client.workspaceMirrorAdopt).not.toHaveBeenCalled()
    fireEvent.click(confirmation.getByRole('button', { name: 'Replace base' }))
    expect((await screen.findByRole('alert')).textContent).toContain('source candidate changed')
    expect(client.workspaceMirrorAdopt).toHaveBeenCalledExactlyOnceWith(workspace.id, 4, candidate)
    expect(client.workspaceMirrorStatus).toHaveBeenCalledTimes(1)
    expect(client.workspaceMirrorRefresh).not.toHaveBeenCalled()
    expect(screen.queryByText(nextCommit)).toBeNull()
    expect(onClose).not.toHaveBeenCalled()
    fireEvent.click(screen.getByRole('button', { name: 'Check status' }))
    await screen.findByText(nextCommit)
    expect(client.workspaceMirrorAdopt).toHaveBeenCalledTimes(1)
    fireEvent.click(screen.getByRole('button', { name: 'Use this commit' }))
    const fresh = within(await screen.findByRole('alertdialog'))
    expect(fresh.getByText(nextCommit)).toBeTruthy()
    fireEvent.click(fresh.getByRole('button', { name: 'Replace base' }))
    await waitFor(() => expect(onClose).toHaveBeenCalledOnce())
    expect(client.workspaceMirrorAdopt).toHaveBeenLastCalledWith(workspace.id, 4, nextCommit)
  })

  it('keeps the refresh failure and makes the persisted rewrite available for review', async () => {
    const onStatusChange = vi.fn()
    const client = fakeApi({
      workspaceMirrorStatus: vi.fn().mockResolvedValueOnce(ready).mockResolvedValueOnce(rewritten),
      workspaceMirrorRefresh: vi.fn().mockRejectedValue(new Error('workspace.mirror.refresh: unavailable')),
    })
    render(<WorkspaceMirrorDialog workspaceID={workspace.id} client={client} onStatusChange={onStatusChange} onClose={vi.fn()} />)
    await screen.findByText(accepted)
    fireEvent.click(screen.getByRole('button', { name: 'Source details' }))
    expect(screen.getByText(ready.last_attempt_at!)).toBeDefined()
    fireEvent.click(screen.getByRole('button', { name: 'Fetch latest' }))
    await screen.findByRole('button', { name: 'Use this commit' })
    expect((await screen.findByRole('alert')).textContent).toContain('workspace.mirror.refresh: unavailable')
    expect(onStatusChange).toHaveBeenLastCalledWith(rewritten)
    expect(client.workspaceMirrorAdopt).not.toHaveBeenCalled()
  })

  it('requires confirmation to disconnect, then exposes only a safe retry if cleanup is incomplete', async () => {
    const onClose = vi.fn()
    const client = fakeApi({
      workspaceMirrorStatus: vi.fn().mockResolvedValueOnce(ready).mockResolvedValueOnce({ ...ready, status: 'disabling' }),
      workspaceMirrorDisable: vi.fn().mockRejectedValueOnce(new Error('workspace.mirror.disable: cleanup incomplete')).mockResolvedValue({ enabled: false }),
    })
    render(<WorkspaceMirrorDialog workspaceID={workspace.id} client={client} onClose={onClose} />)
    fireEvent.click(await screen.findByRole('button', { name: 'Disconnect' }))
    const confirmation = within(await screen.findByRole('alertdialog'))
    expect(confirmation.getByText(/becomes local-only/)).toBeDefined()
    expect(client.workspaceMirrorDisable).not.toHaveBeenCalled()
    fireEvent.click(confirmation.getByRole('button', { name: 'Disconnect' }))
    const retry = await screen.findByRole('button', { name: 'Retry disconnect' })
    expect(screen.getByRole('alert').textContent).toContain('cleanup incomplete')
    expect(screen.queryByRole('button', { name: /Fetch|Change source|Use this commit/ })).toBeNull()
    fireEvent.click(retry)
    fireEvent.click(within(await screen.findByRole('alertdialog')).getByRole('button', { name: 'Disconnect' }))
    await waitFor(() => expect(onClose).toHaveBeenCalledOnce())
    expect(client.workspaceMirrorDisable).toHaveBeenCalledTimes(2)
  })

  it('withholds stale actions if neither a configuration response nor status can be read', async () => {
    const onStatusChange = vi.fn()
    const client = fakeApi({
      workspaceMirrorStatus: vi.fn().mockResolvedValueOnce({ enabled: false }).mockRejectedValueOnce(new Error('status unavailable')).mockResolvedValue(saved),
      workspaceMirrorConfigure: vi.fn().mockRejectedValue(new Error('response lost')),
    })
    render(<WorkspaceMirrorDialog workspaceID={workspace.id} client={client} onStatusChange={onStatusChange} onClose={vi.fn()} />)
    fireEvent.click(await screen.findByRole('button', { name: 'Connect and fetch' }))
    const check = await screen.findByRole('button', { name: 'Check status' })
    expect(screen.getByRole('alert').textContent).toContain('response lost')
    expect(screen.getByRole('alert').textContent).toContain('status unavailable')
    expect(onStatusChange).toHaveBeenLastCalledWith(null)
    expect(screen.queryByRole('button', { name: 'Connect and fetch' })).toBeNull()
    fireEvent.click(check)
    await screen.findByRole('button', { name: 'Fetch branch' })
    expect(client.workspaceMirrorConfigure).toHaveBeenCalledTimes(1)
  })

  it('does not start the fetch on another server after a late configuration response', async () => {
    const old = Promise.withResolvers<WorkspaceMirrorResult>()
    const client = fakeApi({ workspaceMirrorConfigure: vi.fn(() => old.promise) })
    const onStatusChange = vi.fn()
    render(<WorkspaceMirrorDialog workspaceID={workspace.id} client={client} onStatusChange={onStatusChange} onClose={vi.fn()} />)
    fireEvent.click(await screen.findByRole('button', { name: 'Connect and fetch' }))
    expect(client.workspaceMirrorConfigure).toHaveBeenCalledOnce()
    act(() => { useStore.setState({ identityKey: 'new-server:alice' }) })
    await act(async () => old.resolve(saved))
    expect(client.workspaceMirrorRefresh).not.toHaveBeenCalled()
    expect(onStatusChange).not.toHaveBeenCalledWith(saved)
    expect(screen.getByLabelText('Source URL')).toHaveProperty('value', '')
  })
})
