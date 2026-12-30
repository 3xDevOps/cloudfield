// The token bootstrap: `cloudfield gui` opens a tokened URL, and the client's
// job is to move the credential into sessionStorage and out of the address
// bar - the one place it would otherwise sit in history and screenshots.

import { api, onUpgradeRequired } from '@/lib/api'

function fakeFetch(result: unknown = {}) {
  return vi.fn(async (_input: unknown, _init?: RequestInit) => ({
    ok: true,
    json: async () => result,
    text: async () => String(result),
  }))
}

function sentHeaders(fetchSpy: ReturnType<typeof fakeFetch>) {
  return fetchSpy.mock.calls[0][1]?.headers as Record<string, string>
}

describe('token bootstrap', () => {
  beforeEach(() => {
    window.sessionStorage.clear()
    window.history.replaceState({}, '', '/')
  })
  afterEach(() => {
    vi.unstubAllGlobals()
  })

  it('moves ?token= into sessionStorage and strips it from the address bar', async () => {
    window.history.replaceState({}, '', '/?token=tok_live&view=board')
    const fetchSpy = fakeFetch()
    vi.stubGlobal('fetch', fetchSpy)

    await api.serverInfo()

    expect(sentHeaders(fetchSpy).authorization).toBe('Bearer tok_live')
    expect(window.sessionStorage.getItem('cloudfield.token')).toBe('tok_live')
    // The rest of the URL survives; only the credential is gone.
    expect(window.location.search).toBe('?view=board')
  })

  it('builds a tokened shell attach URL with encoded run and tab', () => {
    window.sessionStorage.setItem('cloudfield.token', 'tok_stored')

    const url = api.attachShellSocket('run/1', 't-2')

    expect(url).toContain('/ws/attach/run%2F1?shell=t-2&token=tok_stored')
  })


  it('posts a local verb to /local/v1 with the same bearer', async () => {
    window.sessionStorage.setItem('cloudfield.token', 'tok_stored')
    const fetchSpy = fakeFetch()
    vi.stubGlobal('fetch', fetchSpy)

    await api.localSyncStart('run_1', true)

    expect(fetchSpy.mock.calls[0][0]).toBe('/local/v1/sync.start')
    expect(sentHeaders(fetchSpy).authorization).toBe('Bearer tok_stored')
    expect(fetchSpy.mock.calls[0][1]?.body).toBe(
      JSON.stringify({ run_id: 'run_1', force: true }),
    )
  })
})

it('dismisses only a signed-out connector record and keeps live revocation separate', async () => {
  const fetchSpy = fakeFetch()
  vi.stubGlobal('fetch', fetchSpy)
  onTestFinished(() => { vi.unstubAllGlobals() })
  await api.connectorDismiss('signed-out-con-old')
  await api.connectorRevoke('con-live')
  expect(fetchSpy.mock.calls.map(([path, init]) => [path, JSON.parse(String(init?.body))])).toEqual([
    ['/api/v1/connector.revoke', { connector_id: 'signed-out-con-old', dismiss: true }],
    ['/api/v1/connector.revoke', { connector_id: 'con-live' }],
  ])
})

it('sends the power-off confirmation only when given separately from force', async () => {
  const fetchSpy = fakeFetch()
  vi.stubGlobal('fetch', fetchSpy)
  onTestFinished(() => { vi.unstubAllGlobals() })
  await api.hostRemove('host-1', true)
  await api.hostRemove('host-1', true, true)
  expect(fetchSpy.mock.calls.map(([, init]) => JSON.parse(String(init?.body)))).toEqual([
    { host_id: 'host-1', force: true },
    { host_id: 'host-1', force: true, powered_off: true },
  ])
})

describe('Assistant conversation reads', () => {
  afterEach(() => {
    vi.unstubAllGlobals()
  })

  it('declares the screen kinds the dashboard draws on history and item', async () => {
    const fetchSpy = fakeFetch({ frames: [], item: {} })
    vi.stubGlobal('fetch', fetchSpy)

    await api.assistantHistory(9, 50)
    await api.assistantItem(4)

    expect(JSON.parse(String(fetchSpy.mock.calls[0][1]?.body))).toEqual({ before_seq: 9, limit: 50, kinds: ['screen:rule', 'screen:memory', 'screen:recommend', 'screen:order', 'screen:open'] })
    expect(JSON.parse(String(fetchSpy.mock.calls[1][1]?.body))).toEqual({ seq: 4, kinds: ['screen:rule', 'screen:memory', 'screen:recommend', 'screen:order', 'screen:open'] })
  })
})

