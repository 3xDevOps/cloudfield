import { act, cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { toast } from 'sonner'
import { SignInSheet } from '@/components/agents/sign-in-dialog'
import { setDictationState } from '@/components/dictation/state'
import { readClosedLaunchDrafts, readLaunchDraft, saveLaunchDraft, type LaunchDraft } from '@/components/launch/draft'
import { handLaunchImages, takeLaunchImages } from '@/components/launch/launch-images'
import { LaunchHost, LaunchPage } from '@/components/launch/launch-page'
import { NotesDrawer } from '@/components/launch/launch-note'
import { loginNotes } from '@/components/launch/login-picker'
import { endLeave } from '@/components/launch/launch-leave'
import { stationFold } from '@/components/launch/station-fold'
import { ResumeDraftButton } from '@/components/shell/new-run-button'
import { DialogTitle } from '@/components/ui/dialog'
import { api } from '@/lib/api'
import type { AgentLogin, Run, UsageProvider, UsageWindow } from '@/lib/types'
import { useStore } from '@/store'
import { closeSignIn, useSignInDialog } from '@/store/sign-in-dialog'
import { useChildSettings } from '@/store/children'
import { useLaunchDefaults } from '@/store/launch-defaults'
import { stillAsked } from '@/routes/run/auto-allow'
import { hintOn } from '@/test/tooltip'
import { atViewport } from '@/test/viewport'
import { item, resetItems, say, ScriptedSession } from '@/test/acp-stream'
import { StubSocket } from '@/test/stub-socket'
import { agentInfo, alice, bob, otherWorkspace, run, runRecords, serverInfo, vera, workspace } from '@/test/fixtures'
import { chooseModel, pickModel } from '@/test/model'
import { openSelect, pickOption } from '@/test/select'

vi.mock('@/lib/api', async (importOriginal) => {
  const { fakeApi } = await import('@/test/fixtures')
  const { MAX_TERMINAL_FILE_BYTES, MAX_TERMINAL_IMAGE_BYTES, TERMINAL_IMAGE_TYPES, isTerminalImageType } = await importOriginal<typeof import('@/lib/api')>()
  return { api: fakeApi(), API_BASE: '/api/v1', ApiError: Error, codeUnavailable: -32004, MAX_TERMINAL_FILE_BYTES, MAX_TERMINAL_IMAGE_BYTES, TERMINAL_IMAGE_TYPES, isTerminalImageType }
})

const claude = (over: Parameters<typeof agentInfo>[0] = {}) =>
  agentInfo({ display_name: 'Claude Code', enhanced: 'adapter', enhanced_installed: true, login_found: true, default_mode: 'tui', ...over })

beforeEach(() => {
  localStorage.clear()
  Element.prototype.scrollIntoView = vi.fn()
  vi.mocked(api.runLaunch).mockResolvedValue(run())
  vi.mocked(api.agentList).mockResolvedValue([claude()])
  vi.mocked(api.accountList).mockResolvedValue({ accounts: [alice], shared_with: [] })
  vi.mocked(api.accountUsage).mockResolvedValue({ account_member_id: alice.id, providers: [] })
  vi.mocked(api.launchDefaultsGet).mockResolvedValue({ revision: 0, defaults: {} })
  useLaunchDefaults.setState({ result: null, error: null })
  useStore.setState({
    workspaces: { [workspace.id]: workspace },
    activeWorkspace: workspace.id,
    paletteDialog: null,
    paletteLaunchTask: '',
    paletteLaunchLinear: null,
    launchDraft: null,
    closedLaunchDrafts: [],
    closedLaunchDraftsUnsaved: false,
    launchDraftError: null,
    linkStatus: null,
    identityKey: null,
    paletteRunID: null,
    route: { name: 'launch', params: {} },
    runs: {},
    launchDefaults: {},
    savedLaunchDefaults: {},
    agentModels: {},
    capabilities: null,
    info: serverInfo,
  })
  vi.clearAllMocks()
})

const signedOut = '~/.claude/.credentials.json: Claude OAuth access token is missing or invalid'
const launchButton = (description?: string) => screen.getByRole('button', { name: 'Launch', description }) as HTMLButtonElement
const agentSelect = () => screen.getByRole('combobox', { name: 'Agent' })
const accountSelect = () => { showOptions(); return screen.getByRole('combobox', { name: 'Account' }) }
const agentRail = () => screen.getByRole('radiogroup', { name: 'Agent' })
const chosenAgent = () => within(agentRail()).getByRole('radio', { checked: true })
const agentHint = () => hintOn(chosenAgent())
const sandboxTier = (name: string) => within(screen.getByRole('radiogroup', { name: 'Sandbox access' })).getByRole('radio', { name })
const modeSwitch = () => screen.getByRole('radiogroup', { name: 'Mode' })
const chosenMode = () => within(modeSwitch()).getByRole('radio', { checked: true }).getAttribute('aria-label')
const pickMode = (name: string) => userEvent.click(within(modeSwitch()).getByRole('radio', { name }))

function showOptions() {
  const trigger = screen.queryByRole('button', { name: /^Account:/ })
  if (trigger?.getAttribute('aria-expanded') === 'false') fireEvent.click(trigger)

}

/** Opens the notes under the options, which show only the most urgent one's title while closed. */
async function openNotes() {
  const toggle = await screen.findByRole('button', { name: /^Notes: / })
  if (toggle.getAttribute('aria-expanded') === 'false') fireEvent.click(toggle)
}
const allowDraftStorage = () => useStore.getState().setCapabilities({ gateway: 'remote', methods: ['run.launch', 'agent.list', 'account.list'], ws: [] })
const androidCaps = { gateway: 'local', methods: ['*'], ws: [], local: ['link.status', 'link.switch'] }

async function open({ options = true } = {}) {
  render(<LaunchPage />)
  await waitFor(() => expect(launchButton().disabled).toBe(false))
  if (options) showOptions()
}

function renderDialog() {
  const view = render(<LaunchPage />)
  showOptions()
  return view
}

function setTask(task: string) {
  fireEvent.change(screen.getByLabelText('Task'), { target: { value: task } })
}

const draft = (over: Partial<LaunchDraft> = {}): LaunchDraft => ({
  version: 1, id: 'saved-draft', workspace: workspace.id, extras: [], account: alice.id,
  fallback: { off: false, order: null, excluded: [] }, permission: 'default', childRuns: '',
  limits: { cpus: '', memory: '', pids: '' }, harness: 'claude', mode: 'tui', model: '', effort: '', task: 'keep this prompt',
  ...over,
})

describe('reopening', () => {
  it('starts a fresh form when New session opens again after Close', async () => {
    render(<LaunchHost />)
    fireEvent.change(await screen.findByLabelText('Task'), { target: { value: 'first task' } })
    fireEvent.click(screen.getByRole('button', { name: 'Close' }))
    expect(useStore.getState().route.name).toBe('board')
    act(() => useStore.getState().openLaunch())
    expect(((await screen.findAllByLabelText('Task')).at(-1) as HTMLTextAreaElement).value).toBe('')
    expect(screen.getAllByRole('region', { name: 'New session' })).toHaveLength(1)
  })
})

describe('handing over to the launched session', () => {
  beforeEach(() => {
    vi.stubGlobal('Worker', class { postMessage() {} terminate() {} })
    Object.defineProperty(HTMLCanvasElement.prototype, 'transferControlToOffscreen', { configurable: true, value: () => ({}) })
  })
  afterEach(() => {
    act(() => endLeave())
    delete (HTMLCanvasElement.prototype as Partial<HTMLCanvasElement>).transferControlToOffscreen
    vi.unstubAllGlobals()
  })

  it('keeps the page as it was with the server\'s words after a refusal, and hands over only an accepted launch', async () => {
    vi.mocked(api.runLaunch).mockRejectedValueOnce(new Error('run.launch: workspace is being deleted'))
    render(<LaunchHost />)
    await waitFor(() => expect(launchButton().disabled).toBe(false))
    setTask('round the totals')
    fireEvent.click(launchButton())
    expect((await screen.findAllByText(/workspace is being deleted/)).length).toBeGreaterThan(0)
    const page = screen.getByRole('region', { name: 'New session' })
    expect(page.hasAttribute('data-leaving')).toBe(false)
    expect(page.hasAttribute('inert')).toBe(false)
    expect(useStore.getState().route.name).toBe('launch')

    fireEvent.click(launchButton())
    await waitFor(() => expect(useStore.getState().route.name).toBe('run'))
    expect(useStore.getState().route.params.runId).toBe(run().id)
    expect(page.getAttribute('data-leaving')).toBe('handing')
    expect(page.hasAttribute('inert')).toBe(true)
    act(() => endLeave())
    expect(page.isConnected).toBe(false)
  })

  it('keeps the Login field it showed while it hands over', async () => {
    useStore.getState().setCapabilities({ gateway: 'remote', methods: ['*'], ws: [] })
    useStore.setState({ info: { ...serverInfo, features: ['logins'] } })
    vi.mocked(api.agentLoginState).mockResolvedValue({ agent: 'claude', logins: [{ id: 'default', name: 'default', kind: 'subscription', automatic: true, shared: true, position: 0 }] })
    render(<LaunchHost />)
    await screen.findByRole('combobox', { name: 'Login' })
    await waitFor(() => expect(launchButton().disabled).toBe(false))
    setTask('keep the pills still')
    fireEvent.click(launchButton())
    await waitFor(() => expect(useStore.getState().route.name).toBe('run'))
    expect(screen.getByRole('region', { name: 'New session', hidden: true }).getAttribute('data-leaving')).toBe('handing')
    expect(screen.getByRole('combobox', { name: 'Login', hidden: true })).toBeTruthy()
  })
})

describe('saved launch draft', () => {
  // Closed with its draft kept, the form waits for New session or the Resume button beside it.
  const collapsed = () => useStore.getState().route.name !== 'launch' && useStore.getState().launchDraft !== null
  const resume = () => act(() => useStore.getState().openLaunch())
  // Another page, opened from the sidebar or with Back.
  const clickOutside = () => act(() => useStore.getState().navigate('board'))

  it('discards an untouched blank draft without saving an automatic mode fallback', async () => {
    vi.mocked(api.agentList).mockResolvedValue([claude({ enhanced_installed: false })])
    vi.mocked(api.launchDefaultsGet).mockResolvedValue({ revision: 3, defaults: { agent: 'claude', agents: { claude: { mode: 'acp' } } } })
    useStore.setState({ capabilities: { gateway: 'remote', methods: ['run.launch', 'agent.list', 'account.list', 'launch.defaults.get', 'launch.defaults.set'], ws: [] } })
    render(<LaunchHost />)
    await waitFor(() => expect(chosenMode()).toBe('Standard'))
    expect(useLaunchDefaults.getState().result?.defaults.agents?.claude.mode).toBe('acp')
    await clickOutside()
    await waitFor(() => expect(screen.queryByLabelText('Task')).toBeNull())
    expect(useStore.getState().launchDraft).toBeNull()
    expect(api.launchDefaultsSet).not.toHaveBeenCalled()
  })

  it('keeps the blank draft when an outside click interrupts active dictation', async () => {
    const box = { current: null }
    render(<LaunchHost />)
    await waitFor(() => expect(launchButton().disabled).toBe(false))
    act(() => setDictationState(box, { active: true }))
    try {
      await clickOutside()
      await waitFor(() => expect(collapsed()).toBe(true))
    } finally {
      act(() => setDictationState(box, { active: false }))
    }
  })

  it('collapses on an outside click and restores the task and mode', async () => {
    render(<LaunchHost />)
    await waitFor(() => expect(launchButton().disabled).toBe(false))
    setTask('keep my unfinished prompt')
    await pickMode('Standard')
    await clickOutside()
    await waitFor(() => expect(screen.queryByLabelText('Task')).toBeNull())
    expect(collapsed()).toBe(true)
    resume()
    expect((await screen.findByLabelText('Task') as HTMLTextAreaElement).value).toBe('keep my unfinished prompt')
    expect(chosenMode()).toBe('Standard')
  })

  it('keeps the draft on Escape and restores it through New session', async () => {
    render(<LaunchHost />)
    await waitFor(() => expect(launchButton().disabled).toBe(false))
    setTask('Escape preserves this')
    await userEvent.keyboard('{Escape}')
    await waitFor(() => expect(screen.queryByLabelText('Task')).toBeNull())
    expect(collapsed()).toBe(true)
    resume()
    expect((await screen.findByLabelText('Task') as HTMLTextAreaElement).value).toBe('Escape preserves this')
  })

  it('leaves on Escape with nothing focused, as after a click on an empty part of the window', async () => {
    render(<LaunchHost />)
    await waitFor(() => expect(launchButton().disabled).toBe(false))
    act(() => (document.activeElement as HTMLElement | null)?.blur())
    expect(document.activeElement).toBe(document.body)
    await userEvent.keyboard('{Escape}')
    expect(useStore.getState().route.name).toBe('board')
  })

  it('keeps a blank draft collapsed with Escape when the page is clicked after it', async () => {
    render(<LaunchHost />)
    await waitFor(() => expect(launchButton().disabled).toBe(false))
    await userEvent.keyboard('{Escape}')
    expect(useStore.getState().route.name).toBe('board')
    await userEvent.click(document.body)
    await waitFor(() => expect(collapsed()).toBe(true))
  })

  it('recovers the task, mode and model collapsed after a reload without applying saved defaults over them', async () => {
    allowDraftStorage()
    useStore.getState().setIdentityKey('server/alice')
    const view = render(<LaunchHost />)
    await waitFor(() => expect(launchButton().disabled).toBe(false))
    setTask('recover after browser restart')
    await pickMode('Standard')
    await chooseModel(screen.getByRole('combobox', { name: 'Model' }), 'draft-model')
    view.unmount()
    useStore.setState({ identityKey: null, launchDraft: null, route: { name: 'board', params: {} } })
    vi.mocked(api.launchDefaultsGet).mockResolvedValue({ revision: 2, defaults: { agents: { claude: { mode: 'headless', model: 'other-model' } } } })
    useLaunchDefaults.setState({ result: null, error: null })
    useStore.getState().setIdentityKey('server/alice')
    render(<LaunchHost />)
    expect(screen.queryByLabelText('Task')).toBeNull()
    expect(collapsed()).toBe(true)
    resume()
    expect((await screen.findByLabelText('Task') as HTMLTextAreaElement).value).toBe('recover after browser restart')
    await waitFor(() => expect(launchButton().disabled).toBe(false))
    expect(chosenMode()).toBe('Standard')
    fireEvent.click(launchButton())
    await waitFor(() => expect(api.runLaunch).toHaveBeenCalledWith(expect.objectContaining({ task: 'recover after browser restart', mode: 'tui', model: 'draft-model' })))
    expect(useStore.getState().launchDraft).toBeNull()
  })

  it('opens the kept draft when the page loads before the member is known', async () => {
    allowDraftStorage()
    saveLaunchDraft('server/alice', draft({ task: 'kept before the reload' }))
    render(<LaunchHost />)
    await waitFor(() => expect(launchButton().disabled).toBe(false))
    expect((screen.getByLabelText('Task') as HTMLTextAreaElement).value).toBe('')
    act(() => useStore.getState().setIdentityKey('server/alice'))
    await waitFor(() => expect((screen.getByLabelText('Task') as HTMLTextAreaElement).value).toBe('kept before the reload'))
    expect(screen.getByRole('button', { name: 'Delete draft' })).toBeTruthy()
  })

  it('keeps a task typed before the member is known over the kept draft', async () => {
    allowDraftStorage()
    saveLaunchDraft('server/alice', draft({ task: 'kept before the reload' }))
    render(<LaunchHost />)
    await waitFor(() => expect(launchButton().disabled).toBe(false))
    setTask('typed while signing in')
    act(() => useStore.getState().setIdentityKey('server/alice'))
    await waitFor(() => expect((screen.getByLabelText('Task') as HTMLTextAreaElement).value).toBe('typed while signing in'))
  })

  it('deletes a fresh form with Cancel', async () => {
    allowDraftStorage()
    useStore.getState().setIdentityKey('server/alice')
    render(<LaunchHost />)
    await waitFor(() => expect(launchButton().disabled).toBe(false))
    setTask('discard me')
    await userEvent.click(screen.getByRole('button', { name: 'Cancel' }))
    await waitFor(() => expect(screen.queryByLabelText('Task')).toBeNull())
    expect(useStore.getState().launchDraft).toBeNull()
    act(() => {
      useStore.getState().setIdentityKey('server/bob')
      useStore.getState().setIdentityKey('server/alice')
      useStore.getState().openLaunch()
    })
    expect((await screen.findByLabelText('Task') as HTMLTextAreaElement).value).toBe('')
    expect(screen.queryByRole('button', { name: 'Restore' })).toBeNull()
  })

  it('keeps a form closed with X, offers it after a reload, and restores it in place of the new form', async () => {
    allowDraftStorage()
    useStore.getState().setIdentityKey('server/alice')
    render(<LaunchHost />)
    await waitFor(() => expect(launchButton().disabled).toBe(false))
    setTask('closed with x')
    await userEvent.click(screen.getByRole('button', { name: 'Close' }))
    await waitFor(() => expect(screen.queryByLabelText('Task')).toBeNull())
    expect(useStore.getState().launchDraft).toBeNull()
    act(() => {
      useStore.getState().setIdentityKey('server/bob')
      useStore.getState().setIdentityKey('server/alice')
      useStore.getState().openLaunch()
    })
    expect((await screen.findByLabelText('Task') as HTMLTextAreaElement).value).toBe('')
    expect(screen.getByText('closed with x')).toBeTruthy()
    expect(screen.getByRole('button', { name: 'Cancel' })).toBeTruthy()
    setTask('typed before restoring')
    await userEvent.click(screen.getByRole('button', { name: 'Restore' }))
    await waitFor(() => expect((screen.getByLabelText('Task') as HTMLTextAreaElement).value).toBe('closed with x'))
    expect(screen.getByRole('button', { name: 'Delete draft' })).toBeTruthy()
    // The form the restore replaced is the one now offered.
    expect(screen.getByText('typed before restoring')).toBeTruthy()
    await userEvent.click(screen.getByRole('button', { name: 'Delete draft' }))
    await waitFor(() => expect(screen.queryByLabelText('Task')).toBeNull())
    expect(useStore.getState().launchDraft).toBeNull()
    expect(useStore.getState().closedLaunchDrafts.map((kept) => kept.task)).toEqual(['typed before restoring'])
    act(() => useStore.getState().openLaunch())
    await userEvent.click(await screen.findByRole('button', { name: 'Discard' }))
    expect(screen.queryByRole('button', { name: 'Restore' })).toBeNull()
    expect(readClosedLaunchDrafts('server/alice').drafts).toEqual([])
    expect(localStorage.getItem('aether.launch-drafts.closed.v1:server%2Falice')).toBeNull()
  })

  it('keeps every form closed with X, newest first, until each is restored or discarded', async () => {
    allowDraftStorage()
    useStore.getState().setIdentityKey('server/alice')
    render(<LaunchHost />)
    await waitFor(() => expect(launchButton().disabled).toBe(false))
    setTask('first closed')
    await userEvent.click(screen.getByRole('button', { name: 'Close' }))
    await waitFor(() => expect(screen.queryByLabelText('Task')).toBeNull())
    act(() => useStore.getState().openLaunch())
    setTask('second closed')
    await userEvent.click(await screen.findByRole('button', { name: 'Close' }))
    await waitFor(() => expect(screen.queryByLabelText('Task')).toBeNull())
    expect(readClosedLaunchDrafts('server/alice').drafts.map((kept) => kept.task)).toEqual(['second closed', 'first closed'])
    act(() => useStore.getState().openLaunch())
    expect(await screen.findAllByRole('button', { name: 'Restore' })).toHaveLength(1)
    expect(screen.getByText('second closed')).toBeTruthy()
    await userEvent.click(screen.getByRole('button', { name: '1 more closed draft' }))
    expect(screen.getAllByRole('button', { name: 'Restore' })).toHaveLength(2)
    await userEvent.click(screen.getByRole('button', { name: 'Show fewer', expanded: true }))
    expect(screen.getAllByRole('button', { name: 'Restore' })).toHaveLength(1)
  })

  it('keeps the typed form when a restore cannot be saved', async () => {
    allowDraftStorage()
    useStore.getState().setIdentityKey('server/alice')
    useStore.getState().closeLaunchDraft(draft({ id: 'closed-a', task: 'closed A' }))
    render(<LaunchHost />)
    await waitFor(() => expect(launchButton().disabled).toBe(false))
    setTask('typed B')
    const setItem = vi.spyOn(Storage.prototype, 'setItem').mockImplementation((key) => {
      if (key.startsWith('aether.launch-draft.v1:')) throw new Error('quota exceeded')
    })
    await userEvent.click(screen.getByRole('button', { name: 'Restore' }))
    setItem.mockRestore()
    await waitFor(() => expect((screen.getByLabelText('Task') as HTMLTextAreaElement).value).toBe('closed A'))
    expect(useStore.getState().closedLaunchDrafts.map((kept) => kept.task)).toEqual(['typed B'])
  })

  it('stores a draft closed while saved draft data is unreadable', async () => {
    allowDraftStorage()
    localStorage.setItem('aether.launch-draft.v1:server%2Falice', '{')
    useStore.getState().setIdentityKey('server/alice')
    render(<LaunchHost />)
    await waitFor(() => expect(launchButton().disabled).toBe(false))
    expect(useStore.getState().launchDraftError).toContain('Could not read saved launch draft')
    setTask('closed during a read error')
    await userEvent.click(screen.getByRole('button', { name: 'Close' }))
    await waitFor(() => expect(screen.queryByLabelText('Task')).toBeNull())
    expect(readClosedLaunchDrafts('server/alice').drafts.map((kept) => kept.task)).toEqual(['closed during a read error'])
  })

  it('stores a draft closed before the gateway\'s capabilities were known', () => {
    useStore.setState({ route: { name: 'board', params: {} } })
    useStore.getState().setIdentityKey('server/alice')
    useStore.getState().closeLaunchDraft(draft({ task: 'closed while pending' }))
    expect(localStorage.getItem('aether.launch-drafts.closed.v1:server%2Falice')).toBeNull()
    useStore.getState().setCapabilities({ gateway: 'local', methods: [], ws: [], local: ['link.status', 'link.repo'], fresh_port: true })
    expect(readClosedLaunchDrafts('server/alice').drafts.map((kept) => kept.task)).toEqual(['closed while pending'])
  })

  it('keeps the closed drafts another tab stored or removed', () => {
    allowDraftStorage()
    useStore.getState().setIdentityKey('server/alice')
    const key = 'aether.launch-drafts.closed.v1:server%2Falice'
    localStorage.setItem(key, JSON.stringify([draft({ id: 'other-tab', task: 'closed in another tab', closedAt: '2026-12-01T10:00:00Z' })]))
    useStore.getState().closeLaunchDraft(draft({ id: 'this-tab', task: 'closed here' }))
    expect(readClosedLaunchDrafts('server/alice').drafts.map((kept) => kept.task)).toEqual(['closed here', 'closed in another tab'])
    localStorage.removeItem(key)
    allowDraftStorage()
    expect(localStorage.getItem(key)).toBeNull()
    expect(useStore.getState().closedLaunchDrafts).toEqual([])
  })

  it('keeps a reopened draft on X and deletes it with Delete draft', async () => {
    render(<LaunchHost />)
    await waitFor(() => expect(launchButton().disabled).toBe(false))
    setTask('collapsed first')
    await userEvent.keyboard('{Escape}')
    await waitFor(() => expect(screen.queryByLabelText('Task')).toBeNull())
    act(() => useStore.getState().openLaunch())
    expect(await screen.findByRole('button', { name: 'Delete draft' })).toBeTruthy()
    await userEvent.click(screen.getByRole('button', { name: 'Close' }))
    await waitFor(() => expect(useStore.getState().closedLaunchDrafts.map((kept) => kept.task)).toEqual(['collapsed first']))
    expect(useStore.getState().launchDraft).toBeNull()
  })

  it('keeps Delete draft off while a reopened draft launches, so a refusal still has the draft', async () => {
    let refuse!: (reason: Error) => void
    vi.mocked(api.runLaunch).mockImplementation(() => new Promise((_, reject) => { refuse = reject }))
    render(<LaunchHost />)
    await waitFor(() => expect(launchButton().disabled).toBe(false))
    setTask('reopened, then launched')
    await userEvent.keyboard('{Escape}')
    await waitFor(() => expect(screen.queryByLabelText('Task')).toBeNull())
    act(() => useStore.getState().openLaunch())
    const remove = await screen.findByRole('button', { name: 'Delete draft' }) as HTMLButtonElement
    fireEvent.click(launchButton())
    expect(remove.disabled).toBe(true)
    await act(async () => refuse(new Error('no room')))
    expect(useStore.getState().launchDraft?.task).toBe('reopened, then launched')
    expect(remove.disabled).toBe(false)
  })

  it('drops the closed draft of a form closed with X during its launch once the launch succeeds', async () => {
    let finish!: (value: ReturnType<typeof run>) => void
    vi.mocked(api.runLaunch).mockImplementation(() => new Promise((resolve) => { finish = resolve }))
    render(<LaunchHost />)
    await waitFor(() => expect(launchButton().disabled).toBe(false))
    setTask('launched, then closed')
    fireEvent.click(launchButton())
    expect(api.runLaunch).toHaveBeenCalledOnce()
    await userEvent.click(screen.getByRole('button', { name: 'Close' }))
    await waitFor(() => expect(useStore.getState().closedLaunchDrafts.map((kept) => kept.task)).toEqual(['launched, then closed']))
    await act(async () => finish(run()))
    expect(useStore.getState().closedLaunchDrafts).toEqual([])
  })

  it('reports saved closed drafts that are not a list', () => {
    localStorage.setItem('aether.launch-drafts.closed.v1:server%2Falice', JSON.stringify(draft({ closedAt: '2026-12-01T10:00:00Z' })))
    expect(readClosedLaunchDrafts('server/alice')).toEqual({ drafts: [], error: 'A saved closed launch draft has an invalid format.' })
  })

  it('keeps a pending blank-task launch on an outside click and clears the draft on success', async () => {
    let finish!: (value: ReturnType<typeof run>) => void
    vi.mocked(api.runLaunch).mockImplementation(() => new Promise((resolve) => { finish = resolve }))
    render(<LaunchHost />)
    await waitFor(() => expect(launchButton().disabled).toBe(false))
    fireEvent.click(launchButton())
    await clickOutside()
    await waitFor(() => expect(screen.queryByLabelText('Task')).toBeNull())
    resume()
    expect(launchButton().getAttribute('aria-busy')).toBe('true')
    // Read out only: Launch shows its own spinner.
    expect(screen.getByText('Launching…').className).toBe('sr-only')
    expect(api.runLaunch).toHaveBeenCalledOnce()
    await act(async () => finish(run()))
    await waitFor(() => expect(useStore.getState().launchDraft).toBeNull())
  })

  it('asks a server that keeps launches to wait, and opens the waiting launch when it has no room', async () => {
    useStore.setState({ info: { ...serverInfo, features: ['launch-wait'] } })
    vi.mocked(api.runLaunchOrWait).mockResolvedValue({
      waiting: { id: 'run-w', workspace_id: workspace.id, harness: 'claude', state: 'waiting', refusal: 'scheduler: insufficient host memory headroom', attempts: 0, passed: 0, created_at: '2026-11-27T22:00:00Z', expires_at: '2026-11-28T22:00:00Z' },
    })
    render(<LaunchHost />)
    await waitFor(() => expect(launchButton().disabled).toBe(false))
    fireEvent.click(launchButton())
    await waitFor(() => expect(api.runLaunchOrWait).toHaveBeenCalledOnce())
    expect(api.runLaunch).not.toHaveBeenCalled()
    await waitFor(() => expect(useStore.getState().route).toMatchObject({ name: 'run', params: { runId: 'run-w' } }))
    expect(useStore.getState().runs['run-w']).toBeUndefined()
    expect(useStore.getState().waitingLaunches['run-w']?.state).toBe('waiting')
  })

  it('says why a kept launch waits in the server\'s words when the server is restarting for an update', async () => {
    const refusal = 'scheduler: the server is restarting for an update, so nothing starts until it is back; try again in a minute'
    const message = vi.spyOn(toast, 'message')
    useStore.setState({ info: { ...serverInfo, features: ['launch-wait'] } })
    vi.mocked(api.runLaunchOrWait).mockResolvedValue({
      waiting: { id: 'run-w', workspace_id: workspace.id, harness: 'claude', state: 'waiting', refusal, attempts: 0, passed: 0, created_at: '2026-11-27T22:00:00Z', expires_at: '2026-11-28T22:00:00Z' },
    })
    render(<LaunchHost />)
    await waitFor(() => expect(launchButton().disabled).toBe(false))
    fireEvent.click(launchButton())
    await waitFor(() => expect(message).toHaveBeenCalledWith('The launch waits and starts by itself.', { description: refusal }))
    expect(message).not.toHaveBeenCalledWith(expect.stringContaining('no room'))
  })

  it('sends a launch whose answer was lost again under the same key, and a refused one under a new key', async () => {
    useStore.setState({ info: { ...serverInfo, features: ['launch-wait'] } })
    const keys = () => vi.mocked(api.runLaunchOrWait).mock.calls.map(([params]) => params.idempotency_key)
    vi.mocked(api.runLaunchOrWait)
      .mockRejectedValueOnce(new TypeError('Failed to fetch'))
      // The gateway's answer for a server that did not answer in time.
      .mockRejectedValueOnce(Object.assign(new Error('run.launch: server did not answer run.launch within 1m0s'), { code: -32004 }))
      .mockRejectedValueOnce(Object.assign(new Error('run.launch: workspace is being deleted'), { code: -32009 }))
      .mockRejectedValueOnce(Object.assign(new Error('run.launch: workspace is being deleted'), { code: -32009 }))
      .mockRejectedValueOnce(Object.assign(new Error('run.launch: the launch under idempotency_key "k" waited for room and ended expired: no room; use a new key to launch again'), { code: -32004 }))
      .mockRejectedValueOnce(Object.assign(new Error('run.launch: workspace is being deleted'), { code: -32009 }))
    render(<LaunchHost />)
    await waitFor(() => expect(launchButton().disabled).toBe(false))
    for (const calls of [1, 2, 3, 4, 5, 6]) {
      fireEvent.click(launchButton())
      await waitFor(() => expect(api.runLaunchOrWait).toHaveBeenCalledTimes(calls))
      await waitFor(() => expect(launchButton().disabled).toBe(false))
    }
    const [lost, timedOut, refused, anew, ended, afterEnded] = keys()
    expect(lost).toBeTruthy()
    expect(timedOut).toBe(lost)
    expect(refused).toBe(lost)
    expect(anew).not.toBe(lost)
    // A key whose launch waited and ended never launches again.
    expect(ended).not.toBe(anew)
    expect(afterEnded).not.toBe(ended)
  })

  it('keeps the task and refusal when a collapsed launch fails', async () => {
    let refuse!: (reason: Error) => void
    vi.mocked(api.runLaunch).mockImplementation(() => new Promise((_, reject) => { refuse = reject }))
    render(<LaunchHost />)
    await waitFor(() => expect(launchButton().disabled).toBe(false))
    setTask('retry this task')
    fireEvent.click(launchButton())
    await userEvent.keyboard('{Escape}')
    await waitFor(() => expect(screen.queryByLabelText('Task')).toBeNull())
    await act(async () => refuse(new Error('server refused this launch')))
    resume()
    expect((await screen.findByLabelText('Task') as HTMLTextAreaElement).value).toBe('retry this task')
    expect(screen.getByText('server refused this launch')).toBeTruthy()
    await waitFor(() => expect(launchButton().disabled).toBe(false))
  })

  it('keeps the draft repository when the sidebar changes workspace after collapse', async () => {
    useStore.setState({ workspaces: { [workspace.id]: workspace, [otherWorkspace.id]: otherWorkspace } })
    render(<LaunchHost />)
    await waitFor(() => expect(launchButton().disabled).toBe(false))
    setTask('keep this repository')
    await userEvent.keyboard('{Escape}')
    await waitFor(() => expect(screen.queryByLabelText('Task')).toBeNull())
    act(() => useStore.setState({ activeWorkspace: otherWorkspace.id }))
    resume()
    await waitFor(() => expect(launchButton().disabled).toBe(false))
    fireEvent.click(launchButton())
    await waitFor(() => expect(api.runLaunch).toHaveBeenCalledWith(expect.objectContaining({ workspace_id: workspace.id, task: 'keep this repository' })))
  })

  it('isolates recovery by server and member', async () => {
    allowDraftStorage()
    useStore.getState().setIdentityKey('server/alice')
    render(<LaunchHost />)
    await waitFor(() => expect(launchButton().disabled).toBe(false))
    setTask('Alice private draft')
    act(() => useStore.getState().setIdentityKey('other-server/alice'))
    expect((await screen.findByLabelText('Task') as HTMLTextAreaElement).value).toBe('')
    setTask('other server draft')
    act(() => useStore.getState().setIdentityKey('server/bob'))
    expect((await screen.findByLabelText('Task') as HTMLTextAreaElement).value).toBe('')
    act(() => useStore.getState().setIdentityKey('server/alice'))
    expect((await screen.findByLabelText('Task') as HTMLTextAreaElement).value).toBe('Alice private draft')
  })

  it.each([
    ['the Android app\'s', androidCaps],
    ['on a named port', { gateway: 'local', methods: ['*'], ws: [], local: ['link.status', 'link.repo'] }],
  ])('keeps a draft in memory on a gateway %s and removes its browser copy', (_, caps) => {
    const saved = draft()
    const key = 'aether.launch-draft.v1:server%2Falice'
    localStorage.setItem(key, JSON.stringify(saved))
    useStore.getState().setCapabilities(caps)
    useStore.getState().setIdentityKey('server/alice')

    expect(useStore.getState().launchDraft).toBeNull()
    expect(localStorage.getItem(key)).toBeNull()
    useStore.getState().setLaunchDraft({ ...saved, task: 'still in memory' })
    expect(useStore.getState().launchDraft?.task).toBe('still in memory')
    expect(localStorage.getItem(key)).toBeNull()
  })

  it('waits for the gateway\'s capabilities before reading a saved draft', () => {
    const saved = draft()
    const key = 'aether.launch-draft.v1:server%2Falice'
    localStorage.setItem(key, JSON.stringify(saved))
    useStore.setState({ route: { name: 'board', params: {} } })
    useStore.getState().setIdentityKey('server/alice')
    expect(useStore.getState().launchDraft).toBeNull()
    expect(useStore.getState().launchDraftError).toContain('has not answered yet')

    useStore.getState().setCapabilities({ gateway: 'local', methods: [], ws: [], local: ['link.status', 'link.repo'], fresh_port: true })

    expect(useStore.getState().launchDraft).toEqual({ ...saved, reopened: true })
    expect(useStore.getState().launchDraftError).toBeNull()
  })

  it.each([
    ['the Android app\'s', androidCaps],
    ['on a named port', { gateway: 'local', methods: ['*'], ws: [], local: ['link.status', 'link.repo'] }],
  ])('never reads a draft from browser storage once the gateway proves to be %s', (_, caps) => {
    const saved = draft()
    const key = 'aether.launch-draft.v1:server%2Falice'
    localStorage.setItem(key, JSON.stringify(saved))
    useStore.getState().setIdentityKey('server/alice')
    expect(useStore.getState().launchDraft).toBeNull()
    expect(localStorage.getItem(key)).not.toBeNull()

    useStore.getState().setCapabilities(caps)

    expect(useStore.getState().launchDraft).toBeNull()
    expect(useStore.getState().launchDraftError).toBeNull()
    expect(localStorage.getItem(key)).toBeNull()
  })

  it('reports invalid saved draft data and waits for an explicit fresh draft', async () => {
    const key = 'aether.launch-draft.v1:server%2Falice'
    localStorage.setItem(key, '{')
    allowDraftStorage()
    useStore.getState().setIdentityKey('server/alice')
    expect(useStore.getState().launchDraftError).toContain('Could not read saved launch draft')
    renderDialog()
    await openNotes()
    const alert = await screen.findByRole('alert')
    expect(alert.textContent).toContain('Could not read saved launch draft')
    expect(localStorage.getItem(key)).toBe('{')

    await userEvent.click(within(alert).getByRole('button', { name: 'Start a new draft' }))
    await waitFor(() => expect(useStore.getState().launchDraftError).toBeNull())
    await waitFor(() => expect(JSON.parse(localStorage.getItem(key) ?? 'null').version).toBe(1))
  })

  it('shows browser storage read errors without overwriting the saved draft', async () => {
    const key = 'aether.launch-draft.v1:server%2Falice'
    localStorage.setItem(key, JSON.stringify(draft()))
    const getItem = vi.spyOn(Storage.prototype, 'getItem').mockImplementation(() => { throw new Error('storage blocked') })
    allowDraftStorage()
    useStore.getState().setIdentityKey('server/alice')
    getItem.mockRestore()
    renderDialog()
    await openNotes()
    const alert = await screen.findByRole('alert')
    expect(alert.textContent).toContain('storage blocked')
    expect(JSON.parse(localStorage.getItem(key) ?? 'null').task).toBe('keep this prompt')
  })

  it('keeps typed work in memory and resumable when storage cannot be read', async () => {
    allowDraftStorage()
    localStorage.setItem('aether.launch-draft.v1:server%2Falice', '{')
    useStore.getState().setIdentityKey('server/alice')
    render(<LaunchHost />)
    setTask('keep this new task in memory')
    await waitFor(() => expect(useStore.getState().launchDraft?.task).toBe('keep this new task in memory'))

    await waitFor(() => expect(launchButton().disabled).toBe(false))
    await clickOutside()
    await waitFor(() => expect(screen.queryByLabelText('Task')).toBeNull())
    expect(collapsed()).toBe(true)
    resume()
    expect((await screen.findByLabelText('Task') as HTMLTextAreaElement).value).toBe('keep this new task in memory')
  })

  it('falls back to the active workspace when the saved workspace was deleted', async () => {
    useStore.setState({
      activeWorkspace: otherWorkspace.id,
      workspaces: { [otherWorkspace.id]: otherWorkspace },
      launchDraft: draft({ workspace: 'deleted-workspace' }),
    })
    await open()
    fireEvent.click(launchButton())
    await waitFor(() => expect(api.runLaunch).toHaveBeenCalledWith(expect.objectContaining({ workspace_id: otherWorkspace.id, task: 'keep this prompt' })))
  })

  it('replaces a saved account that is no longer accessible while keeping the prompt', async () => {
    allowDraftStorage()
    useStore.setState({ launchDraft: draft({ account: bob.id }) })
    await open()
    expect((screen.getByLabelText('Task') as HTMLTextAreaElement).value).toBe('keep this prompt')
    fireEvent.click(launchButton())
    await waitFor(() => expect(api.runLaunch).toHaveBeenCalledWith(expect.objectContaining({ workspace_id: workspace.id, task: 'keep this prompt' })))
    expect(vi.mocked(api.runLaunch).mock.calls[0]?.[0]).not.toHaveProperty('account_member_id')
  })

  it('keeps the restored account and blocks launch when the account list read fails', async () => {
    allowDraftStorage()
    vi.mocked(api.accountList).mockRejectedValueOnce(new Error('account list unavailable'))
    useStore.setState({ launchDraft: draft({ account: bob.id, task: 'keep account and task' }) })
    renderDialog()
    await openNotes()
    const alert = await screen.findByRole('alert')
    expect(alert.textContent).toContain('account list unavailable')
    expect((screen.getByLabelText('Task') as HTMLTextAreaElement).value).toBe('keep account and task')
    expect(launchButton().disabled).toBe(true)

    vi.mocked(api.accountList).mockResolvedValue({ accounts: [alice], shared_with: [] })
    await userEvent.click(within(alert).getByRole('button', { name: 'Retry account read' }))
    await waitFor(() => expect(launchButton().disabled).toBe(false))
    await userEvent.click(launchButton())
    await waitFor(() => expect(api.runLaunch).toHaveBeenCalledWith(expect.objectContaining({ task: 'keep account and task' })))
    expect(vi.mocked(api.runLaunch).mock.calls[0]?.[0]).not.toHaveProperty('account_member_id')
  })
})

describe('child runs option', () => {
  const childSwitch = () => screen.getByRole('checkbox', { name: 'Subsessions' })
  beforeEach(() => {
    useStore.setState({ capabilities: { gateway: 'remote', methods: ['*'], ws: [] } })
    vi.mocked(api.childSettings).mockResolvedValue({ enabled: true, fallback: 'ask', shared_when_missing: false, configured: true, nudge: 'show' } as never)
  })

  it('follows the member setting and sends nothing until flipped', async () => {
    await open()
    await waitFor(() => expect(childSwitch().getAttribute('aria-checked')).toBe('true'))
    fireEvent.click(launchButton())
    await waitFor(() => expect(api.runLaunch).toHaveBeenCalled())
    expect(vi.mocked(api.runLaunch).mock.calls[0]![0]).not.toHaveProperty('children')
  })

  it('sends off for this run only, and not the saved defaults', async () => {
    await open()
    await waitFor(() => expect(childSwitch().getAttribute('aria-checked')).toBe('true'))
    fireEvent.click(childSwitch())
    expect(childSwitch().getAttribute('aria-checked')).toBe('false')
    fireEvent.click(launchButton())
    await waitFor(() => expect(api.runLaunch).toHaveBeenCalled())
    expect(vi.mocked(api.runLaunch).mock.calls[0]![0]).toMatchObject({ children: 'off' })
    for (const [params] of vi.mocked(api.launchDefaultsSet).mock.calls) expect(JSON.stringify(params)).not.toContain('children')
  })

  it('offers the subsession agents while subsessions are on for the launch', async () => {
    useChildSettings.setState({ settings: null, error: null })
    vi.mocked(api.childSettings).mockResolvedValue({ enabled: true, off: [{ harness: 'codex' }], choices: [
      { account_member_id: alice.id, account_name: 'Alice', harness: 'claude', display_name: 'Claude Code', status: 'ready' },
      { account_member_id: alice.id, account_name: 'Alice', harness: 'codex', display_name: 'Codex', status: 'ready' },
    ] })
    await open()
    const agents = await screen.findByRole('button', { name: 'Subsession agents: 1 off' })
    // A compact cluster: the agents that are on, and no chevron to crowd the line.
    expect(agents.querySelectorAll('[data-slot=agent-glyph]').length).toBe(1)
    expect(agents.querySelector('.lucide-chevron-down')).toBeNull()
    fireEvent.click(childSwitch())
    expect(screen.queryByRole('button', { name: /^Subsession agents/ })).toBeNull()
  })

  it('sums up many subsession agents as two logos, a count and a warning, beside the word Limits', async () => {
    useChildSettings.setState({ settings: null, error: null })
    useStore.setState({ capabilities: { gateway: 'remote', methods: ['*'], ws: [] } })
    vi.mocked(api.childSettings).mockResolvedValue({ enabled: true, choices: ['claude', 'codex', 'gemini', 'pi'].map((harness) => (
      { account_member_id: alice.id, account_name: 'Alice', harness, status: harness === 'pi' ? 'not-signed-in' : 'ready' }
    )) })
    await open()
    const agents = await screen.findByRole('button', { name: 'Subsession agents: All on, 1 needs attention' })
    expect(agents.querySelectorAll('[data-slot=agent-glyph]')).toHaveLength(2)
    // The logos with "+2", then the count a shorter line shows in their place, then the warning.
    expect([...agents.children].map((child) => child.textContent)).toEqual(['+2', '4', ''])
    expect(agents.querySelector('.lucide-triangle-alert')).not.toBeNull()
    expect(screen.getByRole('button', { name: 'Session limits: Default' }).textContent).toBe('Limits')
  })

  it('is off and disabled for a Background run, and the notes say why', async () => {
    await open()
    await waitFor(() => expect(childSwitch().getAttribute('aria-checked')).toBe('true'))
    await pickMode('Background')
    expect(childSwitch().getAttribute('aria-checked')).toBe('false')
    expect((childSwitch() as HTMLButtonElement).disabled).toBe(true)
    await openNotes()
    expect(screen.getByText('Background sessions cannot start subsessions.', { selector: '[role=status] p' })).toBeDefined()
  })

  it('shows a setting that could not be read as a note with its error, and reads it again on Retry', async () => {
    useChildSettings.setState({ settings: null, error: null })
    vi.mocked(api.childSettings).mockRejectedValueOnce(new Error('child.settings: database is locked'))
    await open()
    await openNotes()
    const note = (await screen.findByText('Your subsessions setting could not be read.')).closest<HTMLElement>('[role=alert]')!
    expect(note.textContent).toContain('database is locked')
    await userEvent.click(within(note).getByRole('button', { name: 'Retry subsessions read' }))
    await waitFor(() => expect(childSwitch().getAttribute('aria-checked')).toBe('true'))
    expect(screen.queryByText('Your subsessions setting could not be read.')).toBeNull()
  })
})

describe('new run', () => {
  beforeEach(() => {
    useStore.setState({ capabilities: { gateway: 'remote', methods: ['run.launch', 'agent.list', 'account.list'], ws: [] } })
  })

  it('marks the task required for a Background session', async () => {
    await open()
    const task = () => screen.getByLabelText('Task') as HTMLTextAreaElement
    expect(task().required).toBe(false)
    await pickMode('Background')
    expect(task().required).toBe(true)
  })

  it('says a pasted image waits for the message box, which a Background session never has', async () => {
    const info = vi.spyOn(toast, 'info')
    await open()
    const pasteImage = () => fireEvent.paste(screen.getByLabelText('Task'), { clipboardData: { files: [new File(['png'], 'shot.png', { type: 'image/png' })], items: [], getData: () => '' } })
    pasteImage()
    expect(info).toHaveBeenLastCalledWith("The task takes text only. Paste images into the session's message box once it starts.")
    await pickMode('Background')
    pasteImage()
    expect(info).toHaveBeenLastCalledWith('A Background session cannot take images: its task is text only and it takes no input after it starts.')
  })

  it('returns focus to what opened the page after Esc', async () => {
    useStore.setState({ route: { name: 'board', params: {} } })
    render(<><button type="button">Board</button><LaunchHost /></>)
    const before = screen.getByRole('button', { name: 'Board' })
    before.focus()
    act(() => useStore.getState().openLaunch())
    await waitFor(() => expect(launchButton().disabled).toBe(false))
    expect(document.activeElement).toBe(screen.getByLabelText('Task'))

    await userEvent.keyboard('{Escape}')

    expect(useStore.getState().route.name).toBe('board')
    await waitFor(() => expect(document.activeElement).toBe(before))
  })

  it.each([
    ['Cancel', ''],
    ['Close', 'keep this as a closed draft'],
    ['Delete draft', 'drop this draft'],
  ])('returns focus to what opened the page after %s, which ends the form', async (action, task) => {
    if (action === 'Delete draft') useStore.setState({ launchDraft: draft({ task, reopened: true }) })
    useStore.setState({ route: { name: 'board', params: {} } })
    render(<><button type="button">Board</button><LaunchHost /></>)
    const before = screen.getByRole('button', { name: 'Board' })
    before.focus()
    act(() => useStore.getState().openLaunch())
    await waitFor(() => expect(launchButton().disabled).toBe(false))
    if (action === 'Close') setTask(task)

    await userEvent.click(screen.getByRole('button', { name: action }))

    expect(useStore.getState().route.name).toBe('board')
    expect(screen.queryByLabelText('Task')).toBeNull()
    await waitFor(() => expect(document.activeElement).toBe(before))
  })

  it('returns focus after Esc to the Resume draft row that opened the page, which comes back as a new button', async () => {
    useStore.setState({ route: { name: 'board', params: {} }, launchDraft: draft() })
    render(<><ResumeDraftButton /><LaunchHost /></>)
    screen.getByRole('button', { name: 'Resume new session draft' }).focus()
    await userEvent.keyboard('{Enter}')
    await waitFor(() => expect(launchButton().disabled).toBe(false))

    await userEvent.keyboard('{Escape}')

    expect(useStore.getState().route.name).toBe('board')
    await waitFor(() => expect(document.activeElement).toBe(screen.getByRole('button', { name: 'Resume new session draft' })))
  })

  it('keeps Launch off with a reason while its workspace no longer exists, and keeps the task', async () => {
    await open()
    setTask('keep me')
    act(() => useStore.setState({ workspaces: {} }))
    expect(screen.getByRole('alert').textContent).toContain('This workspace no longer exists.')
    expect(launchButton().disabled).toBe(true)
    expect((screen.getByLabelText('Task') as HTMLTextAreaElement).value).toBe('keep me')
  })

  it('allows an own-account launch on servers without account.list', async () => {
    useStore.setState({
      capabilities: { gateway: 'remote', methods: ['run.launch', 'agent.list'], ws: [] },
      launchDraft: draft({ account: bob.id, task: 'legacy server task' }),
    })
    await open()
    expect(api.accountList).not.toHaveBeenCalled()
    expect((screen.getByLabelText('Task') as HTMLTextAreaElement).value).toBe('legacy server task')
    fireEvent.click(launchButton())
    await waitFor(() => expect(api.runLaunch).toHaveBeenCalledWith(expect.objectContaining({ task: 'legacy server task' })))
    expect(vi.mocked(api.runLaunch).mock.calls[0]?.[0]).not.toHaveProperty('account_member_id')
  })

  it('lists only installed agents with their login state, and sends Install more agents to Agents', async () => {
    vi.mocked(api.agentList).mockResolvedValue([
      claude(),
      agentInfo({ name: 'codex', display_name: 'Codex', login_found: false }),
      agentInfo({ name: 'pi', display_name: 'Pi', installed: false }),
    ])
    await open()
    // The server-defined agent stays in the list, out of the rail's one-press reach.
    expect(within(agentRail()).getAllByRole('radio').map((radio) => radio.getAttribute('aria-label'))).toEqual(['Claude Code', 'Codex'])

    const list = await openSelect(agentSelect())
    expect(within(list).getAllByRole('option').map((option) => option.textContent)).toEqual(['Claude CodeReady', 'CodexSign in after launch', 'customServer-defined', 'Install more agents…'])
    expect(within(list).getByRole('option', { name: 'custom' }).getAttribute('aria-disabled')).toBeNull()

    const install = within(list).getByRole('option', { name: 'Install more agents…' })
    install.focus()
    fireEvent.keyDown(install, { key: 'Enter' })
    expect(useStore.getState().route.name).toBe('agents')
  })

  it('keeps the agent rail\'s count at every width, though one logo draws wider than the rest', async () => {
    vi.mocked(api.agentList).mockResolvedValue([claude(), ...[['codex', 'Codex'], ['omp', 'oh-my-pi'], ['pi', 'pi'], ['gemini', 'Gemini CLI'], ['opencode', 'OpenCode']]
      .map(([name, display_name]) => agentInfo({ name, display_name }))])
    // A layout where what the rail draws moves More: a logo segment is 29px, Gemini CLI's image 30px, the chosen
    // segment adds a 40px name, and More is 30px. A count read from what is drawn never settles in it.
    const segment = (radio: Element) => (radio.querySelector('img') ? 30 : 29) + (radio.getAttribute('aria-checked') === 'true' ? 40 : 0)
    const rect = (width: number, right = width) => ({ width, right, left: right - width, top: 0, bottom: 0, height: 0, x: right - width, y: 0 }) as DOMRect
    const railIn = (el: Element | null) => el?.querySelector(':scope > [role=radiogroup][aria-label="Agent"]')
    let room = 0
    const rects = vi.spyOn(Element.prototype, 'getBoundingClientRect').mockImplementation(function (this: Element) {
      const rail = railIn(this.parentElement)
      if (railIn(this)) return rect(room)
      if (rail && this === this.parentElement!.lastElementChild) return rect(30, [...rail.querySelectorAll('[role=radio]')].reduce((sum, radio) => sum + segment(radio), 30))
      if (this.matches('[data-slot=agent-glyph]')) return rect(this.tagName === 'IMG' ? 30 : 29)
      return rect(this.parentElement?.classList.contains('invisible') ? 40 : 0)
    })
    const offset = vi.spyOn(HTMLElement.prototype, 'offsetWidth', 'get').mockImplementation(function (this: HTMLElement) { return this.getAttribute('role') === 'radio' ? segment(this) : 0 })
    const observers = new Set<{ callback: ResizeObserverCallback; targets: Element[] }>()
    const realObserver = globalThis.ResizeObserver
    globalThis.ResizeObserver = class {
      targets: Element[] = []
      constructor(readonly callback: ResizeObserverCallback) {}
      observe(target: Element) { this.targets.push(target); observers.add(this) }
      unobserve() {}
      disconnect() { observers.delete(this) }
    } as unknown as typeof ResizeObserver
    const deliver = () => {
      act(() => observers.forEach((observer) => observer.targets.some(railIn) && observer.callback([], observer as unknown as ResizeObserver)))
      return within(agentRail()).getAllByRole('radio').length
    }
    try {
      room = 260
      await open()
      // Every width here is whole, so whole steps land in each pixel-wide window where one more logo would just fit.
      for (; room >= 120; room--) {
        const count = deliver()
        expect(deliver(), `${room}px`).toBe(count)
      }
    } finally {
      rects.mockRestore()
      offset.mockRestore()
      globalThis.ResizeObserver = realObserver
    }
  })

  it('ends the phone Agent list with Install more agents, which sends the person to Agents', async () => {
    atViewport(390, { pointer: 'coarse' })
    await open()

    const list = await openSelect(agentSelect())
    expect(within(list).getAllByRole('option').map((option) => option.textContent)).toEqual(['Claude CodeReady', 'customServer-defined', 'Install more agents…'])

    const install = within(list).getByRole('option', { name: 'Install more agents…' })
    install.focus()
    fireEvent.keyDown(install, { key: 'Enter' })
    expect(useStore.getState().route.name).toBe('agents')
  })

  it('says a signed-out agent is signed out, and shows the problem, without refusing the launch', async () => {
    vi.mocked(api.agentList).mockResolvedValue([claude({ login_problem: signedOut, login_blocks_launch: true })])
    await open()

    expect(screen.queryByRole('combobox', { name: 'Account' })).toBeNull()
    await openNotes()
    const note = screen.getByText('Claude Code is signed out').closest('[role="status"]')!
    expect(note.textContent).toContain(signedOut)
    expect(note.textContent).toContain('Until you sign in again, a launch on your default login is refused, unless a workspace variable signs the agent in.')
    expect(launchButton().disabled).toBe(false)
    expect(await agentHint()).toBe(`Claude Code\n${signedOut}`)
  })

  it('refuses limits the server has not confirmed it supports', async () => {
    useStore.setState({ capabilities: { gateway: 'remote', methods: ['*'], ws: [] } })
    vi.mocked(api.serverRunLimits).mockRejectedValue(new Error('server.run_limits: method not found'))
    await open()
    await userEvent.click(screen.getByRole('button', { name: /Session limits/ }))
    await userEvent.type(screen.getByLabelText('Processes'), '256')
    await userEvent.type(screen.getByLabelText('Task'), 'write the changelog')
    await userEvent.click(launchButton())
    expect((await screen.findByRole('alert')).textContent).toContain('server.run_limits: method not found')
    expect(api.runLaunch).not.toHaveBeenCalled()
    vi.mocked(api.serverRunLimits).mockResolvedValue({ limits: {}, default: { cpus: 8, memory_bytes: 8 * 2 ** 30, pids: 4096 }, effective: { cpus: 8, memory_bytes: 8 * 2 ** 30, pids: 4096 } })
  })

  it('sends the run limits the launcher fills in, and nothing when none are', async () => {
    useStore.setState({ capabilities: { gateway: 'remote', methods: ['*'], ws: [] } })
    await open()
    await userEvent.click(screen.getByRole('button', { name: /Session limits/ }))
    expect((screen.getByLabelText('Memory (GiB)') as HTMLInputElement).placeholder).toBe('8')
    await userEvent.type(screen.getByLabelText('Memory (GiB)'), '1.5')
    await userEvent.type(screen.getByLabelText('Processes'), '256')
    await userEvent.type(screen.getByLabelText('Task'), 'write the changelog')
    await userEvent.click(launchButton())
    await waitFor(() => expect(api.runLaunch).toHaveBeenCalledWith(expect.objectContaining({ limits: { memory_bytes: 1.5 * 2 ** 30, pids: 256 } })))
  })

  it('continues the default branch in isolation without sending a new name or reading the list', async () => {
    useStore.setState({ info: { ...serverInfo, features: ['branch-start'] }, runs: runRecords(run({ working_branch: 'main' })) })
    await open()
    fireEvent.change(screen.getByLabelText('New branch name'), { target: { value: 'private/topic' } })
    fireEvent.click(screen.getByRole('radio', { name: 'Continue' }))
    expect(screen.queryByLabelText('New branch name')).toBeNull()
    await openNotes()
    expect(screen.getByText('Another live session uses this branch.').closest('[role=status]')!.textContent).toContain('No automatic push.')
    expect(api.workspaceBranches).not.toHaveBeenCalled()
    fireEvent.click(launchButton())
    await waitFor(() => expect(api.runLaunch).toHaveBeenCalledWith(expect.objectContaining({ from_branch: 'main', continue_branch: true })))
    expect(vi.mocked(api.runLaunch).mock.calls[0]![0]).not.toHaveProperty('branch')
  })

  it.each(['main', 'release'])('shows the adopted default and keeps an explicit new branch from %s', async (name) => {
    useStore.setState({ info: { ...serverInfo, features: ['branch-start'] } })
    vi.mocked(api.workspaceMirrorStatus).mockResolvedValueOnce({ enabled: true, branch: 'release' })
    vi.mocked(api.workspaceBranches).mockResolvedValueOnce({ branches: [{ name: 'release' }, { name: 'main' }] })
    await open()
    await userEvent.click(await screen.findByRole('button', { name: 'Starting point: from release' }))
    const original = await screen.findByRole('option', { name: 'main' })
    const adopted = screen.getByRole('option', { name: 'release Default' })
    await userEvent.click(name === 'main' ? original : adopted)
    fireEvent.click(launchButton())
    await waitFor(() => expect(api.runLaunch).toHaveBeenCalledWith(expect.objectContaining({ from_branch: name })))
    expect(vi.mocked(api.runLaunch).mock.calls[0]![0]).not.toHaveProperty('continue_branch')
  })

  it('keeps a paged workspace branch distinct from the mirrored name when retrying a waiting launch', async () => {
    useStore.setState({ info: { ...serverInfo, features: ['branch-start', 'launch-wait'] } })
    vi.mocked(api.workspaceBranches)
      .mockResolvedValueOnce({ branches: [{ name: 'release' }], next_page: 2 })
      .mockResolvedValueOnce({ branches: [{ name: 'release', workspace: true }] })
    vi.mocked(api.runLaunchOrWait).mockRejectedValueOnce(new TypeError('Lost reply')).mockResolvedValueOnce({ run: run() })
    await open()
    await userEvent.click(screen.getByRole('button', { name: 'Starting point: from main' }))
    await userEvent.click(await screen.findByRole('option', { name: 'Load more' }))
    const option = await screen.findByRole('option', { name: 'release Workspace' })
    expect(screen.getByRole('option', { name: 'release Source' })).toBeTruthy()
    await userEvent.click(option)
    fireEvent.change(screen.getByLabelText('New branch name'), { target: { value: ' fix/topic ' } })
    fireEvent.click(launchButton())
    await screen.findByText(/Lost reply/)
    fireEvent.click(launchButton())
    await waitFor(() => expect(api.runLaunchOrWait).toHaveBeenCalledTimes(2))
    const [first, retry] = vi.mocked(api.runLaunchOrWait).mock.calls
    expect(first![0]).toMatchObject({ from_workspace: true, from_branch: 'release', branch: 'fix/topic' })
    expect(first![0]).not.toHaveProperty('continue_branch')
    expect(retry).toEqual(first)
  })

  it('restores a fork PR on a phone and retries against the reviewed repository without reopening search', async () => {
    atViewport(390, { pointer: 'coarse' })
    useStore.setState({ info: { ...serverInfo, features: ['branch-start', 'launch-wait'] }, identityKey: 'branch-start-test', launchDraft: draft({ branch: 'my-topic' }) })
    vi.mocked(api.runLaunchOrWait).mockRejectedValueOnce(new TypeError('Lost reply')).mockResolvedValueOnce({ run: run() })
    allowDraftStorage()
    vi.mocked(api.workspaceBranches).mockImplementation(async (_, query) => ({
      branches: [], pull_requests: query === '#42' ? [{ number: 42, title: 'Fix docs', repository: 'team/project', head_repository: 'dev/project', head_branch: 'topic', base_branch: 'release' }] : [],
    }))
    await open()
    await userEvent.click(screen.getByRole('button', { name: 'Starting point: from main' }))
    const input = await screen.findByLabelText('Search branches and pull requests')
    await userEvent.type(input, '#42')
    await screen.findByRole('option', { name: /#42 Fix docs/ })
    await userEvent.keyboard('{Enter}')
    const saved = readLaunchDraft('branch-start-test').draft
    expect(saved?.start).toMatchObject({ number: 42, head_repository: 'dev/project', base_branch: 'release' })
    cleanup()
    vi.mocked(api.workspaceBranches).mockClear()
    useStore.setState({ launchDraft: saved })
    await open()
    expect(screen.getByRole('button', { name: 'Starting point: Continue #42 dev/project:topic → team/project:release' })).toBeTruthy()
    expect(api.workspaceBranches).not.toHaveBeenCalled()
    fireEvent.click(launchButton())
    await screen.findByText(/Lost reply/)
    fireEvent.click(launchButton())
    await waitFor(() => expect(api.runLaunchOrWait).toHaveBeenCalledTimes(2))
    const [first, retry] = vi.mocked(api.runLaunchOrWait).mock.calls
    expect(first![0]).toMatchObject({ pull_request: 42, pull_request_repository: 'team/project' })
    for (const key of ['branch', 'from_branch', 'from_workspace', 'continue_branch', 'head_branch', 'base_branch', 'title']) expect(first![0]).not.toHaveProperty(key)
    expect(retry).toEqual(first)
  })

  it('opens a draft that continues a branch and names the start in its row', async () => {
    useStore.setState({ info: { ...serverInfo, features: ['branch-start'] }, launchDraft: draft({ start: { name: 'orders', continue: true } }) })
    await open({ options: false })

    expect(screen.getByRole('radio', { name: 'Continue' }).getAttribute('aria-checked')).toBe('true')
    expect(screen.queryByLabelText('New branch name')).toBeNull()
    await openNotes()
    expect(screen.getByText('Separate checkout. No automatic push.')).toBeDefined()
    expect(screen.getByRole('button', { name: /Starting point: on orders/ })).toBeDefined()
  })

  it('requires a fresh selection for a PR draft missing its repository', async () => {
    useStore.setState({ info: { ...serverInfo, features: ['branch-start'] }, launchDraft: draft({ start: { number: 42 } }) })
    await open()
    fireEvent.click(launchButton())
    expect((await screen.findByRole('alert')).textContent).toContain('Choose the pull request again')
    expect(api.runLaunch).not.toHaveBeenCalled()
  })

  it('accepts an exact branch after a lookup failure and clears it when the workspace changes', async () => {
    useStore.setState({ info: { ...serverInfo, features: ['branch-start'] }, workspaces: { [workspace.id]: workspace, [otherWorkspace.id]: otherWorkspace } })
    vi.mocked(api.workspaceBranches).mockRejectedValue(new Error('Upstream unavailable'))
    await open()
    await userEvent.click(screen.getByRole('button', { name: 'Starting point: from main' }))
    await userEvent.type(await screen.findByLabelText('Search branches and pull requests'), 'exact/Topic')
    await screen.findByText('Upstream unavailable')
    await userEvent.click(screen.getByRole('option', { name: 'Use branch “exact/Topic”' }))
    expect(useStore.getState().launchDraft?.start).toMatchObject({ name: 'exact/Topic' })
    act(() => useStore.setState({ activeWorkspace: otherWorkspace.id }))
    fireEvent.click(launchButton())
    await waitFor(() => expect(api.runLaunch).toHaveBeenCalledWith(expect.objectContaining({ workspace_id: otherWorkspace.id })))
    expect(vi.mocked(api.runLaunch).mock.calls[0]![0]).not.toHaveProperty('from_branch')
  })

  it('sends a typed branch name trimmed, none while blank, and shows the server refusing it', async () => {
    await open()
    expect(screen.queryByRole('button', { name: /^Starting point:/ })).toBeNull()
    const field = screen.getByLabelText('New branch name') as HTMLInputElement
    expect(field.placeholder).toBe('auto-named')
    expect(document.getElementById('launch-branch-help')?.textContent).toBe('The agent will name a new branch off main.')
    fireEvent.change(screen.getByLabelText('Task'), { target: { value: 'fix the login redirect' } })
    await userEvent.type(field, '   ')
    await userEvent.click(launchButton())
    await waitFor(() => expect(api.runLaunch).toHaveBeenCalledTimes(1))
    expect(vi.mocked(api.runLaunch).mock.calls[0]![0]).not.toHaveProperty('branch')
    useStore.setState({ route: { name: 'launch', params: {} } })
    cleanup()
    const refusal = 'cannot name the branch "main": it is a protected branch name. Choose another name.'
    vi.mocked(api.runLaunch).mockRejectedValueOnce(new Error(refusal))
    await open()
    fireEvent.change(screen.getByLabelText('Task'), { target: { value: 'fix the login redirect' } })
    await userEvent.type(screen.getByLabelText('New branch name'), ' main ')
    await userEvent.click(launchButton())
    await waitFor(() => expect(api.runLaunch).toHaveBeenLastCalledWith(expect.objectContaining({ branch: 'main' })))
    expect((await screen.findByRole('alert')).textContent).toContain(refusal)
    await waitFor(() => expect(useStore.getState().launchDraft?.branch).toBe(' main '))
  })

  it('marks and focuses the branch name field when the refusal data names it, and clears the mark once the field is edited', async () => {
    const refusal = 'cannot name the branch "main": it is a protected branch name. Choose another name.'
    vi.mocked(api.runLaunch)
      .mockRejectedValueOnce(Object.assign(new Error(refusal), { code: -32602 }))
      .mockRejectedValueOnce(Object.assign(new Error(refusal), { code: -32602, data: { reason: 'invalid_branch_name', field: 'branch' } }))
    await open()
    const field = screen.getByLabelText('New branch name')
    fireEvent.change(screen.getByLabelText('Task'), { target: { value: 'fix the login redirect' } })
    await userEvent.type(field, 'main')
    await userEvent.click(launchButton())
    expect((await screen.findByRole('alert')).textContent).toContain(refusal)
    expect(field.getAttribute('aria-invalid')).toBeNull()
    expect(document.activeElement).toBe(launchButton())
    await userEvent.click(launchButton())
    await waitFor(() => expect(field.getAttribute('aria-invalid')).toBe('true'))
    expect(document.activeElement).toBe(field)
    expect(screen.getByRole('alert').textContent).toContain(refusal)
    await userEvent.type(field, '-2')
    expect(field.getAttribute('aria-invalid')).toBeNull()
  })

  it('closes the notes a refused branch name opened on the first Escape from the field, and leaves on the next', async () => {
    vi.mocked(api.runLaunch).mockRejectedValueOnce(Object.assign(new Error('"bad..branch" is not a valid branch name.'), { code: -32602, data: { reason: 'invalid_branch_name', field: 'branch' } }))
    render(<LaunchHost />)
    await waitFor(() => expect(launchButton().disabled).toBe(false))
    const field = screen.getByLabelText('New branch name') as HTMLInputElement
    setTask('fix the login redirect')
    await userEvent.type(field, 'bad..branch')
    await userEvent.click(launchButton())
    await waitFor(() => expect(document.activeElement).toBe(field))
    const notes = screen.getByRole('button', { name: /^Notes: / })
    expect(notes.getAttribute('aria-expanded')).toBe('true')
    await userEvent.keyboard('{Escape}')
    expect(notes.getAttribute('aria-expanded')).toBe('false')
    expect(useStore.getState().route.name).toBe('launch')
    expect(document.activeElement).toBe(field)
    expect(field.value).toBe('bad..branch')
    await userEvent.keyboard('{Escape}')
    expect(useStore.getState().route.name).toBe('board')
    expect(useStore.getState().launchDraft).toMatchObject({ task: 'fix the login redirect', branch: 'bad..branch' })
  })

  it.each([
    ['the Session limits form', /^Session limits/, 'CPUs', '2', { limits: { cpus: 2 } }],
    ['the branch name field', null, 'New branch name', 'fix/topic', { branch: 'fix/topic' }],
  ] as const)('launches with Ctrl+Enter inside %s', async (_, opener, label, value, expected) => {
    useStore.setState({ capabilities: { gateway: 'remote', methods: ['*'], ws: [] }, info: { ...serverInfo, features: ['launch-limits'] } })
    await open()
    await userEvent.type(screen.getByLabelText('Task'), 'write the changelog')
    if (opener) await userEvent.click(screen.getByRole('button', { name: opener }))
    await userEvent.type(screen.getByLabelText(label), value)
    await userEvent.keyboard('{Control>}{Enter}{/Control}')
    await waitFor(() => expect(api.runLaunch).toHaveBeenCalledWith(expect.objectContaining(expected)))
  })

  it('tells a member which typed limits are above the server limit, and still launches with them', async () => {
    useStore.setState({ capabilities: { gateway: 'remote', methods: ['*'], ws: [] }, info: { ...serverInfo, features: ['launch-limits'], member: { ...alice, role: 'collaborator' } } })
    await open()
    await userEvent.click(screen.getByRole('button', { name: /Session limits/ }))
    expect(screen.getByText('Up to the server limit, shown in grey. Empty fields use it.')).toBeTruthy()
    await userEvent.type(screen.getByLabelText('CPUs'), '64')
    await userEvent.type(screen.getByLabelText('Memory (GiB)'), '32')
    await userEvent.type(screen.getByLabelText('Processes'), '256')
    expect(screen.getByText('This session gets 8 CPUs, not 64; 8 GiB memory, not 32: that is the server limit. A super admin can raise it in Settings > Server > Session limits.')).toBeTruthy()
    expect(screen.getByRole('button', { name: /Session limits/ }).textContent).toContain('8 CPUs, 8 GiB memory, 256 processes')
    await userEvent.type(screen.getByLabelText('Task'), 'write the changelog')
    await userEvent.click(launchButton())
    await waitFor(() => expect(api.runLaunch).toHaveBeenCalledWith(expect.objectContaining({ limits: { cpus: 64, memory_bytes: 32 * 2 ** 30, pids: 256 } })))
  })

  it('tells a super admin they may go above the server limit', async () => {
    useStore.setState({ capabilities: { gateway: 'remote', methods: ['*'], ws: [] }, info: { ...serverInfo, features: ['launch-limits'] } })
    await open()
    await userEvent.click(screen.getByRole('button', { name: /Session limits/ }))
    await userEvent.type(screen.getByLabelText('CPUs'), '64')
    expect(screen.getByText('Empty fields use the server limit, shown in grey. As a super admin you may go above it.')).toBeTruthy()
    expect(screen.queryByText(/that is the server limit/)).toBeNull()
  })

  it('says what the session was given when the server lowered its limits', async () => {
    useStore.setState({ info: { ...serverInfo, features: ['launch-wait'] } })
    const success = vi.spyOn(toast, 'success')
    const note = vi.spyOn(toast, 'message')
    vi.mocked(api.runLaunchOrWait)
      .mockResolvedValueOnce({ run: run(), limits: { cpus: 8, pids: 256 }, limits_asked: { cpus: 64, pids: 256 } })
      .mockResolvedValueOnce({
        waiting: { id: 'run-w', workspace_id: workspace.id, harness: 'claude', state: 'waiting', refusal: 'scheduler: insufficient host memory headroom', attempts: 0, passed: 0, created_at: '2026-11-27T22:00:00Z', expires_at: '2026-11-28T22:00:00Z' },
        limits: { memory_bytes: 8 * 2 ** 30 },
        limits_asked: { memory_bytes: 32 * 2 ** 30 },
      })
    await open()
    fireEvent.click(launchButton())
    await waitFor(() => expect(success).toHaveBeenCalledWith('Session launched within the server limit: 8 CPUs, not 64.'))
    useStore.setState({ route: { name: 'launch', params: {} } })
    cleanup()
    await open()
    fireEvent.click(launchButton())
    await waitFor(() => expect(note).toHaveBeenCalledWith('The launch waits and starts by itself, within the server limit: 8 GiB memory, not 32.', { description: 'scheduler: insufficient host memory headroom' }))
  })

  const url = 'https://linear.app/acme/issue/ENG-123'
  const eng123 = { identifier: 'ENG-123', url }
  const eng9 = { identifier: 'ENG-9', url: 'https://linear.app/acme/issue/ENG-9' }

  it('says how long shared text is and that nothing runs until Launch', async () => {
    useStore.getState().openLaunchWithTask('hi')
    await open()
    const notice = screen.getByText('Shared from another app: review it before launching').closest('[role="status"]')!
    expect(notice.textContent).toContain('2 characters, 1 line. Nothing runs until you choose Launch.')
  })

  it('launches from a Linear issue with its URL passed explicitly and no shared-text notice', async () => {
    useStore.getState().openLaunchWithTask('ENG-123 Fix rounding', eng123)
    await open()
    expect((screen.getByLabelText('Task') as HTMLTextAreaElement).value).toBe('ENG-123 Fix rounding')
    expect(screen.queryByText(/Shared from another app/)).toBeNull()
    expect(screen.getByText(/will be linked/)).toBeTruthy()
    fireEvent.click(launchButton())

    await waitFor(() => expect(api.runLaunch).toHaveBeenCalledWith(expect.objectContaining({ task: 'ENG-123 Fix rounding', linear_issue_url: url })))
  })

  it('sends no Linear link and no URL in the task once the member unlinks the issue', async () => {
    useStore.getState().openLaunchWithTask('ENG-123 Fix rounding', eng123)
    await open()
    fireEvent.click(screen.getByRole('button', { name: 'Unlink ENG-123' }))
    expect(screen.queryByText(/will be linked/)).toBeNull()
    fireEvent.click(launchButton())

    await waitFor(() => expect(api.runLaunch).toHaveBeenCalled())
    const sent = vi.mocked(api.runLaunch).mock.calls[0]![0]
    expect(sent).not.toHaveProperty('linear_issue_url')
    expect(sent.task).not.toContain('linear.app')
  })

  it('offers the same issue again, instead of launching unlinked, when Start session is pressed after Unlink', async () => {
    useStore.getState().openLaunchWithTask('ENG-123 Fix rounding', eng123)
    await open()
    fireEvent.click(screen.getByRole('button', { name: 'Unlink ENG-123' }))
    expect(screen.queryByRole('button', { name: 'Use ENG-123 instead' })).toBeNull()
    act(() => useStore.getState().openLaunchWithTask('ENG-123 Fix rounding', { ...eng123 }))

    fireEvent.click(await screen.findByRole('button', { name: 'Use ENG-123 instead' }))

    expect(screen.getByText(/will be linked/).textContent).toContain('ENG-123')
    expect(screen.queryByRole('button', { name: 'Use ENG-123 instead' })).toBeNull()
    fireEvent.click(launchButton())
    await waitFor(() => expect(api.runLaunch).toHaveBeenCalledWith(expect.objectContaining({ linear_issue_url: url })))
  })

  it('shows a link to the issue in the chip and a secondary Use button', async () => {
    useStore.setState({ launchDraft: draft({ task: 'old draft' }) })
    useStore.getState().openLaunchWithTask('ENG-9 Other', eng9)
    await open()

    expect(screen.getByRole('button', { name: 'Use ENG-9 instead' }).className).not.toContain('bg-action')
  })

  it('links the chip identifier to Linear', async () => {
    useStore.getState().openLaunchWithTask('ENG-123 Fix rounding', eng123)
    await open()

    expect(screen.getByRole('link', { name: 'ENG-123' }).getAttribute('href')).toBe(url)
  })

  it('saves the linked issue in the draft', async () => {
    useStore.getState().openLaunchWithTask('ENG-123 Fix rounding', eng123)
    await open()
    await waitFor(() => expect(useStore.getState().launchDraft?.linear).toEqual(eng123))
    fireEvent.click(screen.getByRole('button', { name: 'Unlink ENG-123' }))
    await waitFor(() => expect(useStore.getState().launchDraft?.linear).toBeUndefined())
  })

  it('does not re-offer the issue a restored draft is already linked to after Unlink', async () => {
    useStore.setState({ launchDraft: draft({ task: 'ENG-123 Fix rounding', linear: eng123 }) })
    useStore.getState().openLaunchWithTask('ENG-123 Fix rounding', { ...eng123 })
    await open()
    expect(screen.queryByRole('button', { name: 'Use ENG-123 instead' })).toBeNull()
    fireEvent.click(screen.getByRole('button', { name: 'Unlink ENG-123' }))

    expect(screen.queryByText(/will be linked/)).toBeNull()
    expect(screen.queryByRole('button', { name: 'Use ENG-123 instead' })).toBeNull()
  })

  it('restores a draft with its link chip and keeps it when another issue is picked', async () => {
    useStore.setState({ launchDraft: draft({ task: 'ENG-123 Fix rounding', linear: eng123 }) })
    useStore.getState().openLaunchWithTask('ENG-9 Other', eng9)
    await open()
    expect(screen.getByText(/will be linked/).textContent).toContain('ENG-123')
    expect(screen.getByText('Your unfinished ENG-123 draft was kept.').closest('[role="status"]')!.textContent).toContain('ENG-9 was not loaded.')
    expect((screen.getByLabelText('Task') as HTMLTextAreaElement).value).toBe('ENG-123 Fix rounding')
    fireEvent.click(launchButton())

    await waitFor(() => expect(api.runLaunch).toHaveBeenCalledWith(expect.objectContaining({ task: 'ENG-123 Fix rounding', linear_issue_url: url })))
  })

  it('names a link-less draft "session" and replaces its task and link on Use instead', async () => {
    useStore.setState({ launchDraft: draft({ task: 'old draft' }) })
    useStore.getState().openLaunchWithTask('ENG-9 Other', eng9)
    await open()
    expect(screen.queryByText(/will be linked/)).toBeNull()
    expect(screen.getByText('Your unfinished session draft was kept.').closest('[role="status"]')).not.toBeNull()
    fireEvent.click(screen.getByRole('button', { name: 'Use ENG-9 instead' }))
    expect((screen.getByLabelText('Task') as HTMLTextAreaElement).value).toBe('ENG-9 Other')
    expect(screen.getByText(/will be linked/).textContent).toContain('ENG-9')
    expect(screen.queryByRole('button', { name: /Use ENG-9 instead/ })).toBeNull()
    fireEvent.click(launchButton())

    await waitFor(() => expect(api.runLaunch).toHaveBeenCalledWith(expect.objectContaining({ task: 'ENG-9 Other', linear_issue_url: eng9.url })))
  })

  it('offers the issue picked while a collapsed draft is already mounted, and keeps the draft meanwhile', async () => {
    useStore.setState({ launchDraft: draft({ task: 'old draft' }) })
    await open()
    expect(screen.queryByRole('button', { name: /Use ENG-123 instead/ })).toBeNull()
    act(() => useStore.getState().openLaunchWithTask('ENG-123 Fix rounding', eng123))
    expect(await screen.findByRole('button', { name: 'Use ENG-123 instead' })).toBeTruthy()
    expect((screen.getByLabelText('Task') as HTMLTextAreaElement).value).toBe('old draft')
  })

  it('keeps the first issue linked and offers the second', async () => {
    useStore.getState().openLaunchWithTask('ENG-123 Fix rounding', eng123)
    await open()
    act(() => useStore.getState().openLaunchWithTask('ENG-9 Other', eng9))
    expect(await screen.findByRole('button', { name: 'Use ENG-9 instead' })).toBeTruthy()
    expect(screen.getByText('Your unfinished ENG-123 draft was kept.').closest('[role="status"]')).not.toBeNull()
    fireEvent.click(launchButton())

    await waitFor(() => expect(api.runLaunch).toHaveBeenCalledWith(expect.objectContaining({ linear_issue_url: url })))
  })

  const followUpTask = 'Follow up on session "fix login" (run_e), which ended before its question was answered.'
  const followUp = { question: 'q-1', workspace: otherWorkspace.id }
  const withFollowUpWorkspace = () => {
    useStore.setState({ workspaces: { [workspace.id]: workspace, [otherWorkspace.id]: otherWorkspace } })
    vi.mocked(api.questionDismiss).mockResolvedValue({ state: 'dismissed' })
  }

  it('launches a follow-up in its question\'s workspace under its own notice, then settles the question', async () => {
    withFollowUpWorkspace()
    useStore.getState().openLaunchWithTask(followUpTask, undefined, followUp)
    await open()
    expect(screen.getByText('Your answer from Needs you: review it before launching')).toBeTruthy()
    expect(screen.queryByText(/Shared from another app/)).toBeNull()
    expect(api.questionDismiss).not.toHaveBeenCalled()
    fireEvent.click(launchButton())

    await waitFor(() => expect(api.runLaunch).toHaveBeenCalledWith(expect.objectContaining({ workspace_id: otherWorkspace.id, task: followUpTask })))
    await waitFor(() => expect(api.questionDismiss).toHaveBeenCalledWith('q-1'))
  })

  it('leaves the follow-up\'s question open when its launch fails', async () => {
    withFollowUpWorkspace()
    vi.mocked(api.runLaunch).mockRejectedValue(new Error('run.launch: no agent installed'))
    useStore.getState().openLaunchWithTask(followUpTask, undefined, followUp)
    await open()
    fireEvent.click(launchButton())

    expect(await screen.findByText('run.launch: no agent installed')).toBeTruthy()
    expect(api.questionDismiss).not.toHaveBeenCalled()
  })

  it('offers a follow-up to a draft already mounted, and launches it once the person uses it', async () => {
    withFollowUpWorkspace()
    useStore.setState({ launchDraft: draft({ task: 'old draft' }) })
    await open()
    act(() => useStore.getState().openLaunchWithTask(followUpTask, undefined, followUp))
    expect((screen.getByLabelText('Task') as HTMLTextAreaElement).value).toBe('old draft')
    fireEvent.click(await screen.findByRole('button', { name: 'Use the follow-up instead' }))
    expect((screen.getByLabelText('Task') as HTMLTextAreaElement).value).toBe(followUpTask)
    expect(screen.getByText('Your answer from Needs you: review it before launching')).toBeTruthy()
    fireEvent.click(launchButton())

    await waitFor(() => expect(api.runLaunch).toHaveBeenCalledWith(expect.objectContaining({ workspace_id: otherWorkspace.id, task: followUpTask })))
    await waitFor(() => expect(api.questionDismiss).toHaveBeenCalledWith('q-1'))
  })

  it('saves the follow-up\'s question in the draft, and a restored draft settles it on launch', async () => {
    withFollowUpWorkspace()
    useStore.getState().openLaunchWithTask(followUpTask, undefined, followUp)
    await open()
    await waitFor(() => expect(useStore.getState().launchDraft?.followUp).toEqual(followUp))
    saveLaunchDraft('member-a', useStore.getState().launchDraft)
    const { draft: saved } = readLaunchDraft('member-a')
    expect(saved?.followUp).toEqual(followUp)
    cleanup()
    vi.clearAllMocks()
    useStore.setState({ launchDraft: saved, paletteLaunchTask: '', paletteLaunchFollowUp: null })
    await open()
    fireEvent.click(launchButton())

    await waitFor(() => expect(api.runLaunch).toHaveBeenCalledWith(expect.objectContaining({ workspace_id: otherWorkspace.id, task: followUpTask })))
    await waitFor(() => expect(api.questionDismiss).toHaveBeenCalledWith('q-1'))
  })

  it('offers the same follow-up again to a draft with its text but not its question', async () => {
    withFollowUpWorkspace()
    useStore.setState({ launchDraft: draft({ task: followUpTask }) })
    await open()
    act(() => useStore.getState().openLaunchWithTask(followUpTask, undefined, followUp))
    fireEvent.click(await screen.findByRole('button', { name: 'Use the follow-up instead' }))
    fireEvent.click(launchButton())

    await waitFor(() => expect(api.questionDismiss).toHaveBeenCalledWith('q-1'))
  })

  it('keeps a mounted draft over a follow-up the person turns down, and settles no question', async () => {
    withFollowUpWorkspace()
    useStore.setState({ launchDraft: draft({ task: 'old draft' }) })
    await open()
    act(() => useStore.getState().openLaunchWithTask(followUpTask, undefined, followUp))
    fireEvent.click(await screen.findByRole('button', { name: 'Keep the draft' }))
    expect(screen.queryByRole('button', { name: 'Use the follow-up instead' })).toBeNull()
    fireEvent.click(launchButton())

    await waitFor(() => expect(api.runLaunch).toHaveBeenCalledWith(expect.objectContaining({ workspace_id: workspace.id, task: 'old draft' })))
    expect(api.questionDismiss).not.toHaveBeenCalled()
  })

  it('launches a never-launched agent in Enhanced when available and remembers the choice', async () => {
    await open()
    expect(chosenAgent().getAttribute('aria-label')).toBe('Claude Code')
    expect(chosenMode()).toBe('Enhanced')
    const [first] = within(modeSwitch()).getAllByRole('radio')
    expect(await hintOn(first)).toBe('Enhanced\nMessages, approvals and progress as Cloudfield controls.')
    setTask('fix the flaky test')
    fireEvent.click(launchButton())

    await waitFor(() => expect(api.runLaunch).toHaveBeenCalledWith({ workspace_id: workspace.id, harness: 'claude', task: 'fix the flaky test', mode: 'acp' }))
    expect(useStore.getState().launchDefaults.claude.mode).toBe('acp')
    expect(useStore.getState().route).toEqual({ name: 'run', params: { runId: run().id } })
  })

  it('saves no choice for a member who signed in while the launch was in flight', async () => {
    let land!: () => void
    vi.mocked(api.runLaunch).mockImplementationOnce(() => new Promise((resolve) => { land = () => resolve(run()) }))
    await open()
    setTask('fix the flaky test')
    fireEvent.click(launchButton())
    await waitFor(() => expect(api.runLaunch).toHaveBeenCalledTimes(1))
    act(() => useStore.getState().setIdentityKey('origin\u0000\u0000mem_other'))
    await act(async () => land())
    expect(useStore.getState().launchDefaults).toEqual({})
    expect(useStore.getState().savedLaunchDefaults).toEqual({})
    useStore.setState({ identityKey: null })
  })

  it('keeps the mode picked for an agent for its next launch', async () => {
    await open()
    await pickMode('Standard')
    fireEvent.click(launchButton())
    await waitFor(() => expect(api.runLaunch).toHaveBeenCalledWith({ workspace_id: workspace.id, harness: 'claude', mode: 'tui' }))
    expect(useStore.getState().launchDefaults.claude.mode).toBe('tui')
    cleanup()
    await open()
    expect(chosenMode()).toBe('Standard')
  })

  it('defaults to Standard when the agent has no Enhanced available', async () => {
    vi.mocked(api.agentList).mockResolvedValue([claude({ enhanced_installed: false })])
    await open()
    expect(chosenMode()).toBe('Standard')
  })

  it('sends a model picked from the agent\'s discovered list', async () => {
    useStore.setState({ capabilities: { gateway: 'remote', methods: ['*'], ws: [] } })
    vi.mocked(api.agentModels).mockResolvedValue({ models: [{ id: 'claude-opus-4-1', name: 'Opus 4.1' }], source: 'agent' })
    await open()
    await pickModel(screen.getByRole('combobox', { name: 'Model' }), /^Opus 4.1/)
    expect(api.agentModels).toHaveBeenCalledOnce()
    fireEvent.click(launchButton('Model Opus 4.1'))

    await waitFor(() => expect(api.runLaunch).toHaveBeenCalledWith({ workspace_id: workspace.id, harness: 'claude', mode: 'acp', model: 'claude-opus-4-1' }))
  })

  it('sends a typed model and preselects it for that agent next time', async () => {
    await open()
    await chooseModel(screen.getByRole('combobox', { name: 'Model' }), 'opus')
    fireEvent.click(launchButton())

    await waitFor(() => expect(api.runLaunch).toHaveBeenCalledWith({ workspace_id: workspace.id, harness: 'claude', mode: 'acp', model: 'opus' }))
    expect(useStore.getState().launchDefaults.claude.model).toBe('opus')
    cleanup()
    await open()
    expect(screen.getByRole('combobox', { name: 'Model' }).textContent).toContain('opus')
  })

  it('sends a picked effort, and offers none and forgets it for an agent without effort levels', async () => {
    vi.mocked(api.agentList).mockResolvedValue([claude({ effort_levels: ['low', 'high', 'max'] }), agentInfo({ name: 'codex', display_name: 'Codex', login_found: true })])
    await open()
    const effort = () => screen.getByRole('radiogroup', { name: 'Effort' })
    const printed = () => effort().querySelector('[data-slot=swap]')?.textContent
    expect(printed()).toBe('Default')
    await userEvent.click(within(effort()).getByRole('radio', { name: 'max' }))
    expect(printed()).toBe('max')
    await pickOption(agentSelect(), 'Codex')
    expect(screen.queryByRole('radiogroup', { name: 'Effort' })).toBeNull()
    await pickOption(agentSelect(), 'Claude Code')
    expect(printed()).toBe('Default')
    // A closing list hands focus back to its trigger a task later.
    await waitFor(() => expect(document.activeElement).toBe(agentSelect()))

    await userEvent.click(within(effort()).getByRole('radio', { name: 'high' }))
    fireEvent.click(launchButton())
    await waitFor(() => expect(api.runLaunch).toHaveBeenCalledWith({ workspace_id: workspace.id, harness: 'claude', mode: 'acp', effort: 'high' }))
    expect(useStore.getState().launchDefaults.claude).not.toHaveProperty('effort')
  })

  it('shows a long refusal under the stations, where it moves nothing above it, in the page that scrolls', async () => {
    atViewport(320, { pointer: 'coarse', height: 568 })
    const model = 'custom/' + 'long-id-'.repeat(14)
    const branch = 'invalid branch '.repeat(10)
    const refusal = `cannot name the branch "${branch.trim()}": it is not a valid branch name. Choose another name.`
    vi.mocked(api.runLaunch).mockRejectedValueOnce(new Error(refusal))
    useStore.setState({ launchDraft: draft({ model }) })
    await open()
    fireEvent.change(screen.getByLabelText('New branch name'), { target: { value: branch } })
    const launch = launchButton()
    fireEvent.click(launch)
    const alert = await screen.findByRole('alert')
    expect(alert.textContent).toContain(refusal)
    expect(launch.form!.parentElement!.classList).toContain('overflow-y-auto')
    expect(launch.form!.contains(alert)).toBe(true)
    expect(screen.getByRole('group', { name: 'Guardrails' }).compareDocumentPosition(alert) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy()
    expect(launch.form!.querySelector('[data-slot=launch-notes]')!.contains(alert)).toBe(false)
    await waitFor(() => expect(vi.mocked(Element.prototype.scrollIntoView).mock.contexts).toContain(alert))
    expect((screen.getByLabelText('Task') as HTMLTextAreaElement).value).toBe('keep this prompt')
    expect(screen.getByRole('combobox', { name: 'Model' }).textContent).toContain(model)
  })

  it('shows the saved model and permission in the panel', async () => {
    atViewport(390, { pointer: 'coarse' })
    useStore.setState({ info: { ...serverInfo, features: ['permission'] }, capabilities: { gateway: 'remote', methods: ['*'], ws: [] } })
    vi.mocked(api.launchDefaultsGet).mockResolvedValue({ revision: 3, defaults: { agent: 'claude', agents: { claude: { mode: 'acp', model: 'saved-model' } }, permission: 'isolated' } })
    await open({ options: false })

    expect(screen.getByRole('combobox', { name: 'Model' }).textContent).toContain('saved-model')
    expect(sandboxTier('Isolated').getAttribute('aria-checked')).toBe('true')
    expect(launchButton('Model saved-model Sandbox Isolated').disabled).toBe(false)
  })

  it('shows the reported default on a shared account and follows edits in the panel', async () => {
    atViewport(390, { pointer: 'coarse' })
    useStore.setState({ info: { ...serverInfo, features: ['permission'] }, capabilities: { gateway: 'remote', methods: ['*'], ws: [] } })
    vi.mocked(api.accountList).mockResolvedValue({ accounts: [alice, bob], shared_with: [] })
    vi.mocked(api.launchDefaultsGet).mockResolvedValue({ revision: 1, defaults: { account_member_id: bob.id } })
    vi.mocked(api.agentModels).mockResolvedValueOnce({ source: 'agent', models: [], default_label: 'Reported model' })
    await open({ options: false })
    expect(screen.getByRole('button', { name: 'Account: Bob' })).toBeDefined()
    await screen.findByRole('button', { name: 'Launch', description: 'Model Agent default / Reported model Sandbox Default' })
    await chooseModel(screen.getByRole('combobox', { name: 'Model' }), 'custom-id')
    fireEvent.click(sandboxTier('Root access'))

    expect(sandboxTier('Root access').getAttribute('aria-checked')).toBe('true')
    expect(api.agentModels).toHaveBeenCalledExactlyOnceWith('claude', bob.id, false)
    fireEvent.click(launchButton('Model custom-id Sandbox Root access'))
    await waitFor(() => expect(api.runLaunch).toHaveBeenCalledWith({ workspace_id: workspace.id, harness: 'claude', mode: 'acp', account_member_id: bob.id, model: 'custom-id', permission: 'root' }))
  })

  it('starts on the saved permission, saves a change at once, and launches with it', async () => {
    useStore.setState({ info: { ...serverInfo, features: ['permission'] }, capabilities: { gateway: 'remote', methods: ['*'], ws: [] } })
    vi.mocked(api.launchDefaultsGet).mockResolvedValue({ revision: 3, defaults: { permission: 'isolated' } })
    await open()
    await waitFor(() => expect(sandboxTier('Isolated').getAttribute('aria-checked')).toBe('true'))
    await userEvent.click(sandboxTier('Root access'))
    await waitFor(() => expect(api.launchDefaultsSet).toHaveBeenCalledWith({ defaults: { permission: 'root' }, revision: 3 }))
    fireEvent.click(launchButton())
    await waitFor(() => expect(api.runLaunch).toHaveBeenCalledWith({ workspace_id: workspace.id, harness: 'claude', mode: 'acp', permission: 'root' }))
  })

  it('keeps the shield before the sandbox track at Root access, whose own stop carries the warning', async () => {
    useStore.setState({ info: { ...serverInfo, features: ['permission'] }, capabilities: { gateway: 'remote', methods: ['*'], ws: [] } })
    await open()
    await userEvent.click(sandboxTier('Root access'))
    const line = screen.getByRole('radiogroup', { name: 'Sandbox access' }).closest('.grid-cols-subgrid')!
    expect(line.firstElementChild!.querySelector('svg')!.classList).toContain('lucide-shield')
    expect(line.querySelectorAll('.lucide-triangle-alert')).toHaveLength(1)
  })

  it('says in a tier\'s tooltip what the agent can still change', async () => {
    useStore.setState({ info: { ...serverInfo, features: ['permission'] }, capabilities: { gateway: 'remote', methods: ['*'], ws: [] } })
    await open()
    expect(await hintOn(sandboxTier('Default'))).toBe('Each sudo waits for you. The agent can still change your home.')
  })

  it('launches with Ctrl+Enter while a tier, which takes Enter for itself, has focus', async () => {
    useStore.setState({ info: { ...serverInfo, features: ['permission'] }, capabilities: { gateway: 'remote', methods: ['*'], ws: [] } })
    const user = userEvent.setup()
    await open()
    await user.click(sandboxTier('Isolated'))
    expect(document.activeElement).toBe(sandboxTier('Isolated'))
    await user.keyboard('{Control>}{Enter}{/Control}')
    await waitFor(() => expect(api.runLaunch).toHaveBeenCalledExactlyOnceWith({ workspace_id: workspace.id, harness: 'claude', mode: 'acp', permission: 'isolated' }))
  })

  function enablePromptDefaults() {
    useStore.setState({ info: { ...serverInfo, features: ['auto-allow', 'permission-prompt-defaults'] }, capabilities: { gateway: 'remote', methods: ['*'], ws: [] } })
  }

  it('distinguishes the sandbox tier from saved and overridden prompts on a phone', async () => {
    atViewport(375, { pointer: 'coarse', height: 667 })
    useStore.setState({ info: { ...serverInfo, features: ['permission', 'permission-prompt-defaults'] }, capabilities: { gateway: 'remote', methods: ['*'], ws: [] } })
    vi.mocked(api.launchDefaultsGet).mockResolvedValue({ revision: 1, defaults: { permission: 'isolated' }, permission_prompts: { state: 'allow', set_at: '2026-11-28T10:00:00Z', sessions: 1 } })
    await open({ options: false })
    expect(launchButton('Model Agent default Sandbox Isolated Prompts Always allow').disabled).toBe(false)
    fireEvent.click(screen.getByRole('radio', { name: 'Ask me' }))
    expect(launchButton('Model Agent default Sandbox Isolated Prompts Ask me').disabled).toBe(false)
  })

  it('shows automatic approval by default on a shared account and omits the launch override', async () => {
    enablePromptDefaults()
    vi.mocked(api.agentModels).mockResolvedValueOnce({ source: 'agent', models: [{ id: 'first', name: 'First listed model' }] })
    vi.mocked(api.accountList).mockResolvedValue({ accounts: [alice, bob], shared_with: [] })
    vi.mocked(api.launchDefaultsGet).mockResolvedValue({ revision: 0, defaults: { account_member_id: bob.id }, permission_prompts: { state: 'allow', sessions: 0 } })
    await open()
    const group = within(await screen.findByRole('radiogroup', { name: 'Permission prompts' }))
    expect(group.getByRole('radio', { name: 'Auto-allow' }).getAttribute('aria-checked')).toBe('true')
    expect(launchButton('Model Agent default Prompts Auto-allow').disabled).toBe(false)
    expect(screen.getByText(/Allow once for each eligible tool request on your own and shared accounts.*follows your personal setting/)).toBeDefined()
    await userEvent.click(group.getByRole('radio', { name: 'Always allow' }))
    expect(group.getByRole('radio', { name: 'Always allow' }).getAttribute('aria-checked')).toBe('true')
    expect(launchButton('Model Agent default Prompts Always allow').disabled).toBe(false)
    expect(screen.getByText(/even if you change your personal setting later/)).toBeDefined()
    await userEvent.click(group.getByRole('radio', { name: 'Auto-allow' }))
    fireEvent.click(launchButton())
    await waitFor(() => expect(api.runLaunch).toHaveBeenCalledWith({ workspace_id: workspace.id, harness: 'claude', mode: 'acp', account_member_id: bob.id }))
  })

  it('tones sandbox access, permission prompts and their lines\' icons by how much the choice lets the agent do', async () => {
    useStore.setState({ info: { ...serverInfo, features: ['permission', 'permission-prompt-defaults'] }, capabilities: { gateway: 'remote', methods: ['*'], ws: [] } })
    vi.mocked(api.launchDefaultsGet).mockResolvedValue({ revision: 0, defaults: {}, permission_prompts: { state: 'allow', sessions: 0 } })
    await open()
    const prompts = within(await screen.findByRole('radiogroup', { name: 'Permission prompts' }))
    const lead = (group: string) => screen.getByRole('radiogroup', { name: group }).closest('[data-slot=launch-options] .grid-cols-subgrid')!.querySelector('svg')!.classList
    const name = (radio: HTMLElement) => radio.firstElementChild!.classList
    expect(lead('Sandbox access')).not.toContain('text-state-done')
    expect(lead('Permission prompts')).toContain('text-state-warning')
    expect(name(prompts.getByRole('radio', { name: 'Auto-allow' }))).toContain('dark:text-state-warning')
    fireEvent.click(sandboxTier('Isolated'))
    expect(lead('Sandbox access')).toContain('text-state-done')
    fireEvent.click(sandboxTier('Root access'))
    expect(lead('Sandbox access')).toContain('text-state-warning')
    fireEvent.click(prompts.getByRole('radio', { name: 'Ask me' }))
    expect(name(prompts.getByRole('radio', { name: 'Ask me' }))).toContain('dark:text-state-done')
    expect(lead('Permission prompts')).toContain('text-state-done')
    fireEvent.click(prompts.getByRole('radio', { name: 'Always allow' }))
    expect(name(prompts.getByRole('radio', { name: 'Always allow' }))).toContain('dark:text-state-warning')
    expect(name(prompts.getByRole('radio', { name: 'Ask me' }))).not.toContain('dark:text-state-done')
    expect(lead('Permission prompts')).toContain('text-state-warning')
  })

  it('says in one line what the chosen permission prompts do, keeping the whole sentence as their description', async () => {
    enablePromptDefaults()
    vi.mocked(api.launchDefaultsGet).mockResolvedValue({ revision: 0, defaults: {}, permission_prompts: { state: 'allow', sessions: 0 } })
    await open()
    const group = await screen.findByRole('radiogroup', { name: 'Permission prompts' })
    fireEvent.keyDown(document.body, { key: 'Tab' })
    act(() => within(group).getByRole('radio', { name: 'Auto-allow' }).focus())
    expect((await screen.findByRole('tooltip')).textContent).toBe('Allows eligible tool requests once each.')
    expect(document.getElementById(group.getAttribute('aria-describedby')!)?.textContent).toMatch(/Allow once for each eligible tool request on your own and shared accounts/)
  })

  it('lets the permission prompts take their line, so a switch folded on a narrow line unfolds as it widens', async () => {
    enablePromptDefaults()
    await open()
    // useOverflowFold unfolds only when the switch's parent grows; a parent that wraps the switch never does.
    expect((await screen.findByRole('radiogroup', { name: 'Permission prompts' })).parentElement!.className).toContain('flex-1')
  })

  it.each([
    ['Standard', 'tui', 'Ask me', 'ask'],
    ['Background', 'headless', 'Always allow', 'allow'],
    ['Background', 'headless', 'Ask me', 'ask'],
    ['Enhanced', 'acp', 'Always allow', 'allow'],
    ['Enhanced', 'acp', 'Ask me', 'ask'],
  ])('sends explicit permission prompts in %s mode', async (name, mode, label, state) => {
    enablePromptDefaults()
    vi.mocked(api.launchDefaultsGet).mockResolvedValue({ revision: 0, defaults: {}, permission_prompts: { state: 'allow', sessions: 0 } })
    await open()
    setTask('Check the build')
    await pickMode(name)
    const group = within(await screen.findByRole('radiogroup', { name: 'Permission prompts' }))
    await userEvent.click(group.getByRole('radio', { name: label }))
    if (state === 'ask') expect(screen.getByText(/can still act without asking/)).toBeDefined()
    if (mode === 'tui') {
      expect(screen.getByText(/Attached subsessions can inherit this choice/)).toBeDefined()
      expect(screen.queryByText(/if you switch to Enhanced/)).toBeNull()
    }
    if (mode === 'headless') expect(chosenMode()).toBe('Background')
    if (mode !== 'tui' && state === 'ask') expect(screen.getByText(/wait in Needs you/)).toBeDefined()
    fireEvent.click(launchButton())
    await waitFor(() => expect(api.runLaunch).toHaveBeenCalledWith(expect.objectContaining({ mode, permission_prompts: state, client: 'dashboard' })))
  })

  it.each([
    { agent: claude({ name: 'myagent', source: 'member' }), caveat: /Custom agents keep their own launch commands/ },
    { agent: claude({ name: 'pi' }), caveat: /Pi has no built-in permission prompts/ },
  ])('explains the limits of permission prompts for $agent.name', async ({ agent, caveat }) => {
    enablePromptDefaults()
    vi.mocked(api.agentList).mockResolvedValue([agent])
    vi.mocked(api.launchDefaultsGet).mockResolvedValue({ revision: 0, defaults: {}, permission_prompts: { state: 'ask', sessions: 0 } })
    await open()
    const group = await screen.findByRole('radiogroup', { name: 'Permission prompts' })
    expect(within(group).getByRole('radio', { name: /^Ask me/ }).getAttribute('aria-checked')).toBe('true')
    expect(document.getElementById(group.getAttribute('aria-describedby')!)?.textContent).toMatch(caveat)
  })

  it('can ask for permission prompts even when the member setting could not be read', async () => {
    enablePromptDefaults()
    vi.mocked(api.launchDefaultsGet).mockRejectedValue(new Error('launch.defaults.get: connection refused'))
    await open()
    await screen.findByRole('radiogroup', { name: 'Permission prompts' })
    expect(screen.getByText(/will use your setting for tool requests/)).toBeDefined()
    expect(launchButton('Model Agent default Prompts Default').disabled).toBe(false)
    await userEvent.click(screen.getByRole('radio', { name: 'Ask me' }))
    fireEvent.click(launchButton())
    await waitFor(() => expect(api.runLaunch).toHaveBeenCalledWith(expect.objectContaining({ permission_prompts: 'ask', client: 'dashboard' })))
  })

  it('starts permission prompts on the member\'s setting and sends nothing the person did not pick', async () => {
    useStore.setState({ info: { ...serverInfo, features: ['auto-allow'] }, capabilities: { gateway: 'remote', methods: ['*'], ws: [] } })
    vi.mocked(api.launchDefaultsGet).mockResolvedValue({ revision: 0, defaults: {}, permission_prompts: { state: 'ask', sessions: 0 } })
    await open()
    const choice = (name: RegExp) => within(screen.getByRole('radiogroup', { name: 'Permission prompts' })).getByRole('radio', { name })
    await waitFor(() => expect(choice(/^Ask me/).getAttribute('aria-checked')).toBe('true'))
    expect(screen.queryByText(stillAsked)).toBeNull()
    expect(screen.getByRole('radiogroup', { name: 'Permission prompts' }).hasAttribute('aria-describedby')).toBe(false)
    fireEvent.click(launchButton())
    await waitFor(() => expect(api.runLaunch).toHaveBeenCalledWith({ workspace_id: workspace.id, harness: 'claude', mode: 'acp' }))
  })

  it('sends the permission prompts the person picked, their own setting\'s value included', async () => {
    useStore.setState({ info: { ...serverInfo, features: ['auto-allow'] }, capabilities: { gateway: 'remote', methods: ['*'], ws: [] } })
    vi.mocked(api.launchDefaultsGet).mockResolvedValue({ revision: 0, defaults: {}, permission_prompts: { state: 'ask', sessions: 0 } })
    await open()
    const group = await screen.findByRole('radiogroup', { name: 'Permission prompts' })
    await userEvent.click(await within(group).findByRole('radio', { name: /^Always allow/ }))
    expect(document.getElementById(group.getAttribute('aria-describedby')!)?.textContent).toBe(stillAsked)
    fireEvent.click(launchButton())
    await waitFor(() => expect(api.runLaunch).toHaveBeenCalledWith({ workspace_id: workspace.id, harness: 'claude', mode: 'acp', permission_prompts: 'allow', client: 'dashboard' }))
  })

  it('sends permission prompts picked back to the setting\'s value, so it holds if the setting changes in another tab', async () => {
    useStore.setState({ info: { ...serverInfo, features: ['auto-allow'] }, capabilities: { gateway: 'remote', methods: ['*'], ws: [] } })
    vi.mocked(api.launchDefaultsGet).mockResolvedValue({ revision: 0, defaults: {}, permission_prompts: { state: 'ask', sessions: 0 } })
    await open()
    const group = await screen.findByRole('radiogroup', { name: 'Permission prompts' })
    await userEvent.click(await within(group).findByRole('radio', { name: /^Always allow/ }))
    await userEvent.click(within(group).getByRole('radio', { name: /^Ask me/ }))
    fireEvent.click(launchButton())
    await waitFor(() => expect(api.runLaunch).toHaveBeenCalledWith({ workspace_id: workspace.id, harness: 'claude', mode: 'acp', permission_prompts: 'ask', client: 'dashboard' }))
  })

  it('offers no permission prompts on a server without auto-allow', async () => {
    vi.mocked(api.launchDefaultsGet).mockResolvedValue({ revision: 0, defaults: {}, permission_prompts: { state: 'allow', sessions: 0 } })
    await open()
    expect(screen.queryByRole('radiogroup', { name: 'Permission prompts' })).toBeNull()
    expect(launchButton('Model Agent default').disabled).toBe(false)
  })

  it('hides permission prompts outside Enhanced on older auto-allow servers', async () => {
    useStore.setState({ info: { ...serverInfo, features: ['auto-allow'] }, capabilities: { gateway: 'remote', methods: ['*'], ws: [] } })
    vi.mocked(api.launchDefaultsGet).mockResolvedValue({ revision: 0, defaults: {}, permission_prompts: { state: 'allow', sessions: 0 } })
    await open()
    const group = await screen.findByRole('radiogroup', { name: 'Permission prompts' })
    await userEvent.click(within(group).getByRole('radio', { name: 'Ask me' }))
    await pickMode('Background')
    expect(screen.queryByRole('radiogroup', { name: 'Permission prompts' })).toBeNull()
    await pickMode('Standard')
    expect(screen.queryByRole('radiogroup', { name: 'Permission prompts' })).toBeNull()
    fireEvent.click(launchButton('Model Agent default'))
    await waitFor(() => expect(api.runLaunch).toHaveBeenCalledWith({ workspace_id: workspace.id, harness: 'claude', mode: 'tui' }))
  })

  it('offers no permission on a server without tiers, and sends none', async () => {
    await open()
    expect(screen.queryByRole('radiogroup', { name: 'Sandbox access' })).toBeNull()
    fireEvent.click(launchButton())
    await waitFor(() => expect(api.runLaunch).toHaveBeenCalledWith({ workspace_id: workspace.id, harness: 'claude', mode: 'acp' }))
  })

  it('preselects the most recently launched agent in its remembered mode', async () => {
    vi.mocked(api.agentList).mockResolvedValue([claude(), agentInfo({ name: 'codex', display_name: 'Codex' })])
    useStore.setState({ launchDefaults: { claude: { mode: 'tui', at: 1 }, codex: { mode: 'headless', at: 2 } } })
    renderDialog()
    await waitFor(() => expect(chosenAgent().getAttribute('aria-label')).toBe('Codex'))
    expect(chosenMode()).toBe('Background')

    await userEvent.click(within(agentRail()).getByRole('radio', { name: 'Claude Code' }))
    expect(chosenMode()).toBe('Standard')
  })

  it('falls back to the newest run when nothing is remembered', async () => {
    vi.mocked(api.agentList).mockResolvedValue([claude(), agentInfo({ name: 'codex', display_name: 'Codex' })])
    useStore.setState({ runs: runRecords(run({ harness: 'codex' })) })
    await open()
    expect(chosenAgent().getAttribute('aria-label')).toBe('Codex')
  })

  it('starts in the agent\'s default mode', async () => {
    vi.mocked(api.agentList).mockResolvedValue([agentInfo({ name: 'opencode', display_name: 'OpenCode', enhanced: 'native', enhanced_installed: true, default_mode: 'acp' })])
    await open()
    expect(chosenMode()).toBe('Enhanced')
    fireEvent.click(launchButton())
    await waitFor(() => expect(api.runLaunch).toHaveBeenCalledWith({ workspace_id: workspace.id, harness: 'opencode', mode: 'acp' }))
  })

  it('disables Enhanced with the reason and a setup link when the adapter is missing', async () => {
    vi.mocked(api.agentList).mockResolvedValue([claude({ enhanced_installed: false })])
    useStore.setState({ launchDefaults: { claude: { mode: 'acp', at: 1 } } })
    await open()
    // A remembered mode the agent cannot use shows as Standard, never as a silent downgrade at launch.
    expect(chosenMode()).toBe('Standard')
    const enhanced = within(modeSwitch()).getByRole('radio', { name: 'Enhanced', description: 'The Enhanced adapter for Claude Code is not installed.' })
    expect((enhanced as HTMLButtonElement).disabled).toBe(true)
    const setUp = screen.getByRole('button', { name: 'Set up' })
    // The mode's name and the login fold sooner while it shows.
    expect(within(modeSwitch()).getByRole('radio', { checked: true }).querySelector('.grid')!.className).toBe(`grid ${stationFold.modeSetUp}`)
    expect(setUp.hasAttribute('data-set-up')).toBe(true)
    expect(await hintOn(setUp)).toBe('The Enhanced adapter for Claude Code is not installed.')
    expect(screen.queryByText('The Enhanced adapter for Claude Code is not installed.', { selector: '[role=status] p' })).toBeNull()
    await userEvent.click(setUp)
    expect(useStore.getState().route.name).toBe('agents')
  })

  it('disables Enhanced without setup for an agent that has no support', async () => {
    vi.mocked(api.agentList).mockResolvedValue([agentInfo({ name: 'aider', source: 'member', enhanced: 'none' })])
    await open()
    const enhanced = within(modeSwitch()).getByRole('radio', { name: 'Enhanced', description: 'aider has no Enhanced support.' })
    expect((enhanced as HTMLButtonElement).disabled).toBe(true)
    expect(screen.queryByRole('button', { name: 'Set up' })).toBeNull()
    // A tooltip never opens by touch, so the notes carry the reason too.
    await openNotes()
    expect(screen.getByText('aider has no Enhanced support.', { selector: '[role=status] p' })).toBeDefined()
  })

  it('shows the server\'s refusal in the dialog and keeps it open', async () => {
    vi.mocked(api.runLaunch).mockRejectedValueOnce(new Error('scheduler: harness "claude" has no command for mode "acp"'))
    await open()
    await pickMode('Enhanced')
    fireEvent.click(launchButton())

    const alert = await screen.findByRole('alert')
    expect(alert.textContent).toBe('Launch failed scheduler: harness "claude" has no command for mode "acp"')
    // The scroll is a passive effect: React may run it a task after the commit that shows the alert.
    await waitFor(() => expect(vi.mocked(Element.prototype.scrollIntoView).mock.contexts).toContain(alert))
    expect(api.runLaunch).toHaveBeenCalledWith({ workspace_id: workspace.id, harness: 'claude', mode: 'acp' })
    expect(useStore.getState().route.name).toBe('launch')
    expect(launchButton().disabled).toBe(false)

    await pickMode('Standard')
    expect(screen.queryByRole('alert')).toBeNull()
  })

  describe('into an Enhanced session whose agent is still starting', () => {
    // A stream stays open past its test, so each test launches its own session.
    let id = 'run_starting'
    const starting = () => run({ id, mode: 'acp', acp: true, task: 'Round the totals', status: 'running' })
    const sockets = () => StubSocket.opened.filter((s) => s.url.includes(`/ws/acp/${id}`))
    const press = async () => {
      id += '_next'
      StubSocket.install()
      resetItems()
      useStore.setState({ route: { name: 'launch', params: {} } })
      vi.mocked(api.runLaunch).mockResolvedValueOnce(starting())
      await open()
      setTask('Round the totals')
      await pickMode('Enhanced')
      fireEvent.click(launchButton())
      await waitFor(() => expect(sockets()).toHaveLength(1))
      new ScriptedSession(sockets()[0]!).open({ live: false, starting: true })
    }
    /** The server ends the stream of a session that had no agent once it has one, and the page opens another. */
    const agentUp = async () => {
      act(() => sockets()[0]!.onclose?.({ code: 1012 }))
      await waitFor(() => expect(sockets()).toHaveLength(2))
      return new ScriptedSession(sockets()[1]!).open({})
    }
    const track = () => within(screen.getByRole('list', { name: 'Starting the session' })).getAllByRole('listitem').map((li) => li.dataset.state)

    it('stays until the agent has taken the task, then opens the session once', async () => {
      await press()
      await waitFor(() => expect(track()).toEqual(['done', 'done', 'done', 'active']))
      expect(useStore.getState().route.name).toBe('launch')
      expect(useStore.getState().launchDraft).toBeNull()
      const stream = await agentUp()
      await waitFor(() => expect(track()).toEqual(['done', 'done', 'done', 'done']))
      expect(useStore.getState().route.name).toBe('launch')
      stream.items(item('turn_start', 1), say(1, 'user', 'Round the totals'))
      await waitFor(() => expect(useStore.getState().route).toMatchObject({ name: 'run', params: { runId: id } }))
    })

    const elsewhere = () => act(() => useStore.setState({ route: { name: 'memory', params: {} } }))
    const offersOpen = ['Session launched', { action: expect.objectContaining({ label: 'Open' }) }] as const

    it('leaves the person where they went, and keeps no draft of what it launched', async () => {
      const launched = vi.spyOn(toast, 'success')
      await press()
      await waitFor(() => expect(useStore.getState().launchDraft).toBeNull())
      fireEvent.click(screen.getByRole('button', { name: 'Close' }))
      elsewhere()
      await waitFor(() => expect(launched).toHaveBeenCalledWith(...offersOpen))
      await agentUp()
      expect(useStore.getState().route.name).toBe('memory')
      expect(useStore.getState().closedLaunchDrafts).toEqual([])
    })

    it('leaves the person where they went at the earlier checkpoints too', async () => {
      const launched = vi.spyOn(toast, 'success')
      const answer = Promise.withResolvers<Run>()
      id += '_next'
      StubSocket.install()
      vi.mocked(api.runLaunch).mockReturnValueOnce(answer.promise)
      useStore.setState({ route: { name: 'launch', params: {} } })
      const view = render(<LaunchPage open />)
      await waitFor(() => expect(launchButton().disabled).toBe(false))
      setTask('Round the totals')
      await pickMode('Enhanced')
      fireEvent.click(launchButton())
      elsewhere()
      view.rerender(<LaunchPage open={false} />)
      await act(async () => answer.resolve(starting()))
      await waitFor(() => expect(launched).toHaveBeenCalledWith(...offersOpen))
      expect(useStore.getState().route.name).toBe('memory')
    })

    it('still sends the images once the agent has the task', async () => {
      await press()
      handLaunchImages(id, [new File(['png'], 'a.png', { type: 'image/png' })])
      elsewhere()
      const stream = await agentUp()
      expect(api.runInject).not.toHaveBeenCalled()
      stream.items(item('turn_start', 1), say(1, 'user', 'Round the totals'))
      await waitFor(() => expect(api.runInject).toHaveBeenCalledWith(id, '', expect.any(String), expect.objectContaining({ attachments: [expect.any(String)] })))
    })

    it('settles the question it answers without waiting for the agent', async () => {
      withFollowUpWorkspace()
      useStore.getState().openLaunchWithTask('Round the totals', undefined, followUp)
      await press()
      await waitFor(() => expect(api.questionDismiss).toHaveBeenCalledWith('q-1'))
      expect(useStore.getState().route.name).toBe('launch')
    })

    it('does not keep what it launched when a closed draft is restored over it', async () => {
      act(() => { useStore.getState().closeLaunchDraft(draft({ id: 'older', task: 'an older task' })) })
      await press()
      await waitFor(() => expect(useStore.getState().launchDraft).toBeNull())
      fireEvent.click(screen.getByRole('button', { name: /^Restore/ }))
      expect(useStore.getState().closedLaunchDrafts.map((kept) => kept.task)).not.toContain('Round the totals')
    })
  })

  it('takes a task off New session once it is launched, when it was closed and restored meanwhile', async () => {
    const answer = Promise.withResolvers<Run>()
    vi.mocked(api.runLaunch).mockReturnValueOnce(answer.promise)
    useStore.setState({ route: { name: 'launch', params: {} } })
    render(<LaunchHost />)
    await waitFor(() => expect(launchButton().disabled).toBe(false))
    setTask('Round the totals')
    await pickMode('Enhanced')
    fireEvent.click(launchButton())
    fireEvent.click(screen.getByRole('button', { name: 'Close' }))
    const [kept] = useStore.getState().closedLaunchDrafts
    act(() => useStore.setState({ route: { name: 'memory', params: {} } }))
    act(() => {
      useStore.getState().restoreClosedLaunchDraft(kept!.id, null)
      useStore.setState({ route: { name: 'launch', params: {} } })
    })
    expect((screen.getByLabelText('Task') as HTMLTextAreaElement).value).toBe('Round the totals')
    await act(async () => answer.resolve(run({ id: 'run_restored', mode: 'acp', acp: true, task: 'Round the totals', status: 'running' })))
    await waitFor(() => expect((screen.getByLabelText('Task') as HTMLTextAreaElement).value).toBe(''))
    fireEvent.click(screen.getByRole('button', { name: 'Close' }))
    expect(useStore.getState().launchDraft).toBeNull()
    expect(useStore.getState().closedLaunchDrafts).toEqual([])
  })

  it('leaves the person where they went when an Enhanced launch waits for room, and sends its images once it starts', async () => {
    StubSocket.install()
    resetItems()
    const said = vi.spyOn(toast, 'message')
    const answer = Promise.withResolvers<Awaited<ReturnType<typeof api.runLaunchOrWait>>>()
    useStore.setState({ info: { ...serverInfo, features: ['launch-wait'] }, route: { name: 'launch', params: {} } })
    vi.mocked(api.runLaunchOrWait).mockReturnValueOnce(answer.promise)
    const view = render(<LaunchPage open />)
    await waitFor(() => expect(launchButton().disabled).toBe(false))
    setTask('Round the totals')
    await pickMode('Enhanced')
    fireEvent.click(launchButton())
    handLaunchImages('run_w', [new File(['png'], 'a.png', { type: 'image/png' })])
    act(() => useStore.setState({ route: { name: 'memory', params: {} } }))
    view.rerender(<LaunchPage open={false} />)
    await act(async () => answer.resolve({
      waiting: { id: 'run_w', workspace_id: workspace.id, harness: 'claude', task: 'Round the totals', state: 'waiting', refusal: 'No memory.', attempts: 1, passed: 0, created_at: '2026-12-22T12:00:00Z', expires_at: '2026-12-22T16:00:00Z' },
    } as Awaited<ReturnType<typeof api.runLaunchOrWait>>))
    await waitFor(() => expect(said).toHaveBeenCalledWith('The launch waits and starts by itself.', { description: 'No memory.', action: expect.objectContaining({ label: 'Open' }) }))
    expect(useStore.getState().route.name).toBe('memory')

    act(() => useStore.getState().upsertRun(run({ id: 'run_w', mode: 'acp', acp: true, task: 'Round the totals', status: 'running' })))
    await waitFor(() => expect(StubSocket.opened.filter((s) => s.url.includes('/ws/acp/run_w'))).toHaveLength(1))
    expect(api.runInject).not.toHaveBeenCalled()
    new ScriptedSession(StubSocket.last()).open({}, [item('turn_start', 1), say(1, 'user', 'Round the totals')])
    await waitFor(() => expect(api.runInject).toHaveBeenCalledWith('run_w', '', expect.any(String), expect.objectContaining({ attachments: [expect.any(String)] })))
  })

  it('shows where a launch that takes a moment is, until it is refused', async () => {
    const answer = Promise.withResolvers<never>()
    vi.mocked(api.runLaunch).mockReturnValueOnce(answer.promise)
    await open()
    vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout'] })
    try {
      fireEvent.click(launchButton())
      expect(launchButton().getAttribute('aria-busy')).toBe('true')
      expect(screen.getByText('Launching…')).toBeDefined()
      expect(screen.queryByRole('list', { name: 'Starting the session' })).toBeNull()
      act(() => vi.advanceTimersByTime(200))
      expect(within(screen.getByRole('list', { name: 'Starting the session' })).getAllByRole('listitem').map((li) => li.dataset.state)).toEqual(['active', 'next', 'next', 'next'])
    } finally {
      vi.useRealTimers()
    }
    await act(async () => answer.reject(new Error('scheduler: harness update timed out')))
    expect((await screen.findByRole('alert')).textContent).toBe('Launch failed scheduler: harness update timed out')
    expect(screen.queryByRole('list', { name: 'Starting the session' })).toBeNull()
    expect(launchButton().disabled).toBe(false)
    expect(useStore.getState().route.name).toBe('launch')
  })

  it('toasts the refusal of a launch whose dialog was closed while it ran', async () => {
    const answer = Promise.withResolvers<never>()
    vi.mocked(api.runLaunch).mockReturnValueOnce(answer.promise)
    const error = vi.spyOn(toast, 'error')
    const view = renderDialog()
    await waitFor(() => expect(launchButton().disabled).toBe(false))
    fireEvent.click(launchButton())
    view.unmount()
    await act(async () => answer.reject(new Error('scheduler: harness update timed out')))
    expect(error).toHaveBeenCalledWith('Launch failed: scheduler: harness update timed out')
    error.mockRestore()
  })

  it('shows what the workspace setup script printed when it fails the launch', async () => {
    vi.mocked(api.runLaunch).mockRejectedValueOnce(Object.assign(
      new Error('run.launch: provisioning: start container: runtime: setup script exited 1'),
      { data: { setup_output: 'npm error code E401\n' } },
    ))
    await open()
    fireEvent.click(launchButton())

    const alert = await screen.findByRole('alert')
    expect(alert.textContent).toContain('setup script exited 1')
    expect(within(alert).getByLabelText('Setup script output').textContent).toBe('npm error code E401\n')
  })

  const atLimit = () => vi.mocked(api.runLaunch).mockRejectedValueOnce(Object.assign(
    new Error('run.launch: Alice has 3 live sessions, the limit; close one or ask a super admin'),
    { data: { holding: [{ run_id: 'run_old', title: 'Fix the flaky upload test' }, { run_id: 'run_new', title: '' }, { run_id: 'run_bg', title: 'Nightly dependency bump' }] } },
  ))

  it.each([1280, 390])('lists the sessions that hold a sandbox under a refusal at the live session limit, each with Free sandbox but a Background one, at %ipx', async (width) => {
    atViewport(width, { pointer: width < 400 ? 'coarse' : 'fine' })
    useStore.setState({ info: { ...serverInfo, features: ['release'] }, runs: runRecords(run({ id: 'run_bg', mode: 'headless' })) })
    atLimit()
    const release = Promise.withResolvers<Record<string, never>>()
    vi.mocked(api.runRelease).mockReturnValueOnce(release.promise).mockRejectedValueOnce(new Error('run.release: a sandbox is not released during a turn'))
    await open()
    fireEvent.click(launchButton())

    const alert = await screen.findByRole('alert')
    expect(alert.textContent).toContain('Alice has 3 live sessions, the limit')
    expect(within(alert).getByText('Launch failed')).toBeDefined()
    const rows = within(within(alert).getByRole('list', { name: 'Sessions that hold a sandbox' })).getAllByRole('listitem')
    expect(rows.map((row) => row.textContent)).toEqual(['Fix the flaky upload testFree sandbox', 'run_newFree sandbox', 'Nightly dependency bumpBackground: freed when it ends'])
    fireEvent.click(within(rows[0]).getByRole('button', { name: 'Free sandbox' }))
    expect(api.runRelease).toHaveBeenCalledWith('run_old')
    expect(within(rows[0]).getByRole('button', { name: 'Freeing…' })).toHaveProperty('disabled', true)
    await act(async () => release.resolve({}))
    expect(rows[0].textContent).toBe('Fix the flaky upload testFreed')
    expect(within(alert).getByText('A sandbox is free. Press Launch to try again.')).toBeDefined()
    expect(within(alert).queryByText('Launch failed')).toBeNull()
    fireEvent.click(within(rows[1]).getByRole('button', { name: 'Free sandbox' }))
    expect(await within(rows[1]).findByText('a sandbox is not released during a turn')).toBeDefined()
    expect(within(rows[1]).getByRole('button', { name: 'Free sandbox' })).toBeDefined()
    expect(api.runLaunch).toHaveBeenCalledTimes(1)
  })

  it('keeps a Free sandbox that answers while the notes are closed', async () => {
    useStore.setState({ info: { ...serverInfo, features: ['release'] } })
    atLimit()
    const release = Promise.withResolvers<Record<string, never>>()
    vi.mocked(api.runRelease).mockReturnValueOnce(release.promise)
    await open()
    fireEvent.click(launchButton())
    const holdingList = () => screen.queryByRole('list', { name: 'Sessions that hold a sandbox' })
    await waitFor(() => expect(holdingList()).not.toBeNull())
    fireEvent.click(within(holdingList()!).getAllByRole('button', { name: 'Free sandbox' })[0])
    fireEvent.click(screen.getByRole('button', { name: /^Notes: / }))
    await waitFor(() => expect(holdingList()).toBeNull())
    await act(async () => release.resolve({}))
    await openNotes()
    expect(await screen.findByText('A sandbox is free. Press Launch to try again.')).toBeDefined()
    expect(within(holdingList()!).getAllByRole('listitem')[0].textContent).toBe('Fix the flaky upload testFreed')
    expect(api.runRelease).toHaveBeenCalledTimes(1)
  })

  it('offers no Free sandbox in the list from a server without the release feature', async () => {
    atLimit()
    await open()
    fireEvent.click(launchButton())
    const list = within(await screen.findByRole('list', { name: 'Sessions that hold a sandbox' }))
    expect(list.getAllByRole('listitem').map((row) => row.textContent)).toEqual(['Fix the flaky upload test', 'run_new', 'Nightly dependency bump'])
    expect(list.queryByRole('button')).toBeNull()
  })

  it('gives an admin the adopt command and the way to the workspace settings page', async () => {
    const command = 'cloudfield workspace mirror adopt --workspace ' + workspace.id + ' --generation 3 --commit ' + 'a'.repeat(40) + ' --yes'
    const text = 'gitengine: mirror no-candidate for branch "dev": revision ' + 'a'.repeat(40) + ' is waiting for an admin to adopt it; check that it is the upstream commit you expect, then run: ' + command
    vi.mocked(api.runLaunch).mockRejectedValueOnce(Object.assign(new Error(text), { data: { kind: 'no-candidate', adopt_command: command } }))
    await open()
    fireEvent.click(launchButton())

    const alert = await screen.findByRole('alert')
    expect(alert.textContent).toContain(text.slice(0, -command.length - 1))
    expect(alert.textContent?.split(command)).toHaveLength(2)
    expect(within(alert).getByLabelText('Adopt command').textContent).toBe(command)
    fireEvent.click(within(alert).getByRole('button', { name: 'Copy the adopt command' }))
    fireEvent.click(within(alert).getByRole('button', { name: 'Open workspace settings' }))
    expect(api.runLaunch).toHaveBeenCalledTimes(1)
    expect(useStore.getState().route).toEqual({ name: 'workspace', params: { workspaceId: workspace.id } })
  })

  it('tells a non-admin to ask an admin to adopt the source mirror', async () => {
    useStore.setState({ info: { ...serverInfo, member: { ...alice, role: 'collaborator' } } })
    vi.mocked(api.runLaunch).mockRejectedValueOnce(Object.assign(new Error('gitengine: mirror no-candidate'), { data: { kind: 'no-candidate', adopt_command: 'cloudfield workspace mirror adopt' } }))
    await open()
    fireEvent.click(launchButton())

    const alert = await screen.findByRole('alert')
    expect(alert.textContent).toContain('Ask a workspace admin to open Workspace settings > Repository > Review commit.')
    expect(within(alert).getByLabelText('Adopt command').textContent).toBe('cloudfield workspace mirror adopt')
    expect(within(alert).queryByRole('button', { name: 'Open workspace settings' })).toBeNull()
  })

  it('offers no adopt step when the pending mirror has no candidate yet', async () => {
    vi.mocked(api.runLaunch).mockRejectedValueOnce(Object.assign(new Error('gitengine: mirror no-candidate'), { data: { kind: 'no-candidate' } }))
    await open()
    fireEvent.click(launchButton())

    const alert = await screen.findByRole('alert')
    expect(alert.textContent).toContain('gitengine: mirror no-candidate')
    expect(alert.textContent).not.toContain('Review commit')
    expect(within(alert).queryByRole('button')).toBeNull()
  })

  it('launches with Ctrl+Enter, and adds a line with Shift+Enter', async () => {
    const user = userEvent.setup()
    await open()
    await pickMode('Background')
    expect(launchButton().querySelector('kbd')?.textContent).toBe('Enter')
    expect(document.activeElement).toBe(within(modeSwitch()).getByRole('radio', { name: 'Background' }))
    const task = screen.getByLabelText<HTMLTextAreaElement>('Task')
    task.focus()

    await user.keyboard('{Control>}{Enter}{/Control}')
    await user.keyboard('{Enter}')
    expect(api.runLaunch).not.toHaveBeenCalled()

    await user.keyboard('write the changelog{Shift>}{Enter}{/Shift}')
    expect(task.value).toBe('write the changelog\n')
    expect(api.runLaunch).not.toHaveBeenCalled()
    fireEvent.keyDown(task, { key: 'Enter', ctrlKey: true, isComposing: true })
    fireEvent.keyDown(task, { key: 'Enter', ctrlKey: true, repeat: true })
    expect(api.runLaunch).not.toHaveBeenCalled()

    await user.keyboard('{Control>}{Enter}{/Control}')
    expect(api.runLaunch).toHaveBeenCalledExactlyOnceWith({
      workspace_id: workspace.id, harness: 'claude', task: 'write the changelog', mode: 'headless',
    })
  })

  it('launches with Enter, as the chat sends', async () => {
    const user = userEvent.setup()
    await open()
    await user.click(screen.getByLabelText('Task'))
    await user.keyboard('fix the login redirect{Enter}')
    await waitFor(() => expect(api.runLaunch).toHaveBeenCalledExactlyOnceWith(expect.objectContaining({ task: 'fix the login redirect' })))
  })

  it('launches with Enter in an empty box as Launch does, but not on a held Enter', async () => {
    const user = userEvent.setup()
    await open()
    const task = screen.getByLabelText('Task')
    fireEvent.keyDown(task, { key: 'Enter', repeat: true })
    expect(api.runLaunch).not.toHaveBeenCalled()
    await user.click(task)
    await user.keyboard('{Enter}')
    await waitFor(() => expect(api.runLaunch).toHaveBeenCalledOnce())
    expect(vi.mocked(api.runLaunch).mock.calls[0]?.[0]).not.toHaveProperty('task')
  })

  it('adds a line with Enter on a touch screen, where Launch launches', async () => {
    atViewport(390, { pointer: 'coarse' })
    const user = userEvent.setup()
    await open()
    const task = screen.getByLabelText<HTMLTextAreaElement>('Task')
    await user.click(task)
    await user.keyboard('first{Enter}second')
    expect(task.value).toBe('first\nsecond')
    expect(api.runLaunch).not.toHaveBeenCalled()
    await user.click(launchButton())
    await waitFor(() => expect(api.runLaunch).toHaveBeenCalledExactlyOnceWith(expect.objectContaining({ task: 'first\nsecond' })))
  })

  it('needs a task for Background and says so beside Launch', async () => {
    await open()
    expect(screen.getByText('leaves and keeps the draft')).toBeDefined()
    await pickMode('Background')
    expect(launchButton().disabled).toBe(true)
    expect(screen.getByText('A Background session needs a task.')).toBeDefined()

    setTask('write the changelog')
    fireEvent.click(launchButton())
    await waitFor(() => expect(api.runLaunch).toHaveBeenCalledWith({ workspace_id: workspace.id, harness: 'claude', task: 'write the changelog', mode: 'headless' }))
  })

  it('keeps launch disabled, and setup hidden, when the agent list fails', async () => {
    vi.mocked(api.agentList).mockRejectedValue(new Error('agent.list: connection closed'))
    renderDialog()
    expect((await screen.findByRole('alert')).textContent).toBe('agent.list: connection closed')
    expect(screen.queryByRole('button', { name: 'Set up an agent' })).toBeNull()
    expect(launchButton().disabled).toBe(true)
  })

  it('offers setup, and the pinned custom harness, when nothing is installed', async () => {
    vi.mocked(api.agentList).mockResolvedValue([claude({ installed: false })])
    renderDialog()
    await openNotes()
    await screen.findByText('No agent is installed in your environment.')
    expect(launchButton().disabled).toBe(true)
    expect(screen.queryByRole('button', { name: 'Set up Claude Code' })).toBeNull()
    expect(screen.queryByRole('radiogroup', { name: 'Agent' })).toBeNull()

    await pickOption(agentSelect(), 'custom')
    expect(chosenAgent().getAttribute('aria-label')).toBe('custom')
    expect(launchButton().disabled).toBe(false)
    fireEvent.click(screen.getByRole('button', { name: 'Set up an agent' }))
    expect(useStore.getState().route.name).toBe('agents')
  })

  it('names the workspace the run lands in, with the branch it starts from, and launches in the one picked', async () => {
    useStore.setState({ workspaces: { [workspace.id]: workspace, [otherWorkspace.id]: otherWorkspace } })
    await open()
    const picker = screen.getByRole('combobox', { name: 'Workspace' })
    expect(picker.textContent).toContain(workspace.name)
    expect(document.getElementById('launch-branch-help')?.textContent).toContain(workspace.base_branch)
    await pickOption(picker, otherWorkspace.name)
    setTask('in the other one')
    fireEvent.click(launchButton())
    await waitFor(() => expect(api.runLaunch).toHaveBeenCalledWith(expect.objectContaining({ workspace_id: otherWorkspace.id })))
  })

  it('changes the agent, mode, branch, sandbox and permission prompts with one press each, and launches with them', async () => {
    useStore.setState({ info: { ...serverInfo, features: ['branch-start', 'permission', 'auto-allow', 'permission-prompt-defaults'] }, capabilities: { gateway: 'remote', methods: ['*'], ws: [] } })
    vi.mocked(api.agentList).mockResolvedValue([claude(), agentInfo({ name: 'codex', display_name: 'Codex', login_found: true, enhanced: 'adapter', enhanced_installed: true })])
    vi.mocked(api.launchDefaultsGet).mockResolvedValue({ revision: 0, defaults: {}, permission_prompts: { state: 'allow', sessions: 0 } })
    await open({ options: false })
    const prompts = (name: string) => within(screen.getByRole('radiogroup', { name: 'Permission prompts' })).getByRole('radio', { name })
    expect(chosenAgent().getAttribute('aria-label')).toBe('Claude Code')

    await userEvent.click(within(agentRail()).getByRole('radio', { name: 'Codex' }))
    expect(chosenAgent().getAttribute('aria-label')).toBe('Codex')
    await pickMode('Standard')
    expect(chosenMode()).toBe('Standard')
    await userEvent.click(screen.getByRole('radio', { name: 'Continue' }))
    expect(screen.getByRole('radio', { name: 'Continue' }).getAttribute('aria-checked')).toBe('true')
    expect(screen.queryByLabelText('New branch name')).toBeNull()
    await userEvent.click(sandboxTier('Root access'))
    expect(sandboxTier('Root access').getAttribute('aria-checked')).toBe('true')
    expect(sandboxTier('Root access').dataset.tone).toBe('warning')
    await userEvent.click(prompts('Ask me'))
    expect(prompts('Ask me').getAttribute('aria-checked')).toBe('true')
    // Each press chose at once: no list, menu or popover opened on the way.
    expect(screen.queryByRole('listbox')).toBeNull()
    expect(screen.queryByRole('dialog')).toBeNull()

    fireEvent.click(launchButton())
    await waitFor(() => expect(api.runLaunch).toHaveBeenCalledWith(expect.objectContaining({
      harness: 'codex', mode: 'tui', from_branch: 'main', continue_branch: true, permission: 'root', permission_prompts: 'ask',
    })))
  })

  it('brings the effort bars back for an agent whose bars fit, after one whose bars folded to a list', async () => {
    vi.mocked(api.agentList).mockResolvedValue([claude({ effort_levels: ['low', 'high'] }), agentInfo({ name: 'aider', source: 'member', enhanced: 'none', effort_levels: ['off', 'minimal', 'low', 'medium', 'high', 'xhigh', 'max'] })])
    // Only seven bars are wider than their line; nothing else in jsdom measures.
    const wide = (el: HTMLElement) => el.dataset.slot === 'level-bars' && el.querySelectorAll('[role=radio]').length > 5
    const scroll = vi.spyOn(HTMLElement.prototype, 'scrollWidth', 'get').mockImplementation(function (this: HTMLElement) { return wide(this) ? 300 : 0 })
    const client = vi.spyOn(HTMLElement.prototype, 'clientWidth', 'get').mockImplementation(function (this: HTMLElement) { return wide(this) ? 200 : 0 })
    try {
      await open()
      expect(screen.getByRole('radiogroup', { name: 'Effort' })).toBeDefined()
      await userEvent.click(within(agentRail()).getByRole('radio', { name: 'aider' }))
      expect(await screen.findByRole('combobox', { name: 'Effort' })).toBeDefined()
      await userEvent.click(within(agentRail()).getByRole('radio', { name: 'Claude Code' }))
      expect(await screen.findByRole('radiogroup', { name: 'Effort' })).toBeDefined()
    } finally {
      scroll.mockRestore()
      client.mockRestore()
    }
  })

  it('chooses an effort with one press on its bar, clears it with a second, and keeps auto as a chip after the bars', async () => {
    vi.mocked(api.agentList).mockResolvedValue([claude({ effort_levels: ['auto', 'low', 'high', 'max'] })])
    await open()
    const effort = () => screen.getByRole('radiogroup', { name: 'Effort' })
    const level = (name: string) => within(effort()).getByRole('radio', { name })
    const printed = () => effort().querySelector('[data-slot=swap]')?.textContent
    expect(within(effort()).getAllByRole('radio').map((radio) => radio.getAttribute('aria-label') ?? radio.textContent)).toEqual(['low', 'high', 'max', 'auto'])
    expect(printed()).toBe('Default')

    await userEvent.click(level('high'))
    expect(level('high').getAttribute('aria-checked')).toBe('true')
    expect(printed()).toBe('high')
    await userEvent.click(level('high'))
    expect(within(effort()).queryByRole('radio', { checked: true })).toBeNull()
    expect(printed()).toBe('Default')
    fireEvent.click(launchButton())
    await waitFor(() => expect(api.runLaunch).toHaveBeenCalledWith({ workspace_id: workspace.id, harness: 'claude', mode: 'acp' }))

    cleanup()
    await open()
    await userEvent.click(level('auto'))
    expect(level('auto').getAttribute('aria-checked')).toBe('true')
    fireEvent.click(launchButton())
    await waitFor(() => expect(api.runLaunch).toHaveBeenLastCalledWith({ workspace_id: workspace.id, harness: 'claude', mode: 'acp', effort: 'auto' }))
  })

  it('keeps three lines in each station whatever the agent and mode offer, so the box never moves', async () => {
    useStore.setState({ info: { ...serverInfo, features: ['branch-start', 'permission', 'auto-allow'] }, capabilities: { gateway: 'remote', methods: ['*'], ws: [] } })
    vi.mocked(api.agentList).mockResolvedValue([claude({ effort_levels: ['low', 'high'] }), agentInfo({ name: 'aider', source: 'member', enhanced: 'none' })])
    vi.mocked(api.launchDefaultsGet).mockResolvedValue({ revision: 0, defaults: {}, permission_prompts: { state: 'allow', sessions: 0 } })
    await open({ options: false })
    const lines = () => ['Where', 'Agent', 'Guardrails'].map((name) => screen.getByRole('group', { name }).children.length - 1)
    expect(lines()).toEqual([3, 3, 3])
    expect(screen.getByRole('radiogroup', { name: 'Effort' })).toBeDefined()
    expect(screen.getByRole('radiogroup', { name: 'Permission prompts' })).toBeDefined()

    await userEvent.click(within(agentRail()).getByRole('radio', { name: 'aider' }))
    expect(screen.queryByRole('radiogroup', { name: 'Effort' })).toBeNull()
    expect(lines()).toEqual([3, 3, 3])
    await pickMode('Background')
    expect(screen.queryByRole('radiogroup', { name: 'Permission prompts' })).toBeNull()
    expect(lines()).toEqual([3, 3, 3])
    await userEvent.click(screen.getByRole('radio', { name: 'Continue' }))
    expect(screen.queryByLabelText('New branch name')).toBeNull()
    expect(lines()).toEqual([3, 3, 3])
  })

  describe('shared account', () => {
    beforeEach(() => {
      vi.mocked(api.accountList).mockResolvedValue({ accounts: [alice, bob], shared_with: [] })
    })

    it('hides Account and Fallback without a shared account', async () => {
      vi.mocked(api.accountList).mockResolvedValue({ accounts: [alice], shared_with: [] })
      await open()
      expect(screen.queryByRole('combobox', { name: 'Account' })).toBeNull()
      expect(screen.queryByRole('button', { name: /^Fallback/ })).toBeNull()
    })

    it('lists each account with its access and the chosen agent\'s usage or readiness there', async () => {
      vi.mocked(api.accountList).mockResolvedValue({ accounts: [alice, bob, vera], shared_with: [] })
      vi.mocked(api.agentList).mockImplementation(async (account?: string) => account === vera.id ? [claude({ login_missing: true })] : [claude()])
      vi.mocked(api.accountUsage).mockImplementation(async (params = {}) => ({
        account_member_id: params.account_member_id ?? alice.id,
        providers: params.account_member_id === bob.id
          ? [{ provider: 'claude', status: 'ok', checked_at: '2026-11-06T00:00:00Z', windows: [{ id: '5h', label: '5 hours', used_percent: 12 }, { id: '7d', label: '7 days', used_percent: 96.4 }] }]
          : [],
      }))
      await open()
      await waitFor(() => expect(accountSelect().textContent).toBe('AliceYouReady'))
      const accounts = await openSelect(accountSelect())
      await waitFor(() => expect(within(accounts).getAllByRole('option').map((row) => row.textContent)).toEqual([
        'AliceYouReady',
        'BobShared96% used',
        "VeraSharedNeeds Vera's login",
      ]))
      expect(api.accountUsage).toHaveBeenCalledWith({ account_member_id: bob.id })
    })

    it('launches on the shared account chosen under Account', async () => {
      vi.mocked(api.agentList).mockImplementation(async (account?: string) =>
        account === bob.id ? [agentInfo({ name: 'bob-agent', source: 'member', install_script: undefined })] : [claude()])
      await open()
      await pickOption(accountSelect(), 'Bob')
      await waitFor(() => expect(chosenAgent().getAttribute('aria-label')).toBe('bob-agent'))
      const help = screen.getByText("Uses Bob's bob-agent login and quota. Runs in your environment with your GitHub login.")
      expect(accountSelect().getAttribute('aria-describedby')).toBe(help.id)
      fireEvent.click(launchButton())

      await waitFor(() => expect(api.runLaunch).toHaveBeenCalledWith({ workspace_id: workspace.id, harness: 'bob-agent', mode: 'tui', account_member_id: bob.id }))
      expect(api.agentList).toHaveBeenCalledWith(bob.id)
    })

    it('sends the ticked fallback accounts in the order shown once one is moved or unticked', async () => {
      vi.mocked(api.accountList).mockResolvedValue({ accounts: [alice, bob, vera, { ...alice, id: 'mem_carol', display_name: 'Carol' }], shared_with: [] })
      await open()
      await userEvent.click(screen.getByRole('button', { name: /^Fallback/ }))
      const fallbacks = screen.getByRole('list', { name: 'Fallback accounts' })
      await waitFor(() => expect(within(fallbacks).getAllByRole('checkbox').map((box) => box.closest('label')?.textContent)).toEqual(['BobSharedReady', 'VeraSharedReady', 'CarolSharedReady']))
      expect(screen.getByRole('button', { name: /^Fallback/ }).textContent).toBe('FallbackAutomatic, ifAliceruns out')
      expect(screen.getByText("At 95% of Alice's usage at launch, unless the login uses usage credits, at the login's own lower limit, or at the vendor's limit mid-session, the session moves to the ticked account with the most usage left.")).toBeDefined()

      await userEvent.click(screen.getByRole('button', { name: 'Move Carol up' }))
      await userEvent.click(screen.getByRole('checkbox', { name: /^Bob/ }))
      expect(screen.getByText(/the session moves to the first ticked account, top to bottom, with usage left\.$/)).toBeDefined()
      fireEvent.click(launchButton())

      await waitFor(() => expect(api.runLaunch).toHaveBeenCalledWith({ workspace_id: workspace.id, harness: 'claude', mode: 'acp', fallback_account_member_ids: ['mem_carol', vera.id] }))
    })

    it('keeps a fallback account ticked while it is the launch account and the list is edited', async () => {
      vi.mocked(api.accountList).mockResolvedValue({ accounts: [alice, bob, vera], shared_with: [] })
      vi.mocked(api.launchDefaultsGet).mockResolvedValue({ revision: 1, defaults: { fallback: { policy: 'ordered', order: [bob.id, vera.id] } } })
      useStore.setState({ capabilities: { gateway: 'remote', methods: ['*'], ws: [] } })
      await open()
      await userEvent.click(screen.getByRole('button', { name: /^Fallback/ }))
      await pickOption(accountSelect(), 'Bob')
      await userEvent.click(screen.getByRole('checkbox', { name: /^Vera/ }))
      await pickOption(accountSelect(), 'Alice')
      await waitFor(() => expect(launchButton().disabled).toBe(false))
      fireEvent.click(launchButton())
      await waitFor(() => expect(api.runLaunch).toHaveBeenCalledWith(expect.objectContaining({ fallback_account_member_ids: [bob.id] })))
      expect(vi.mocked(api.runLaunch).mock.calls[0]![0]).not.toHaveProperty('account_member_id')
    })

    it('keeps the account a launch moved off ticked, last, in a list reordered from automatic', async () => {
      vi.mocked(api.accountList).mockResolvedValue({ accounts: [alice, bob, vera], shared_with: [] })
      await open()
      await userEvent.click(screen.getByRole('button', { name: /^Fallback/ }))
      await userEvent.click(screen.getByRole('button', { name: 'Move Vera up' }))
      await pickOption(accountSelect(), 'Bob')
      const fallbacks = screen.getByRole('list', { name: 'Fallback accounts' })
      const rows = () => within(fallbacks).getAllByRole('checkbox').map((box) => [box.closest('li')?.querySelector('.truncate')?.textContent, box.getAttribute('aria-checked')])
      await waitFor(() => expect(rows()).toEqual([['Vera', 'true'], ['Alice', 'true']]))
      await waitFor(() => expect(launchButton().disabled).toBe(false))
      fireEvent.click(launchButton())
      await waitFor(() => expect(api.runLaunch).toHaveBeenCalledWith(expect.objectContaining({ account_member_id: bob.id, fallback_account_member_ids: [vera.id, alice.id] })))
    })

    it('reads your own account again once a sign-in from the launch closes', async () => {
      useStore.getState().setCapabilities({ gateway: 'local', methods: ['*'], ws: ['terminal'] })
      useSignInDialog.setState({ target: null })
      vi.mocked(api.agentList).mockResolvedValue([claude({ login_problem: signedOut, login_blocks_launch: true })])
      await open()
      await waitFor(() => expect(accountSelect().textContent).toBe('AliceYouSigned out'))
      await openNotes()
      const note = (await screen.findByText('Claude Code is signed out')).closest('[role="status"], [role="alert"]') as HTMLElement
      fireEvent.click(within(note).getByRole('button', { name: 'Sign in to Claude Code again' }))
      vi.mocked(api.agentList).mockResolvedValue([claude()])
      act(() => closeSignIn())
      await waitFor(() => expect(accountSelect().textContent).toBe('AliceYouReady'))
    })

    it("says the shared account's login is signed out and that its owner signs in again", async () => {
      vi.mocked(api.agentList).mockImplementation(async (account?: string) => account === bob.id ? [claude({ login_problem: signedOut, login_blocks_launch: true })] : [claude()])
      await open()
      const accounts = await openSelect(accountSelect())
      await waitFor(() => expect(within(accounts).getByRole('option', { name: 'Bob' }).textContent).toBe('BobSharedSigned out'))
      within(accounts).getByRole('option', { name: 'Bob' }).focus()
      fireEvent.keyDown(within(accounts).getByRole('option', { name: 'Bob' }), { key: 'Enter' })

      await openNotes()
      const note = (await screen.findByText("Bob's Claude Code login is signed out")).closest('[role="status"], [role="alert"]') as HTMLElement
      expect(note.textContent).toContain(signedOut)
      expect(note.textContent).toContain('Bob signs in again on their Agents page or with cloudfield agent login claude.')
      expect(within(note).queryByRole('button')).toBeNull()
      expect(await agentHint()).toBe(`Claude Code\n${signedOut}`)
    })

    it('gives the server\'s reasons an installed agent cannot launch there', async () => {
      const refusal = 'scheduler: memberhome: login path .claude/.credentials.json in "mem_bob" has another hard link and cannot be shared'
      vi.mocked(api.agentList).mockImplementation(async (account?: string) => account === bob.id
        ? [
            claude({ login_missing: true }),
            agentInfo({ name: 'codex', unavailable: refusal }),
            agentInfo({ name: 'myagent', source: 'member', own_account_only: true }),
          ]
        : [claude()])
      await open()
      await pickOption(accountSelect(), 'Bob')

      await openNotes()
      await screen.findByText(/^Bob is not signed in/)
      expect(screen.getAllByRole('status').map((note) => note.textContent)).toEqual([
        'Pick an agent to launch.',
        'Bob is not signed in to Claude Code on this account.Bob signs in from their own Environment terminal; then open New session again.',
        'Your own agent definitions run only on your own account: myagent.Pick your own account under Account.',
        `codex cannot launch on this account: ${refusal}`,
      ])
      expect(launchButton().disabled).toBe(true)
      const agents = await openSelect(agentSelect())
      expect(within(agents).getByRole('option', { name: 'Claude Code' }).textContent).toBe("Claude CodeNeeds Bob's login")
      expect(within(agents).getByRole('option', { name: 'codex' }).getAttribute('aria-disabled')).toBe('true')
      expect(within(agents).getByRole('option', { name: 'myagent' }).textContent).toBe('myagentYour account only')
    })
  })
})

describe('extra repos', () => {
  const docs = { ...workspace, id: 'wsp_docs', name: 'docs-site' }
  const guides = { ...workspace, id: 'wsp_guides', name: 'guides' }
  const two = { [workspace.id]: workspace, [docs.id]: docs, [guides.id]: guides }
  const remote = { gateway: 'remote' as const, methods: ['*'], ws: [] }

  beforeEach(() => {
    useStore.setState({ info: { ...serverInfo, features: ['multi-repo'] } })
  })

  it('adds other workspaces as chips and launches with their ids', async () => {
    useStore.setState({ workspaces: two, capabilities: { gateway: 'remote', methods: ['*'], ws: [] } })
    await open()
    await userEvent.click(screen.getByRole('button', { name: 'Add repos' }))
    const list = within(await screen.findByRole('dialog', { name: 'Add repos' }))
    expect(list.queryByText('main-repo')).toBeNull()
    await userEvent.click(list.getByRole('checkbox', { name: /docs-site/ }))
    expect(screen.getByRole('button', { name: 'Remove docs-site' })).toBeTruthy()
    expect(screen.getByText(/at \/repos\/<name>/)).toBeTruthy()
    fireEvent.click(launchButton())
    await waitFor(() => expect(api.runLaunch).toHaveBeenCalledWith(expect.objectContaining({ workspace_id: workspace.id, extra_workspace_ids: [docs.id] })))
  })

  it('removes a chip and then sends no extras', async () => {
    useStore.setState({ workspaces: two, capabilities: { gateway: 'remote', methods: ['*'], ws: [] } })
    await open()
    await userEvent.click(screen.getByRole('button', { name: 'Add repos' }))
    await userEvent.click(within(await screen.findByRole('dialog', { name: 'Add repos' })).getByRole('checkbox', { name: /guides/ }))
    await userEvent.click(screen.getByRole('button', { name: 'Remove guides' }))
    fireEvent.click(launchButton())
    await waitFor(() => expect(api.runLaunch).toHaveBeenCalled())
    expect(vi.mocked(api.runLaunch).mock.calls[0]![0]).not.toHaveProperty('extra_workspace_ids')
  })

  it('is hidden with a single workspace and when the server does not offer it', async () => {
    useStore.setState({ capabilities: { gateway: 'remote', methods: ['*'], ws: [] } })
    await open()
    expect(screen.queryByRole('button', { name: 'Add repos' })).toBeNull()
    cleanup()

    useStore.setState({ workspaces: two, capabilities: { gateway: 'remote', methods: ['run.launch'], ws: [] } })
    await open()
    expect(screen.queryByRole('button', { name: 'Add repos' })).toBeNull()
    cleanup()

    useStore.setState({ workspaces: two, capabilities: remote, info: { ...serverInfo } })
    await open()
    expect(screen.queryByRole('button', { name: 'Add repos' })).toBeNull()
  })
})

describe('saved launch defaults', () => {
  beforeEach(() => {
    useStore.setState({ capabilities: { gateway: 'remote', methods: ['run.launch', 'agent.list', 'account.list'], ws: [] } })
  })

  const everyMethod = { gateway: 'remote' as const, methods: ['*'], ws: [] }

  beforeEach(() => {
    vi.mocked(api.agentList).mockResolvedValue([claude(), agentInfo({ name: 'codex', display_name: 'Codex', login_found: true })])
    useStore.setState({ capabilities: everyMethod, launchDefaults: { codex: { mode: 'headless', at: 2 } } })
  })

  it('preselects the server\'s saved agent, mode and model over this browser\'s, and saves the launch there', async () => {
    vi.mocked(api.launchDefaultsGet).mockResolvedValue({ revision: 3, defaults: { agent: 'claude', agents: { claude: { mode: 'tui', model: 'opus' } }, account_member_id: '' } })
    await open()
    expect(chosenAgent().getAttribute('aria-label')).toBe('Claude Code')
    expect(chosenMode()).toBe('Standard')
    expect(screen.getByRole('combobox', { name: 'Model' }).textContent).toContain('opus')

    fireEvent.click(launchButton())
    await waitFor(() => expect(api.runLaunch).toHaveBeenCalledWith({ workspace_id: workspace.id, harness: 'claude', mode: 'tui', model: 'opus' }))
    await waitFor(() => expect(api.launchDefaultsSet).toHaveBeenCalledWith({
      defaults: { agent: 'claude', agents: { claude: { mode: 'tui', model: 'opus' } }, account_member_id: '' },
      revision: 3,
    }))
  })

  it('uses this browser\'s choices when the server keeps none', async () => {
    useStore.setState({ capabilities: { gateway: 'remote', methods: ['run.launch', 'agent.list', 'account.list'], ws: [] } })
    renderDialog()
    await waitFor(() => expect(chosenAgent().getAttribute('aria-label')).toBe('Codex'))
    expect(chosenMode()).toBe('Background')
    expect(api.launchDefaultsGet).not.toHaveBeenCalled()
  })

  it('says when the saved choices cannot be read, uses this browser\'s, and presets the saved ones once a retry reads them', async () => {
    vi.mocked(api.accountList).mockResolvedValue({ accounts: [alice, bob], shared_with: [] })
    vi.mocked(api.launchDefaultsGet).mockRejectedValue(new Error('launch.defaults.get: connection refused'))
    renderDialog()
    await waitFor(() => expect(chosenAgent().getAttribute('aria-label')).toBe('Codex'))
    await openNotes()
    const alert = (await screen.findByText('Your saved launch choices could not be read.')).closest<HTMLElement>('[role="alert"]')!
    expect(alert.textContent).toContain('connection refused')
    expect(alert.textContent).toContain('this browser\'s last launch')

    vi.mocked(api.launchDefaultsGet).mockResolvedValue({ revision: 2, defaults: { agent: 'claude', agents: { claude: { mode: 'tui' } }, account_member_id: bob.id } })
    fireEvent.click(within(alert).getByRole('button', { name: 'Try again' }))
    await waitFor(() => expect(chosenAgent().getAttribute('aria-label')).toBe('Claude Code'))
    expect(chosenMode()).toBe('Standard')
    await waitFor(() => expect(api.agentList).toHaveBeenCalledWith(bob.id))
    expect(screen.queryByText('Your saved launch choices could not be read.')).toBeNull()
  })

  it('goes back to your own account when a retry finds the cached saved account cleared', async () => {
    vi.mocked(api.accountList).mockResolvedValue({ accounts: [alice, bob], shared_with: [] })
    useLaunchDefaults.setState({ result: { revision: 2, defaults: { agent: 'claude', account_member_id: bob.id, fallback: { policy: 'off' } } }, error: null })
    vi.mocked(api.launchDefaultsGet).mockRejectedValue(new Error('connection refused'))
    renderDialog()
    await openNotes()
    const alert = (await screen.findByText('Your saved launch choices could not be read.')).closest<HTMLElement>('[role="alert"]')!
    await waitFor(() => expect(api.agentList).toHaveBeenCalledWith(bob.id))

    vi.mocked(api.launchDefaultsGet).mockResolvedValue({ revision: 3, defaults: {} })
    fireEvent.click(within(alert).getByRole('button', { name: 'Try again' }))
    await waitFor(() => expect(vi.mocked(api.agentList).mock.lastCall).toEqual([undefined]))
    await waitFor(() => expect(launchButton().disabled).toBe(false))
    fireEvent.click(launchButton())
    await waitFor(() => expect(api.runLaunch).toHaveBeenCalledWith({ workspace_id: workspace.id, harness: 'claude', mode: 'acp' }))
  })

  it('reads the saved choices once per open', async () => {
    await open()
    expect(api.launchDefaultsGet).toHaveBeenCalledTimes(1)
  })

  it('starts over when a different member signs in while it is open', async () => {
    useStore.setState({ identityKey: 'identity-a' })
    render(<LaunchHost />)
    await waitFor(() => expect(launchButton().disabled).toBe(false))
    setTask('fix the cart')
    vi.mocked(api.launchDefaultsGet).mockResolvedValue({ revision: 1, defaults: { agent: 'codex', agents: { codex: { mode: 'tui' } } } })
    act(() => useStore.getState().setIdentityKey('identity-b'))
    await waitFor(() => expect(chosenAgent().getAttribute('aria-label')).toBe('Codex'))
    expect((screen.getByLabelText('Task') as HTMLTextAreaElement).value).toBe('')
  })

  it('applies the launch to the choices another device saved meanwhile', async () => {
    vi.mocked(api.launchDefaultsGet).mockResolvedValue({ revision: 3, defaults: { agent: 'claude' } })
    vi.mocked(api.launchDefaultsSet).mockRejectedValueOnce(Object.assign(new Error('launch.defaults.set: revision 3 is not current'), {
      code: -32003,
      data: { revision: 4, defaults: { agent: 'codex', account_member_id: bob.id } },
    }))
    await open()
    fireEvent.click(launchButton())
    await waitFor(() => expect(api.launchDefaultsSet).toHaveBeenCalledTimes(2))
    expect(vi.mocked(api.launchDefaultsSet).mock.calls[1][0]).toEqual({
      defaults: { agent: 'claude', agents: { claude: { mode: 'acp' } }, account_member_id: bob.id },
      revision: 4,
    })
  })

  it('preselects the saved account and fallback, and saves them only when asked', async () => {
    vi.mocked(api.accountList).mockResolvedValue({ accounts: [alice, bob, vera], shared_with: [] })
    vi.mocked(api.launchDefaultsGet).mockResolvedValue({ revision: 2, defaults: { agent: 'claude', account_member_id: bob.id, fallback: { policy: 'off' } } })
    await open()
    await waitFor(() => expect(api.agentList).toHaveBeenCalledWith(bob.id))
    await waitFor(() => expect(launchButton().disabled).toBe(false))
    fireEvent.click(launchButton())
    await waitFor(() => expect(api.runLaunch).toHaveBeenCalledWith({ workspace_id: workspace.id, harness: 'claude', mode: 'acp', account_member_id: bob.id, no_fallback: true }))
    await waitFor(() => expect(api.launchDefaultsSet).toHaveBeenCalledTimes(1))
    const saved = vi.mocked(api.launchDefaultsSet).mock.calls[0][0].defaults
    expect(saved?.account_member_id).toBe(bob.id)
    expect(saved?.fallback).toEqual({ policy: 'off' })
  })

  it('saves the account and fallback with Save as default', async () => {
    vi.mocked(api.accountList).mockResolvedValue({ accounts: [alice, bob], shared_with: [] })
    await open()
    await pickOption(accountSelect(), bob.display_name)
    fireEvent.click(screen.getByRole('button', { name: /^Fallback/ }))
    fireEvent.click(screen.getByRole('checkbox', { name: 'Fall back to another account' }))
    expect(screen.getByText('For every device.')).toBeDefined()
    fireEvent.click(screen.getByRole('button', { name: 'Save as default' }))
    await waitFor(() => expect(api.launchDefaultsSet).toHaveBeenCalledWith({ defaults: { account_member_id: bob.id, fallback: { policy: 'off' } }, revision: 0 }))
    expect(await screen.findByText('Saved for every device.')).toBeDefined()
    fireEvent.click(screen.getByRole('checkbox', { name: 'Fall back to another account' }))
    expect(screen.queryByText('Saved for every device.')).toBeNull()
  })

  it('names a saved account that is no longer shared, with the reason, and launches on your own', async () => {
    const reason = `permission denied: member ${bob.id} has not shared their account with you`
    vi.mocked(api.accountList).mockResolvedValue({ accounts: [alice, vera], shared_with: [] })
    vi.mocked(api.launchDefaultsGet).mockResolvedValue({
      revision: 2,
      defaults: { agent: 'claude', account_member_id: bob.id },
      invalid: [{ field: 'account_member_id', value: bob.id, reason }],
    })
    await open()
    await openNotes()
    expect(await screen.findByText('Saved defaults not used')).toBeDefined()
    expect(screen.getByText((_, node) => node?.tagName === 'LI' && node.textContent === `Account ${bob.id}: ${reason}`)).toBeDefined()
    fireEvent.click(launchButton())
    await waitFor(() => expect(api.runLaunch).toHaveBeenCalledWith({ workspace_id: workspace.id, harness: 'claude', mode: 'acp' }))
  })
})

describe('saved launch defaults across devices', () => {
  beforeEach(() => {
    useStore.setState({ capabilities: { gateway: 'remote', methods: ['*'], ws: [] }, launchDefaults: {} })
  })

  it('reads the saved choices again on each open, so another device\'s save wins', async () => {
    vi.mocked(api.agentList).mockResolvedValue([claude(), agentInfo({ name: 'codex', display_name: 'Codex', login_found: true })])
    useLaunchDefaults.setState({ result: { revision: 1, defaults: { agent: 'codex' } }, error: null })
    vi.mocked(api.launchDefaultsGet).mockResolvedValue({ revision: 2, defaults: { agent: 'claude' } })
    await open()
    expect(chosenAgent().getAttribute('aria-label')).toBe('Claude Code')
  })

  it('switches to the saved account before picking the saved agent there', async () => {
    vi.mocked(api.accountList).mockResolvedValue({ accounts: [alice, bob], shared_with: [] })
    vi.mocked(api.agentList).mockImplementation(async (account?: string) => account === bob.id
      ? [claude(), agentInfo({ name: 'codex', display_name: 'Codex', login_found: true })]
      : [claude()])
    vi.mocked(api.launchDefaultsGet).mockResolvedValue({ revision: 1, defaults: { agent: 'codex', account_member_id: bob.id } })
    renderDialog()
    await waitFor(() => expect(chosenAgent().getAttribute('aria-label')).toBe('Codex'))
  })

  it('saves the Run tab\'s fallback without the account it runs on', async () => {
    vi.mocked(api.accountList).mockResolvedValue({ accounts: [alice, bob, vera], shared_with: [] })
    await open()
    fireEvent.click(screen.getByRole('button', { name: /^Fallback/ }))
    fireEvent.click(screen.getByRole('checkbox', { name: new RegExp(`^${vera.display_name}`) }))
    fireEvent.click(screen.getByRole('button', { name: 'Save as default' }))
    await waitFor(() => expect(api.launchDefaultsSet).toHaveBeenCalledWith({ defaults: { account_member_id: '', fallback: { policy: 'ordered', order: [bob.id] } }, revision: 0 }))
  })
})

describe('login', () => {
  const logins = [
    { id: 'default', name: 'default', kind: 'subscription' as const, automatic: false, shared: true, position: 0 },
    { id: 'lgn-work0000001', name: 'work', kind: 'subscription' as const, automatic: true, shared: true, position: 1 },
    { id: 'lgn-console0001', name: 'console', kind: 'console' as const, organization_name: 'Alice API', per_use: true, automatic: true, shared: true, position: 2 },
  ]
  beforeEach(() => {
    useStore.getState().setCapabilities({ gateway: 'remote', methods: ['*'], ws: [] })
    useStore.setState({ info: { ...serverInfo, features: ['logins'] } })
    vi.mocked(api.agentLoginState).mockResolvedValue({ agent: 'claude', logins: [logins[0]!] })
  })

  it('offers no login and reads none on a server without added logins', async () => {
    useStore.setState({ info: { ...serverInfo, features: [] } })
    vi.mocked(api.agentLoginState).mockClear()
    vi.mocked(api.agentLoginState).mockResolvedValue({ agent: 'claude', logins: logins })
    await open()
    setTask('old server')
    fireEvent.click(launchButton())
    await waitFor(() => expect(api.runLaunch).toHaveBeenCalled())
    expect(screen.queryByRole('combobox', { name: 'Login' })).toBeNull()
    expect(api.agentLoginState).not.toHaveBeenCalled()
    expect(vi.mocked(api.runLaunch).mock.calls[0]![0]).not.toHaveProperty('login')
  })

  it('shows the Login field to a member with one login and sends no login on Automatic', async () => {
    await open()
    expect((await screen.findByRole('combobox', { name: 'Login' })).textContent).toContain('Automatic')
    setTask('one login')
    fireEvent.click(launchButton())
    await waitFor(() => expect(api.runLaunch).toHaveBeenCalled())
    expect(vi.mocked(api.runLaunch).mock.calls[0]![0]).not.toHaveProperty('login')
  })

  it('says before Launch that a lone login with Automatic off refuses a session that names none', async () => {
    vi.mocked(api.agentLoginState).mockResolvedValue({ agent: 'claude', logins: [{ ...logins[0]!, automatic: false }] })
    const view = renderDialog()
    await openNotes()
    const note = (await screen.findByText(/^Your only login has Automatic off/)).closest('[role="status"]')!
    expect(note.textContent).toBe('Your only login has Automatic off, so a launch that names no login is refused.Turn Automatic on, on Agents or with cloudfield agent logins auto default on.')
    view.unmount()

    vi.mocked(api.agentLoginState).mockResolvedValue({ agent: 'claude', logins: [{ ...logins[0]!, automatic: true }] })
    await open()
    expect(screen.queryByText(/^Your only login has Automatic off/)).toBeNull()
  })

  it('shows Fallback as before logins to a member with one login, on a server with them or without', async () => {
    vi.mocked(api.accountList).mockResolvedValue({ accounts: [alice, bob], shared_with: [] })
    for (const features of [['logins'], []]) {
      useStore.setState({ info: { ...serverInfo, features } })
      const view = renderDialog()
      await waitFor(() => expect(launchButton().disabled).toBe(false))
      showOptions()
      const fallback = screen.getByRole('button', { name: /^Fallback/ })
      expect(fallback.textContent).toBe('FallbackAutomatic, ifAliceruns out')
      fireEvent.click(fallback)
      fireEvent.click(screen.getByRole('checkbox', { name: new RegExp(`^${bob.display_name}`) }))
      expect(fallback.textContent).toBe('FallbackOff, ifAliceruns out')
      expect(screen.getByRole('checkbox', { name: 'Fall back to another account' }).getAttribute('aria-checked')).toBe('true')
      view.unmount()
      useStore.setState({ launchDraft: null })
    }
  })

  it('says nothing of a failed login read to a member who has not added a login, and says it once several were read', async () => {
    vi.mocked(api.agentLoginState).mockRejectedValue(new Error('agent.login.list: server unreachable: dial tcp: connection refused'))
    await open()
    await waitFor(() => expect(api.agentLoginState).toHaveBeenCalled())
    await act(async () => {})
    expect(screen.queryByText('Your logins could not be read.')).toBeNull()
    cleanup()

    vi.mocked(api.agentLoginState).mockResolvedValue({ agent: 'claude', logins: logins })
    render(<LaunchHost />)
    showOptions()
    await screen.findByRole('combobox', { name: 'Login' })
    setTask('several logins')
    await userEvent.keyboard('{Escape}')
    await waitFor(() => expect(screen.queryByLabelText('Task')).toBeNull())
    vi.mocked(api.agentLoginState).mockRejectedValue(new Error('agent.login.list: server unreachable: dial tcp: connection refused'))
    act(() => useStore.getState().openLaunch())
    await openNotes()
    expect((await screen.findByText('Your logins could not be read.')).closest('[role="alert"]')!.textContent).toContain('agent.login.list: server unreachable: dial tcp: connection refused')
  })

  it('starts automatically, says in full which login billed per use it can reach, and sends a login only when one is picked', async () => {
    vi.mocked(api.agentLoginState).mockResolvedValue({ agent: 'claude', logins: logins })
    await open()
    const picker = await screen.findByRole('combobox', { name: 'Login' })
    expect(picker.textContent).toContain('Automatic')
    expect(screen.queryByText(/^Starts on/)).toBeNull()
    await openNotes()
    expect(screen.getByText(/^Can move to/).textContent).toBe('Can move to console, billed per use to Alice API.')
    // The switch in the panel is the one control for moving; with no other account there is no Fallback to open.
    expect(screen.getByRole('checkbox', { name: 'Move to another login when one runs out' })).toBeDefined()
    expect(screen.queryByRole('button', { name: /^Fallback/ })).toBeNull()
    const menu = await openSelect(picker)
    // Wider than the pill, so the options' details fit.
    expect(menu.className).toContain('w-72')
    expect(within(menu).getByRole('option', { name: 'Automatic' }).textContent).toBe('AutomaticTries work first')
    expect(within(menu).getByRole('option', { name: 'console' }).textContent).toBe('consoleConsole / billed per use')
    expect(within(menu).getByRole('option', { name: 'default' }).textContent).toBe('defaultSubscription / Automatic off')
    fireEvent.keyDown(within(menu).getByRole('option', { name: 'Automatic' }), { key: 'Escape' })
    await pickOption(picker, 'console')
    expect(picker.textContent).toContain('console')
    expect(screen.getByText(/is billed per use to/).textContent).toBe('console is billed per use to Alice API.')
    expect(screen.getByText(/^No usage windows/).textContent).toBe("No usage windows: it moves on only if Anthropic reports it out of credit; otherwise it stops with Anthropic's error.")
    showOptions()
    expect(screen.getByRole('checkbox', { name: 'Move to another login when one runs out' })).toBeDefined()
    expect(screen.queryByText(/^Can move to/)).toBeNull()
    setTask('on console')
    fireEvent.click(launchButton())
    await waitFor(() => expect(api.runLaunch).toHaveBeenCalledWith(expect.objectContaining({ login: 'lgn-console0001' })))
  })

  it('says Billed per use in the panel while the launch can reach a login billed per use', async () => {
    vi.mocked(api.agentLoginState).mockResolvedValue({ agent: 'claude', logins: logins })
    await open()
    const picker = await screen.findByRole('combobox', { name: 'Login' })
    const summary = () => document.querySelector('[data-slot=launch-options]')?.textContent
    await openNotes()
    expect(summary()).toContain('Billed per use')
    await pickOption(picker, 'work')
    expect(summary()).toContain('Billed per use')
    showOptions()
    fireEvent.click(screen.getByRole('checkbox', { name: 'Move to another login when one runs out' }))
    expect(summary()).not.toContain('Billed per use')
    await pickOption(picker, 'console')
    expect(summary()).toContain('Billed per use')
  })

  it('keeps the Login pill in the options row and what it costs in sight in the panel, and the switch for moving inside it', async () => {
    atViewport(390, { pointer: 'coarse' })
    vi.mocked(api.agentLoginState).mockResolvedValue({ agent: 'claude', logins: logins })
    await open({ options: false })
    const more = () => screen.getByRole('button', { name: /^Account:/ })
    const picker = await screen.findByRole('combobox', { name: 'Login' })
    expect(picker.closest('[data-slot="launch-options"]')).not.toBeNull()
    expect(more().getAttribute('aria-expanded')).toBe('false')
    await openNotes()
    expect(screen.getByText(/^Can move to/).textContent).toBe('Can move to console, billed per use to Alice API.')
    expect(screen.queryByRole('checkbox', { name: 'Move to another login when one runs out' })).toBeNull()
    fireEvent.click(more())
    const moves = screen.getByRole('checkbox', { name: 'Move to another login when one runs out' })
    const follows = (a: Node, b: Node) => Boolean(a.compareDocumentPosition(b) & Node.DOCUMENT_POSITION_FOLLOWING)
    expect(follows(more(), moves)).toBe(true)
    fireEvent.click(moves)
    expect(screen.getByText('Starts on your first automatic login, even at its limit, and stays on it: it never moves to console.')).toBeDefined()
    expect(screen.getAllByRole('combobox', { name: 'Login' })).toHaveLength(1)
    expect(screen.getAllByRole('checkbox', { name: 'Move to another login when one runs out' })).toHaveLength(1)
  })

  it('puts the one switch for moving under its line, which marks billing only where billing applies', async () => {
    vi.mocked(api.agentLoginState).mockResolvedValue({ agent: 'claude', logins: logins })
    await open()
    const moves = await screen.findByRole('checkbox', { name: 'Move to another login when one runs out' })
    expect(moves.getAttribute('aria-checked')).toBe('true')
    await openNotes()
    expect(screen.getByText(/^Can move to/).closest('p')!.querySelector('svg')).not.toBeNull()
    expect(screen.getByText('For every device. The login is not saved.')).toBeDefined()
    fireEvent.click(moves)
    // One sentence, with no coins icon, since nothing is billed.
    expect(screen.getByText('Starts on your first automatic login, even at its limit, and stays on it: it never moves to console.').querySelector('svg')).toBeNull()
    expect(screen.queryByText(/^Can move to/)).toBeNull()
    fireEvent.click(moves)
    expect(moves.getAttribute('aria-checked')).toBe('true')
    await pickOption(screen.getByRole('combobox', { name: 'Login' }), 'work')
    expect(screen.getByText(/^Can move to/).textContent).toBe('Can move to console, billed per use to Alice API.')
    showOptions()
    fireEvent.click(screen.getByRole('checkbox', { name: 'Move to another login when one runs out' }))
    setTask('stays on work')
    fireEvent.click(launchButton())
    await waitFor(() => expect(api.runLaunch).toHaveBeenCalledWith(expect.objectContaining({ login: 'lgn-work0000001', no_fallback: true })))
  })

  it('names your account as the payer of a login billed per use whose sign-in named no organisation', async () => {
    vi.mocked(api.agentLoginState).mockResolvedValue({ agent: 'claude', logins: [logins[0]!, logins[1]!, { ...logins[2]!, organization_name: undefined }] })
    await open()
    await openNotes()
    expect((await screen.findByText(/^Can move to/)).textContent).toBe('Can move to console, billed per use to your account.')
  })

  it("shows a login's limit in the menu when the dialog already read its usage", async () => {
    vi.mocked(api.agentLoginState).mockResolvedValue({ agent: 'claude', logins: logins })
    vi.mocked(api.accountList).mockResolvedValue({ accounts: [alice, bob], shared_with: [] })
    const resets = new Date(Date.now() + 40 * 3_600_000).toISOString()
    vi.mocked(api.accountUsage).mockImplementation(async (params = {}) => ({
      account_member_id: params.account_member_id ?? alice.id,
      providers: params.account_member_id ? [] : [{ provider: 'claude', status: 'ok', checked_at: resets, windows: [{ id: 'seven_day', label: '7 days', used_percent: 100, resets_at: resets }] }],
    }))
    await open()
    const picker = await screen.findByRole('combobox', { name: 'Login' })
    await waitFor(() => expect(api.accountUsage).toHaveBeenCalledWith({}))
    await act(async () => {})
    const menu = await openSelect(picker)
    expect(within(menu).getByRole('option', { name: 'default' }).textContent).toBe('defaultSubscription / Automatic off / At its limit (7 days), resets in 1d 16h')
    expect(within(menu).getByRole('option', { name: 'work' }).textContent).toBe('workSubscription')
    expect(api.accountUsage).not.toHaveBeenCalledWith(expect.objectContaining({ login: expect.anything() }))
  })

  it("reads your logins' usage with only your own account, for the menu and the help", async () => {
    const mine = [{ ...logins[0]!, automatic: true, usage_limit: 50 }, { ...logins[1]!, usage_credits: true }, logins[2]!]
    vi.mocked(api.agentLoginState).mockResolvedValue({ agent: 'claude', logins: mine })
    vi.mocked(api.accountUsage).mockClear().mockImplementation(async (params = {}) => ({
      account_member_id: alice.id, login: params.login,
      providers: [{ provider: 'claude', status: 'ok', checked_at: '2026-12-21T14:00:00Z', windows: [{ id: 'five_hour', label: '5 hours', used_percent: params.login ? 100 : 60 }] }],
    }))
    await open()
    const picker = await screen.findByRole('combobox', { name: 'Login' })
    await waitFor(() => expect(vi.mocked(api.accountUsage).mock.calls.map(([params]) => params)).toEqual([{}, { login: 'lgn-work0000001' }]))
    await act(async () => {})
    const menu = await openSelect(picker)
    expect(within(menu).getByRole('option', { name: 'default' }).textContent).toContain('At its 50% limit (5 hours)')
    expect(within(menu).getByRole('option', { name: 'work' }).textContent).toContain('At its limit (5 hours)')
    fireEvent.keyDown(menu, { key: 'Escape' })
    await pickOption(picker, 'default')
    await openNotes()
    expect(screen.getByText('At its 50% limit, so the session may start on your first other automatic login with usage left.')).toBeDefined()
    await pickOption(picker, 'work')
    expect(screen.getByText('At its limit, but set to use usage credits: the session starts here, and moves on or stops if Claude refuses.')).toBeDefined()
  })

  it('reads no usage with only your own account and its default login', async () => {
    vi.mocked(api.agentLoginState).mockResolvedValue({ agent: 'claude', logins: [{ ...logins[0]!, usage_limit: 50 }] })
    vi.mocked(api.accountUsage).mockClear()
    await open()
    await screen.findByRole('combobox', { name: 'Login' })
    await act(async () => {})
    expect(api.accountUsage).not.toHaveBeenCalled()
  })

  it('says nothing of a limit for a per-model window or a stale read, which the server does not start a session on', async () => {
    vi.mocked(api.agentLoginState).mockResolvedValue({ agent: 'claude', logins: logins })
    vi.mocked(api.accountList).mockResolvedValue({ accounts: [alice, bob], shared_with: [] })
    const resets = new Date(Date.now() + 40 * 3_600_000).toISOString()
    let status: 'ok' | 'stale' = 'ok'
    let windows = [{ id: 'seven_day', label: '7 days', used_percent: 40, resets_at: resets }, { id: 'seven_day_opus', label: '7 days (Opus)', used_percent: 97, resets_at: resets }]
    vi.mocked(api.accountUsage).mockImplementation(async (params = {}) => ({
      account_member_id: params.account_member_id ?? alice.id,
      providers: params.account_member_id ? [] : [{ provider: 'claude', status, checked_at: resets, windows }],
    }))
    const shows = async () => {
      const view = renderDialog()
      await waitFor(() => expect(api.accountUsage).toHaveBeenCalledWith({}))
      await act(async () => {})
      await pickOption(await screen.findByRole('combobox', { name: 'Login' }), 'default')
      await openNotes()
      const help = screen.getByText(/^At its limit|^Moves to your first other/).textContent
      view.unmount()
      return help
    }
    expect(await shows()).toBe('Moves to your first other automatic login with usage left when this one runs out.')
    status = 'stale'
    windows = [{ id: 'seven_day', label: '7 days', used_percent: 96, resets_at: resets }]
    expect(await shows()).toBe('Moves to your first other automatic login with usage left when this one runs out.')
  })

  it('sends no login for Automatic with several logins', async () => {
    vi.mocked(api.agentLoginState).mockResolvedValue({ agent: 'claude', logins: logins })
    await open()
    expect((await screen.findByRole('combobox', { name: 'Login' })).textContent).toContain('Automatic')
    setTask('automatic')
    fireEvent.click(launchButton())
    await waitFor(() => expect(api.runLaunch).toHaveBeenCalled())
    expect(vi.mocked(api.runLaunch).mock.calls[0]![0]).not.toHaveProperty('login')
  })

  it('keeps a picked login through a collapse and a reload', async () => {
    vi.mocked(api.agentLoginState).mockResolvedValue({ agent: 'claude', logins: logins })
    allowDraftStorage()
    useStore.getState().setIdentityKey('server/alice')
    const view = render(<LaunchHost />)
    showOptions()
    await pickOption(await screen.findByRole('combobox', { name: 'Login' }), 'work')
    setTask('on work')
    view.unmount()
    useStore.setState({ identityKey: null, launchDraft: null, route: { name: 'board', params: {} } })
    useStore.getState().setIdentityKey('server/alice')
    render(<LaunchHost />)
    act(() => useStore.getState().openLaunch())
    await waitFor(() => expect(launchButton().disabled).toBe(false))
    showOptions()
    expect((await screen.findByRole('combobox', { name: 'Login' })).textContent).toContain('work')
    fireEvent.click(launchButton())
    await waitFor(() => expect(api.runLaunch).toHaveBeenCalledWith(expect.objectContaining({ task: 'on work', login: 'lgn-work0000001' })))
  })

  it('refuses to launch a picked login while the list cannot be read again, or once it is gone', async () => {
    vi.mocked(api.agentLoginState).mockResolvedValue({ agent: 'claude', logins: logins })
    render(<LaunchHost />)
    showOptions()
    await pickOption(await screen.findByRole('combobox', { name: 'Login' }), 'work')
    setTask('on work')
    await userEvent.keyboard('{Escape}')
    await waitFor(() => expect(screen.queryByLabelText('Task')).toBeNull())

    const unreachable = 'agent.login.list: server unreachable: dial tcp 10.0.0.2:443: connect: connection refused'
    let fail = (_: Error) => {}
    vi.mocked(api.agentLoginState).mockReturnValue(new Promise((_, reject) => { fail = reject }))
    act(() => useStore.getState().openLaunch())
    await openNotes()
    expect(await screen.findByText('work: reading your logins…')).toBeDefined()
    expect(screen.queryByRole('combobox', { name: 'Login' })).toBeNull()
    expect(launchButton().disabled).toBe(true)
    await act(async () => fail(new Error(unreachable)))
    const failed = await screen.findByText(/^Your logins could not be read/)
    expect(failed.closest('[role="alert"]')!.textContent).toContain(`${unreachable} Launch waits for them, since you picked work.`)
    expect(launchButton().disabled).toBe(true)

    vi.mocked(api.agentLoginState).mockResolvedValue({ agent: 'claude', logins: [logins[0]!, logins[2]!] })
    fireEvent.click(screen.getByRole('button', { name: 'Retry login read' }))
    expect((await screen.findByText(/no login work any more/)).textContent).toBe('You have no login work any more. Pick another to launch.')
    expect(launchButton().disabled).toBe(true)
    await pickOption(screen.getByRole('combobox', { name: 'Login' }), 'Automatic')
    await waitFor(() => expect(launchButton().disabled).toBe(false))
    fireEvent.click(launchButton())
    await waitFor(() => expect(api.runLaunch).toHaveBeenCalled())
    expect(vi.mocked(api.runLaunch).mock.calls[0]![0]).not.toHaveProperty('login')
  })

  it('points a phone to the Login in the panel once the picked login is gone', async () => {
    atViewport(390, { pointer: 'coarse' })
    vi.mocked(api.agentLoginState).mockResolvedValue({ agent: 'claude', logins: logins })
    render(<LaunchHost />)
    await pickOption(await screen.findByRole('combobox', { name: 'Login' }), 'work')
    setTask('on work')
    await userEvent.keyboard('{Escape}')
    await waitFor(() => expect(screen.queryByLabelText('Task')).toBeNull())
    vi.mocked(api.agentLoginState).mockResolvedValue({ agent: 'claude', logins: [logins[0]!, logins[2]!] })
    act(() => useStore.getState().openLaunch())
    expect(await screen.findByText('Pick another login.')).toBeDefined()
  })

  it('offers turning automatic changes off and saving it with only your own account', async () => {
    vi.mocked(api.agentLoginState).mockResolvedValue({ agent: 'claude', logins: logins })
    await open()
    await screen.findByRole('combobox', { name: 'Login' })
    expect(screen.getByRole('button', { name: 'Save as default' })).toBeDefined()
    const moves = screen.getByRole('checkbox', { name: 'Move to another login when one runs out' })
    await openNotes()
    expect(screen.getByText('Can move to console, billed per use to Alice API.')).toBeDefined()
    fireEvent.click(moves)
    expect(screen.getByText('Starts on your first automatic login, even at its limit, and stays on it: it never moves to console.')).toBeDefined()
    expect(screen.queryByText(/^Can move to/)).toBeNull()
    await pickOption(screen.getByRole('combobox', { name: 'Login' }), 'work')
    expect(screen.getByText('Stays on this login: it never moves to console.')).toBeDefined()
    setTask('stay on work')
    fireEvent.click(launchButton())
    await waitFor(() => expect(api.runLaunch).toHaveBeenCalledWith(expect.objectContaining({ login: 'lgn-work0000001', no_fallback: true })))
  })

  it('says a picked login at its limit may start the session on the next one', async () => {
    vi.mocked(api.agentLoginState).mockResolvedValue({ agent: 'claude', logins: logins })
    vi.mocked(api.accountList).mockResolvedValue({ accounts: [alice, bob], shared_with: [] })
    const resets = new Date(Date.now() + 40 * 3_600_000).toISOString()
    vi.mocked(api.accountUsage).mockImplementation(async (params = {}) => ({
      account_member_id: params.account_member_id ?? alice.id,
      providers: params.account_member_id ? [] : [{ provider: 'claude', status: 'ok', checked_at: resets, windows: [{ id: 'seven_day', label: '7 days', used_percent: 100, resets_at: resets }] }],
    }))
    await open()
    await waitFor(() => expect(api.accountUsage).toHaveBeenCalledWith({}))
    await pickOption(await screen.findByRole('combobox', { name: 'Login' }), 'default')
    await openNotes()
    expect(await screen.findByText('At its limit, so the session may start on your first other automatic login with usage left.')).toBeDefined()
  })

  it('says a picked login on usage credits starts the session at its limit, unless Claude refused it there', () => {
    const help = (over: Partial<AgentLogin>) =>
      loginNotes({ logins: [{ ...logins[0]!, automatic: true }, { ...logins[1]!, ...over }], value: 'lgn-work0000001', now: Date.parse('2026-12-21T14:00:00Z'), moves: true,
        usage: { 'lgn-work0000001': { provider: 'claude', status: 'ok', checked_at: '2026-12-21T14:00:00Z', windows: [{ id: 'five_hour', label: '5 hours', used_percent: 100 }] } } }).map((item) => item.title)
    expect(help({ usage_credits: true })).toEqual(['At its limit, but set to use usage credits: the session starts here, and moves on or stops if Claude refuses.'])
    expect(help({ usage_credits: true, credits_refused_until: '2026-12-21T14:10:00Z' })).toEqual(['At its limit, so the session may start on your first other automatic login with usage left.'])
  })

  it("says a picked login at its own usage limit may start the session on the next one, usage credits or not", () => {
    const help = (over: Partial<AgentLogin>) =>
      loginNotes({ logins: [{ ...logins[0]!, automatic: true }, { ...logins[1]!, ...over }], value: 'lgn-work0000001', now: Date.parse('2026-12-21T14:00:00Z'), moves: true,
        usage: { 'lgn-work0000001': { provider: 'claude', status: 'ok', checked_at: '2026-12-21T14:00:00Z', windows: [{ id: 'five_hour', label: '5 hours', used_percent: 60 }] } } }).map((item) => item.title)
    for (const usage_credits of [false, true]) {
      expect(help({ usage_credits, usage_limit: 60 })).toEqual(['At its 60% limit, so the session may start on your first other automatic login with usage left.'])
    }
    expect(help({ usage_limit: 65 })).toEqual(['Moves to your first other automatic login with usage left when this one runs out.'])
  })

  describe('with a model that has a limit of its own', () => {
    const at = '2026-12-21T14:00:00Z'
    const read = (windows: UsageWindow[], status: UsageProvider['status'] = 'ok'): UsageProvider => ({ provider: 'claude', status, checked_at: at, windows })
    const general = (used_percent: number): UsageWindow => ({ id: 'five_hour', label: '5 hours', used_percent })
    const opus = (used_percent: number): UsageWindow => ({ id: 'seven_day_opus', label: '7 days (Opus)', model: 'Opus', used_percent })
    const own: AgentLogin[] = [{ ...logins[0]!, automatic: true }, { ...logins[1]!, automatic: true }]
    const alone = [{ ...own[0]!, automatic: false }, own[1]!]
    const show = (props: Partial<Parameters<typeof loginNotes>[0]>) =>
      render(<NotesDrawer openOn="notes" notes={loginNotes({
        logins: own, value: 'lgn-work0000001', now: Date.parse(at), moves: true, model: 'opus',
        usage: { default: read([general(5), opus(5)]), 'lgn-work0000001': read([general(10), opus(100)]) }, ...props,
      })} />)

    it.each<[string, Partial<Parameters<typeof loginNotes>[0]>, string]>([
      ['out of it', {}, 'At its Opus limit, so the session may start on your first other automatic login with usage left.'],
      ['at its own usage limit', { logins: [own[0]!, { ...own[1]!, usage_limit: 60 }], usage: { 'lgn-work0000001': read([general(10), opus(65)]) } }, 'At its 60% Opus limit, so the session may start on your first other automatic login with usage left.'],
      ['on usage credits', { logins: [own[0]!, { ...own[1]!, usage_credits: true }] }, 'At its Opus limit, but set to use usage credits: the session starts here, and moves on or stops if Claude refuses.'],
      ['on usage credits Claude refused', { logins: [own[0]!, { ...own[1]!, usage_credits: true, credits_refused_until: '2026-12-21T14:10:00Z' }] }, 'At its Opus limit, so the session may start on your first other automatic login with usage left.'],
      ['with another account to go to', { logins: alone, otherAccounts: true }, 'At its Opus limit, and you have no other automatic login, so the session may start on another account with usage left.'],
      ['with no other login', { logins: alone }, 'Launch may be refused: at its Opus limit, and you have no other automatic login.'],
      ['at every limit, with no other login', { logins: alone, usage: { 'lgn-work0000001': read([general(100), opus(100)]) } }, 'Launch may be refused: at its limit, and you have no other automatic login.'],
      ['at its own usage limit, with no other login', { logins: [alone[0]!, { ...own[1]!, usage_limit: 60 }], usage: { 'lgn-work0000001': read([general(10), opus(65)]) } }, 'At its 60% Opus limit, but you have no other automatic login, so the session starts here.'],
      ['at every limit', { usage: { 'lgn-work0000001': read([general(100), opus(100)]) } }, 'At its limit, so the session may start on your first other automatic login with usage left.'],
      ['with another model asked for', { model: 'sonnet' }, 'Moves to your first other automatic login with usage left when this one runs out.'],
      ['with no model asked for', { model: '' }, 'Moves to your first other automatic login with usage left when this one runs out.'],
    ])('says what a picked login %s does', (_, props, words) => {
      show(props)
      expect(screen.getByText(words).closest('[role=status]')!.getAttribute('data-tone')).toBe(words.startsWith('Launch may be refused') ? 'warning' : 'neutral')
      expect(screen.queryByText(/no login has/)).toBeNull()
    })

    it('explains a refusal only on the skipped login, while it still applies to that model', () => {
      const until = '2026-12-21T14:30:00Z'
      const logins = [own[0]!, { ...own[1]!, model_refusals: { fable: { until } } }]
      const props = { logins, model: 'claude-fable-5-1[1m]' }
      const { unmount } = show(props)
      expect(screen.getByText('At its Fable limit: Claude refused a launch here. Skipped for Fable for 30 minutes.')).toBeDefined()
      unmount()
      for (const change of [{ value: 'default' }, { model: 'opus' }, { now: Date.parse(until) }, { moves: false }]) {
        const result = show({ ...props, ...change })
        expect(screen.queryByText(/Claude refused a launch/)).toBeNull()
        result.unmount()
      }
      show({ value: '', logins: [{ ...own[0]!, model_refusals: { opus: { until, known_reset: true } } }, own[1]!] })
      expect(screen.getByText(/^At its Opus limit: Claude refused a launch here. Skipped for Opus until /)).toBeDefined()
    })

    describe('and a login billed per use', () => {
      const costs = 'Can only start on a login billed per use: no subscription login has Opus usage left.'
      const three: AgentLogin[] = [...own, { ...logins[2]!, automatic: true, organization_name: 'Test Org' }]
      const out = { default: read([general(97)]), 'lgn-work0000001': read([general(10), opus(100)]) }
      const consoleID = three[2]!.id
      const starts = (props: Partial<Parameters<typeof loginNotes>[0]>) => show({ logins: three, usage: out, ...props })

      it.each([['lgn-work0000001'], ['default'], ['']])('says it starts there with login %j picked', (value) => {
        starts({ value })
        expect(screen.getByText(costs).closest('[role=status]')!.nextElementSibling!.textContent).toBe('Billed per useCan move to console, billed per use to Test Org.')
        expect(screen.queryByText(/^(At its|Moves to|Can start)/)).toBeNull()
      })

      it('does not predict per-use billing from a remembered refusal alone', () => {
        const until = '2026-12-21T14:30:00Z'
        starts({ value: '', logins: [{ ...three[0]!, model_refusals: { opus: { until } } }, ...three.slice(1)],
          usage: { ...out, default: read([general(25)]) } })
        expect(screen.queryByText(costs)).toBeNull()
      })

      it('keeps naming every login it can bill', () => {
        const personal: AgentLogin = { ...three[2]!, id: 'lgn-console0002', name: 'personal', organization_name: 'Home Org' }
        const { unmount } = starts({ logins: [...three, personal] })
        expect(screen.getByText(costs).closest('[role=status]')!.nextElementSibling!.textContent).toBe('Billed per useCan move to console or personal, billed per use to Test Org or Home Org.')
        unmount()
        starts({ logins: [three[2]!, personal, ...own], value: '' })
        expect(screen.getByText(costs)).toBeDefined()
        expect(screen.getByText('Can start on console, billed per use to Test Org.')).toBeDefined()
        expect(screen.getByText('Can move to personal, billed per use to Home Org.')).toBeDefined()
      })

      const consoleDefault: AgentLogin = { ...own[0]!, kind: 'console', per_use: true }
      it.each<[string, AgentLogin[], boolean]>([
        ['a default Console login', [consoleDefault, own[1]!], true],
        ['only an added Console login', three, false],
      ])('goes by what an Isolated session can run on: %s', async (_, isolatedLogins, said) => {
        useStore.setState({ info: { ...serverInfo, features: ['logins', 'permission'] } })
        vi.mocked(api.launchDefaultsGet).mockResolvedValue({ revision: 1, defaults: { permission: 'isolated' } })
        vi.mocked(api.agentLoginState).mockImplementation(async (_, workspaceID) => ({ agent: 'claude', logins: isolatedLogins, ...(workspaceID === workspace.id && { paid_by: '' }) }))
        vi.mocked(api.accountUsage).mockImplementation(async (params = {}) => ({ account_member_id: alice.id, login: params.login, providers: [params.login ? out['lgn-work0000001'] : out.default] }))
        await open()
        await screen.findByRole('combobox', { name: 'Login' })
        await waitFor(() => expect(sandboxTier('Isolated').getAttribute('aria-checked')).toBe('true'))
        await chooseModel(screen.getByRole('combobox', { name: 'Model' }), 'opus')
        await openNotes()
        if (said) expect(await screen.findByText(costs)).toBeDefined()
        else {
          await act(async () => {})
          expect(screen.queryByText(costs)).toBeNull()
        }
      })

      it.each<[string, Partial<Parameters<typeof loginNotes>[0]>]>([
        ['a login is unread', { usage: { 'lgn-work0000001': out['lgn-work0000001'] } }],
        ['a login on credits takes it', { logins: [{ ...three[0]!, usage_credits: true }, three[1]!, three[2]!] }],
        ['a later login on credits takes it', { logins: [three[1]!, three[2]!, { ...three[0]!, usage_credits: true }] }],
        ['a subscription has the model left', { usage: { ...out, default: read([general(5)]) } }],
        ['only the general limits are reached', { usage: { default: read([general(97)]), 'lgn-work0000001': read([general(97), opus(5)]) } }],
        ["a login is held only by its owner's limit", { logins: [{ ...three[0]!, usage_limit: 60 }, three[1]!, three[2]!], usage: { ...out, default: read([general(65)]) } }],
        ['another account may serve', { otherAccounts: true }],
        ['the session stays on its login', { moves: false }],
        ['the login billed per use is not automatic', { logins: [three[0]!, three[1]!, { ...three[2]!, automatic: false }] }],
        ['the login billed per use has a problem', { logins: [three[0]!, three[1]!, { ...three[2]!, problem: 'signed out' }] }],
        ['the login billed per use is picked', { value: consoleID }],
        ['no model is asked for', { model: '' }],
      ])('does not say so when %s', (_, props) => {
        starts(props)
        expect(screen.queryByText(/no subscription login has/)).toBeNull()
      })

      it('names what is billed right under the warning, ahead of the other notes', async () => {
        vi.mocked(api.launchDefaultsGet).mockResolvedValue({ revision: 1, defaults: {}, invalid: [{ field: 'permission', value: 'x', reason: 'not offered here' }] })
        vi.mocked(api.agentLoginState).mockImplementation(async () => ({ agent: 'claude', logins: three, paid_by: '' }))
        vi.mocked(api.accountUsage).mockImplementation(async (params = {}) => ({ account_member_id: alice.id, login: params.login, providers: [params.login ? out['lgn-work0000001'] : out.default] }))
        await open()
        await screen.findByRole('combobox', { name: 'Login' })
        await waitFor(() => expect(document.querySelector('[data-slot=notes-title]')?.textContent).toBe('Saved defaults not used'))
        await chooseModel(screen.getByRole('combobox', { name: 'Model' }), 'opus')
        await waitFor(() => expect(document.querySelector('[data-slot=notes-title]')?.textContent).toBe(costs))
        await openNotes()
        const warning = screen.getByText(costs).closest('[role=status]')!
        expect(warning.nextElementSibling!.textContent).toBe('Billed per useCan move to console, billed per use to Test Org.')
        expect(warning.compareDocumentPosition(screen.getByText('Saved defaults not used')) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy()
      })

      it.each([['', true], ['a workspace or server variable signs the agent in', false]])('asks the server what pays in the workspace: %j', async (paid_by, said) => {
        vi.mocked(api.agentLoginState).mockImplementation(async (_, workspaceID) => ({ agent: 'claude', logins: three, ...(workspaceID === workspace.id && { paid_by }) }))
        vi.mocked(api.accountUsage).mockImplementation(async (params = {}) => ({ account_member_id: alice.id, login: params.login, providers: [params.login ? out['lgn-work0000001'] : out.default] }))
        await open()
        await screen.findByRole('combobox', { name: 'Login' })
        expect(api.agentLoginState).not.toHaveBeenCalledWith('claude', workspace.id)
        await chooseModel(screen.getByRole('combobox', { name: 'Model' }), 'opus')
        await waitFor(() => expect(api.agentLoginState).toHaveBeenCalledWith('claude', workspace.id))
        await act(async () => {})
        // On the closed line too, ahead of the quieter notes.
        expect(document.querySelector('[data-slot=notes-title]')!.textContent === costs).toBe(said)
        await openNotes()
        expect(screen.queryByText(costs) !== null).toBe(said)
      })
    })

    describe('and no login left to start on', () => {
      const refused = 'Launch may be refused: no login has Opus usage left.'
      const both = { default: read([general(10), opus(100)]), 'lgn-work0000001': read([general(10), opus(100)]) }
      const console: AgentLogin = { ...logins[2]!, automatic: true }
      const starts = (props: Partial<Parameters<typeof loginNotes>[0]>) => show({ value: 'default', usage: both, ...props })

      it.each([['default'], ['']])('says the launch may be refused with login %j picked', (value) => {
        starts({ value })
        expect(screen.getByText(refused)).toBeDefined()
        expect(screen.queryByText(/^At its/)).toBeNull()
      })

      it.each<[string, Partial<Parameters<typeof loginNotes>[0]>, string?]>([
        ['work has Opus left', { usage: { ...both, 'lgn-work0000001': read([general(10), opus(5)]) } }, 'At its Opus limit, so the session may start on your first other automatic login with usage left.'],
        ['work is unread', { usage: { default: both.default } }, 'At its Opus limit, so the session may start on your first other automatic login with usage left.'],
        ['work is on usage credits', { logins: [own[0]!, { ...own[1]!, usage_credits: true }] }, 'At its Opus limit, so the session may start on your first other automatic login with usage left.'],
        ['a login billed per use is eligible', { logins: [...own, console] }, 'Can only start on a login billed per use: no subscription login has Opus usage left.'],
        ['another account is offered', { otherAccounts: true }, 'At its Opus limit, so the session may start on your first other automatic login with usage left.'],
        ['another account is offered, with Automatic', { otherAccounts: true, value: '' }],
        ['the start is only at its general limit', { usage: { ...both, default: read([general(97), opus(5)]) } }, 'At its limit, so the session may start on your first other automatic login with usage left.'],
        ['it is the only automatic login', { logins: [own[0]!, { ...own[1]!, automatic: false }] }, 'Launch may be refused: at its Opus limit, and you have no other automatic login.'],
        ['the session stays on its login', { moves: false }, 'Stays on this login.'],
      ])('does not say so when %s', (_, props, words) => {
        starts(props)
        expect(screen.queryByText(refused)).toBeNull()
        if (words) expect(screen.getByText(words)).toBeDefined()
      })

      it('asks the server what pays before it says so', async () => {
        vi.mocked(api.agentLoginState).mockImplementation(async (_, workspaceID) => ({ agent: 'claude', logins: own, ...(workspaceID === workspace.id && { paid_by: '' }) }))
        vi.mocked(api.accountUsage).mockImplementation(async (params = {}) => ({ account_member_id: alice.id, login: params.login, providers: [both.default] }))
        await open()
        await screen.findByRole('combobox', { name: 'Login' })
        await chooseModel(screen.getByRole('combobox', { name: 'Model' }), 'opus')
        await waitFor(() => expect(document.querySelector('[data-slot=notes-title]')?.textContent).toBe(refused))
        await openNotes()
        expect(screen.getByText(refused)).toBeDefined()
        expect(launchButton('Model opus').disabled).toBe(false)
      })

      it.each<[string, AgentLogin[], string]>([
        ['an added Console login first', [{ ...console, position: 0 }, own[0]!], refused],
        ['a login with a problem first', [{ ...own[1]!, id: 'lgn-console0002', kind: 'console', per_use: true, problem: 'signed out' }, own[0]!], refused],
      ])('starts from the first login that can run an Isolated session: %s', (_, isolatedLogins, words) => {
        starts({ logins: isolatedLogins, value: '', isolated: true })
        expect(screen.getByText(words)).toBeDefined()
      })
    })

    describe('and what pays in the workspace', () => {
      const variable = 'a workspace or server variable signs the agent in'
      const spent = read([general(10), opus(100)])
      it.each<[string, string | undefined, Partial<AgentLogin>, string]>([
        ['a variable pays, on credits', variable, { usage_credits: true }, 'work'],
        ['a variable pays', variable, {}, 'work'],
        ['a variable pays, with Automatic', variable, {}, 'Automatic'],
        ['the server does not say', undefined, { usage_credits: true }, 'work'],
      ])('says nothing of the model where %s', async (_, paid_by, over, pick) => {
        vi.mocked(api.agentLoginState).mockImplementation(async (_, workspaceID) => ({ agent: 'claude', logins: [own[0]!, { ...own[1]!, ...over }], ...(workspaceID === workspace.id && { paid_by }) }))
        vi.mocked(api.accountUsage).mockImplementation(async (params = {}) => ({ account_member_id: alice.id, login: params.login, providers: [spent] }))
        await open()
        const picker = await screen.findByRole('combobox', { name: 'Login' })
        if (pick !== 'Automatic') await pickOption(picker, pick)
        await chooseModel(screen.getByRole('combobox', { name: 'Model' }), 'opus')
        await waitFor(() => expect(api.agentLoginState).toHaveBeenCalledWith('claude', workspace.id))
        await act(async () => {})
        if (pick !== 'Automatic') {
          await openNotes()
          expect(screen.getByText('Moves to your first other automatic login with usage left when this one runs out.')).toBeDefined()
        }
        expect(screen.queryByText(/Opus/)).toBeNull()
        const menu = await openSelect(picker)
        expect(within(menu).getByRole('option', { name: 'work' }).textContent).toBe('workSubscription')
      })

      it('says in the menu which login is out of the model once nothing else pays', async () => {
        vi.mocked(api.agentLoginState).mockImplementation(async () => ({ agent: 'claude', logins: own, paid_by: '' }))
        vi.mocked(api.accountUsage).mockImplementation(async (params = {}) => ({ account_member_id: alice.id, login: params.login, providers: [params.login ? spent : read([general(5), opus(5)])] }))
        await open()
        const picker = await screen.findByRole('combobox', { name: 'Login' })
        await chooseModel(screen.getByRole('combobox', { name: 'Model' }), 'opus')
        await waitFor(() => expect(api.agentLoginState).toHaveBeenCalledWith('claude', workspace.id))
        await act(async () => {})
        const menu = await openSelect(picker)
        expect(within(menu).getByRole('option', { name: 'work' }).textContent).toBe('workSubscription / At its limit (7 days (Opus))')
        expect(within(menu).getByRole('option', { name: 'default' }).textContent).toBe('defaultSubscription')
      })

      it('warns of a lone login out of the model ahead of the note on a continued branch', async () => {
        useStore.setState({ info: { ...serverInfo, features: ['logins', 'branch-start'] }, launchDraft: draft({ model: 'opus', start: { name: 'orders', continue: true } }) })
        vi.mocked(api.agentLoginState).mockImplementation(async () => ({ agent: 'claude', logins: alone, paid_by: '' }))
        vi.mocked(api.accountUsage).mockImplementation(async (params = {}) => ({ account_member_id: alice.id, login: params.login, providers: [spent] }))
        await open()
        await pickOption(await screen.findByRole('combobox', { name: 'Login' }), 'work')
        await waitFor(() => expect(document.querySelector('[data-slot=notes-title]')?.textContent).toBe('Launch may be refused: at its Opus limit, and you have no other automatic login.'))
        await openNotes()
        expect(screen.getByText(/^Separate checkout/)).toBeDefined()
      })
    })

    it('goes by the model chosen in the form', async () => {
      vi.mocked(api.agentLoginState).mockResolvedValue({ agent: 'claude', logins: own, paid_by: '' })
      vi.mocked(api.accountUsage).mockImplementation(async (params = {}) => ({ account_member_id: alice.id, login: params.login, providers: [read([general(10), opus(params.login ? 100 : 5)])] }))
      await open()
      await pickOption(await screen.findByRole('combobox', { name: 'Login' }), 'work')
      await openNotes()
      expect(screen.queryByText(/^At its Opus limit/)).toBeNull()
      await chooseModel(screen.getByRole('combobox', { name: 'Model' }), 'opus')
      expect(await screen.findByText(/^At its Opus limit/)).toBeDefined()
    })
  })

  it.each([
    ['its own limit', 60, 65, 'At its 60% limit'],
    ['the plan limit', 100, 97, 'At its limit'],
  ])('says a picked login at %s starts the session where no other automatic login can', async (_, usage_limit, used, at) => {
    const only = [{ ...logins[0]!, automatic: false }, { ...logins[1]!, automatic: true, usage_limit }]
    vi.mocked(api.agentLoginState).mockResolvedValue({ agent: 'claude', logins: only })
    vi.mocked(api.accountUsage).mockImplementation(async (params = {}) => ({
      account_member_id: alice.id, login: params.login,
      providers: [{ provider: 'claude', status: 'ok', checked_at: '2026-12-21T14:00:00Z', windows: [{ id: 'five_hour', label: '5 hours', used_percent: params.login ? used : 10 }] }],
    }))
    await open()
    await pickOption(await screen.findByRole('combobox', { name: 'Login' }), 'work')
    await openNotes()
    expect(await screen.findByText(`${at}, but you have no other automatic login, so the session starts here.`)).toBeDefined()
  })

  it('says a picked login at its limit may start the session on another account where only that can take it', async () => {
    vi.mocked(api.agentLoginState).mockResolvedValue({ agent: 'claude', logins: [{ ...logins[0]!, automatic: true, usage_limit: 60 }, { ...logins[1]!, automatic: false }] })
    vi.mocked(api.accountList).mockResolvedValue({ accounts: [alice, bob], shared_with: [] })
    vi.mocked(api.accountUsage).mockImplementation(async (params = {}) => ({
      account_member_id: params.account_member_id ?? alice.id,
      providers: [{ provider: 'claude', status: 'ok', checked_at: '2026-12-21T14:00:00Z', windows: [{ id: 'five_hour', label: '5 hours', used_percent: 65 }] }],
    }))
    await open()
    await pickOption(await screen.findByRole('combobox', { name: 'Login' }), 'default')
    await openNotes()
    expect(await screen.findByText('At its 60% limit, and you have no other automatic login, so the session may start on another account with usage left.')).toBeDefined()
    showOptions()
    fireEvent.click(screen.getByRole('button', { name: /^Fallback/ }))
    fireEvent.click(within(screen.getByRole('list', { name: 'Fallback accounts' })).getByRole('checkbox', { name: /^Bob/ }))
    expect(screen.getByText('At its 60% limit, but you have no other automatic login, so the session starts here.')).toBeDefined()
  })

  it('keeps only the other accounts\' order under Fallback with several logins, and saves what the switch holds', async () => {
    vi.mocked(api.agentLoginState).mockResolvedValue({ agent: 'claude', logins: logins })
    vi.mocked(api.accountList).mockResolvedValue({ accounts: [alice, bob], shared_with: [] })
    await open()
    await screen.findByRole('combobox', { name: 'Login' })
    const moves = screen.getByRole('checkbox', { name: 'Move to another login or account when one runs out' })
    expect(screen.getByText('For every device. The login is not saved.')).toBeDefined()
    const fallback = screen.getByRole('button', { name: /^Fallback accounts/ })
    expect(fallback.textContent).toBe('Fallback accounts Most usage left first, after your logins')
    expect(within(fallback).getByText('after your logins').className).toContain('whitespace-nowrap')
    fireEvent.click(fallback)
    expect(within(screen.getByRole('list', { name: 'Fallback accounts' })).getAllByRole('listitem')).toHaveLength(1)
    expect(screen.getAllByRole('checkbox', { name: /^Move to another/ })).toHaveLength(1)
    expect(screen.getByText("Moves at 95% usage at launch, unless the login uses usage credits, at the login's own lower limit, or at the vendor's limit mid-session.")).toBeDefined()
    fireEvent.click(moves)
    expect(screen.queryByRole('button', { name: /^Fallback/ })).toBeNull()
    setTask('stays put')
    fireEvent.click(launchButton())
    await waitFor(() => expect(api.runLaunch).toHaveBeenCalledWith(expect.objectContaining({ no_fallback: true })))
  })

  it('keeps moves between your own logins with every other account unticked, and saves and reads that back as your logins only', async () => {
    vi.mocked(api.agentLoginState).mockResolvedValue({ agent: 'claude', logins: logins })
    vi.mocked(api.accountList).mockResolvedValue({ accounts: [alice, bob], shared_with: [] })
    const view = renderDialog()
    await waitFor(() => expect(launchButton().disabled).toBe(false))
    await screen.findByRole('combobox', { name: 'Login' })
    showOptions()
    fireEvent.click(screen.getByRole('button', { name: /^Fallback accounts/ }))
    fireEvent.click(screen.getByRole('checkbox', { name: new RegExp(`^${bob.display_name}`) }))
    expect(screen.getByRole('checkbox', { name: 'Move to another login or account when one runs out' }).getAttribute('aria-checked')).toBe('true')
    expect(screen.getByRole('button', { name: /^Fallback accounts/ }).textContent).toBe('Fallback accounts None, your logins only')
    fireEvent.click(screen.getByRole('button', { name: 'Save as default' }))
    await waitFor(() => expect(api.launchDefaultsSet).toHaveBeenCalledWith({ defaults: { account_member_id: '', fallback: { policy: 'ordered', order: [alice.id] } }, revision: 0 }))
    setTask('my logins only')
    fireEvent.click(launchButton())
    await waitFor(() => expect(api.runLaunch).toHaveBeenCalled())
    expect(vi.mocked(api.runLaunch).mock.calls[0]![0]).toMatchObject({ fallback_account_member_ids: [alice.id] })
    expect(vi.mocked(api.runLaunch).mock.calls[0]![0]).not.toHaveProperty('no_fallback')
    view.unmount()

    vi.mocked(api.runLaunch).mockClear()
    vi.mocked(api.launchDefaultsGet).mockResolvedValue({ revision: 1, defaults: { fallback: { policy: 'ordered', order: [alice.id] } } })
    await open()
    await screen.findByRole('combobox', { name: 'Login' })
    expect(screen.getByRole('checkbox', { name: 'Move to another login or account when one runs out' }).getAttribute('aria-checked')).toBe('true')
    expect(screen.getByRole('button', { name: /^Fallback accounts/ }).textContent).toBe('Fallback accounts None, your logins only')
    setTask('saved logins only')
    fireEvent.click(launchButton())
    await waitFor(() => expect(api.runLaunch).toHaveBeenCalled())
    expect(vi.mocked(api.runLaunch).mock.calls[0]![0]).toMatchObject({ fallback_account_member_ids: [alice.id] })
    expect(vi.mocked(api.runLaunch).mock.calls[0]![0]).not.toHaveProperty('no_fallback')
  })

  it('shows a failed login read to a member who saved your logins only, and sends and saves that choice unchanged', async () => {
    const unreachable = 'agent.login.list: server unreachable: dial tcp: connection refused'
    vi.mocked(api.agentLoginState).mockRejectedValue(new Error(unreachable))
    vi.mocked(api.accountList).mockResolvedValue({ accounts: [alice, bob], shared_with: [] })
    vi.mocked(api.launchDefaultsGet).mockResolvedValue({ revision: 1, defaults: { fallback: { policy: 'ordered', order: [alice.id] } } })
    await open()
    await openNotes()
    const failed = await screen.findByText('Your logins could not be read.')
    expect(failed.closest('[role="alert"]')!.textContent).toContain(unreachable)
    expect(screen.getByRole('button', { name: 'Retry login read' })).toBeDefined()
    expect(screen.getByRole('button', { name: /^Fallback accounts/ }).textContent).toBe('Fallback accounts None, your logins only')
    fireEvent.click(screen.getByRole('button', { name: 'Save as default' }))
    await waitFor(() => expect(api.launchDefaultsSet).toHaveBeenCalledWith({ defaults: { account_member_id: '', fallback: { policy: 'ordered', order: [alice.id] } }, revision: 1 }))
    setTask('logins unread')
    fireEvent.click(launchButton())
    await waitFor(() => expect(api.runLaunch).toHaveBeenCalled())
    expect(vi.mocked(api.runLaunch).mock.calls[0]![0]).toMatchObject({ fallback_account_member_ids: [alice.id] })
    expect(vi.mocked(api.runLaunch).mock.calls[0]![0]).not.toHaveProperty('no_fallback')
  })

  it('holds Launch, saying why, while the login read is pending for a member who saved your logins only', async () => {
    let answer = (_: { agent: string; logins: typeof logins }) => {}
    vi.mocked(api.agentLoginState).mockReturnValue(new Promise((resolve) => { answer = resolve }))
    vi.mocked(api.accountList).mockResolvedValue({ accounts: [alice, bob], shared_with: [] })
    vi.mocked(api.launchDefaultsGet).mockResolvedValue({ revision: 1, defaults: { fallback: { policy: 'ordered', order: [alice.id] } } })
    renderDialog()
    await openNotes()
    expect(await screen.findByText('Reading your logins…')).toBeDefined()
    setTask('wait for the list')
    await act(async () => {})
    expect(launchButton().disabled).toBe(true)
    await act(async () => answer({ agent: 'claude', logins }))
    await waitFor(() => expect(launchButton().disabled).toBe(false))
    expect(screen.queryByText('Reading your logins…')).toBeNull()
    fireEvent.click(launchButton())
    await waitFor(() => expect(api.runLaunch).toHaveBeenCalled())
    expect(vi.mocked(api.runLaunch).mock.calls[0]![0]).toMatchObject({ fallback_account_member_ids: [alice.id] })
  })

  it('keeps your logins only saved from a dialog that reads it as Off: another agent or one login', async () => {
    vi.mocked(api.agentList).mockResolvedValue([claude(), agentInfo({ name: 'codex', display_name: 'Codex', login_found: true })])
    vi.mocked(api.accountList).mockResolvedValue({ accounts: [alice, bob], shared_with: [] })
    vi.mocked(api.launchDefaultsGet).mockResolvedValue({ revision: 1, defaults: { fallback: { policy: 'ordered', order: [alice.id] } } })
    const saved = { account_member_id: '', fallback: { policy: 'ordered', order: [alice.id] } }
    let view = renderDialog()
    await waitFor(() => expect(launchButton().disabled).toBe(false))
    await pickOption(agentSelect(), 'Codex')
    showOptions()
    expect(screen.getByRole('button', { name: /^Fallback/ }).textContent).toBe('FallbackOff, ifAliceruns out')
    fireEvent.click(screen.getByRole('button', { name: 'Save as default' }))
    await waitFor(() => expect(api.launchDefaultsSet).toHaveBeenCalledWith(expect.objectContaining({ defaults: expect.objectContaining(saved) })))
    view.unmount()

    vi.mocked(api.launchDefaultsSet).mockClear()
    useStore.setState({ launchDraft: null })
    view = renderDialog()
    await waitFor(() => expect(launchButton().disabled).toBe(false))
    await waitFor(() => expect(api.agentLoginState).toHaveBeenCalled())
    showOptions()
    expect(screen.getByRole('button', { name: /^Fallback/ }).textContent).toBe('FallbackOff, ifAliceruns out')
    fireEvent.click(screen.getByRole('button', { name: 'Save as default' }))
    await waitFor(() => expect(api.launchDefaultsSet).toHaveBeenCalledWith(expect.objectContaining({ defaults: expect.objectContaining(saved) })))
    setTask('one login')
    fireEvent.click(launchButton())
    await waitFor(() => expect(api.runLaunch).toHaveBeenCalled())
    expect(vi.mocked(api.runLaunch).mock.calls[0]![0]).toMatchObject({ no_fallback: true })
  })

  it('offers no login on a teammate account', async () => {
    vi.mocked(api.agentLoginState).mockResolvedValue({ agent: 'claude', logins: logins })
    vi.mocked(api.accountList).mockResolvedValue({ accounts: [alice, bob], shared_with: [] })
    await open()
    expect(await screen.findByRole('combobox', { name: 'Login' })).toBeDefined()
    await pickOption(accountSelect(), bob.display_name)
    await waitFor(() => expect(screen.queryByRole('combobox', { name: 'Login' })).toBeNull())
  })

  it('shows the agent Ready while a signed-in added login is picked, though the default login is missing', async () => {
    const gone = { ...logins[1]!, id: 'lgn-gone0000001', name: 'gone', problem: 'Claude OAuth access token is expired' }
    vi.mocked(api.agentList).mockResolvedValue([claude({ login_found: false })])
    vi.mocked(api.agentLoginState).mockResolvedValue({ agent: 'claude', logins: [logins[0]!, logins[1]!, gone] })
    await open()
    const picker = await screen.findByRole('combobox', { name: 'Login' })
    expect(await agentHint()).toBe('Claude Code\nSign in after launch')
    await pickOption(picker, 'work')
    // A closing list hands focus back to its trigger a task later.
    await waitFor(() => expect(document.activeElement).toBe(picker))
    expect(await agentHint()).toBe('Claude Code\nReady')
    await pickOption(picker, /^gone/)
    await waitFor(() => expect(document.activeElement).toBe(picker))
    expect(await agentHint()).toBe(`Claude Code\n${gone.problem}`)
  })

  it('lets a picked signed-in added login outrank a signed-out default, in the row and the note', async () => {
    vi.mocked(api.agentList).mockResolvedValue([claude({ login_problem: signedOut, login_blocks_launch: true })])
    vi.mocked(api.agentLoginState).mockResolvedValue({ agent: 'claude', logins: [logins[0]!, logins[1]!] })
    await open()
    const picker = await screen.findByRole('combobox', { name: 'Login' })
    await openNotes()
    const note = (await screen.findByText('Claude Code is signed out')).closest('[role="status"], [role="alert"]') as HTMLElement
    expect(await agentHint()).toBe(`Claude Code\n${signedOut}`)
    expect(picker.textContent).toContain('Automatic')
    expect(note.textContent).toContain('Until you sign in again, a launch on your default login is refused')
    await pickOption(picker, 'work')
    await waitFor(() => expect(document.activeElement).toBe(picker))
    expect(await agentHint()).toBe('Claude Code\nReady')
    expect(note.textContent).toContain(signedOut)
    expect(note.textContent).not.toContain('is refused')
  })

  it("shows a picked added login's own problem in the row, with Sign in to it again, though the default is healthy", async () => {
    useStore.getState().setCapabilities({ gateway: 'local', methods: ['*'], ws: ['terminal'] })
    useSignInDialog.setState({ target: null })
    const expired = { ...logins[1]!, problem: 'scheduler: login is signed out: login work: Claude OAuth access token is expired' }
    vi.mocked(api.agentList).mockResolvedValue([claude()])
    vi.mocked(api.agentLoginState).mockResolvedValue({ agent: 'claude', logins: [logins[0]!, expired] })
    await open()
    const picker = await screen.findByRole('combobox', { name: 'Login' })
    expect(await agentHint()).toBe('Claude Code\nReady')
    await pickOption(picker, /^work/)
    await waitFor(() => expect(document.activeElement).toBe(picker))
    expect(await agentHint()).toBe(`Claude Code\n${expired.problem}`)
    await openNotes()
    const note = screen.getByText(expired.problem).closest('[role="status"], [role="alert"]') as HTMLElement
    fireEvent.click(within(note).getByRole('button', { name: 'Sign in to work again' }))
    expect(useSignInDialog.getState().target).toEqual({ agent: 'claude', mode: 'again', login: expired.id, name: 'work' })
  })

  it('says a failed first read of your logins where Add a login… would be, with Retry, and still launches on Automatic', async () => {
    useStore.getState().setCapabilities({ gateway: 'local', methods: ['*'], ws: ['terminal'] })
    const unreachable = 'agent.login.list: server unreachable: dial tcp: connection refused'
    vi.mocked(api.agentLoginState).mockRejectedValueOnce(new Error(unreachable))
    await open()
    await openNotes()
    const failed = await screen.findByText(new RegExp(unreachable))
    expect(failed.closest('[role="alert"]')).not.toBeNull()
    setTask('automatic')
    await waitFor(() => expect(launchButton().disabled).toBe(false))
    fireEvent.click(screen.getByRole('button', { name: 'Retry login read' }))
    expect(await screen.findByRole('combobox', { name: 'Login' })).toBeDefined()
    fireEvent.click(launchButton())
    await waitFor(() => expect(api.runLaunch).toHaveBeenCalled())
    expect(vi.mocked(api.runLaunch).mock.calls[0]![0]).not.toHaveProperty('login')
  })

  describe('signing in from the launch', () => {
    beforeEach(() => {
      useStore.getState().setCapabilities({ gateway: 'local', methods: ['*'], ws: ['terminal'] })
      useSignInDialog.setState({ target: null })
    })

    it('ends the Login list with Add a login…, which opens the sign-in and comes back with the new login picked', async () => {
      await open()
      const picker = await screen.findByRole('combobox', { name: 'Login' })
      const list = await openSelect(picker)
      expect(within(list).getAllByRole('option').map((option) => option.textContent)).toEqual(['Automatic', 'defaultSubscription / Automatic off', 'Add a login…'])
      await userEvent.keyboard('{Escape}')
      await pickOption(picker, 'Add a login…')
      const target = useSignInDialog.getState().target!
      expect(target).toMatchObject({ agent: 'claude', mode: 'add' })
      expect(picker.textContent).toContain('Automatic')

      vi.mocked(api.agentLoginState).mockResolvedValue({ agent: 'claude', logins: [logins[0]!, logins[1]!] })
      act(() => target.onAdded!(logins[1]!))
      act(() => useSignInDialog.setState({ target: null }))
      await waitFor(() => expect(screen.getByRole('combobox', { name: 'Login' }).textContent).toContain('work'))
      setTask('on the new login')
      fireEvent.click(launchButton())
      await waitFor(() => expect(api.runLaunch).toHaveBeenCalled())
      expect(vi.mocked(api.runLaunch).mock.calls[0]![0]).toMatchObject({ login: 'lgn-work0000001' })
    })

    it('leaves the sign-in dialog the only dialog exposed while it is open over the launch', async () => {
      useStore.setState({ info: { ...serverInfo, features: ['dictation'] } })
      await open()
      expect(screen.getByRole('button', { name: 'Dictate' })).toBeTruthy()
      fireEvent.click(screen.getByRole('button', { name: /^Session limits/ }))
      render(<SignInSheet onClose={() => {}}><DialogTitle>Add a Claude Code login</DialogTitle></SignInSheet>)
      expect(screen.getByRole('dialog')).toBe(screen.getByRole('dialog', { name: 'Add a Claude Code login' }))
    })

    it('shows Add a login… disabled with the reason, and no Sign in to <name> again, where this server refuses added logins', async () => {
      const refused = "session VMs cannot verify an added login's mounts yet"
      const expired = { ...logins[1]!, problem: 'Claude OAuth access token is expired' }
      vi.mocked(api.agentLoginState).mockResolvedValue({ agent: 'claude', logins: [logins[0]!, expired], added_refused: refused })
      await open()
      const picker = await screen.findByRole('combobox', { name: 'Login' })
      const list = await openSelect(picker)
      const add = within(list).getByRole('option', { name: /^Add a login…/ })
      expect(add.getAttribute('aria-disabled')).toBe('true')
      expect(add.textContent).toBe(`Add a login…${refused}`)
      await userEvent.keyboard('{Escape}')
      await pickOption(picker, /^work/)
      await openNotes()
      const note = (await screen.findByText(expired.problem)).closest('[role="status"], [role="alert"]') as HTMLElement
      expect(within(note).queryByRole('button')).toBeNull()
      expect(note.textContent).toContain(refused)

      const refusal = 'scheduler: login is signed out: login work: ~/.claude/.credentials.json: Claude OAuth access token is expired'
      vi.mocked(api.runLaunch).mockRejectedValueOnce(new Error(refusal))
      setTask('refused')
      fireEvent.click(launchButton())
      const alert = (await screen.findByText('Launch failed')).closest('[role="alert"]') as HTMLElement
      expect(within(alert).queryByRole('button', { name: 'Sign in to work again' })).toBeNull()
      expect(alert.textContent).toContain(refused)
    })

    it('offers no Add a login… where the gateway serves no terminal', async () => {
      useStore.getState().setCapabilities({ gateway: 'remote', methods: ['*'], ws: [] })
      await open()
      const list = await openSelect(await screen.findByRole('combobox', { name: 'Login' }))
      expect(within(list).queryByRole('option', { name: 'Add a login…' })).toBeNull()
    })

    it('puts Sign in again beside a refusal for a signed-out added login, opening it in place', async () => {
      const refusal = 'scheduler: login is signed out: login work: ~/.claude/.credentials.json: Claude OAuth access token is expired; its owner uses Sign in again on the Agents page, or removes it and adds it again, with cloudfield agent logins remove work, then cloudfield agent login claude --as work'
      vi.mocked(api.agentLoginState).mockResolvedValue({ agent: 'claude', logins: [logins[0]!, logins[1]!] })
      vi.mocked(api.runLaunch).mockRejectedValueOnce(new Error(refusal))
      await open()
      await screen.findByRole('combobox', { name: 'Login' })
      setTask('refused')
      fireEvent.click(launchButton())
      const alert = (await screen.findByText('Launch failed')).closest('[role="alert"]') as HTMLElement
      expect(alert.textContent).toContain(refusal)
      const again = within(alert).getByRole('button', { name: 'Sign in to work again' })
      expect(again.textContent).toBe('Sign in to work again')
      fireEvent.click(again)
      expect(useSignInDialog.getState().target).toEqual({ agent: 'claude', mode: 'again', login: 'lgn-work0000001', name: 'work' })
    })

    it('opens the sign-in of a signed-out agent in place', async () => {
      vi.mocked(api.agentList).mockResolvedValue([claude({ login_problem: signedOut, login_blocks_launch: true })])
      await open()
      await openNotes()
      const note = (await screen.findByText('Claude Code is signed out')).closest('[role="status"], [role="alert"]') as HTMLElement
      fireEvent.click(within(note).getByRole('button', { name: 'Sign in to Claude Code again' }))
      expect(useSignInDialog.getState().target).toEqual({ agent: 'claude', mode: 'again' })
      expect(useStore.getState().route.name).toBe('launch')
    })
  })
})

describe('images', () => {
  const png = (name: string) => new File(['png'], name, { type: 'image/png' })
  const offerImages = () => useStore.getState().setCapabilities({ gateway: 'remote', methods: ['run.launch', 'agent.list', 'account.list', 'terminal.image', 'run.inject'], ws: [] })

  beforeEach(() => {
    URL.createObjectURL = vi.fn(() => 'blob:preview')
    URL.revokeObjectURL = vi.fn()
  })

  it('hides the attach button from a server that cannot take images', async () => {
    await open()
    expect(screen.queryByRole('button', { name: 'Attach images' })).toBeNull()
  })

  it('attaches picked and pasted images, refuses other files, and hands them to the launched session', async () => {
    offerImages()
    await open()
    const user = userEvent.setup({ applyAccept: false })
    await user.upload(screen.getByLabelText('Choose images to attach'), [png('one.png'), new File(['x'], 'notes.txt', { type: 'text/plain' })])
    expect(screen.getByRole('alert').textContent).toBe('Only PNG, JPEG, GIF and WebP images can be attached.Dismiss')
    // Above the box, so the box does not move.
    expect(screen.getByRole('alert').compareDocumentPosition(screen.getByLabelText('Task')) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy()
    fireEvent.paste(screen.getByLabelText('Task'), { clipboardData: { files: [png('two.png')], items: [], getData: () => '' } })
    const strip = screen.getByRole('list', { name: 'Attached images' })
    expect(within(strip).getAllByRole('img').map((img) => img.getAttribute('alt'))).toEqual(['one.png', 'two.png'])

    await user.click(screen.getByRole('button', { name: 'Remove image 1: one.png' }))
    expect(within(strip).getAllByRole('img').map((img) => img.getAttribute('alt'))).toEqual(['two.png'])

    setTask('fix the layout in this screenshot')
    await user.click(launchButton())
    await waitFor(() => expect(api.runLaunch).toHaveBeenCalledOnce())
    expect(vi.mocked(api.runLaunch).mock.calls[0]?.[0]).not.toHaveProperty('images')
    expect(takeLaunchImages(run().id).map((file) => file.name)).toEqual(['two.png'])
  })

  it('dismisses the image error without launching', async () => {
    offerImages()
    await open()
    setTask('fix the login redirect')
    const user = userEvent.setup({ applyAccept: false })
    await user.upload(screen.getByLabelText('Choose images to attach'), [new File(['x'], 'notes.txt', { type: 'text/plain' })])
    await user.click(within(screen.getByRole('alert')).getByRole('button', { name: 'Dismiss' }))
    expect(screen.queryByRole('alert')).toBeNull()
    expect(api.runLaunch).not.toHaveBeenCalled()
  })

  it('pastes the text that comes with an image, but not whitespace alone', async () => {
    offerImages()
    await open()
    const paste = (plain: string) => fireEvent.paste(screen.getByLabelText('Task'), { clipboardData: { files: [png('shot.png')], items: [], getData: (type: string) => (type === 'text/plain' ? plain : '') } })
    expect(paste('see this')).toBe(true)
    expect(paste(' \n')).toBe(false)
    expect(within(screen.getByRole('list', { name: 'Attached images' })).getAllByRole('img')).toHaveLength(2)
  })

  it('keeps a blank-task draft with images on an outside click', async () => {
    offerImages()
    render(<LaunchHost />)
    await waitFor(() => expect(launchButton().disabled).toBe(false))
    const user = userEvent.setup()
    await user.upload(screen.getByLabelText('Choose images to attach'), [png('one.png')])
    act(() => useStore.getState().navigate('board'))
    await waitFor(() => expect(screen.queryByLabelText('Task')).toBeNull())
    expect(useStore.getState().launchDraft).not.toBeNull()
  })

  it('collapses a form with images on X, since a closed draft cannot keep them', async () => {
    offerImages()
    render(<LaunchHost />)
    await waitFor(() => expect(launchButton().disabled).toBe(false))
    const user = userEvent.setup()
    setTask('match this screenshot')
    await user.upload(screen.getByLabelText('Choose images to attach'), [png('one.png')])
    await user.click(screen.getByRole('button', { name: 'Close' }))
    await waitFor(() => expect(useStore.getState().route.name).toBe('board'))
    act(() => useStore.getState().openLaunch())
    await screen.findByLabelText('Task')
    expect(useStore.getState().closedLaunchDrafts).toEqual([])
    expect(screen.getByLabelText<HTMLTextAreaElement>('Task').value).toBe('match this screenshot')
    expect(within(screen.getByRole('list', { name: 'Attached images' })).getAllByRole('img')).toHaveLength(1)
  })

  it('offers images only in Enhanced mode and hands none to a launch in another mode', async () => {
    offerImages()
    await open()
    const user = userEvent.setup()
    await user.upload(screen.getByLabelText('Choose images to attach'), [png('one.png')])
    // Attach stays in its place, off, so the pills beside it never move.
    await pickMode('Background')
    expect(screen.getByRole('button', { name: 'Attach images' }).getAttribute('aria-disabled')).toBe('true')
    expect(screen.queryByRole('list', { name: 'Attached images' })).toBeNull()
    await pickMode('Standard')
    expect(screen.getByRole('button', { name: 'Attach images' }).getAttribute('aria-disabled')).toBe('true')
    await user.click(launchButton())
    await waitFor(() => expect(api.runLaunch).toHaveBeenCalledOnce())
    expect(takeLaunchImages(run().id)).toEqual([])
  })

  it('attaches a pasted image in Enhanced mode and points the other modes to Enhanced', async () => {
    const info = vi.spyOn(toast, 'info')
    offerImages()
    await open()
    const pasteImage = () => fireEvent.paste(screen.getByLabelText('Task'), { clipboardData: { files: [png('shot.png')], items: [], getData: () => '' } })
    pasteImage()
    expect(within(screen.getByRole('list', { name: 'Attached images' })).getAllByRole('img')).toHaveLength(1)
    expect(info).not.toHaveBeenCalled()
    await pickMode('Standard')
    pasteImage()
    expect(info).toHaveBeenCalledExactlyOnceWith("Enhanced attaches images to the task. In Standard, paste them into the session's message box once it starts.")
    await pickMode('Background')
    pasteImage()
    expect(info).toHaveBeenLastCalledWith('A Background session cannot take images: its task is text only and it takes no input after it starts. Enhanced attaches images to the task.')
  })
})

describe('named Codex launch', () => {
  const work = { id: 'lgn-work', name: 'work', kind: 'subscription', automatic: false, shared: false, position: 1 } as const
  const logins = [{ ...work, id: 'default', name: 'default', kind: undefined }, work]
  const info = { ...serverInfo, features: ['codex-logins', 'permission'] }

  beforeEach(() => {
    useStore.setState({ info, identityKey: 'member-a', capabilities: { gateway: 'server', methods: ['*'], ws: ['terminal'] } })
    vi.mocked(api.serverInfo).mockResolvedValue(info)
    vi.mocked(api.agentList).mockResolvedValue([claude({ name: 'codex', display_name: 'Codex', login_problem: 'Expired', login_blocks_launch: true })])
    vi.mocked(api.agentLoginState).mockResolvedValue({ agent: 'codex', logins })
  })

  it('offers Login with a signed-out default and launches only on the chosen ID', async () => {
    await open()
    const picker = screen.queryByRole('combobox', { name: 'Login' })
    expect(!!picker).toBe(true)
    expect(picker?.textContent).toContain('Default login')
    await pickOption(picker!, /^work/)
    await openNotes()
    expect(screen.getByText(/Private login \/ ChatGPT/)).toBeDefined()
    fireEvent.click(launchButton())
    await waitFor(() => expect(api.runLaunch).toHaveBeenCalledWith(expect.objectContaining({ harness: 'codex', login: work.id, no_fallback: true })))
  })

  const codexLogin = { id: work.id, name: work.name, kind: work.kind, owner: alice.id }
  const restore = (over: Partial<LaunchDraft> = {}) => useStore.setState({ launchDraft: draft({ harness: 'codex', codexLogin, ...over }) })

  it.each(['tui', 'acp', 'headless'] as const)('preserves %s, permission and task but suppresses saved fallback for a key', async (mode) => {
    const key = { ...work, kind: 'api_key' as const, per_use: true }
    vi.mocked(api.agentLoginState).mockResolvedValue({ agent: 'codex', logins: [key] })
    vi.mocked(api.accountList).mockResolvedValue({ accounts: [alice, bob], shared_with: [] })
    restore({ mode, permission: 'root', fallback: { off: false, order: [bob.id], excluded: [] }, codexLogin: { ...codexLogin, kind: key.kind } })
    await open()
    await openNotes()
    expect(screen.getByText(/Private login \/ API key \/ billed per use/)).toBeDefined()
    expect(accountSelect().textContent).not.toContain('Signed out')
    expect(screen.queryByText('Fallback')).toBeNull()
    expect(api.accountUsage).not.toHaveBeenCalledWith({ login: work.id })
    fireEvent.click(launchButton())
    await waitFor(() => expect(api.runLaunch).toHaveBeenCalled())
    const params = vi.mocked(api.runLaunch).mock.calls[0]![0]
    expect(params).toMatchObject({ harness: 'codex', login: work.id, mode, no_fallback: true, permission: 'root', task: 'keep this prompt' })
    expect(params).not.toHaveProperty('account_member_id')
    expect(params).not.toHaveProperty('fallback_account_member_ids')
  })

  it('keeps Login on the phone in the panel and restores it from the draft', async () => {
    atViewport(390, { pointer: 'coarse' })
    await open()
    await pickOption(await screen.findByRole('combobox', { name: 'Login' }), /^work/)
    await waitFor(() => expect(useStore.getState().launchDraft?.codexLogin).toEqual(codexLogin))
    expect(api.accountUsage).toHaveBeenCalledWith({ login: work.id })
    await openNotes()
    expect(screen.getByText(/One session at a time/)).toBeDefined()
    expect(screen.queryByRole('checkbox', { name: /Move/ })).toBeNull()
  })

  it.each(['old server', 'refused', 'removed', 'another agent', 'another owner', 'isolated', 'read error'])('holds a draft on %s until the owner chooses again', async (why) => {
    restore(why === 'isolated' ? { permission: 'isolated' } : why === 'another owner' ? { codexLogin: { ...codexLogin, owner: bob.id } } : {})
    if (why === 'old server') useStore.setState({ info: serverInfo })
    if (why === 'another agent') vi.mocked(api.agentLoginState).mockResolvedValue({ agent: 'claude', logins })
    if (why === 'refused') vi.mocked(api.agentLoginState).mockResolvedValue({ agent: 'codex', logins, added_refused: 'Unsupported runtime' })
    if (why === 'removed') vi.mocked(api.agentLoginState).mockResolvedValue({ agent: 'codex', logins: [] })
    if (why === 'read error') vi.mocked(api.agentLoginState).mockRejectedValue(new Error('login read failed'))
    renderDialog()
    await act(async () => {})
    expect(launchButton().disabled).toBe(true)
    expect(screen.getAllByRole('alert').some((el) => /login|runtime/i.test(el.textContent ?? ''))).toBe(true)
    fireEvent.submit(document.getElementById('launch-form')!)
    expect(api.runLaunch).not.toHaveBeenCalled()
  })

  it('refuses a removed login even when the same name was recreated before Launch', async () => {
    restore()
    await open()
    vi.mocked(api.agentLoginState).mockResolvedValue({ agent: 'codex', logins: [{ ...work, id: 'lgn-other' }] })
    fireEvent.click(launchButton())
    await screen.findByText('Launch failed')
    expect(api.runLaunch).not.toHaveBeenCalled()
    expect(launchButton().disabled).toBe(true)
  })

  it('blocks a pending launch after a reconnect or member change', async () => {
    restore()
    await open()
    const check = Promise.withResolvers<typeof info>()
    vi.mocked(api.serverInfo).mockReturnValueOnce(check.promise)
    fireEvent.click(launchButton())
    await waitFor(() => expect(api.serverInfo).toHaveBeenCalled())
    await act(async () => {
      useStore.setState({ staleSince: Date.now() })
      useStore.setState({ staleSince: null })
      check.resolve(info)
    })
    expect(api.runLaunch).not.toHaveBeenCalled()
    expect(launchButton().disabled).toBe(true)
  })

  it.each(['account', 'agent'])('requires clearing a private selection after switching %s', async (change) => {
    vi.mocked(api.agentList).mockResolvedValue([claude(), claude({ name: 'codex', display_name: 'Codex' })])
    vi.mocked(api.accountList).mockResolvedValue({ accounts: [alice, bob], shared_with: [] })
    restore()
    await open()
    if (change === 'account') await pickOption(accountSelect(), /^Bob/)
    else await pickOption(agentSelect(), /^Claude Code/)
    expect(launchButton().disabled).toBe(true)
    expect(screen.queryByRole('combobox', { name: 'Login' })).toBeNull()
    fireEvent.click(screen.getByRole('button', { name: 'Clear private Codex login' }))
    await waitFor(() => expect(launchButton().disabled).toBe(false))
    fireEvent.click(launchButton())
    await waitFor(() => expect(api.runLaunch).toHaveBeenCalledOnce())
    const params = vi.mocked(api.runLaunch).mock.calls[0]![0]
    expect(params.harness).toBe(change === 'account' ? 'codex' : 'claude')
    expect(params.account_member_id).toBe(change === 'account' ? bob.id : undefined)
    expect(params).not.toHaveProperty('login')
  })

  it.each([true, false])('hydrates a hidden local draft before binding the picker (saved choice %s)', async (saved) => {
    const link = { server_configured: true, linked: true, addr: 'host', user: 'alice', repo: '', link_key: 'live-link' }
    restore({ codexLogin: saved ? codexLogin : undefined })
    useStore.setState({ route: { name: 'board', params: {} }, staleSince: Date.now(), capabilities: androidCaps, hydrated: true })
    vi.mocked(api.localLinkStatus).mockResolvedValue(link)
    render(<LaunchHost />)
    await act(async () => {})
    expect(api.agentLoginState).not.toHaveBeenCalled()
    await act(async () => useStore.setState({ linkStatus: link, staleSince: null }))
    await act(async () => useStore.setState({ route: { name: 'launch', params: {} } }))
    if (!saved) {
      showOptions()
      await pickOption(await screen.findByRole('combobox', { name: 'Login' }), /^work/)
    }
    expect(launchButton().disabled).toBe(false)
    fireEvent.click(launchButton())
    await waitFor(() => expect(api.runLaunch).toHaveBeenCalledWith(expect.objectContaining({ login: work.id, no_fallback: true })))
  })

  it('waits for live hydration and the fresh login list even when opened over the snapshot', async () => {
    restore()
    useStore.setState({ staleSince: Date.now() })
    const pending = Promise.withResolvers<{ agent: string; logins: typeof logins }>()
    vi.mocked(api.agentLoginState).mockReturnValueOnce(pending.promise)
    renderDialog()
    await act(async () => {})
    expect(api.agentLoginState).not.toHaveBeenCalled()
    expect(launchButton().disabled).toBe(true)
    await act(async () => useStore.setState({ staleSince: null }))
    expect(api.agentLoginState).toHaveBeenCalledWith('codex')
    expect(launchButton().disabled).toBe(true)
    await act(async () => pending.resolve({ agent: 'codex', logins }))
    expect(launchButton().disabled).toBe(false)
    act(() => useStore.setState({ info: { ...info, tailnet_hostname: 'changed.example.test' } }))
    expect(launchButton().disabled).toBe(true)
  })

  it('requires a fresh selection after a bound draft reconnects', async () => {
    restore()
    await open()
    act(() => useStore.getState().reconnect())
    expect(launchButton().disabled).toBe(true)
    const pending = Promise.withResolvers<{ agent: string; logins: typeof logins }>()
    vi.mocked(api.agentLoginState).mockReturnValueOnce(pending.promise)
    fireEvent.click(screen.getByRole('button', { name: 'Clear private Codex login' }))
    expect(screen.queryByRole('combobox', { name: 'Login' })).toBeNull()
    await act(async () => pending.resolve({ agent: 'codex', logins }))
    await pickOption(await screen.findByRole('combobox', { name: 'Login' }), /^work/)
    expect(launchButton().disabled).toBe(false)
    fireEvent.click(launchButton())
    await waitFor(() => expect(api.runLaunch).toHaveBeenCalledWith(expect.objectContaining({ login: work.id, no_fallback: true })))
  })
})
describe('notes drawer', () => {
  const toggle = () => screen.getByRole('button', { name: /^Notes: / })
  const title = () => toggle().parentElement!.querySelector('[data-slot=notes-title]')!.textContent
  const shown = () => [...document.querySelectorAll('[data-slot=launch-notes] [data-tone]')].map((note) => note.getAttribute('data-tone'))
  beforeEach(() => {
    useStore.setState({
      capabilities: { gateway: 'remote', methods: ['run.launch', 'agent.list', 'account.list', 'launch.defaults.get'], ws: [] },
      info: { ...serverInfo, features: ['branch-start'] },
      launchDraft: draft({ start: { name: 'orders', continue: true } }),
    })
    vi.mocked(api.agentList).mockResolvedValue([claude({ login_problem: signedOut })])
    vi.mocked(api.launchDefaultsGet).mockRejectedValue(new Error('launch.defaults.get: connection refused'))
  })

  it('shows its notes as the most urgent one\'s line until it is opened, then all of them, most urgent first', async () => {
    renderDialog()
    await waitFor(() => expect(toggle().getAttribute('aria-label')).toBe('Notes: 3'))
    expect(toggle().getAttribute('aria-expanded')).toBe('false')
    expect(title()).toBe('Your saved launch choices could not be read.')
    expect(toggle().parentElement!.textContent).toContain('+2')
    expect(shown()).toEqual([])
    // Closed, a failure still reaches assistive technology.
    expect(screen.getByRole('alert').textContent).toBe('Your saved launch choices could not be read.')

    fireEvent.click(toggle())
    expect(toggle().getAttribute('aria-expanded')).toBe('true')
    expect(shown()).toEqual(['failed', 'warning', 'neutral'])
    expect(screen.getByText('Separate checkout. No automatic push.')).toBeDefined()
  })

  it('keeps the most urgent note\'s action on the closed line', async () => {
    vi.mocked(api.accountList).mockRejectedValueOnce(new Error('account list unavailable'))
    renderDialog()
    const retry = await screen.findByRole('button', { name: 'Retry account read' })
    expect(retry.textContent).toBe('Retry')
    expect(title()).toBe('Accounts could not be read.')
    fireEvent.click(retry)
    await waitFor(() => expect(screen.queryByRole('button', { name: 'Retry account read' })).toBeNull())
    expect(api.accountList).toHaveBeenCalledTimes(2)
    expect(toggle().getAttribute('aria-expanded')).toBe('false')
  })

  it('opens itself on a refused launch, and closes again on a press', async () => {
    vi.mocked(api.runLaunch).mockRejectedValueOnce(new Error('run.launch: workspace is being deleted'))
    renderDialog()
    await waitFor(() => expect(toggle().getAttribute('aria-label')).toBe('Notes: 3'))
    await waitFor(() => expect(launchButton().disabled).toBe(false))
    fireEvent.click(launchButton())
    const alert = (await screen.findByText('Launch failed')).closest<HTMLElement>('[role=alert]')!
    expect(alert.textContent).toContain('workspace is being deleted')
    expect(toggle().getAttribute('aria-expanded')).toBe('true')
    expect(shown()).toEqual(['failed', 'failed', 'warning', 'neutral'])

    fireEvent.click(toggle())
    expect(toggle().getAttribute('aria-expanded')).toBe('false')
    expect(title()).toBe('Launch failed: run.launch: workspace is being deleted')
  })

  it.each(['', 'keep this prompt'])('closes on Escape from the message box holding "%s" and stays, which the next Escape leaves', async (text) => {
    render(<LaunchHost />)
    await waitFor(() => expect(toggle().getAttribute('aria-label')).toBe('Notes: 3'))
    fireEvent.click(toggle())
    setTask(text)
    const task = screen.getByLabelText('Task')
    act(() => task.focus())
    await userEvent.keyboard('{Escape}')
    expect(toggle().getAttribute('aria-expanded')).toBe('false')
    expect(document.activeElement).toBe(task)
    expect(useStore.getState().route.name).toBe('launch')
    await userEvent.keyboard('{Escape}')
    expect(useStore.getState().route.name).toBe('board')
  })

  it('closes on Escape inside it and stays on New session, which the next Escape leaves', async () => {
    render(<LaunchHost />)
    await waitFor(() => expect(toggle().getAttribute('aria-label')).toBe('Notes: 3'))
    fireEvent.click(toggle())
    act(() => screen.getByRole('button', { name: 'Try again' }).focus())
    await userEvent.keyboard('{Escape}')
    expect(toggle().getAttribute('aria-expanded')).toBe('false')
    expect(document.activeElement).toBe(toggle())
    expect(useStore.getState().route.name).toBe('launch')
    await userEvent.keyboard('{Escape}')
    expect(useStore.getState().route.name).toBe('board')
  })
})
