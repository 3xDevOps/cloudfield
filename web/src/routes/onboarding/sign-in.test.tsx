import { fireEvent, render, screen, within } from '@testing-library/react'
import { ApiError } from '@/lib/api'
import type { EdgeLogin, EdgeServer, EdgeStatus, GatewayCapabilities, LinkStatus } from '@/lib/types'
import { bindRouteToUrl, forgetHandedLink } from '@/lib/url-state'
import { OnboardingRoute } from '@/routes/onboarding'
import { SignInScreen } from '@/routes/onboarding/sign-in'
import { useStore } from '@/store'
import { fakeApi, serverInfo, updateStatus, workspace } from '@/test/fixtures'

const edge = 'https://edge.example.test'
const serverID = 'abcdefghijklmnopqrstuvwxyz'
const claimCode = `${serverID}-abcdefghijk23456`
const claimLink = `cloudfield://claim?edge=${encodeURIComponent(edge)}&server=${serverID}#abcdefghijk23456`
const joinLink = `cloudfield://join?edge=${encodeURIComponent(edge)}&server=${serverID}&invitation=inv-7k2m9q4xbd#abcdefghijk23456`

const localCaps: GatewayCapabilities = {
  gateway: 'local',
  methods: ['*'],
  ws: ['events', 'attach', 'terminal'],
  local: ['link.status', 'edge.login', 'edge.status', 'edge.servers', 'edge.link', 'edge.claim', 'edge.join'],
}

const unlinked: LinkStatus = { server_configured: false, linked: false, addr: '', user: '', repo: '' }

const account = { id: 'acct_aaaaaaaaaaaaaaaaaaaaaaaaaa', provider: 'github', subject: '583231', login: 'octocat' }

const pending: EdgeLogin = {
  state: 'pending',
  edge,
  signin_origin: 'https://auth.example.test',
  user_code: 'WDJB-MJHT',
  verification_uri: 'https://auth.example.test/device',
}

const signedIn: EdgeStatus = { edges: [{ edge, account }] }

const buildBox: EdgeServer = { id: serverID, name: 'build-box', online: true, role: 'admin', kind: 'self-hosted' }
const oldBox: EdgeServer = { id: 'zyxwvutsrqponmlkjihgfedcba', name: 'old-box', online: false, role: 'viewer', kind: 'self-hosted' }

const linkResult = { server_id: serverID, edge, user: 'cloudfield', member: { id: 'mem_octo', display_name: 'Octo', role: 'admin' } }

function seed(linkStatus: LinkStatus = unlinked) {
  useStore.setState({
    workspaces: { [workspace.id]: workspace },
    activeWorkspace: workspace.id,
    info: serverInfo,
    capabilities: localCaps,
    hydrated: true,
    hydrationError: null,
    route: { name: 'onboarding', params: {} },
    linkStatus,
    connectionEpoch: 0,
    githubSetup: null,
  })
}

/** What a desktop shell does with a cloudfield://join or claim link. */
function handOver(kind: 'join' | 'claim', link: string) {
  window.history.replaceState(null, '', `/?token=t#${kind}=${encodeURIComponent(link)}`)
}

/** The one-time code, drawn one character per slot. */
const shownCode = (_: string, el: Element | null) => el?.getAttribute('data-slot') === 'device-code' && el.textContent === 'WDJB-MJHT'

async function row(name: string) {
  return (await within(await screen.findByRole('list', { name: 'Your servers' })).findByText(name)).closest('li')!
}

async function paste(link: string) {
  fireEvent.change(await screen.findByRole('textbox', { name: 'Have a link to a server?' }), { target: { value: link } })
  fireEvent.click(screen.getByRole('button', { name: 'Use link' }))
}

afterEach(() => {
  vi.restoreAllMocks()
  vi.unstubAllGlobals()
  vi.useRealTimers()
  forgetHandedLink()
  window.history.replaceState(null, '', '/')
})