describe('disk usage', () => {
  afterEach(() => {
    vi.unstubAllGlobals()
  })

  it('passes the caller\'s abort signal to the request', async () => {
    const fetchSpy = fakeFetch({ used_bytes: 1, total_bytes: 2 })
    vi.stubGlobal('fetch', fetchSpy)
    const abort = new AbortController()

    await api.disk(abort.signal)

    expect(fetchSpy.mock.calls[0][0]).toBe('/api/v1/disk')
    expect(fetchSpy.mock.calls[0][1]?.signal).toBe(abort.signal)
  })
})

describe('a failure without a JSON body', () => {
  afterEach(() => {
    vi.unstubAllGlobals()
  })

  it('reads as the status, with the reason phrase only when HTTP/1.1 sent one', async () => {
    vi.stubGlobal('fetch', vi.fn(async () => new Response('too large', { status: 431 })))
    await expect(api.serverInfo()).rejects.toThrow(/: 431$/)

    vi.stubGlobal('fetch', vi.fn(async () => new Response('', { status: 502, statusText: 'Bad Gateway' })))
    await expect(api.serverInfo()).rejects.toThrow(/: 502 Bad Gateway$/)
  })
})

describe('a knowledge refusal', () => {
  afterEach(() => {
    vi.unstubAllGlobals()
  })

  it('keeps the wire message as the server words it', async () => {
    vi.stubGlobal('fetch', vi.fn(async () => Response.json({ error: { code: -32004, message: 'store: not found' } }, { status: 404 })))
    await expect(api.knowledgeRules('wsp_1', 'active')).rejects.toThrow(/^store: not found$/)
    await expect(api.serverInfo()).rejects.toThrow(/^server\.info: store: not found$/)
  })
})

describe('a refusal the server marks as written for a person', () => {
  afterEach(() => {
    vi.unstubAllGlobals()
  })

  const refuse = (message: string, data?: unknown) =>
    vi.stubGlobal('fetch', vi.fn(async () => Response.json({ error: { code: -32603, message, data } }, { status: 500 })))

  it('reads as the server sent it, with no method label, only for a reason on the list', async () => {
    refuse('This conversation could not be read. Start a new conversation.', { reason: 'conversation_unreadable' })
    await expect(api.assistantHistory()).rejects.toThrow(/^This conversation could not be read\. Start a new conversation\.$/)

    refuse('The previous conversation could not be read, and New conversation did not finish. Try again.', { reason: 'new_conversation_unfinished' })
    await expect(api.assistantReset()).rejects.toThrow(/^The previous conversation could not be read, and New conversation did not finish\. Try again\.$/)

    refuse('This conversation could not be read. Start a new conversation.', { reason: 'some_other_reason' })
    await expect(api.assistantHistory()).rejects.toThrow(/^assistant\.history: This conversation could not be read/)

    refuse('This conversation could not be read. Start a new conversation.')
    await expect(api.assistantHistory()).rejects.toThrow(/^assistant\.history: This conversation could not be read/)
  })
})

