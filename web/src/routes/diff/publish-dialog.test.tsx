import { act, fireEvent, render, renderHook, screen, waitFor, within } from '@testing-library/react'
import type { Api } from '@/lib/api'
import type { RunGitStatusResult, RunRepoCommandOutput } from '@/lib/types'
import { PublishDialog } from '@/routes/diff/publish-dialog'
import { refreshPullRequest, trackPullRequest, usePullRequest } from '@/routes/diff/publish-pr'
import { useStore } from '@/store'
import { fakeApi, run, serverInfo, workspace } from '@/test/fixtures'
import { pickOption } from '@/test/select'

const output: RunRepoCommandOutput = { exit_code: 0, truncated: false }
const status: RunGitStatusResult = {
  branch: 'cloudfield/reviewed', head: 'a'.repeat(40), detached: false, unborn: false,
  changes: [{ path: 'selected.txt', index: ' ', worktree: 'M', untracked: false, conflicted: false }],
  truncated: false, account_member_id: serverInfo.member.id, account_name: 'Session account', identity: 'reviewed-login',
  remotes: [{ name: 'fork', fetch_urls: ['https://github.com/fork/project.git'], push_urls: ['https://github.com/fork/project.git'] }], output,
}
const reviewedState = { state: { branch: status.branch, head: status.head }, output }

const origin = 'https://github.com/fork/project.git'
/** A checkout with nothing left to commit, in a workspace whose Origin is a fork. */
const committed: RunGitStatusResult = {
  ...status, changes: [], head_subject: 'fix the flaky scheduler test',
  remotes: [{ name: 'origin', fetch_urls: [origin], push_urls: [origin] }],
}
const pullRequest = {
  number: 7, url: 'https://github.com/upstream/project/pull/7', state: 'open', title: 'fix the flaky scheduler test', draft: false,
  repository: 'upstream/project', base_branch: 'main', head_repository: 'fork/project', head_branch: status.branch, head_oid: status.head,
}

beforeEach(() => {
  useStore.setState({ info: serverInfo, capabilities: { gateway: 'remote', methods: ['*'], ws: [] }, workspaces: { [workspace.id]: workspace } })
})

function renderOpen(client: Api, session = run()) {
  render(<PublishDialog run={session} client={client} />)
  fireEvent.click(screen.getByRole('button', { name: 'Publish…' }))
}

function step(name: string) {
  fireEvent.mouseDown(screen.getByRole('tab', { name }), { button: 0 })
}

async function reviewSelected() {
  fireEvent.click(await screen.findByRole('checkbox', { name: 'Select selected.txt' }))
  fireEvent.click(screen.getByRole('button', { name: 'Review selected paths' }))
}

it('names the checkout and the account above both steps and commits only what was reviewed', async () => {
  const client = fakeApi({
    runGitStatus: vi.fn(async () => status),
    runGitDiff: vi.fn(async () => reviewedState),
    runGitCommit: vi.fn(async () => ({ committed: true, head: 'b'.repeat(40), index_updated: true, hooks_run: false, output })),
  })
  renderOpen(client)

  const checkout = await screen.findByRole('region', { name: 'Session checkout' })
  await within(checkout).findByText('cloudfield/reviewed')
  expect(checkout.textContent).toBe('cloudfield/reviewed at aaaaaaaa as Session account, GitHub reviewed-login')
  expect(screen.getByRole('tab', { name: 'Commit 1' }).getAttribute('aria-selected')).toBe('true')

  await reviewSelected()
  fireEvent.change(screen.getByLabelText('Commit message'), { target: { value: 'selected change' } })
  const commit = screen.getByRole('button', { name: 'Commit selected' })
  await waitFor(() => expect(commit).toHaveProperty('disabled', false))
  fireEvent.click(commit)

  expect(await screen.findByRole('region', { name: 'Commit outcome' })).toHaveProperty('textContent', expect.stringContaining('Committed: yes'))
  expect(client.runGitCommit).toHaveBeenCalledWith({
    run_id: run().id, expected: { branch: status.branch, head: status.head }, paths: ['selected.txt'], message: 'selected change',
  })
  fireEvent.click(screen.getByRole('button', { name: 'Continue to push' }))
  expect(screen.getByRole('tab', { name: 'Push' }).getAttribute('aria-selected')).toBe('true')
})