describe('the first screen, signed out', () => {
  it('shows the logo, a headline, one sentence and one GitHub button, and no network words', async () => {
    seed()
    const { container } = render(<SignInScreen client={fakeApi()} />)

    expect(await screen.findByRole('heading', { level: 1, name: 'Sign in to Cloudfield' })).toBeDefined()
    expect(screen.getByText('Use your GitHub account to find your servers.')).toBeDefined()
    const buttons = screen.getAllByRole('button')
    expect(buttons.map((b) => b.textContent)).toEqual(['Sign in with GitHub'])
    expect(buttons[0].querySelector('svg')).not.toBeNull()
    expect(container.querySelector('[data-splash-target] img')?.getAttribute('src')).toBe('/cloudfield-logo-small.svg')
    expect(container.textContent).not.toMatch(/relay|edge|tailnet|SSH/i)
    expect(document.activeElement).toBe(document.body)
  })

  it('shows the code large with one button that copies it and another that opens the sign-in page, then the servers once the gateway reports the sign-in', async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true })
    // The desktop shell refuses a blank window and opens the address itself.
    const open = vi.spyOn(window, 'open').mockReturnValue(null)
    const writeText = vi.fn(async () => {})
    vi.stubGlobal('navigator', { ...navigator, clipboard: { writeText } })
    seed()
    const client = fakeApi({
      localEdgeStatus: vi
        .fn<() => Promise<EdgeStatus>>()
        .mockResolvedValueOnce({ edges: [] })
        .mockResolvedValueOnce({ edges: [], login: pending })
        .mockResolvedValue({ ...signedIn, login: { ...pending, state: 'signed_in', account } }),
      localEdgeLogin: vi.fn(async () => pending),
      localEdgeServers: vi.fn(async () => ({ edge, servers: [buildBox] })),
    })
    render(<SignInScreen client={client} />)
    const signInButton = await screen.findByRole('button', { name: 'Sign in with GitHub' })
    // Mounted empty before the sign-in, so its text is announced when it changes.
    const status = screen.getByRole('status')
    expect(status.textContent).toBe('')

    signInButton.focus()
    fireEvent.click(signInButton)

    expect(await screen.findByText(shownCode)).toBeDefined()
    expect(open).toHaveBeenLastCalledWith(pending.verification_uri, '_blank', 'noopener,noreferrer')
    expect(screen.getByText('Enter this code in your browser.')).toBeDefined()
    expect(screen.getByRole('status')).toBe(status)
    expect(status.textContent).toBe('Waiting for you to confirm the code')
    expect(document.activeElement).toBe(screen.getByRole('button', { name: 'Copy code' }))
    open.mockClear()
    fireEvent.click(screen.getByRole('button', { name: 'Copy code' }))
    expect(writeText).toHaveBeenCalledWith('WDJB-MJHT')
    expect(open).not.toHaveBeenCalled()
    fireEvent.click(screen.getByRole('button', { name: 'Open sign-in page' }))
    expect(open).toHaveBeenCalledWith(pending.verification_uri, '_blank', 'noopener,noreferrer')
    expect(screen.getByRole('heading', { level: 1 }).textContent).toBe('Sign in to Cloudfield')

    await vi.advanceTimersByTimeAsync(2000)
    await vi.advanceTimersByTimeAsync(2000)

    expect(await screen.findByRole('heading', { level: 1, name: 'Your servers' })).toBeDefined()
    expect(screen.getByText((_, el) => el?.tagName === 'SPAN' && el.textContent === 'Signed in as @octocat')).toBeDefined()
    expect((await row('build-box')).textContent).toContain('Admin / Online')
    expect(client.localEdgeServers).toHaveBeenCalledWith(edge)
  })

  it('stops waiting with a retry when another window replaces the sign-in', async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true })
    vi.spyOn(window, 'open').mockReturnValue(null)
    seed()
    const client = fakeApi({
      localEdgeStatus: vi
        .fn<() => Promise<EdgeStatus>>()
        .mockResolvedValueOnce({ edges: [] })
        .mockResolvedValue({ edges: [], login: { ...pending, user_code: 'QXRT-PLMN' } }),
      localEdgeLogin: vi.fn(async () => pending),
    })
    render(<SignInScreen client={client} />)

    fireEvent.click(await screen.findByRole('button', { name: 'Sign in with GitHub' }))
    expect(await screen.findByText(shownCode)).toBeDefined()
    await vi.advanceTimersByTimeAsync(2000)

    expect((await screen.findByRole('alert')).textContent).toBe('Sign-in did not finish. Sign-in was replaced by another window. Try again.')
    expect((screen.getByRole('button', { name: 'Sign in again' }) as HTMLButtonElement).disabled).toBe(false)
  })

  it('cancels a sign-in waiting on its code at the gateway, so reopening the screen does not bring the code back', async () => {
    seed()
    let cancelled = false
    const client = fakeApi({
      localEdgeStatus: vi.fn(async (): Promise<EdgeStatus> => (cancelled ? { edges: [] } : { edges: [], login: pending })),
      localEdgeLoginCancel: vi.fn(async (signedOut: string) => {
        cancelled = true
        return { edge: signedOut }
      }),
    })
    const view = render(<SignInScreen client={client} />)
    const cancel = await screen.findByRole('button', { name: 'Cancel' })

    cancel.focus()
    fireEvent.click(cancel)

    const signInButton = await screen.findByRole('button', { name: 'Sign in with GitHub' })
    expect(document.activeElement).toBe(signInButton)
    expect(screen.queryByText(shownCode)).toBeNull()
    expect(client.localEdgeLoginCancel).toHaveBeenCalledWith(edge)
    view.unmount()
    render(<SignInScreen client={client} />)
    expect(await screen.findByRole('button', { name: 'Sign in with GitHub' })).toBeDefined()
    expect(screen.queryByText(shownCode)).toBeNull()
  })

  it('resumes a sign-in still pending', async () => {
    seed()
    const client = fakeApi({ localEdgeStatus: vi.fn(async () => ({ edges: [], login: pending })) })
    render(<SignInScreen client={client} />)

    expect(await screen.findByText(shownCode)).toBeDefined()
    expect(client.localEdgeLogin).not.toHaveBeenCalled()
  })

  it('shows the gateway error word for word when the sign-in cannot start', async () => {
    vi.spyOn(window, 'open').mockReturnValue(null)
    seed()
    const text = 'edge.login: sign in: Post "https://edge.cloudfield.ai/v1/device": dial tcp: i/o timeout'
    const client = fakeApi({ localEdgeLogin: vi.fn(() => Promise.reject(new ApiError(503, text))) })
    render(<SignInScreen client={client} />)

    fireEvent.click(await screen.findByRole('button', { name: 'Sign in with GitHub' }))

    expect((await screen.findByRole('alert')).textContent).toBe(`Sign-in did not finish. ${text}`)
    expect(screen.getByRole('button', { name: 'Sign in again' })).toBeDefined()
  })

  it('shows why a sign-in failed, word for word, as muted detail under the title', async () => {
    seed()
    const text = 'sign in: code WDJB-MJHT expired before it was confirmed'
    const client = fakeApi({ localEdgeStatus: vi.fn(async () => ({ edges: [], login: { ...pending, state: 'failed' as const, error: text } })) })
    render(<SignInScreen client={client} />)

    expect((await screen.findByRole('alert')).textContent).toBe(`Sign-in did not finish. ${text}`)
    expect(screen.getByText(text).className).toBe('text-muted')
    expect(screen.getByRole('button', { name: 'Sign in again' })).toBeDefined()
  })

  it('moves on when a terminal links this computer while the screen is open', async () => {
    seed()
    const status: LinkStatus = { server_configured: true, linked: true, addr: 'box.tail1234.ts.net:2222', user: 'alice', repo: '' }
    const client = fakeApi({ localLinkStatus: vi.fn(async () => status) })
    render(<SignInScreen client={client} />)
    await screen.findByRole('button', { name: 'Sign in with GitHub' })

    fireEvent.focus(window)

    await vi.waitFor(() => expect(useStore.getState().connectionEpoch).toBe(1))
    expect(useStore.getState().linkStatus).toEqual(status)
    expect(useStore.getState().route).toMatchObject({ name: 'onboarding' })
  })
})

