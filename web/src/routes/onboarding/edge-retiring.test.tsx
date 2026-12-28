import { fireEvent, render, screen } from '@testing-library/react'
import type { EdgeStatusNotice, EdgeStatus, GatewayCapabilities, LinkStatus, ServerEdge } from '@/lib/types'
import { forgetHandedLink } from '@/lib/url-state'
import { EdgeSignIn } from '@/routes/onboarding/edge-link'
import { SignInScreen } from '@/routes/onboarding/sign-in'
import { useStore } from '@/store'
import { fakeApi, serverInfo, workspace } from '@/test/fixtures'

/** The one-time code, drawn one character per slot. */
const shownCode = (_: string, el: Element | null) => el?.getAttribute('data-slot') === 'device-code' && el.textContent === 'WDJB-MJHT'

const edge = 'https://old.example.test'
const next = 'https://new.example.test'

const localCaps: GatewayCapabilities = {
  gateway: 'local',
  methods: ['*'],
  ws: ['events', 'attach', 'terminal'],
  local: ['link.status', 'edge.login', 'edge.status', 'edge.servers', 'edge.link', 'edge.claim', 'edge.join'],
}

const unlinked: LinkStatus = { server_configured: false, linked: false, addr: '', user: '', repo: '' }
const account = { id: 'acct_aaaaaaaaaaaaaaaaaaaaaaaaaa', provider: 'github', subject: '583231', login: 'octocat' }

const serverEdge: ServerEdge = {
  edge_url: edge,
  server_id: 'abcdefghijklmnopqrstuvwxyz',
  owner: null,
  connected: true,
  claimed: true,
}

function seed() {
  useStore.setState({
    workspaces: { [workspace.id]: workspace },
    activeWorkspace: workspace.id,
    info: serverInfo,
    capabilities: localCaps,
    hydrated: true,
    hydrationError: null,
    route: { name: 'onboarding', params: {} },
    onboarded: false,
    linkStatus: unlinked,
    edge: null,
  })
}

/** The line that says which account the servers are listed for. */
function signedInAs(login: string) {
  return screen.getByText((_, el) => el?.tagName === 'SPAN' && el.textContent === `Signed in as @${login}`)
}

const box = (name: string) => ({ id: serverEdge.server_id, name, role: 'admin', online: true, kind: 'self-hosted' as const })

async function open(retiring?: EdgeStatusNotice, alsoAt: string[] = [], serversError?: Error) {
  const status: EdgeStatus = { edges: [{ edge, account, retiring }, ...alsoAt.map((e) => ({ edge: e, account }))] }
  const client = fakeApi({
    localLinkStatus: vi.fn(async () => unlinked),
    localEdgeStatus: vi.fn(async () => status),
    localEdgeServers: vi.fn(async () => {
      if (serversError) throw serversError
      return { edge, servers: [] }
    }),
    localEdgeLogin: vi.fn(async () => ({
      state: 'pending' as const, edge: next, signin_origin: next, user_code: 'WDJB-MJHT', verification_uri: `${next}/device`,
    })),
  })
  render(<SignInScreen client={client} />)
  if (alsoAt.length === 0) await vi.waitFor(() => expect(client.localEdgeServers).toHaveBeenCalled())
  if (retiring) await vi.waitFor(() => expect(noticeText()).not.toBeNull())
  return client
}

/** The notice's title and its first line, as a person reads them. */
function noticeCallout(): Element | undefined {
  return [...document.querySelectorAll('[data-slot="callout"]')].find((c) => / says it is /.test(c.textContent ?? ''))
}

function noticeText(): string | null {
  const callout = noticeCallout()
  if (!callout) return null
  const title = callout.querySelector('[data-slot="callout-title"]')!
  const said = callout.querySelector('p')!
  return `${title.textContent} / ${said.textContent}`
}

afterEach(() => {
  vi.useRealTimers()
  vi.restoreAllMocks()
  forgetHandedLink()
  window.history.replaceState(null, '', '/')
})

