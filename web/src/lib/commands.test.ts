import { fireEvent, render, screen, waitFor } from '@testing-library/react'
import { createElement, Fragment } from 'react'
import { CommandPalette } from '@/components/palette'
import { ThemeEffect } from '@/components/theme'
import { runCommands, type Command, type CommandDeps, type RunCommandContext } from '@/lib/commands'
import type { Run } from '@/lib/types'
import { createRootStore, useStore } from '@/store'
import { toRecord } from '@/store/runs'
import { alice, bob, fakeApi, run, serverInfo, vera, workspace } from '@/test/fixtures'

vi.mock('@/lib/api', async () => {
  // Vitest hoists this factory before static imports; load its fixture after hoisting.
  const { fakeApi } = await import('@/test/fixtures')
  return { api: fakeApi(), API_BASE: '/api/v1', ApiError: Error }
})

it('changes and persists appearance through explicit palette choices on a server gateway', async () => {
  const previousState = useStore.getState()
  const root = document.documentElement
  const previousClass = root.className
  const previousTheme = root.dataset.theme
  const previousScheme = root.style.colorScheme
  const originalMatchMedia = window.matchMedia
  const matchMedia = vi.spyOn(window, 'matchMedia').mockImplementation((query) =>
    query === '(prefers-color-scheme: dark)'
      ? { ...originalMatchMedia(query), matches: true }
      : originalMatchMedia(query),
  )
  useStore.setState({
    theme: 'light',
    workspaces: { [workspace.id]: workspace },
    activeWorkspace: workspace.id,
    members: { [alice.id]: alice },
    info: serverInfo,
    runs: {},
    pausedRuns: {},
    paletteOpen: false,
    paletteDialog: null,
    paletteRunID: null,
    route: { name: 'board', params: {} },
    hydrated: true,
    capabilities: { gateway: 'remote', methods: ['run.list'], ws: ['events', 'attach'] },
  })
  const view = render(createElement(Fragment, null,
    createElement(ThemeEffect),
    createElement(CommandPalette),
  ))
  onTestFinished(() => {
    view.unmount()
    matchMedia.mockRestore()
    useStore.setState(previousState)
    root.className = previousClass
    if (previousTheme === undefined) delete root.dataset.theme
    else root.dataset.theme = previousTheme
    root.style.colorScheme = previousScheme
  })

  expect(root.classList.contains('dark')).toBe(false)
  fireEvent.keyDown(window, { key: 'k', ctrlKey: true })
  fireEvent.change(await screen.findByRole('combobox'), { target: { value: 'Use dark theme' } })
  fireEvent.click(await screen.findByRole('option', { name: 'Use dark theme' }))
  await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull())
  expect(root.classList.contains('dark')).toBe(true)
  expect(root.style.colorScheme).toBe('dark')
  expect(createRootStore().getState().theme).toBe('dark')

  fireEvent.keyDown(window, { key: 'k', ctrlKey: true })
  fireEvent.change(await screen.findByRole('combobox'), { target: { value: 'Use light theme' } })
  fireEvent.click(await screen.findByRole('option', { name: 'Use light theme' }))
  await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull())
  expect(root.classList.contains('dark')).toBe(false)
  expect(root.dataset.theme).toBe('light')
  expect(createRootStore().getState().theme).toBe('light')

  fireEvent.keyDown(window, { key: 'k', ctrlKey: true })
  fireEvent.change(await screen.findByRole('combobox'), { target: { value: 'Use system theme' } })
  fireEvent.click(await screen.findByRole('option', { name: 'Use system theme' }))
  await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull())
  expect(root.classList.contains('dark')).toBe(true)
  expect(root.dataset.theme).toBe('dark')
  expect(createRootStore().getState().theme).toBe('system')
})

