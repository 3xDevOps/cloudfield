import { cleanup, render, screen, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { preloadChunks } from '@/components/lazy-chunk'
import type { Api } from '@/lib/api'
import { InsightsRoute } from '@/routes/insights'
import { useStore } from '@/store'
import { toRecord } from '@/store/runs'
import { alice, bob, fakeApi, resourceMap, run, serverInfo, workspace } from '@/test/fixtures'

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

    expect(await within(map).findByText('28 GB of 33 GB held · 5.0 GB free')).toBeTruthy()
    const list = rows('Session VMs by Memory').map((li) => li.textContent)
    expect(list[0]).toContain('rewrite the checkout flow')
    expect(list[0]).toContain('Alice')
    expect(list[0]).toContain('6.0 GB')
    expect(list[0]).toContain('18%')
    expect(rows('Inside rewrite the checkout flow').map((li) => li.textContent)).toEqual([
      'port the cart tests2.0 GB6.1%',
      'check the tax tables1.0 GB3.0%',
      'Agent1.5 GB4.5%',
      'Shared in the VM1.5 GB4.5%',
    ])
    expect(list.some((text) => text?.startsWith('fix flaky upload specBob · Held back'))).toBe(true)
    expect(list.some((text) => text?.startsWith('profile the importerAlice · Asleep in memory4.0 GB12%'))).toBe(true)
    expect(list.at(-1)).toBe('Free5.0 GB15%')
  })

  it('names a session the caller may not open by its owner at most, and a missing reading by its reason', async () => {
    renderSystem(['resource-map'])
    const map = await screen.findByRole('region', { name: 'Resource map' })
    await userEvent.click(await within(map).findByRole('tab', { name: 'CPU' }))

    const list = rows('Session VMs by CPU').map((li) => li.textContent)
    expect(list).toContain('A session of Bob0.50 cores5.0%')
    expect(list).toContain('Other session VMs0.25 cores2.5%')
    expect(list).toContain('profile the importerAlice · Asleep in memory0.00 cores0.0%')
    expect(list).toContain('A session you cannot openNot measured yet')
    expect(within(map).getByText('1 session VM has no reading and is left out of the total.')).toBeTruthy()
    expect(within(map).getByText('8.25 of 10 cores used · 1.75 cores free')).toBeTruthy()
  })

  it('shows the real error', async () => {
    renderSystem(['resource-map'], { resourceMap: vi.fn(async () => { throw new Error('system.resource_map: the server was not started with -resource-map') }) })
    const map = await screen.findByRole('region', { name: 'Resource map' })

    expect((await within(map).findByRole('alert')).textContent).toBe('system.resource_map: the server was not started with -resource-map')
  })
})
