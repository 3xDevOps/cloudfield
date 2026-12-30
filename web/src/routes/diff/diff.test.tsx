import { act, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { toast } from 'sonner'
import { api } from '@/lib/api'
import { ConflictChips } from '@/routes/diff/conflict-chips'
import { parsePatch } from '@/routes/diff/parse'
import { ChangesView } from '@/routes/diff'
import { patchReview, review } from '@/routes/diff/review'
import type { AgentTerminal } from '@/routes/run/agent-terminal'
import { useStore } from '@/store'
import { clockTime } from '@/lib/format'
import { initialDiff, type Anchor, type DiffSnapshot, type RunDiffState } from '@/store/diff'
import { toRecord } from '@/store/runs'
import type { RunPatch } from '@/lib/types'
import { alice, bob, roomMessage, run, serverInfo, vera, workspace } from '@/test/fixtures'
import { RouteParams } from '@/test/route-params'
import { atViewport } from '@/test/viewport'

/** A diff line by its text with its +, - or space marker, which sits in its own unselectable span. */
const diffLine = (text: string | RegExp) => (_: string, element: Element | null) =>
  element?.tagName === 'CODE' && (typeof text === 'string' ? element.textContent?.trim() === text : text.test(element.textContent ?? ''))

vi.mock('@/lib/api', async () => {
  const { fakeApi } = await import('@/test/fixtures')
  return { api: fakeApi(), API_BASE: '/api/v1', ApiError: Error }
})

const patch = [
  'diff --git a/cmd/main.go b/cmd/main.go',
  'index 111..222 100644',
  '--- a/cmd/main.go',
  '+++ b/cmd/main.go',
  '@@ -10,3 +10,3 @@',
  ' package main',
  '-old line',
  '+new line',
  'diff --git a/db/schema.sql b/db/schema.sql',
  'deleted file mode 100644',
  '--- a/db/schema.sql',
  '+++ /dev/null',
  '@@ -1,2 +0,0 @@',
  '--- a comment git did not write',
  '-CREATE TABLE t (id INT);',
  'diff --git a/notes.md b/notes.md',
  'new file mode 100644',
  '--- /dev/null',
  '+++ b/notes.md',
  '@@ -0,0 +1 @@',
  '+hello',
  '',
].join('\n')

const newFile = [
  'diff --git a/newer.txt b/newer.txt',
  'new file mode 100644',
  '--- /dev/null',
  '+++ b/newer.txt',
  '@@ -0,0 +1 @@',
  '+later',
  '',
].join('\n')

function added(path: string, lines: number): string {
  return [
    `diff --git a/${path} b/${path}`,
    'new file mode 100644',
    '--- /dev/null',
    `+++ b/${path}`,
    `@@ -0,0 +1,${lines} @@`,
    ...Array.from({ length: lines }, (_, i) => `+row ${i + 1}`),
    '',
  ].join('\n')
}

const active = run({ id: 'run_1', base_branch: 'main', base_commit: 'abcdef1234567890' })
const peerRun = run({ id: 'run_2', member_id: bob.id, task: 'the other session' })

function seed(diff?: Partial<RunDiffState>) {
  useStore.setState({
    workspaces: { [workspace.id]: workspace },
    activeWorkspace: workspace.id,
    members: { [alice.id]: alice, [bob.id]: bob },
    runs: { [active.id]: toRecord(active), [peerRun.id]: toRecord(peerRun) },
    diffs: diff ? { [active.id]: { ...initialDiff, ...diff } } : {},
    overlaps: {},
    diffWrap: null,
    route: { name: 'run', params: { runId: active.id, view: 'changes' } },
    hydrated: true,
  })
}

const ready = { status: 'ready', base: 'abcdef1234567890', patch, revision: 0, fetched: 0 } as const

/** The tab holds the run's control lease unless a test says otherwise. */
function agent(over: Partial<AgentTerminal> = {}): AgentTerminal {
  return {
    localControl: true,
    roomControl: { has_control: true, control_session_id: 'ctl', control_generation: 3 },
    steerable: true,
    controlUnavailable: false,
    ...over,
  } as AgentTerminal
}

function renderDiff(over?: Partial<AgentTerminal>) {
  return render(<ChangesView runID={active.id} agent={agent(over)} agentName="Claude Code" />, { wrapper: RouteParams })
}

beforeEach(() => {
  vi.clearAllMocks()
  vi.mocked(api.workspaceTimeline).mockResolvedValue({ events: [], next_seq: 0, more: false })
  patchReview(active.id, { comments: [], sending: undefined, sent: undefined })
})

test('parses a unified diff into files, kinds, counts and line numbers', () => {
  const files = parsePatch(patch)

  expect(files.map((f) => f.path)).toEqual(['cmd/main.go', 'db/schema.sql', 'notes.md'])
  expect(files.map((f) => f.status)).toEqual(['modified', 'deleted', 'added'])
  expect(files[0]).toMatchObject({ additions: 1, deletions: 1 })
  expect(files[0].lines).toEqual([
    { kind: 'hunk', text: '@@ -10,3 +10,3 @@' },
    { kind: 'context', text: 'package main', old: 10, new: 10 },
    { kind: 'del', text: 'old line', old: 11 },
    { kind: 'add', text: 'new line', new: 11 },
  ])
  // "--- a comment..." is a removed SQL comment inside a hunk, not a header.
  expect(files[1].deletions).toBe(2)
  expect(files[1].lines).toContainEqual({ kind: 'del', text: '-- a comment git did not write', old: 1 })
})

test('the strip sums the files and the patch shows line numbers', async () => {
  seed()
  vi.mocked(api.runPatch).mockResolvedValue({ run_id: active.id, base: 'abcdef1234567890', patch, truncated: false })
  renderDiff()

  const strip = await screen.findByRole('group', { name: 'Changes' })
  await waitFor(() => expect(strip.textContent).toContain('3 files'))
  expect(strip.textContent).toContain('+2')
  expect(strip.textContent).toContain('−3')
  const main = screen.getByRole('region', { name: 'cmd/main.go' })
  expect(within(main).getByText(diffLine('+new line'))).toBeTruthy()
  const context = within(main).getByText((_, el) => el?.tagName === 'CODE' && el.textContent === ' package main').parentElement!
  expect(context.textContent).toBe('1010 package main')
  expect(within(main).getByText(diffLine('@@ -10,3 +10,3 @@')).parentElement!.className).toContain('select-none')
  expect(api.runPatch).toHaveBeenCalledWith(active.id)
})

test('deleted, binary and large files start collapsed; the chevron opens them', () => {
  const binary = 'diff --git a/logo.png b/logo.png\nnew file mode 100644\nBinary files /dev/null and b/logo.png differ\n'
  seed({ ...ready, patch: patch + binary + added('big.txt', 501) + added('small.txt', 499) })
  renderDiff()

  expect(screen.getByRole('button', { name: 'Collapse cmd/main.go' }).getAttribute('aria-expanded')).toBe('true')
  expect(screen.getByRole('button', { name: 'Expand db/schema.sql' }).getAttribute('aria-expanded')).toBe('false')
  expect(screen.getByRole('button', { name: 'Expand logo.png' })).toBeTruthy()
  expect(screen.getByRole('button', { name: 'Collapse small.txt' })).toBeTruthy()
  const big = screen.getByRole('region', { name: 'big.txt' })
  expect(big.textContent).toContain('501 lines')
  expect(within(screen.getByRole('region', { name: 'db/schema.sql' })).queryByText(diffLine('-CREATE TABLE t (id INT);'))).toBeNull()

  fireEvent.click(screen.getByRole('button', { name: 'Expand db/schema.sql' }))
  expect(screen.getByText(diffLine('-CREATE TABLE t (id INT);'))).toBeTruthy()

  fireEvent.click(screen.getByRole('button', { name: 'Collapse cmd/main.go' }))
  expect(screen.queryByText(diffLine('+new line'))).toBeNull()
})

test('expand all and collapse all come from the strip', () => {
  seed(ready)
  renderDiff()

  fireEvent.click(screen.getByRole('button', { name: 'Expand all files' }))
  expect(screen.getByText(diffLine('-CREATE TABLE t (id INT);'))).toBeTruthy()

  fireEvent.click(screen.getByRole('button', { name: 'Collapse all files' }))
  expect(screen.queryByText(diffLine('+new line'))).toBeNull()
  expect(screen.queryByText(diffLine('+hello'))).toBeNull()
})

// jsdom lays nothing out, so the virtual list mounts only the rows it can
// measure: far fewer than the file has.
test('a file over 500 lines renders its hunks virtually once opened', () => {
  seed({ ...ready, patch: added('big.txt', 600) + added('small.txt', 400) })
  renderDiff()

  fireEvent.click(screen.getByRole('button', { name: 'Expand big.txt' }))
  const big = screen.getByRole('region', { name: 'big.txt' })
  expect(within(big).queryAllByText(diffLine(/^\+row /)).length).toBeLessThan(600)
  const small = screen.getByRole('region', { name: 'small.txt' })
  expect(within(small).getAllByText(diffLine(/^\+row /))).toHaveLength(400)
})

test('the 500-line rule counts content lines, not hunk headers', () => {
  const hunks = Array.from({ length: 10 }, (_, h) => [`@@ -${h * 100 + 1},0 +${h * 100 + 1},${h < 9 ? 50 : 45} @@`, ...Array.from({ length: h < 9 ? 50 : 45 }, (_, i) => `+row ${i}`)])
  seed({ ...ready, patch: ['diff --git a/hunks.txt b/hunks.txt', '--- a/hunks.txt', '+++ b/hunks.txt', ...hunks.flat(), ''].join('\n') })
  renderDiff()
  expect(screen.getByRole('button', { name: 'Collapse hunks.txt' })).toBeTruthy()
})

test('a patch of many medium files mounts only the files near the screen', () => {
  seed({ ...ready, patch: Array.from({ length: 10 }, (_, i) => added(`part${i}.txt`, 400)).join('') })
  renderDiff()
  expect(screen.getByRole('group', { name: 'Changes' }).textContent).toContain('10 files')
  expect(screen.queryAllByText(diffLine(/^\+row /)).length).toBeLessThan(1500)
})

test('a file path opens that file in the run’s Files view', () => {
  seed(ready)
  useStore.setState({ capabilities: { gateway: 'local', methods: ['*'], ws: [] } })
  renderDiff()

  fireEvent.click(screen.getByRole('button', { name: 'notes.md' }))

  expect(useStore.getState().route).toEqual({ name: 'run', params: { runId: active.id, view: 'files', file: 'notes.md', main: 'session' } })
  expect(screen.queryByRole('button', { name: 'db/schema.sql' })).toBeNull()
})

test('a binary file has no Open in Files link', () => {
  seed({ ...ready, patch: 'diff --git a/logo.png b/logo.png\nnew file mode 100644\nBinary files /dev/null and b/logo.png differ\n' })
  useStore.setState({ capabilities: { gateway: 'local', methods: ['*'], ws: [] } })
  renderDiff()
  expect(screen.getByRole('region', { name: 'logo.png' })).toBeTruthy()
  expect(screen.queryByRole('button', { name: 'logo.png' })).toBeNull()
})

test('a continued branch with no session edits does not claim to match its review target', () => {
  seed({ ...ready, patch: '' })
  useStore.setState({
    runs: { [active.id]: toRecord({ ...active, working_branch: 'team/billing' }) },
    capabilities: { gateway: 'local', methods: ['*'], ws: [] },
  })
  renderDiff()
  expect(screen.getByRole('button', { name: 'Publish…' })).toBeTruthy()
  expect(screen.getByText(/Nothing differs from the session start/)).toBeTruthy()
  openCompare()
  expect(screen.getByRole('option', { name: /All changes/ }).textContent).toContain('Against the session start @ abcdef1')
})

test('nothing changed is an empty state with nothing to publish', async () => {
  seed({ ...ready, patch: '' })
  useStore.setState({ capabilities: { gateway: 'local', methods: ['*'], ws: [] } })
  renderDiff()
  expect(screen.getByRole('heading', { name: 'No changes yet' })).toBeTruthy()
  expect(screen.queryByRole('button', { name: 'Publish…' })).toBeNull()
})

test('a view under 520px tall shows the one-row git card, and neither card offers to review the changes it sits in', async () => {
  seed(ready)
  useStore.setState({ capabilities: { gateway: 'local', methods: ['*'], ws: [] } })
  const rect = vi.spyOn(HTMLElement.prototype, 'getBoundingClientRect').mockReturnValue(DOMRect.fromRect({ width: 480, height: 400 }))
  const short = renderDiff()
  const card = await screen.findByRole('region', { name: 'Branch and pull request' })
  await waitFor(() => expect(card.textContent).toContain('0 ahead'))
  expect(within(card).queryByRole('region', { name: 'Merge readiness' })).toBeNull()
  expect(within(card).queryByRole('button', { name: 'Review changes' })).toBeNull()
  short.unmount()

  rect.mockReturnValue(DOMRect.fromRect({ width: 480, height: 700 }))
  renderDiff()
  const full = await screen.findByRole('region', { name: 'Branch and pull request' })
  expect(await within(full).findByRole('region', { name: 'Merge readiness' })).toBeTruthy()
  expect(within(full).queryByRole('button', { name: 'Review changes' })).toBeNull()
  rect.mockRestore()
})

test('recorded changes remain readable without checkout-only publishing', () => {
  seed({ ...ready, recorded: true })
  useStore.setState({ capabilities: { gateway: 'local', methods: ['*'], ws: [] } })
  renderDiff()
  expect(screen.getByRole('region', { name: 'cmd/main.go' }).textContent).toContain('new line')
  expect(screen.queryByRole('button', { name: 'Publish…' })).toBeNull()
  act(() => useStore.getState().setDiff(active.id, { recorded: false }))
  expect(screen.getByRole('button', { name: 'Publish…' })).toBeTruthy()
})

const hour = (h: number) => `2026-08-14T${String(h).padStart(2, '0')}:00:00Z`

/** A message alice sent the session, which the Compare menu offers to diff from. */
const sent: Anchor = { kind: 'message', seq: 5, time: hour(10), text: 'fix the parser', actorID: alice.id }
const afterMessage = { ...ready, anchors: [sent], history: { more: false } }
const sinceMessage = `Since ${clockTime(hour(10))}`

const diffEvent = (seq: number, time: string, payload: object) => ({ seq, time, type: 'run.diff', payload: { files: [], ...payload } })

/** History holds one snapshot before `sent`, which a diff since it starts from. */
function recorded() {
  vi.mocked(api.workspaceTimeline).mockResolvedValue({ events: [diffEvent(4, hour(9), { tree: 'tree1' })] as never, next_seq: 9, more: false })
}

function openCompare() {
  fireEvent.click(screen.getByRole('button', { name: /All changes|Since/ }))
}

function chooseCompare(name: RegExp | string) {
  openCompare()
  fireEvent.click(screen.getByRole('option', { name }))
}

test('a diff snapshot refetches the patch and adds no row to the Compare menu', async () => {
  seed(ready)
  renderDiff()
  expect(api.runPatch).not.toHaveBeenCalled()

  vi.mocked(api.runPatch).mockResolvedValue({ run_id: active.id, base: 'abcdef12', patch, truncated: false })
  act(() =>
    useStore.getState().noteDiffSnapshot(active.id, {
      time: new Date().toISOString(),
      files: [{ path: 'notes.md', additions: 1, deletions: 0 }],
      tree: 'tree1',
    }),
  )

  await waitFor(() => expect(api.runPatch).toHaveBeenCalledTimes(1))
  expect(api.runPatch).toHaveBeenCalledWith(active.id)
  openCompare()
  const rows = screen.getAllByRole('option')
  expect(rows).toHaveLength(1)
  expect(rows[0].textContent).toContain('All changes')
  expect(rows[0].textContent).toContain('Against the merge base @ abcdef1')
})

test('messages and commits load from history when the view opens, newest first, and older ones on request', async () => {
  seed(ready)
  useStore.setState({ connection: 'live' })
  const steer = (seq: number, time: string, message: string) => ({ seq, time, type: 'workspace.timeline', actor_id: alice.id, payload: { kind: 'steer', message } })
  vi.mocked(api.workspaceTimeline).mockImplementation(async (query) => {
    if (query.types?.includes('run.diff')) return { events: [], next_seq: 9, more: false }
    if (query.before_seq) return { events: [steer(1, hour(9), 'start with the lexer')] as never, next_seq: 9, more: false }
    return {
      events: [
        steer(2, hour(10), 'fix the parser'),
        { seq: 3, time: hour(11), type: 'git.branch', actor_id: '', payload: { branch: 'b', commit: 'c0ffee1234567890', previous: 'abcdef1234567890', forced: false } },
      ] as never,
      next_seq: 9,
      more: true,
      older_seq: 2,
    }
  })
  const log = await api.runGitLog({ run_id: active.id })
  const commit = { sha: 'c0ffee1234567890', short: 'c0ffee1', subject: 'parse flags', author: alice.display_name, authored_at: hour(11), parents: [log.base] }
  vi.mocked(api.runGitLog).mockResolvedValueOnce({ ...log, head: commit.sha, ahead: 1, commits: [commit] })
  renderDiff()

  await waitFor(() => expect(useStore.getState().diffs[active.id].anchors).toHaveLength(2))
  expect(api.workspaceTimeline).toHaveBeenCalledWith({ workspace_id: workspace.id, run_id: active.id, types: ['workspace.timeline', 'git.branch'], newest: true, limit: 200 })
  openCompare()
  expect((await screen.findByRole('option', { name: /parse flags/ })).textContent).toContain(`c0ffee1 at ${clockTime(hour(11))}`)
  expect(screen.getAllByRole('option').slice(1).map((row) => row.textContent)).toEqual([
    expect.stringContaining('parse flags'),
    `fix the parser${alice.display_name} / ${clockTime(hour(10))}`,
    'Load older messages and commits',
  ])

  fireEvent.click(screen.getByRole('option', { name: 'Load older messages and commits' }))
  await waitFor(() => expect(screen.getAllByRole('option')).toHaveLength(4))
  expect(api.workspaceTimeline).toHaveBeenLastCalledWith(expect.objectContaining({ types: ['workspace.timeline', 'git.branch'], before_seq: 2 }))
  expect(screen.queryByRole('option', { name: 'Load older messages and commits' })).toBeNull()
})

test('search keeps the rows that hold the words, newest first, and the row showing has the tick', () => {
  const said = ['tidy the parser', 'add a lexer test', 'the parser drops a token']
  const anchors = said.map((text, i): Anchor => ({ kind: 'message', seq: 9 - i, time: hour(9 - i), text, actorID: alice.id, ...(i === 1 && { via: 'the Assistant' }) }))
  seed({ ...ready, anchors, history: { more: false } })
  useStore.setState({ info: { ...serverInfo, member: alice } })
  renderDiff()

  openCompare()
  const texts = () => screen.getAllByRole('option').map((row) => row.textContent)
  expect(texts()).toEqual([
    expect.stringContaining('All changes'),
    `tidy the parserYou / ${clockTime(hour(9))}`,
    `add a lexer testYour Assistant / ${clockTime(hour(8))}`,
    `the parser drops a tokenYou / ${clockTime(hour(7))}`,
  ])
  expect(within(screen.getByRole('option', { name: /^All changes/ })).getByLabelText('Showing')).toBeTruthy()

  fireEvent.change(screen.getByPlaceholderText('Search messages and commits…'), { target: { value: 'PARSER' } })
  expect(texts()).toEqual([`tidy the parserYou / ${clockTime(hour(9))}`, `the parser drops a tokenYou / ${clockTime(hour(7))}`])
  fireEvent.change(screen.getByPlaceholderText('Search messages and commits…'), { target: { value: 'prs' } })
  expect(screen.queryAllByRole('option')).toEqual([])
  expect(screen.getByText('Nothing matches.')).toBeTruthy()
})

test('a failed history read shows the server message and Retry reads again', async () => {
  seed(ready)
  useStore.setState({ connection: 'live' })
  vi.mocked(api.workspaceTimeline).mockRejectedValueOnce(new Error('timeline unavailable'))
  renderDiff()

  await waitFor(() => expect(useStore.getState().diffs[active.id].historyError).toBe('timeline unavailable'))
  openCompare()
  expect(screen.getByText('Messages and commits could not be loaded: timeline unavailable')).toBeTruthy()
  fireEvent.click(screen.getByRole('option', { name: 'Retry' }))
  await waitFor(() => expect(useStore.getState().diffs[active.id].history).toEqual({ more: false, before: undefined }))
  expect(screen.getByText('Messages sent to this session and commits it makes are listed here.')).toBeTruthy()
})

test('choosing a message shows what changed since it, refetches on new snapshots, and never shows another comparison meanwhile', async () => {
  seed(afterMessage)
  recorded()
  let land: (p: RunPatch) => void = () => {}
  vi.mocked(api.runPatch).mockReturnValueOnce(new Promise<RunPatch>((resolve) => (land = resolve)))
  renderDiff()

  chooseCompare(/fix the parser/)
  expect(await screen.findByText('Loading the diff…')).toBeTruthy()
  expect(screen.queryByRole('region', { name: 'cmd/main.go' })).toBeNull()
  expect(screen.getByRole('button', { name: sinceMessage })).toBeTruthy()

  await act(async () => land({ run_id: active.id, base: 'tree1', patch: newFile, truncated: false }))
  expect(await screen.findByRole('region', { name: 'newer.txt' })).toBeTruthy()
  expect(api.runPatch).toHaveBeenCalledWith(active.id, { from: 'tree1' })
  expect(useStore.getState().diffs[active.id].base).toBe('abcdef1234567890')

  vi.mocked(api.runPatch).mockResolvedValue({ run_id: active.id, base: 'tree1', patch: newFile + patch, truncated: false })
  act(() => useStore.getState().noteDiffSnapshot(active.id, { time: hour(11), files: [], tree: 'tree2' }))
  expect(await screen.findByRole('region', { name: 'cmd/main.go' })).toBeTruthy()
  expect(api.runPatch).toHaveBeenLastCalledWith(active.id, { from: 'tree1' })

  vi.mocked(api.runPatch).mockResolvedValue({ run_id: active.id, base: 'abcdef12', patch, truncated: false })
  chooseCompare(/^All changes/)
  await waitFor(() => expect(screen.queryByRole('region', { name: 'newer.txt' })).toBeNull())
  expect(screen.getByRole('region', { name: 'cmd/main.go' })).toBeTruthy()
  expect(api.runPatch).toHaveBeenLastCalledWith(active.id)
})

test('a link to the current diff goes back to All changes', async () => {
  seed(afterMessage)
  recorded()
  vi.mocked(api.runPatch).mockResolvedValue({ run_id: active.id, base: 'tree1', patch: newFile, truncated: false })
  renderDiff()
  chooseCompare(/fix the parser/)
  expect(await screen.findByRole('region', { name: 'newer.txt' })).toBeTruthy()

  vi.mocked(api.runPatch).mockResolvedValue({ run_id: active.id, base: 'abcdef12', patch, truncated: false })
  act(() => useStore.getState().navigate('run', { runId: active.id, view: 'changes', diff: 'current' }))
  expect(await screen.findByRole('region', { name: 'cmd/main.go' })).toBeTruthy()
  expect(screen.getByRole('button', { name: 'All changes' })).toBeTruthy()
})

test('Since the run started appears only once the base has moved past the fork point, and asks for the fork tree', async () => {
  seed({ ...ready, forkTree: 'forktree' })
  useStore.setState({ runs: { [active.id]: toRecord({ ...active, base_commit: 'abcdef1234567890' }) } })
  const view = renderDiff()
  openCompare()
  expect(screen.queryByRole('option', { name: /Since the session started/ })).toBeNull()
  view.unmount()

  // A recorded patch names its base by tree; the fork tree means no upstream merge.
  seed({ ...ready, base: 'forktree', forkTree: 'forktree', recorded: true })
  useStore.setState({ runs: { [active.id]: toRecord({ ...active, base_commit: 'abcdef1234567890' }) } })
  const recorded = renderDiff()
  openCompare()
  expect(screen.queryByRole('option', { name: /Since the session started/ })).toBeNull()
  recorded.unmount()

  seed({ ...ready, forkTree: 'forktree' })
  useStore.setState({ runs: { [active.id]: toRecord({ ...active, base_commit: '1111111222222233' }) } })
  vi.mocked(api.runPatch).mockResolvedValue({ run_id: active.id, base: 'forktree', patch: newFile, truncated: false })
  renderDiff()
  openCompare()
  const row = screen.getByRole('option', { name: /Since the session started/ })
  expect(row.textContent).toContain('Against starting commit 1111111')
  expect(row.title).toBe('Includes upstream work merged since.')
  fireEvent.click(row)

  expect(await screen.findByRole('region', { name: 'newer.txt' })).toBeTruthy()
  expect(api.runPatch).toHaveBeenCalledWith(active.id, { from: 'forktree' })
  // The strip measures itself, and the comparison's words truncate before they push the tools out of it.
  expect(screen.getByRole('group', { name: 'Changes' }).className).toContain('@container')
  const compare = screen.getByRole('button', { name: 'Since the session started' })
  expect(compare.className).toContain('min-w-0')
  expect(compare.querySelector('span')!.className).toContain('truncate')
})

test('a comparison that fails shows the server message, keeps the other patch off screen, and Refresh retries it', async () => {
  seed(afterMessage)
  recorded()
  vi.mocked(api.runPatch).mockRejectedValue(new Error("run.patch: that snapshot's tree is no longer on disk"))
  renderDiff()

  chooseCompare(/fix the parser/)
  expect((await screen.findByRole('alert')).textContent).toContain("run.patch: that snapshot's tree is no longer on disk")
  expect(screen.queryByRole('region', { name: 'cmd/main.go' })).toBeNull()
  expect(api.runPatch).toHaveBeenCalledTimes(1)

  vi.mocked(api.runPatch).mockResolvedValue({ run_id: active.id, base: 'tree1', patch: newFile, truncated: false })
  fireEvent.click(screen.getByRole('button', { name: 'Refresh' }))
  expect(await screen.findByRole('region', { name: 'newer.txt' })).toBeTruthy()

  vi.mocked(api.runPatch).mockResolvedValue({ run_id: active.id, base: 'abcdef12', patch, truncated: false })
  chooseCompare(/^All changes/)
  expect(await screen.findByRole('region', { name: 'cmd/main.go' })).toBeTruthy()
})

test('a failed refresh of a comparison since a message keeps its patch with the server error', async () => {
  seed(afterMessage)
  recorded()
  vi.mocked(api.runPatch).mockResolvedValue({ run_id: active.id, base: 'tree1', patch: newFile, truncated: false })
  renderDiff()
  chooseCompare(/fix the parser/)
  expect(await screen.findByRole('region', { name: 'newer.txt' })).toBeTruthy()

  vi.mocked(api.runPatch).mockRejectedValue(new Error('patch store unavailable'))
  act(() => useStore.getState().noteDiffSnapshot(active.id, { time: hour(11), files: [], tree: 'tree2' }))

  const alert = await screen.findByRole('alert')
  expect(alert.textContent).toContain('patch store unavailable')
  expect(alert.textContent).toContain('The changes below are from the last diff that loaded.')
  expect(screen.getByRole('region', { name: 'newer.txt' })).toBeTruthy()
})

test('says beside the patch that the diff is not current, until a snapshot succeeds', async () => {
  seed(ready)
  vi.mocked(api.runPatch).mockResolvedValue({ run_id: active.id, base: 'abcdef1234567890', patch, truncated: false })
  renderDiff()
  act(() => useStore.getState().noteDiffSnapshot(active.id, {
    time: hour(11), files: [], notCurrent: { since: hour(11), error: 'git diff: exit status 128' },
  }))
  expect(screen.getByText(/^Diff not current since /).closest('[role=status]')?.textContent).toContain('git diff: exit status 128')
  expect(await screen.findByRole('region', { name: 'cmd/main.go' })).toBeTruthy()

  act(() => useStore.getState().noteDiffSnapshot(active.id, { time: hour(12), files: [{ path: 'cmd/main.go', additions: 1, deletions: 1 }], tree: 'tree2' }))
  expect(screen.queryByText(/^Diff not current/)).toBeNull()
})

test('dates the file count with the last verified snapshot while the diff is not current', async () => {
  seed(ready)
  vi.mocked(api.runPatch).mockResolvedValue({ run_id: active.id, base: 'abcdef1234567890', patch, truncated: false })
  renderDiff()
  act(() => useStore.getState().noteDiffSnapshot(active.id, { time: hour(10), files: [{ path: 'cmd/main.go', additions: 1, deletions: 1 }], tree: 'tree1' }))
  expect(await screen.findByRole('region', { name: 'cmd/main.go' })).toBeTruthy()
  const strip = screen.getByRole('group', { name: 'Changes' })
  expect(strip.textContent).not.toContain('as of')

  act(() => useStore.getState().noteDiffSnapshot(active.id, {
    time: hour(11), files: [], notCurrent: { since: hour(11), error: 'git diff: exit status 128' },
  }))
  expect(strip.textContent).toContain(`as of ${clockTime(hour(10))}`)

  act(() => useStore.getState().noteDiffSnapshot(active.id, { time: hour(12), files: [{ path: 'cmd/main.go', additions: 1, deletions: 1 }], tree: 'tree2' }))
  expect(strip.textContent).not.toContain('as of')
})

test('dates the file count from history when the only live snapshot is not current', async () => {
  seed(ready)
  useStore.setState({ connection: 'live' })
  vi.mocked(api.workspaceTimeline).mockImplementation(async (query) => ({
    events: (query.types?.includes('run.diff') ? [diffEvent(1, hour(10), { tree: 'tree1' })] : []) as never,
    next_seq: 2,
    more: false,
  }))
  act(() => useStore.getState().noteDiffSnapshot(active.id, { time: hour(11), files: [], notCurrent: { since: hour(11), error: 'git diff: exit status 128' } }))
  renderDiff()

  await waitFor(() => expect(screen.getByRole('group', { name: 'Changes' }).textContent).toContain(`as of ${clockTime(hour(10))}`))
})

test('reads whether the diff is current when the view opens before any live snapshot', async () => {
  seed(ready)
  vi.mocked(api.workspaceTimeline).mockResolvedValue({
    events: [{ seq: 1, time: hour(11), type: 'run.diff', payload: { files: null, not_current: { since: hour(11), error: 'git diff: exit status 128' } } }] as never,
    next_seq: 2,
    more: false,
  })
  renderDiff()
  expect((await screen.findByText(/^Diff not current since /)).closest('[role=status]')?.textContent).toContain('git diff: exit status 128')
})

test('a large patch since a message waits for Refresh like a large cumulative one', async () => {
  seed(afterMessage)
  recorded()
  vi.mocked(api.runPatch).mockResolvedValue({ run_id: active.id, base: 'tree1', patch: single('min.js', 1_100_000), truncated: false })
  renderDiff()
  chooseCompare(/fix the parser/)
  expect(await screen.findByRole('region', { name: 'min.js' })).toBeTruthy()

  act(() => useStore.getState().noteDiffSnapshot(active.id, { time: hour(11), files: [], tree: 'tree2' }))
  fireEvent.click(await screen.findByRole('button', { name: 'Load new changes' }))
  await waitFor(() => expect(api.runPatch).toHaveBeenCalledTimes(2))
  expect(api.runPatch).toHaveBeenLastCalledWith(active.id, { from: 'tree1' })
})

test('a message sent before the session changed anything compares against everything', async () => {
  seed(afterMessage)
  renderDiff()

  chooseCompare(/fix the parser/)
  expect(await screen.findByRole('button', { name: sinceMessage })).toBeTruthy()
  expect(api.workspaceTimeline).toHaveBeenCalledWith(expect.objectContaining({ types: ['run.diff'], before_seq: sent.seq }))
  expect(screen.getByRole('region', { name: 'cmd/main.go' })).toBeTruthy()
  expect(api.runPatch).not.toHaveBeenCalled()
})

test('a snapshot lookup that fails, or finds only failed snapshots, says why and keeps the comparison', async () => {
  seed(afterMessage)
  vi.mocked(api.workspaceTimeline).mockRejectedValue(new Error('timeline unavailable'))
  const failed = vi.spyOn(toast, 'error')
  renderDiff()

  chooseCompare(/fix the parser/)
  await waitFor(() => expect(failed).toHaveBeenCalledWith(`Changes since the ${clockTime(hour(10))} message could not be loaded: timeline unavailable`))
  expect(screen.getByRole('button', { name: 'All changes' })).toBeTruthy()

  vi.mocked(api.workspaceTimeline).mockResolvedValue({ events: [diffEvent(4, hour(9), { history_gap: true, snapshot_error: 'Snapshot input exceeded its retained capture limit' })] as never, next_seq: 9, more: false })
  chooseCompare(/fix the parser/)
  await waitFor(() => expect(failed).toHaveBeenLastCalledWith(`Changes since the ${clockTime(hour(10))} message could not be loaded: Snapshot input exceeded its retained capture limit`))
  expect(screen.getByRole('button', { name: 'All changes' })).toBeTruthy()
  expect(api.runPatch).not.toHaveBeenCalled()
})

test('keeps all changes usable across snapshot failures', () => {
  const failed: DiffSnapshot = { time: '2026-08-14T10:03:00Z', files: [], historyGap: true, snapshotError: 'Snapshot input exceeded its retained capture limit' }
  seed({ ...ready, snapshots: [failed] })
  renderDiff()
  expect(screen.getByRole('region', { name: 'cmd/main.go' })).toBeTruthy()
  expect(screen.getByRole('status').textContent).toContain(failed.snapshotError)
  expect(api.runPatch).not.toHaveBeenCalled()
})

test('names the untracked files the newest snapshot left out, as plain text', async () => {
  seed(ready)
  useStore.setState({ connection: 'live' })
  const MiB = 1024 * 1024
  vi.mocked(api.workspaceTimeline).mockResolvedValue({
    events: [diffEvent(1, hour(11), {
      tree: 'tree1',
      left_out: [
        { path: 'data/dump.sql', size: 900 * MiB },
        { path: '<img src=x onerror=alert(1)>.bin', size: 300 * MiB },
        { path: 'models/weights.safetensors', size: 128 * MiB + 1 },
      ],
    })] as never,
    next_seq: 2,
    more: false,
  })
  renderDiff()

  const notice = (await screen.findByText('Left out of the diff')).closest('[role=status]')!
  expect([...notice.querySelectorAll('li')].map((li) => li.textContent)).toEqual([
    'data/dump.sql, 900 MiB',
    '<img src=x onerror=alert(1)>.bin, 300 MiB',
    'models/weights.safetensors, 129 MiB',
  ])
  expect(notice.querySelector('img')).toBeNull()
  expect(notice.textContent).toContain('Untracked files over 128 MiB stay in the checkout but not in the diff. Delete them, move them, or add them to .gitignore.')
})

test('the left-out notice goes once a newer snapshot leaves nothing out', () => {
  const older: DiffSnapshot = { time: hour(11), files: [], tree: 'tree1', leftOut: [{ path: 'dump.sql', size: 200 * 1024 * 1024 }] }
  seed({ ...ready, snapshots: [older] })
  renderDiff()
  expect(screen.getByText('Left out of the diff').closest('[role=status]')?.textContent).toContain('dump.sql, 200 MiB')

  act(() => useStore.getState().setDiff(active.id, { snapshots: [{ time: hour(12), files: [], tree: 'tree2' }, older] }))
  expect(screen.queryByText('Left out of the diff')).toBeNull()
})

test('comments belong to the comparison they were written on', async () => {
  seed(afterMessage)
  recorded()
  vi.mocked(api.runPatch).mockResolvedValue({ run_id: active.id, base: 'tree1', patch, truncated: false })
  renderDiff()
  comment('cmd/main.go', '+new line', 'use the helper')

  chooseCompare(/fix the parser/)
  await waitFor(() => expect(api.runPatch).toHaveBeenCalledTimes(1))
  comment('notes.md', '+hello', 'and this one')
  expect(review(active.id).comments.map((c) => [c.body, c.scope])).toEqual([
    ['use the helper', ''],
    ['and this one', 'since:tree1'],
  ])

  vi.mocked(api.runPatch).mockResolvedValue({ run_id: active.id, base: 'tree1', patch: newFile, truncated: false })
  act(() => useStore.getState().noteDiffSnapshot(active.id, { time: hour(11), files: [], tree: 'tree2' }))
  const outdated = within(await screen.findByRole('region', { name: 'Outdated comments' }))
  expect(outdated.getAllByRole('article')).toHaveLength(1)
  expect(outdated.getByRole('article').textContent).toContain('and this one')
})

// The answer is for the revision the request was issued at; anything newer
// asks again, or the view would show a stale diff as fresh.
test('a snapshot arriving mid-fetch is answered by a second fetch', async () => {
  seed(ready)
  let land: (p: RunPatch) => void = () => {}
  const inFlight = new Promise<RunPatch>((resolve) => {
    land = resolve
  })
  const answer = (text: string): RunPatch => ({ run_id: active.id, base: 'abcdef12', patch: text, truncated: false })
  vi.mocked(api.runPatch).mockReturnValueOnce(inFlight).mockResolvedValue(answer(patch + newFile))
  renderDiff()

  act(() =>
    useStore.getState().noteDiffSnapshot(active.id, {
      time: '2026-08-14T10:03:00Z',
      files: [{ path: 'cmd/main.go', additions: 1, deletions: 1 }],
    }),
  )
  await waitFor(() => expect(api.runPatch).toHaveBeenCalledTimes(1))
  act(() =>
    useStore.getState().noteDiffSnapshot(active.id, {
      time: '2026-08-14T10:04:00Z',
      files: [{ path: 'newer.txt', additions: 1, deletions: 0 }],
    }),
  )
  expect(api.runPatch).toHaveBeenCalledTimes(1)

  await act(async () => {
    land(answer(patch))
    await inFlight
  })

  await waitFor(() => expect(api.runPatch).toHaveBeenCalledTimes(2))
  expect(await screen.findByRole('region', { name: 'newer.txt' })).toBeTruthy()
  expect(useStore.getState().diffs[active.id].fetched).toBe(2)
})

test('Changes opens a shared path on the other working branch, even with a different base', () => {
  atViewport(390, { pointer: 'coarse' })
  seed(ready)
  const other = toRecord({ ...peerRun, working_branch: 'team/upload', base_branch: 'release' })
  useStore.setState({
    runs: { ...useStore.getState().runs, [other.id]: other },
    overlaps: { [active.id]: [{ run_id: other.id, member_id: alice.id, files: ['cmd/main.go', 'db/schema.sql'] }] },
  })
  renderDiff()
  fireEvent.click(screen.getByRole('button', { name: '1 overlap' }))
  const shared = within(screen.getByRole('dialog', { name: 'Shared files' }))
  expect(shared.getByText('team/upload')).toBeTruthy()
  expect(shared.getByText('release')).toBeTruthy()
  fireEvent.click(shared.getByRole('button', { name: 'Open db/schema.sql in Bob’s changes' }))
  expect(useStore.getState().route.params).toMatchObject({ runId: other.id, view: 'changes', file: 'db/schema.sql' })
})

test('an open overlap disappears as soon as the other session finishes or becomes inaccessible', () => {
  seed(ready)
  const runs = useStore.getState().runs
  useStore.setState({ overlaps: { [active.id]: [{ run_id: peerRun.id, member_id: bob.id, files: ['cmd/main.go'] }] } })
  render(<ConflictChips run={runs[active.id]} />)
  fireEvent.click(screen.getByRole('button', { name: '1 overlap' }))
  const shared = { name: 'Open cmd/main.go in Bob’s changes' }
  expect(screen.getByRole('button', shared)).toBeTruthy()
  act(() => useStore.setState({ runs: { ...runs, [peerRun.id]: toRecord({ ...peerRun, status: 'completed' }) } }))
  expect(screen.queryByRole('button', shared)).toBeNull()
  act(() => useStore.setState({ runs }))
  expect(screen.getByRole('button', { name: '1 overlap' })).toBeTruthy()
  act(() => useStore.setState({ runs: { [active.id]: runs[active.id] } }))
  expect(screen.queryByRole('button', { name: '1 overlap' })).toBeNull()
})

it('sends an unknown run to the shared missing-run view', async () => {
  seed()
  useStore.setState({ hydrationError: null, streamDead: false })
  vi.mocked(api.runGet).mockRejectedValueOnce(Object.assign(new Error('session not found'), { status: 404 }))
  render(<ChangesView runID="run_missing" agent={agent()} agentName="Claude Code" />, { wrapper: RouteParams })
  expect(await screen.findByRole('button', { name: 'Back to board' })).toBeDefined()
  expect(api.runGet).toHaveBeenCalledWith('run_missing')
})

test('a coarse pointer wraps long lines until the toggle says otherwise, and the choice persists', async () => {
  atViewport(390, { pointer: 'coarse' })
  seed(ready)
  const first = renderDiff()

  const toggle = screen.getByRole('button', { name: 'Wrap lines' })
  expect(toggle.getAttribute('aria-pressed')).toBe('true')
  expect(screen.getByText(diffLine('+new line')).className).toContain('whitespace-pre-wrap')

  fireEvent.click(toggle)
  await waitFor(() => expect(toggle.getAttribute('aria-pressed')).toBe('false'))
  expect(screen.getByText(diffLine('+new line')).className).not.toContain('whitespace-pre-wrap')
  first.unmount()

  renderDiff()
  expect(screen.getByRole('button', { name: 'Wrap lines' }).getAttribute('aria-pressed')).toBe('false')
})

/** The number gutter of the line whose code reads `code`, marker included. */
function gutter(file: string, code: string) {
  return within(screen.getByRole('region', { name: file })).getByText(diffLine(code)).previousElementSibling as HTMLElement
}

function editor() {
  return screen.getByRole<HTMLTextAreaElement>('textbox', { name: /^Comment on / })
}

function comment(file: string, code: string, text: string) {
  fireEvent.click(gutter(file, code))
  fireEvent.change(editor(), { target: { value: text } })
  fireEvent.click(screen.getByRole('button', { name: 'Comment' }))
}

const sentBody = [
  "2 review comments on your changes. Each quotes the diff lines it is about; line numbers are the new file's unless marked removed.",
  '',
  '1. cmd/main.go:11',
  '```diff',
  '+new line',
  '```',
  'use the helper',
  '',
  '2. notes.md:1',
  '```diff',
  '+hello',
  '```',
  'say more',
].join('\n')

test('a comment pins under its line, can be edited and deleted, and brings the review bar with it', () => {
  seed(ready)
  renderDiff()
  expect(screen.queryByRole('group', { name: 'Review' })).toBeNull()

  fireEvent.click(gutter('cmd/main.go', '+new line'))
  expect(document.activeElement).toBe(editor())
  fireEvent.change(editor(), { target: { value: 'use the helper' } })
  expect(screen.queryByRole('group', { name: 'Review' })).toBeNull()
  fireEvent.click(screen.getByRole('button', { name: 'Comment' }))

  const card = screen.getByRole('article', { name: 'Comment on cmd/main.go:11' })
  expect(card.textContent).toContain('use the helper')
  expect(card.parentElement!.previousElementSibling!.textContent).toBe('11+new line')
  expect(within(screen.getByRole('group', { name: 'Review' })).getByText('1 comment')).toBeTruthy()
  expect(screen.getByRole('region', { name: 'cmd/main.go' }).querySelector('header')!.textContent).toContain('1 comment')
  // Drawn at the foot of the list, but reached by Tab before the files.
  expect(screen.getByRole('group', { name: 'Review' }).compareDocumentPosition(screen.getByRole('region', { name: 'cmd/main.go' }))).toBe(Node.DOCUMENT_POSITION_FOLLOWING)
  // The room under the tray is kept by what scrolls into view, not the list, so Tab into the tray scrolls nothing.
  expect(screen.getByRole('group', { name: 'Review' }).closest('.overflow-y-auto')!.className).not.toContain('scroll-pb')
  expect(card.className).toContain('scroll-mb-14')
  expect(gutter('cmd/main.go', '+new line').className).toContain('scroll-mb-14')

  fireEvent.click(within(card).getByRole('button', { name: 'Edit comment' }))
  fireEvent.change(editor(), { target: { value: 'use the existing helper' } })
  fireEvent.keyDown(editor(), { key: 'Enter', ctrlKey: true })
  expect(screen.getByRole('article', { name: 'Comment on cmd/main.go:11' }).textContent).toContain('use the existing helper')

  fireEvent.click(screen.getByRole('button', { name: 'Delete comment' }))
  expect(screen.queryByRole('article')).toBeNull()
  expect(screen.queryByRole('group', { name: 'Review' })).toBeNull()
})

test('Escape closes an editor nobody typed into and leaves a typed one alone', () => {
  seed(ready)
  renderDiff()
  fireEvent.click(gutter('cmd/main.go', '+new line'))
  fireEvent.change(editor(), { target: { value: 'half a thought' } })
  fireEvent.keyDown(editor(), { key: 'Escape' })
  expect(editor().value).toBe('half a thought')

  fireEvent.change(editor(), { target: { value: '' } })
  fireEvent.keyDown(editor(), { key: 'Escape' })
  expect(screen.queryByRole('textbox')).toBeNull()
})

test('a drag, a Shift-click and Shift with the arrow keys each make a range', () => {
  seed(ready)
  renderDiff()

  fireEvent.pointerDown(gutter('cmd/main.go', 'package main'), { button: 0 })
  fireEvent.pointerOver(gutter('cmd/main.go', '+new line'))
  act(() => void window.dispatchEvent(new Event('pointerup')))
  expect(editor().getAttribute('aria-label')).toBe('Comment on cmd/main.go:10-11')
  fireEvent.click(screen.getByRole('button', { name: 'Cancel' }))

  fireEvent.click(gutter('cmd/main.go', '+new line'))
  expect(editor().getAttribute('aria-label')).toBe('Comment on cmd/main.go:11')
  fireEvent.click(gutter('cmd/main.go', 'package main'), { shiftKey: true })
  expect(editor().getAttribute('aria-label')).toBe('Comment on cmd/main.go:10-11')
  expect(document.activeElement).toBe(editor())
  fireEvent.click(screen.getByRole('button', { name: 'Cancel' }))

  // Each file has one gutter button; closing an editor leaves it on that
  // comment's last line, and the arrow keys move it.
  const file = within(screen.getByRole('region', { name: 'cmd/main.go' }))
  const cursor = () => file.getByRole('button', { name: /^Comment on / })
  expect(cursor().getAttribute('aria-label')).toBe('Comment on line 11')
  expect(document.activeElement).toBe(cursor())
  fireEvent.keyDown(cursor(), { key: 'ArrowUp' })
  fireEvent.keyDown(cursor(), { key: 'ArrowUp' })
  expect(cursor()).toBe(gutter('cmd/main.go', 'package main'))
  expect(document.activeElement).toBe(cursor())
  fireEvent.keyDown(cursor(), { key: 'ArrowDown', shiftKey: true })
  expect(cursor().getAttribute('aria-label')).toBe('Comment on removed line 11')
  fireEvent.keyDown(cursor(), { key: 'ArrowDown', shiftKey: true })
  fireEvent.click(cursor())
  expect(editor().getAttribute('aria-label')).toBe('Comment on cmd/main.go:10-11')
  expect(screen.getAllByRole('textbox')).toHaveLength(1)
})

test('a drag whose press blurs a control in the same file still makes its range', () => {
  seed(ready)
  renderDiff()
  comment('cmd/main.go', '+new line', 'use the helper')
  const edit = screen.getByRole('button', { name: 'Edit comment' })
  edit.focus()

  fireEvent.pointerDown(gutter('cmd/main.go', 'package main'), { button: 0 })
  fireEvent.blur(edit)
  fireEvent.pointerOver(gutter('cmd/main.go', '+new line'))
  act(() => void window.dispatchEvent(new Event('pointerup')))

  expect(editor().getAttribute('aria-label')).toBe('Comment on cmd/main.go:10-11')
})

test('on a touch screen a tapped line shows its gutter, and a second tap on an empty editor makes a range', () => {
  atViewport(390, { pointer: 'coarse' })
  seed(ready)
  renderDiff()

  fireEvent.click(screen.getByText(diffLine('+new line')))
  expect(document.activeElement).toBe(screen.getByRole('button', { name: 'Comment on line 11' }))
  expect(screen.queryByRole('textbox')).toBeNull()

  fireEvent.click(gutter('cmd/main.go', '+new line'))
  fireEvent.click(gutter('cmd/main.go', 'package main'))
  expect(editor().getAttribute('aria-label')).toBe('Comment on cmd/main.go:10-11')

  fireEvent.change(editor(), { target: { value: 'typed' } })
  fireEvent.click(gutter('notes.md', '+hello'))
  expect(screen.getAllByRole('textbox')).toHaveLength(2)
})

test('send posts every comment as one message under the lease this tab holds and says where it went', async () => {
  seed(ready)
  renderDiff()
  comment('notes.md', '+hello', 'say more')
  comment('cmd/main.go', '+new line', 'use the helper')
  vi.mocked(api.runRoomPost).mockResolvedValueOnce({ message: roomMessage({ id: 'msg_review', run_id: active.id, kind: 'steer_request' }), receipt: 'sent' })

  fireEvent.click(screen.getByRole('button', { name: 'Send to agent' }))

  const bar = within(await screen.findByRole('group', { name: 'Review' }))
  expect((await bar.findByRole('status')).textContent).toContain('Sent 2 comments to Claude Code.')
  expect(api.runRoomPost).toHaveBeenCalledTimes(1)
  expect(vi.mocked(api.runRoomPost).mock.calls[0][0]).toMatchObject({
    workspace_id: active.workspace_id, run_id: active.id, kind: 'steer_request', body: sentBody,
    control_session_id: 'ctl', control_generation: 3,
  })
  expect(screen.queryByRole('article')).toBeNull()

  fireEvent.click(bar.getByRole('button', { name: 'Open the chat' }))
  expect(useStore.getState().route.params).toEqual({ runId: active.id, view: 'session', focus: 'composer' })
})

test('send takes the text in an open editor with it', async () => {
  seed(ready)
  renderDiff()
  comment('cmd/main.go', '+new line', 'use the helper')
  fireEvent.click(gutter('notes.md', '+hello'))
  fireEvent.change(editor(), { target: { value: 'say more' } })

  fireEvent.click(screen.getByRole('button', { name: 'Send to agent' }))

  await waitFor(() => expect(api.runRoomPost).toHaveBeenCalled())
  expect(vi.mocked(api.runRoomPost).mock.calls[0][0].body).toBe(sentBody)
  await waitFor(() => expect(screen.queryByRole('textbox')).toBeNull())
})

test('a send that fails keeps every comment, shows the server error, and resends under the same key', async () => {
  seed(ready)
  renderDiff()
  comment('cmd/main.go', '+new line', 'use the helper')
  vi.mocked(api.runRoomPost).mockRejectedValueOnce(new Error('run.room.post: connection lost'))

  fireEvent.click(screen.getByRole('button', { name: 'Send to agent' }))

  expect((await screen.findByRole('alert')).textContent).toBe('run.room.post: connection lost')
  expect(screen.getByRole('article', { name: 'Comment on cmd/main.go:11' })).toBeTruthy()

  fireEvent.click(screen.getByRole('button', { name: 'Send to agent' }))
  await screen.findByText(/^Sent 1 comment to Claude Code/)
  const [first, second] = vi.mocked(api.runRoomPost).mock.calls.map(([request]) => request.idempotency_key)
  expect(second).toBe(first)
})

test('text changed while a send is out stays, and a send that outlives a sign-in leaves nothing behind', async () => {
  seed(ready)
  renderDiff()
  comment('cmd/main.go', '+new line', 'use the helper')
  comment('notes.md', '+hello', 'say more')
  let answer!: () => void
  let answers = 0
  vi.mocked(api.runRoomPost).mockImplementation(() => new Promise((resolve) => {
    answer = () => resolve({ message: roomMessage({ id: `msg_${++answers}`, run_id: active.id, kind: 'steer_request' }), receipt: 'sent' })
  }))
  onTestFinished(() => {
    vi.mocked(api.runRoomPost).mockImplementation(async () => ({ message: roomMessage() }))
    useStore.setState({ identityKey: null, roomMessages: {} })
  })

  fireEvent.click(screen.getByRole('button', { name: 'Send to agent' }))
  await waitFor(() => expect(api.runRoomPost).toHaveBeenCalledTimes(1))
  fireEvent.click(within(screen.getByRole('article', { name: 'Comment on notes.md:1' })).getByRole('button', { name: 'Edit comment' }))
  fireEvent.change(editor(), { target: { value: 'say much more' } })
  await act(async () => answer())

  expect(screen.queryByRole('article', { name: 'Comment on cmd/main.go:11' })).toBeNull()
  expect(editor().value).toBe('say much more')

  fireEvent.click(screen.getByRole('button', { name: 'Comment' }))
  fireEvent.click(screen.getByRole('button', { name: 'Send to agent' }))
  await waitFor(() => expect(api.runRoomPost).toHaveBeenCalledTimes(2))
  act(() => useStore.setState({ identityKey: 'someone-else' }))
  await act(async () => answer())

  expect(screen.queryByRole('group', { name: 'Review' })).toBeNull()
  const stored = useStore.getState().roomMessages[active.id].map((entry) => entry.id)
  expect(stored).toContain('msg_1')
  expect(stored).not.toContain('msg_2')
})

test('an emptied editor sends its pinned text, and an editor nobody typed into stays open', async () => {
  seed(ready)
  renderDiff()
  comment('cmd/main.go', '+new line', 'use the helper')
  comment('notes.md', '+hello', 'say more')
  fireEvent.click(within(screen.getByRole('article', { name: 'Comment on notes.md:1' })).getByRole('button', { name: 'Edit comment' }))
  fireEvent.change(editor(), { target: { value: '' } })
  expect(within(screen.getByRole('group', { name: 'Review' })).getByText('2 comments')).toBeTruthy()
  fireEvent.click(gutter('cmd/main.go', 'package main'))

  fireEvent.click(screen.getByRole('button', { name: 'Send to agent' }))

  await screen.findByText(/^Sent 2 comments to Claude Code/)
  expect(vi.mocked(api.runRoomPost).mock.calls[0][0].body).toBe(sentBody)
  expect(editor().getAttribute('aria-label')).toBe('Comment on cmd/main.go:10')
})

// A tooltip never opens under a finger, so the sentence Send names as its description is on screen.
const sendNote = (button: HTMLElement) => {
  const note = document.getElementById(button.getAttribute('aria-describedby') ?? '')
  expect(note?.classList.contains('sr-only')).toBe(false)
  return note?.textContent
}

test('a send error stays in the bar when the run stops taking messages', async () => {
  seed(ready)
  renderDiff()
  comment('cmd/main.go', '+new line', 'use the helper')
  vi.mocked(api.runRoomPost).mockRejectedValueOnce(new Error('run.room.post: connection lost'))
  fireEvent.click(screen.getByRole('button', { name: 'Send to agent' }))
  await screen.findByRole('alert')

  act(() => useStore.setState({ runs: { [active.id]: toRecord(run({ id: active.id, status: 'completed' })) } }))

  expect(screen.getByRole('alert').textContent).toBe('run.room.post: connection lost')
  expect(sendNote(screen.getByRole('button', { name: 'Send to agent' }))).toBe('This session has finished.')
  expect(screen.getByRole('button', { name: 'Send to agent' }).getAttribute('aria-disabled')).toBe('true')
})

test('a message the server could not deliver keeps the comments and says why', async () => {
  seed(ready)
  renderDiff()
  comment('cmd/main.go', '+new line', 'use the helper')
  vi.mocked(api.runRoomPost).mockResolvedValueOnce({
    message: roomMessage({ run_id: active.id, kind: 'steer_request', state: 'not_sent', failure: { code: 'session_unavailable', message: 'session session unavailable' } }),
    receipt: 'not_sent',
  })

  fireEvent.click(screen.getByRole('button', { name: 'Send to agent' }))

  expect((await screen.findByRole('alert')).textContent).toBe('Not sent: session session unavailable.')
  expect(screen.getByRole('article', { name: 'Comment on cmd/main.go:11' })).toBeTruthy()
})

test('when a teammate controls the session the bar explains the wait before and after sending', async () => {
  seed(ready)
  useStore.setState({ runs: { [active.id]: toRecord({ ...active, controller_member_id: bob.id }) } })
  renderDiff({ localControl: false, roomControl: undefined, controlUnavailable: true })
  comment('cmd/main.go', '+new line', 'use the helper')
  const bar = within(screen.getByRole('group', { name: 'Review' }))
  expect(sendNote(bar.getByRole('button', { name: 'Send to agent' }))).toBe('Delivers in 45 s unless the controller decides sooner.')
  vi.mocked(api.runRoomPost).mockResolvedValueOnce({ message: roomMessage({ id: 'msg_queued', run_id: active.id, kind: 'steer_request', state: 'queued' }) })

  fireEvent.click(bar.getByRole('button', { name: 'Send to agent' }))

  expect((await screen.findByRole('status')).textContent).toContain('1 comment queued for Claude Code. Delivers in 45 s unless the controller decides sooner.')
  expect(vi.mocked(api.runRoomPost).mock.calls[0][0]).not.toHaveProperty('control_session_id')

  act(() => useStore.getState().upsertRoomMessage(roomMessage({ id: 'msg_queued', run_id: active.id, kind: 'steer_request', state: 'denied', updated_at: '2026-08-14T10:01:00Z' })))
  expect(screen.getByRole('status').textContent).toContain('The controller declined your 1 comment. The text is in the chat.')
})

test('the bar shows no 45 s wait when my other tab controls the run, even during reconnect', () => {
  seed(ready)
  onTestFinished(() => {
    useStore.setState({ info: null })
  })
  useStore.setState({ runs: { [active.id]: toRecord({ ...active, controller_member_id: alice.id }) }, info: serverInfo })
  renderDiff({ localControl: false, roomControl: undefined, controlUnavailable: true })
  comment('cmd/main.go', '+new line', 'use the helper')
  const bar = within(screen.getByRole('group', { name: 'Review' }))
  expect(bar.queryByText('Delivers in 45 s unless the controller decides sooner.')).toBeNull()
  expect(bar.getByRole('button', { name: 'Send to agent' })).toHaveProperty('disabled', false)

  act(() => useStore.setState({ roomStatus: { [active.id]: { workspace_id: workspace.id, run_id: active.id, protected: false, controller: { member_id: alice.id, connected: false, acquired_at: '2026-08-14T10:00:00Z' }, watchers: [], queued_steers: 0 } } }))
  expect(bar.queryByText('Delivers in 45 s unless the controller decides sooner.')).toBeNull()
  expect(bar.getByRole('button', { name: 'Send to agent' })).toHaveProperty('disabled', false)
})

test('a run that cannot take a message disables send and says why', () => {
  seed(ready)
  useStore.setState({ runs: { [active.id]: toRecord(run({ id: active.id, status: 'completed' })) } })
  const view = renderDiff()
  comment('cmd/main.go', '+new line', 'use the helper')
  const bar = within(screen.getByRole('group', { name: 'Review' }))
  expect(bar.getByRole('button', { name: 'Send to agent' }).getAttribute('aria-disabled')).toBe('true')
  expect(sendNote(bar.getByRole('button', { name: 'Send to agent' }))).toBe('This session has finished.')
  view.unmount()

  onTestFinished(() => {
    useStore.setState({ info: null })
  })
  useStore.setState({ runs: { [active.id]: toRecord(run({ id: active.id, member_id: bob.id })) }, info: { ...serverInfo, member: vera } })
  renderDiff()
  expect(screen.getByRole('button', { name: 'Send to agent' }).getAttribute('aria-disabled')).toBe('true')
  expect(sendNote(screen.getByRole('button', { name: 'Send to agent' }))).toBe('You can watch this session but not message the agent.')
})

test('discarding asks first, then removes every comment', async () => {
  seed(ready)
  renderDiff()
  comment('cmd/main.go', '+new line', 'use the helper')
  comment('notes.md', '+hello', 'say more')

  fireEvent.click(screen.getByRole('button', { name: 'Discard' }))
  const dialog = within(await screen.findByRole('alertdialog', { name: 'Discard 2 comments?' }))
  fireEvent.click(dialog.getByRole('button', { name: 'Keep' }))
  expect(screen.getAllByRole('article')).toHaveLength(2)

  fireEvent.click(screen.getByRole('button', { name: 'Discard' }))
  fireEvent.click(within(await screen.findByRole('alertdialog')).getByRole('button', { name: 'Discard' }))
  await waitFor(() => expect(screen.queryByRole('article')).toBeNull())
  expect(screen.queryByRole('group', { name: 'Review' })).toBeNull()
})

test('a comment follows its line through a refresh, and is kept as outdated when the line or the file goes', async () => {
  seed(ready)
  const view = renderDiff()
  comment('cmd/main.go', '+new line', 'use the helper')
  const refresh = (next: string) => act(() => useStore.getState().applyPatch({ run_id: active.id, base: ready.base, patch: next, truncated: false }, 0, ''))

  refresh(patch.replace('@@ -10,3 +10,3 @@\n package main', '@@ -10,3 +10,4 @@\n package main\n+import "fmt"'))
  expect(screen.getByRole('article', { name: 'Comment on cmd/main.go:12' }).textContent).toContain('use the helper')

  view.unmount()
  renderDiff()
  expect(screen.getByRole('article', { name: 'Comment on cmd/main.go:12' })).toBeTruthy()

  refresh(patch.replace('+new line', '+newer line'))
  const outdated = screen.getByRole('article', { name: 'Comment on cmd/main.go:11' })
  expect(outdated.textContent).toContain('Outdated')
  expect(within(outdated).getByText(diffLine('+new line'))).toBeTruthy()
  expect(outdated.textContent).toContain('use the helper')
  expect(within(outdated).getByText(/It is sent with this quote\./).closest('p')!.className).not.toContain('truncate')
  expect(within(screen.getByRole('region', { name: 'cmd/main.go' })).getByText(diffLine('+newer line'))).toBeTruthy()

  refresh(newFile)
  expect(within(screen.getByRole('region', { name: 'Outdated comments' })).getByRole('article', { name: 'Comment on cmd/main.go:11' })).toBeTruthy()

  fireEvent.click(screen.getByRole('button', { name: 'Send to agent' }))
  await waitFor(() => expect(api.runRoomPost).toHaveBeenCalled())
  expect(vi.mocked(api.runRoomPost).mock.calls[0][0].body).toContain('1. cmd/main.go:11 (these lines have changed since the comment was written)\n```diff\n+new line\n```\nuse the helper')
})

test('a route that names a file opens the current diff at it', async () => {
  seed(ready)
  useStore.setState({ route: { name: 'run', params: { runId: active.id, view: 'changes', file: 'db/schema.sql' } } })
  renderDiff()

  expect(screen.getByRole('button', { name: 'Collapse db/schema.sql' })).toBeTruthy()
  const files = within(screen.getByRole('navigation', { name: 'Changed files' }))
  expect(files.getByRole('button', { name: /schema\.sql/ }).getAttribute('aria-current')).toBe('true')

  act(() => useStore.getState().navigate('run', { runId: active.id, view: 'changes', file: 'notes.md' }))
  await waitFor(() => expect(files.getByRole('button', { name: /notes\.md/ }).getAttribute('aria-current')).toBe('true'))
})

function single(path: string, characters: number): string {
  return `diff --git a/${path} b/${path}\nnew file mode 100644\n--- /dev/null\n+++ b/${path}\n@@ -0,0 +1 @@\n+${'x'.repeat(characters)}\n`
}

test('a 20 MB patch splits quickly into files with counts and no line parsing', () => {
  const body = Array.from({ length: 200_000 }, (_, i) => `+${String(i).padStart(6, '0')} ${'y'.repeat(90)}`)
  const huge = ['diff --git a/huge.txt b/huge.txt', '--- a/huge.txt', '+++ b/huge.txt', '@@ -0,0 +1,200000 @@', ...body, ''].join('\n')
  const text = Array.from({ length: 2000 }, (_, i) => added(`dir/f${i}.txt`, 10)).join('') + single('min.js', 5_000_000) + huge
  expect(text.length).toBeGreaterThan(20_000_000)

  const started = performance.now()
  const files = parsePatch(text)
  const elapsed = performance.now() - started

  expect(elapsed).toBeLessThan(1500)
  expect(files).toHaveLength(2002)
  expect(files.at(-2)).toMatchObject({ path: 'min.js', contentLines: 1, additions: 1 })
  expect(files.at(-1)).toMatchObject({ path: 'huge.txt', contentLines: 200_000, additions: 200_000 })
  expect(files[0].lines[0]).toEqual({ kind: 'hunk', text: '@@ -0,0 +1,10 @@' })
  expect(files[0].lines).toBe(files[0].lines)
})

test('a refetch keeps the file objects whose text did not change', () => {
  const before = parsePatch(patch)
  const after = parsePatch(patch.replace('+new line', '+newer line') + newFile, before)

  expect(after.map((file) => file.path)).toEqual(['cmd/main.go', 'db/schema.sql', 'notes.md', 'newer.txt'])
  expect(after[0]).not.toBe(before[0])
  expect(after[0].lines).toContainEqual({ kind: 'add', text: 'newer line', new: 11 })
  expect(after[1]).toBe(before[1])
  expect(after[2]).toBe(before[2])
})

test('a file big in bytes starts closed, says its size and caps what one line renders', () => {
  seed({ ...ready, patch: single('min.js', 600_000) + added('small.txt', 3) })
  renderDiff()

  const bundle = screen.getByRole('region', { name: 'min.js' })
  expect(bundle.textContent).toContain('586 KiB')
  expect(within(bundle).queryByText(diffLine(/^\+x/))).toBeNull()
  expect(screen.getByRole('button', { name: 'Collapse small.txt' })).toBeTruthy()

  fireEvent.click(screen.getByRole('button', { name: 'Expand min.js' }))
  const line = within(bundle).getByText(/more characters$/).parentElement!
  expect(line.textContent!.length).toBeLessThan(3100)
  expect(line.textContent).toContain('… 597,000 more characters')
})

test('many files mount a bounded number of file sections and list rows', () => {
  seed({ ...ready, patch: Array.from({ length: 400 }, (_, i) => added(`dir/f${i}.txt`, 2)).join('') })
  renderDiff()

  expect(screen.getByRole('group', { name: 'Changes' }).textContent).toContain('400 files')
  expect(document.querySelectorAll('section[aria-label^="dir/"]').length).toBeLessThan(100)
  expect(within(screen.getByRole('navigation', { name: 'Changed files' })).queryAllByRole('listitem').length).toBeLessThan(100)
})

test('the strip menu lists a bounded number of files and says how many it left out', () => {
  seed({ ...ready, patch: Array.from({ length: 150 }, (_, i) => added(`dir/f${i}.txt`, 1)).join('') })
  renderDiff()

  fireEvent.pointerDown(screen.getByRole('button', { name: /150 files/ }), { button: 0, ctrlKey: false })
  expect(screen.getAllByRole('menuitem')).toHaveLength(100)
  expect(screen.getByText('50 more files are not listed.')).toBeTruthy()
})

const big = (text: string) => single('min.js', 1_100_000) + text

test('a large patch is not refetched on a new snapshot; the strip offers New changes and Refresh loads them', async () => {
  seed({ ...ready, patch: big(patch) })
  vi.mocked(api.runPatch).mockResolvedValue({ run_id: active.id, base: 'abcdef12', patch: big(patch + newFile), truncated: false })
  renderDiff()

  act(() => useStore.getState().noteDiffSnapshot(active.id, { time: '2026-08-14T10:03:00Z', files: [{ path: 'newer.txt', additions: 1, deletions: 0 }] }))
  const refresh = await screen.findByRole('button', { name: 'Load new changes' })
  // A phone gives the strip's tools a line of their own, and a narrow one folds this button to its icon, so Publish stays in reach.
  expect(screen.getByRole('group', { name: 'Changes' }).className).toContain('max-md:flex-col')
  expect(within(refresh).getByText('Load new changes').className).toContain('@max-[30rem]:sr-only')
  expect(api.runPatch).not.toHaveBeenCalled()
  expect(screen.queryByRole('region', { name: 'newer.txt' })).toBeNull()

  fireEvent.click(refresh)
  expect(await screen.findByRole('region', { name: 'newer.txt' })).toBeTruthy()
  expect(api.runPatch).toHaveBeenCalledTimes(1)
  expect(screen.queryByRole('button', { name: 'Load new changes' })).toBeNull()
})

test('a failed refresh of a large patch keeps it on screen with the server error', async () => {
  seed({ ...ready, patch: big(patch) })
  vi.mocked(api.runPatch).mockRejectedValue(new Error('patch store unavailable'))
  renderDiff()

  act(() => useStore.getState().noteDiffSnapshot(active.id, { time: '2026-08-14T10:03:00Z', files: [] }))
  fireEvent.click(await screen.findByRole('button', { name: 'Load new changes' }))

  expect((await screen.findByRole('alert')).textContent).toContain('patch store unavailable')
  expect(screen.getByRole('region', { name: 'cmd/main.go' })).toBeTruthy()
})

test('a remount during a fetch does not start a second one', async () => {
  seed({ ...ready, revision: 1 })
  let land: (p: RunPatch) => void = () => {}
  vi.mocked(api.runPatch).mockReturnValue(new Promise<RunPatch>((resolve) => (land = resolve)))
  const first = renderDiff()
  await waitFor(() => expect(api.runPatch).toHaveBeenCalledTimes(1))
  first.unmount()
  renderDiff()
  expect(api.runPatch).toHaveBeenCalledTimes(1)
  await act(async () => land({ run_id: active.id, base: 'abcdef12', patch, truncated: false }))
})