describe('Resume', () => {
  const cap = { hasMethod: () => true, hasLocal: () => false, hasWS: () => true }
  const commands = (over: Partial<Run>, ctx: Partial<RunCommandContext> = {}) =>
    runCommands({ run: toRecord(run(over)), paused: false, cap, members: {}, self: { id: bob.id, role: 'collaborator' }, ...ctx })
  const find = (list: Command[], id: string) => list.find((command) => command.id === id)
  const perform = async (command: Command | undefined) => {
    const deps = { api: fakeApi() } as unknown as CommandDeps
    await command!.perform(deps)
    return deps.api
  }
  const server = (features: string[], runs: Run[] = []) =>
    useStore.setState({ info: { ...serverInfo, features }, runs: Object.fromEntries(runs.map((r) => [r.id, toRecord(r)])) })
  let previous = useStore.getState()
  beforeEach(() => { previous = useStore.getState() })
  afterEach(() => useStore.setState(previous))
  const ended = { member_id: bob.id, mode: 'tui', status: 'abandoned', reason: 'closed' } as const

  it('reopens every ended interactive session the viewer may steer, kept sandbox or not', async () => {
    server(['sandbox'])
    for (const status of ['completed', 'merged', 'abandoned', 'failed', 'interrupted'] as const) {
      for (const mode of ['tui', 'acp'] as const) {
        const api = await perform(find(commands({ ...ended, status, mode }), 'resume'))
        expect(api.runResume).toHaveBeenCalledWith('run_1')
      }
    }
    expect(find(commands({ ...ended, mode: 'headless' }), 'resume')).toBeUndefined()
    expect(find(commands(ended, { self: { id: vera.id, role: 'viewer' } }), 'resume')).toBeUndefined()
    server(['sandbox', 'resume-background'])
    expect((await perform(find(commands({ ...ended, mode: 'headless' }), 'resume'))).runResume).toHaveBeenCalledWith('run_1')
  })

  it('offers no Resume while the session\'s end runs, and one for an end that waits its turn', async () => {
    server(['sandbox'])
    for (const step of ['Saving work', 'Removing the sandbox']) {
      expect(find(commands({ ...ended, sandbox: { state: 'ending', step } }), 'resume')).toBeUndefined()
      expect(find(commands({ ...ended, parent_run_id: 'run_0', sandbox: { state: 'ending', step } }), 'resume-detached')).toBeUndefined()
    }
    const waiting = find(commands({ ...ended, sandbox: { state: 'ending', step: 'Waiting to save earlier work' } }), 'resume')
    expect((await perform(waiting)).runResume).toHaveBeenCalledWith('run_1')
  })

  it('offers Resume for an end that waits for memory or after a failed removal, which the server takes over', () => {
    server(['sandbox'])
    expect(find(commands({ ...ended, sandbox: { state: 'ending', step: 'Waiting for memory to save work', error: 'not enough memory', retry_at: '2026-08-14T10:05:00Z' } }), 'resume')).toBeDefined()
    expect(find(commands({ ...ended, sandbox: { state: 'ending', step: 'Removing the sandbox', error: 'device busy', retry_at: '2026-08-14T10:05:00Z' } }), 'resume')).toBeDefined()
    expect(find(commands({ ...ended, status: 'needs-attention', sandbox: { state: 'ending', step: 'Removing the sandbox', error: 'device busy', retry_at: '2026-08-14T10:05:00Z' } }), 'resume')).toBeUndefined()
  })

  it('reopens only a kept sandbox, through run.relaunch, on a server without the sandbox feature', async () => {
    server([])
    const kept = { ...ended, container_retained_until: '2026-10-18T23:34:23Z' }
    const api = await perform(find(commands(kept), 'resume'))
    expect(api.runRelaunch).toHaveBeenCalledWith('run_1')
    expect(api.runResume).not.toHaveBeenCalled()
    expect(find(commands(ended), 'resume')).toBeUndefined()
    expect(find(commands({ ...kept, cleanup_pending: true }), 'resume')).toBeUndefined()
    expect(find(commands({ ...ended, parent_run_id: 'run_0' }), 'resume-detached')).toBeUndefined()
    server([], [run({ ...ended, id: 'run_0' })])
    expect(find(commands({ ...kept, parent_run_id: 'run_0' }), 'resume')).toBeDefined()
  })

  it('offers Stop waiting, which pauses nothing, in place of Resume while the Resume of a paused or an ended session waits', async () => {
    server(['sandbox'])
    for (const [over, ctx] of [
      [{ ...ended, sandbox: { state: 'none' } }, {}],
      [{ member_id: bob.id, status: 'running', sandbox: { state: 'awake' } }, { paused: true }],
    ] as const) {
      expect(find(commands(over, ctx), 'resume')).toBeDefined()
      expect(find(commands(over, ctx), 'stop-waiting')).toBeUndefined()
      const waiting = commands({ ...over, resume_waiting: true }, ctx)
      expect(find(waiting, 'resume')).toBeUndefined()
      expect(find(waiting, 'stop-waiting')?.label).toBe('Stop waiting')
      const called = await perform(find(waiting, 'stop-waiting'))
      expect(called.runStopWaiting).toHaveBeenCalledWith('run_1')
      expect(called.runPause).not.toHaveBeenCalled()
    }
    // Stopping the wait needs what a pause needs: the right to steer.
    expect(find(commands({ ...ended, member_id: alice.id, protected: true, sandbox: { state: 'none' }, resume_waiting: true }), 'stop-waiting')).toBeUndefined()
  })

  it('offers only Start again for a paused session or one without a sandbox on a removed machine', () => {
    server(['sandbox'])
    const machine = { id: 'host-1', name: 'build-box', state: 'lost' } as const
    for (const paused of [true, false]) {
      const list = commands({ member_id: bob.id, machine, sandbox: { state: paused ? 'awake' : 'none' } }, { paused })
      expect(list.filter((command) => command.id === 'resume').map((command) => command.label)).toEqual(['Start again on the main machine'])
    }
  })

  it('resumes an open session with no sandbox, and none whose sandbox is starting', async () => {
    server(['sandbox'])
    const open = { member_id: bob.id, status: 'needs-attention' } as const
    const resume = find(commands({ ...open, sandbox: { state: 'none', error: 'setup script exited 1' } }), 'resume')
    expect(resume?.predict).toBeUndefined()
    expect((await perform(resume)).runResume).toHaveBeenCalledWith('run_1')
    expect(find(commands({ ...open, sandbox: { state: 'starting', step: 'Running setup' } }), 'resume')).toBeUndefined()
    // During a release the server starts a new sandbox once it is done.
    expect((await perform(find(commands({ ...open, sandbox: { state: 'releasing', step: 'Saving work' } }), 'resume'))).runResume).toHaveBeenCalledWith('run_1')
  })

  it('resumes the agent of a Standard session whose conversation Cloudfield can reopen', async () => {
    server(['sandbox'])
    const stopped = { member_id: bob.id, status: 'needs-attention', conversation_error: 'the agent exited with code 0', sandbox: { state: 'awake' } } as const
    expect((await perform(find(commands({ ...stopped, conversation_resumable: true }), 'resume'))).runResume).toHaveBeenCalledWith('run_1')
    expect(find(commands(stopped), 'resume')).toBeUndefined()
  })

  it('words every way back as Resume, never Relaunch, Reopen or Wake', () => {
    for (const features of [['sandbox'], []]) {
      server(features, [run({ ...ended, id: 'run_0' })])
      for (const over of [ended, { ...ended, container_retained_until: '2026-10-18T23:34:23Z' }, { ...ended, parent_run_id: 'run_0' }]) {
        for (const command of commands(over)) expect(`${command.label} ${command.confirm?.title ?? ''} ${command.confirm?.body ?? ''}`).not.toMatch(/relaunch|reopen|wake/i)
      }
    }
  })

  it('asks how to resume a subsession whose parent ended: on its own, or with its parent', async () => {
    const parent = run({ ...ended, id: 'run_0', title: 'Ship the parser' })
    server(['sandbox'], [parent])
    const child = { ...ended, parent_run_id: 'run_0' }
    const list = commands(child)
    expect(find(list, 'resume')).toBeUndefined()
    const alone = find(list, 'resume-detached')
    expect(alone?.confirm?.body).toContain('Ship the parser')
    expect((await perform(alone)).runResume).toHaveBeenCalledWith('run_1', { detach: true })
    const both = await perform(find(list, 'resume-with-parent'))
    expect(vi.mocked(both.runResume).mock.calls).toEqual([['run_0'], ['run_1']])

    expect(find(commands({ ...child, detached: true }), 'resume')).toBeDefined()
    server(['sandbox'], [{ ...parent, status: 'needs-attention' }])
    expect(find(commands(child), 'resume')).toBeDefined()
  })

  it('offers only Resume on its own for a subsession whose parent the dashboard does not hold, such as a deleted one', async () => {
    server(['sandbox'])
    const list = commands({ ...ended, parent_run_id: 'run_0' })
    expect(find(list, 'resume')).toBeUndefined()
    expect(find(list, 'resume-with-parent')).toBeUndefined()
    const alone = find(list, 'resume-detached')
    expect(alone?.confirm?.body).toContain('run_0')
    expect((await perform(alone)).runResume).toHaveBeenCalledWith('run_1', { detach: true })
  })

  it('promises in Kill a Resume only where one follows the removed sandbox', () => {
    const body = (over: Partial<Run>) => find(commands(over), 'kill')?.confirm?.body
    const live = { member_id: bob.id, mode: 'tui', status: 'running' } as const
    server(['sandbox'])
    expect(body(live)).toContain('Resume starts a new sandbox')
    expect(body({ ...live, mode: 'headless' })).toContain('cannot be resumed')
    server(['sandbox', 'resume-background'])
    expect(body({ ...live, mode: 'headless' })).toContain('Resume starts a new sandbox')
    server([])
    expect(body(live)).toContain('cannot be resumed')
  })
})