describe('environment terminal methods', () => {
  beforeEach(() => {
    window.sessionStorage.setItem('cloudfield.token', 'tok_terminal')
  })
  afterEach(() => {
    vi.unstubAllGlobals()
    window.sessionStorage.clear()
  })

  it('posts status, save, stop, and reset RPCs and builds an encoded terminal socket URL', async () => {
    const fetchSpy = fakeFetch({ running: false, tabs: [] })
    vi.stubGlobal('fetch', fetchSpy)

    await api.terminalStatus()
    await api.envSave()
    await api.terminalStop()
    await api.envReset()

    expect(fetchSpy.mock.calls[0][0]).toBe('/api/v1/terminal.status')
    expect(JSON.parse(fetchSpy.mock.calls[0][1]?.body as string)).toEqual({})
    expect(fetchSpy.mock.calls[1][0]).toBe('/api/v1/env.save')
    expect(JSON.parse(fetchSpy.mock.calls[1][1]?.body as string)).toEqual({})
    expect(fetchSpy.mock.calls[2][0]).toBe('/api/v1/terminal.stop')
    expect(JSON.parse(fetchSpy.mock.calls[2][1]?.body as string)).toEqual({})
    expect(fetchSpy.mock.calls[3][0]).toBe('/api/v1/env.reset')
    expect(JSON.parse(fetchSpy.mock.calls[3][1]?.body as string)).toEqual({})
    expect(api.terminalSocket('t 2')).toContain(
      '/ws/terminal?tab=t+2&token=tok_terminal',
    )
  })

  it('encodes an image and targets the requested run', async () => {
    const fetchSpy = fakeFetch({ path: '/home/alice/.cloudfield/image.png' })
    vi.stubGlobal('fetch', fetchSpy)
    const file = new File([new Uint8Array([137, 80, 78, 71])], 'screen.png', {
      type: 'image/png',
    })

    await expect(api.uploadTerminalImage(file, 'run_1')).resolves.toEqual({
      path: '/home/alice/.cloudfield/image.png',
    })
    expect(fetchSpy.mock.calls[0][0]).toBe('/api/v1/terminal.image')
    expect(JSON.parse(fetchSpy.mock.calls[0][1]?.body as string)).toMatchObject({
      run_id: 'run_1',
      content: 'iVBORw==',
    })
  })

  it('sends any other file with its name', async () => {
    const path = `/home/alice/.cloudfield/terminal-files/${'a'.repeat(32)}/notes.txt`
    const fetchSpy = fakeFetch({ path })
    vi.stubGlobal('fetch', fetchSpy)

    await expect(api.uploadTerminalFile(new File(['notes'], 'notes.txt', { type: 'text/plain' }), 'run_1')).resolves.toEqual({ path })
    expect(fetchSpy.mock.calls[0][0]).toBe('/api/v1/terminal.file')
    expect(JSON.parse(fetchSpy.mock.calls[0][1]?.body as string)).toEqual({
      run_id: 'run_1',
      name: 'notes.txt',
      content: 'bm90ZXM=',
    })
  })
})

describe('linear methods', () => {
  afterEach(() => {
    vi.unstubAllGlobals()
  })

  it('posts the key to linear.connect and unwraps the lists', async () => {
    const fetchSpy = fakeFetch({ teams: [{ key: 'ENG', name: 'Engineering' }], issues: [] })
    vi.stubGlobal('fetch', fetchSpy)

    await api.linearConnect('lin_api_x')
    expect(fetchSpy.mock.calls[0][0]).toBe('/api/v1/linear.connect')
    expect(fetchSpy.mock.calls[0][1]?.body).toBe(JSON.stringify({ api_key: 'lin_api_x' }))
    expect(await api.linearTeams()).toEqual([{ key: 'ENG', name: 'Engineering' }])
    expect(await api.linearIssues({ team: 'ENG', query: 'x' })).toEqual([])
    expect(fetchSpy.mock.calls[2][1]?.body).toBe(JSON.stringify({ team: 'ENG', query: 'x' }))
  })
})

