import { connectionRequest, onUpgradeRequired } from './api'
import { ConnectionError, openConnections } from './connection'

describe('personal connection requests', () => {
  afterEach(() => vi.unstubAllGlobals())

  it('binds writes to the original link and checks identity again on return', async () => {
    let viewer = 'first'
    const fetch = vi.fn(async (_: string, init: RequestInit) => {
      if (String(init.body).includes('token')) viewer = 'second'
      return Response.json({ connections: [], admin: false })
    })
    vi.stubGlobal('fetch', fetch)
    const page = openConnections(connectionRequest, { gateway_link: 'original' }, () => viewer === 'first')
    await page.catalog()
    await expect(page.call('signin.token', { token: 'synthetic', gateway_link: 'other' })).rejects.toThrow()
    expect(JSON.parse(String(fetch.mock.calls[1][1].body))).toMatchObject({ gateway_link: 'original' })
    await expect(page.call('signout', {})).rejects.toThrow()
    expect(fetch).toHaveBeenCalledTimes(2)
  })

  it('keeps the HTTPS tab in memory and requires it before writing', async () => {
    const fetch = vi.fn(async (_: string, _init: RequestInit) => Response.json({ connections: [], tab: 'tab-for-lee' }))
    vi.stubGlobal('fetch', fetch)
    const page = openConnections(connectionRequest, {}, () => true)
    await expect(page.call('add', {})).rejects.toThrow()
    await page.catalog()
    await page.call('add', {})
    expect(JSON.parse(String(fetch.mock.calls[1][1].body))).toMatchObject({ tab: 'tab-for-lee' })
    expect(JSON.stringify(sessionStorage)).not.toContain('tab-for-lee')
    expect(JSON.stringify(localStorage)).not.toContain('tab-for-lee')
    page.close()
    await expect(page.call('add', {})).rejects.toThrow()
  })

  it('rejects redirects for both transports and confines request failures to safe details', async () => {
    const fetch = vi.fn(async (_: string, _init: RequestInit) =>
      Response.json({ error: { code: -32002, message: 'synthetic input echoed', data: { action: 'review_changes', detail: 'Review changes' } } }, { status: 409 }))
    vi.stubGlobal('fetch', fetch)
    for (const local of [true, false]) {
      const result = connectionRequest('connection.add', { client_secret: 'synthetic input' }, { local })
      await expect(result).rejects.toMatchObject({ code: -32002, message: 'Request failed. Review changes', action: 'review_changes' })
      expect(fetch).toHaveBeenLastCalledWith(expect.stringContaining(local ? '/local/' : '/api/'), expect.objectContaining({ redirect: 'error', cache: 'no-store' }))
    }
    fetch.mockRejectedValueOnce(new Error('synthetic input'))
    await expect(connectionRequest('connection.add', {}, {})).rejects.toEqual(new ConnectionError('Request failed. Check the connection before trying again.'))
  })

  it('separates MCP diagnostics from the recovery message', async () => {
    const data = { action: 'refresh', detail: 'Could not read the connection. Try again.', diagnostic: 'list: invalid MCP tool list' }
    vi.stubGlobal('fetch', async () => Response.json({ error: { code: -32002, message: 'synthetic', data } }, { status: 503 }))
    await expect(connectionRequest('connection.refresh', {}, {})).rejects.toMatchObject({
      code: -32002, message: 'Request failed. Could not read the connection. Try again.', diagnostic: data.diagnostic, action: 'refresh',
    })
  })

  it('keeps upgrade responses within the initiating connection page', async () => {
    const upgrade = vi.fn()
    onUpgradeRequired(upgrade)
    onTestFinished(() => onUpgradeRequired(() => {}))
    vi.stubGlobal('fetch', async () => Response.json({ error: { code: -32005, message: 'synthetic' } }, { status: 426 }))
    for (const local of [true, false]) {
      await expect(connectionRequest('connection.signin.collect', {}, { local })).rejects.toMatchObject({ code: -32005, message: 'Request failed. Request refused.' })
    }
    expect(upgrade).not.toHaveBeenCalled()
  })

  it('aborts navigation and discards a late response', async () => {
    const { promise, resolve } = Promise.withResolvers<Response>()
    const fetch = vi.fn((_: string, _init: RequestInit) => promise)
    vi.stubGlobal('fetch', fetch)
    const page = openConnections(connectionRequest, { gateway_link: 'original' }, () => true)
    const pending = page.catalog()
    page.close()
    expect(fetch.mock.calls[0][1].signal?.aborted).toBe(true)
    resolve(Response.json({ tab: 'expired' }))
    await expect(pending).rejects.toThrow()
  })
})
