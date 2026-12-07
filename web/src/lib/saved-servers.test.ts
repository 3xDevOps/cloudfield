import { savedServers } from '@/lib/saved-servers'
import type { LinkStatus } from '@/lib/types'

const link = (over: Partial<LinkStatus>): LinkStatus => ({ server_configured: true, linked: false, addr: '', user: 'alice', repo: '', ...over })

it('shows a server saved both as the top-level link and under a name once, by its name', () => {
  const status = link({ default: { name: '', addr: 'lab:2222' }, links: [{ name: 'home', addr: 'home:2222' }, { name: 'lab', addr: 'lab:2222' }] })

  expect(savedServers({ ...status, active: '' })).toEqual([
    { name: '', label: 'lab', addr: 'lab:2222', active: true },
    { name: 'home', label: 'home', addr: 'home:2222', active: false },
  ])
  // Switching away and back goes through the named link, which then is the active one.
  expect(savedServers({ ...status, active: 'home' })[0]).toEqual({ name: 'lab', label: 'lab', addr: 'lab:2222', active: false })
  expect(savedServers({ ...status, active: 'lab' })[0]).toEqual({ name: 'lab', label: 'lab', addr: 'lab:2222', active: true })
})

it('labels an unnamed server by its address and skips a top-level link that names no server', () => {
  expect(savedServers(link({ default: { name: '', addr: 'edge:2222' } }))).toEqual([{ name: '', label: 'edge:2222', addr: '', active: true }])
  expect(savedServers(link({ default: { name: '', addr: '' }, links: [{ name: 'prod', addr: 'host:2222' }], active: 'prod' }))).toEqual([
    { name: 'prod', label: 'prod', addr: 'host:2222', active: true },
  ])
  expect(savedServers(null)).toEqual([])
})
