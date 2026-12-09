import { act, fireEvent, render, screen, within } from '@testing-library/react'
import { toast } from 'sonner'
import { ApiError } from '@/lib/api'
import type { Device } from '@/lib/types'
import { DevicesPanel } from '@/routes/devices'
import { useStore } from '@/store'
import { optimisticDeadlineMs } from '@/store/optimistic'
import { alice, bob, fakeApi, serverInfo } from '@/test/fixtures'

function device(over: Partial<Device> = {}): Device {
  return {
    id: 'dev_laptop',
    member_id: alice.id,
    provider: 'github',
    account: 'alice',
    label: 'laptop',
    status: 'approved',
    fingerprint: 'SHA256:examplefingerprint',
    created_at: '2026-09-20T10:00:00Z',
    last_seen_at: '2026-09-27T09:00:00Z',
    ...over,
  }
}

const bobDesktop = device({
  id: 'dev_desktop',
  member_id: bob.id,
  account: 'bob@example.com',
  label: 'desktop',
  status: 'registered',
  fingerprint: 'SHA256:otherfingerprint',
  last_seen_at: undefined,
})

function seed(self = alice) {
  useStore.setState({
    members: { [alice.id]: alice, [bob.id]: bob },
    info: { ...serverInfo, member: self },
    capabilities: { gateway: 'local', methods: ['*'], ws: ['events'] },
    route: { name: 'devices', params: {} },
  })
}

