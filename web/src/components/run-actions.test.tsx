import { act, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { toast, type Action } from 'sonner'
import type { Mock } from 'vitest'
import { RunActions } from '@/components/run-actions'
import { api, codeInvalidState, codeNotFound } from '@/lib/api'
import type * as apiModule from '@/lib/api'
import { runLabel } from '@/lib/status'
import type { GatewayCapabilities, Member, PublishRefusal, PullResult, Run } from '@/lib/types'
import { useStore } from '@/store'
import { optimisticDeadlineMs } from '@/store/optimistic'
import { toRecord } from '@/store/runs'
import type { RunRecord } from '@/store/runs'
import { alice, bob, run, serverInfo, vera, workspace } from '@/test/fixtures'
import { atViewport } from '@/test/viewport'

vi.mock('@/lib/api', async (importOriginal) => {
  const actual = await importOriginal<typeof apiModule>()
  // Vitest hoists this factory before static fixture imports initialize.
  const { fakeApi } = await import('@/test/fixtures')
  return { ...actual, api: fakeApi(), API_BASE: '/api/v1', ApiError: Error }
})

vi.mock('sonner', () => ({
  toast: { success: vi.fn(), error: vi.fn(), dismiss: vi.fn(), loading: vi.fn(() => 'busy') },
}))

/** A JSON-RPC refusal; an error with no code reads as a request the server never answered. */
const refusal = (text: string) => Object.assign(new Error(text), { code: -32001 })

const every: GatewayCapabilities = { gateway: 'remote', methods: ['*'], ws: [] }

function seed(
  over: {
    run?: Partial<Run>
    paused?: boolean
    local?: string[]
    members?: Member[]
    self?: Member
    steerOthers?: string
    features?: string[]
  } = {},
): RunRecord {
  const record = toRecord(run({ id: 'run_1', ...over.run }))
  const members = over.members ?? [alice]
  const self = over.self ?? alice
  useStore.setState({
    workspaces: {
      [workspace.id]: { ...workspace, steer_others: over.steerOthers },
    },
    activeWorkspace: workspace.id,
    members: Object.fromEntries(members.map((m) => [m.id, m])),
    runs: { [record.id]: record },
    pausedRuns: over.paused === undefined ? {} : { [record.id]: over.paused },
    capabilities: over.local ? { ...every, local: over.local } : every,
    info: { ...serverInfo, member: self, ...(over.features && { features: over.features }) },
    hydrated: true,
    paletteDialog: null,
    paletteRunID: null,
    predicting: {},
    deletingRuns: {},
  })
  return record
}

async function openMore() {
  const trigger = screen.getByRole('button', { name: 'More' })
  trigger.focus()
  await userEvent.keyboard('{Enter}')
  return within(await screen.findByRole('menu'))
}

async function selectMore(name: string) {
  const menu = await openMore()
  fireEvent.click(menu.getByRole('menuitem', { name }))
}

beforeEach(() => {
  // A press an earlier test left unanswered reaches its deadline later; a new identity keeps it from acting in this one.
  useStore.setState({ identityKey: crypto.randomUUID() })
  vi.clearAllMocks()
})

const names = (menu: ReturnType<typeof within>) => menu.getAllByRole('menuitem').map((item: HTMLElement) => item.textContent)

test.each([false, true, undefined])('pause state %s offers only the eligible pause verb', async (paused) => {
  render(<RunActions run={seed({ paused })} />)
  expect(screen.getAllByRole('button')).toEqual([screen.getByRole('button', { name: 'More' })])
  const menu = await openMore()
  expect(Boolean(menu.queryByRole('menuitem', { name: 'Pause session' }))).toBe(paused === false)
  expect(Boolean(menu.queryByRole('menuitem', { name: 'Resume session' }))).toBe(paused === true)
  expect(menu.queryByRole('menuitem', { name: 'Send a message to the agent…' })).toBeNull()
})

test.each(['fine', 'coarse'] as const)('every verb is labeled and keyboard reachable for a %s pointer', async (pointer) => {
  atViewport(390, { pointer })
  const record = seed({ paused: false, local: ['pull', 'forward.start'], members: [alice, bob] })
  render(<RunActions run={record} extra={[{ id: 'captures', label: 'Captures…', Icon: () => null, onSelect: vi.fn() }]} />)
  const more = screen.getByRole('button', { name: 'More' })
  await userEvent.tab()
  expect(document.activeElement).toBe(more)
  await userEvent.keyboard('{Enter}')
  const menu = within(await screen.findByRole('menu'))
  expect(names(menu)).toEqual([
    'Pause session', 'Forward a port…', 'Watch…', 'Protect session', 'Pull branch', 'Export session', 'Hand off…', 'Captures…', 'Close session…', 'Kill session', 'Delete session',
  ])
  fireEvent.click(menu.getByRole('menuitem', { name: 'Pause session' }))
  await waitFor(() => expect(api.runPause).toHaveBeenCalledWith(record.id))
})

test('the kill confirmation says the work is committed before the sandbox goes, and that Resume starts a new one', async () => {
  render(<RunActions run={seed({ paused: false, features: ['sandbox'] })} />)
  await selectMore('Kill session')
  const dialog = await screen.findByRole('alertdialog')
  for (const said of [
    'The agent stops now and the session ends as Closed without merging. Unlike Close, it does not ask for an outcome or show what closing affects.',
    'Its work is committed to cloudfield/run-1-checkout, then its sandbox is removed with the files git ignores',
    'Resume starts a new sandbox on that branch.',
  ]) {
    expect(dialog.textContent).toContain(said)
  }
  expect(dialog.textContent).not.toContain('keep the sandbox')
  expect(api.runKill).not.toHaveBeenCalled()
})

test('Free sandbox sits with the closing verbs, drawn plain as Close is, and frees the sandbox only once the person confirms its loss', async () => {
  const record = seed({ paused: false, features: ['sandbox', 'release'], run: { sandbox: { state: 'awake' } } })
  render(<RunActions run={record} />)
  const menu = await openMore()
  expect(names(menu).slice(-4)).toEqual(['Free sandbox…', 'Close session…', 'Kill session', 'Delete session'])
  expect(menu.getByRole('menuitem', { name: 'Free sandbox…' }).previousElementSibling?.getAttribute('role')).toBe('separator')
  expect(menu.getByRole('menuitem', { name: 'Free sandbox…' }).className).not.toContain('text-state-failed')
  expect(menu.getByRole('menuitem', { name: 'Kill session' }).className).toContain('text-state-failed')
  fireEvent.click(menu.getByRole('menuitem', { name: 'Free sandbox…' }))
  const dialog = within(await screen.findByRole('alertdialog'))
  expect(dialog.getByText(record.branch, { selector: 'code' })).toBeDefined()
  expect(dialog.getByText(runLabel(record)).className).toContain('font-medium')
  expect(api.runRelease).not.toHaveBeenCalled()
  expect(dialog.getByRole('button', { name: 'Free sandbox' }).className).toContain('bg-state-failed-soft')
  fireEvent.click(dialog.getByRole('button', { name: 'Free sandbox' }))
  await waitFor(() => expect(api.runRelease).toHaveBeenCalledWith(record.id))
})

test.each([
  { features: ['sandbox'], run: { mode: 'headless', acp: true } },
  { features: [] },
])('the kill confirmation promises no Resume where none follows: %j', async (over) => {
  render(<RunActions run={seed({ paused: false, ...over })} />)
  await selectMore('Kill session')
  const dialog = await screen.findByRole('alertdialog')
  expect(dialog.textContent).toContain('The session cannot be resumed.')
  expect(dialog.textContent).not.toContain('Resume starts')
})

test.each(['Kill session', 'Delete session'])('%s waits for explicit confirmation before its RPC', async (name) => {
  const record = seed({ paused: false })
  render(<RunActions run={record} />)
  await selectMore(name)
  const dialog = within(await screen.findByRole('alertdialog'))
  expect(api.runKill).not.toHaveBeenCalled()
  expect(api.runDelete).not.toHaveBeenCalled()
  await waitFor(() => expect(document.activeElement).toBe(dialog.getByRole('button', { name: 'Cancel' })))
  expect(dialog.getByRole('button', { name: 'Cancel' }).className).toContain('focus:outline-accent')
  fireEvent.click(dialog.getByRole('button', { name }))
  if (name === 'Kill session') {
    await waitFor(() => expect(api.runKill).toHaveBeenCalledWith(record.id))
    await waitFor(() => expect(toast.success).toHaveBeenCalledWith('Killed', undefined))
    // The server saves the work before it writes the status, so no final status shows until it does.
    expect(useStore.getState().runs[record.id]?.status).toBe('running')
  } else {
    await waitFor(() => expect(api.runDelete).toHaveBeenCalledWith(record.id))
    await waitFor(() => expect(useStore.getState().runs[record.id]).toBeUndefined())
  }
})

test('Mark complete shows no final status before the server sends one', async () => {
  const answer = Promise.withResolvers<Run>()
  vi.mocked(api.runReview).mockReturnValueOnce(answer.promise)
  const record = seed({ paused: false, run: { status: 'needs-attention', state: 'finished', reason: 'agent reported success' } })
  render(<RunActions run={record} />)
  await selectMore('Mark complete')
  await waitFor(() => expect(api.runReview).toHaveBeenCalledWith(record.id, 'complete'))
  expect(runOne(useStore.getState()).status).toBe('needs-attention')
  expect(runOne(useStore.getState()).review).toBeUndefined()
  await act(async () => answer.resolve(run({ id: 'run_1', status: 'needs-attention' })))
  expect(toast.success).toHaveBeenCalledWith('Marked complete', undefined)
  expect(runOne(useStore.getState()).status).toBe('needs-attention')
})

test.each(['{Enter}', '{Escape}'])('safe confirmation cancellation with %s restores More without mutation', async (key) => {
  render(<RunActions run={seed({ paused: false })} />)
  const more = screen.getByRole('button', { name: 'More' })
  const menu = await openMore()
  await userEvent.keyboard('{End}')
  expect(document.activeElement).toBe(menu.getByRole('menuitem', { name: 'Delete session' }))
  await userEvent.keyboard('{Enter}')
  const dialog = within(await screen.findByRole('alertdialog'))
  await waitFor(() => expect(document.activeElement).toBe(dialog.getByRole('button', { name: 'Cancel' })))
  await userEvent.keyboard(key)
  await waitFor(() => expect(screen.queryByRole('alertdialog')).toBeNull())
  await waitFor(() => expect(document.activeElement).toBe(more))
  expect(api.runDelete).not.toHaveBeenCalled()
})

test('a queued run remains deletable without offering Close', async () => {
  const record = seed({ run: { status: 'queued' } })
  render(<RunActions run={record} />)
  const menu = await openMore()
  expect(menu.queryByRole('menuitem', { name: 'Close session…' })).toBeNull()
  fireEvent.click(menu.getByRole('menuitem', { name: 'Delete session' }))
  fireEvent.click(within(await screen.findByRole('alertdialog')).getByRole('button', { name: 'Delete session' }))
  await waitFor(() => expect(api.runDelete).toHaveBeenCalledWith(record.id))
})

test.each(['merged', 'abandoned', 'failed', 'interrupted'] as const)('Archive for final status %s needs no confirmation and stays reversible', async (status) => {
  const record = seed({ run: { status } })
  render(<RunActions run={record} />)
  await selectMore('Archive session')
  expect(screen.queryByRole('alertdialog')).toBeNull()
  await waitFor(() => expect(api.runArchive).toHaveBeenCalledWith(record.id, true))
  expect(api.runDelete).not.toHaveBeenCalled()
  expect(useStore.getState().runs[record.id]).toBeDefined()
})

test('an archived run offers Restore and Resume, not Archive', async () => {
  const record = seed({
    features: ['sandbox'],
    run: {
      status: 'merged', mode: 'tui', reason: 'closed',
      archived_at: '2020-08-14T10:00:00Z',
    },
  })
  render(<RunActions run={record} />)
  const menu = await openMore()
  expect(menu.getByRole('menuitem', { name: 'Resume session' })).toBeTruthy()
  expect(menu.queryByRole('menuitem', { name: 'Archive session' })).toBeNull()
  fireEvent.click(menu.getByRole('menuitem', { name: 'Restore session' }))
  await waitFor(() => expect(api.runArchive).toHaveBeenCalledWith(record.id, false))
  expect(api.runDelete).not.toHaveBeenCalled()
})

test('a refused resume of an ended session says Resume failed with the refusal', async () => {
  vi.mocked(api.runResume).mockRejectedValueOnce(refusal('run.resume: live session limit reached'))
  render(<RunActions run={seed({ features: ['sandbox'], run: { status: 'abandoned', mode: 'tui' } })} />)
  await selectMore('Resume session')
  await waitFor(() => expect(toast.error).toHaveBeenCalledWith('Resume failed: live session limit reached'))
})

test('an old archived run is deleted only after explicit confirmation', async () => {
  const record = seed({ run: { status: 'merged', archived_at: '2020-08-14T10:00:00Z' } })
  render(<RunActions run={record} />)
  await selectMore('Delete session')
  const dialog = within(await screen.findByRole('alertdialog'))
  expect(api.runDelete).not.toHaveBeenCalled()
  expect(useStore.getState().runs[record.id]).toBeDefined()
  fireEvent.click(dialog.getByRole('button', { name: 'Delete session' }))
  await waitFor(() => expect(api.runDelete).toHaveBeenCalledWith(record.id))
  await waitFor(() => expect(useStore.getState().runs[record.id]).toBeUndefined())
  expect(api.runArchive).not.toHaveBeenCalled()
})

test('archive follows kill permission and the run.archive capability', async () => {
  const view = render(<RunActions run={seed({ run: { status: 'merged', protected: true }, members: [alice, bob], self: bob })} />)
  expect((await openMore()).queryByRole('menuitem', { name: 'Archive session' })).toBeNull()
  view.unmount()
  const record = seed({ run: { status: 'merged' } })
  useStore.setState({ capabilities: { gateway: 'remote', methods: [], ws: [] } })
  render(<RunActions run={record} />)
  expect((await openMore()).queryByRole('menuitem', { name: /^(Archive|Restore) session$/ })).toBeNull()
})

test('handoff includes eligible members only and returns focus to More', async () => {
  const record = seed({ paused: false, members: [alice, bob, vera, { ...bob, id: 'pending', pending: true }] })
  render(<RunActions run={record} />)
  const more = screen.getByRole('button', { name: 'More' })
  await selectMore('Hand off…')
  const dialog = within(await screen.findByRole('dialog'))
  expect(dialog.getAllByRole('button', { name: /^Hand off to / })).toHaveLength(1)
  expect(dialog.getByText('Hand off to Bob').className).toMatch(/\bbreak-words\b/)
  fireEvent.click(dialog.getByRole('button', { name: 'Hand off to Bob' }))
  await waitFor(() => expect(api.runHandoff).toHaveBeenCalledWith(record.id, bob.id))
  await waitFor(() => expect(document.activeElement).toBe(more))
})

test('Pull requires local capability and a published commit', async () => {
  const remote = render(<RunActions run={seed({ paused: false })} />)
  expect((await openMore()).queryByRole('menuitem', { name: 'Pull branch' })).toBeNull()
  remote.unmount()
  const local = render(<RunActions run={seed({ paused: false, local: ['pull'] })} />)
  const pull = (await openMore()).getByRole('menuitem', { name: 'Pull branch' })
  expect(pull.getAttribute('aria-disabled')).toBe('true')
  local.unmount()
  const record = seed({ paused: false, local: ['pull'], run: { last_commit: 'a'.repeat(40) } })
  render(<RunActions run={record} />)
  await selectMore('Pull branch')
  await waitFor(() => expect(api.localPull).toHaveBeenCalledWith(record.id))
})

test.each([
  { status: 'running' },
  { status: 'merged', mode: 'headless', reason: 'closed' },
] satisfies Partial<Run>[])('Resume is absent from a live session that is not paused and from a Background one: %j', async (over) => {
  render(<RunActions run={seed({ paused: false, features: ['sandbox'], run: over })} />)
  expect((await openMore()).queryByRole('menuitem', { name: 'Resume session' })).toBeNull()
})

const keptRefusal: PublishRefusal = {
  branch: 'cloudfield/run-1-checkout', outcome: 'checkout-kept', head: 'a'.repeat(40), size: 0, whole: true, bound: 0, error: 'a stash holds work', note: '', kept: true,
}

test.each([
  { status: 'merged' as const, sandbox: { state: 'none' as const } },
  { status: 'needs-attention' as const, sandbox: { state: 'none' as const, error: 'setup script exited 1' } },
])('Discard opens its dialog for a checkout the server keeps, open or ended: %j', async (over) => {
  const record = seed({ features: ['discard'], run: { ...over, publish_refusals: [keptRefusal] } })
  render(<RunActions run={record} />)
  await selectMore('Discard kept checkout…')
  expect(useStore.getState()).toMatchObject({ paletteDialog: 'discard', paletteRunID: record.id })
  expect(api.runDiscard).not.toHaveBeenCalled()
})

test.each([
  { says: 'a server without Discard', over: { run: { status: 'merged', publish_refusals: [keptRefusal] } } },
  { says: 'a checkout the server does not keep', over: { features: ['discard'], run: { status: 'merged', publish_refusals: [{ ...keptRefusal, kept: false }] } } },
  { says: 'a viewer', over: { features: ['discard'], members: [alice, vera], self: vera, run: { status: 'merged', publish_refusals: [keptRefusal] } } },
] satisfies { says: string; over: Parameters<typeof seed>[0] }[])('Discard is not offered to $says', async ({ over }) => {
  render(<RunActions run={seed(over)} />)
  expect((await openMore()).queryByRole('menuitem', { name: 'Discard kept checkout…' })).toBeNull()
})

test('an in-flight command locks the menu, prevents duplicate RPCs, and retains pull output', async () => {
  const { promise, resolve: finish } = Promise.withResolvers<PullResult>()
  vi.mocked(api.localPull).mockReturnValueOnce(promise)
  const record = seed({ paused: false, local: ['pull'], members: [alice, bob], run: { last_commit: 'a'.repeat(40) } })
  render(<RunActions run={record} />)
  const pull = (await openMore()).getByRole('menuitem', { name: 'Pull branch' })
  act(() => {
    fireEvent.click(pull)
    fireEvent.click(pull)
  })
  await waitFor(() => expect(screen.queryByRole('menu')).toBeNull())
  const more = screen.getByRole('button', { name: 'More' })
  expect(more.getAttribute('aria-disabled')).toBe('true')
  fireEvent.keyDown(more, { key: 'Enter' })
  expect(screen.queryByRole('menu')).toBeNull()
  expect(api.localPull).toHaveBeenCalledTimes(1)
  await act(async () => finish({ branch: record.branch, ref: `refs/heads/${record.branch}`, output: 'From ssh://host\n * [new branch] run-1-checkout', current: false, dirty: false }))
  await waitFor(() => expect(toast.success).toHaveBeenCalledWith(`Pulled ${record.branch}`, expect.objectContaining({ cancel: expect.objectContaining({ label: 'Copy command' }) })))
  expect(useStore.getState().pulls[record.id]?.output).toContain('new branch')
  await waitFor(() => expect(more.getAttribute('aria-disabled')).toBeNull())
})

test('the pull toast copies the switch command and switches to the pulled branch', async () => {
  const record = seed({ paused: false, local: ['pull', 'pull.switch'], run: { last_commit: 'a'.repeat(40) } })
  vi.mocked(api.localPull).mockResolvedValueOnce({ branch: record.branch, ref: `refs/remotes/cloudfield/${record.branch}`, output: '', current: false, dirty: false })
  render(<RunActions run={record} />)
  await selectMore('Pull branch')
  await waitFor(() => expect(toast.success).toHaveBeenCalledWith(`Pulled ${record.branch}`, expect.anything()))
  const options = vi.mocked(toast.success).mock.calls.at(-1)![1]!
  const copy = options.cancel as { label: string; onClick: () => void }
  act(() => copy.onClick())
  // jsdom has no navigator.clipboard, so the copy fails and the toast carries the command instead.
  await waitFor(() => expect(toast.error).toHaveBeenCalledWith(expect.stringMatching(/^Could not copy: /), { description: `git switch ${record.branch}` }))
  const action = options.action as { label: string; onClick: () => void }
  expect(action.label).toBe('Switch to it')
  act(() => action.onClick())
  await waitFor(() => expect(api.localPullSwitch).toHaveBeenCalledWith(record.id))
  await waitFor(() => expect(useStore.getState().pulls[record.id]?.current).toBe(true))
})

test('a viewer gets no mutating actions, but can watch and use eligible local Pull', async () => {
  render(<RunActions run={seed({ paused: false, members: [alice, vera], self: vera, local: ['pull'] })} />)
  const menu = await openMore()
  expect(names(menu)).toEqual(['Watch…', 'Pull branch', 'Export session'])
})

test('a collaborator can steer and kill another member run, but cannot protect or hand it off', async () => {
  render(<RunActions run={seed({ paused: false, members: [alice, bob], self: bob })} />)
  const menu = await openMore()
  for (const name of ['Pause session', 'Kill session', 'Delete session', 'Close session…']) expect(menu.getByRole('menuitem', { name })).toBeTruthy()
  expect(menu.queryByRole('menuitem', { name: 'Protect session' })).toBeNull()
  expect(menu.queryByRole('menuitem', { name: 'Hand off…' })).toBeNull()
})

test.each([{ run: { protected: true } }, { steerOthers: 'admins_only' }])('protected ownership and workspace policies still gate all actions: %j', async (policy) => {
  render(<RunActions run={seed({ paused: false, members: [alice, bob], self: bob, ...policy })} />)
  const menu = await openMore()
  for (const name of ['Pause session', 'Kill session', 'Delete session', 'Close session…', 'Hand off…', 'Protect session']) expect(menu.queryByRole('menuitem', { name })).toBeNull()
})

type State = ReturnType<typeof useStore.getState>
const runOne = (s: State) => s.runs.run_1

const verbs: {
  name: string
  method: 'runPause' | 'runResume' | 'runArchive' | 'runProtect'
  done: string
  failed?: string
  over: Parameters<typeof seed>[0]
  read: (s: State) => unknown
  from: unknown
  to: unknown
}[] = [
  { name: 'Pause session', method: 'runPause', done: 'Paused', over: { paused: false }, read: (s) => s.pausedRuns.run_1, from: false, to: true },
  { name: 'Resume session', method: 'runResume', done: 'Resumed', failed: 'Resume', over: { paused: true }, read: (s) => s.pausedRuns.run_1, from: true, to: false },
  { name: 'Archive session', method: 'runArchive', done: 'Archived', over: { run: { status: 'merged' } }, read: (s) => Boolean(runOne(s).archived_at), from: false, to: true },
  {
    name: 'Restore session', method: 'runArchive', done: 'Restored', over: { run: { status: 'merged', archived_at: '2020-08-14T10:00:00Z' } },
    read: (s) => Boolean(runOne(s).archived_at), from: true, to: false,
  },
  { name: 'Protect session', method: 'runProtect', done: 'Protected', over: {}, read: (s) => Boolean(runOne(s).protected), from: false, to: true },
  { name: 'Unprotect session', method: 'runProtect', done: 'Unprotected', over: { run: { protected: true } }, read: (s) => Boolean(runOne(s).protected), from: true, to: false },
]

test.each(verbs)('$name shows its result before the server answers and toasts on confirm', async (verb) => {
  const { promise, resolve } = Promise.withResolvers<unknown>()
  ;(api[verb.method] as Mock).mockReturnValueOnce(promise)
  render(<RunActions run={seed(verb.over)} />)
  await selectMore(verb.name)
  await waitFor(() => expect(verb.read(useStore.getState())).toBe(verb.to))
  expect(toast.success).not.toHaveBeenCalled()
  expect(screen.getByRole('button', { name: 'More' }).getAttribute('aria-disabled')).toBeNull()
  await act(async () => resolve({}))
  expect(toast.success).toHaveBeenCalledWith(verb.done)
  expect(verb.read(useStore.getState())).toBe(verb.to)
})

test.each(verbs)('$name reverts on refusal and shows the server error', async (verb) => {
  ;(api[verb.method] as Mock).mockRejectedValueOnce(refusal('run.verb: refused by policy'))
  render(<RunActions run={seed(verb.over)} />)
  await selectMore(verb.name)
  await waitFor(() => expect(toast.error).toHaveBeenCalledWith(`${verb.failed ?? verb.done} failed: refused by policy`))
  expect(verb.read(useStore.getState())).toBe(verb.from)
  expect(toast.success).not.toHaveBeenCalled()
})

test('a refusal leaves a state the server sent while the verb was pending', async () => {
  const { promise, reject } = Promise.withResolvers<Run>()
  vi.mocked(api.runArchive).mockReturnValueOnce(promise)
  render(<RunActions run={seed({ run: { status: 'merged' } })} />)
  await selectMore('Archive session')
  await waitFor(() => expect(runOne(useStore.getState()).archived_at).toBeDefined())
  act(() => useStore.getState().applyRunArchived('run_1', '2030-01-01T00:00:00Z'))
  await act(async () => reject(refusal('session is protected')))
  expect(toast.error).toHaveBeenCalledWith('Archived failed: session is protected')
  expect(runOne(useStore.getState()).archived_at).toBe('2030-01-01T00:00:00Z')
})

test('an unanswered verb reverts with a lasting Retry, and a late answer dismisses it without a second toast', async () => {
  const { promise, resolve } = Promise.withResolvers<unknown>()
  vi.mocked(api.runProtect).mockReturnValueOnce(promise)
  vi.mocked(api.runGet).mockResolvedValueOnce(run({ id: 'run_1' }))
  vi.mocked(toast.error).mockReturnValueOnce('timeout')
  render(<RunActions run={seed()} />)
  const menu = await openMore()
  vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout'] })
  try {
    fireEvent.click(menu.getByRole('menuitem', { name: 'Protect session' }))
    expect(runOne(useStore.getState()).protected).toBe(true)
    act(() => vi.advanceTimersByTime(optimisticDeadlineMs))
    await act(async () => {})
  } finally {
    vi.useRealTimers()
  }
  expect(runOne(useStore.getState()).protected).toBeFalsy()
  expect(toast.error).toHaveBeenCalledWith('Protected failed: The server did not answer in 5 seconds.', {
    duration: Infinity,
    action: { label: 'Retry', onClick: expect.any(Function) },
  })
  await act(async () => resolve({}))
  expect(runOne(useStore.getState()).protected).toBe(true)
  expect(toast.dismiss).toHaveBeenCalledWith('timeout')
  expect(toast.success).not.toHaveBeenCalled()

  const retry = vi.mocked(toast.error).mock.calls[0][1]?.action as Action
  await act(async () => retry.onClick(new MouseEvent('click') as never))
  expect(api.runProtect).toHaveBeenNthCalledWith(2, 'run_1', true)
  expect(runOne(useStore.getState()).protected).toBe(true)
  expect(toast.success).toHaveBeenCalledTimes(1)
})

async function confirmDelete() {
  await selectMore('Delete session')
  fireEvent.click(within(await screen.findByRole('alertdialog')).getByRole('button', { name: 'Delete session' }))
}

test('Delete takes the run off at once, and no re-read brings it back before the answer', async () => {
  const answer = Promise.withResolvers<unknown>()
  vi.mocked(api.runDelete).mockReturnValueOnce(answer.promise)
  render(<RunActions run={seed({ paused: false })} />)
  await confirmDelete()
  expect(runOne(useStore.getState())).toBeUndefined()
  act(() => useStore.getState().upsertRun(run({ id: 'run_1', status: 'abandoned' })))
  act(() => useStore.getState().setRuns([run({ id: 'run_1' })]))
  expect(runOne(useStore.getState())).toBeUndefined()
  expect(toast.success).not.toHaveBeenCalled()
  await act(async () => answer.resolve({}))
  expect(toast.success).toHaveBeenCalledWith('Deleted')
  expect(runOne(useStore.getState())).toBeUndefined()
  expect(useStore.getState().deletingRuns).toEqual({})
})

test('a refused delete puts the run back and shows the refusal', async () => {
  vi.mocked(api.runDelete).mockRejectedValueOnce(refusal('run.delete: session is protected'))
  render(<RunActions run={seed({ paused: false })} />)
  await confirmDelete()
  await waitFor(() => expect(toast.error).toHaveBeenCalledWith('Deleted failed: session is protected'))
  expect(runOne(useStore.getState()).status).toBe('running')
  expect(useStore.getState().deletingRuns).toEqual({})
})

test('a delete refused after the server stopped the run puts the run back stopped', async () => {
  const { promise, reject } = Promise.withResolvers<unknown>()
  vi.mocked(api.runDelete).mockReturnValueOnce(promise)
  vi.mocked(api.runGet).mockResolvedValueOnce(run({ id: 'run_1', status: 'abandoned', reason: 'killed', state: undefined, status_seq: 1 }))
  render(<RunActions run={seed({ paused: false })} />)
  await confirmDelete()
  act(() => useStore.getState().applyRunStatus('run_1', { to: 'abandoned', reason: 'killed', status_seq: 1 }, new Date().toISOString()))
  await act(async () => reject(refusal('run.delete: scheduler: delete session checkout: device or resource busy')))
  await waitFor(() => expect(toast.error).toHaveBeenCalledWith('Deleted failed: delete session checkout: device or resource busy'))
  expect(runOne(useStore.getState())).toMatchObject({ status: 'abandoned', reason: 'killed', status_seq: 1 })
  expect(useStore.getState().deletingRuns).toEqual({})
})

test('a delete with no answer puts the run back as the server still holds it', async () => {
  vi.mocked(api.runDelete).mockRejectedValueOnce(new Error('Failed to fetch'))
  vi.mocked(api.runGet).mockResolvedValueOnce(run({ id: 'run_1', title: 'renamed' }))
  render(<RunActions run={seed({ paused: false })} />)
  await confirmDelete()
  await waitFor(() => expect(toast.error).toHaveBeenCalledWith('Deleted failed: Failed to fetch', expect.objectContaining({ duration: Infinity })))
  expect(runOne(useStore.getState()).title).toBe('renamed')
  expect(useStore.getState().deletingRuns).toEqual({})
})

const notFound = () => Object.assign(new Error('run.delete: session not found'), { code: codeNotFound })

test.each([
  { says: 'the delete', arrange: () => vi.mocked(api.runDelete).mockRejectedValueOnce(notFound()) },
  {
    says: 'the re-read after a lost answer',
    arrange: () => {
      vi.mocked(api.runDelete).mockRejectedValueOnce(new Error('Failed to fetch'))
      vi.mocked(api.runGet).mockRejectedValueOnce(notFound())
    },
  },
  {
    says: 'the re-read after a refusal',
    arrange: () => {
      vi.mocked(api.runDelete).mockRejectedValueOnce(refusal('run.delete: scheduler: delete session checkout: device or resource busy'))
      vi.mocked(api.runGet).mockRejectedValueOnce(notFound())
    },
  },
])('a not-found answer from $says counts as deleted', async ({ arrange }) => {
  arrange()
  render(<RunActions run={seed({ paused: false })} />)
  await confirmDelete()
  await waitFor(() => expect(toast.success).toHaveBeenCalledWith('Deleted'))
  expect(toast.error).not.toHaveBeenCalled()
  expect(runOne(useStore.getState())).toBeUndefined()
  expect(useStore.getState().deletingRuns).toEqual({})
  expect(useStore.getState().predicting.run_1).toBeUndefined()
})

async function pastDeadline(press: () => void) {
  vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout'] })
  try {
    press()
    act(() => vi.advanceTimersByTime(optimisticDeadlineMs))
    await act(async () => {})
  } finally {
    vi.useRealTimers()
  }
  await act(async () => {})
}

test.each([
  { reread: 'shows the prediction', read: () => Promise.resolve(run({ id: 'run_1', protected: true })), protect: true },
  { reread: 'fails', read: () => Promise.reject(new Error('Failed to fetch')), protect: false },
])('an unanswered verb whose re-read $reread', async ({ read, protect }) => {
  vi.mocked(api.runProtect).mockReturnValueOnce(new Promise(() => {}))
  vi.mocked(api.runGet).mockImplementationOnce(read)
  render(<RunActions run={seed()} />)
  const menu = await openMore()
  await pastDeadline(() => fireEvent.click(menu.getByRole('menuitem', { name: 'Protect session' })))
  expect(api.runGet).toHaveBeenCalledWith('run_1')
  expect(Boolean(runOne(useStore.getState()).protected)).toBe(protect)
  if (protect) {
    expect(toast.success).toHaveBeenCalledWith('Protected')
    expect(toast.error).not.toHaveBeenCalled()
  } else {
    expect(toast.error).toHaveBeenCalledWith('Protected failed: The server did not answer in 5 seconds.', expect.anything())
  }
})

test('a deadline re-read answered after a newer event keeps the event and still confirms the press', async () => {
  const read = Promise.withResolvers<Run>()
  vi.mocked(api.runProtect).mockReturnValueOnce(new Promise(() => {}))
  vi.mocked(api.runGet).mockReturnValueOnce(read.promise)
  render(<RunActions run={seed()} />)
  const menu = await openMore()
  await pastDeadline(() => fireEvent.click(menu.getByRole('menuitem', { name: 'Protect session' })))
  act(() => useStore.getState().applyRunTitle('run_1', 'renamed'))
  await act(async () => read.resolve(run({ id: 'run_1', protected: true })))
  expect(runOne(useStore.getState())).toMatchObject({ title: 'renamed', protected: true })
  expect(toast.success).toHaveBeenCalledWith('Protected')
})

test('a deadline re-read answered after a newer event keeps the event and reverts a press the server lacks', async () => {
  const read = Promise.withResolvers<Run>()
  vi.mocked(api.runProtect).mockReturnValueOnce(new Promise(() => {}))
  vi.mocked(api.runGet).mockReturnValueOnce(read.promise)
  render(<RunActions run={seed()} />)
  const menu = await openMore()
  await pastDeadline(() => fireEvent.click(menu.getByRole('menuitem', { name: 'Protect session' })))
  act(() => useStore.getState().applyRunTitle('run_1', 'renamed'))
  await act(async () => read.resolve(run({ id: 'run_1', protected: false })))
  expect(runOne(useStore.getState())).toMatchObject({ title: 'renamed' })
  expect(runOne(useStore.getState()).protected).toBeFalsy()
  expect(toast.success).not.toHaveBeenCalled()
  expect(toast.error).toHaveBeenCalledWith('Protected failed: The server did not answer in 5 seconds.', expect.objectContaining({
    action: { label: 'Retry', onClick: expect.any(Function) },
  }))
})

test('an unanswered unprotect counts a re-read that omits protected as applied', async () => {
  vi.mocked(api.runProtect).mockReturnValueOnce(new Promise(() => {}))
  vi.mocked(api.runGet).mockResolvedValueOnce(run({ id: 'run_1' }))
  render(<RunActions run={seed({ run: { protected: true } })} />)
  const menu = await openMore()
  await pastDeadline(() => fireEvent.click(menu.getByRole('menuitem', { name: 'Unprotect session' })))
  expect(runOne(useStore.getState()).protected).toBeFalsy()
  expect(toast.success).toHaveBeenCalledWith('Unprotected')
  expect(toast.error).not.toHaveBeenCalled()
})

test('a retry never reverts what the first attempt\'s late success confirmed', async () => {
  const first = Promise.withResolvers<unknown>()
  vi.mocked(api.runProtect).mockReturnValueOnce(first.promise).mockReturnValueOnce(new Promise(() => {}))
  vi.mocked(api.runGet).mockResolvedValueOnce(run({ id: 'run_1' })).mockRejectedValueOnce(new Error('Failed to fetch'))
  render(<RunActions run={seed()} />)
  const menu = await openMore()
  await pastDeadline(() => fireEvent.click(menu.getByRole('menuitem', { name: 'Protect session' })))
  expect(runOne(useStore.getState()).protected).toBeFalsy()
  const retry = vi.mocked(toast.error).mock.calls[0][1]?.action as Action
  await pastDeadline(() => {
    retry.onClick(new MouseEvent('click') as never)
    expect(runOne(useStore.getState()).protected).toBe(true)
    first.resolve({})
  })
  expect(api.runProtect).toHaveBeenCalledTimes(2)
  expect(runOne(useStore.getState()).protected).toBe(true)
})

test('a verb\'s late answer leaves the lock of the verb pressed after it', async () => {
  const protect = Promise.withResolvers<unknown>()
  vi.mocked(api.runProtect).mockReturnValueOnce(protect.promise)
  vi.mocked(api.runPause).mockReturnValueOnce(new Promise(() => {}))
  vi.mocked(api.runGet).mockResolvedValueOnce(run({ id: 'run_1' }))
  seed({ paused: false })
  render(<RunActions run={runOne(useStore.getState())} />)
  const menu = await openMore()
  await pastDeadline(() => fireEvent.click(menu.getByRole('menuitem', { name: 'Protect session' })))
  expect(useStore.getState().predicting.run_1).toBeUndefined()
  await selectMore('Pause session')
  await waitFor(() => expect(useStore.getState().pausedRuns.run_1).toBe(true))
  await act(async () => protect.resolve({}))
  expect(useStore.getState().predicting.run_1).toBeDefined()
})

test('an open More menu offers predicted verbs again once the pending one is answered', async () => {
  const { promise, resolve } = Promise.withResolvers<unknown>()
  vi.mocked(api.runProtect).mockReturnValueOnce(promise)
  render(<RunActions run={seed({ paused: false })} />)
  await selectMore('Protect session')
  const menu = await openMore()
  expect(menu.queryByRole('menuitem', { name: 'Pause session' })).toBeNull()
  await act(async () => resolve({}))
  expect(menu.getByRole('menuitem', { name: 'Pause session' })).toBeTruthy()
})

test('a status event keeps the estimated change time of a run no verb predicted', () => {
  const record = seed({ run: { status: 'running', status_changed_at: undefined } })
  expect(record.stateChangedAtEstimated).toBe(true)
  act(() => useStore.getState().applyRunStatus('run_1', { to: 'running', state: 'working', status_seq: 1 }, '2030-01-01T00:00:00Z'))
  expect(runOne(useStore.getState()).stateChangedAt).toBe(record.stateChangedAt)
})

test.each([
  { paused: true, toast: 'success' },
  { paused: false, toast: 'error' },
] as const)('an invalid-state refusal applies the re-read session, paused $paused', async ({ paused, toast: kind }) => {
  vi.mocked(api.runPause).mockRejectedValueOnce(Object.assign(new Error('run.pause: session is already paused'), { code: codeInvalidState }))
  vi.mocked(api.runGet).mockResolvedValueOnce(run({ id: 'run_1', paused }))
  render(<RunActions run={seed({ paused: false })} />)
  await selectMore('Pause session')
  await waitFor(() => expect(toast[kind]).toHaveBeenCalled())
  expect(api.runGet).toHaveBeenCalledWith('run_1')
  expect(useStore.getState().pausedRuns.run_1).toBe(paused)
  if (kind === 'success') expect(toast.error).not.toHaveBeenCalled()
  else expect(toast.error).toHaveBeenCalledWith('Paused failed: session is already paused')
})

async function deletePastDeadline() {
  await selectMore('Delete session')
  const button = within(await screen.findByRole('alertdialog')).getByRole('button', { name: 'Delete session' })
  await pastDeadline(() => fireEvent.click(button))
}

test('a delete waits past the deadline and confirms a late success silently', async () => {
  const { promise, resolve } = Promise.withResolvers<unknown>()
  vi.mocked(api.runDelete).mockReturnValueOnce(promise)
  render(<RunActions run={seed({ paused: false })} />)
  await deletePastDeadline()
  expect(runOne(useStore.getState())).toBeUndefined()
  expect(api.runGet).not.toHaveBeenCalled()
  expect(toast.error).not.toHaveBeenCalled()
  expect((await openMore()).getByRole('menuitem', { name: 'Still waiting for the server…' })).toBeTruthy()
  await userEvent.keyboard('{Escape}')
  await act(async () => resolve({}))
  expect(runOne(useStore.getState())).toBeUndefined()
  expect(useStore.getState().predicting.run_1).toBeUndefined()
  expect(toast.success).not.toHaveBeenCalled()
  expect(toast.error).not.toHaveBeenCalled()
})

test('a delete refused past the deadline puts the run back and shows the refusal', async () => {
  const { promise, reject } = Promise.withResolvers<unknown>()
  vi.mocked(api.runDelete).mockReturnValueOnce(promise)
  render(<RunActions run={seed({ paused: false })} />)
  await deletePastDeadline()
  await act(async () => reject(refusal('session is protected')))
  expect(runOne(useStore.getState()).status).toBe('running')
  expect(toast.error).toHaveBeenCalledWith('Deleted failed: session is protected', { id: undefined, action: undefined, duration: undefined })
  expect(useStore.getState().predicting.run_1).toBeUndefined()
})

test('a delete that fails with no answer past the deadline shows the real error', async () => {
  const { promise, reject } = Promise.withResolvers<unknown>()
  vi.mocked(api.runDelete).mockReturnValueOnce(promise)
  vi.mocked(api.runGet).mockResolvedValueOnce(run({ id: 'run_1' }))
  render(<RunActions run={seed({ paused: false })} />)
  await deletePastDeadline()
  await act(async () => reject(new Error('Failed to fetch')))
  expect(runOne(useStore.getState()).status).toBe('running')
  expect(toast.error).toHaveBeenCalledWith('Deleted failed: Failed to fetch', {
    duration: Infinity,
    action: { label: 'Retry', onClick: expect.any(Function) },
  })
})

test('an invalid-state refusal still being checked at the deadline reports once it is checked', async () => {
  const read = Promise.withResolvers<Run>()
  vi.mocked(api.runPause).mockRejectedValueOnce(Object.assign(new Error('run.pause: session is already paused'), { code: codeInvalidState }))
  vi.mocked(api.runGet).mockReturnValueOnce(read.promise)
  render(<RunActions run={seed({ paused: false })} />)
  const menu = await openMore()
  vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout'] })
  try {
    fireEvent.click(menu.getByRole('menuitem', { name: 'Pause session' }))
    await act(async () => {})
    expect(api.runGet).toHaveBeenCalledTimes(1)
    act(() => vi.advanceTimersByTime(optimisticDeadlineMs))
    await act(async () => {})
  } finally {
    vi.useRealTimers()
  }
  expect(api.runGet).toHaveBeenCalledTimes(1)
  await act(async () => read.resolve(run({ id: 'run_1', paused: false })))
  expect(toast.error).toHaveBeenCalledTimes(1)
  expect(toast.error).toHaveBeenCalledWith('Paused failed: session is already paused', expect.objectContaining({ action: undefined }))
  expect(useStore.getState().predicting.run_1).toBeUndefined()
})

test('ignores an invalid-state re-read that answers after the deadline re-read confirmed the press', async () => {
  const pause = Promise.withResolvers<unknown>()
  const deadlineRead = Promise.withResolvers<Run>()
  const refusalRead = Promise.withResolvers<Run>()
  vi.mocked(api.runPause).mockReturnValueOnce(pause.promise)
  vi.mocked(api.runGet).mockReturnValueOnce(deadlineRead.promise).mockReturnValueOnce(refusalRead.promise)
  render(<RunActions run={seed({ paused: false })} />)
  const menu = await openMore()
  vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout'] })
  try {
    fireEvent.click(menu.getByRole('menuitem', { name: 'Pause session' }))
    await act(async () => {})
    act(() => vi.advanceTimersByTime(optimisticDeadlineMs))
    await act(async () => {})
  } finally {
    vi.useRealTimers()
  }
  await act(async () => pause.reject(Object.assign(new Error('run.pause: session is already paused'), { code: codeInvalidState })))
  expect(api.runGet).toHaveBeenCalledTimes(2)
  await act(async () => deadlineRead.resolve(run({ id: 'run_1', paused: true })))
  act(() => useStore.getState().setPaused('run_1', false))
  await act(async () => refusalRead.resolve(run({ id: 'run_1', paused: true })))

  expect(useStore.getState().pausedRuns.run_1).toBe(false)
})

test('an invalid-state refusal whose re-read never answers reports the refusal and frees the run', async () => {
  vi.mocked(api.runPause).mockRejectedValueOnce(Object.assign(new Error('run.pause: session is already paused'), { code: codeInvalidState }))
  vi.mocked(api.runGet).mockReturnValueOnce(new Promise(() => {}))
  render(<RunActions run={seed({ paused: false })} />)
  const menu = await openMore()
  vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout'] })
  try {
    fireEvent.click(menu.getByRole('menuitem', { name: 'Pause session' }))
    await act(async () => {})
    act(() => vi.advanceTimersByTime(optimisticDeadlineMs))
    await act(async () => {})
  } finally {
    vi.useRealTimers()
  }
  expect(toast.error).toHaveBeenCalledWith('Paused failed: session is already paused', expect.objectContaining({ action: undefined }))
  expect(useStore.getState().predicting.run_1).toBeUndefined()
})

test('a re-read served before the commit never overrides the success that answered first', async () => {
  const answer = Promise.withResolvers<unknown>()
  const read = Promise.withResolvers<Run>()
  vi.mocked(api.runProtect).mockReturnValueOnce(answer.promise)
  vi.mocked(api.runGet).mockReturnValueOnce(read.promise)
  render(<RunActions run={seed()} />)
  const menu = await openMore()
  await pastDeadline(() => fireEvent.click(menu.getByRole('menuitem', { name: 'Protect session' })))
  await act(async () => answer.resolve({}))
  await act(async () => read.resolve(run({ id: 'run_1', protected: false })))
  expect(runOne(useStore.getState()).protected).toBe(true)
  expect(toast.success).toHaveBeenCalledWith('Protected')
  expect(toast.error).not.toHaveBeenCalled()
})

test('Retry waits while another verb is pending on the run', async () => {
  vi.mocked(api.runProtect).mockReturnValueOnce(new Promise(() => {}))
  vi.mocked(api.runPause).mockReturnValueOnce(new Promise(() => {}))
  vi.mocked(api.runGet).mockRejectedValueOnce(new Error('Failed to fetch'))
  render(<RunActions run={seed({ paused: false })} />)
  const menu = await openMore()
  await pastDeadline(() => fireEvent.click(menu.getByRole('menuitem', { name: 'Protect session' })))
  const retry = vi.mocked(toast.error).mock.calls[0][1]?.action as Action
  await selectMore('Pause session')
  const marker = useStore.getState().predicting.run_1
  expect(marker).toBeDefined()

  act(() => retry.onClick(new MouseEvent('click') as never))
  expect(api.runProtect).toHaveBeenCalledTimes(1)
  expect(toast.error).toHaveBeenLastCalledWith('Protected not retried: another action on this session is still waiting for the server.')
  expect(useStore.getState().predicting.run_1).toBe(marker)
})

test('a late refusal of an earlier attempt is dropped once a retry succeeded', async () => {
  const first = Promise.withResolvers<unknown>()
  vi.mocked(api.runProtect).mockReturnValueOnce(first.promise).mockResolvedValueOnce({})
  vi.mocked(api.runGet).mockRejectedValueOnce(new Error('Failed to fetch'))
  render(<RunActions run={seed()} />)
  const menu = await openMore()
  await pastDeadline(() => fireEvent.click(menu.getByRole('menuitem', { name: 'Protect session' })))
  const retry = vi.mocked(toast.error).mock.calls[0][1]?.action as Action
  await act(async () => retry.onClick(new MouseEvent('click') as never))
  expect(toast.success).toHaveBeenCalledWith('Protected')
  await act(async () => first.reject(refusal('session is protected by policy')))
  expect(toast.error).toHaveBeenCalledTimes(1)
  expect(runOne(useStore.getState()).protected).toBe(true)
})

test('a sign-in switch dismisses an unanswered verb\'s Retry and drops its late answer', async () => {
  const first = Promise.withResolvers<unknown>()
  vi.mocked(api.runProtect).mockReturnValueOnce(first.promise)
  vi.mocked(api.runGet).mockRejectedValueOnce(new Error('Failed to fetch'))
  vi.mocked(toast.error).mockReturnValueOnce('timeout')
  render(<RunActions run={seed()} />)
  const menu = await openMore()
  await pastDeadline(() => fireEvent.click(menu.getByRole('menuitem', { name: 'Protect session' })))
  const retry = vi.mocked(toast.error).mock.calls[0][1]?.action as Action
  act(() => useStore.setState({ identityKey: crypto.randomUUID() }))
  expect(toast.dismiss).toHaveBeenCalledWith('timeout')
  act(() => retry.onClick(new MouseEvent('click') as never))
  expect(api.runProtect).toHaveBeenCalledTimes(1)
  await act(async () => first.resolve({}))
  expect(runOne(useStore.getState()).protected).toBeFalsy()
  expect(useStore.getState().predicting.run_1).toBeUndefined()
  expect(toast.success).not.toHaveBeenCalled()
})

test.each([
  { status: 'merged', reason: 'closed' },
  { status: 'abandoned', reason: 'killed' },
  { status: 'failed', reason: 'agent exited 1' },
] satisfies Partial<Run>[])('an ended Enhanced session offers Resume whatever its reason: %j', async (over) => {
  const record = seed({ features: ['sandbox'], run: { ...over, mode: 'acp', acp: true } })
  render(<RunActions run={record} />)
  await selectMore('Resume session')
  await waitFor(() => expect(api.runResume).toHaveBeenCalledWith(record.id))
})

test('an admin granted another owner\'s workspace acts there by their role in it', async () => {
  const admin: Member = { ...bob, role: 'admin' }
  const record = seed({ run: { status: 'merged', protected: true }, members: [alice, admin], self: admin })
  const view = render(<RunActions run={record} />)
  expect((await openMore()).queryByRole('menuitem', { name: 'Archive session' })).toBeTruthy()
  view.unmount()
  useStore.setState((s) => ({ workspaces: { [workspace.id]: { ...s.workspaces[workspace.id], role: 'collaborator' } } }))
  render(<RunActions run={record} />)
  expect((await openMore()).queryByRole('menuitem', { name: 'Archive session' })).toBeNull()
})

test('Export session says it is running and reports the real error', async () => {
  const fetched = Promise.withResolvers<{ run: Run }>()
  vi.mocked(api.runWithPullRequests).mockReturnValueOnce(fetched.promise)
  render(<RunActions run={seed({ paused: false })} />)
  await selectMore('Export session')
  expect(toast.loading).toHaveBeenCalledWith('Exporting run_1…')
  await waitFor(() => expect(screen.queryByRole('menu')).toBeNull())
  fetched.reject(new Error('run not found'))
  await waitFor(() => expect(toast.error).toHaveBeenCalledWith('Export failed: run not found'))
  expect(toast.dismiss).toHaveBeenCalledWith('busy')
})