it('shows an RPC error under the button that sent it', async () => {
  const client = fakeApi({
    runGitStatus: vi.fn(async () => status),
    runGitDiff: vi.fn(async () => reviewedState),
    runGitCommit: vi.fn(async () => { throw new Error('run.git.commit: checkout is locked') }),
  })
  renderOpen(client)
  await reviewSelected()
  fireEvent.change(screen.getByLabelText('Commit message'), { target: { value: 'selected change' } })
  const commit = screen.getByRole('button', { name: 'Commit selected' })
  await waitFor(() => expect(commit).toHaveProperty('disabled', false))
  fireEvent.click(commit)

  const alert = await screen.findByText('run.git.commit: checkout is locked')
  expect(alert.getAttribute('role')).toBe('alert')
  expect(commit.parentElement!.contains(alert)).toBe(true)
  expect(screen.getByRole('button', { name: 'Review selected paths' }).parentElement!.contains(alert)).toBe(false)
})

it('withholds commit authority when the selected diff observes a different branch at the same HEAD', async () => {
  const client = fakeApi({
    runGitStatus: vi.fn(async () => status),
    runGitDiff: vi.fn(async () => ({ state: { branch: 'another-branch', head: status.head }, output })),
  })
  renderOpen(client)
  await reviewSelected()
  fireEvent.change(screen.getByLabelText('Commit message'), { target: { value: 'selected change' } })
  const alert = await screen.findByRole('alert')
  expect(alert.textContent).toContain('Branch or HEAD changed during review')
  expect(screen.getByRole('button', { name: 'Review selected paths' }).parentElement!.contains(alert)).toBe(true)
  expect(screen.getByRole('button', { name: 'Commit selected' })).toHaveProperty('disabled', true)
})

it('invalidates an earlier reviewed commit boundary even when status refresh fails', async () => {
  const client = fakeApi({
    runGitStatus: vi.fn().mockResolvedValueOnce(status).mockRejectedValueOnce(new Error('checkout unavailable')),
    runGitDiff: vi.fn(async () => reviewedState),
  })
  renderOpen(client)
  await reviewSelected()
  fireEvent.change(screen.getByLabelText('Commit message'), { target: { value: 'selected change' } })
  await waitFor(() => expect(screen.getByRole('button', { name: 'Commit selected' })).toHaveProperty('disabled', false))
  fireEvent.click(screen.getByRole('button', { name: 'Refresh status' }))
  await screen.findByText('checkout unavailable')
  expect(screen.getByRole('button', { name: 'Commit selected' })).toHaveProperty('disabled', true)
})

const none = { identity: status.identity, account_member_id: status.account_member_id, pull_request: null, output }
const pushedTo = (target: { remote: string; repository: string; head_branch: string }) => ({ pushed: true, head: status.head, target, output })

function destination() {
  return screen.getByRole('region', { name: 'Destination' })
}