describe('devices tab', () => {
  it('shows three placeholder rows while the list loads', async () => {
    seed()
    render(<DevicesPanel client={fakeApi({ memberDeviceList: vi.fn(() => new Promise<never>(() => {})) })} />)

    expect((await screen.findByRole('status', { name: 'Loading devices' })).querySelectorAll('[data-slot="skeleton"]')).toHaveLength(3)
  })

  it('lists label, status, key, owner and when each device was added and last seen', async () => {
    seed()
    const client = fakeApi({ memberDeviceList: vi.fn(async () => [device(), bobDesktop]) })
    render(<DevicesPanel client={client} />)

    const list = within(await screen.findByRole('list', { name: 'Devices' }))
    const laptop = list.getByText('laptop').closest('li')!
    expect(within(laptop).getByText('Signed in')).toBeDefined()
    expect(within(laptop).getByText('SHA256:examplefingerprint')).toBeDefined()
    expect(laptop.textContent).toMatch(/Alice · alice on GitHub · added .+ · last seen/)
    const desktop = list.getByText('desktop').closest('li')!
    expect(within(desktop).getByText('Signed in')).toBeDefined()
    // An admin reads whose device it is.
    expect(desktop.textContent).toMatch(/Bob · bob@example.com on GitHub · added .+ · never seen/)
  })

  it('names the provider of a device v0.5.2-alpha.3 signed in with Google', async () => {
    seed()
    const old = device({ id: 'dev_old', provider: 'google', account: 'alice@example.com', label: 'old' })
    const client = fakeApi({ memberDeviceList: vi.fn(async () => [old]) })
    render(<DevicesPanel client={client} />)

    const row = (await screen.findByText('old')).closest('li')!
    expect(row.textContent).toContain('alice@example.com on google')
  })

  it('leaves owner names off a member own list', async () => {
    seed(bob)
    const client = fakeApi({ memberDeviceList: vi.fn(async () => [bobDesktop]) })
    render(<DevicesPanel client={client} />)

    const desktop = (await screen.findByText('desktop')).closest('li')!
    expect(desktop.textContent).not.toContain('Bob ·')
  })

  it('confirms a revoke, saying what stops working, before it revokes', async () => {
    seed()
    const client = fakeApi({
      memberDeviceList: vi.fn(async () => [device()]),
      memberDeviceRevoke: vi.fn(async () => ({ device: device({ status: 'revoked' }) })),
    })
    render(<DevicesPanel client={client} />)

    fireEvent.click(await screen.findByRole('button', { name: 'Revoke laptop' }))
    const dialog = within(await screen.findByRole('alertdialog'))
    expect(dialog.getByText('Revoke laptop of Alice?')).toBeDefined()
    expect(dialog.getByText(/refuses its device key on every path/)).toBeDefined()
    expect(client.memberDeviceRevoke).not.toHaveBeenCalled()

    fireEvent.click(dialog.getByRole('button', { name: 'Cancel' }))
    expect(client.memberDeviceRevoke).not.toHaveBeenCalled()

    fireEvent.click(screen.getByRole('button', { name: 'Revoke laptop' }))
    fireEvent.click(within(await screen.findByRole('alertdialog')).getByRole('button', { name: 'Revoke' }))
    await vi.waitFor(() => expect(client.memberDeviceRevoke).toHaveBeenCalledWith('dev_laptop'))
  })

  it('shows why the revoked device’s Slack link got no last message', async () => {
    seed()
    const warning = vi.spyOn(toast, 'warning')
    const client = fakeApi({
      memberDeviceList: vi.fn(async () => [device()]),
      memberDeviceRevoke: vi.fn(async () => ({ device: device({ status: 'revoked' }), slack_message_error: 'the last message to your Slack link failed: channel_not_found' })),
    })
    render(<DevicesPanel client={client} />)
    fireEvent.click(await screen.findByRole('button', { name: 'Revoke laptop' }))
    fireEvent.click(within(await screen.findByRole('alertdialog')).getByRole('button', { name: 'Revoke' }))
    await vi.waitFor(() => expect(warning).toHaveBeenCalledWith('the last message to your Slack link failed: channel_not_found'))
  })

  it('shows Revoking… on the confirm button while the server decides', async () => {
    seed()
    const client = fakeApi({
      memberDeviceList: vi.fn(async () => [device()]),
      memberDeviceRevoke: vi.fn(() => new Promise<never>(() => {})),
    })
    render(<DevicesPanel client={client} />)

    fireEvent.click(await screen.findByRole('button', { name: 'Revoke laptop' }))
    const dialog = within(await screen.findByRole('alertdialog'))
    fireEvent.click(dialog.getByRole('button', { name: 'Revoke' }))

    expect(dialog.getByRole('button', { name: 'Revoking…' })).toHaveProperty('disabled', true)
  })

  it('lets the dialog close past the deadline, and still refreshes the list when the revoke lands', async () => {
    seed()
    const revoke = Promise.withResolvers<{ device: Device }>()
    const client = fakeApi({
      memberDeviceList: vi.fn(async () => [device()]),
      memberDeviceRevoke: vi.fn(() => revoke.promise),
    })
    render(<DevicesPanel client={client} />)

    fireEvent.click(await screen.findByRole('button', { name: 'Revoke laptop' }))
    const dialog = within(await screen.findByRole('alertdialog'))
    vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout'] })
    try {
      fireEvent.click(dialog.getByRole('button', { name: 'Revoke' }))
      expect(dialog.getByRole('button', { name: 'Cancel' })).toHaveProperty('disabled', true)
      act(() => vi.advanceTimersByTime(optimisticDeadlineMs))
    } finally {
      vi.useRealTimers()
    }
    expect(dialog.getByRole('button', { name: 'Still waiting for the server…' })).toBeDefined()
    fireEvent.click(dialog.getByRole('button', { name: 'Close' }))
    await vi.waitFor(() => expect(screen.queryByRole('alertdialog')).toBeNull())

    vi.mocked(client.memberDeviceList).mockResolvedValueOnce([device({ status: 'revoked' })])
    await act(async () => revoke.resolve({ device: device({ status: 'revoked' }) }))
    expect(await screen.findByText('Revoked')).toBeDefined()
    expect(screen.queryByRole('alertdialog')).toBeNull()
  })

  it('keeps a refused revoke in the dialog', async () => {
    seed(bob)
    const client = fakeApi({
      memberDeviceList: vi.fn(async () => [device({ member_id: bob.id, label: 'workstation' })]),
      memberDeviceRevoke: vi.fn(() =>
        Promise.reject(new ApiError(403, 'member.device.revoke: permission denied')),
      ),
    })
    render(<DevicesPanel client={client} />)

    fireEvent.click(await screen.findByRole('button', { name: 'Revoke workstation' }))
    const dialog = within(await screen.findByRole('alertdialog'))
    expect(dialog.getByText('Revoke workstation?')).toBeDefined()
    fireEvent.click(dialog.getByRole('button', { name: 'Revoke' }))

    expect((await dialog.findByRole('alert')).textContent).toBe(
      'member.device.revoke: permission denied',
    )
  })

  it("offers an admin Revoke on another member's device unless a person approved it", async () => {
    seed({ ...alice, role: 'admin' })
    const client = fakeApi({ memberDeviceList: vi.fn(async () => [device(), device({ id: 'dev_bob', member_id: bob.id, label: 'workstation' }), bobDesktop]) })
    render(<DevicesPanel client={client} />)

    expect(await screen.findByRole('button', { name: 'Revoke laptop' })).toBeDefined()
    expect(screen.queryByRole('button', { name: 'Revoke workstation' })).toBeNull()
    expect(screen.getByRole('button', { name: 'Revoke desktop' })).toBeDefined()
  })

  it('offers nothing on a revoked device', async () => {
    seed()
    const client = fakeApi({
      memberDeviceList: vi.fn(async () => [device({ status: 'revoked' })]),
    })
    render(<DevicesPanel client={client} />)

    expect(await screen.findByText('Revoked')).toBeDefined()
    expect(screen.queryByRole('button', { name: 'Revoke laptop' })).toBeNull()
  })
})
