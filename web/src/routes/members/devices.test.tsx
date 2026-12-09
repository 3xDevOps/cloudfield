import { fireEvent, render, screen, within } from '@testing-library/react'
import { toast } from 'sonner'
import { ApiError } from '@/lib/api'
import type { Device } from '@/lib/types'
import { SignedInDevices } from '@/routes/members/devices'
import { useStore } from '@/store'
import { alice, bob, fakeApi, serverInfo } from '@/test/fixtures'

function device(over: Partial<Device> = {}): Device {
  return {
    id: 'dev_laptop',
    member_id: bob.id,
    provider: 'github',
    account: 'bob-gh',
    label: 'laptop',
    status: 'registered',
    fingerprint: 'SHA256:examplefingerprint',
    created_at: '2026-09-20T10:00:00Z',
    last_seen_at: '2026-09-27T09:00:00Z',
    ...over,
  }
}

function seed(self = alice) {
  useStore.setState({
    members: { [alice.id]: alice, [bob.id]: bob },
    info: { ...serverInfo, member: self },
    capabilities: { gateway: 'local', methods: ['*'], ws: ['events'] },
  })
}

describe('signed-in devices', () => {
  it('lists the devices that reach the server, leaving out revoked ones and those a server still waits to approve', () => {
    seed()
    render(<SignedInDevices client={fakeApi()} owner="Bob" onRevoked={() => {}} devices={[
      device(),
      device({ id: 'dev_desk', label: 'desktop', last_seen_at: undefined, status: 'approved' }),
      device({ id: 'dev_old', label: 'old', status: 'revoked' }),
      device({ id: 'dev_new', label: 'waiting', status: 'pending' }),
    ]} />)

    const list = within(screen.getByRole('list', { name: 'Signed-in devices of Bob' }))
    expect(list.getAllByRole('listitem').map((li) => li.textContent?.replace(/Revoke.*$/, ''))).toEqual([
      expect.stringMatching(/^laptopLast seen .+/),
      'desktopNever seen',
    ])
    expect(screen.queryByText(/approval/i)).toBeNull()
  })

  it('names the account only when the devices signed in with more than one', () => {
    seed()
    render(<SignedInDevices client={fakeApi()} onRevoked={() => {}} devices={[device(), device({ id: 'dev_2', label: 'phone', account: 'bob-work' })]} />)

    expect(screen.getByText('phone').closest('li')!.textContent).toContain('@bob-work · ')
  })

  it('says so when nothing is signed in', () => {
    seed()
    render(<SignedInDevices client={fakeApi()} onRevoked={() => {}} devices={[device({ status: 'revoked' })]} />)

    expect(screen.getByText('No signed-in devices.')).toBeDefined()
  })

  it('confirms a revoke, saying what stops working, then revokes and reports it', async () => {
    seed()
    const onRevoked = vi.fn()
    const client = fakeApi({ memberDeviceRevoke: vi.fn(async () => ({ device: device({ status: 'revoked' }) })) })
    render(<SignedInDevices client={client} owner="Bob" devices={[device()]} onRevoked={onRevoked} />)

    fireEvent.click(screen.getByRole('button', { name: 'Revoke laptop' }))
    const dialog = within(await screen.findByRole('alertdialog', { name: 'Revoke laptop of Bob?' }))
    expect(dialog.getByText(/stops reaching this server, and its open connections close/)).toBeDefined()
    expect(client.memberDeviceRevoke).not.toHaveBeenCalled()

    fireEvent.click(dialog.getByRole('button', { name: 'Revoke' }))
    await vi.waitFor(() => expect(onRevoked).toHaveBeenCalled())
    expect(client.memberDeviceRevoke).toHaveBeenCalledWith('dev_laptop')
  })

  it('shows why the revoked device’s Slack link got no last message', async () => {
    seed()
    const warning = vi.spyOn(toast, 'warning')
    const client = fakeApi({
      memberDeviceRevoke: vi.fn(async () => ({ device: device({ status: 'revoked' }), slack_message_error: 'the last message to your Slack link failed: channel_not_found' })),
    })
    render(<SignedInDevices client={client} devices={[device()]} onRevoked={() => {}} />)
    fireEvent.click(screen.getByRole('button', { name: 'Revoke laptop' }))
    fireEvent.click(within(await screen.findByRole('alertdialog')).getByRole('button', { name: 'Revoke' }))

    await vi.waitFor(() => expect(warning).toHaveBeenCalledWith('the last message to your Slack link failed: channel_not_found'))
    warning.mockRestore()
  })

  it('keeps a refused revoke in the dialog, word for word', async () => {
    seed()
    const onRevoked = vi.fn()
    const client = fakeApi({
      memberDeviceRevoke: vi.fn(async () => {
        throw new ApiError(403, 'member.device.revoke: only the member themself or a super admin may do this', -32001)
      }),
    })
    render(<SignedInDevices client={client} devices={[device()]} onRevoked={onRevoked} />)
    fireEvent.click(screen.getByRole('button', { name: 'Revoke laptop' }))
    const dialog = within(await screen.findByRole('alertdialog'))
    fireEvent.click(dialog.getByRole('button', { name: 'Revoke' }))

    expect((await dialog.findByRole('alert')).textContent).toBe('member.device.revoke: only the member themself or a super admin may do this')
    expect(onRevoked).not.toHaveBeenCalled()
  })

  it("offers an admin Revoke on another member's device unless a person approved it", () => {
    seed({ ...alice, role: 'admin' })
    render(<SignedInDevices client={fakeApi()} owner="Bob" onRevoked={() => {}} devices={[device(), device({ id: 'dev_2', label: 'approved', status: 'approved' })]} />)

    expect(screen.getByRole('button', { name: 'Revoke laptop' })).toBeDefined()
    expect(screen.queryByRole('button', { name: 'Revoke approved' })).toBeNull()
  })
})