describe('the servers an account reaches', () => {
  it.each(['admin', 'collaborator'] as const)('prepares GitHub once after linking as %s and respects cancellation', async (role) => {
    seed()
    const client = fakeApi({
      localEdgeStatus: vi.fn(async () => signedIn),
      localEdgeServers: vi.fn(async () => ({ edge, servers: [buildBox] })),
      localEdgeLink: vi.fn(async () => ({ ...linkResult, member: { ...linkResult.member, role } })),
    })
    const view = render(<SignInScreen client={client} />)
    fireEvent.click(await screen.findByRole('button', { name: 'Open build-box' }))
    fireEvent.click(screen.getByRole('button', { name: 'Trust and open' }))
    await vi.waitFor(() => expect(useStore.getState().connectionEpoch).toBe(1))
    view.unmount()
    expect(client.githubOAuthStart).not.toHaveBeenCalled()
    useStore.setState({
      info: { ...serverInfo, features: ['github-personal-oauth'], member: { ...serverInfo.member, id: linkResult.member.id, role } },
      linkStatus: { ...unlinked, server_configured: true, edge_url: edge, server_id: serverID, link_key: 'linked-server' },
      onboardingWorkspace: '',
    })
    const wizard = render(<OnboardingRoute params={{}} client={client} />)
    await screen.findByText('ABCD-EFGH')
    expect(screen.getByText(/You signed in to Cloudfield as @octocat/)).toBeDefined()
    fireEvent.click(screen.getByRole('button', { name: 'Continue without GitHub' }))
    await vi.waitFor(() => expect(screen.queryByRole('region', { name: 'GitHub connection' })).toBeNull())
    expect(client.githubOAuthCancel).toHaveBeenCalledWith('oauth_test', 'linked-server')
    wizard.unmount()
    render(<OnboardingRoute params={{}} client={client} />)
    expect(screen.queryByRole('region', { name: 'GitHub connection' })).toBeNull()
    expect(client.githubOAuthStart).toHaveBeenCalledTimes(1)
  })

  it('honors a skip that completes while the repository picker is open', async () => {
    seed({ ...unlinked, server_configured: true, edge_url: edge, server_id: serverID })
    useStore.setState({
      info: { ...serverInfo, features: ['github-personal-oauth'] },
      githubSetup: { edge, server: serverID, member: serverInfo.member.id, epoch: 0, checked: false },
      onboardingStep: 'Repository', onboardingWorkspace: '',
    })
    const cancel = Promise.withResolvers<{ state: 'cancelled' }>()
    const client = fakeApi({ githubOAuthCancel: vi.fn(() => cancel.promise) })
    render(<OnboardingRoute params={{}} client={client} />)
    fireEvent.click(await screen.findByRole('button', { name: 'Continue without GitHub' }))
    fireEvent.click(screen.getByRole('button', { name: 'Add GitHub repository' }))
    const dialog = within(await screen.findByRole('dialog'))
    cancel.resolve({ state: 'cancelled' })
    await dialog.findByText('GitHub is not connected.')
    fireEvent.click(dialog.getByRole('button', { name: 'Cancel' }))
    await vi.waitFor(() => expect(screen.queryByRole('dialog')).toBeNull())
    expect(screen.queryByRole('region', { name: 'GitHub connection' })).toBeNull()
  })

  it('keeps manual checks read-only after a failed first probe and refreshes after a dialog login', async () => {
    seed({ ...unlinked, server_configured: true, edge_url: edge, server_id: serverID })
    useStore.setState({
      info: { ...serverInfo, features: ['github-personal-oauth'] },
      githubSetup: { edge, server: serverID, member: serverInfo.member.id, epoch: 0, checked: false },
      onboardingStep: 'Repository', onboardingWorkspace: '',
    })
    let login = ''
    const client = fakeApi({
      githubOAuthStatus: vi.fn().mockRejectedValueOnce(new Error('offline')).mockImplementation(async () => login ? { state: 'connected', login } : { state: 'disconnected' }),
      githubOAuthStart: vi.fn(async () => {
        login = 'octocat'
        return { state: 'connected' as const, login }
      }),
    })
    render(<OnboardingRoute params={{}} client={client} />)
    await screen.findByText('offline')
    fireEvent.click(screen.getByRole('button', { name: 'Check connection' }))
    await screen.findByText('GitHub is not connected.')
    expect(client.githubOAuthStart).not.toHaveBeenCalled()
    fireEvent.click(screen.getByRole('button', { name: 'Add GitHub repository' }))
    const dialog = within(await screen.findByRole('dialog'))
    await dialog.findByText('GitHub is not connected.')
    fireEvent.click(dialog.getByRole('button', { name: 'Connect GitHub' }))
    await dialog.findByText('Connected as octocat')
    fireEvent.click(dialog.getByRole('button', { name: 'Cancel' }))
    await vi.waitFor(() => expect(screen.queryByRole('dialog')).toBeNull())
    await screen.findByText('Connected as octocat')
    expect(client.githubOAuthStart).toHaveBeenCalledTimes(1)
  })

  it('opens a listed server only after the person confirms its id', async () => {
    seed()
    const client = fakeApi({
      localEdgeStatus: vi.fn(async () => signedIn),
      localEdgeServers: vi.fn(async () => ({ edge, servers: [buildBox, oldBox] })),
      localEdgeLink: vi.fn(async () => linkResult),
    })
    useStore.setState({ onboardingStep: 'First session', onboardingFurthest: 'First session' })
    render(<SignInScreen client={client} />)

    const openButton = await screen.findByRole('button', { name: 'Open build-box' })
    openButton.focus()
    fireEvent.click(openButton)
    const check = within(screen.getByRole('region', { name: 'Check build-box' }))
    expect(check.getByText('Anyone can name a server build-box; its ID proves which one it is.')).toBeDefined()
    expect(check.getByText('Ask the person who runs it to read you the ID their server shows, and open it only if it matches. They run:')).toBeDefined()
    expect(check.queryByText(/Have an invite link/)).toBeNull()
    expect(check.getByText(serverID)).toBeDefined()
    expect(check.getByRole('button', { name: 'Copy server ID' })).toBeDefined()
    expect(check.getByRole('button', { name: 'Copy sudo cloudfield-server edge status' })).toBeDefined()
    expect(document.activeElement).toBe(check.getByRole('button', { name: 'Trust and open' }))
    expect((await row('old-box')).textContent).toContain('Viewer / Offline')
    expect(within(await row('old-box')).getByText('old-box').className).toContain('text-muted')
    expect(within(await row('build-box')).getByText('build-box').className).toContain('text-text')
    expect(client.localEdgeLink).not.toHaveBeenCalled()

    fireEvent.click(check.getByRole('button', { name: 'Trust and open' }))

    await vi.waitFor(() => expect(useStore.getState().connectionEpoch).toBe(1))
    expect(client.localEdgeLink).toHaveBeenCalledWith(serverID, edge)
    // A new server starts the wizard at its first step, whatever an earlier walk reached.
    expect(useStore.getState()).toMatchObject({ route: { name: 'onboarding', params: {} }, onboardingStep: 'Repository' })
    // Busy until the dashboard moves onto the server.
    expect(screen.getByRole('button', { name: 'Opening…' })).toBeDefined()
  })

  it('joins a server the account is invited to with Join, after the same check of its id', async () => {
    seed()
    const invited: EdgeServer = { ...oldBox, name: 'team-box', online: true, invited: true }
    const client = fakeApi({
      localEdgeStatus: vi.fn(async () => signedIn),
      localEdgeServers: vi.fn(async () => ({ edge, servers: [buildBox, invited] })),
      localEdgeLink: vi.fn(async () => ({ ...linkResult, server_id: invited.id, member: { ...linkResult.member, role: 'viewer' } })),
    })
    render(<SignInScreen client={client} />)

    const item = within(await row('team-box'))
    expect(item.getByText('Invited as viewer')).toBeDefined()
    expect(within(await row('build-box')).getByText('Admin / Online')).toBeDefined()
    // The invitation comes first, before the servers the account already reaches.
    expect(within(screen.getByRole('list', { name: 'Your servers' })).getAllByRole('listitem')[0]).toBe(await row('team-box'))
    fireEvent.click(item.getByRole('button', { name: 'Join team-box' }))
    const check = within(screen.getByRole('region', { name: 'Check team-box' }))
    expect(check.getByText('Anyone can name a server team-box; its ID proves which one it is.')).toBeDefined()
    expect(check.getByText('Ask the person who runs it to read you the ID their server shows, and join only if it matches. They run:')).toBeDefined()
    expect(check.getByText('Have an invite link from them? Paste it below instead; it skips this check.')).toBeDefined()
    expect(check.getByText(invited.id)).toBeDefined()
    expect(client.localEdgeLink).not.toHaveBeenCalled()
    fireEvent.click(check.getByRole('button', { name: 'Trust and join' }))

    await vi.waitFor(() => expect(client.localEdgeLink).toHaveBeenCalledWith(invited.id, edge))
    expect(await screen.findByRole('button', { name: 'Joining…' })).toBeDefined()
  })

  it('cancels the check without opening anything', async () => {
    seed()
    const client = fakeApi({
      localEdgeStatus: vi.fn(async () => signedIn),
      localEdgeServers: vi.fn(async () => ({ edge, servers: [buildBox] })),
    })
    render(<SignInScreen client={client} />)

    fireEvent.click(await screen.findByRole('button', { name: 'Open build-box' }))
    const cancel = screen.getByRole('button', { name: 'Cancel' })
    cancel.focus()
    fireEvent.click(cancel)

    expect(screen.queryByRole('region', { name: 'Check build-box' })).toBeNull()
    expect(document.activeElement).toBe(screen.getByRole('button', { name: 'Open build-box' }))
    expect(client.localEdgeLink).not.toHaveBeenCalled()
  })

  it('goes back to the server this computer links without asking again', async () => {
    seed({ server_configured: true, linked: true, addr: '', user: 'cloudfield', repo: '', edge_url: edge, server_id: serverID })
    useStore.setState({ route: { name: 'onboarding', params: { link: 'another' } } })
    const client = fakeApi({
      localEdgeStatus: vi.fn(async () => signedIn),
      localEdgeServers: vi.fn(async () => ({ edge, servers: [buildBox] })),
    })
    render(<SignInScreen client={client} />)

    fireEvent.click(await screen.findByRole('button', { name: 'Open build-box' }))

    expect(useStore.getState().route.name).toBe('board')
    expect(client.localEdgeLink).not.toHaveBeenCalled()
  })

  it('says who to ask when the account reaches no servers, and how to set up one', async () => {
    seed()
    render(
      <SignInScreen
        client={fakeApi({ localEdgeStatus: vi.fn(async () => signedIn), localEdgeServers: vi.fn(async () => ({ edge, servers: [] })) })}
      />,
    )

    expect(await screen.findByText('No servers yet. Ask the person who runs your server to invite @octocat, or set up your own below.')).toBeDefined()
    expect(screen.getAllByRole('heading').map((h) => h.textContent)).toEqual(['Your servers'])
    expect(screen.queryByRole('list', { name: 'Your servers' })).toBeNull()
    expect(screen.getByRole('button', { name: 'Set up your own server' }).getAttribute('aria-expanded')).toBe('true')
    const install = 'curl -fsSL https://raw.githubusercontent.com/cloudfield-ai/cloudfield/main/scripts/install.sh | sh -s -- --vm-server'
    const commands = [install, 'sudo cloudfield-server edge status', 'sudo cloudfield-server edge claim-code']
    expect(screen.getAllByRole('code').map((node) => node.textContent)).toEqual(commands)
    // Each command stays on one line and scrolls sideways beside its copy button.
    for (const command of commands) {
      expect(screen.getByText(command).className).toContain('whitespace-pre')
      expect(screen.getByText(command).className).not.toContain('pre-wrap')
      expect(screen.getByRole('button', { name: `Copy ${command}` })).toBeDefined()
    }
    expect(screen.getByRole('link', { name: 'Quickstart' }).getAttribute('href')).toBe('https://github.com/cloudfield-ai/cloudfield/blob/main/docs/quickstart.md')
    expect(screen.getByText(/Formatting erases the disk/)).toBeDefined()
    expect(screen.getByText(/Keep the link private/)).toBeDefined()
    const field = screen.getByRole('textbox', { name: 'Have a link to a server?' })
    expect(field.getAttribute('placeholder')).toBe('Paste an invite or claim link')
    expect(field.className).toContain('placeholder:font-sans')
  })

  it('says an invitation waits on signing in again when GitHub confirmed the login over a day ago', async () => {
    vi.spyOn(window, 'open').mockReturnValue(null)
    seed()
    const client = fakeApi({
      localEdgeStatus: vi.fn(async () => signedIn),
      localEdgeServers: vi.fn(async () => ({ edge, servers: [], identity_stale: true })),
      localEdgeLogin: vi.fn(async () => pending),
    })
    render(<SignInScreen client={client} />)

    expect(
      await screen.findByText('You have an invitation to a server. Your GitHub sign-in is over 24 hours old, so sign in again to see it.'),
    ).toBeDefined()
    expect(screen.queryByText(/No servers yet/)).toBeNull()
    // Signing in again is the way forward, so the setup steps stay folded.
    expect(screen.getByRole('button', { name: 'Set up your own server' }).getAttribute('aria-expanded')).toBe('false')
    fireEvent.click(screen.getByRole('button', { name: 'Sign in again' }))
    await vi.waitFor(() => expect(client.localEdgeLogin).toHaveBeenCalled())
  })

  it('claims with a pasted claim link, and says it is one', async () => {
    seed()
    const client = fakeApi({
      localEdgeStatus: vi.fn(async () => signedIn),
      localEdgeServers: vi.fn(async () => ({ edge, servers: [] })),
      localEdgeClaim: vi.fn(async () => linkResult),
    })
    render(<SignInScreen client={client} />)

    await paste(claimLink)

    expect((await row('Your new server')).textContent).toContain('Claim link / Makes @octocat its admin')
    expect(screen.queryByText(/No servers yet/)).toBeNull()
    // The claim row is what to use next, so the setup steps fold away.
    expect(screen.getByRole('button', { name: 'Set up your own server' }).getAttribute('aria-expanded')).toBe('false')
    fireEvent.click(screen.getByRole('button', { name: 'Claim' }))
    await vi.waitFor(() => expect(useStore.getState().connectionEpoch).toBe(1))
    expect(client.localEdgeClaim).toHaveBeenCalledWith(claimCode, edge)
  })

  it('joins with a pasted invite link on the row of the server it names', async () => {
    seed()
    const client = fakeApi({
      localEdgeStatus: vi.fn(async () => signedIn),
      localEdgeServers: vi.fn(async () => ({ edge, servers: [buildBox, oldBox] })),
      localEdgeJoin: vi.fn(async () => linkResult),
    })
    render(<SignInScreen client={client} />)

    await paste(joinLink)

    // The link's row names the server by its ID until the list arrives.
    expect((await row('build-box')).textContent).toContain('Admin / Invite link')
    expect(within(screen.getByRole('list', { name: 'Your servers' })).getAllByText('build-box')).toHaveLength(1)
    fireEvent.click(screen.getByRole('button', { name: 'Join build-box' }))
    await vi.waitFor(() => expect(useStore.getState().connectionEpoch).toBe(1))
    expect(client.localEdgeJoin).toHaveBeenCalledWith(joinLink)
  })

  it('refuses text that is neither link', async () => {
    seed()
    render(<SignInScreen client={fakeApi({ localEdgeStatus: vi.fn(async () => signedIn), localEdgeServers: vi.fn(async () => ({ edge, servers: [] })) })} />)

    await paste('https://example.test/not-a-link')

    expect(screen.getByRole('alert').textContent).toBe('That is not a claim or invite link.')
  })

  it('signs in where a pasted claim link names another address, then offers the claim', async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true })
    vi.spyOn(window, 'open').mockReturnValue(null)
    seed()
    const custom = 'https://edge.custom.test:8443'
    const customLogin = { ...pending, edge: custom }
    let confirmed = false
    const client = fakeApi({
      localEdgeStatus: vi.fn(async (): Promise<EdgeStatus> =>
        confirmed ? { edges: [{ edge, account }, { edge: custom, account }], login: { ...customLogin, state: 'signed_in', account } } : signedIn,
      ),
      localEdgeLogin: vi.fn(async () => customLogin),
      localEdgeServers: vi.fn(async () => ({ edge, servers: [] })),
      localEdgeClaim: vi.fn(async () => linkResult),
    })
    render(<SignInScreen client={client} />)

    await paste(`cloudfield://claim?edge=${encodeURIComponent(custom)}&server=${serverID}#abcdefghijk23456`)

    expect(await screen.findByText('Sign in with GitHub to claim your new server. You become its admin.')).toBeDefined()
    fireEvent.click(await screen.findByRole('button', { name: 'Sign in with GitHub' }))
    expect(client.localEdgeLogin).toHaveBeenCalledWith(custom)
    await screen.findByText(shownCode)
    confirmed = true
    await vi.advanceTimersByTimeAsync(2000)
    fireEvent.click(await screen.findByRole('button', { name: 'Claim' }, { timeout: 4000 }))
    await vi.waitFor(() => expect(client.localEdgeClaim).toHaveBeenCalledWith(claimCode, custom))
  })

  it('makes the person choose whose servers to list when signed in at two addresses', async () => {
    seed()
    const other = 'https://edge.other.test'
    const client = fakeApi({
      localEdgeStatus: vi.fn(async () => ({ edges: [{ edge, account }, { edge: other, account: { ...account, login: 'octo-work' } }] })),
      localEdgeServers: vi.fn(async (e: string) => ({ edge: e, servers: e === other ? [{ ...buildBox, name: 'work-box' }] : [buildBox] })),
    })
    render(<SignInScreen client={client} />)

    const choice = within(await screen.findByRole('group', { name: /signed in at 2 addresses/ }))
    expect(client.localEdgeServers).not.toHaveBeenCalled()
    fireEvent.click(choice.getByRole('radio', { name: 'edge.other.test as octo-work (GitHub)' }))

    expect(await screen.findByText('work-box')).toBeDefined()
    expect(client.localEdgeServers).toHaveBeenCalledWith(other)
    expect(client.localEdgeServers).not.toHaveBeenCalledWith(edge)
  })
})