it('shows the exact fork and base, and one click pushes and opens the pull request', async () => {
  useStore.setState({ workspaces: { [workspace.id]: { ...workspace, origin } } })
  const target = { repository: 'upstream/project', base_branch: 'main', head_repository: 'fork/project', head_branch: status.branch }
  const push = { remote: 'origin', repository: origin, head_branch: status.branch }
  const client = fakeApi({
    runGitStatus: vi.fn(async () => committed),
    workspaceMirrorStatus: vi.fn(async () => ({ enabled: true, source_url: 'https://github.com/upstream/project.git' })),
    runGitPush: vi.fn(async () => pushedTo(push)),
    runPRStatus: vi.fn().mockResolvedValueOnce(none).mockResolvedValue({ ...none, pull_request: pullRequest }),
    runPRCreate: vi.fn(async () => ({ ...none, pull_request: pullRequest, created: true, reconciled: false, creation_uncertain: false })),
  })
  renderOpen(client)

  const action = await screen.findByRole('button', { name: 'Push and open pull request' })
  expect(screen.getByRole('tab', { name: 'Push' }).getAttribute('aria-selected')).toBe('true')
  await waitFor(() => expect(action).toHaveProperty('disabled', false))
  expect(client.runPRStatus).toHaveBeenCalledWith({ run_id: run().id, expected: { branch: status.branch, head: status.head }, target })
  expect(destination().textContent).toContain(`Push to ${origin}`)
  expect(destination().textContent).toContain(`Branch ${status.branch}`)
  expect(destination().textContent).toContain(`fork/project:${status.branch} → upstream/project:main`)
  expect(screen.getByLabelText('PR base branch')).toHaveProperty('value', 'main')
  expect(screen.queryByLabelText('Push head branch')).toBeNull()
  expect(screen.getByLabelText('PR title')).toHaveProperty('value', 'fix the flaky scheduler test')

  fireEvent.click(action)
  expect(await screen.findByRole('link', { name: '#7: fix the flaky scheduler test' })).toHaveProperty('href', pullRequest.url)
  expect(client.runGitPush).toHaveBeenCalledWith({ run_id: run().id, expected: { branch: status.branch, head: status.head }, target: push })
  expect(client.runPRCreate).toHaveBeenCalledWith({
    run_id: run().id, expected: { branch: status.branch, head: status.head }, target,
    expected_login: 'reviewed-login', title: 'fix the flaky scheduler test', body: '', draft: false,
  })
  expect(screen.getByRole('region', { name: 'Push outcome' }).textContent).toContain('Pushed: yes')
  expect(screen.getByRole('region', { name: 'PR creation outcome' }).textContent).toContain('Created: yes')
  await waitFor(() => expect(screen.getByRole('button', { name: 'Push branch' })).toHaveProperty('disabled', false))
  expect(screen.queryByLabelText('PR title')).toBeNull()
  expect(screen.queryByRole('button', { name: 'Push only' })).toBeNull()

  fireEvent.click(screen.getByRole('button', { name: 'Change destination' }))
  expect(screen.getByRole('combobox', { name: 'Push remote' }).textContent).toBe('origin')
  expect(screen.getByRole('combobox', { name: 'Writable push URL' }).textContent).toBe(origin)
  expect(screen.getByLabelText('Push head branch')).toHaveProperty('value', status.branch)
  const fields = within(screen.getByRole('group', { name: 'GitHub pull request' }))
  expect(['PR repository (owner/name)', 'PR base branch', 'PR head repository (owner/name)', 'PR head branch'].map((label) => (fields.getByLabelText(label) as HTMLInputElement).value))
    .toEqual(Object.values(target))
})

it('pushes a continued branch without a GitHub lookup or a PR title', async () => {
  useStore.setState({ workspaces: { [workspace.id]: { ...workspace, origin } } })
  const target = { remote: 'origin', repository: origin, head_branch: committed.branch }
  const client = fakeApi({
    runGitStatus: vi.fn(async () => committed),
    runGitPush: vi.fn(async () => pushedTo(target)),
  })
  renderOpen(client, run({ id: 'continued', working_branch: committed.branch }))
  const push = await screen.findByRole('button', { name: 'Push branch' })
  expect(screen.queryByLabelText('PR title')).toBeNull()
  expect(client.runGitPush).not.toHaveBeenCalled()
  fireEvent.click(push)
  await screen.findByRole('region', { name: 'Push outcome' })
  expect(client.runGitPush).toHaveBeenCalledWith({ run_id: 'continued', expected: reviewedState.state, target })
  expect(client.runPRStatus).not.toHaveBeenCalled()
  expect(client.runPRCreate).not.toHaveBeenCalled()
})

