import { act, cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { api } from '@/lib/api'
import type { RecordedPullRequest, RunGitStatusResult, RunPRFeedbackResult, RunPullRequest } from '@/lib/types'
import type { AgentTerminal } from '@/routes/run/agent-terminal'
import { RunBranches } from '@/routes/run/branches'
import { useRunPullRequest } from '@/routes/run/pull-request'
import { byRank, joinPullRequests, useRecordedPullRequestReads } from '@/routes/run/session-pull-requests'
import { useStore } from '@/store'
import { toRecord } from '@/store/runs'
import { bob, run, serverInfo, workspace } from '@/test/fixtures'

vi.mock('@/lib/api', async () => {
  const { fakeApi } = await import('@/test/fixtures')
  return { api: fakeApi(), API_BASE: '/api/v1', ApiError: Error }
})

const output = { exit_code: 0, truncated: false }
const origin = 'git@github.com:acme/app.git'
const docs = { ...workspace, id: 'wsp_docs', name: 'docs-site' }
const agent = { localControl: true, steerable: true, controlUnavailable: false } as AgentTerminal
const nav = { go: vi.fn(), reveal: vi.fn(), focusComposer: vi.fn(), focusRequest: vi.fn() }
const old = '2026-08-14T10:00:00Z'

function status(branch: string): RunGitStatusResult {
  return {
    branch, head: 'a'.repeat(40), detached: false, unborn: false, changes: [], truncated: false,
    account_member_id: serverInfo.member.id, account_name: 'Alice', identity: 'alice',
    remotes: [{ name: 'origin', fetch_urls: [origin], push_urls: [origin] }], output,
  }
}

function tracked(number: number, over: Partial<RunPullRequest> = {}): RunPRFeedbackResult {
  return {
    identity: 'alice', account_member_id: serverInfo.member.id, checks: [{ name: 'lint', status: 'completed', conclusion: 'failure' }],
    comments: [], reviews: [], review_comments: [], truncated: false, output,
    pull_request: {
      number, url: `https://github.com/acme/app/pull/${number}`, state: 'open', title: 'Retry uploads', draft: false, repository: 'acme/app',
      base_branch: 'main', head_repository: 'acme/app', head_branch: 'fix/retry', head_oid: 'a'.repeat(40), ...over,
    },
  }
}

function recorded(number: number, over: Partial<RecordedPullRequest> = {}): RecordedPullRequest {
  return { repository: 'acme/app', number, url: `https://github.com/acme/app/pull/${number}`, state: 'merged', checked_at: old, title: `Change ${number}`, ...over }
}

function Harness({ record }: { record: ReturnType<typeof toRecord> }) {
  useRecordedPullRequestReads(record)
  const pullRequest = useRunPullRequest(record, agent, 'Claude Code', nav)
  return <>{pullRequest.panel}<RunBranches run={record} pullRequest={pullRequest} nav={nav} inset={false} /></>
}

let sequence = 0
function renderFor(prs: RecordedPullRequest[], over: Parameters<typeof run>[0] = {}) {
  const record = toRecord(run({ id: `run_branches_${++sequence}`, ...over }))
  useStore.setState({ runs: { [record.id]: record } })
  vi.mocked(api.runWithPullRequests).mockResolvedValue({ run: record, pull_requests: prs })
  render(<Harness record={record} />)
  return record
}

const titles = (list: HTMLElement) => within(list).getAllByRole('link').map((link) => link.textContent)

beforeEach(() => {
  vi.clearAllMocks()
  useStore.setState({
    info: serverInfo, detailsFolded: {}, capabilities: { gateway: 'remote', methods: ['*'], ws: [] },
    workspaces: { [workspace.id]: { ...workspace, origin }, [docs.id]: { ...docs, origin: 'git@github.com:acme/docs.git' } },
  })
  vi.mocked(api.runGitStatus).mockResolvedValue(status('fix/retry'))
  vi.mocked(api.runPRFeedback).mockResolvedValue({ ...tracked(7), pull_request: null })
})

it('joins the tracked pull request into the recorded ones by repository and number, tracked fields first', () => {
  const live = { ...tracked(7).pull_request!, checks: { tone: 'failed' as const, text: '1 failing' } }
  const joined = joinPullRequests([recorded(9, { state: 'open' }), recorded(7, { repository: 'Acme/App', state: 'open', title: 'Old title' })], [live])
  expect(joined.map((pr) => [pr.number, pr.title, pr.checked_at])).toEqual([[9, 'Change 9', old], [7, 'Retry uploads', old]])
  expect(joinPullRequests([recorded(9)], [live]).map((pr) => pr.number)).toEqual([7, 9])
  const start = { repository: 'Acme/App', number: 7, title: 'Retry', head_repository: 'alice/app', head_branch: 'fix/retry', base_branch: 'main' }
  expect(joinPullRequests([recorded(9)], [live], start).map((pr) => pr.number)).toEqual([7, 9])
  expect(joinPullRequests([recorded(9)], [], start).map((pr) => pr.number)).toEqual([9, 7])
  expect([recorded(3), recorded(9, { state: 'open' }), { ...live, number: 8 }].sort(byRank).map((pr) => pr.number)).toEqual([8, 9, 3])
})

it('requires an explicit new workspace branch before sharing a private saved tip', async () => {
  useStore.setState({ info: { ...serverInfo, features: ['branch-start'] } })
  const saved = { branch: 'assets/launch', commit: 'a'.repeat(40) }
  vi.mocked(api.savedBranches).mockResolvedValueOnce([saved])
  const session = renderFor([], { member_id: serverInfo.member.id, status: 'completed', sandbox: { state: 'none' } })
  fireEvent.click(await screen.findByText('Saved branches (1)'))
  fireEvent.click(screen.getByRole('button', { name: 'Restore…' }))
  expect(api.restoreBranch).not.toHaveBeenCalled()
  fireEvent.change(screen.getByLabelText('New workspace branch'), { target: { value: 'recovery/images' } })
  fireEvent.click(screen.getByRole('button', { name: 'Create branch' }))
  expect(api.restoreBranch).toHaveBeenCalledWith(session.id, saved, 'recovery/images', undefined)
  expect(await screen.findByText('recovery/images')).toBeDefined()
})

describe('folded', () => {
  const saved = { branch: 'assets/launch', commit: 'a'.repeat(40) }
  const ended = { member_id: serverInfo.member.id, status: 'completed' as const, sandbox: { state: 'none' as const } }
  const title = () => screen.getByRole('button', { name: 'Branch and pull requests' })

  beforeEach(() => useStore.setState({ info: { ...serverInfo, features: ['branch-start'] } }))

  it('still reads the saved branches, and shows a failed read with its Retry', async () => {
    useStore.setState({ detailsFolded: { 'details-branches': true } })
    vi.mocked(api.savedBranches).mockRejectedValueOnce(new Error('store is closed')).mockResolvedValueOnce([saved])
    renderFor([], ended)
    expect((await screen.findByRole('alert')).textContent).toContain('Could not read saved branches: store is closed')
    fireEvent.click(screen.getByRole('button', { name: 'Retry' }))
    await waitFor(() => expect(api.savedBranches).toHaveBeenCalledTimes(2))
    expect(screen.queryByRole('alert')).toBeNull()
    fireEvent.click(title())
    expect(await screen.findByText('Saved branches (1)')).toBeDefined()
  })

  it('shows a restore that fails after the fold, and unfolds on its name and error', async () => {
    let refuse!: (cause: Error) => void
    vi.mocked(api.savedBranches).mockResolvedValueOnce([saved])
    vi.mocked(api.restoreBranch).mockImplementationOnce(() => new Promise((_, reject) => { refuse = reject }))
    renderFor([], ended)
    fireEvent.click(await screen.findByText('Saved branches (1)'))
    fireEvent.click(screen.getByRole('button', { name: 'Restore…' }))
    fireEvent.change(screen.getByLabelText('New workspace branch'), { target: { value: 'main' } })
    fireEvent.click(screen.getByRole('button', { name: 'Create branch' }))
    fireEvent.click(title())
    expect(screen.queryByRole('alert')).toBeNull()
    await act(async () => refuse(new Error('branch main exists')))
    expect(screen.getByRole('alert').textContent).toBe('Could not restore assets/launch: branch main exists')
    fireEvent.click(title())
    expect(screen.getByRole('alert').textContent).toBe('branch main exists')
    expect(screen.getByLabelText('New workspace branch')).toHaveProperty('value', 'main')
    expect(screen.getByRole('alert').closest('details')).toHaveProperty('open', true)
  })

  it('names the repo whose saved branches could not be read', async () => {
    useStore.setState({ detailsFolded: { 'details-branches': true } })
    vi.mocked(api.savedBranches).mockResolvedValueOnce([]).mockRejectedValueOnce(new Error('store is closed'))
    renderFor([], {
      ...ended,
      repos: [
        { workspace_id: workspace.id, name: workspace.name, path: '/workspace', branch: 'cloudfield/run-multi', primary: true },
        { workspace_id: docs.id, name: docs.name, path: '/repos/docs-site', branch: 'cloudfield/run-multi', primary: false },
      ],
    })
    expect((await screen.findByRole('alert')).textContent).toContain('Could not read saved branches in docs-site: store is closed')
  })
})

it('names a base branch only when it is not the repo\'s, falling back to the workspace setting', async () => {
  renderFor([recorded(9, { state: 'open', head_branch: 'fix/docs', base_branch: workspace.base_branch })], { base_branch: undefined })
  const list = await screen.findByRole('list', { name: 'Pull requests' })
  expect(within(list).getByRole('listitem').textContent).not.toContain(' into ')
})

it('lists the tracked pull request with its checks, then the other open ones, then the newest finished ones', async () => {
  vi.mocked(api.runPRFeedback).mockResolvedValue(tracked(7))
  renderFor([
    recorded(9, { state: 'open', draft: true, head_branch: 'fix/docs', base_branch: 'release' }),
    recorded(8),
    recorded(7, { repository: 'Acme/App', state: 'open', title: 'Old title' }),
    recorded(6, { state: 'closed', head_branch: 'fix/old', base_branch: 'main' }),
    recorded(5),
    recorded(4),
    recorded(3),
  ], { base_branch: 'main' })

  const list = await screen.findByRole('list', { name: 'Pull requests' })
  await waitFor(() => expect(titles(list)).toEqual(['Retry uploads', 'Change 9', 'Change 8', 'Change 6', 'Change 5']))
  expect(within(list).getByRole('link', { name: 'Pull request #7 on GitHub: Retry uploads' })).toHaveProperty('href', 'https://github.com/acme/app/pull/7')
  expect(within(list).getAllByRole('listitem')[1]!.textContent).toMatch(/^Change 9#9fix\/docs into release \/ Draft \/ checked .+ ago$/)
  expect(within(list).getByRole('img', { name: 'Closed' })).toBeTruthy()

  fireEvent.click(screen.getByRole('button', { name: 'Show 2 earlier' }))
  expect(titles(list)).toEqual(['Retry uploads', 'Change 9', 'Change 8', 'Change 6', 'Change 5', 'Change 4', 'Change 3'])
  expect(screen.queryByRole('button', { name: /earlier/ })).toBeNull()

  fireEvent.click(within(list).getByRole('button', { name: '1 failing' }))
  expect(await screen.findByRole('dialog', { name: 'Pull request #7' })).toBeTruthy()
})

it('shows the checks as text on a touch screen, where the title takes the tap', async () => {
  const original = window.matchMedia
  window.matchMedia = ((query: string) => ({ ...original(query), matches: query === '(pointer: coarse)' })) as typeof window.matchMedia
  try {
    vi.mocked(api.runPRFeedback).mockResolvedValue(tracked(7))
    renderFor([recorded(7, { state: 'open' })])
    const list = await screen.findByRole('list', { name: 'Pull requests' })
    await waitFor(() => expect(within(list).getByText('1 failing')).toBeTruthy())
    expect(within(list).queryByRole('button')).toBeNull()
  } finally {
    window.matchMedia = original
  }
})

it.each([[2, 2, null], [4, 4, null], [10, 3, 'Show 7 earlier']])('shows %i finished pull requests as %i rows', async (count, rows, more) => {
  renderFor(Array.from({ length: count }, (_, i) => recorded(100 - i)))
  const list = await screen.findByRole('list', { name: 'Pull requests' })
  expect(within(list).getAllByRole('listitem')).toHaveLength(rows)
  expect(screen.queryByRole('button', { name: /earlier/ })?.textContent ?? null).toBe(more)
})

it('copies the live checkout separately from the backup even without a GitHub remote', async () => {
  vi.mocked(api.runGitStatus).mockResolvedValue({ ...status('fix/elsewhere'), remotes: [] })
  const record = renderFor([], { working_branch: 'fix/old', last_commit: 'b'.repeat(40), last_commit_at: old })
  const section = within(await screen.findByRole('region', { name: 'Branch and pull requests' }))
  expect(await section.findByRole('button', { name: 'Copy branch fix/elsewhere' })).toBeTruthy()
  expect(section.getByText('bbbbbbbb')).toBeTruthy()
  expect(section.getByText('Backup').nextElementSibling?.textContent).toBe(record.branch)
  expect(section.queryByRole('list')).toBeNull()
})

it('shows a detached checkout instead of offering to copy HEAD or calling the backup current', async () => {
  vi.mocked(api.runGitStatus).mockResolvedValue({ ...status(''), detached: true })
  const record = renderFor([], { working_branch: 'fix/old' })
  expect(await screen.findByText('Detached HEAD')).toBeTruthy()
  expect(screen.queryByRole('button', { name: /^Copy branch/ })).toBeNull()
  expect(screen.getByRole('button', { name: `Copy Cloudfield backup ${record.branch}` })).toBeTruthy()
})

it('identifies the fork and target at launch without querying a sleeping checkout', async () => {
  renderFor([], {
    sandbox: { state: 'asleep' }, working_branch: 'review', base_commit: 'c'.repeat(40),
    start_pr: { repository: 'acme/app', number: 7, title: 'Fix login', head_repository: 'alice/app', head_branch: 'fix/login', base_branch: 'release' },
  })
  expect(await screen.findByRole('button', { name: 'Copy branch review' })).toBeTruthy()
  expect(screen.getByRole('link', { name: 'acme/app#7' })).toHaveProperty('href', 'https://github.com/acme/app/pull/7')
  expect(screen.getByText('alice/app:fix/login → release')).toBeTruthy()
  expect(screen.getByText('cccccccc')).toBeTruthy()
  expect(api.runGitStatus).not.toHaveBeenCalled()
  expect(api.runPRFeedback).not.toHaveBeenCalled()
})

it('wraps a long branch name in full instead of cutting it short', async () => {
  const branch = 'feature/billing/round-invoice-totals-to-cents-and-keep-the-tests-passing'
  renderFor([], { branch, status: 'completed' })
  const name = within(await screen.findByRole('button', { name: `Copy branch ${branch}` })).getByText(branch)
  expect(name.className).not.toMatch(/\btruncate\b/)
  expect(name.textContent).toBe(branch)
  expect(name.closest('button')!.className).toMatch(/\bwhitespace-normal\b/)
  // The copy icon sits by the first line, beside the Branch label, not by the middle of the name.
  expect(name.closest('button')!.className).toMatch(/(^| )items-start( |$)/)
})

it('groups a multi-repo session by repo, each with its changes and its own checks', async () => {
  const url = 'https://github.com/acme/docs/pull/4'
  vi.mocked(api.runPRFeedback).mockImplementation(async ({ repo }) => (repo ? tracked(4, { repository: 'acme/docs', url }) : { ...tracked(7), pull_request: null }))
  renderFor([recorded(4, { repo: docs.id, repository: 'acme/docs', url }), recorded(3, { repo: docs.id, repository: 'acme/docs', url: 'https://github.com/acme/docs/pull/3' })], {
    repos: [
      { workspace_id: workspace.id, name: workspace.name, path: '/workspace', branch: 'cloudfield/run-multi', primary: true },
      { workspace_id: docs.id, name: docs.name, path: '/repos/docs-site', branch: 'cloudfield/run-multi', primary: false },
    ],
  })
  const section = within(await screen.findByRole('region', { name: 'Branches and pull requests' }))
  expect(section.getAllByRole('heading', { level: 3 }).map((heading) => heading.textContent)).toEqual([workspace.name, docs.name])
  const list = await section.findByRole('list', { name: 'Pull requests in docs-site' })
  await waitFor(() => expect(titles(list)).toEqual(['Retry uploads', 'Change 3']))
  expect(section.queryByRole('list', { name: `Pull requests in ${workspace.name}` })).toBeNull()
  fireEvent.click(section.getByRole('button', { name: 'Open changes in docs-site' }))
  expect(nav.go).toHaveBeenCalledWith('changes', undefined, { repo: docs.id })
  fireEvent.click(within(list).getByRole('button', { name: '1 failing' }))
  expect(await screen.findByRole('dialog', { name: 'Pull request #4' })).toBeTruthy()
})

it('reads again on a run.pr event for the session', async () => {
  const record = renderFor([])
  await waitFor(() => expect(api.runWithPullRequests).toHaveBeenCalledTimes(1))
  vi.mocked(api.runWithPullRequests).mockResolvedValue({ run: record, pull_requests: [recorded(3)] })
  act(() => useStore.getState().bumpWorkflowSignal('prSeq', record.id))
  expect(await screen.findByRole('link', { name: 'Pull request #3 on GitHub: Change 3' })).toBeTruthy()
  act(() => useStore.getState().bumpWorkflowSignal('prSeq', 'run_other'))
  expect(api.runWithPullRequests).toHaveBeenCalledTimes(2)
})

it('asks GitHub again, once per repo and visit, about an ended session\'s open pull requests checked over 10 minutes ago', async () => {
  const site = { ...docs, id: 'wsp_site', name: 'site' }
  const record = renderFor([
    recorded(5, { state: 'open' }),
    recorded(4, { state: 'open' }),
    recorded(3, { state: 'open', repo: docs.id }),
    recorded(2, { state: 'open', repo: site.id, checked_at: new Date().toISOString() }),
  ], {
    status: 'completed',
    repos: [
      { workspace_id: workspace.id, name: workspace.name, path: '/workspace', branch: 'cloudfield/run-multi', primary: true },
      { workspace_id: docs.id, name: docs.name, path: '/repos/docs-site', branch: 'cloudfield/run-multi', primary: false },
      { workspace_id: site.id, name: site.name, path: '/repos/site', branch: 'cloudfield/run-multi', primary: false },
    ],
  })
  await waitFor(() => expect(api.runWithPullRequests).toHaveBeenCalledTimes(3))
  expect(vi.mocked(api.runPRStatus).mock.calls).toEqual([[{ run_id: record.id }], [{ run_id: record.id, repo: docs.id }]])
})

it('refreshes an ended session you launched or pay for, and leaves the others to their account', async () => {
  const ended = { status: 'completed' as const }
  for (const over of [{ member_id: bob.id, account_member_id: bob.id }, { launched_by: bob.id, account_member_id: bob.id }]) {
    renderFor([recorded(5, { state: 'open' })], { ...ended, ...over })
    await screen.findByRole('list', { name: 'Pull requests' })
    cleanup()
  }
  expect(api.runPRStatus).not.toHaveBeenCalled()
  const launched = renderFor([recorded(5, { state: 'open' })], { ...ended, account_member_id: bob.id })
  await waitFor(() => expect(api.runPRStatus).toHaveBeenCalledWith({ run_id: launched.id }))
  cleanup()
  const paid = renderFor([recorded(5, { state: 'open' })], { ...ended, member_id: bob.id })
  await waitFor(() => expect(api.runPRStatus).toHaveBeenCalledWith({ run_id: paid.id }))
})