describe('a link handed over by the OS', () => {
  it('lands filled in, joins in one click, and takes the link off the address', async () => {
    handOver('join', joinLink)
    seed()
    const client = fakeApi({
      localEdgeStatus: vi.fn(async () => signedIn),
      localEdgeServers: vi.fn(async () => ({ edge, servers: [] })),
      localEdgeJoin: vi.fn(async () => linkResult),
    })
    render(<SignInScreen client={client} />)

    expect(window.location.search).toBe('?token=t')
    expect(window.location.hash).toBe('')
    expect((await row(serverID)).textContent).toContain('Invite link')
    fireEvent.click(await screen.findByRole('button', { name: `Join ${serverID}` }))

    await vi.waitFor(() => expect(useStore.getState().connectionEpoch).toBe(1))
    expect(client.localEdgeJoin).toHaveBeenCalledWith(joinLink)
  })

  it('keeps an invite link through the sign-in, so nothing is pasted twice', async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true })
    vi.spyOn(window, 'open').mockReturnValue(null)
    handOver('join', joinLink)
    seed()
    const client = fakeApi({
      localEdgeStatus: vi
        .fn<() => Promise<EdgeStatus>>()
        .mockResolvedValueOnce({ edges: [] })
        .mockResolvedValue({ ...signedIn, login: { ...pending, state: 'signed_in', account } }),
      localEdgeLogin: vi.fn(async () => pending),
      localEdgeServers: vi.fn(async () => ({ edge, servers: [buildBox] })),
    })
    render(<SignInScreen client={client} />)

    expect(await screen.findByText('Sign in with the GitHub account your invitation names to join its server.')).toBeDefined()
    fireEvent.click(screen.getByRole('button', { name: 'Sign in with GitHub' }))
    expect(client.localEdgeLogin).toHaveBeenCalledWith(edge)
    await screen.findByText(shownCode)
    await vi.advanceTimersByTimeAsync(2000)

    expect(await screen.findByRole('button', { name: 'Join build-box' }, { timeout: 4000 })).toBeDefined()
  })

  it('shows a refusal to join word for word, and does not ask again by itself', async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true })
    handOver('join', joinLink)
    seed()
    const text = 'device "laptop", signed in as github account octocat, is waiting for approval: this server is older and still approves each device. ' +
      'Its admin updates it, or approves the device on the server with:\n  sudo cloudfield-server device approve ABCD-EFGH'
    const client = fakeApi({
      localEdgeStatus: vi.fn(async () => signedIn),
      localEdgeServers: vi.fn(async () => ({ edge, servers: [] })),
      localEdgeJoin: vi.fn().mockRejectedValue(new ApiError(409, text, undefined, { refusal: { kind: 'device-pending', approval_code: 'ABCD-EFGH' } })),
    })
    render(<SignInScreen client={client} />)

    fireEvent.click(await screen.findByRole('button', { name: `Join ${serverID}` }))

    expect((await screen.findByRole('alert')).textContent).toBe(text)
    await vi.advanceTimersByTimeAsync(10_000)
    expect(client.localEdgeJoin).toHaveBeenCalledTimes(1)
    expect(screen.getByRole('button', { name: `Join ${serverID}` })).toBeDefined()
  })

  it('offers a new sign-in when the invitation names another account', async () => {
    vi.spyOn(window, 'open').mockReturnValue(null)
    handOver('join', joinLink)
    seed()
    const wrong = new ApiError(403, 'this invitation is for octocat, and this device signed in as hubot', undefined, {
      refusal: { kind: 'join-wrong', user: 'octocat', account: 'hubot' },
    })
    const client = fakeApi({
      localEdgeStatus: vi.fn(async () => ({ edges: [{ edge, account: { ...account, login: 'hubot' } }] })),
      localEdgeServers: vi.fn(async () => ({ edge, servers: [] })),
      localEdgeLogin: vi.fn(async () => pending),
      localEdgeJoin: vi.fn().mockRejectedValue(wrong),
    })
    render(<SignInScreen client={client} />)

    fireEvent.click(await screen.findByRole('button', { name: `Join ${serverID}` }))
    expect((await screen.findByRole('alert')).textContent).toBe('this invitation is for octocat, and this device signed in as hubot')
    fireEvent.click(screen.getByRole('button', { name: 'Sign in with another account' }))

    expect(client.localEdgeLogin).toHaveBeenCalledWith(edge)
    expect(await screen.findByText(shownCode)).toBeDefined()
  })

  it('goes back to signing in, saying why, when the saved sign-in was revoked', async () => {
    handOver('join', joinLink)
    seed()
    const text = 'the edge revoked this device token; sign in again'
    const client = fakeApi({
      localEdgeStatus: vi.fn(async () => signedIn),
      localEdgeServers: vi.fn(async () => ({ edge, servers: [] })),
      localEdgeJoin: vi.fn().mockRejectedValue(new ApiError(503, text, undefined, { refusal: { kind: 'token-revoked' } })),
    })
    render(<SignInScreen client={client} />)

    fireEvent.click(await screen.findByRole('button', { name: `Join ${serverID}` }))

    expect(await screen.findByRole('heading', { level: 1, name: 'Sign in to Cloudfield' })).toBeDefined()
    expect(screen.getByRole('alert').textContent).toBe(`Signed out. ${text}`)
    expect(screen.getByRole('button', { name: 'Sign in again' })).toBeDefined()
  })

  it('signs out to switch accounts', async () => {
    seed()
    let out = false
    const client = fakeApi({
      localEdgeStatus: vi.fn(async () => (out ? { edges: [] } : signedIn)),
      localEdgeServers: vi.fn(async () => ({ edge, servers: [buildBox] })),
      localEdgeLogout: vi.fn(async (signedOut: string) => {
        out = true
        return { edge: signedOut }
      }),
    })
    render(<SignInScreen client={client} />)

    fireEvent.click(await screen.findByRole('button', { name: 'Sign out' }))

    expect(await screen.findByRole('heading', { level: 1, name: 'Sign in to Cloudfield' })).toBeDefined()
    expect(client.localEdgeLogout).toHaveBeenCalledWith(edge)
    expect(screen.getByRole('button', { name: 'Sign in with GitHub' })).toBeDefined()
  })

  it('asks before a sign-out that disconnects the server this computer links through that edge', async () => {
    seed({ server_configured: true, linked: true, addr: '', user: 'cloudfield', repo: '', edge_url: edge, server_id: serverID })
    useStore.setState({ route: { name: 'onboarding', params: { link: 'another' } } })
    const client = fakeApi({
      localEdgeStatus: vi.fn(async () => signedIn),
      localEdgeServers: vi.fn(async () => ({ edge, servers: [buildBox] })),
    })
    render(<SignInScreen client={client} />)
    await row('build-box')

    fireEvent.click(screen.getByRole('button', { name: 'Sign out' }))
    const asked = within(await screen.findByRole('alertdialog'))
    expect(asked.getByText('Signing out disconnects build-box on this computer until you sign in again.')).toBeDefined()
    fireEvent.click(asked.getByRole('button', { name: 'Cancel' }))
    expect(client.localEdgeLogout).not.toHaveBeenCalled()

    fireEvent.click(screen.getByRole('button', { name: 'Sign out' }))
    fireEvent.click(within(await screen.findByRole('alertdialog')).getByRole('button', { name: 'Sign out' }))
    await vi.waitFor(() => expect(client.localEdgeLogout).toHaveBeenCalledWith(edge))
  })

  it('asks before a sign-out that disconnects other saved servers this computer reaches through that edge', async () => {
    const lab = { name: 'lab', addr: serverID, edge_url: edge }
    seed({ server_configured: true, linked: true, addr: 'box:2222', user: 'cloudfield', repo: '', default: { name: '', addr: 'box:2222' }, links: [lab] })
    useStore.setState({ route: { name: 'onboarding', params: { link: 'another' } } })
    const client = fakeApi({
      localEdgeStatus: vi.fn(async () => signedIn),
      localEdgeServers: vi.fn(async () => ({ edge, servers: [buildBox] })),
    })
    const view = render(<SignInScreen client={client} />)
    await row('build-box')

    fireEvent.click(screen.getByRole('button', { name: 'Sign out' }))
    expect(
      within(await screen.findByRole('alertdialog')).getByText(
        'Signing out disconnects the servers this computer reaches through edge.example.test until you sign in again.',
      ),
    ).toBeDefined()
    expect(client.localEdgeLogout).not.toHaveBeenCalled()
    view.unmount()

    // On a server through the same edge, it is named with the rest.
    seed({ server_configured: true, linked: true, addr: '', user: 'cloudfield', repo: '', edge_url: edge, server_id: serverID, default: { name: '', addr: serverID, edge_url: edge }, links: [{ ...lab, addr: 'zyxwvutsrqponmlkjihgfedcba' }] })
    useStore.setState({ route: { name: 'onboarding', params: { link: 'another' } } })
    render(<SignInScreen client={client} />)
    await row('build-box')
    fireEvent.click(screen.getByRole('button', { name: 'Sign out' }))
    expect(
      within(await screen.findByRole('alertdialog')).getByText(
        'Signing out disconnects build-box and the other servers this computer reaches through edge.example.test until you sign in again.',
      ),
    ).toBeDefined()
  })

  it('replaces a handed link with one handed over later', async () => {
    seed()
    const client = fakeApi({
      localEdgeStatus: vi.fn(async () => signedIn),
      localEdgeServers: vi.fn(async () => ({ edge, servers: [] })),
    })
    render(<SignInScreen client={client} />)
    useStore.setState({ route: { name: 'board', params: {} } })
    const unbind = bindRouteToUrl(useStore)
    expect(await screen.findByText(/No servers yet/)).toBeDefined()

    handOver('claim', claimLink)
    window.dispatchEvent(new HashChangeEvent('hashchange'))

    expect(await screen.findByText('Your new server')).toBeDefined()
    expect(useStore.getState().route.name).toBe('onboarding')
    expect(window.location.hash).toBe('')
    unbind()
  })

  it('leaves a handed link with Back on a computer that already links a server', async () => {
    handOver('claim', claimLink)
    seed({ server_configured: true, linked: true, addr: 'build-box:2222', user: 'cloudfield', repo: '' })
    render(<SignInScreen client={fakeApi({ localEdgeStatus: vi.fn(async () => signedIn), localEdgeServers: vi.fn(async () => ({ edge, servers: [] })) })} />)

    expect(await screen.findByText('Your new server')).toBeDefined()
    fireEvent.click(screen.getByRole('button', { name: 'Back' }))

    expect(useStore.getState().route.name).toBe('board')
  })

  it('shows the command where the dashboard cannot join or claim itself', async () => {
    handOver('join', joinLink)
    seed()
    useStore.setState({ capabilities: { ...localCaps, local: [] } })
    const client = fakeApi()
    const view = render(<SignInScreen client={client} />)

    expect(within(screen.getByRole('region', { name: 'Link from a terminal' })).getByText(`cloudfield link '${joinLink}'`)).toBeDefined()
    expect(client.localEdgeJoin).not.toHaveBeenCalled()
    view.unmount()

    const custom = 'https://edge.example.test:8443'
    handOver('claim', `cloudfield://claim?edge=${encodeURIComponent(custom)}&server=${serverID}#abcdefghijk23456`)
    render(<SignInScreen client={client} />)
    expect(within(screen.getByRole('region', { name: 'Link from a terminal' })).getByText(`cloudfield link --claim ${claimCode} --edge ${custom}`)).toBeDefined()
  })
})

