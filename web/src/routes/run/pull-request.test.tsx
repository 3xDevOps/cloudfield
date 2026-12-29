import { act, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { api } from '@/lib/api'
import type { RecordedPullRequest, RunGitStatusResult, RunPRCheck, RunPRFeedbackResult, RunPullRequest as PullRequest } from '@/lib/types'
import { refreshPullRequest } from '@/routes/diff/publish-pr'
import { githubRepository } from '@/routes/diff/publish-target'
import type { AgentTerminal } from '@/routes/run/agent-terminal'
import { useRunPullRequest } from '@/routes/run/pull-request'
import { leadPullRequest, useRecordedPullRequestReads, type SessionPullRequest } from '@/routes/run/session-pull-requests'
import { useStore } from '@/store'
import { toRecord } from '@/store/runs'
import { bob, run, serverInfo, workspace } from '@/test/fixtures'

vi.mock('@/lib/api', async () => {
  const { fakeApi } = await import('@/test/fixtures')
  return { api: fakeApi(), API_BASE: '/api/v1', ApiError: Error }
})

const output = { exit_code: 0, truncated: false }
const origin = 'git@github.com:acme/app.git'
const status: RunGitStatusResult = {
  branch: 'cloudfield/run-1-checkout', head: 'a'.repeat(40), detached: false, unborn: false, changes: [], truncated: false,
  account_member_id: serverInfo.member.id, account_name: 'Alice', identity: 'alice',
  remotes: [{ name: 'origin', fetch_urls: [origin], push_urls: [origin] }], output,
}
const pullRequest: PullRequest = {
  number: 7, url: 'https://github.com/acme/app/pull/7', state: 'open', title: 'Retry uploads', draft: false,
  repository: 'acme/app', base_branch: 'main', head_repository: 'acme/app', head_branch: status.branch, head_oid: status.head,
}
const lint: RunPRCheck = { name: 'lint', status: 'completed', conclusion: 'failure', url: 'https://github.com/acme/app/actions/runs/1/job/2' }

function feedback(over: Partial<RunPRFeedbackResult> = {}): RunPRFeedbackResult {
  return {
    identity: 'alice', account_member_id: serverInfo.member.id, pull_request: pullRequest, checks: [], comments: [], reviews: [], review_comments: [],
    truncated: false, output, ...over,
  }
}

const agent = {
  localControl: true,
  roomControl: { has_control: true, control_session_id: 'ctl', control_generation: 3 },
  steerable: true,
  controlUnavailable: false,
} as AgentTerminal
const nav = { go: vi.fn(), reveal: vi.fn(), focusComposer: vi.fn(), focusRequest: vi.fn() }

/** Without `row` it is the header on a phone while the composer has focus: the view-switch row is gone. */
function Element({ record, agent: terminal = agent, row = true }: { record: ReturnType<typeof toRecord>; agent?: AgentTerminal; row?: boolean }) {
  const pullRequest = useRunPullRequest(record, terminal, 'Claude Code', nav)
  return <>{row && pullRequest.status}{pullRequest.panel}</>
}

let sequence = 0
function renderFor(over: Parameters<typeof run>[0] = {}) {
  const record = toRecord(run({ id: `run_pr_${++sequence}`, ...over }))
  useStore.setState({ runs: { [record.id]: record } })
  render(<Element record={record} />)
  return record
}

beforeEach(() => {
  vi.clearAllMocks()
  useStore.setState({
    info: serverInfo, capabilities: { gateway: 'remote', methods: ['*'], ws: [] },
    workspaces: { [workspace.id]: { ...workspace, origin } },
  })
  vi.mocked(api.runGitStatus).mockResolvedValue(status)
})

it('shows the pull request with its failing checks, and sends one check or one comment to the agent', async () => {
  vi.mocked(api.runPRFeedback).mockResolvedValue(feedback({
    checks: [
      { name: 'docs', status: 'completed', conclusion: 'success' },
      { name: 'build', status: 'in_progress' },
      lint,
      { name: 'ci/legacy', status: 'COMPLETED', conclusion: 'success' },
    ],
    review_comments: [{
      id: 'r1', review_id: 'v1', author: 'bob', body: 'Cap the retries.', url: 'https://github.com/acme/app/pull/7#discussion_r1',
      created_at: '2026-08-14T10:03:00Z', path: 'upload.go', line: 42, side: 'RIGHT', commit_oid: status.head,
    }],
  }))
  const record = renderFor()

  const element = within(await screen.findByRole('group', { name: 'Pull request' }))
  expect(element.getByRole('link', { name: 'Pull request #7 on GitHub' })).toHaveProperty('href', pullRequest.url)
  expect(api.runPRFeedback).toHaveBeenCalledWith({
    run_id: record.id, expected: { branch: status.branch, head: status.head }, limit: 100,
    target: { repository: 'acme/app', base_branch: 'main', head_repository: 'acme/app', head_branch: status.branch },
  })
  fireEvent.click(element.getByRole('button', { name: '1 failing' }))

  const panel = within(await screen.findByRole('dialog', { name: 'Pull request #7' }))
  const checks = within(panel.getByRole('region', { name: 'Checks' }))
  expect(checks.getByText('1 failing / 1 running / 2 passed')).toBeTruthy()
  expect(checks.getAllByRole('listitem').map((item) => item.textContent)).toEqual(['lint: failureSend to agent', 'build: in progress'])
  fireEvent.click(checks.getByRole('button', { name: 'Send to agent' }))
  expect(await checks.findByRole('status')).toHaveProperty('textContent', 'Sent 1 check to Claude Code. Open the chat')
  expect(vi.mocked(api.runRoomPost).mock.calls[0][0]).toMatchObject({
    run_id: record.id, kind: 'steer_request', control_session_id: 'ctl', control_generation: 3,
    body: `GitHub feedback on acme/app#7 (${pullRequest.url}), acme/app:${status.branch} → main, head ${status.head}:\n\nFailing check: lint\nConclusion: failure\n${lint.url}`,
  })

  const comments = within(panel.getByRole('region', { name: 'Review comments' }))
  expect(comments.getByText('upload.go:42')).toBeTruthy()
  fireEvent.click(comments.getByRole('button', { name: 'Send to agent' }))
  await comments.findByRole('status')
  expect(vi.mocked(api.runRoomPost).mock.calls[1][0].body).toContain('Inline review by bob: upload.go:42 (RIGHT)\nCap the retries.')
})

it('offers the same pull request as a More item that opens its checks, for a header too narrow for the row', async () => {
  vi.mocked(api.runPRFeedback).mockResolvedValue(feedback({ checks: [lint] }))
  const record = toRecord(run({ id: 'run_pr_more' }))
  useStore.setState({ runs: { [record.id]: record } })
  function Narrow() {
    const { more, panel } = useRunPullRequest(record, agent, 'Claude Code', nav)
    return <>{panel}{more.map((item) => <button key={item.id} onClick={() => item.onSelect(null)}>{item.label}: {item.description}</button>)}</>
  }
  render(<Narrow />)
  fireEvent.click(await screen.findByRole('button', { name: 'Pull request #7: 1 failing' }))
  expect(await screen.findByRole('dialog', { name: 'Pull request #7' })).toBeTruthy()
})

const docs: RunPRCheck = { name: 'docs', status: 'completed', conclusion: 'success' }

it.each<[Partial<RunPRFeedbackResult>, string]>([
  [{ checks: [{ name: 'build', status: 'queued' }, docs] }, 'Checks running'],
  [{ checks: [{ name: 'docs', status: 'completed', conclusion: 'skipped' }] }, 'Checks passed'],
  [{ checks: [] }, 'No checks'],
  [{ checks: [docs], truncated: true }, 'Checks passed'],
  [{ checks: [docs], error: 'runrepo: gh exited 1: HTTP 502' }, 'Checks incomplete'],
  [{ checks: Array<RunPRCheck>(100).fill(docs), truncated: true }, 'Checks incomplete'],
  [{ checks: [docs, lint], error: 'runrepo: gh exited 1: HTTP 502' }, '1 failing'],
])('summarises checks %#', async (over, label) => {
  vi.mocked(api.runPRFeedback).mockResolvedValue(feedback(over))
  renderFor()
  expect(await screen.findByRole('button', { name: label })).toBeTruthy()
})

it('keeps the words of a summary with no mark in sight at every width, so the checks button is never blank', async () => {
  vi.mocked(api.runPRFeedback).mockResolvedValue(feedback({ checks: [] }))
  renderFor()
  const button = await screen.findByRole('button', { name: 'No checks' })
  expect(button.querySelector('[data-slot="status-mark"]')).toBeNull()
  expect(within(button).getByText('No checks').className).not.toContain('sr-only')
})

it('keeps the server’s error on the row whose send it refused', async () => {
  vi.mocked(api.runPRFeedback).mockResolvedValue(feedback({ checks: [lint] }))
  vi.mocked(api.runRoomPost).mockRejectedValueOnce(new Error('run.room.post: session is not accepting messages'))
  renderFor()
  fireEvent.click(await screen.findByRole('button', { name: '1 failing' }))
  const panel = within(await screen.findByRole('dialog'))
  fireEvent.click(panel.getByRole('button', { name: 'Send to agent' }))
  expect((await panel.findByRole('alert')).textContent).toBe('run.room.post: session is not accepting messages')
  expect(panel.getByRole('button', { name: 'Send to agent' })).toHaveProperty('disabled', false)
})

it('says why nothing can be sent to a run the member may not message', async () => {
  useStore.setState({ info: { ...serverInfo, member: bob } })
  vi.mocked(api.runPRFeedback).mockResolvedValue(feedback({ checks: [lint] }))
  renderFor({ protected: true })
  fireEvent.click(await screen.findByRole('button', { name: '1 failing' }))
  const panel = within(await screen.findByRole('dialog'))
  expect(panel.getByText('This session is protected: only its owner or an admin can message the agent.')).toBeTruthy()
  expect(panel.getByRole('button', { name: 'Send to agent' })).toHaveProperty('disabled', true)
})

it('shows nothing without a pull request, and reads nothing once the run has finished', async () => {
  vi.mocked(api.runPRFeedback).mockResolvedValue(feedback({ pull_request: null }))
  renderFor()
  await waitFor(() => expect(api.runPRFeedback).toHaveBeenCalledTimes(1))
  expect(screen.queryByRole('group', { name: 'Pull request' })).toBeNull()

  vi.clearAllMocks()
  renderFor({ status: 'merged' })
  await Promise.resolve()
  expect(api.runGitStatus).not.toHaveBeenCalled()
})

it('reads nothing from the branch of an open session with no sandbox, and shows the pull request it recorded', async () => {
  const record = toRecord(run({ id: 'run_pr_released', status: 'needs-attention', sandbox: { state: 'none', released_at: '2026-08-14T10:30:00Z' } }))
  useStore.setState({ runs: { [record.id]: record } })
  vi.mocked(api.runWithPullRequests).mockResolvedValue({ run: record, pull_requests: [{ repository: 'acme/app', number: 8, url: 'https://github.com/acme/app/pull/8', state: 'open', checked_at: '2026-08-14T10:00:00Z' }] })
  function Header() {
    useRecordedPullRequestReads(record)
    return useRunPullRequest(record, agent, 'Claude Code', nav).status
  }
  render(<Header />)

  const group = within(await screen.findByRole('group', { name: 'Pull request' }))
  expect(group.getByRole('link', { name: 'Pull request #8 on GitHub' })).toBeTruthy()
  expect(group.getByText('Open')).toBeTruthy()
  expect(api.runGitStatus).not.toHaveBeenCalled()
  expect(api.runPRFeedback).not.toHaveBeenCalled()
})

it('asks again from the checkout once its branch or HEAD has moved', async () => {
  const record = toRecord(run({ id: 'run_pr_moved' }))
  vi.mocked(api.runPRFeedback).mockResolvedValue(feedback())
  await refreshPullRequest(record)
  await refreshPullRequest(record)
  expect(api.runGitStatus).toHaveBeenCalledTimes(1)

  const moved = { branch: 'feat/retry', head: 'b'.repeat(40) }
  vi.mocked(api.runGitStatus).mockResolvedValue({ ...status, ...moved })
  vi.mocked(api.runPRFeedback).mockResolvedValueOnce(feedback({ pull_request: null, error: 'runrepo: branch or HEAD changed; refresh before acting', actual: moved }))
  await refreshPullRequest(record)
  expect(api.runGitStatus).toHaveBeenCalledTimes(2)
  expect(vi.mocked(api.runPRFeedback).mock.lastCall![0]).toMatchObject({ expected: moved, target: { head_branch: 'feat/retry' } })
})

it('reads owner/name from the GitHub remote forms git accepts, and from nothing else', () => {
  expect([
    'https://github.com/acme/app.git', 'https://github.com/acme/app', 'https://user@github.com/acme/app.git/',
    'git@github.com:acme/app.git', 'ssh://git@github.com/acme/app',
  ].map(githubRepository)).toEqual(Array(5).fill('acme/app'))
  expect(['https://gitlab.com/acme/app.git', '/srv/cloudfield/app.git', 'https://github.com/acme', undefined].map(githubRepository)).toEqual(['', '', '', ''])
})

it('reserves a send while control is on its way, and frees the rows when it never arrives', async () => {
  vi.mocked(api.runPRFeedback).mockResolvedValue(feedback({ checks: [lint, { ...lint, name: 'test' }] }))
  const waiting = { ...agent, localControl: false, roomControl: undefined, session: { takeControl: vi.fn() } } as unknown as AgentTerminal
  const record = toRecord(run({ id: 'run_pr_control' }))
  useStore.setState({ runs: { [record.id]: record } })
  const view = render(<Element record={record} agent={waiting} />)
  fireEvent.click(await screen.findByRole('button', { name: '2 failing' }))
  const panel = within(await screen.findByRole('dialog'))

  vi.useFakeTimers()
  try {
    const [first, second] = panel.getAllByRole('button', { name: 'Send to agent' })
    fireEvent.click(first)
    expect(waiting.session.takeControl).toHaveBeenCalledTimes(1)
    expect(second).toHaveProperty('disabled', true)
    act(() => void vi.advanceTimersByTime(10_500))
    expect(panel.getByRole('alert').textContent).toBe('Control of the session did not arrive, so nothing was sent.')
    expect(api.runRoomPost).not.toHaveBeenCalled()

    fireEvent.click(panel.getAllByRole('button', { name: 'Send to agent' })[1])
    view.rerender(<Element record={record} row={false} />)
    await act(async () => void (await vi.advanceTimersByTimeAsync(0)))
  } finally {
    vi.useRealTimers()
  }
  expect(vi.mocked(api.runRoomPost).mock.calls.map(([request]) => request.body.split('\n')[2])).toEqual(['Failing check: test'])
})

describe('the lead pull request and the rest', () => {
  const recorded = (number: number, over: Partial<RecordedPullRequest> = {}): RecordedPullRequest => ({
    repository: 'acme/app', number, url: `https://github.com/acme/app/pull/${number}`, state: 'merged', checked_at: '2026-08-14T10:00:00Z', ...over,
  })
  const passed = { tone: 'done' as const, text: 'Checks passed' }
  const tracked = (number: number, over: Partial<SessionPullRequest> = {}): SessionPullRequest => ({ ...recorded(number, { state: 'open' }), checks: passed, ...over })

  it.each<[string, SessionPullRequest[], number]>([
    ['the primary repo\'s tracked one over a failing one elsewhere', [tracked(4, { repo: 'wsp_docs', checks: { tone: 'failed', text: '1 failing' } }), recorded(8, { state: 'open' }), tracked(9)], 9],
    ['the worst checks among other repos', [tracked(4, { repo: 'wsp_docs', checks: { tone: 'working', text: 'Checks running' } }), tracked(5, { repo: 'wsp_site', checks: { tone: 'failed', text: '1 failing' } })], 5],
    ['the newest open one when none is tracked', [recorded(9), recorded(8, { state: 'open' }), recorded(7, { state: 'open' })], 8],
    ['the primary repo\'s tracked one once all are finished', [recorded(9), tracked(5, { state: 'merged' })], 5],
    ['the newest one', [recorded(9), recorded(8, { state: 'closed' })], 9],
  ])('leads with %s', (_, rows, number) => expect(leadPullRequest(rows)?.number).toBe(number))

  function Header({ record }: { record: ReturnType<typeof toRecord> }) {
    useRecordedPullRequestReads(record)
    const { status, more, panel } = useRunPullRequest(record, agent, 'Claude Code', nav)
    return <>{status}{panel}{more.map((item) => <button key={item.id} onClick={() => item.onSelect(null)}>{`${item.label}: ${item.description ?? ''}`}</button>)}</>
  }

  function renderHeader(prs: RecordedPullRequest[], over: Parameters<typeof run>[0] = {}) {
    const record = toRecord(run({ id: `run_lead_${++sequence}`, ...over }))
    useStore.setState({ runs: { [record.id]: record } })
    vi.mocked(api.runWithPullRequests).mockResolvedValue({ run: record, pull_requests: prs })
    render(<Header record={record} />)
  }

  it('leads with the primary repo\'s pull request as name#n, and counts the rest behind a failed dot for a failing one elsewhere', async () => {
    const site = { ...workspace, id: 'wsp_docs', name: 'docs-site' }
    useStore.setState({ workspaces: { [workspace.id]: { ...workspace, origin }, [site.id]: { ...site, origin: 'https://github.com/acme/docs.git' } } })
    vi.mocked(api.runPRFeedback).mockImplementation(async ({ repo }) => (repo
      ? feedback({ pull_request: { ...pullRequest, number: 4, repository: 'acme/docs', url: 'https://github.com/acme/docs/pull/4' }, checks: [lint] })
      : feedback({ pull_request: { ...pullRequest, number: 9, url: 'https://github.com/acme/app/pull/9' }, checks: [docs] })))
    renderHeader([recorded(3)], {
      repos: [
        { workspace_id: workspace.id, name: workspace.name, path: '/workspace', branch: status.branch, primary: true },
        { workspace_id: site.id, name: site.name, path: '/repos/docs-site', branch: status.branch, primary: false },
      ],
    })

    const group = within(await screen.findByRole('group', { name: 'Pull request' }))
    const rest = await group.findByRole('button', { name: 'Show all 3 pull requests' })
    expect(group.getByRole('link', { name: 'Pull request main-repo#9 on GitHub' }).textContent).toBe('main-repo#9')
    expect(group.getByRole('button', { name: 'Checks passed' })).toBeTruthy()
    expect(rest.textContent).toBe('+2 PRs')
    expect(rest.querySelector('[data-tone="failed"]')).not.toBeNull()
    fireEvent.click(rest)
    expect(nav.reveal).toHaveBeenCalledWith('details-branches')
    fireEvent.click(screen.getByRole('button', { name: 'All pull requests (3):' }))
    expect(nav.reveal).toHaveBeenCalledTimes(2)
    fireEvent.click(screen.getByRole('button', { name: 'Pull request main-repo#9: Checks passed' }))
    expect(await screen.findByRole('dialog', { name: 'Pull request #9' })).toBeTruthy()
  })

  it('links to the starting PR before a recorded state arrives, then uses the recorded result once', async () => {
    const start = { repository: 'acme/app', number: 7, title: 'Fix login', head_repository: 'alice/app', head_branch: 'fix/login', base_branch: 'release' }
    renderHeader([recorded(7, { repository: 'Acme/App' })], { status: 'completed', start_pr: start })
    const group = within(screen.getByRole('group', { name: 'Pull request' }))
    expect(group.getByRole('link', { name: 'Pull request #7 on GitHub' })).toHaveProperty('href', 'https://github.com/acme/app/pull/7')
    expect(group.getByText('At launch')).toBeTruthy()
    expect(await group.findByText('Merged')).toBeTruthy()
    expect(group.queryByRole('button', { name: /Show all/ })).toBeNull()
  })

  it('keeps an ended session\'s newest open pull request in the header, with its state in place of checks', async () => {
    const open = vi.spyOn(window, 'open').mockReturnValue(null)
    renderHeader([recorded(8, { state: 'open', draft: true }), recorded(7)], { status: 'completed' })

    const group = within(await screen.findByRole('group', { name: 'Pull request' }))
    expect(group.getByRole('link', { name: 'Pull request #8 on GitHub' })).toBeTruthy()
    expect(group.getByText('Draft')).toBeTruthy()
    expect(group.getByRole('button', { name: 'Watch PR' })).toBeTruthy()
    expect(group.queryByRole('button', { name: /Checks/ })).toBeNull()
    expect(group.getByRole('button', { name: 'Show all 2 pull requests' }).textContent).toBe('+1 PR')
    fireEvent.click(screen.getByRole('button', { name: 'Pull request #8: Draft' }))
    expect(open).toHaveBeenCalledWith('https://github.com/acme/app/pull/8', '_blank', 'noopener,noreferrer')
    open.mockRestore()
  })

  it('shows a merged lead as its link and Merged alone', async () => {
    renderHeader([recorded(7)], { status: 'completed' })
    const group = within(await screen.findByRole('group', { name: 'Pull request' }))
    expect(group.getByText('Merged')).toBeTruthy()
    expect(group.queryAllByRole('button')).toHaveLength(0)
    expect(screen.queryByRole('button', { name: /^All pull requests/ })).toBeNull()
  })
})