describe('agent login methods', () => {
  beforeEach(() => {
    window.sessionStorage.setItem('cloudfield.token', 'tok_logins')
  })
  afterEach(() => {
    vi.unstubAllGlobals()
    window.sessionStorage.clear()
  })

  it('keeps named Codex targets on the wire, including over a local link', async () => {
    const requests: unknown[] = []
    const input = crypto.randomUUID()
    vi.stubGlobal('fetch', async (url: string, init: RequestInit) => {
      const { api_key, ...params } = JSON.parse(String(init.body))
      requests.push([url, params, api_key === input, init.redirect])
      return Response.json({})
    })
    await api.codexNamedKey(input, { name: 'work' }, 'link-a')
    await api.codexNamedKey(input, { login_id: 'lgn-work' }, 'link-a')
    for (const target of [{ name: '' }, { login_id: '' }, { login_id: 'default' }]) {
      expect(() => api.codexNamedKey(input, target)).toThrow('Choose a named Codex login.')
    }
    await api.agentLoginAdd('codex', 'work')
    await api.agentLoginAdd('codex', '', { replace: 'lgn-work' })
    await api.agentLoginRemove('codex', 'lgn-work')
    await api.accountUsage({ login: 'lgn-work' })
    expect(requests).toEqual([
      ['/api/v1/agent.login.api_key', { agent: 'codex', name: 'work', gateway_link: 'link-a' }, true, 'error'],
      ['/api/v1/agent.login.api_key', { agent: 'codex', login_id: 'lgn-work', replace: true, gateway_link: 'link-a' }, true, 'error'],
      ['/api/v1/agent.login.add', { agent: 'codex', name: 'work' }, false, undefined],
      ['/api/v1/agent.login.add', { agent: 'codex', replace: 'lgn-work' }, false, undefined],
      ['/api/v1/agent.login.remove', { agent: 'codex', login_id: 'lgn-work' }, false, undefined],
      ['/api/v1/account.usage', { login: 'lgn-work' }, false, undefined],
    ])
  })

  it('refuses key redirects and never forwards an echoed key error to the global upgrade notice', async () => {
    const upgrade = vi.fn()
    onUpgradeRequired(upgrade)
    onTestFinished(() => onUpgradeRequired(() => {}))
    const send = vi.fn(async () => Response.json({ error: { message: 'fabricated', code: -32005 } }, { status: 426 }))
    vi.stubGlobal('fetch', send)
    await expect(api.agentLoginApiKey('fabricated', false)).rejects.toMatchObject({ status: 426 })
    expect(send).toHaveBeenCalledWith('/api/v1/agent.login.api_key', expect.objectContaining({ redirect: 'error' }))
    expect(upgrade).not.toHaveBeenCalled()
  })

  it('posts each agent.login method with the server\'s field names and opens the sign-in terminal by login id', async () => {
    const fetchSpy = fakeFetch({ agent: 'claude', logins: [], login_id: 'lgn-new00000001' })
    vi.stubGlobal('fetch', fetchSpy)

    await api.agentLoginApiKey('fabricated', false)
    await api.agentLoginApiKey('fabricated', true, 'link-a')
    await api.agentLoginList('claude')
    await api.agentLoginAdd('claude', 'work')
    await api.agentLoginAdd('claude', 'work', { replace: 'lgn-old00000001' })
    await api.agentLoginResult('claude', 'lgn-new00000001')
    await api.agentLoginCancel('claude', 'lgn-new00000001')
    await api.agentLoginRename('claude', 'lgn-new00000001', 'office')
    await api.agentLoginRemove('claude', 'lgn-new00000001')
    await api.agentLoginOrder('claude', ['lgn-new00000001', 'default'])
    await api.agentLoginAutomatic('claude', 'default', false)
    await api.agentLoginUseAtLimit('default', false)

    expect(fetchSpy.mock.calls.map(([path, init]) => [path, JSON.parse(init?.body as string)])).toEqual([
      ['/api/v1/agent.login.api_key', { agent: 'codex', api_key: 'fabricated' }],
      ['/api/v1/agent.login.api_key', { agent: 'codex', api_key: 'fabricated', replace: true, gateway_link: 'link-a' }],
      ['/api/v1/agent.login.list', { agent: 'claude' }],
      ['/api/v1/agent.login.add', { agent: 'claude', name: 'work' }],
      ['/api/v1/agent.login.add', { agent: 'claude', name: 'work', replace: 'lgn-old00000001' }],
      ['/api/v1/agent.login.result', { agent: 'claude', login_id: 'lgn-new00000001' }],
      ['/api/v1/agent.login.cancel', { agent: 'claude', login_id: 'lgn-new00000001' }],
      ['/api/v1/agent.login.rename', { agent: 'claude', login_id: 'lgn-new00000001', name: 'office' }],
      ['/api/v1/agent.login.remove', { agent: 'claude', login_id: 'lgn-new00000001' }],
      ['/api/v1/agent.login.order', { agent: 'claude', login_ids: ['lgn-new00000001', 'default'] }],
      ['/api/v1/agent.login.automatic', { agent: 'claude', login_id: 'default', automatic: false }],
      ['/api/v1/agent.login.use_at_limit', { agent: 'claude', login_id: 'default', use_at_limit: false }],
    ])
    expect(api.agentLoginSocket('lgn-new00000001')).toContain('/ws/terminal?agent_login=lgn-new00000001&token=tok_logins')
  })
})