describe('an update before sign-in', () => {
  const updating: GatewayCapabilities = { ...localCaps, local: [...localCaps.local!, 'update.check', 'update.apply'] }

  it('offers the sidebar update line at the bottom of an unlinked computer, and its Update opens the same dialog', async () => {
    seed()
    useStore.setState({ capabilities: updating, update: updateStatus(), clientApply: { name: 'idle' }, updatesOpen: false })
    const client = fakeApi()
    render(<SignInScreen client={client} />)
    await screen.findByRole('button', { name: 'Sign in with GitHub' })

    const line = screen.getByText('Cloudfield 1.3.0 is available').closest('p')!
    fireEvent.click(within(line).getByRole('button', { name: 'Update' }))

    expect(useStore.getState().updatesOpen).toBe(true)
    const dialog = within(await screen.findByRole('dialog', { name: 'Updates' }))
    fireEvent.click(dialog.getByRole('button', { name: 'Update now' }))
    await vi.waitFor(() => expect(client.localUpdateApply).toHaveBeenCalledOnce())
  })

  it('shows no update line while this computer is current', async () => {
    seed()
    useStore.setState({ capabilities: updating, update: updateStatus({ cli: { ...updateStatus().cli, latest: 'v1.2.3', update_available: false } }), clientApply: { name: 'idle' }, updatesOpen: false })
    render(<SignInScreen client={fakeApi()} />)
    await screen.findByRole('button', { name: 'Sign in with GitHub' })

    expect(screen.queryByText(/is available/)).toBeNull()
    expect(screen.queryByRole('button', { name: 'Update' })).toBeNull()
  })
})
