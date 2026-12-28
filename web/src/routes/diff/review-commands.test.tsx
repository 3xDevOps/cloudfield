import { fireEvent, render, screen, waitFor } from '@testing-library/react'
import { toast } from 'sonner'
import { ReviewCommands } from '@/routes/diff/review-commands'
import { useStore } from '@/store'
import { initialDiff } from '@/store/diff'
import { toRecord, type RunRecord } from '@/store/runs'
import { alice, run, workspace } from '@/test/fixtures'

vi.mock('@/lib/api', async () => {
  const { fakeApi } = await import('@/test/fixtures')
  return { api: fakeApi(), API_BASE: '/api/v1', ApiError: Error }
})

vi.mock('sonner', () => ({
  toast: { success: vi.fn(), error: vi.fn(), info: vi.fn() },
}))

const active = run({ id: 'run_1' })

function seed() {
  const record = toRecord(run({ id: active.id }))
  useStore.setState({
    workspaces: { [workspace.id]: workspace },
    activeWorkspace: workspace.id,
    members: { [alice.id]: alice },
    runs: { [active.id]: record },
    diffs: { [active.id]: { ...initialDiff, base: 'abcdef1234567890' } },
    pulls: {},
    // The tab's local-review block is gated on the verb that fetches into a
    // repository on this machine.
    capabilities: { gateway: 'local', methods: ['*'], ws: [], local: ['pull'] },
    hydrated: true,
  })
  return record
}

function renderCommands(record: RunRecord) {
  return render(<ReviewCommands run={record} />)
}

beforeEach(() => {
  vi.clearAllMocks()
})

test('the review commands name the fetched branch and the base', () => {
  renderCommands(seed())
  expect(
    screen.getByText(`git log --oneline cloudfield/${active.branch}`),
  ).toBeTruthy()
  expect(
    screen.getByText(`git diff abcdef12...cloudfield/${active.branch}`),
  ).toBeTruthy()
})

test('after a pull the review commands name the remote the branch landed under', () => {
  const record = seed()
  useStore.setState({
    pulls: { [active.id]: { branch: active.branch, ref: `refs/remotes/cloudfield/${active.branch}`, output: '', current: false, dirty: false } },
  })
  renderCommands(record)
  expect(screen.getByText(`git log --oneline cloudfield/${active.branch}`)).toBeTruthy()
  expect(screen.getByText(`git diff abcdef12...cloudfield/${active.branch}`)).toBeTruthy()
})

test.each([
  ["Team/O'Brien", `'cloudfield/Team/O'\\''Brien'`, `'abcdef12...cloudfield/Team/O'\\''Brien'`],
  ['a;b$(c)', `'cloudfield/a;b$(c)'`, `'abcdef12...cloudfield/a;b$(c)'`],
])('the review commands quote the branch name %j as one word', (branch, log, diff) => {
  const record = seed()
  useStore.setState({ runs: { [active.id]: { ...record, branch } } })
  renderCommands({ ...record, branch })
  expect(screen.getByText(`git log --oneline ${log}`)).toBeTruthy()
  expect(screen.getByText(`git diff ${diff}`)).toBeTruthy()
})

test('after a pull the review commands quote the branch name under its remote', () => {
  const record = seed()
  const branch = 'a;b$(c)'
  useStore.setState({ pulls: { [active.id]: { branch, ref: `refs/remotes/cloudfield/${branch}`, output: '', current: false, dirty: false } } })
  renderCommands({ ...record, branch })
  expect(screen.getByText(`git log --oneline 'cloudfield/a;b$(c)'`)).toBeTruthy()
  expect(screen.getByText(`git diff 'abcdef12...cloudfield/a;b$(c)'`)).toBeTruthy()
})

test('copy writes the command to the clipboard when the API exists', async () => {
  const writeText = vi.fn(async () => {})
  vi.stubGlobal('navigator', { ...navigator, clipboard: { writeText } })
  renderCommands(seed())

  const command = `git log --oneline cloudfield/${active.branch}`
  fireEvent.click(screen.getByRole('button', { name: `Copy ${command}` }))

  await waitFor(() => expect(writeText).toHaveBeenCalledWith(command))
  expect(await screen.findByRole('button', { name: 'Copied' })).toBeDefined()
  expect(toast.success).not.toHaveBeenCalled()
  vi.unstubAllGlobals()
})

test('copy falls back to selecting the text where the clipboard is missing', async () => {
  // jsdom ships no navigator.clipboard - exactly the environment (plain-http
  // origins, older engines) the fallback exists for. The click must not
  // throw; it selects the command text instead.
  renderCommands(seed())

  const command = `git log --oneline cloudfield/${active.branch}`
  fireEvent.click(screen.getByRole('button', { name: `Copy ${command}` }))

  await waitFor(() => {
    const selection = window.getSelection()
    expect(selection?.rangeCount).toBe(1)
    expect(selection?.getRangeAt(0).toString()).toBe(command)
  })
})

test('a gateway that cannot pull shows no local review block', () => {
  const record = seed()
  useStore.setState({
    capabilities: { gateway: 'remote', methods: ['*'], ws: [] },
  })
  const { container } = renderCommands(record)
  expect(container.firstChild).toBeNull()
})