describe('Free sandbox', () => {
  const cap = { hasMethod: () => true, hasLocal: () => false, hasWS: () => true }
  const open = { member_id: bob.id, mode: 'tui', status: 'needs-attention', sandbox: { state: 'awake' } } as const
  const free = (over: Partial<Run>, ctx: Partial<RunCommandContext> = {}) =>
    runCommands({ run: toRecord(run({ ...open, ...over })), paused: false, cap, members: {}, self: { id: bob.id, role: 'collaborator' }, ...ctx })
      .find((command) => command.id === 'release')
  let previous = useStore.getState()
  beforeEach(() => {
    previous = useStore.getState()
    useStore.setState({ info: { ...serverInfo, features: ['release'] } })
  })
  afterEach(() => useStore.setState(previous))

  it('frees the sandbox of an open session, awake or asleep, after a confirmation that names what goes and what stays', async () => {
    for (const sandbox of [{ state: 'awake' }, { state: 'asleep' }] as const) expect(free({ sandbox })?.label).toBe('Free sandbox…')
    const command = free({ mode: 'acp' })!
    expect(command.confirm?.title).toBe('Free this session\'s sandbox?')
    expect(command.confirm?.body).toBe('Cloudfield commits this session\'s work to cloudfield/run-1-checkout, then removes its sandbox. ' +
      'Lost: running processes, installed packages and files git ignores. The session stays open; a message or Resume starts a new sandbox on that branch.')
    const deps = { api: fakeApi() } as unknown as CommandDeps
    await command.perform(deps)
    expect(deps.api.runRelease).toHaveBeenCalledWith('run_1')
  })

  it('is not offered with no sandbox to free, for a Background or ended session, nor to a member who may not kill it', () => {
    for (const sandbox of [{ state: 'none' }, { state: 'starting', step: 'Running setup' }, { state: 'releasing', step: 'Saving work' }, { state: 'ending', step: 'Saving work' }] as const) {
      expect(free({ sandbox }), sandbox.state).toBeUndefined()
    }
    expect(free({ mode: 'headless' })).toBeUndefined()
    expect(free({ status: 'merged' })).toBeUndefined()
    expect(free({}, { self: { id: vera.id, role: 'viewer' } })).toBeUndefined()
    expect(free({ member_id: alice.id, protected: true })).toBeUndefined()
  })

  it('is not offered by a server without the release feature, whose run.release refuses an open session', () => {
    useStore.setState({ info: { ...serverInfo, features: ['sandbox', 'discard'] } })
    expect(free({})).toBeUndefined()
  })
})

