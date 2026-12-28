import { routeFromQuery } from '@/lib/url-state'
import { act, cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { ThemeEffect } from '@/components/theme'
import type { GatewayCapabilities } from '@/lib/types'
import { SettingsRoute } from '@/routes/settings'
import { categories, entries, visibleEntries } from '@/routes/settings/registry'
import { ServerSection } from '@/routes/settings/server'
import { createRootStore, useStore, type RootState } from '@/store'
import { saveSnapshot } from '@/lib/snapshot-cache'
import { runLabel } from '@/lib/status'
import { toRecord } from '@/store/runs'
import { alice, assistantOn, bob, fakeApi, run, serverInfo, serverUpdateStatus, updateStatus, workspace } from '@/test/fixtures'
import { atViewport } from '@/test/viewport'

const active = run({ id: 'run_1', task: 'rewrite the checkout flow' })

const localCaps: GatewayCapabilities = {
  gateway: 'local',
  methods: ['*'],
  ws: ['events', 'attach', 'terminal'],
  local: [
    'link.status',
    'sync.start',
    'sync.stop',
    'sync.status',
    'daemon.status',
    'daemon.install',
  ],
}

function seed(extra: Partial<RootState> = {}) {
  useStore.setState({
    workspaces: { [workspace.id]: workspace },
    activeWorkspace: workspace.id,
    members: { [alice.id]: alice },
    runs: {},
    syncSessions: {},
    linkStatus: null,
    info: serverInfo,
    capabilities: localCaps,
    hydrated: true,
    hydrationError: null,
    route: { name: 'settings', params: {} },
    theme: 'system',
    daemonInstalled: null,
    ...extra,
  })
}

describe('settings view', () => {
  it('offers the newest live run for mirroring and Change picks another', async () => {
    const older = run({ id: 'run_0', task: 'tidy the README', created_at: '2026-01-01T00:00:00Z' })
    const newer = { ...active, created_at: '2026-02-01T00:00:00Z' }
    const client = fakeApi()
    seed({ runs: { [older.id]: toRecord(older), [newer.id]: toRecord(newer) } })
    render(<SettingsRoute params={{ section: 'this-computer' }} client={client} />)

    expect(screen.getByText(runLabel(newer))).toBeDefined()
    expect(screen.getByRole('region', { name: 'Sync' })).toBeDefined()

    fireEvent.click(screen.getByRole('button', { name: 'Change' }))
    const option = await screen.findByRole('option', { name: runLabel(older) })
    option.focus()
    fireEvent.keyDown(option, { key: 'Enter' })
    expect(await screen.findByText(runLabel(older))).toBeDefined()
    fireEvent.click(await screen.findByRole('button', { name: 'Start mirroring' }))

    expect(client.localSyncStart).toHaveBeenCalledWith(older.id)
  })

  it('turns automatic updates off, and says which variable already did', async () => {
    const client = fakeApi({ localUpdateAuto: vi.fn(async (enabled?: boolean) => ({ enabled: enabled ?? true })) })
    seed({ capabilities: { ...localCaps, local: [...(localCaps.local ?? []), 'update.auto'] } })
    const { unmount } = render(<SettingsRoute params={{ section: 'this-computer' }} client={client} />)
    const toggle = await screen.findByRole('switch', { name: 'Update automatically', checked: true })
    fireEvent.click(toggle)
    expect(await screen.findByRole('switch', { name: 'Update automatically', checked: false })).toBeDefined()
    expect(client.localUpdateAuto).toHaveBeenLastCalledWith(false)
    unmount()

    const forced = fakeApi({ localUpdateAuto: vi.fn(async () => ({ enabled: false, forced_off_by: 'CLOUDFIELD_NO_AUTO_UPDATE' })) })
    render(<SettingsRoute params={{ section: 'this-computer' }} client={forced} />)
    expect(await screen.findByText('CLOUDFIELD_NO_AUTO_UPDATE')).toBeDefined()
    expect(screen.getByRole('switch', { name: 'Update automatically' }).hasAttribute('disabled')).toBe(true)
  })

  it('applies and persists explicit themes on a server without calling local methods', async () => {
    const client = fakeApi()
    const root = document.documentElement
    const previousClass = root.className
    const previousTheme = root.dataset.theme
    const previousScheme = root.style.colorScheme
    const previousPreference = useStore.getState().theme
    const originalMatchMedia = window.matchMedia
    const media = Object.assign(new EventTarget(), {
      matches: false,
      media: '(prefers-color-scheme: dark)',
    })
    const matchMedia = vi.spyOn(window, 'matchMedia').mockImplementation((query) =>
      query === media.media ? media as MediaQueryList : originalMatchMedia(query),
    )
    seed({
      capabilities: { gateway: 'remote', methods: ['*'], ws: ['events', 'attach'] },
    })
    const view = render(
      <>
        <ThemeEffect />
        <SettingsRoute params={{}} client={client} />
      </>,
    )
    onTestFinished(() => {
      view.unmount()
      matchMedia.mockRestore()
      useStore.setState({ theme: previousPreference })
      root.className = previousClass
      if (previousTheme === undefined) delete root.dataset.theme
      else root.dataset.theme = previousTheme
      root.style.colorScheme = previousScheme
    })
    const changeSystemTheme = (dark: boolean) => act(() => {
      media.matches = dark
      media.dispatchEvent(new Event('change'))
    })
    const pickTheme = (name: string) => fireEvent.click(within(screen.getByRole('radiogroup', { name: 'Theme' })).getByRole('radio', { name }))
    expect(root.classList.contains('dark')).toBe(false)
    changeSystemTheme(true)
    expect(root.classList.contains('dark')).toBe(true)

    pickTheme('Light')
    expect(root.dataset.theme).toBe('light')
    expect(createRootStore().getState().theme).toBe('light')
    changeSystemTheme(false)
    changeSystemTheme(true)
    expect(root.classList.contains('dark')).toBe(false)

    pickTheme('Dark')
    expect(root.dataset.theme).toBe('dark')
    expect(createRootStore().getState().theme).toBe('dark')
    changeSystemTheme(false)
    expect(root.classList.contains('dark')).toBe(true)

    pickTheme('System')
    expect(root.dataset.theme).toBe('light')
    expect(createRootStore().getState().theme).toBe('system')
    changeSystemTheme(true)
    expect(root.dataset.theme).toBe('dark')
    expect(root.style.colorScheme).toBe('dark')
    expect(screen.queryByRole('region', { name: 'This computer' })).toBeNull()
    expect(screen.queryByLabelText('Mirror session files')).toBeNull()
    for (const [method, call] of Object.entries(client)) {
      if (method.startsWith('local')) expect(call).not.toHaveBeenCalled()
    }
  })

  it('turns single-key shortcuts off and keeps the choice across a reload', () => {
    seed()
    onTestFinished(() => { useStore.setState({ singleKeyShortcuts: true }) })
    render(<SettingsRoute params={{}} client={fakeApi()} />)

    const toggle = screen.getByRole('switch', { name: 'Single-key shortcuts' })
    expect(toggle.getAttribute('aria-checked')).toBe('true')
    fireEvent.click(toggle)

    expect(toggle.getAttribute('aria-checked')).toBe('false')
    expect(createRootStore().getState().singleKeyShortcuts).toBe(false)
  })

  it('applies a larger text size to the document and keeps it across a reload', async () => {
    seed()
    const root = document.documentElement
    onTestFinished(() => {
      useStore.setState({ textSize: 'default' })
      delete root.dataset.textSize
    })
    render(
      <>
        <ThemeEffect />
        <SettingsRoute params={{}} client={fakeApi()} />
      </>,
    )
    expect(root.dataset.textSize).toBe('default')
    fireEvent.click(within(screen.getByRole('radiogroup', { name: 'Text size' })).getByRole('radio', { name: 'Larger' }))
    expect(root.dataset.textSize).toBe('larger')
    expect(createRootStore().getState().textSize).toBe('larger')
  })

  it('offers an admin the server update and no longer a way to free kept sandboxes', async () => {
    const retained = run({ id: 'run_r', status: 'merged', reason: 'closed; retained container' })
    seed({
      runs: { [retained.id]: toRecord(retained) },
      capabilities: { ...localCaps, local: [...(localCaps.local ?? []), 'update.check'] },
      update: updateStatus(),
    })
    render(<SettingsRoute params={{ section: 'server' }} client={fakeApi()} />)

    const server = screen.getByRole('region', { name: 'Server' })
    fireEvent.click(within(server).getByRole('button', { name: 'Update…' }))
    expect(useStore.getState().updatesOpen).toBe(true)
    expect(within(server).queryByRole('button', { name: 'Free retained sandboxes…' })).toBeNull()
  })

  it('tells a packaged CLI where its updates come from', () => {
    const status = updateStatus()
    seed({
      capabilities: { ...localCaps, local: [...(localCaps.local ?? []), 'update.check'] },
      update: { ...status, cli: { ...status.cli, packaged: 'Android app', update_available: false, latest: '' } },
    })
    render(<SettingsRoute params={{ section: 'server' }} client={fakeApi()} />)

    const server = screen.getByRole('region', { name: 'Server' })
    expect(within(server).getByText(/Updates come from the Android app: install its new version to update Cloudfield\./)).toBeDefined()
    expect(within(server).queryByRole('button', { name: 'Update…' })).toBeNull()
  })

  it("shows why the server's tailnet dashboard is not serving, verbatim", () => {
    const refusal = 'servergw: HTTPS certificate for box.tail.ts.net: cert box.tail.ts.net: status 500: your Tailscale account does not support getting TLS certs; enable MagicDNS and HTTPS certificates for the tailnet in the Tailscale admin console (DNS page), or set web-port to 0'
    seed({ info: { ...serverInfo, tailnet_dashboard_error: refusal } })
    render(<SettingsRoute params={{ section: 'server' }} client={fakeApi()} />)
    const server = screen.getByRole('region', { name: 'Server' })
    expect(within(server).getByText('Tailnet dashboard')).toBeDefined()
    expect(within(server).getByText(refusal)).toBeDefined()
    expect(within(server).getByText('sudo systemctl restart cloudfield-server')).toBeDefined()
  })

  it('says when staging git runs without a view, with the command that turns it on', () => {
    seed({ info: { ...serverInfo, staging_git_unconfined: true } })
    render(<SettingsRoute params={{ section: 'server' }} client={fakeApi()} />)
    const server = screen.getByRole('region', { name: 'Server' })
    expect(within(server).getByText('Staging git')).toBeDefined()
    expect(within(server).getByText('staging git is not confined: git-view is false')).toBeDefined()
    expect(within(server).getByText('sudo cloudfield-server config set git-view true')).toBeDefined()
    expect(within(server).getByText('sudo systemctl restart cloudfield-server')).toBeDefined()
    expect(within(server).getByText(/With git-view on, the server starts only as root, outside a container that forbids mounts, on Linux 5\.14 or newer\./)).toBeDefined()
    expect(within(server).getByText('sudo journalctl -u cloudfield-server')).toBeDefined()
  })

  it('re-reads whether the tailnet dashboard serves, since the server keeps retrying it', async () => {
    const refusal = 'servergw: listen: no tailnet address could be bound'
    seed()
    const serverInfoRead = vi.fn(async () => ({ ...serverInfo, tailnet_dashboard_error: refusal }))
    const { unmount } = render(<ServerSection client={fakeApi({ serverInfo: serverInfoRead })} />)
    expect(await screen.findByText(refusal)).toBeDefined()
    unmount()

    seed({ info: { ...serverInfo, tailnet_dashboard_error: refusal } })
    render(<ServerSection client={fakeApi()} />)
    await waitFor(() => expect(screen.queryByText('Tailnet dashboard')).toBeNull())
  })

  it('names the channel on the Version row, and the wait instead of "Up to date"', () => {
    seed({ serverUpdate: serverUpdateStatus({ server_version: serverInfo.server_version, latest_version: serverInfo.server_version, channel: 'beta', checked_at: '2026-11-15T20:00:00Z' }) })
    const first = render(<ServerSection client={fakeApi()} />)
    expect(screen.getByText(/Up to date on beta\. Checked/)).toBeDefined()
    first.unmount()

    seed({
      serverUpdate: serverUpdateStatus({ server_version: serverInfo.server_version, server_build: 412, latest_version: 'v0.9.0-beta.1', latest_build: 380, channel: 'beta', channel_wait: true }),
      update: updateStatus(),
    })
    render(<ServerSection client={fakeApi()} />)
    expect(screen.getByText(/Stays on build 412 until beta reaches it\./)).toBeDefined()
    expect(screen.queryByText(/Up to date/)).toBeNull()
  })

  it('never calls the server up to date on the Version row while it waits for or lacks a release', () => {
    const current = updateStatus({ cli: { ...updateStatus().cli, latest: 'v1.2.3', update_available: false } })
    const pending = { version: 'v1.3.0', requested_by: 'server', requested_at: '2026-11-29T10:00:00Z', by_server: true, rule: 'idle' as const }
    seed({ update: current, serverUpdate: serverUpdateStatus({ update_available: true, auto_update: 'idle', pending, checked_at: '2026-11-29T10:00:00Z' }) })
    const scheduled = render(<ServerSection client={fakeApi()} />)
    expect(screen.getByText(/Server update scheduled\./)).toBeDefined()
    expect(screen.getByRole('button', { name: 'Details…' })).toBeDefined()
    expect(screen.queryByText(/Up to date/)).toBeNull()
    scheduled.unmount()

    // No prompt reaches a member, but the row still names the release.
    seed({ info: { ...serverInfo, member: bob }, update: current, serverUpdate: serverUpdateStatus({ update_available: true, checked_at: '2026-11-29T10:00:00Z' }) })
    render(<ServerSection client={fakeApi()} />)
    expect(screen.getByText(/Server 1\.3\.0 is available, ask an admin\./)).toBeDefined()
    expect(screen.queryByText(/Up to date/)).toBeNull()
    cleanup()

    // A server whose own check state is unknown is not current because the client is.
    seed({ update: current, serverUpdate: null })
    render(<ServerSection client={fakeApi()} />)
    expect(screen.queryByText(/Up to date/)).toBeNull()
    cleanup()

    // A member gets no line for a failed update; a current client still does not make the server current.
    seed({ info: { ...serverInfo, member: bob }, update: current, serverUpdate: serverUpdateStatus({ update_available: true, phase: 'failed', to_version: 'v1.3.0', error: 'download: 404', checked_at: '2026-11-29T10:00:00Z' }) })
    render(<ServerSection client={fakeApi()} />)
    expect(screen.queryByText(/Up to date/)).toBeNull()
  })

  it('offers Add a machine in search only when the server allows machine management', () => {
    seed()
    render(<SettingsRoute params={{}} client={fakeApi()} />)
    fireEvent.change(screen.getByRole('searchbox'), { target: { value: 'Add a machine' } })
    expect(screen.queryByRole('button', { name: /^Add a machine/ })).toBeNull()
    act(() => useStore.setState({ info: { ...serverInfo, features: ['machines', 'machine-management'] } }))
    expect(screen.getByRole('button', { name: /^Add a machine/ })).toBeDefined()
  })

  it('offers Automatic updates in search only where the row shows', () => {
    const gates = (autoUpdate: boolean) => ({ cap: { hasMethod: () => true, hasLocal: () => false, hasWS: () => false }, admin: true, superAdmin: true, assistant: false, onboarding: false, member: true, workspace: true, autoUpdate, branchPrefix: true, memory: false, rules: false })
    expect(visibleEntries(gates(false)).some((entry) => entry.id === 'auto-update')).toBe(false)
    expect(visibleEntries(gates(true)).some((entry) => entry.id === 'auto-update')).toBe(true)
  })

  it('Rules shows only with assistant-memory and links to Approval rules, which link back', async () => {
    seed({ capabilities: { gateway: 'remote', methods: ['*'], ws: ['events'] }, assistantStatus: assistantOn })
    const { unmount } = render(<SettingsRoute params={{ section: 'rules' }} client={fakeApi()} />)
    expect(screen.queryByRole('heading', { name: 'Rules', level: 2 })).toBeNull()
    expect(screen.queryByRole('link', { name: /^Rules/ })).toBeNull()
    unmount()
    seed({ info: { ...serverInfo, features: ['assistant-memory'] }, capabilities: { gateway: 'remote', methods: ['*'], ws: ['events'] }, assistantStatus: assistantOn })
    const view = render(<SettingsRoute params={{ section: 'rules' }} client={fakeApi()} />)
    expect(await screen.findByRole('heading', { name: 'Rules', level: 2 })).toBeDefined()
    expect(screen.getByText('Your words that make your Assistant ask you first.')).toBeDefined()
    fireEvent.click(await screen.findByRole('button', { name: 'Open' }))
    expect(useStore.getState().route.params.section).toBe('approval-rules')
    view.rerender(<SettingsRoute params={{ section: 'approval-rules' }} client={fakeApi()} />)
    const approval = await screen.findByRole('region', { name: 'Approval rules' })
    expect(within(approval).getByText(/Rules in your own words are in Rules\./)).toBeDefined()
    fireEvent.click(within(approval).getByRole('button', { name: 'Open' }))
    expect(useStore.getState().route.params.section).toBe('rules')
  })

  it("on a phone a rule's History is its own screen: one way back to Rules and no page header", async () => {
    atViewport(390)
    const params = { section: 'rules', entry: 'rul-1' }
    seed({ info: { ...serverInfo, features: ['assistant-memory'] }, capabilities: { gateway: 'remote', methods: ['*'], ws: ['events'] }, assistantStatus: assistantOn, route: { name: 'settings', params } })
    render(<SettingsRoute params={params} client={fakeApi()} />)
    expect(await screen.findByRole('heading', { name: 'History', level: 2 })).toBeDefined()
    expect(screen.getByRole('button', { name: 'Rules' })).toBeDefined()
    expect(screen.queryByRole('button', { name: 'Settings' })).toBeNull()
    expect(screen.queryByRole('heading', { name: 'Rules', level: 2 })).toBeNull()
    expect(screen.queryByText('Your words that make your Assistant ask you first.')).toBeNull()
  })

  it('on a phone the Rules page keeps room above the docked Add a rule… when it scrolls a control into view', async () => {
    atViewport(390)
    seed({ info: { ...serverInfo, features: ['assistant-memory'] }, capabilities: { gateway: 'remote', methods: ['*'], ws: ['events'] }, assistantStatus: assistantOn, route: { name: 'settings', params: { section: 'rules' } } })
    render(<SettingsRoute params={{ section: 'rules' }} client={fakeApi()} />)
    const page = (await screen.findByRole('heading', { name: 'Rules', level: 2 })).closest('section')!
    expect(page.className).toContain('scroll-pb-20')
  })

  it('lists Rules read-mostly with only the assistant-rules feature', () => {
    const gates = (memory: boolean, rules: boolean) => visibleEntries({ cap: { hasMethod: () => true, hasLocal: () => false, hasWS: () => false }, admin: false, superAdmin: false, assistant: true, onboarding: false, member: true, workspace: true, autoUpdate: false, branchPrefix: false, memory, rules } as never).map((entry) => entry.id)
    expect(gates(false, false)).not.toContain('rule-list')
    expect(gates(false, true)).toContain('rule-list')
    expect(gates(false, true)).not.toContain('rule-add')
    expect(gates(true, false)).toEqual(expect.arrayContaining(['rule-list', 'rule-add']))
  })

  it.each([['cloudfield/', true], ['', true], [undefined, false]])('offers Session branch prefix in search for a workspace prefix %j: %s', (prefix, offered) => {
    seed({ workspaces: { [workspace.id]: { ...workspace, branch_prefix: prefix } }, capabilities: { gateway: 'remote', methods: ['*'], ws: ['events'] } })
    render(<SettingsRoute params={{}} client={fakeApi()} />)
    fireEvent.change(screen.getByRole('searchbox', { name: 'Search settings' }), { target: { value: 'branch prefix' } })
    expect(screen.queryByRole('button', { name: /Session branch prefix/ }) !== null).toBe(offered)
  })

  it('finds MCP connectors by protocol or client name', () => {
    seed({ capabilities: { gateway: 'remote', methods: ['*'], ws: ['events'] } })
    render(<SettingsRoute params={{}} client={fakeApi()} />)
    const search = screen.getByRole('searchbox', { name: 'Search settings' })
    for (const value of ['ChatGPT', 'Claude Code', 'MCP']) {
      fireEvent.change(search, { target: { value } })
      expect(screen.getByRole('button', { name: /^MCP connectors/ })).toBeDefined()
    }
  })

  it('says which hotfix the server stays on when beta already reports its build', () => {
    seed({
      serverUpdate: serverUpdateStatus({ server_build: 412, server_hotfix: 1, latest_version: 'v0.9.0', latest_build: 412, channel: 'beta', channel_wait: true }),
    })
    render(<ServerSection client={fakeApi()} />)
    expect(screen.getByText(/Stays on build 412 hotfix 1 until beta reaches it\./)).toBeDefined()
  })

  it('keeps the server admin rows from a collaborator', () => {
    seed({ info: { ...serverInfo, member: bob } })
    render(<SettingsRoute params={{ section: 'server' }} client={fakeApi()} />)
    const server = screen.getByRole('region', { name: 'Server' })
    expect(within(server).getByText('Version')).toBeDefined()
    expect(screen.queryByRole('region', { name: 'Admin' })).toBeNull()
  })

  it('leaves disk figures to Insights › System and links there', () => {
    seed()
    render(<SettingsRoute params={{ section: 'server' }} client={fakeApi()} />)
    const server = screen.getByRole('region', { name: 'Server' })
    expect(within(server).queryByLabelText('Disk usage')).toBeNull()
    expect(within(server).queryByText('Largest storage owners')).toBeNull()

    fireEvent.click(within(server).getByRole('button', { name: 'Open in Insights' }))

    expect(useStore.getState().route).toEqual({ name: 'insights', params: { tab: 'system' } })
  })

  it('shows the linked server and repository read-only until Change', async () => {
    seed()
    render(<SettingsRoute params={{ section: 'this-computer' }} client={fakeApi()} />)

    const form = await screen.findByRole('form', { name: 'Install sync daemon' })
    await within(form).findByText('/src/repo')
    expect(within(form).queryByRole('textbox')).toBeNull()

    fireEvent.click(within(form).getByRole('button', { name: 'Change' }))

    expect((within(form).getByLabelText('Repository') as HTMLInputElement).value).toBe('/src/repo')
  })

  it('installs the daemon and shows the unit path and enable note', async () => {
    const client = fakeApi()
    seed()
    render(<SettingsRoute params={{ section: 'this-computer' }} client={client} />)

    const install = await screen.findByRole('button', { name: 'Install' })
    expect(
      screen.getByRole('form', { name: 'Install sync daemon' }),
    ).toBeDefined()
    await vi.waitFor(() => {
      expect((install as HTMLButtonElement).disabled).toBe(false)
    })
    fireEvent.click(install)

    expect(
      await screen.findByText('/home/alice/.config/systemd/user/cloudfield-sync.service'),
    ).toBeDefined()
    expect(screen.getByText('enable with systemctl --user enable --now cloudfield-sync')).toBeDefined()
    expect(client.localDaemonInstall).toHaveBeenCalledWith('host:2222', '/src/repo')
  })

  it('keeps the daemon enable note across categories until a read finds no daemon', async () => {
    const client = fakeApi()
    seed()
    const { rerender } = render(<SettingsRoute params={{ section: 'this-computer' }} client={client} />)
    const install = await screen.findByRole('button', { name: 'Install' })
    await vi.waitFor(() => expect((install as HTMLButtonElement).disabled).toBe(false))
    fireEvent.click(install)
    await screen.findByText('enable with systemctl --user enable --now cloudfield-sync')

    const unit = '/home/alice/.config/systemd/user/cloudfield-sync.service'
    vi.mocked(client.localDaemonStatus).mockResolvedValueOnce({ installed: true, unit_path: unit })
    rerender(<SettingsRoute params={{ section: 'general' }} client={client} />)
    expect(screen.queryByText('enable with systemctl --user enable --now cloudfield-sync')).toBeNull()
    rerender(<SettingsRoute params={{ section: 'this-computer' }} client={client} />)
    expect(await screen.findByText('enable with systemctl --user enable --now cloudfield-sync')).toBeDefined()

    rerender(<SettingsRoute params={{ section: 'general' }} client={client} />)
    rerender(<SettingsRoute params={{ section: 'this-computer' }} client={client} />)
    expect(await screen.findByRole('button', { name: 'Install' })).toBeDefined()
    expect(screen.queryByText('enable with systemctl --user enable --now cloudfield-sync')).toBeNull()
  })

  it('keeps a daemon install that lands while a stale read is in flight', async () => {
    const client = fakeApi()
    seed()
    const { rerender } = render(<SettingsRoute params={{ section: 'this-computer' }} client={client} />)
    const install = await screen.findByRole('button', { name: 'Install' })
    await vi.waitFor(() => expect((install as HTMLButtonElement).disabled).toBe(false))
    let finishInstall!: () => void
    vi.mocked(client.localDaemonInstall).mockReturnValueOnce(new Promise((resolve) => {
      finishInstall = () => resolve({ unit_path: '/home/alice/.config/systemd/user/cloudfield-sync.service', note: 'enable with systemctl --user enable --now cloudfield-sync' })
    }))
    fireEvent.click(install)

    let finishRead!: () => void
    vi.mocked(client.localDaemonStatus).mockReturnValueOnce(new Promise((resolve) => {
      finishRead = () => resolve({ installed: false, unit_path: '' })
    }))
    rerender(<SettingsRoute params={{ section: 'general' }} client={client} />)
    rerender(<SettingsRoute params={{ section: 'this-computer' }} client={client} />)
    await act(async () => finishInstall())
    await act(async () => finishRead())

    expect(screen.getByText('enable with systemctl --user enable --now cloudfield-sync')).toBeDefined()
    expect(screen.queryByRole('button', { name: 'Install' })).toBeNull()
  })

  it('opens a sync overlay without requesting unavailable daemon methods', async () => {
    const client = fakeApi()
    seed({
      capabilities: {
        ...localCaps,
        local: localCaps.local?.filter((verb) => !verb.startsWith('daemon.')),
      },
      runs: { [active.id]: toRecord(active) },
    })
    render(<SettingsRoute params={{ section: 'this-computer' }} client={client} />)

    expect(screen.getByRole('region', { name: 'Sync' })).toBeDefined()
    expect(client.localDaemonStatus).not.toHaveBeenCalled()
    expect(client.localDaemonInstall).not.toHaveBeenCalled()
  })

  describe('clear local state', () => {
    const reload = vi.fn()

    beforeEach(() => {
      reload.mockClear()
      vi.stubGlobal('location', { ...window.location, reload })
    })
    afterEach(() => vi.unstubAllGlobals())

    it('is the last section, resets only after confirmation and keeps no saved state across the reload', async () => {
      const client = fakeApi()
      seed({ identityKey: 'server/alice', capabilities: { ...localCaps, local: [...(localCaps.local ?? []), 'link.repo', 'link.reset'] } })
      render(<SettingsRoute params={{ section: 'this-computer' }} client={client} />)

      const headings = screen.getAllByRole('heading', { level: 3 })
      expect(headings[headings.length - 1].textContent).toBe('Danger zone')
      fireEvent.click(screen.getByRole('button', { name: 'Clear local state' }))
      expect(client.localLinkReset).not.toHaveBeenCalled()

      fireEvent.click(within(await screen.findByRole('alertdialog')).getByRole('button', { name: 'Clear local state' }))
      await waitFor(() => expect(reload).toHaveBeenCalled())
      expect(client.localLinkReset).toHaveBeenCalledTimes(1)
      // What the reload's pagehide saves.
      saveSnapshot(useStore)
      expect(window.localStorage.getItem(`cloudfield.snapshot.v1:${window.location.origin}`)).toBeNull()
    })

    it('keeps the refusal on screen and does not reload', async () => {
      const client = fakeApi({
        localLinkReset: vi.fn(async () => {
          throw new Error('delete /config/cloudfield: permission denied')
        }),
      })
      seed({ capabilities: { ...localCaps, local: [...(localCaps.local ?? []), 'link.reset'] } })
      render(<SettingsRoute params={{ section: 'this-computer' }} client={client} />)

      fireEvent.click(screen.getByRole('button', { name: 'Clear local state' }))
      fireEvent.click(within(await screen.findByRole('alertdialog')).getByRole('button', { name: 'Clear local state' }))
      expect(await screen.findByText('delete /config/cloudfield: permission denied')).toBeDefined()
      expect(reload).not.toHaveBeenCalled()
    })

    it('is absent without the link.reset verb', () => {
      seed()
      render(<SettingsRoute params={{ section: 'this-computer' }} client={fakeApi()} />)
      expect(screen.queryByRole('button', { name: 'Clear local state' })).toBeNull()
    })
  })

  describe('saved servers', () => {
    const status = {
      server_configured: true,
      linked: true,
      addr: 'edge:2222',
      user: 'alice',
      repo: '/src/repo',
      default: { name: '' as const, addr: 'edge:2222' },
      links: [
        { name: 'prod', addr: 'host:2222' },
        { name: 'staging', addr: 'staging:2222' },
      ],
      active: 'prod',
    }
    const reload = vi.fn()

    beforeEach(() => {
      reload.mockClear()
      vi.stubGlobal('location', { ...window.location, reload })
    })
    afterEach(() => vi.unstubAllGlobals())

    it('lists each saved server once by name or address, marks the active one, and reloads after a switch', async () => {
      const client = fakeApi({ localLinkStatus: vi.fn(async () => status) })
      seed()
      render(<SettingsRoute params={{ section: 'this-computer' }} client={client} />)

      const saved = within(await screen.findByRole('list', { name: 'Saved servers' }))
      expect(saved.getAllByRole('listitem').map((row) => row.textContent)).toEqual(['edge:2222Switch', 'prodhost:2222Active', 'stagingstaging:2222Switch'])

      fireEvent.click(saved.getByRole('button', { name: 'Switch to edge:2222' }))
      await waitFor(() => expect(reload).toHaveBeenCalled())
      expect(client.localLinkSwitch).toHaveBeenCalledWith('')
    })

    it('shows the gateway refusal verbatim and does not reload', async () => {
      const client = fakeApi({
        localLinkStatus: vi.fn(async () => status),
        localLinkSwitch: vi.fn(async () => {
          throw new Error('server staging:2222 refused the key')
        }),
      })
      seed()
      render(<SettingsRoute params={{ section: 'this-computer' }} client={client} />)

      fireEvent.click(await screen.findByRole('button', { name: 'Switch to staging' }))
      expect(await screen.findByText('server staging:2222 refused the key')).toBeDefined()
      expect(reload).not.toHaveBeenCalled()
    })

    it('opens onboarding on the server picker from Link another server', async () => {
      const client = fakeApi({ localLinkStatus: vi.fn(async () => ({ ...status, active: '' })) })
      seed({ capabilities: { ...localCaps, local: [...(localCaps.local ?? []), 'edge.link'] } })
      render(<SettingsRoute params={{ section: 'this-computer' }} client={client} />)

      fireEvent.click(await screen.findByRole('button', { name: 'Link another server' }))
      expect(useStore.getState().route).toEqual({ name: 'onboarding', params: { link: 'another' } })
    })

    it('keeps Link another server available on a named server, so an offline Default cannot block it', async () => {
      const client = fakeApi({ localLinkStatus: vi.fn(async () => status) })
      seed({ capabilities: { ...localCaps, local: [...(localCaps.local ?? []), 'edge.link'] } })
      render(<SettingsRoute params={{ section: 'this-computer' }} client={client} />)

      const button = await screen.findByRole('button', { name: 'Link another server' })
      expect((button as HTMLButtonElement).disabled).toBe(false)
      fireEvent.click(button)
      expect(useStore.getState().route).toEqual({ name: 'onboarding', params: { link: 'another' } })
    })
  })
  it('separates a configured server from its missing repository', async () => {
    const client = fakeApi({
      localLinkStatus: vi.fn(async () => ({
        server_configured: true,
        linked: false,
        addr: 'host:2222',
        user: 'alice',
        repo: '',
      })),
    })
    seed()
    render(<SettingsRoute params={{ section: 'this-computer' }} client={client} />)

    expect(await screen.findByText('host:2222')).toBeDefined()
    expect(screen.getByText(/as alice/)).toBeDefined()
    expect(screen.getByText('No clone linked to this server.')).toBeDefined()
    expect(screen.queryByText(/No server yet/)).toBeNull()
  })

  describe('navigation', () => {
    const everything: GatewayCapabilities = { ...localCaps, local: [...(localCaps.local ?? []), 'link.reset', 'update.auto'] }

    const settings = { auto_approve: false, suggest_auto_approve: false, suggestion_off: false, share_view: false }
    function connections(methods = ['*'], features = ['assistant-connections']) {
      seed({
        identityKey: 'lee', capabilities: { gateway: 'remote', methods, ws: [] },
        info: { ...serverInfo, features: [...(serverInfo.features ?? []), ...features] },
      })
      const send = vi.fn(async (_url: string, _init: RequestInit) => Response.json({
        tab: 'here', admin: true, connections: [{ id: 'books', generation: 1, label: 'Books', epoch: 'first', signed_in: true }],
      }))
      vi.stubGlobal('fetch', send)
      onTestFinished(() => {
        vi.unstubAllGlobals()
        useStore.setState({ identityKey: null })
      })
      return send
    }

    it.each([
      { section: 'assistant-connections', label: 'Tools for your Assistant', eligibility: { connections_enabled: true } },
      { section: 'saved-connection-signins', label: 'Saved sign-ins', eligibility: { connections_removable: true } },
    ])('requires the server feature for $section on wildcard gateways', async ({ section, label, eligibility }) => {
      const send = connections(['*'], [])
      const client = fakeApi({ assistantSettings: vi.fn(async () => ({ ...settings, ...eligibility })) })
      const view = render(<SettingsRoute params={{}} client={client} />)
      await act(async () => {
        fireEvent.change(screen.getByRole('searchbox'), { target: { value: label } })
        fireEvent.focus(window)
      })
      expect(screen.queryByRole('button', { name: new RegExp('^' + label) })).toBeNull()
      await act(async () => view.rerender(<SettingsRoute params={{ section: 'connections' }} client={client} />))
      fireEvent.focus(window)
      await act(async () => view.rerender(<SettingsRoute params={{ section }} client={client} />))
      expect(screen.getByText(`${label} is not available here.`)).toBeDefined()
      expect(document.getElementById(section)).toBeNull()
      expect(client.assistantSettings).not.toHaveBeenCalled()
      expect(client.localLinkStatus).not.toHaveBeenCalled()
      expect(send).not.toHaveBeenCalled()
    })

    it('opens the current review for each opaque settings entry from the URL', async () => {
      const send = connections()
      const client = fakeApi({ assistantSettings: vi.fn(async () => ({ ...settings, connections_enabled: true })) })
      const rows = ['Books', 'Tracker'].map((label, index) => ({
        id: String(index), generation: 1, label, requests: 1, transport: 'http', auth_kind: 'none', signed_in: false,
      }))
      send.mockImplementation(async (_url, init) => {
        const { id, entry } = JSON.parse(String(init.body))
        const request_id = id === '1' ? 'one' : 'two'
        if (id) return Response.json({ tab: 'here', tools: [{
          request_id, name: 'read', description: 'Definition ' + request_id, input_schema_text: '{}', shared: true,
          pin: 'pin', class: 'write', review_revision: 0, tool_revision: 1,
        }] })
        return Response.json({ tab: 'here', admin: true, connections: rows, target: {
          connection_id: entry === 'one' ? '1' : '0', request_id: entry, action: 'review', settled: false,
        } })
      })
      const route = (entry: string) => routeFromQuery(new URLSearchParams(`page=settings&id=assistant-connections&entry=${entry}`))
      const view = render(<SettingsRoute params={route('one').params} client={client} />)
      expect(await screen.findByText('Definition one')).toBeDefined()
      expect(screen.getByLabelText('Classification')).toBeDefined()
      view.rerender(<SettingsRoute params={route('two').params} client={client} />)
      expect(await screen.findByText('Definition two')).toBeDefined()
      expect(screen.queryByText('Definition one')).toBeNull()
    })

    it('lists tools for the participating member in search and opens their Connections section', async () => {
      const send = connections()
      const client = fakeApi({ assistantSettings: vi.fn(async () => ({ ...settings, connections_enabled: true })) })
      const view = render(<SettingsRoute params={{}} client={client} />)
      expect(client.assistantSettings).not.toHaveBeenCalled()
      fireEvent.change(screen.getByRole('searchbox'), { target: { value: 'Tools for your Assistant' } })
      fireEvent.click(await screen.findByRole('button', { name: /^Tools for your Assistant/ }))
      expect(useStore.getState().route.params).toEqual({ section: 'assistant-connections' })
      expect(send).not.toHaveBeenCalled()
      view.rerender(<SettingsRoute params={{ section: 'assistant-connections' }} client={client} />)
      expect(await screen.findByRole('region', { name: 'Tools for your Assistant' })).toBeDefined()
      expect(document.getElementById('connectors')).not.toBeNull()
      expect(send).toHaveBeenCalledWith('/api/v1/connection.catalog', expect.objectContaining({ body: '{"removal_only":false}' }))
      vi.mocked(client.assistantSettings).mockResolvedValue(settings)
      await act(async () => useStore.setState({ identityKey: 'other' }))
      expect(document.getElementById('assistant-connections')).toBeNull()
      expect(send).toHaveBeenCalledTimes(1)
    })

    it.each([
      { enabled: undefined, methods: ['*'] },
      { enabled: false, methods: ['*'] },
      { enabled: true, methods: ['run.launch', 'assistant.status', 'assistant.settings'] },
    ])('keeps tool routes and requests scoped to eligible members with the catalog method ($enabled, $methods)', async ({ enabled, methods }) => {
      const send = connections(methods)
      const client = fakeApi({ assistantSettings: vi.fn(async () => ({ ...settings, connections_enabled: enabled })) })
      const view = render(<SettingsRoute params={{ section: 'assistant-connections' }} client={client} />)
      expect(await screen.findByText('Tools for your Assistant is not available here.')).toBeDefined()
      await act(async () => view.rerender(<SettingsRoute params={{ section: 'connections' }} client={client} />))
      expect(document.getElementById('assistant-connections')).toBeNull()
      fireEvent.change(screen.getByRole('searchbox'), { target: { value: 'Tools for your Assistant' } })
      expect(screen.queryByRole('button', { name: /^Tools for your Assistant/ })).toBeNull()
      expect(send).not.toHaveBeenCalled()
      expect(client.localLinkStatus).not.toHaveBeenCalled()
    })

    it('offers only sign-out in Assistant settings for saved sign-ins while the Assistant is off', async () => {
      const send = connections()
      const client = fakeApi({ assistantSettings: vi.fn(async () => ({ ...settings, use_assistant: false, connections_removable: true })) })
      const view = render(<SettingsRoute params={{ section: 'connections' }} client={client} />)
      fireEvent.change(screen.getByRole('searchbox'), { target: { value: 'Saved sign-ins' } })
      fireEvent.click(await screen.findByRole('button', { name: /^Saved sign-ins/ }))
      expect(useStore.getState().route.params).toEqual({ section: 'saved-connection-signins' })
      expect(send).not.toHaveBeenCalled()
      view.rerender(<SettingsRoute params={{ section: 'saved-connection-signins' }} client={client} />)
      const saved = await screen.findByRole('region', { name: 'Saved sign-ins' })
      expect(screen.getByRole('heading', { level: 2, name: 'Assistant' })).toBeDefined()
      expect(within(saved).getAllByRole('button').map((b) => b.textContent)).toEqual(['Sign out'])
      expect(send).toHaveBeenCalledWith('/api/v1/connection.catalog', expect.objectContaining({ body: '{"removal_only":true}' }))
      expect(document.getElementById('assistant-connections')).toBeNull()
      send.mockResolvedValueOnce(Response.json({})).mockResolvedValueOnce(Response.json({ tab: 'here', connections: [] }))
      vi.mocked(client.assistantSettings).mockResolvedValue({ ...settings, use_assistant: false })
      fireEvent.click(within(saved).getByText('Sign out'))
      fireEvent.click(within(saved).getByText('Sign out'))
      await waitFor(() => expect(useStore.getState().route.params).toEqual({ section: 'assistant' }))
      view.rerender(<SettingsRoute params={{ section: 'assistant' }} client={client} />)
      fireEvent.change(screen.getByRole('searchbox'), { target: { value: 'Saved sign-ins' } })
      expect(screen.queryByRole('button', { name: /^Saved sign-ins/ })).toBeNull()
    })

    it('renders an anchor for every entry its category lists, and lists every anchored section', () => {
      const shown = visibleEntries({ cap: { hasMethod: () => true, hasLocal: () => true, hasWS: () => true }, admin: true, superAdmin: true, assistant: true, onboarding: true, member: true, workspace: true, autoUpdate: true, branchPrefix: true, memory: false, rules: false })
      for (const category of categories) {
        seed({ capabilities: everything })
        const view = render(<SettingsRoute params={{ section: category.id }} client={fakeApi()} />)
        for (const entry of shown.filter((e) => e.category === category.id && !e.link)) {
          expect(document.getElementById(entry.id), entry.id).not.toBeNull()
        }
        for (const section of view.container.querySelectorAll('section[id]')) {
          expect(entries.some((e) => e.id === section.id), section.id).toBe(true)
        }
        view.unmount()
      }
    })

    it('lands on General and moves to the category a nav item names', () => {
      seed()
      const { rerender } = render(<SettingsRoute params={{}} client={fakeApi()} />)
      const nav = screen.getByRole('navigation', { name: 'Settings' })
      expect(within(nav).getByRole('button', { name: 'General' }).getAttribute('aria-current')).toBe('page')
      expect(screen.getByRole('heading', { level: 2, name: 'General' })).toBeDefined()
      expect(nav.querySelector(':scope > [data-slot="sliding-indicator"]')).not.toBeNull()
      expect(nav.querySelectorAll('[data-indicator-key]').length).toBeGreaterThan(1)

      fireEvent.click(within(nav).getByRole('button', { name: 'Server' }))
      expect(useStore.getState().route).toEqual({ name: 'settings', params: { section: 'server' } })
      rerender(<SettingsRoute params={{ section: 'server' }} client={fakeApi()} />)
      expect(document.activeElement).toBe(screen.getByRole('heading', { level: 2, name: 'Server' }))
      expect(screen.getByRole('heading', { level: 1, name: 'Server' })).toBeDefined()
      fireEvent.click(screen.getByRole('button', { name: 'Settings' }))
      expect(useStore.getState().route).toEqual({ name: 'settings', params: {} })
    })

    it('shows the / keycap only while the search is empty and single keys are on, so typing brings back the clear button', () => {
      seed()
      onTestFinished(() => { useStore.setState({ singleKeyShortcuts: true }) })
      render(<SettingsRoute params={{}} client={fakeApi()} />)
      const nav = screen.getByRole('navigation', { name: 'Settings' })
      expect(nav.querySelector('kbd')?.textContent).toBe('/')
      fireEvent.change(within(nav).getByRole('searchbox', { name: 'Search settings' }), { target: { value: 'quiet' } })
      expect(nav.querySelector('kbd')).toBeNull()
      fireEvent.change(within(nav).getByRole('searchbox', { name: 'Search settings' }), { target: { value: '' } })
      act(() => useStore.setState({ singleKeyShortcuts: false }))
      expect(nav.querySelector('kbd')).toBeNull()
    })

    it('shows each search hit with its page under it', () => {
      seed()
      render(<SettingsRoute params={{}} client={fakeApi()} />)
      fireEvent.change(screen.getByRole('searchbox', { name: 'Search settings' }), { target: { value: 'dark' } })
      const hit = within(screen.getByRole('group', { name: 'Search results' })).getByRole('button', { name: /^Theme/ })
      expect([...hit.querySelectorAll('span.block')].map((line) => line.textContent)).toEqual(['Theme', 'General'])
    })

    it('finds a setting by keyword and opens it at its control', () => {
      seed()
      render(<SettingsRoute params={{}} client={fakeApi()} />)
      const search = screen.getByRole('searchbox', { name: 'Search settings' })
      fireEvent.change(search, { target: { value: 'dm' } })
      expect(screen.getByRole('status').textContent).toBe('1 setting')
      fireEvent.change(search, { target: { value: 'nothing like this' } })
      expect(screen.getByRole('status').textContent).toBe('No settings match “nothing like this”')
      fireEvent.change(search, { target: { value: 'dark' } })
      fireEvent.keyDown(search, { key: 'Enter' })
      expect(useStore.getState().route).toEqual({ name: 'settings', params: { section: 'theme' } })
      expect((search as HTMLInputElement).value).toBe('')
    })

    it('scrolls a deep-linked setting into view and focuses its control', () => {
      const scroll = vi.mocked(Element.prototype.scrollIntoView)
      scroll.mockClear()
      seed()
      render(<SettingsRoute params={{ section: 'keyboard' }} client={fakeApi()} />)
      expect(scroll.mock.contexts.at(-1)).toBe(document.getElementById('keyboard'))
      expect(document.activeElement).toBe(screen.getByRole('switch', { name: 'Single-key shortcuts' }))
    })

    it('reveals a linked row that mounts once the server info arrives', async () => {
      const scroll = vi.mocked(Element.prototype.scrollIntoView)
      scroll.mockClear()
      seed({ info: null })
      render(<SettingsRoute params={{ section: 'disk' }} client={fakeApi()} />)
      expect(document.getElementById('disk')).toBeNull()
      act(() => useStore.setState({ info: serverInfo }))
      await waitFor(() => expect(scroll.mock.contexts.at(-1)).toBe(document.getElementById('disk')))
      expect(document.activeElement).toBe(screen.getByRole('button', { name: 'Open in Insights' }))
    })

    it('names a linked setting that is not available and shows the default', () => {
      seed({ capabilities: { gateway: 'remote', methods: ['*'], ws: ['events'] } })
      render(<SettingsRoute params={{ section: 'danger-zone' }} client={fakeApi()} />)
      expect(screen.getByText('Clear local state is not available here.')).toBeDefined()
      expect(screen.getByRole('heading', { level: 2, name: 'General' })).toBeDefined()
      expect(within(screen.getByRole('navigation', { name: 'Settings' })).queryByRole('button', { name: 'This computer' })).toBeNull()
    })

    it('shows the category list on a phone and one category with a way back', () => {
      atViewport(390, { pointer: 'coarse' })
      seed()
      const { rerender } = render(<SettingsRoute params={{}} client={fakeApi()} />)
      expect(screen.queryByRole('heading', { level: 2 })).toBeNull()
      fireEvent.click(screen.getByRole('button', { name: 'Notifications' }))
      expect(useStore.getState().route.params).toEqual({ section: 'notifications' })

      rerender(<SettingsRoute params={{ section: 'notifications' }} client={fakeApi()} />)
      expect(screen.queryByRole('navigation', { name: 'Settings' })).toBeNull()
      fireEvent.click(screen.getByRole('button', { name: 'Settings' }))
      expect(useStore.getState().route).toEqual({ name: 'settings', params: {} })
      rerender(<SettingsRoute params={{}} client={fakeApi()} />)
      expect(document.activeElement).toBe(screen.getByRole('button', { name: 'Notifications' }))
    })

    it('returns from a phone category to the list and searches on /', () => {
      atViewport(390, { pointer: 'coarse' })
      seed()
      const { rerender } = render(<SettingsRoute params={{ section: 'notifications' }} client={fakeApi()} />)
      fireEvent.keyDown(document.body, { key: '/' })
      expect(useStore.getState().route).toEqual({ name: 'settings', params: {} })

      rerender(<SettingsRoute params={{}} client={fakeApi()} />)
      expect(document.activeElement).toBe(screen.getByRole('searchbox', { name: 'Search settings' }))
    })
  })
})