it('shows the merged PR instead of proposing the same commit again', async () => {
  useStore.setState({ workspaces: { [workspace.id]: { ...workspace, origin } } })
  const client = fakeApi({
    runGitStatus: vi.fn(async () => committed),
    workspaceMirrorStatus: vi.fn(async () => ({ enabled: true, source_url: 'https://github.com/upstream/project.git' })),
    runPRStatus: vi.fn(async () => ({ ...none, pull_request: { ...pullRequest, state: 'merged' } })),
  })
  renderOpen(client, run({ id: 'already-merged', branch: committed.branch }))
  expect(await screen.findByText(/This commit was already merged/)).toBeTruthy()
  expect(screen.queryByRole('button', { name: 'Push and open pull request' })).toBeNull()
  expect(screen.getByRole('link', { name: /#7:/ }).getAttribute('href')).toBe(pullRequest.url)
  expect(screen.getByRole('button', { name: 'Push branch' })).toBeTruthy()
})

it('opens a fresh PR with the restored tip’s subject when the previous PR was merged', async () => {
  useStore.setState({ workspaces: { [workspace.id]: { ...workspace, origin } } })
  const client = fakeApi({
    runGitStatus: vi.fn(async () => committed),
    workspaceMirrorStatus: vi.fn(async () => ({ enabled: true, source_url: 'https://github.com/upstream/project.git' })),
    runPRStatus: vi.fn(async () => ({ ...none, pull_request: { ...pullRequest, state: 'merged', head_oid: 'c'.repeat(40) } })),
    runGitPush: vi.fn(async () => pushedTo({ remote: 'origin', repository: origin, head_branch: committed.branch })),
    runPRCreate: vi.fn(async () => ({ ...none, created: true, reconciled: false, creation_uncertain: false })),
  })
  renderOpen(client, run({ id: 'restored', branch: 'backup', working_branch: committed.branch, base_commit: committed.head }))
  fireEvent.click(await screen.findByRole('checkbox', { name: 'Open a pull request' }))
  const publish = await screen.findByRole('button', { name: 'Push and open pull request' })
  await waitFor(() => expect(publish).toHaveProperty('disabled', false))
  fireEvent.click(publish)
  await screen.findByRole('region', { name: 'PR creation outcome' })
  expect(client.runPRCreate).toHaveBeenCalledWith(expect.objectContaining({ expected: reviewedState.state, title: committed.head_subject }))
})

it('keeps push available but does not silently target the fork after a failed source lookup', async () => {
  useStore.setState({ workspaces: { [workspace.id]: { ...workspace, origin } } })
  const client = fakeApi({
    runGitStatus: vi.fn(async () => committed),
    workspaceMirrorStatus: vi.fn(async () => { throw new Error('workspace.mirror.status: unavailable') }),
  })
  renderOpen(client)
  await screen.findByText('workspace.mirror.status: unavailable')
  expect(screen.getByLabelText('PR repository (owner/name)')).toHaveProperty('value', '')
  expect(screen.getByRole('button', { name: 'Push branch' })).toHaveProperty('disabled', false)
  expect(client.runPRStatus).not.toHaveBeenCalled()
})

it('allows a new base on a shared branch but not a PR into itself', async () => {
  useStore.setState({ workspaces: { [workspace.id]: { ...workspace, origin } } })
  const client = fakeApi({
    runGitStatus: vi.fn(async () => committed),
    runGitPush: vi.fn(async () => pushedTo({ remote: 'origin', repository: origin, head_branch: committed.branch })),
    runPRStatus: vi.fn(async () => none),
    runPRCreate: vi.fn(async () => ({ ...none, created: true, reconciled: false, creation_uncertain: false })),
  })
  renderOpen(client, run({ id: 'change-base', working_branch: committed.branch, base_branch: committed.branch }))
  fireEvent.click(await screen.findByRole('checkbox', { name: 'Open a pull request' }))
  expect(screen.getByRole('button', { name: 'Discover existing PR' })).toHaveProperty('disabled', true)
  expect(client.runPRStatus).not.toHaveBeenCalled()
  fireEvent.change(screen.getByLabelText('PR base branch'), { target: { value: 'release' } })
  fireEvent.click(screen.getByRole('button', { name: 'Discover existing PR' }))
  const publish = screen.getByRole('button', { name: 'Push and open pull request' })
  await waitFor(() => expect(publish).toHaveProperty('disabled', false))
  fireEvent.click(publish)
  await screen.findByRole('region', { name: 'PR creation outcome' })
  const target = { head_repository: 'fork/project', head_branch: committed.branch, repository: 'fork/project', base_branch: 'release' }
  expect(client.runPRStatus).toHaveBeenCalledWith({ run_id: 'change-base', expected: reviewedState.state, target })
  expect(client.runPRCreate).toHaveBeenCalledWith(expect.objectContaining({ target }))
})

const startPR = { number: 7, title: pullRequest.title, repository: 'upstream/project', base_branch: 'release', head_repository: 'alice/project', head_branch: 'main' }
const alice = 'git@github.com:alice/project.git'
const prCheckout = {
  ...committed, branch: 'main', upstream: { remote: 'origin', branch: 'main' },
  remotes: [...committed.remotes!, { name: 'alice', fetch_urls: [alice], push_urls: [alice] }],
}

it('updates a PR from its exact fork instead of pushing to a same-named upstream branch or opening another PR', async () => {
  const target = { remote: 'alice', repository: alice, head_branch: 'main' }
  const client = fakeApi({
    runGitStatus: vi.fn(async () => prCheckout),
    runPRStatus: vi.fn(async () => ({ ...none, pull_request: { ...pullRequest, ...startPR, repository: 'Upstream/Project', head_repository: 'Alice/Project' } })),
    runGitPush: vi.fn(async () => pushedTo(target)),
  })
  renderOpen(client, run({ id: 'fork', start_pr: startPR, working_branch: 'main' }))
  await screen.findByText(/Pushing updates #7/)
  expect(screen.queryByText(/This branch now updates/)).toBeNull()
  expect(client.runPRStatus).toHaveBeenCalledWith({
    run_id: 'fork', expected: { branch: 'main', head: status.head },
    target: { repository: 'upstream/project', base_branch: 'release', head_repository: 'alice/project', head_branch: 'main' },
  })
  fireEvent.click(screen.getByRole('button', { name: 'Push branch' }))
  await screen.findByRole('region', { name: 'Push outcome' })
  expect(client.runGitPush).toHaveBeenCalledWith({ run_id: 'fork', expected: { branch: 'main', head: status.head }, target })
  expect(client.runPRCreate).not.toHaveBeenCalled()
})

it('names the replacement PR before offering to push a reused fork branch', async () => {
  const client = fakeApi({
    runGitStatus: vi.fn(async () => prCheckout),
    runPRStatus: vi.fn(async () => ({ ...none, pull_request: { ...pullRequest, ...startPR, number: 8, url: 'https://github.com/upstream/project/pull/8' } })),
  })
  renderOpen(client, run({ id: 'replacement', start_pr: startPR, working_branch: 'main' }))
  await screen.findByRole('button', { name: 'Push to #8 instead' })
  expect(destination().textContent).toContain('upstream/project#8, not the session’s starting pull request upstream/project#7')
  expect(screen.queryByRole('button', { name: 'Push branch' })).toBeNull()
  expect(client.runGitPush).not.toHaveBeenCalled()
})

it('does not fall back to origin when a PR fork has no push remote', async () => {
  const client = fakeApi({
    runGitStatus: vi.fn(async () => ({ ...prCheckout, remotes: committed.remotes })),
    runPRStatus: vi.fn(async () => ({ ...none, pull_request: { ...pullRequest, ...startPR } })),
  })
  renderOpen(client, run({ id: 'missing-fork', start_pr: startPR, working_branch: 'main' }))
  await screen.findByRole('link', { name: '#7: fix the flaky scheduler test' })
  expect(screen.getByRole('button', { name: 'Push branch' })).toHaveProperty('disabled', true)
  expect(screen.getByRole('combobox', { name: 'Push remote' }).textContent).toBe('Choose remote')
  expect(screen.getByLabelText('PR head repository (owner/name)')).toHaveProperty('value', 'alice/project')
})

it('stops showing a pinned PR when Git switches to a branch with no GitHub remote', async () => {
  const session = run({ id: 'local-only' })
  const feedback = { ...none, checks: [], comments: [], reviews: [], review_comments: [], truncated: false }
  const client = fakeApi({
    runGitStatus: vi.fn().mockResolvedValueOnce(committed).mockResolvedValue({ ...committed, branch: 'local', remotes: [] }),
    runPRFeedback: vi.fn().mockResolvedValueOnce({ ...feedback, pull_request: pullRequest }).mockResolvedValue({
      ...feedback, error: 'branch changed', actual: { branch: 'local', head: committed.head },
    }),
  })
  const { result } = renderHook(() => usePullRequest(session, false))
  await act(() => trackPullRequest(session, {
    repository: 'upstream/project', base_branch: 'main', head_repository: 'fork/project', head_branch: committed.branch,
  }, client))
  expect(result.current.feedback?.pull_request?.number).toBe(7)
  await act(() => refreshPullRequest(session, client))
  expect(result.current.checkout).toBe('local')
  expect(result.current.feedback?.pull_request).toBeUndefined()
  expect(client.runPRFeedback).toHaveBeenCalledTimes(2)
})

it('keeps the native error and blocks a stale push when PR discovery sees a branch switch', async () => {
  useStore.setState({ workspaces: { [workspace.id]: { ...workspace, origin } } })
  const client = fakeApi({
    runGitStatus: vi.fn(async () => committed),
    runPRStatus: vi.fn(async () => ({ ...none, error: 'runrepo: checkout changed', actual: { branch: 'other', head: committed.head } })),
  })
  renderOpen(client, run({ id: 'stale-discovery' }))
  await screen.findByText('runrepo: checkout changed')
  expect(screen.getByText(/Actual branch \/ HEAD/).textContent).toContain(`other / ${committed.head}`)
  expect(screen.getByRole('button', { name: 'Push only' })).toHaveProperty('disabled', true)
})

it('never combines a push to one fork with a PR from another', async () => {
  useStore.setState({ workspaces: { [workspace.id]: { ...workspace, origin } } })
  const client = fakeApi({ runGitStatus: vi.fn(async () => committed), runPRStatus: vi.fn(async () => none) })
  renderOpen(client, run({ id: 'different-head' }))
  await waitFor(() => expect(screen.getByRole('button', { name: 'Push and open pull request' })).toHaveProperty('disabled', false))
  fireEvent.click(screen.getByRole('button', { name: 'Change destination' }))
  fireEvent.change(screen.getByLabelText('PR head repository (owner/name)'), { target: { value: 'alice/project' } })
  fireEvent.click(screen.getByRole('button', { name: 'Discover existing PR' }))
  await screen.findByText(/No existing PR for this exact repository/)
  expect(screen.queryByRole('button', { name: 'Push and open pull request' })).toBeNull()
  expect(screen.getByRole('button', { name: 'Push only' })).toHaveProperty('disabled', false)
  expect(screen.getByRole('button', { name: 'Open pull request' })).toHaveProperty('disabled', false)
})

it('rechecks the checkout on reopen and drops the previous PR and edited head when Git switched branches', async () => {
  useStore.setState({ workspaces: { [workspace.id]: { ...workspace, origin } } })
  const client = fakeApi({
    runGitStatus: vi.fn().mockResolvedValueOnce(prCheckout).mockResolvedValue(committed),
    runPRStatus: vi.fn(async () => ({ ...none, pull_request: { ...pullRequest, ...startPR } })),
    runGitPush: vi.fn(async () => pushedTo({ remote: 'origin', repository: origin, head_branch: committed.branch })),
  })
  renderOpen(client, run({ id: 'switched', start_pr: startPR, working_branch: 'main' }))
  await screen.findByText(/Pushing updates #7/)
  fireEvent.click(screen.getByRole('button', { name: 'Change destination' }))
  fireEvent.change(screen.getByLabelText('Push head branch'), { target: { value: 'old' } })
  fireEvent.keyDown(document.activeElement ?? document.body, { key: 'Escape' })
  await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull())
  fireEvent.click(screen.getByRole('button', { name: 'Publish…' }))
  await waitFor(() => expect(destination().textContent).toContain(`Branch ${committed.branch}`))
  expect(destination().textContent).toContain(`Push to ${origin}`)
  expect(screen.queryByText(/Pushing updates #7/)).toBeNull()
  fireEvent.click(screen.getByRole('button', { name: 'Push branch' }))
  expect(client.runGitPush).toHaveBeenCalledWith({ run_id: 'switched', expected: reviewedState.state,
    target: { remote: 'origin', repository: origin, head_branch: committed.branch } })
})

it('keeps a push that landed on screen when the pull request then fails, and offers only the pull request next', async () => {
  useStore.setState({ workspaces: { [workspace.id]: { ...workspace, origin } } })
  const refusal = 'runrepo: gh exited 1: gh: Validation Failed (HTTP 422)'
  const client = fakeApi({
    runGitStatus: vi.fn(async () => committed),
    runGitPush: vi.fn(async () => pushedTo({ remote: 'origin', repository: origin, head_branch: status.branch })),
    runPRStatus: vi.fn(async () => none),
    runPRCreate: vi.fn(async () => ({
      ...none, created: false, reconciled: false, creation_uncertain: false, error: refusal, output: { exit_code: 1, stderr: 'gh: Validation Failed (HTTP 422)', truncated: false },
    })),
  })
  renderOpen(client)
  const action = await screen.findByRole('button', { name: 'Push and open pull request' })
  await waitFor(() => expect(action).toHaveProperty('disabled', false))
  fireEvent.click(action)

  const outcome = await screen.findByRole('region', { name: 'PR creation outcome' })
  expect(outcome.textContent).toContain('Created: no')
  expect(within(outcome).getByText(refusal).getAttribute('role')).toBe('alert')
  expect(screen.getByRole('region', { name: 'Push outcome' }).textContent).toContain('Pushed: yes')
  await waitFor(() => expect(screen.getByRole('button', { name: 'Open pull request' })).toHaveProperty('disabled', false))
  expect(screen.queryByRole('button', { name: 'Push and open pull request' })).toBeNull()
  expect(client.runGitPush).toHaveBeenCalledTimes(1)
})

it('shows the pull request a run already has in place of the fields to open one', async () => {
  useStore.setState({ workspaces: { [workspace.id]: { ...workspace, origin } } })
  const client = fakeApi({
    runGitStatus: vi.fn(async () => committed),
    runPRStatus: vi.fn(async () => ({ ...none, pull_request: { ...pullRequest, repository: 'fork/project', url: 'https://github.com/fork/project/pull/7' } })),
  })
  renderOpen(client)

  expect(await screen.findByRole('link', { name: '#7: fix the flaky scheduler test' })).toBeTruthy()
  expect(destination().textContent).toContain(`Open, fork/project:${status.branch} → fork/project:main`)
  expect(destination().textContent).toContain('Pushing updates #7')
  expect(screen.queryByLabelText('PR title')).toBeNull()
  expect(screen.getByRole('button', { name: 'Push branch' })).toHaveProperty('disabled', false)
  expect(screen.queryByRole('button', { name: 'Open pull request' })).toBeNull()
})

it('opens the fields with the reason when no destination is known, and pushes only to the exact URL picked', async () => {
  const server = '/srv/cloudfield/project.git'
  const client = fakeApi({
    runGitStatus: vi.fn(async () => ({ ...status, remotes: [...status.remotes!, { name: 'origin', fetch_urls: [server], push_urls: [server] }] })),
    runGitPush: vi.fn(async () => { throw new Error('run.git.push: remote rejected (protected branch hook declined)') }),
  })
  renderOpen(client)
  await screen.findByRole('checkbox', { name: 'Select selected.txt' })
  step('Push')

  expect(destination().textContent).toContain('This workspace sets no checkout Origin, so no destination is chosen for you.')
  expect(screen.getByRole('button', { name: 'Push branch' })).toHaveProperty('disabled', true)
  await pickOption(screen.getByRole('combobox', { name: 'Push remote' }), 'fork')
  await waitFor(() => expect(screen.getByRole('combobox', { name: 'Writable push URL' }).textContent).toBe('https://github.com/fork/project.git'))
  fireEvent.change(screen.getByLabelText('Push head branch'), { target: { value: 'reviewed' } })
  expect(destination().textContent).toContain(`Branch ${status.branch} → reviewed`)
  expect(destination().textContent).toContain(`Push to ${origin}`)
  const push = screen.getByRole('button', { name: 'Push only' })
  await waitFor(() => expect(push).toHaveProperty('disabled', false))
  fireEvent.click(push)

  const refused = await screen.findByText('run.git.push: remote rejected (protected branch hook declined)')
  expect(refused.getAttribute('role')).toBe('alert')
  expect(client.runGitPush).toHaveBeenCalledWith({
    run_id: run().id, expected: { branch: status.branch, head: status.head },
    target: { remote: 'fork', repository: 'https://github.com/fork/project.git', head_branch: 'reviewed' },
  })
  expect(screen.getByLabelText('Push head branch')).toHaveProperty('value', 'reviewed')
  expect(client.runPRStatus).not.toHaveBeenCalled()
})

it('keeps uncertain PR creation read-only with its exact target, across closing the dialog', async () => {
  const client = fakeApi({
    runGitStatus: vi.fn(async () => status),
    runPRStatus: vi.fn(async () => none),
    runPRCreate: vi.fn(async () => { throw new Error('connection lost after request') }),
  })
  renderOpen(client)
  await screen.findByRole('checkbox', { name: 'Select selected.txt' })
  step('Push')
  for (const [label, value] of [['PR repository (owner/name)', 'upstream/project'], ['PR base branch', 'main'], ['PR head repository (owner/name)', 'fork/project'], ['PR head branch', 'reviewed']]) {
    fireEvent.change(screen.getByLabelText(label), { target: { value } })
  }
  expect(client.runPRStatus).not.toHaveBeenCalled()
  fireEvent.click(screen.getByRole('button', { name: 'Discover existing PR' }))
  fireEvent.change(await screen.findByLabelText('PR title'), { target: { value: 'reviewed change' } })
  const create = screen.getByRole('button', { name: 'Open pull request' })
  await waitFor(() => expect(create).toHaveProperty('disabled', false))
  fireEvent.click(create)
  expect((await screen.findByText('connection lost after request')).getAttribute('role')).toBe('alert')

  fireEvent.keyDown(document.activeElement ?? document.body, { key: 'Escape' })
  await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull())
  const opener = screen.getByRole('button', { name: 'Publish…' })
  expect(document.activeElement).toBe(opener)
  fireEvent.click(opener)
  step('Push')

  const reconcile = await screen.findByRole('button', { name: 'Reconcile PR read-only' })
  expect(screen.getByLabelText('PR head repository (owner/name)').closest('fieldset')).toHaveProperty('disabled', true)
  expect(screen.queryByRole('button', { name: 'Open pull request' })).toBeNull()
  fireEvent.click(reconcile)
  await waitFor(() => expect(client.runPRStatus).toHaveBeenCalledTimes(2))
  await waitFor(() => expect(screen.getByRole('button', { name: 'Reconcile PR read-only' })).toHaveProperty('disabled', false))
  expect(screen.getByLabelText('PR head branch')).toHaveProperty('value', 'reviewed')
  expect(client.runPRCreate).toHaveBeenCalledTimes(1)
})

it('keeps following the checkout in every field the member did not edit', async () => {
  useStore.setState({ workspaces: { [workspace.id]: { ...workspace, origin } } })
  const mine = 'https://github.com/mine/project.git'
  const remotes = [...committed.remotes!, { name: 'mine', fetch_urls: [mine], push_urls: [mine] }]
  const client = fakeApi({
    runGitStatus: vi.fn().mockResolvedValueOnce({ ...committed, remotes }).mockResolvedValue({ ...committed, remotes, branch: 'feat/next', head: 'b'.repeat(40) }),
    runPRStatus: vi.fn(async () => none),
  })
  renderOpen(client)
  fireEvent.click(await screen.findByRole('button', { name: 'Change destination' }))
  await pickOption(screen.getByRole('combobox', { name: 'Push remote' }), 'mine')
  await waitFor(() => expect(screen.getByRole('combobox', { name: 'Writable push URL' }).textContent).toBe(mine))
  expect(screen.getByLabelText('Push head branch')).toHaveProperty('value', status.branch)

  fireEvent.click(screen.getByRole('button', { name: 'Refresh status' }))
  await waitFor(() => expect(screen.getByLabelText('Push head branch')).toHaveProperty('value', 'feat/next'))
  expect(screen.getByRole('combobox', { name: 'Push remote' }).textContent).toBe('mine')
  expect(screen.getByLabelText('PR head repository (owner/name)')).toHaveProperty('value', 'mine/project')
  expect(screen.getByLabelText('PR head branch')).toHaveProperty('value', 'feat/next')
})

it('reconciles the exact target of an uncertain creation, whatever the push fields say afterwards', async () => {
  useStore.setState({ workspaces: { [workspace.id]: { ...workspace, origin } } })
  const client = fakeApi({
    runGitStatus: vi.fn(async () => committed),
    runGitPush: vi.fn(async () => pushedTo({ remote: 'origin', repository: origin, head_branch: status.branch })),
    runPRStatus: vi.fn(async () => none),
    runPRCreate: vi.fn(async () => { throw new Error('connection lost after request') }),
  })
  renderOpen(client)
  const action = await screen.findByRole('button', { name: 'Push and open pull request' })
  await waitFor(() => expect(action).toHaveProperty('disabled', false))
  fireEvent.click(action)

  const reconcile = await screen.findByRole('button', { name: 'Reconcile PR read-only' })
  await waitFor(() => expect(reconcile).toHaveProperty('disabled', false))
  expect(screen.getByRole('region', { name: 'Push outcome' }).textContent).toContain('Pushed: yes')
  fireEvent.change(screen.getByLabelText('Push head branch'), { target: { value: 'elsewhere' } })
  expect(screen.getByLabelText('PR head branch')).toHaveProperty('value', status.branch)
  fireEvent.click(reconcile)
  await waitFor(() => expect(client.runPRStatus).toHaveBeenCalledTimes(2))
  expect(vi.mocked(client.runPRStatus).mock.lastCall![0].target).toEqual({
    repository: 'fork/project', base_branch: 'main', head_repository: 'fork/project', head_branch: status.branch,
  })
})
