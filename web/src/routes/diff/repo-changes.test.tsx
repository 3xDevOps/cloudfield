import userEvent from '@testing-library/user-event'
import { act, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { api } from '@/lib/api'
import { routeFromQuery, routeQuery } from '@/lib/url-state'
import { ChangesView } from '@/routes/diff'
import type { AgentTerminal } from '@/routes/run/agent-terminal'
import { useStore } from '@/store'
import { initialDiff } from '@/store/diff'
import { toRecord } from '@/store/runs'
import { alice, run, serverInfo, workspace } from '@/test/fixtures'
import { RouteParams } from '@/test/route-params'

vi.mock('@/lib/api', async () => {
  const { fakeApi } = await import('@/test/fixtures')
  return { api: fakeApi(), API_BASE: '/api/v1', ApiError: Error }
})

const docs = { ...workspace, id: 'wsp_docs', name: 'docs-site' }
const added = (path: string) => `diff --git a/${path} b/${path}\nnew file mode 100644\n--- /dev/null\n+++ b/${path}\n@@ -0,0 +1 @@\n+hello\n`
const primaryPatch = added('cmd/main.go')
const docsPatch = added('guide.md') + added('index.md')

const multi = run({
  id: 'run_multi',
  base_branch: 'main',
  repos: [
    { workspace_id: workspace.id, name: workspace.name, path: '/workspace', branch: 'cloudfield/run-multi', primary: true },
    { workspace_id: docs.id, name: docs.name, path: '/repos/docs-site', branch: 'cloudfield/run-multi-docs', base_branch: 'release', primary: false },
  ],
})

const agent = { localControl: true, steerable: true, controlUnavailable: false } as AgentTerminal

function seed(params: Record<string, string> = {}) {
  useStore.setState({
    workspaces: { [workspace.id]: workspace, [docs.id]: docs },
    activeWorkspace: workspace.id,
    members: { [alice.id]: alice },
    info: serverInfo,
    capabilities: { gateway: 'remote', methods: ['*'], ws: [] },
    runs: { [multi.id]: toRecord(multi) },
    diffs: { [multi.id]: { ...initialDiff, status: 'ready', base: 'abc', patch: primaryPatch, revision: 0, fetched: 0 } },
    route: { name: 'run', params: { runId: multi.id, view: 'changes', ...params } },
    hydrated: true,
  })
}

beforeEach(() => {
  useStore.setState({ identityKey: crypto.randomUUID() })
  vi.clearAllMocks()
  vi.mocked(api.workspaceTimeline).mockResolvedValue({ events: [], next_seq: 0, more: false })
  vi.mocked(api.runPatch).mockImplementation(async (runID, _range, repo) => ({
    run_id: runID, base: 'basesha0', patch: repo === docs.id ? docsPatch : primaryPatch, truncated: false,
  }))
})

const renderDiff = () => render(<ChangesView runID={multi.id} agent={agent} agentName="Claude Code" />, { wrapper: RouteParams })

it('shows no repo selector for a single-repo run', () => {
  seed()
  useStore.setState({ runs: { [multi.id]: toRecord({ ...multi, repos: undefined }) } })
  renderDiff()
  expect(screen.queryByRole('tablist', { name: 'Repos' })).toBeNull()
})

it('lists the repos with their file counts and reads a repo\'s changes through the repo param', async () => {
  seed()
  renderDiff()

  const tabs = within(screen.getByRole('tablist', { name: 'Repos' })).getAllByRole('tab')
  expect(tabs.map((tab) => tab.getAttribute('data-state'))).toEqual(['active', 'inactive', 'inactive'])
  await waitFor(() => expect(tabs[1]!.textContent).toBe('docs-site2'))
  expect(api.runPatch).toHaveBeenCalledWith(multi.id, undefined, docs.id)
  expect(await screen.findByRole('region', { name: 'cmd/main.go' })).toBeTruthy()

  fireEvent.mouseDown(tabs[1]!)
  expect(useStore.getState().route.params).toEqual({ runId: multi.id, view: 'changes', repo: docs.id, main: 'session' })
  expect(await screen.findByRole('region', { name: 'guide.md' })).toBeTruthy()
  expect(screen.queryByRole('region', { name: 'cmd/main.go' })).toBeNull()
})

it('counts the primary repo from its patch while its diff is not current', async () => {
  seed()
  act(() => useStore.getState().noteDiffSnapshot(multi.id, {
    time: '2026-08-14T10:02:00Z', files: [], notCurrent: { since: '2026-08-14T10:02:00Z', error: 'git diff: exit status 128' },
  }))
  renderDiff()

  const tabs = within(screen.getByRole('tablist', { name: 'Repos' })).getAllByRole('tab')
  await waitFor(() => expect(tabs[0]!.textContent).toBe('main-repo1'))
})

it('gives the primary repo no count while its diff is not current and its patch fails', async () => {
  vi.mocked(api.runPatch).mockImplementation(async (runID, _range, repo) => {
    if (!repo) throw new Error('git diff: exit status 128')
    return { run_id: runID, base: 'basesha0', patch: docsPatch, truncated: false }
  })
  seed()
  act(() => useStore.getState().noteDiffSnapshot(multi.id, {
    time: '2026-08-14T10:02:00Z', files: [], notCurrent: { since: '2026-08-14T10:02:00Z', error: 'git diff: exit status 128' },
  }))
  renderDiff()

  const tabs = within(screen.getByRole('tablist', { name: 'Repos' })).getAllByRole('tab')
  await waitFor(() => expect(tabs[1]!.textContent).toBe('docs-site2'))
  await waitFor(() => expect(vi.mocked(api.runPatch).mock.calls.some((call) => !call[2])).toBe(true))
  await act(async () => {})
  expect(tabs[0]!.textContent).toBe('main-repo')
})

it('gives a repo no file count under All repos when its patch cannot be read', async () => {
  vi.mocked(api.runPatch).mockImplementation(async (runID, _range, repo) => {
    if (!repo || repo === workspace.id) throw new Error('git diff: exit status 128')
    return { run_id: runID, base: 'basesha0', patch: docsPatch, truncated: false }
  })
  seed({ repo: 'all' })
  renderDiff()

  const main = await screen.findByRole('region', { name: 'main-repo' })
  await within(main).findByText('git diff: exit status 128')
  expect(within(main).queryByText(/files?$/)).toBeNull()
  await within(screen.getByRole('region', { name: 'docs-site' })).findByText('2 files')
})

it('shows each checkout instead of its backup in All repos and the extra repo toolbar', async () => {
  seed({ repo: 'all' })
  const repos = multi.repos!.map((repo) => repo.primary ? repo : { ...repo, working_branch: 'docs/preview' })
  useStore.setState({ runs: { [multi.id]: toRecord({ ...multi, working_branch: 'team/feature', repos }) } })
  renderDiff()
  expect(within(screen.getByRole('region', { name: 'main-repo' })).getByText('team/feature')).toBeTruthy()
  const docsSection = within(screen.getByRole('region', { name: 'docs-site' }))
  expect(docsSection.getByText('docs/preview')).toBeTruthy()
  fireEvent.click(await docsSection.findByRole('button', { name: /guide\.md/ }))
  const toolbar = await screen.findByRole('group', { name: 'docs-site changes' })
  expect(within(toolbar).getByText('docs/preview')).toBeTruthy()
  expect(toolbar.closest('.overflow-y-auto')!.className).not.toContain('scroll-pb')
})

it('compares an extra repo against its base at launch', async () => {
  seed({ repo: docs.id })
  vi.mocked(api.runPatch).mockResolvedValue({ run_id: multi.id, base: 'basesha0', patch: '', truncated: false })
  renderDiff()
  expect(await screen.findByText(/Nothing differs from release in docs-site/)).toBeTruthy()
})

it('opens Publish for the repo, naming it', async () => {
  seed({ repo: docs.id })
  renderDiff()
  fireEvent.click(await screen.findByRole('button', { name: 'Publish…' }))
  expect(await screen.findByRole('dialog', { name: 'Publish docs-site' })).toBeTruthy()
  await waitFor(() => expect(api.runGitStatus).toHaveBeenCalledWith({ run_id: multi.id, repo: docs.id }))
})

it('keeps a repo\'s Publish draft across repo tab switches', async () => {
  const output = { exit_code: 0, truncated: false }
  vi.mocked(api.runGitStatus).mockResolvedValue({
    branch: 'cloudfield/run-multi-docs', head: 'b'.repeat(40), detached: false, unborn: false,
    changes: [{ path: 'guide.md', index: ' ', worktree: 'M', untracked: false, conflicted: false }], truncated: false,
    account_member_id: serverInfo.member.id, account_name: 'Alice', identity: 'alice',
    remotes: [{ name: 'origin', fetch_urls: ['git@github.com:acme/docs.git'], push_urls: ['git@github.com:acme/docs.git'] }], output,
  })
  seed({ repo: docs.id })
  renderDiff()
  fireEvent.click(await screen.findByRole('button', { name: 'Publish…' }))
  fireEvent.change(await screen.findByRole('textbox', { name: 'Commit message' }), { target: { value: 'half written' } })
  await userEvent.keyboard('{Escape}')

  const tabs = within(screen.getByRole('tablist', { name: 'Repos' })).getAllByRole('tab')
  fireEvent.mouseDown(tabs[0]!)
  await screen.findByRole('region', { name: 'cmd/main.go' })
  act(() => useStore.getState().navigate('run', { runId: multi.id, view: 'changes', repo: docs.id }))
  fireEvent.click(await screen.findByRole('button', { name: 'Publish…' }))
  expect((await screen.findByRole('textbox', { name: 'Commit message' }) as HTMLTextAreaElement).value).toBe('half written')
})

it('groups every repo\'s changes under All repos and opens a file in its repo', async () => {
  seed({ repo: 'all' })
  renderDiff()

  const docsSection = within(await screen.findByRole('region', { name: 'docs-site' }))
  await docsSection.findByText('2 files')
  expect(within(screen.getByRole('region', { name: 'main-repo' })).getByText('1 file')).toBeTruthy()
  fireEvent.click(docsSection.getByRole('button', { name: /guide\.md/ }))
  expect(useStore.getState().route.params).toEqual({ runId: multi.id, view: 'changes', file: 'guide.md', repo: docs.id, main: 'session' })
})

it('keeps the repo tabs and All repos on Review when Changes is shown there', async () => {
  seed()
  useStore.setState({ route: { name: 'review', params: { runId: multi.id } } })
  renderDiff()

  fireEvent.mouseDown(within(screen.getByRole('tablist', { name: 'Repos' })).getAllByRole('tab')[1]!)
  expect(useStore.getState().route).toEqual({ name: 'review', params: { runId: multi.id, view: 'changes', repo: docs.id } })
  expect(await screen.findByRole('region', { name: 'guide.md' })).toBeTruthy()

  fireEvent.mouseDown(screen.getByRole('tab', { name: 'All repos' }))
  const docsSection = within(await screen.findByRole('region', { name: 'docs-site' }))
  fireEvent.click(await docsSection.findByRole('button', { name: /index\.md/ }))
  expect(useStore.getState().route).toEqual({ name: 'review', params: { runId: multi.id, view: 'changes', file: 'index.md', repo: docs.id } })
})

const MiB = 1024 * 1024
const leftOutIn = (scope: HTMLElement) => within(scope).queryByText('Left out of the diff')?.closest('[role=status]')?.textContent

function leftOut(byRepo: Record<string, string>) {
  vi.mocked(api.runPatch).mockImplementation(async (runID, _range, repo) => ({
    run_id: runID, base: 'basesha0', patch: repo === docs.id ? docsPatch : primaryPatch, truncated: false,
    ...(byRepo[repo ?? ''] && { left_out: [{ path: byRepo[repo ?? '']!, size: 200 * MiB }] }),
  }))
}

it('names what an extra repo\'s patch left out until a refetched one leaves nothing out', async () => {
  leftOut({ [docs.id]: 'data/dump.sql' })
  seed({ repo: docs.id })
  useStore.setState({ connection: 'live' })
  renderDiff()
  await waitFor(() => expect(leftOutIn(document.body)).toContain('data/dump.sql, 200 MiB'))

  leftOut({})
  act(() => useStore.getState().noteRepoDiff(multi.id))
  await waitFor(() => expect(leftOutIn(document.body)).toBeUndefined())
  expect(api.workspaceTimeline).not.toHaveBeenCalled()
})

it('names under All repos what each repo\'s patch left out', async () => {
  leftOut({ '': 'main.bin', [docs.id]: 'docs.bin' })
  seed({ repo: 'all' })
  useStore.setState({ connection: 'live' })
  renderDiff()

  await waitFor(() => expect(leftOutIn(screen.getByRole('region', { name: 'main-repo' }))).toBe('Left out of the diff main.bin, 200 MiBUntracked files over 128 MiB stay in the checkout but not in the diff. Delete them, move them, or add them to .gitignore.'))
  await waitFor(() => expect(leftOutIn(screen.getByRole('region', { name: 'docs-site' }))).toContain('docs.bin, 200 MiB'))
  expect(leftOutIn(screen.getByRole('region', { name: 'docs-site' }))).not.toContain('main.bin')
  expect(api.workspaceTimeline).not.toHaveBeenCalled()
})

it('scrolls a file opened in a cached repo below the toolbar measured after mount', async () => {
  seed({ repo: 'all' })
  renderDiff()
  const docsSection = within(await screen.findByRole('region', { name: 'docs-site' }))
  await docsSection.findByText('2 files')
  const rect = vi.spyOn(Element.prototype, 'getBoundingClientRect').mockImplementation(function (this: Element) {
    return { top: 0, height: this.classList.contains('sticky') ? 40 : 0 } as DOMRect
  })
  const scrollTo = vi.fn()
  Element.prototype.scrollTo = scrollTo
  fireEvent.click(docsSection.getByRole('button', { name: /index\.md/ }))
  await waitFor(() => expect(scrollTo).toHaveBeenCalledWith({ top: -40 }))
  rect.mockRestore()
})

it('keeps the selected repo in the address', () => {
  const route = { name: 'run', params: { runId: multi.id, view: 'changes', repo: docs.id } }
  expect(routeQuery(route).toString()).toBe(`run=${multi.id}&view=changes&repo=${docs.id}`)
  expect(routeFromQuery(routeQuery(route))).toEqual(route)
})

it('merges the repo\'s pull request through the repo param', async () => {
  const output = { exit_code: 0, truncated: false }
  const head = 'b'.repeat(40)
  vi.mocked(api.runGitStatus).mockResolvedValue({
    branch: 'cloudfield/run-multi-docs', head, detached: false, unborn: false, changes: [], truncated: false,
    account_member_id: serverInfo.member.id, account_name: 'Alice', identity: 'alice',
    remotes: [{ name: 'origin', fetch_urls: ['git@github.com:acme/docs.git'], push_urls: ['git@github.com:acme/docs.git'] }], output,
  })
  vi.mocked(api.runPRFeedback).mockResolvedValue({
    identity: 'alice', account_member_id: serverInfo.member.id, checks: [], comments: [], reviews: [], review_comments: [], truncated: false, output,
    pull_request: {
      number: 4, url: 'https://github.com/acme/docs/pull/4', state: 'open', title: 'Docs', draft: false, repository: 'acme/docs',
      base_branch: 'main', head_repository: 'acme/docs', head_branch: 'cloudfield/run-multi-docs', head_oid: head,
    },
  })
  vi.mocked(api.runPRMerge).mockResolvedValue({ merged: true, output } as Awaited<ReturnType<typeof api.runPRMerge>>)
  seed({ repo: docs.id })
  useStore.setState({ workspaces: { [workspace.id]: workspace, [docs.id]: { ...docs, origin: 'git@github.com:acme/docs.git' } } })
  renderDiff()

  fireEvent.click(await screen.findByRole('button', { name: 'Merge' }))
  fireEvent.click(await screen.findByRole('button', { name: 'Squash and merge' }))
  await waitFor(() => expect(api.runPRMerge).toHaveBeenCalledWith(expect.objectContaining({
    run_id: multi.id, repo: docs.id, method: 'squash', repository: 'acme/docs', number: 4, expected_head: head, expected_base: 'main',
  })))
})
