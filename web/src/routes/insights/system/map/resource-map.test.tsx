import { cleanup, render, screen, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { preloadChunks } from '@/components/lazy-chunk'
import type { Api } from '@/lib/api'
import { InsightsRoute } from '@/routes/insights'
import { useStore } from '@/store'
import { toRecord } from '@/store/runs'
import { alice, bob, fakeApi, resourceMap, resourceMapSession, run, serverInfo, workspace } from '@/test/fixtures'

function renderSystem(features: string[], over: Partial<Api> = {}) {
  useStore.setState({
    workspaces: { [workspace.id]: workspace },
    members: { [alice.id]: alice, [bob.id]: bob },
    runs: { run_1: toRecord(run()) },
    info: { ...serverInfo, member: alice, features },
    capabilities: { gateway: 'remote', methods: ['*'], ws: ['events', 'attach'] },
    connection: 'live',
    hydrated: true,
    route: { name: 'insights', params: { tab: 'system' } },
  })
  const client = fakeApi(over)
  render(<InsightsRoute params={{ tab: 'system' }} client={client} />)
  return client
}

const rows = (name: string) => within(screen.getByRole('list', { name })).getAllByRole('listitem')

beforeAll(() => preloadChunks())
afterEach(cleanup)

describe('resource map', () => {
  it('is absent, and reads nothing, on a server that does not announce it', async () => {
    const client = renderSystem(['workspace-access'])

    await screen.findByRole('group', { name: 'CPU' })
    expect(screen.queryByRole('region', { name: 'Resource map' })).toBeNull()
    expect(client.resourceMap).not.toHaveBeenCalled()
  })

  it('lists each session VM with its amount and share of the limit, its parts, and what is free', async () => {
    renderSystem(['resource-map'])
    const map = await screen.findByRole('region', { name: 'Resource map' })

    expect(await within(map).findByText('28.0 GB of 33.0 GB held · 5.0 GB free')).toBeTruthy()
    const list = rows('Session VMs by Memory').map((li) => li.textContent)
    expect(list[0]).toContain('rewrite the checkout flow')
    expect(list[0]).toContain('Alice')
    expect(list[0]).toContain('6.0 GB')
    expect(list[0]).toContain('18.2%')
    expect(rows('Inside rewrite the checkout flow').map((li) => li.textContent)).toEqual([
      'port the cart tests2.0 GB6.1%',
      'check the tax tables1.0 GB3.0%',
      'Agent1.5 GB4.5%',
      'Shared in the VM1.5 GB4.5%',
    ])
    expect(list.some((text) => text?.startsWith('fix flaky upload specBob · Held back'))).toBe(true)
    expect(list.some((text) => text?.startsWith('profile the importerAlice · Asleep in memory4.0 GB12.1%'))).toBe(true)
    expect(list.at(-1)).toBe('Free5.0 GB15.2%')
  })

  it('names a session the caller may not open by its owner at most, and a missing reading by its reason', async () => {
    renderSystem(['resource-map'])
    const map = await screen.findByRole('region', { name: 'Resource map' })
    await userEvent.click(await within(map).findByRole('tab', { name: 'CPU' }))

    const list = rows('Session VMs by CPU').map((li) => li.textContent)
    expect(list).toContain('A session of Bob0.50 cores6.1%')
    expect(list).toContain('Other session VMs0.25 cores3.0%')
    expect(list).toContain('profile the importerAlice · Asleep in memory0 cores0%')
    expect(list).toContain('A session you cannot openNot measured yet')
    expect(within(map).getByText('1 session VM has no reading and is left out of the total.')).toBeTruthy()
    expect(within(map).getByText('At least 8.25 of 10 cores used. Shares show measured use only.')).toBeTruthy()
  })

  it('uses only the titles granted in the map response, even with a cached session', async () => {
    const session = resourceMapSession({ title: "Alice's carried session" })
    const hidden = { ...session.parts![0]!, run_id: undefined, title: undefined }
    session.parts = [hidden, ...session.parts!.slice(1)]
    renderSystem(['resource-map'], { resourceMap: async () => resourceMap({ sessions: [session], memory: { used: session.memory.value! } }) })
    const map = await screen.findByRole('region', { name: 'Resource map' })

    expect(await within(map).findByRole('list', { name: "Inside Alice's carried session" })).toBeTruthy()
    expect(map.textContent).toContain('A subsession you cannot open')
    expect(map.textContent).not.toContain('rewrite the checkout flow')
    expect(within(map).queryByText('Free')).toBeNull()
  })

  it('includes the parent in shared usage when only subsessions have separate readings', async () => {
    const session = resourceMapSession()
    const [first, second, , shared] = session.parts!
    session.parts = [first!, second!, { ...shared!, cpu: { value: 1 }, memory: { value: 3 * 1024 ** 3 } }]
    renderSystem(['resource-map'], { resourceMap: async () => resourceMap({ sessions: [session], memory: { used: session.memory.value! } }) })
    const map = await screen.findByRole('region', { name: 'Resource map' })

    expect(await within(map).findByText('Shared in the VM includes the parent agent and everything outside the subsessions.')).toBeTruthy()
    expect(within(map).queryByText('Agent')).toBeNull()
    expect(rows('Inside rewrite the checkout flow').map((li) => li.textContent)).toEqual([
      'port the cart tests2.0 GB33.3%',
      'check the tax tables1.0 GB16.7%',
      'Shared in the VM3.0 GB50.0%',
    ])
  })

  it('shows a pressed tile in full under the map, and explains the key', async () => {
    renderSystem(['resource-map'])
    const map = await screen.findByRole('region', { name: 'Resource map' })

    expect(within(await within(map).findByRole('list', { name: 'Key' })).getAllByRole('listitem').map((li) => li.textContent)).toEqual([
      'Session VM', 'Asleep', 'Not open to you', 'Subsession', 'Agent', 'Shared in the VM', 'Free',
    ])
    expect(within(map).getByText('Shared in the VM is what a session VM uses beyond its agent and its subsessions.')).toBeTruthy()
    expect(within(map).getByText("Held back: the VM reached its CPU limit or waited for CPU over the last minute. The session's Details say which.")).toBeTruthy()
    expect(within(map).getByText('Select a tile for its figures.')).toBeTruthy()
    await userEvent.click(within(map).getByRole('button', { name: 'Free, 5.0 GB, 15.2%' }))
    expect(within(map).getByRole('group', { name: 'Selected tile' }).textContent).toBe('Free5.0 GB15.2%')
  })

  it('hides free capacity when a session VM has no reading', async () => {
    renderSystem(['resource-map'])
    const map = await screen.findByRole('region', { name: 'Resource map' })
    await userEvent.click(await within(map).findByRole('tab', { name: 'CPU' }))

    expect(within(map).queryByRole('button', { name: /^Free, / })).toBeNull()
    expect(within(map).queryByText('Free')).toBeNull()
    expect(within(map).queryByText(/cores free/)).toBeNull()
  })

  it('shows the real error', async () => {
    renderSystem(['resource-map'], { resourceMap: vi.fn(async () => { throw new Error('system.resource_map: the server was not started with -resource-map') }) })
    const map = await screen.findByRole('region', { name: 'Resource map' })

    expect((await within(map).findByRole('alert')).textContent).toBe('system.resource_map: the server was not started with -resource-map')
  })
})