it('offers no Archive or Mark complete for a completed success that waits for a subsession', () => {
  const cap = { hasMethod: () => true, hasLocal: () => false, hasWS: () => true }
  const ids = (over: Partial<Run>) => runCommands({ run: toRecord(run({ member_id: bob.id, status: 'completed', state: '', ...over })), paused: false, cap,
    members: {}, self: { id: bob.id, role: 'collaborator' } }).map((command) => command.id)
  expect(ids({ review: 'accepted' })).toContain('archive')
  const waiting = ids({ review: 'ready', open_subsessions: 1 })
  expect(waiting).not.toContain('archive')
  expect(waiting).not.toContain('review')
})

describe('Pull branch', () => {
  const cap = { hasMethod: () => true, hasLocal: () => true, hasWS: () => true }
  const copied = async (branch: string) => {
    const writeText = vi.fn(async (_text: string) => {})
    vi.stubGlobal('navigator', { ...navigator, clipboard: { writeText } })
    onTestFinished(() => { vi.unstubAllGlobals() })
    const pull = runCommands({ run: toRecord(run({ last_commit: 'a'.repeat(40) })), paused: false, cap, members: {}, self: { id: alice.id, role: 'admin' } })
      .find((command) => command.id === 'pull')
    const [, options] = pull!.report!({ branch, ref: `refs/remotes/cloudfield/${branch}`, output: '', current: false, dirty: false })
    ;(options?.cancel as unknown as { onClick: () => void }).onClick()
    await waitFor(() => expect(writeText).toHaveBeenCalledTimes(1))
    return writeText.mock.calls[0]![0]
  }

  it('copies a plain branch name as it is', async () => {
    expect(await copied('cloudfield/fix-login')).toBe('git switch cloudfield/fix-login')
  })

  it.each([
    ["Team/O'Brien", `git switch 'Team/O'\\''Brien'`],
    ['a;b$(c)', `git switch 'a;b$(c)'`],
  ])('quotes the branch name %j in the copied command', async (branch, want) => {
    expect(await copied(branch)).toBe(want)
  })
})
