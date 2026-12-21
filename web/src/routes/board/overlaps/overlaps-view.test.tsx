import { act, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { api } from '@/lib/api'
import type { GatewayCapabilities, Run, RunDiffPayload } from '@/lib/types'
import { Board } from '@/routes/board'
import { ConflictChips } from '@/routes/diff/conflict-chips'
import { useStore } from '@/store'
import { diffSnapshot, initialDiff } from '@/store/diff'
import { toRecord } from '@/store/runs'
import { alice, bob, run, serverInfo, workspace } from '@/test/fixtures'

vi.mock('@/lib/api', async (importOriginal) => {
  const actual = await importOriginal<typeof import('@/lib/api')>()
  const { fakeApi } = await import('@/test/fixtures')
  return { ...actual, api: fakeApi() }
})

const everyMethod: GatewayCapabilities = { gateway: 'remote', methods: ['*'], ws: [] }
const mine = run({ id: 'run_mine', task: 'Add rate limiting to the public API', base_commit: 'abc', base_branch: 'main' })
const theirs = run({ id: 'run_theirs', task: 'Round invoice totals to cents', member_id: bob.id, account_member_id: bob.id, base_commit: 'abc', base_branch: 'main' })

function changes(...files: [string, number, number][]): RunDiffPayload {
  return { files: files.map(([path, additions, deletions]) => ({ path, additions, deletions })) }
}

function seed(runs: Run[], over: Partial<ReturnType<typeof useStore.getState>> = {}) {
  useStore.setState({
    workspaces: { [workspace.id]: { ...workspace, steer_others: 'admins_only', role: 'collaborator' } },
    activeWorkspace: workspace.id,
    capabilities: everyMethod,
    info: { ...serverInfo, member: { ...alice, role: 'collaborator' } },
    members: { [alice.id]: alice, [bob.id]: bob },
    runs: Object.fromEntries(runs.map((r) => [r.id, toRecord(r)])),
    diffs: {
      run_mine: { ...initialDiff, snapshots: [diffSnapshot('2026-08-14T10:00:00Z', changes(['src/api/router.ts', 9, 2], ['src/a.ts', 1, 0]))] },
      run_theirs: { ...initialDiff, snapshots: [diffSnapshot('2026-08-14T10:00:00Z', changes(['src/api/router.ts', 3, 0]))] },
    },
    overlaps: {
      run_mine: [{ run_id: 'run_theirs', member_id: bob.id, files: ['src/api/router.ts'] }],
      run_theirs: [{ run_id: 'run_mine', member_id: alice.id, files: ['src/api/router.ts'] }],
    },
    overlapsError: null,
    overlapFile: '',
    ownerFilter: '',
    boardViews: { [workspace.id]: 'overlaps' },
    hydrated: true,
    hydrationError: null,
    route: { name: 'board', params: {} },
    ...over,
  })
}

it('lists a file two live sessions change, and opening it shows both with the actions the member may take', async () => {
  // The side panel was hidden on another page; picking a file shows it again.
  seed([mine, theirs], { sidePanelOpen: false })
  vi.mocked(api.filesDiff).mockResolvedValue({ patch: 'diff --git a/src/api/router.ts b/src/api/router.ts\n--- a/src/api/router.ts\n+++ b/src/api/router.ts\n@@ -14,1 +14,1 @@\n-a\n+b\n', truncated: false })
  render(<Board />)
  expect(screen.getByRole('heading', { name: '1 file is changed by more than one live session' })).toBeDefined()
  const table = within(screen.getByRole('region', { name: 'Shared files by session' }))
  expect(table.getByRole('button', { name: 'Round invoice totals to cents changes src/api/router.ts' })).toBeDefined()
  // Your own band and cards carry no avatar; other people's do.
  expect(table.queryByRole('img', { name: 'You' })).toBeNull()
  expect(table.getByRole('img', { name: 'Bob' })).toBeDefined()

  fireEvent.click(table.getByRole('button', { name: /^src\/api\/router\.ts/ }))
  expect(useStore.getState().sidePanelOpen).toBe(true)
  const yours = within(screen.getByRole('article', { name: 'Add rate limiting to the public API' }))
  const bobs = within(screen.getByRole('article', { name: 'Round invoice totals to cents' }))
  expect(yours.queryByRole('img', { name: 'Alice' })).toBeNull()
  expect(bobs.getByRole('img', { name: 'Bob' })).toBeDefined()
  expect(yours.getByRole('button', { name: 'Message the agent' })).toBeDefined()
  // Only admins may steer other people's sessions in this workspace.
  expect(bobs.queryByRole('button', { name: 'Message the agent' })).toBeNull()
  expect(bobs.getByText(theirs.branch)).toBeDefined()
  fireEvent.click(bobs.getByRole('button', { name: 'Open in Changes' }))
  expect(useStore.getState().route).toEqual({ name: 'run', params: expect.objectContaining({ runId: 'run_theirs', view: 'changes', file: 'src/api/router.ts' }) })
})

it('says when the sessions start from different bases and reads no lines', () => {
  seed([mine, { ...theirs, base_commit: 'def', base_branch: 'release' }])
  vi.mocked(api.filesDiff).mockClear()
  render(<Board />)
  fireEvent.click(screen.getByRole('button', { name: /^src\/api\/router\.ts/ }))
  expect(screen.getByText('They start from different bases, so their lines do not line up.')).toBeDefined()
  expect(api.filesDiff).not.toHaveBeenCalled()
})

it('names the base lines both sessions change', async () => {
  seed([mine, theirs])
  vi.mocked(api.filesDiff).mockResolvedValue({ patch: 'diff --git a/f b/f\n--- a/f\n+++ b/f\n@@ -14,1 +14,1 @@\n-a\n+b\n', truncated: false })
  render(<Board />)
  fireEvent.click(screen.getByRole('button', { name: /^src\/api\/router\.ts/ }))
  expect(await screen.findByText('Both change line 14 of main. Agree on it first.')).toBeDefined()
})

it('reads the lines again when a session takes a new snapshot', async () => {
  seed([mine, theirs])
  const patch = (line: number) => ({ patch: `diff --git a/f b/f\n--- a/f\n+++ b/f\n@@ -${line},1 +${line},1 @@\n-a\n+b\n`, truncated: false })
  vi.mocked(api.filesDiff).mockImplementation(async (runID) => patch(runID === 'run_mine' ? 14 : 40))
  render(<Board />)
  fireEvent.click(screen.getByRole('button', { name: /^src\/api\/router\.ts/ }))
  expect(await screen.findByText('They change different lines of main, which usually merges cleanly.')).toBeDefined()
  vi.mocked(api.filesDiff).mockResolvedValue(patch(14))
  act(() => useStore.getState().noteDiffSnapshot('run_theirs', diffSnapshot('2026-08-14T10:05:00Z', changes(['src/api/router.ts', 4, 1]))))
  expect(await screen.findByText('Both change line 14 of main. Agree on it first.')).toBeDefined()
})

it('shows the real error of a failed overlap read, with Retry', async () => {
  seed([mine, theirs], { overlaps: {}, overlapsError: 'run.overlaps: overlap: list active sessions: context deadline exceeded' })
  vi.mocked(api.runOverlaps).mockResolvedValue([{ run_id: 'run_mine', with: [{ run_id: 'run_theirs', member_id: bob.id, files: ['src/api/router.ts'] }] }])
  render(<Board />)
  const alert = within(screen.getByRole('alert'))
  expect(alert.getByText('run.overlaps: overlap: list active sessions: context deadline exceeded')).toBeDefined()
  fireEvent.click(alert.getByRole('button', { name: 'Retry' }))
  await waitFor(() => expect(screen.getByRole('heading', { name: '1 file is changed by more than one live session' })).toBeDefined())
})

it('rests on No overlaps when no two live sessions share a file', () => {
  seed([mine, theirs], { overlaps: {} })
  render(<Board />)
  expect(screen.getByRole('heading', { name: 'No overlaps' })).toBeDefined()
  expect(screen.getByText('2 live sessions in main-repo. No two change the same file.')).toBeDefined()
})

it('reads a session’s changes once, only for sessions without a live snapshot', async () => {
  seed([mine, theirs], { diffs: {} })
  vi.mocked(api.workspaceTimeline).mockClear()
  const view = render(<Board />)
  await waitFor(() => expect(api.workspaceTimeline).toHaveBeenCalledTimes(2))
  expect(vi.mocked(api.workspaceTimeline).mock.calls.map(([query]) => query.run_id).sort()).toEqual(['run_mine', 'run_theirs'])
  view.unmount()
  render(<Board />)
  await waitFor(() => expect(useStore.getState().diffs.run_mine?.persisted).toBeDefined())
  expect(api.workspaceTimeline).toHaveBeenCalledTimes(2)
})

it('draws the same table in a card’s overlap popover, and opens the Overlaps view at its file', () => {
  seed([mine, theirs], { boardViews: {}, route: { name: 'run', params: { runId: 'run_mine' } }, sidePanelOpen: false })
  render(<ConflictChips run={useStore.getState().runs.run_mine} />)
  fireEvent.click(screen.getByRole('button', { name: '1 overlap' }))
  const popover = within(screen.getByRole('dialog', { name: 'Shared files' }))
  expect(popover.getByRole('button', { name: 'Open src/api/router.ts in Bob’s changes' })).toBeDefined()
  expect(popover.getByRole('button', { name: 'Open src/api/router.ts in this session’s changes' })).toBeDefined()
  expect(popover.getByText('+3')).toBeDefined()
  fireEvent.click(popover.getByRole('button', { name: 'Open in Overlaps' }))
  expect(useStore.getState()).toMatchObject({ boardViews: { [workspace.id]: 'overlaps' }, overlapFile: 'src/api/router.ts', sidePanelOpen: true, route: { name: 'board' } })
})

it('says when every session adds the file, without reading lines', () => {
  const added = (additions: number) => ({ ...initialDiff, snapshots: [diffSnapshot('2026-08-14T10:00:00Z', { files: [{ path: 'src/api/router.ts', additions, deletions: 0, status: 'added' }] })] })
  seed([mine, theirs], { diffs: { run_mine: added(9), run_theirs: added(3) } })
  vi.mocked(api.filesDiff).mockClear()
  render(<Board />)
  fireEvent.click(screen.getByRole('button', { name: /^src\/api\/router\.ts/ }))
  expect(screen.getByText('They each add this file. Agree on one version first.')).toBeDefined()
  expect(api.filesDiff).not.toHaveBeenCalled()
})

it('folds an owner’s sessions into one column that counts them', async () => {
  const second = run({ id: 'run_second', task: 'Cache the pricing table', created_at: '2026-08-14T11:00:00Z' })
  seed([mine, second, theirs], {
    overlaps: {
      run_mine: [{ run_id: 'run_theirs', member_id: bob.id, files: ['src/api/router.ts'] }, { run_id: 'run_second', member_id: alice.id, files: ['src/api/router.ts'] }],
    },
    diffs: {},
  })
  render(<Board />)
  const table = within(await screen.findByRole('region', { name: 'Shared files by session' }))
  // Bob has one session here, so his band has nothing to fold.
  expect(table.queryByRole('button', { name: 'Fold Bob’s sessions' })).toBeNull()
  fireEvent.click(table.getByRole('button', { name: 'Fold your sessions' }))
  expect(table.getByRole('columnheader', { name: '2 sessions' })).toBeDefined()
  expect(table.getByRole('button', { name: 'Show your 2 sessions' }).getAttribute('aria-expanded')).toBe('false')
})

it('fades the table’s right edge while sessions sit past it', () => {
  const size = (name: 'scrollWidth' | 'clientWidth', px: number) => vi.spyOn(HTMLElement.prototype, name, 'get').mockReturnValue(px)
  const spies = [size('scrollWidth', 900), size('clientWidth', 600)]
  onTestFinished(() => spies.forEach((spy) => spy.mockRestore()))
  seed([mine, theirs])
  render(<Board />)
  const region = screen.getByRole('region', { name: 'Shared files by session' })
  expect(region.hasAttribute('data-more')).toBe(true)
  Object.defineProperty(region, 'scrollLeft', { value: 300 })
  fireEvent.scroll(region)
  expect(region.hasAttribute('data-more')).toBe(false)
})
