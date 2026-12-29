import { savedServers, switchServer } from '@/lib/saved-servers'
import { saveSnapshot } from '@/lib/snapshot-cache'
import type { LinkStatus } from '@/lib/types'
import { useStore } from '@/store'
import { fakeApi, serverInfo } from '@/test/fixtures'

const link = (over: Partial<LinkStatus>): LinkStatus => ({ server_configured: true, linked: false, addr: '', user: 'alice', repo: '', ...over })

it('shows a server saved both as the top-level link and under a name once, by its name, in a fixed order', () => {
  const status = link({ default: { name: '', addr: 'lab:2222' }, links: [{ name: 'home', addr: 'home:2222' }, { name: 'lab', addr: 'lab:2222' }] })
  const home = { name: 'home', label: 'home', addr: 'home:2222' }

  expect(savedServers({ ...status, active: '' })).toEqual([{ ...home, active: false }, { name: '', label: 'lab', addr: 'lab:2222', active: true }])
  // Switching away and back goes through the named link, which then is the active one.
  expect(savedServers({ ...status, active: 'home' })).toEqual([{ ...home, active: true }, { name: 'lab', label: 'lab', addr: 'lab:2222', active: false }])
  expect(savedServers({ ...status, active: 'lab' })).toEqual([{ ...home, active: false }, { name: 'lab', label: 'lab', addr: 'lab:2222', active: true }])
})

it('keeps two names for one address as two rows, each its own switch target', () => {
  const status = link({ default: { name: '', addr: 'h:2222' }, links: [{ name: 'a', addr: 'h:2222' }, { name: 'b', addr: 'h:2222' }], active: 'b' })

  expect(savedServers(status)).toEqual([
    { name: 'a', label: 'a', addr: 'h:2222', active: false },
    { name: 'b', label: 'b', addr: 'h:2222', active: true },
  ])
})

it('labels an unnamed server by its address and skips a top-level link that names no server', () => {
  const edge = 'https://edge.example.test'
  expect(savedServers(link({ default: { name: '', addr: 'edge:2222' }, links: [{ name: 'srv-1', addr: 'srv-1', edge_url: edge }] }))).toEqual([
    { name: '', label: 'edge:2222', addr: '', active: true },
    { name: 'srv-1', label: 'srv-1', addr: '', edge, active: false },
  ])
  expect(savedServers(link({ default: { name: '', addr: '' }, links: [{ name: 'prod', addr: 'host:2222' }], active: 'prod' }))).toEqual([
    { name: 'prod', label: 'prod', addr: 'host:2222', active: true },
  ])
  expect(savedServers(null)).toEqual([])
})

describe('switchServer', () => {
  const reload = vi.fn()
  beforeEach(() => {
    reload.mockClear()
    vi.stubGlobal('location', { ...window.location, reload })
  })
  afterEach(() => {
    vi.unstubAllGlobals()
    useStore.setState({ drafts: {} })
  })

  it('moves the gateway, then reloads onto the new server without the old one\'s saved state', async () => {
    const key = `cloudfield.snapshot.v1:${window.location.origin}`
    window.localStorage.setItem(key, '{}')
    useStore.setState({ capabilities: { gateway: 'local', methods: ['*'], ws: [], local: ['link.status', 'link.repo'] }, info: serverInfo, identityKey: 'old-server', hydrated: true })
    const client = fakeApi({ localLinkSwitch: vi.fn(async () => ({ active: 'lab' })) })
    await switchServer(client, 'lab')
    expect(client.localLinkSwitch).toHaveBeenCalledWith('lab')
    expect(reload).toHaveBeenCalledOnce()
    expect(window.localStorage.getItem(key)).toBeNull()
    // What the reload's pagehide saves.
    saveSnapshot(useStore)
    expect(window.localStorage.getItem(key)).toBeNull()
  })

  it('refuses over an unsaved file edit, before the gateway moves', async () => {
    const client = fakeApi({ localLinkSwitch: vi.fn(async () => ({ active: 'lab' })) })
    useStore.setState({ drafts: { 'run_1:a.txt': { content: 'new', baseContent: 'old', saving: false } } } as never)

    await expect(switchServer(client, 'lab')).rejects.toThrow('Save or discard your unsaved file edits before switching servers.')
    expect(client.localLinkSwitch).not.toHaveBeenCalled()
    expect(reload).not.toHaveBeenCalled()
  })
})