describe('a signed-in edge that says its address is retiring', () => {
  it('shows nothing without a notice, and asks for notices apart from the sign-in', async () => {
    seed()
    const client = await open()
    expect(noticeText()).toBeNull()
    expect(vi.mocked(client.localEdgeStatus).mock.calls.map(([notices]) => !!notices)).toEqual([false, true])
  })

  it('takes the new address\'s sign-in from the same answer as the notice', async () => {
    seed()
    const client = await open({ state: 'retiring', replacement: next }, [next])
    expect(noticeText()).toContain('You are already signed in at https://new.example.test.')
    vi.mocked(client.localEdgeStatus).mockResolvedValue({ edges: [{ edge, account, retiring: { state: 'retiring', replacement: next } }] })
    window.dispatchEvent(new Event('focus'))
    await vi.waitFor(() => expect(noticeText()).toContain('Confirm that address with whoever runs the edge'))
  })

  it('keeps the latest answer when a slower earlier one arrives after it', async () => {
    seed()
    const client = await open()
    let first: (s: EdgeStatus) => void = () => {}
    vi.mocked(client.localEdgeStatus)
      .mockImplementationOnce(() => new Promise((resolve) => (first = resolve)))
      .mockResolvedValueOnce({ edges: [{ edge, account, retiring: { state: 'retired', replacement: next } }] })
    window.dispatchEvent(new Event('focus'))
    window.dispatchEvent(new Event('focus'))
    await vi.waitFor(() => expect(noticeText()).toContain('says it is retired'))
    first({ edges: [{ edge, account, retiring: { state: 'retiring', replacement: 'https://other.example.test' } }] })
    await new Promise((resolve) => setTimeout(resolve, 50))
    expect(noticeText()).toContain('says it is retired')
  })

  it('drops the server list it showed once the address says it is retired', async () => {
    seed()
    const client = fakeApi({
      localLinkStatus: vi.fn(async () => unlinked),
      localEdgeStatus: vi.fn(async (): Promise<EdgeStatus> => ({ edges: [{ edge, account }] })),
      localEdgeServers: vi.fn(async () => ({ edge, servers: [box('work box')] })),
    })
    render(<SignInScreen client={client} />)
    expect(await screen.findByRole('button', { name: 'Open work box' })).toBeDefined()
    vi.mocked(client.localEdgeStatus).mockResolvedValue({ edges: [{ edge, account, retiring: { state: 'retired', replacement: next } }] })
    window.dispatchEvent(new Event('focus'))
    await vi.waitFor(() => expect(noticeText()).toContain('says it is retired'))
    expect(screen.queryByRole('button', { name: 'Open work box' })).toBeNull()
    expect(screen.queryByRole('form', { name: 'Have a link to a server?' })).toBeNull()
  })

  it('offers the new sign-in beside a retired edge, choosing nothing for the person', async () => {
    seed()
    const client = await open({ state: 'retired', replacement: next })
    expect(screen.queryAllByRole('radio', { name: / as / })).toHaveLength(0)
    vi.mocked(client.localEdgeStatus).mockResolvedValue({
      edges: [{ edge, account, retiring: { state: 'retired', replacement: next } }, { edge: next, account }],
    })
    window.dispatchEvent(new Event('focus'))
    await vi.waitFor(() => expect(noticeText()).toContain('You are already signed in at https://new.example.test.'))
    const radios = screen.getAllByRole('radio', { name: / as / })
    expect(radios.map((r) => [document.querySelector(`label[for="${r.id}"]`)?.textContent, r.getAttribute('aria-checked')])).toEqual([
      ['old.example.test as octocat (GitHub), says it is retired', 'true'],
      ['new.example.test as octocat (GitHub)', 'false'],
    ])
  })

  it('reloads the server list when the same edge is now signed in as another account', async () => {
    seed()
    const bob = { ...account, id: 'acct_bbbbbbbbbbbbbbbbbbbbbbbbbb', login: 'bob' }
    const client = fakeApi({
      localLinkStatus: vi.fn(async () => unlinked),
      localEdgeStatus: vi.fn(async (): Promise<EdgeStatus> => ({ edges: [{ edge, account }] })),
      localEdgeServers: vi.fn(async () => ({ edge, servers: [box('alice box')] })),
    })
    render(<SignInScreen client={client} />)
    expect(await screen.findByRole('button', { name: 'Open alice box' })).toBeDefined()
    vi.mocked(client.localEdgeStatus).mockResolvedValue({ edges: [{ edge, account: bob }] })
    vi.mocked(client.localEdgeServers).mockResolvedValue({ edge, servers: [box('bob box')] })
    window.dispatchEvent(new Event('focus'))
    expect(await screen.findByRole('button', { name: 'Open bob box' })).toBeDefined()
    expect(screen.queryByRole('button', { name: 'Open alice box' })).toBeNull()
    expect(signedInAs('bob')).toBeDefined()
  })

  it('goes back to signing in when the chosen edge was signed out elsewhere, and on once signed in again', async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true })
    vi.spyOn(window, 'open').mockReturnValue(null)
    seed()
    const client = await open()
    vi.mocked(client.localEdgeStatus).mockResolvedValue({ edges: [] })
    window.dispatchEvent(new Event('focus'))
    fireEvent.click(await screen.findByRole('button', { name: 'Sign in with GitHub' }))
    expect(await screen.findByText(shownCode)).toBeDefined()
    const login = { edge: next, signin_origin: next, user_code: 'WDJB-MJHT', verification_uri: `${next}/device` }
    vi.mocked(client.localEdgeStatus).mockResolvedValue({ edges: [{ edge: next, account }], login: { ...login, state: 'signed_in', account } })
    await vi.advanceTimersByTimeAsync(2000)
    await vi.waitFor(() => expect(signedInAs('octocat')).toBeDefined(), { timeout: 5000 })
    await new Promise((resolve) => setTimeout(resolve, 100))
    expect(screen.queryByRole('button', { name: 'Sign in with GitHub' })).toBeNull()
  })

  it('waits for the edge it signed in to among the rows', async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true })
    vi.spyOn(window, 'open').mockReturnValue(null)
    const login = { edge, signin_origin: edge, user_code: 'WDJB-MJHT', verification_uri: `${edge}/device` }
    let answers = 0
    const client = fakeApi({
      localEdgeStatus: vi.fn(async (): Promise<EdgeStatus> => {
        answers++
        if (answers === 1) return { edges: [], login: { ...login, state: 'pending' } }
        if (answers === 2) return { edges: [{ edge: next, account }], login: { ...login, state: 'signed_in', account } }
        return { edges: [{ edge: next, account }, { edge, account }], login: { ...login, state: 'signed_in', account } }
      }),
      localEdgeServers: vi.fn(async () => ({ edge, servers: [] })),
    })
    render(<EdgeSignIn client={client} link={null} onLink={vi.fn()} onLinked={vi.fn()} />)
    expect(await screen.findByText(shownCode)).toBeDefined()
    await vi.advanceTimersByTimeAsync(2000)
    await vi.waitFor(() => expect(answers).toBe(2), { timeout: 5000 })
    expect(screen.getByText(shownCode)).toBeDefined()
    await vi.advanceTimersByTimeAsync(2000)
    await vi.waitFor(() => expect(signedInAs('octocat')).toBeDefined(), { timeout: 5000 })
  })

  it('takes a sign-in at another spelling of the new address for none', async () => {
    seed()
    await open({ state: 'retiring', replacement: next }, [next + ':443'])
    expect(noticeText()).toContain('Confirm that address with whoever runs the edge before you sign in there.')
  })

  it('asks for notices again when the window gets focus', async () => {
    seed()
    const client = await open()
    vi.mocked(client.localEdgeStatus).mockResolvedValue({ edges: [{ edge, account, retiring: { state: 'retired', replacement: next } }] })
    window.dispatchEvent(new Event('focus'))
    await vi.waitFor(() => expect(noticeText()).toContain('old.example.test says it is retired'))
    expect(client.localEdgeStatus).toHaveBeenLastCalledWith(true)
  })

  it('shows the notice as the old address says it, as text only', async () => {
    seed()
    const client = await open({ state: 'retiring', replacement: next, date: '2027-03-01' })
    expect(noticeText()).toBe(
      'old.example.test says it is retiring on 2027-03-01 and that its new address is https://new.example.test. / Confirm that address with whoever runs the edge before you sign in there. Then run cloudfield login --edge <new address>.',
    )
    expect(noticeCallout()!.querySelector('input, button')).toBeNull()
    expect(screen.queryByRole('textbox', { name: /sign in/i })).toBeNull()
    expect(client.localEdgeLogin).not.toHaveBeenCalled()
  })

  it('says when this computer is already signed in at the new address', async () => {
    seed()
    await open({ state: 'retiring', replacement: next }, [next])
    expect(noticeText()).toBe(
      'old.example.test says it is retiring and that its new address is https://new.example.test. / You are already signed in at https://new.example.test.',
    )
  })

  it('says a retired address is retired, before its refusal, with no dead ends', async () => {
    seed()
    await open({ state: 'retired', replacement: next }, [], new Error('edge.servers: list servers: old.example.test refused: retired (HTTP 410)'))
    expect(noticeText()).toBe(
      'old.example.test says it is retired and that its new address is https://new.example.test. / Confirm that address with whoever runs the edge before you sign in there. Then run cloudfield login --edge <new address>.',
    )
    const refusal = await screen.findByText(/refused: retired \(HTTP 410\)/)
    expect(refusal.compareDocumentPosition(noticeCallout()!) & Node.DOCUMENT_POSITION_PRECEDING).toBeTruthy()
    expect(screen.queryByRole('button', { name: 'Retry' })).toBeNull()
    expect(screen.queryByRole('form', { name: 'Have a link to a server?' })).toBeNull()
  })

  it('shows the notice of an edge signed in to just now, without a remount', async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true })
    vi.spyOn(window, 'open').mockReturnValue(null)
    const login = { edge, signin_origin: edge, user_code: 'WDJB-MJHT', verification_uri: `${edge}/device` }
    let done = false
    const client = fakeApi({
      localEdgeStatus: vi.fn(async (): Promise<EdgeStatus> =>
        done
          ? { edges: [{ edge, account, retiring: { state: 'retiring', replacement: next } }], login: { ...login, state: 'signed_in', account } }
          : { edges: [], login: { ...login, state: 'pending' } },
      ),
      localEdgeServers: vi.fn(async () => ({ edge, servers: [] })),
    })
    render(<EdgeSignIn client={client} link={null} onLink={vi.fn()} onLinked={vi.fn()} />)
    expect(await screen.findByText(shownCode)).toBeDefined()
    done = true
    await vi.advanceTimersByTimeAsync(2000)
    await vi.waitFor(() => expect(noticeText()).not.toBeNull(), { timeout: 5000 })
    expect(vi.mocked(client.localEdgeStatus).mock.calls.filter(([notices]) => notices).length).toBe(1)
  })

  it('finishes a sign-in while the notices cannot be read', async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true })
    vi.spyOn(window, 'open').mockReturnValue(null)
    const login = { edge, signin_origin: edge, user_code: 'WDJB-MJHT', verification_uri: `${edge}/device` }
    let done = false
    const client = fakeApi({
      localEdgeStatus: vi.fn(async (notices?: boolean): Promise<EdgeStatus> => {
        if (notices) throw new Error('edge.status: the gateway is restarting')
        return done ? { edges: [{ edge, account }], login: { ...login, state: 'signed_in', account } } : { edges: [], login: { ...login, state: 'pending' } }
      }),
      localEdgeServers: vi.fn(async () => ({ edge, servers: [] })),
    })
    render(<EdgeSignIn client={client} link={null} onLink={vi.fn()} onLinked={vi.fn()} />)
    expect(await screen.findByText(shownCode)).toBeDefined()
    done = true
    await vi.advanceTimersByTimeAsync(2000)
    await vi.waitFor(() => expect(signedInAs('octocat')).toBeDefined(), { timeout: 5000 })
  })

  it('keeps waiting while a finished sign-in has no entry yet', async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true })
    vi.spyOn(window, 'open').mockReturnValue(null)
    const login = { edge, signin_origin: edge, user_code: 'WDJB-MJHT', verification_uri: `${edge}/device` }
    let answers = 0
    const client = fakeApi({
      localEdgeStatus: vi.fn(async (): Promise<EdgeStatus> => {
        answers++
        if (answers === 1) return { edges: [], login: { ...login, state: 'pending' } }
        if (answers === 2) return { edges: [], login: { ...login, state: 'signed_in', account } }
        return { edges: [{ edge, account }], login: { ...login, state: 'signed_in', account } }
      }),
      localEdgeServers: vi.fn(async () => ({ edge, servers: [] })),
    })
    render(<EdgeSignIn client={client} link={null} onLink={vi.fn()} onLinked={vi.fn()} />)
    expect(await screen.findByText(shownCode)).toBeDefined()
    await vi.advanceTimersByTimeAsync(2000)
    await vi.waitFor(() => expect(answers).toBe(2), { timeout: 5000 })
    expect(screen.getByText(shownCode)).toBeDefined()
    await vi.advanceTimersByTimeAsync(2000)
    await vi.waitFor(() => expect(signedInAs('octocat')).toBeDefined(), { timeout: 5000 })
  })

  it('finds the gateway\'s sign-in for a claim that spells its edge differently, on entering', async () => {
    const claim = `cloudfield://claim?edge=${encodeURIComponent('HTTPS://Old.example.test/')}&server=${serverEdge.server_id}#abcdefghijklmnop`
    const client = fakeApi({
      localEdgeStatus: vi.fn(async (): Promise<EdgeStatus> => ({ edges: [{ edge, account }] })),
      localEdgeServers: vi.fn(async () => ({ edge, servers: [] })),
    })
    render(<EdgeSignIn client={client} link={{ kind: 'claim', link: claim }} onLink={vi.fn()} onLinked={vi.fn()} />)
    await vi.waitFor(() => expect(signedInAs('octocat')).toBeDefined())
    expect(screen.queryByRole('button', { name: 'Sign in with GitHub' })).toBeNull()
  })

  it('keeps an explicit port in a claim\'s edge', async () => {
    const claim = `cloudfield://claim?edge=${encodeURIComponent(edge + ':8443')}&server=${serverEdge.server_id}#abcdefghijklmnop`
    const client = fakeApi({ localEdgeStatus: vi.fn(async (): Promise<EdgeStatus> => ({ edges: [{ edge, account }] })) })
    render(<EdgeSignIn client={client} link={{ kind: 'claim', link: claim }} onLink={vi.fn()} onLinked={vi.fn()} />)
    expect(await screen.findByRole('button', { name: 'Sign in with GitHub' })).toBeDefined()
  })

  it('finishes a sign-in for a claim that spells its edge differently from the gateway', async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true })
    vi.spyOn(window, 'open').mockReturnValue(null)
    const claim = `cloudfield://claim?edge=${encodeURIComponent('https://Old.example.test/')}&server=${serverEdge.server_id}#abcdefghijklmnop`
    const login = { edge, signin_origin: edge, user_code: 'WDJB-MJHT', verification_uri: `${edge}/device` }
    let done = false
    const client = fakeApi({
      localEdgeStatus: vi.fn(async (): Promise<EdgeStatus> =>
        done
          ? { edges: [{ edge, account, retiring: { state: 'retiring', replacement: next } }], login: { ...login, state: 'signed_in', account } }
          : { edges: [] },
      ),
      localEdgeLogin: vi.fn(async () => ({ ...login, state: 'pending' as const })),
      localEdgeServers: vi.fn(async () => ({ edge, servers: [] })),
    })
    render(<EdgeSignIn client={client} link={{ kind: 'claim', link: claim }} onLink={vi.fn()} onLinked={vi.fn()} />)
    fireEvent.click(await screen.findByRole('button', { name: 'Sign in with GitHub' }))
    expect(await screen.findByText(shownCode)).toBeDefined()
    done = true
    await vi.advanceTimersByTimeAsync(2000)
    await vi.waitFor(() => expect(noticeText()).not.toBeNull(), { timeout: 5000 })
    expect(signedInAs('octocat')).toBeDefined()
  })

  it('finds a sign-in at the new address while a handed claim names the old one', async () => {
    const claim = `cloudfield://claim?edge=${encodeURIComponent(edge)}&server=${serverEdge.server_id}#abcdefghijklmnop`
    const client = fakeApi({
      localEdgeStatus: vi.fn(async (): Promise<EdgeStatus> => ({
        edges: [{ edge, account, retiring: { state: 'retiring', replacement: next } }, { edge: next, account }],
      })),
      localEdgeServers: vi.fn(async () => ({ edge, servers: [] })),
    })
    render(<EdgeSignIn client={client} link={{ kind: 'claim', link: claim }} onLink={vi.fn()} onLinked={vi.fn()} />)
    await vi.waitFor(() => expect(noticeText()).toContain('You are already signed in at https://new.example.test.'))
    expect(screen.queryByRole('radio')).toBeNull()
  })
})
