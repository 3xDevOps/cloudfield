import { act, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { useEffect, useRef } from 'react'
import { CommandPalette } from '@/components/palette'
import { PaletteDialogs } from '@/components/palette/dialogs'
import { LaunchHost } from '@/components/launch/launch-page'
import { api } from '@/lib/api'
import { useStore } from '@/store'
import { toRecord } from '@/store/runs'
import { agentInfo, alice, assistantOn, bob, otherWorkspace, run, serverInfo, vera, workspace } from '@/test/fixtures'
import { openSelect, pickOption } from '@/test/select'

vi.mock('@/lib/api', async (importOriginal) => {
  const { fakeApi } = await import('@/test/fixtures')
  const { MAX_TERMINAL_FILE_BYTES, MAX_TERMINAL_IMAGE_BYTES, TERMINAL_IMAGE_TYPES, isTerminalImageType } = await importOriginal<typeof import('@/lib/api')>()
  return { api: fakeApi(), API_BASE: '/api/v1', ApiError: Error, MAX_TERMINAL_FILE_BYTES, MAX_TERMINAL_IMAGE_BYTES, TERMINAL_IMAGE_TYPES, isTerminalImageType }
})

const active = run({ id: 'run_1', task: 'rewrite the checkout flow' })

beforeEach(() => {
  useStore.setState({
    identityKey: 'identity-a',
    workspaces: { [workspace.id]: workspace, [otherWorkspace.id]: otherWorkspace },
    activeWorkspace: workspace.id,
    members: { [alice.id]: alice },
    runs: { [active.id]: toRecord(active) },
    pausedRuns: {},
    paletteOpen: false,
    paletteDialog: null,
    paletteRunID: null,
    route: { name: 'board', params: {} },
    hydrated: true,
    // Null is the legacy remote monitor: the pre-capabilities allowlist only.
    capabilities: null,
  })
  vi.clearAllMocks()
  vi.mocked(api.accountList).mockResolvedValue({ accounts: [alice], shared_with: [] })
  vi.mocked(api.agentList).mockResolvedValue([
    agentInfo(),
    agentInfo({ name: 'myagent', source: 'member', install_script: undefined }),
  ])
})

function open() {
  // The inject form is the shell's and New session the main area's; host them as AppShell does.
  render(
    <>
      <CommandPalette />
      <PaletteDialogs />
      <LaunchHost />
    </>,
  )
  fireEvent.keyDown(window, { key: 'k', ctrlKey: true })
}

/** Until its roster lands nothing is launchable. */
async function launchReady(): Promise<void> {
  await waitFor(() => expect((screen.getByRole('button', { name: 'Launch' }) as HTMLButtonElement).disabled).toBe(false))
}

function overlay(markup: string): void {
  const host = document.createElement('div')
  host.setAttribute('data-probe', '')
  host.innerHTML = markup
  document.body.append(host)
  onTestFinished(() => host.remove())
}

function arrowTo(search: HTMLElement, name: string): void {
  const row = screen.getByRole('option', { name })
  for (const _ of screen.getAllByRole('option')) {
    if (row.getAttribute('aria-selected') === 'true') return
    fireEvent.keyDown(search, { key: 'ArrowDown' })
  }
  expect(row.getAttribute('aria-selected')).toBe('true')
}

function SearchButton() {
  return <button type="button" onClick={() => useStore.getState().togglePalette(true)}>Search</button>
}

describe('command palette', () => {
  // The store holds the newest finished sessions; a server from before pages answers every session to any question.
  it('asks only a server that pages for older sessions matching the words typed', async () => {
    const old = run({ id: 'run_old', task: 'port the ledger export', status: 'merged' })
    vi.mocked(api.runList).mockResolvedValue({ runs: [old] })
    useStore.setState({ runsPaged: false })
    open()
    const search = screen.getByRole('combobox')
    fireEvent.change(search, { target: { value: 'ledger' } })
    await new Promise((resolve) => setTimeout(resolve, 300))
    expect(api.runList).not.toHaveBeenCalled()

    act(() => useStore.setState({ runsPaged: true }))
    expect(await screen.findByRole('option', { name: /port the ledger export/ })).toBeDefined()
    expect(vi.mocked(api.runList).mock.calls).toEqual([
      [{ workspace_id: workspace.id, query: 'ledger' }],
      [{ workspace_id: workspace.id, query: 'ledger', archived: true }],
    ])
    // A hit is a row of the palette alone: typing adds no session to the lists behind it.
    expect(useStore.getState().runs.run_old).toBeUndefined()
  })

  it('finds a session by its working branch or backup and shows the working branch', async () => {
    const record = toRecord(run({ branch: 'cloudfield/backup-81', working_branch: 'feature/billing' }))
    useStore.setState({ runs: { [record.id]: record } })
    open()
    const search = screen.getByRole('combobox')
    for (const value of ['feature/billing', 'backup-81']) {
      fireEvent.change(search, { target: { value } })
      const option = await screen.findByRole('option', { name: /feature\/billing/ })
      expect(option.textContent).not.toContain('backup-81')
    }
  })

  it("finds a person's sessions by their name and shows only theirs on Home", async () => {
    const theirs = run({ id: 'run_bob', task: 'port the billing page', member_id: bob.id })
    useStore.setState({
      info: serverInfo,
      members: { [alice.id]: alice, [bob.id]: bob },
      runs: { [active.id]: toRecord(active), [theirs.id]: toRecord(theirs) },
      ownerFilter: '',
      route: { name: 'overview', params: {} },
    })
    open()
    const search = await screen.findByRole('combobox')
    expect(search.getAttribute('placeholder')).toBe('Search commands, sessions, people, workspaces…')

    fireEvent.change(search, { target: { value: 'billing' } })
    expect(within(await screen.findByRole('group', { name: 'Sessions' })).getByRole('option', { name: /port the billing page/ })).toBeDefined()
    expect(screen.queryByRole('group', { name: 'Bob' })).toBeNull()

    fireEvent.change(search, { target: { value: 'ali' } })
    const yours = await screen.findByRole('group', { name: 'Alice (you)' })
    expect(within(yours).getByRole('option', { name: 'Show only your sessions' })).toBeDefined()
    expect(within(yours).getByRole('option', { name: /rewrite the checkout flow/ })).toBeDefined()

    fireEvent.change(search, { target: { value: 'BO' } })
    const group = await screen.findByRole('group', { name: 'Bob' })
    expect(within(group).getByRole('option', { name: /port the billing page/ })).toBeDefined()
    expect(within(group).queryByRole('option', { name: /rewrite the checkout flow/ })).toBeNull()
    fireEvent.click(within(group).getByRole('option', { name: "Show only Bob's sessions" }))

    expect(useStore.getState().ownerFilter).toBe(bob.id)
    expect(useStore.getState().route).toEqual({ name: 'board', params: {} })
    expect(useStore.getState().paletteOpen).toBe(false)
  })

  // xterm swallows Tab, so this shortcut is the way out of a terminal; a modal
  // still claims it.
  it.each([
    ['a terminal', '<div class="xterm"><span></span></div>', true],
    ['a dialog', '<div role="dialog"><button type="button">ok</button></div>', false],
    ['a menu', '<div role="menu"><div role="menuitem">Kill session</div></div>', false],
    ['a confirm', '<div role="alertdialog"><button type="button">ok</button></div>', false],
    // A select list is portalled out of its dialog; data-state="open" tells it
    // apart from cmdk's own list.
    [
      'an open list',
      '<div role="listbox" data-state="open"><div role="option">claude</div></div>',
      false,
    ],
  ])('opens from inside %s: %s', (_, markup, opens) => {
    render(<CommandPalette />)
    overlay(markup)

    fireEvent.keyDown(document.querySelector('[data-probe] *') as HTMLElement, {
      key: 'k',
      ctrlKey: true,
    })

    expect(useStore.getState().paletteOpen).toBe(opens)
  })

  it.each([
    ['Ctrl+K', { key: 'k', ctrlKey: true }],
    ['Ctrl+Shift+P', { key: 'p', ctrlKey: true, shiftKey: true }],
  ])('opens from a focused terminal descendant before its handler sees %s', async (_, init) => {
    render(<CommandPalette />)
    const host = document.createElement('div')
    host.className = 'xterm'
    const terminalInput = document.createElement('textarea')
    host.append(terminalInput)
    document.body.append(host)

    let descendantHandled = false
    const terminalHandler = (event: KeyboardEvent) => {
      descendantHandled = true
      event.stopPropagation()
    }
    terminalInput.addEventListener('keydown', terminalHandler)
    onTestFinished(() => {
      terminalInput.removeEventListener('keydown', terminalHandler)
      host.remove()
    })

    terminalInput.focus()
    fireEvent.keyDown(terminalInput, init)

    expect(descendantHandled).toBe(false)
    expect(await screen.findByRole('dialog')).toBeTruthy()
  })

  // A control that disables itself mid-flight drops focus on the body without
  // a focusout, and Radix's focus scope does not watch attributes to take it back.
  it.each([
    ['a dialog', '<div role="dialog"><button type="button" disabled>ok</button></div>'],
    ['a menu', '<div role="menu"><div role="menuitem">Kill session</div></div>'],
  ])('stays shut under an open %s when focus has fallen to the body', (_, markup) => {
    render(<CommandPalette />)
    overlay(markup)

    fireEvent.keyDown(document.body, { key: 'k', ctrlKey: true })

    expect(useStore.getState().paletteOpen).toBe(false)
  })

  it('keeps the chord away from the browser whether or not it acts on it', () => {
    render(<CommandPalette />)
    overlay('<div role="dialog"><button type="button">ok</button></div>')

    const standDown = fireEvent.keyDown(document.body, { key: 'k', ctrlKey: true })
    // fireEvent returns false once a listener has called preventDefault.
    expect(standDown).toBe(false)
  })

  // Hosted forms are read from the store: they may be mid-render or have dropped focus.
  it('stays shut while it is hosting a form of its own', () => {
    useStore.setState({ paletteDialog: 'inject' })
    render(<CommandPalette />)

    fireEvent.keyDown(document.body, { key: 'k', ctrlKey: true })

    expect(useStore.getState().paletteOpen).toBe(false)
  })

  it('leaves a dismissed dialog no claim on the chord', () => {
    render(<CommandPalette />)
    overlay('<div role="dialog" data-state="closed"></div>')

    fireEvent.keyDown(document.body, { key: 'k', ctrlKey: true })

    expect(useStore.getState().paletteOpen).toBe(true)
  })

  it('returns focus to the opener when Escape dismisses the palette', async () => {
    render(
      <>
        <SearchButton />
        <CommandPalette />
      </>,
    )
    const trigger = screen.getByRole('button', { name: 'Search' })
    trigger.focus()
    fireEvent.click(trigger)
    await screen.findByRole('dialog')

    const focused = document.activeElement ?? document.body
    fireEvent.keyDown(focused, { key: 'Escape' })

    await waitFor(() => expect(useStore.getState().paletteOpen).toBe(false))
    await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull())
    expect(document.activeElement).toBe(trigger)
  })

  it('restores a terminal invoker on Escape without leaking the shortcut to xterm', async () => {
    render(<CommandPalette />)
    overlay('<div class="xterm"><textarea aria-label="Terminal input"></textarea></div>')
    const terminal = screen.getByRole('textbox', { name: 'Terminal input' })
    terminal.focus()
    fireEvent.keyDown(terminal, { key: 'k', ctrlKey: true })
    const search = await screen.findByRole('combobox')
    expect(document.activeElement).toBe(search)
    fireEvent.keyDown(search, { key: 'Escape' })
    await waitFor(() => expect(document.activeElement).toBe(terminal))
  })

  it('offers commands on the open run by the role in its workspace, not the active one', async () => {
    const theirs = run({ id: 'run_theirs', workspace_id: otherWorkspace.id, member_id: alice.id, protected: true })
    useStore.setState({
      info: { ...serverInfo, member: { ...bob, role: 'admin' } },
      members: { [alice.id]: alice, [bob.id]: bob },
      runs: { [active.id]: toRecord(active), [theirs.id]: toRecord(theirs) },
      workspaces: { [workspace.id]: workspace, [otherWorkspace.id]: { ...otherWorkspace, role: 'collaborator' } },
      route: { name: 'run', params: { runId: theirs.id } },
    })
    open()
    await screen.findByRole('combobox')
    expect(screen.queryByRole('option', { name: 'Kill session' })).toBeNull()
  })

  it('starts with navigation rather than a focused destructive command', async () => {
    useStore.setState({ route: { name: 'run', params: { runId: active.id } } })
    open()
    const search = await screen.findByRole('combobox')
    await waitFor(() => expect(screen.getByRole('option', { name: 'Open Home' }).getAttribute('aria-selected')).toBe('true'))
    fireEvent.keyDown(search, { key: 'Enter' })
    expect(useStore.getState().route).toEqual({ name: 'board', params: {} })
    expect(api.runKill).not.toHaveBeenCalled()
    expect(api.runDelete).not.toHaveBeenCalled()
  })

  it('leaves focus with a navigation destination instead of returning it to the opener', async () => {
    function Destination() {
      const route = useStore((state) => state.route)
      const input = useRef<HTMLInputElement>(null)
      useEffect(() => {
        if (route.name === 'run') input.current?.focus()
      }, [route])
      return route.name === 'run' ? <input ref={input} aria-label="Destination terminal" /> : null
    }
    render(<><SearchButton /><CommandPalette /><Destination /></>)
    const trigger = screen.getByRole('button', { name: 'Search' })
    trigger.focus()
    fireEvent.click(trigger)
    fireEvent.click(await screen.findByText(active.task))
    const destination = await screen.findByRole('textbox', { name: 'Destination terminal' })
    await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull())
    expect(document.activeElement).toBe(destination)
  })

  it.each(['Kill session', 'Delete session'])('requires explicit confirmation before %s calls the gateway', async (label) => {
    useStore.setState({ route: { name: 'run', params: { runId: active.id } } })
    open()
    fireEvent.click(await screen.findByRole('option', { name: label }))
    const confirmation = await screen.findByRole('alertdialog')
    expect(screen.queryByRole('combobox')).toBeNull()
    expect(useStore.getState().paletteOpen).toBe(false)
    expect(api.runKill).not.toHaveBeenCalled()
    expect(api.runDelete).not.toHaveBeenCalled()
    expect(document.activeElement).toBe(within(confirmation).getByRole('button', { name: 'Cancel' }))
    fireEvent.click(within(confirmation).getByRole('button', { name: label }))
    await waitFor(() => expect(label === 'Kill session' ? api.runKill : api.runDelete).toHaveBeenCalledWith(active.id))
    expect(label === 'Kill session' ? api.runDelete : api.runKill).not.toHaveBeenCalled()
  })

  it.each(['Cancel', 'Escape'])('cancels a destructive command with %s and returns to the terminal', async (dismiss) => {
    useStore.setState({ route: { name: 'run', params: { runId: active.id } } })
    render(<CommandPalette />)
    overlay('<div class="xterm"><textarea aria-label="Terminal input"></textarea></div>')
    const terminal = screen.getByRole('textbox', { name: 'Terminal input' })
    terminal.focus()
    fireEvent.keyDown(terminal, { key: 'k', ctrlKey: true })
    fireEvent.click(await screen.findByRole('option', { name: 'Kill session' }))
    const confirmation = await screen.findByRole('alertdialog')
    fireEvent.keyDown(document.body, { key: 'k', ctrlKey: true })
    expect(useStore.getState().paletteOpen).toBe(false)
    const cancel = within(confirmation).getByRole('button', { name: 'Cancel' })
    if (dismiss === 'Cancel') fireEvent.click(cancel)
    else fireEvent.keyDown(cancel, { key: 'Escape' })
    await waitFor(() => expect(screen.queryByRole('alertdialog')).toBeNull())
    await waitFor(() => expect(document.activeElement).toBe(terminal))
    expect(api.runKill).not.toHaveBeenCalled()
    expect(api.runDelete).not.toHaveBeenCalled()
  })

  it.each(['Kill session', 'Delete session'])(
    'discards a pending %s handoff when the identity changes',
    async (label) => {
      useStore.setState({ route: { name: 'run', params: { runId: active.id } } })
      render(<CommandPalette />)
      overlay('<textarea aria-label="Old terminal"></textarea><input aria-label="New terminal" />')
      const oldTerminal = screen.getByRole('textbox', { name: 'Old terminal' })
      const newTerminal = screen.getByRole('textbox', { name: 'New terminal' })
      oldTerminal.focus()
      fireEvent.keyDown(oldTerminal, { key: 'k', ctrlKey: true })
      const option = await screen.findByRole('option', { name: label })

      // Hold the closing focus scope's deferred handoff, not the command itself.
      vi.useFakeTimers()
      onTestFinished(() => { vi.useRealTimers() })
      fireEvent.click(option)
      expect(screen.queryByRole('alertdialog')).toBeNull()
      act(() => useStore.setState({
        identityKey: 'identity-b',
        runs: { [active.id]: toRecord(run({ id: active.id, task: 'Fresh scope task' })) },
      }))
      newTerminal.focus()
      await act(() => vi.runOnlyPendingTimersAsync())
      vi.useRealTimers()

      expect(screen.queryByRole('alertdialog')).toBeNull()
      expect(document.activeElement).toBe(newTerminal)
      expect(api.runKill).not.toHaveBeenCalled()
      expect(api.runDelete).not.toHaveBeenCalled()

      fireEvent.keyDown(newTerminal, { key: 'k', ctrlKey: true })
      fireEvent.click(await screen.findByRole('option', { name: label }))
      const fresh = await screen.findByRole('alertdialog')
      expect(within(fresh).getByText(/Fresh scope task/)).toBeTruthy()
      fireEvent.click(within(fresh).getByRole('button', { name: label }))
      await waitFor(() => expect(label === 'Kill session' ? api.runKill : api.runDelete).toHaveBeenCalledExactlyOnceWith(active.id))
      expect(label === 'Kill session' ? api.runDelete : api.runKill).not.toHaveBeenCalled()
      await waitFor(() => expect(document.activeElement).toBe(newTerminal))
    },
  )

  it.each([
    ['Kill session', false],
    ['Delete session', false],
    ['Kill session', true],
    ['Delete session', true],
  ] as const)(
    'invalidates a visible %s confirmation on identity change (confirm before render: %s)',
    async (label, confirmBeforeRender) => {
      useStore.setState({ route: { name: 'run', params: { runId: active.id } } })
      render(<CommandPalette />)
      overlay('<textarea aria-label="Old terminal"></textarea><input aria-label="New terminal" />')
      const oldTerminal = screen.getByRole('textbox', { name: 'Old terminal' })
      const newTerminal = screen.getByRole('textbox', { name: 'New terminal' })
      oldTerminal.focus()
      fireEvent.keyDown(oldTerminal, { key: 'k', ctrlKey: true })
      fireEvent.click(await screen.findByRole('option', { name: label }))
      const stale = await screen.findByRole('alertdialog')
      const staleAction = within(stale).getByRole('button', { name: label })

      act(() => {
        useStore.setState({
          identityKey: 'identity-b',
          runs: { [active.id]: toRecord(run({ id: active.id, task: 'Fresh scope task' })) },
        })
        // A click can reach the old handler before React commits the new scope.
        if (confirmBeforeRender) fireEvent.click(staleAction)
      })
      newTerminal.focus()
      await waitFor(() => expect(screen.queryByRole('alertdialog')).toBeNull())
      // Let the removed dialog finish its deferred focus restoration.
      await act(() => {
        const { promise, resolve } = Promise.withResolvers<void>()
        setTimeout(resolve, 0)
        return promise
      })
      expect(document.activeElement).toBe(newTerminal)
      expect(api.runKill).not.toHaveBeenCalled()
      expect(api.runDelete).not.toHaveBeenCalled()

      fireEvent.keyDown(newTerminal, { key: 'k', ctrlKey: true })
      fireEvent.click(await screen.findByRole('option', { name: label }))
      const fresh = await screen.findByRole('alertdialog')
      expect(within(fresh).getByText(/Fresh scope task/)).toBeTruthy()
      fireEvent.click(within(fresh).getByRole('button', { name: label }))
      await waitFor(() => expect(label === 'Kill session' ? api.runKill : api.runDelete).toHaveBeenCalledExactlyOnceWith(active.id))
      expect(label === 'Kill session' ? api.runDelete : api.runKill).not.toHaveBeenCalled()
      await waitFor(() => expect(document.activeElement).toBe(newTerminal))
    },
  )

  it('restores navigation order after clearing or backspacing a ranked search', async () => {
    open()
    const search = await screen.findByRole('combobox')
    await userEvent.type(search, 'rewrite')
    await waitFor(() => expect(screen.getByRole('option', { name: /rewrite the checkout flow/ }).getAttribute('aria-selected')).toBe('true'))
    await userEvent.clear(search)
    await waitFor(() => expect(screen.getByRole('option', { name: 'Open Home' }).getAttribute('aria-selected')).toBe('true'))
    await userEvent.type(search, 'rewrite')
    await userEvent.keyboard('{Backspace>7/}')
    await waitFor(() => expect(screen.getByRole('option', { name: 'Open Home' }).getAttribute('aria-selected')).toBe('true'))
    fireEvent.keyDown(search, { key: 'Enter' })
    expect(useStore.getState().route).toEqual({ name: 'board', params: {} })
  })

  it('keeps an updated title searchable and selects the updated run with Enter', async () => {
    open()
    const search = await screen.findByRole('combobox')
    await userEvent.type(search, 'quasar')
    expect(screen.queryAllByRole('option')).toEqual([])
    act(() => useStore.getState().applyRunTitle(active.id, 'quasar migration'))
    await waitFor(() => expect(screen.getByRole('option', { name: /quasar migration/ }).getAttribute('aria-selected')).toBe('true'))
    fireEvent.keyDown(search, { key: 'Enter' })
    expect(useStore.getState().route).toEqual({ name: 'run', params: { runId: active.id } })
  })

  it('moves a result archived meanwhile under Archived and selects the remaining match', async () => {
    const second = run({ id: 'run_2', task: 'rewrite the billing flow' })
    useStore.setState({ runs: { [active.id]: toRecord(active), [second.id]: toRecord(second) } })
    open()
    const search = await screen.findByRole('combobox')
    await userEvent.type(search, 'rewrite')
    const first = screen.getByRole('option', { name: /rewrite the checkout flow/ })
    fireEvent.pointerMove(first)
    act(() => {
      useStore.getState().applyRunStatus(active.id, { to: 'merged', status_seq: 1 }, '2026-10-02T10:00:00Z')
      useStore.getState().applyRunArchived(active.id, '2026-10-02T10:01:00Z')
    })
    await waitFor(() => expect(within(screen.getByRole('group', { name: 'Sessions' })).queryByRole('option', { name: /rewrite the checkout flow/ })).toBeNull())
    expect(within(screen.getByRole('group', { name: 'Archived' })).getByRole('option', { name: /rewrite the checkout flow/ })).toBeDefined()
    await waitFor(() => expect(screen.getByRole('option', { name: /rewrite the billing flow/ }).getAttribute('aria-selected')).toBe('true'))
    fireEvent.keyDown(search, { key: 'Enter' })
    expect(useStore.getState().route.params.runId).toBe(second.id)
  })

  it('does not execute a disabled match, then follows its live enablement', async () => {
    useStore.setState({
      route: { name: 'run', params: { runId: active.id } },
      capabilities: { gateway: 'local', methods: ['*'], ws: [], local: ['pull'] },
    })
    open()
    const search = await screen.findByRole('combobox')
    await userEvent.type(search, 'Pull branch')
    expect(screen.getByRole('option', { name: /Pull branch/ }).getAttribute('aria-disabled')).toBe('true')
    fireEvent.keyDown(search, { key: 'Enter' })
    expect(api.localPull).not.toHaveBeenCalled()
    act(() => useStore.getState().applyLastCommit(active.id, 'abc1234', '2026-10-02T10:00:00Z'))
    await waitFor(() => expect(screen.getByRole('option', { name: 'Pull branch' }).getAttribute('aria-selected')).toBe('true'))
    fireEvent.keyDown(search, { key: 'Enter' })
    await waitFor(() => expect(api.localPull).toHaveBeenCalledWith(active.id))
  })

  it('browses the 50 most urgent runs and searches every run by its label, not its task text', async () => {
    const runs = Array.from({ length: 120 }, (_, index) => run({
      id: `run_${index}`,
      title: `quasar ${String(index).padStart(3, '0')}`,
      task: `${'Preserve the current behavior. '.repeat(40)}nebula`,
    }))
    useStore.setState({ runs: Object.fromEntries(runs.map((value) => [value.id, toRecord(value)])) })
    open()
    const search = await screen.findByRole('combobox')
    expect(screen.getAllByText(/^quasar \d+$/)).toHaveLength(50)
    await userEvent.type(search, 'nebula')
    await waitFor(() => expect(screen.queryAllByText(/^quasar \d+$/)).toHaveLength(0))
    await userEvent.clear(search)
    await userEvent.type(search, 'quasar 119')
    await waitFor(() => expect(screen.getByRole('option', { selected: true }).getAttribute('data-value')).toContain('run_119'))
    fireEvent.keyDown(search, { key: 'Enter' })
    expect(useStore.getState().route.params.runId).toBe('run_119')
    act(() => useStore.setState({ paletteOpen: true }))
    const reopened = await screen.findByRole('combobox')
    await userEvent.type(reopened, 'quasar')
    await waitFor(() => expect(screen.getAllByRole('option')).toHaveLength(120))
    fireEvent.keyDown(reopened, { key: 'End' })
    const last = screen.getAllByRole('option').at(-1)!
    await waitFor(() => expect(last.getAttribute('aria-selected')).toBe('true'))
    const lastID = last.getAttribute('data-value')!.match(/run_\d+/)![0]
    fireEvent.keyDown(reopened, { key: 'Enter' })
    expect(useStore.getState().route.params.runId).toBe(lastID)
  })

  it('opens on the shortcut and jumps to a run', async () => {
    open()

    const item = await screen.findByText('rewrite the checkout flow')
    fireEvent.click(item)

    expect(useStore.getState().route).toEqual({
      name: 'run',
      params: { runId: 'run_1' },
    })
    expect(useStore.getState().paletteOpen).toBe(false)
  })


  it('switches the active workspace and opens it', async () => {
    open()

    fireEvent.click(await screen.findByText(otherWorkspace.name))

    // The rest of the app follows the active id, not the route.
    expect(useStore.getState().activeWorkspace).toBe(otherWorkspace.id)
    expect(useStore.getState().route).toEqual({
      name: 'workspace',
      params: { workspaceId: otherWorkspace.id },
    })
  })

  it('steers the run the centre view is showing, on any of its tabs', async () => {
    useStore.setState({
      route: { name: 'run', params: { runId: 'run_1' } },
      pausedRuns: { run_1: false },
    })
    open()

    fireEvent.click(await screen.findByText('Pause session'))

    await waitFor(() => expect(api.runPause).toHaveBeenCalledWith('run_1'))
  })

  it('offers neither pause nor resume while the paused state is unknown', async () => {
    // A legacy gateway sends no `paused` field, so the client cannot tell which
    // verb the server would accept.
    useStore.setState({ route: { name: 'run', params: { runId: 'run_1' } } })
    open()

    await screen.findByText('Kill session')
    expect(screen.queryByText('Pause session')).toBeNull()
    expect(screen.queryByText('Resume session')).toBeNull()
  })

  it('offers no steering verbs without a run in view', async () => {
    open()
    await screen.findByText('rewrite the checkout flow')
    expect(screen.queryByText('Pause session')).toBeNull()
  })

  it('launches a run into the active workspace', async () => {
    open()

    fireEvent.click(await screen.findByText('New session…'))
    const target = await screen.findByRole('combobox', { name: 'Workspace' })
    expect(target.textContent).toContain(workspace.name)
    expect(target.textContent).toContain(workspace.base_branch)

    await launchReady()
    fireEvent.click(screen.getByRole('button', { name: 'Launch' }))

    await waitFor(() =>
      expect(api.runLaunch).toHaveBeenCalledWith(expect.objectContaining({
        workspace_id: workspace.id,
        harness: 'claude',
      })),
    )
    await waitFor(() => expect(useStore.getState().route.name).toBe('run'))
  })

  it('finds Close session by "delete" below Delete session, and only opens its confirmation on Enter', async () => {
    useStore.setState({ route: { name: 'run', params: { runId: active.id } } })
    open()
    const search = await screen.findByRole('combobox')
    await userEvent.type(search, 'Delete')

    const names = screen.getAllByRole('option').map((option) => option.textContent)
    expect(names.indexOf('Delete session')).toBe(0)
    expect(names).toContain('Close session…')
    expect(screen.getByRole('option', { name: 'Delete session' }).getAttribute('aria-selected')).toBe('true')

    arrowTo(search, 'Close session…')
    fireEvent.keyDown(search, { key: 'Enter' })

    expect(await screen.findByText('Close this session?')).toBeTruthy()
    expect(api.runDelete).not.toHaveBeenCalled()
    expect(api.runKill).not.toHaveBeenCalled()
  })

  it('finds New session by "launch" and opens the launch form on Enter', async () => {
    open()
    const search = await screen.findByRole('combobox')
    await userEvent.type(search, 'LAUNCH')

    arrowTo(search, 'New session…')
    fireEvent.keyDown(search, { key: 'Enter' })

    expect(await screen.findByRole('combobox', { name: 'Workspace' })).toBeTruthy()
    expect(api.runLaunch).not.toHaveBeenCalled()
  })

  describe('aliases', () => {
    beforeEach(() => {
      useStore.setState({
        route: { name: 'run', params: { runId: active.id } },
        pausedRuns: { [active.id]: false },
        capabilities: { gateway: 'local', methods: ['*'], ws: ['terminal'], local: ['forward.start'] },
        assistantStatus: assistantOn,
      })
    })

    async function search(query: string): Promise<(string | null)[]> {
      open()
      await userEvent.type(await screen.findByRole('combobox'), query)
      return screen.queryAllByRole('option').map((option) => option.textContent)
    }

    it.each([
      ['launch', 'Launch from a template…', 'New session…'],
      ['start', 'New session…', 'New session…'],
      ['kill', 'Kill session', 'Kill session'],
      ['stop', 'Kill session', 'Kill session'],
      ['remove', 'Close session…', 'Close session…'],
      ['preferences', 'Settings', 'Settings'],
      ['terminal', 'Environment', 'Environment'],
      ['logs', 'Activity', 'Activity'],
      ['dark mode', 'Use dark theme', 'Use dark theme'],
      ['chat', 'Ask Cloudfield', 'Send a message to the agent…'],
      ['messages', 'Send a message to the agent…', 'Send a message to the agent…'],
      ['tunnel', 'Forward a port…', 'Forward a port…'],
    ])('"%s" ranks %s first and finds %s without running anything', async (query, first, found) => {
      const names = await search(query)
      expect(names[0]).toBe(first)
      expect(names).toContain(found)
      expect(api.runKill).not.toHaveBeenCalled()
      expect(api.runDelete).not.toHaveBeenCalled()
      expect(api.runPause).not.toHaveBeenCalled()
    })

    it.each([
      ['terminal', 'Kill session'],
      ['start', 'Kill session'],
      ['done', 'Delete session'],
    ])('keeps "%s" from reaching %s', async (query, absent) => {
      expect(await search(query)).not.toContain(absent)
    })

    it('opens the kill confirmation, not the kill, when Enter takes the "stop" match', async () => {
      const names = await search('stop')
      expect(names[0]).toBe('Kill session')
      fireEvent.keyDown(screen.getByRole('combobox'), { key: 'Enter' })
      expect(within(await screen.findByRole('alertdialog')).getByText('Kill this session?')).toBeTruthy()
      expect(api.runKill).not.toHaveBeenCalled()
    })

    it('offers no Resume by "restart" on a live session', async () => {
      expect(await search('restart')).not.toContain('Resume session')
    })

    it('offers Kill session by "stop" only with a session in view', async () => {
      useStore.setState({ route: { name: 'board', params: {} } })
      expect(await search('stop')).not.toContain('Kill session')
    })

    it('says so when nothing matches', async () => {
      expect(await search('output')).toEqual([])
      expect(screen.getByText('No commands, sessions, people, or workspaces match.')).toBeTruthy()
    })
  })

  it('hides New run from a role that cannot launch', async () => {
    useStore.setState({
      capabilities: { gateway: 'remote', methods: ['*'], ws: [] },
      info: { ...serverInfo, member: vera },
    })
    onTestFinished(() => {
      useStore.setState({ info: null })
    })
    open()
    await screen.findByText('Open Home')
    expect(screen.queryByText('New session…')).toBeNull()
    await userEvent.type(screen.getByRole('combobox'), 'launch')
    expect(screen.queryByText('New session…')).toBeNull()
  })

  it('offers member-registered agents in the launch harness dropdown', async () => {
    open()

    fireEvent.click(await screen.findByText('New session…'))
    // agent.list is the source of truth, not the shipped names.
    const agents = await openSelect(await screen.findByRole('combobox', { name: 'Agent' }))
    expect(within(agents).getByRole('option', { name: 'myagent' })).toBeDefined()
    expect(api.agentList).toHaveBeenCalled()
    expect(within(agents).getByRole('option', { name: 'custom' })).toBeDefined()
  })

  it('launches with the selected shared account and its agent roster', async () => {
    useStore.setState({ capabilities: { gateway: 'remote', methods: ['run.launch', 'agent.list', 'account.list'], ws: [] } })
    vi.mocked(api.accountList).mockResolvedValue({
      accounts: [alice, bob],
      shared_with: [],
    })
    vi.mocked(api.agentList).mockImplementation(async (accountID) =>
      accountID === bob.id
        ? [agentInfo({ name: 'bob-agent', source: 'member', install_script: undefined })]
        : [agentInfo()],
    )
    open()

    fireEvent.click(await screen.findByText('New session…'))
    fireEvent.click(await screen.findByRole('button', { name: /^More options/ }))
    await pickOption(await screen.findByRole('combobox', { name: 'Account' }), 'Bob')
    await waitFor(() => expect(screen.getByRole('combobox', { name: 'Agent' }).textContent).toMatch(/^bob-agent/))
    await launchReady()
    fireEvent.click(screen.getByRole('button', { name: 'Launch' }))

    await waitFor(() =>
      expect(api.runLaunch).toHaveBeenCalledWith({
        workspace_id: workspace.id,
        harness: 'bob-agent',
        mode: 'tui',
        account_member_id: bob.id,
      }),
    )
    expect(api.agentList).toHaveBeenCalledWith(bob.id)
  })

  it('launches a templated run into the active workspace', async () => {
    open()

    fireEvent.click(await screen.findByText('Launch from a template…'))
    const dialog = within(await screen.findByRole('dialog', { name: 'Launch from a template' }))
    const option = await dialog.findByRole('option', { name: 'Template nightly triage' })
    expect(option.getAttribute('aria-selected')).toBe('true')
    expect(api.templateList).toHaveBeenCalledWith(workspace.id)
    expect(document.activeElement).toBe(dialog.getByRole('searchbox', { name: 'Search templates' }))

    fireEvent.click(dialog.getByRole('button', { name: 'Launch' }))

    await waitFor(() =>
      expect(api.templateLaunch).toHaveBeenCalledWith(workspace.id, 'nightly triage', undefined),
    )
    await waitFor(() =>
      expect(useStore.getState().route).toEqual({
        name: 'run',
        params: { runId: 'run_tpl' },
      }),
    )
    // Seeded, so the terminal tab it lands on does not call the run deleted.
    expect(useStore.getState().runs.run_tpl).toBeDefined()
  })

  it('offers the admin surfaces when the gateway serves their methods', async () => {
    useStore.setState({
      capabilities: {
        gateway: 'local',
        methods: ['*'],
        ws: ['events', 'attach', 'terminal'],
        local: ['link.status', 'daemon.status', 'pull'],
      },
    })
    open()

    fireEvent.click(await screen.findByText('Members'))

    expect(useStore.getState().route).toEqual({ name: 'members', params: {} })
  })

  it('keeps the roster reachable behind the remote allowlist', async () => {
    // The remote allowlist omits the admin verbs but keeps member.list.
    useStore.setState({
      capabilities: {
        gateway: 'remote',
        methods: ['run.list', 'run.get', 'member.list'],
        ws: ['events', 'attach'],
      },
    })
    open()

    await screen.findByText('rewrite the checkout flow')
    expect(screen.getByText('Members')).toBeDefined()
    expect(screen.queryByText('Approvals')).toBeNull()
    expect(screen.queryByText('Activity')).toBeNull()
    expect(screen.queryByText('Files')).toBeNull()
    expect(screen.queryByText('Manage workspaces')).toBeNull()
    expect(screen.queryByText('Onboarding')).toBeNull()
  })

  it.each(['local', 'remote'] as const)(
    'finds agent config files under Agents, and remote files, on a %s gateway',
    async (gateway) => {
      useStore.setState({
        capabilities: {
          gateway,
          methods: ['agent.list', 'config.roots', 'config.import', 'home.tree'],
          ws: [],
        },
        workspaces: {},
        activeWorkspace: '',
        runs: {},
        onboarded: true,
      })
      open()

      const search = await screen.findByRole('combobox')
      await userEvent.type(search, 'config files')
      fireEvent.click(await screen.findByText('Agents'))
      expect(useStore.getState().route).toEqual({ name: 'agents', params: {} })
      expect(useStore.getState().paletteOpen).toBe(false)

      act(() => useStore.setState({ paletteOpen: true }))
      const reopenedSearch = await screen.findByRole('combobox')
      await userEvent.clear(reopenedSearch)
      await userEvent.type(reopenedSearch, 'files')
      fireEvent.click(await screen.findByText('Files'))
      expect(useStore.getState().route).toEqual({ name: 'files', params: {} })
    },
  )

  it('hides the admin surfaces on a legacy monitor without capabilities', async () => {
    // capabilities null: only the pre-capabilities allowlist, which has member.list.
    open()

    await screen.findByText('rewrite the checkout flow')
    expect(screen.getByText('Members')).toBeDefined()
    expect(screen.queryByText('Templates')).toBeNull()
    expect(screen.queryByText('Agents')).toBeNull()
  })

  it('jumps to the activity feed, the files tree and the connectors section, and leaves retired pages out', async () => {
    useStore.setState({
      capabilities: {
        gateway: 'local',
        methods: ['*'],
        ws: ['events', 'attach', 'terminal'],
        local: ['link.status', 'daemon.status'],
      },
    })
    open()
    await screen.findByText('rewrite the checkout flow')

    expect(screen.queryByText('Approvals')).toBeNull()
    expect(screen.queryByText('Onboarding')).toBeNull()
    expect(screen.queryByText('Members › Devices')).toBeNull()
    for (const [label, route] of [
      ['Activity', 'timeline'],
      ['Files', 'files'],
    ]) {
      // Selecting closes the palette; reopen it rather than mount a second copy.
      act(() => useStore.setState({ paletteOpen: true }))
      fireEvent.click(await screen.findByText(label))
      expect(useStore.getState().route).toEqual({ name: route, params: {} })
    }
    act(() => useStore.setState({ paletteOpen: true }))
    fireEvent.click(await screen.findByText('Connect ChatGPT or Claude'))
    expect(useStore.getState().route).toEqual({ name: 'settings', params: { section: 'connectors' } })
  })

  it('pulls the focused run branch through the local gateway', async () => {
    useStore.setState({
      runs: { [active.id]: toRecord(run({ last_commit: 'abc1234' })) },
      route: { name: 'run', params: { runId: 'run_1' } },
      capabilities: {
        gateway: 'local',
        methods: ['*'],
        ws: ['events', 'attach', 'terminal'],
        local: ['pull'],
      },
    })
    open()

    fireEvent.click(await screen.findByText('Pull branch'))

    await waitFor(() => expect(api.localPull).toHaveBeenCalledWith('run_1'))
  })

  it('offers handoff targets who can own a run, never a viewer', async () => {
    // The server refuses to hand a run to someone who cannot own one.
    useStore.setState({
      members: { [alice.id]: alice, [bob.id]: bob, [vera.id]: vera },
      route: { name: 'run', params: { runId: 'run_1' } },
    })
    open()

    expect(await screen.findByText('Hand off to Bob')).toBeDefined()
    expect(screen.queryByText('Hand off to Vera')).toBeNull()

    fireEvent.click(screen.getByText('Hand off to Bob'))

    await waitFor(() => expect(api.runHandoff).toHaveBeenCalledWith('run_1', bob.id))
  })

  it('offers restore on an archived run, reached from its own page', async () => {
    // Run lists exclude an archived final run, so it resolves from the run map.
    useStore.setState({
      runs: {
        [active.id]: toRecord(
          run({
            status: 'merged',
            archived_at: '2026-08-14T10:00:00Z',
          }),
        ),
      },
      route: { name: 'run', params: { runId: 'run_1' } },
      capabilities: {
        gateway: 'local',
        methods: ['*'],
        ws: ['events', 'attach', 'terminal'],
        local: [],
      },
    })
    open()

    fireEvent.click(await screen.findByText('Restore session'))

    await waitFor(() => expect(api.runArchive).toHaveBeenCalledWith('run_1', false))
  })

  it('opens the same confirm dialog as the board button, and does not archive before it confirms', async () => {
    const done = run({
      id: 'run_done',
      status: 'merged',
      finished_at: '2026-08-14T10:10:00Z',
    })
    useStore.setState({
      runs: { [active.id]: toRecord(active), [done.id]: toRecord(done) },
      capabilities: { gateway: 'remote', methods: ['*'], ws: [] },
    })
    open()

    fireEvent.click(await screen.findByText('Archive finished sessions…'))

    expect(api.runArchive).not.toHaveBeenCalled()

    fireEvent.click(await screen.findByRole('button', { name: 'Archive 1' }))

    await waitFor(() => expect(api.runArchive).toHaveBeenCalledWith(done.id, true))
  })

  it('finds Resume on an ended session by "restart"', async () => {
    useStore.setState({
      info: { ...serverInfo, features: ['sandbox'] },
      runs: { [active.id]: toRecord(run({ status: 'merged', mode: 'tui', reason: 'closed' })) },
      route: { name: 'run', params: { runId: 'run_1' } },
      capabilities: {
        gateway: 'local',
        methods: ['*'],
        ws: ['events', 'attach', 'terminal'],
        local: [],
      },
    })
    open()
    await userEvent.type(await screen.findByRole('combobox'), 'restart')
    expect(api.runResume).not.toHaveBeenCalled()

    fireEvent.click(await screen.findByText('Resume session'))

    await waitFor(() => expect(api.runResume).toHaveBeenCalledWith('run_1'))
  })

  it('finds an archived session by search, under Archived with no second tag, and opens it', async () => {
    const shelved = run({ id: 'run_old', task: 'port the ledger export', status: 'merged', archived_at: '2026-08-14T10:00:00Z' })
    vi.mocked(api.runList).mockResolvedValueOnce({ runs: [] }).mockResolvedValueOnce({ runs: [shelved] })
    useStore.setState({ runsPaged: true })
    open()
    fireEvent.change(screen.getByRole('combobox'), { target: { value: 'ledger' } })
    const hit = within(await screen.findByRole('group', { name: 'Archived' })).getByRole('option', { name: /port the ledger export/ })
    expect(within(hit).queryByText('Archived')).toBeNull()
    expect(api.runList).toHaveBeenCalledWith({ workspace_id: workspace.id, query: 'ledger', archived: true })
    fireEvent.click(hit)
    expect(useStore.getState().route).toEqual({ name: 'run', params: { runId: 'run_old' } })
  })

  it('finds the archived sessions the store holds on a server that does not page', async () => {
    const shelved = run({ id: 'run_old', task: 'port the ledger export', status: 'merged', archived_at: '2026-08-14T10:00:00Z' })
    useStore.setState({ runsPaged: false, runs: { [active.id]: toRecord(active), [shelved.id]: toRecord(shelved) } })
    open()
    expect(screen.queryByRole('option', { name: /port the ledger export/ })).toBeNull()
    fireEvent.change(screen.getByRole('combobox'), { target: { value: 'ledger' } })
    expect(within(await screen.findByRole('group', { name: 'Archived' })).getByRole('option', { name: /port the ledger export/ })).toBeDefined()
    expect(api.runList).not.toHaveBeenCalled()
  })
})
