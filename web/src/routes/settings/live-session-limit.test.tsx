import { act, cleanup, fireEvent, render, screen } from '@testing-library/react'
import type { Api } from '@/lib/api'
import type { ServerLiveSessionLimit } from '@/lib/types'
import { ServerSection } from '@/routes/settings/server'
import { useStore } from '@/store'
import { alice, serverInfo } from '@/test/fixtures'

function seed(role: 'super_admin' | 'admin') {
  useStore.setState({
    info: { ...serverInfo, features: [...(serverInfo.features ?? []), 'workspace-access'], member: { ...alice, role } },
    connection: 'live',
    hydrated: true,
    capabilities: { gateway: 'remote', methods: ['server.info', 'server.live_session_limit'], ws: [] },
  })
}

async function open(read: ServerLiveSessionLimit) {
  const serverLiveSessionLimit = vi.fn(async (params?: Parameters<Api['serverLiveSessionLimit']>[0]) =>
    params?.max_live_sessions_per_member === undefined ? read : { ...read, max_live_sessions_per_member: params.max_live_sessions_per_member })
  render(<ServerSection client={{ serverLiveSessionLimit, serverInfo: vi.fn(async () => serverInfo) } as unknown as Api} />)
  await act(async () => {})
  return serverLiveSessionLimit
}

describe('Live sessions per member row', () => {
  afterEach(cleanup)

  test('is off by default and suggests the most live sessions a member has', async () => {
    seed('super_admin')
    const call = await open({ max_live_sessions_per_member: 0, most_live: 12 })

    const input = screen.getByLabelText('Live sessions per member') as HTMLInputElement
    expect(input.value).toBe('')
    expect(input.placeholder).toBe('No limit')
    expect(screen.getByText(/Now: no limit\. 12 is the most any member has live now\./)).toBeTruthy()

    fireEvent.click(screen.getByRole('button', { name: 'Use 12' }))
    expect(input.value).toBe('12')
    // It stays in place, off, so Save does not jump under the pointer.
    expect(screen.getByRole('button', { name: 'Use 12' })).toHaveProperty('disabled', true)
    fireEvent.click(screen.getByRole('button', { name: 'Save' }))
    await act(async () => {})

    expect(call).toHaveBeenLastCalledWith({ max_live_sessions_per_member: 12 })
    expect(screen.getByText(/Now: 12\./)).toBeTruthy()
  })

  test('refuses a limit that is not a whole number', async () => {
    seed('super_admin')
    await open({ max_live_sessions_per_member: 8, most_live: 3 })

    fireEvent.change(screen.getByLabelText('Live sessions per member'), { target: { value: '2.5' } })
    expect(screen.getByRole('alert').textContent).toBe('The limit must be a whole number, 0 or more.')
    expect((screen.getByRole('button', { name: 'Save' }) as HTMLButtonElement).disabled).toBe(true)
  })

  test('refuses any text but digits, saves an empty field as no limit and digits as that limit', async () => {
    seed('super_admin')
    const call = await open({ max_live_sessions_per_member: 8, most_live: 3 })

    const input = screen.getByLabelText('Live sessions per member') as HTMLInputElement
    const save = screen.getByRole('button', { name: 'Save' }) as HTMLButtonElement
    for (const text of ['-', 'e', '.', '1e']) {
      fireEvent.change(input, { target: { value: text } })
      expect(screen.getByRole('alert').textContent).toBe('The limit must be a whole number, 0 or more.')
      expect(save.disabled).toBe(true)
    }

    fireEvent.change(input, { target: { value: '' } })
    expect(screen.queryByRole('alert')).toBeNull()
    expect(input.placeholder).toBe('No limit')
    expect(save.disabled).toBe(false)
    fireEvent.click(save)
    await act(async () => {})
    expect(call).toHaveBeenLastCalledWith({ max_live_sessions_per_member: 0 })
    expect(screen.getByText(/Now: no limit\./)).toBeTruthy()

    fireEvent.change(input, { target: { value: '12' } })
    fireEvent.click(save)
    await act(async () => {})
    expect(call).toHaveBeenLastCalledWith({ max_live_sessions_per_member: 12 })
    expect(screen.getByText(/Now: 12\./)).toBeTruthy()
  })

  test('is not shown to an admin who is not a super admin', async () => {
    seed('admin')
    const call = await open({ max_live_sessions_per_member: 8, most_live: 3 })

    expect(screen.getByText('Version')).toBeTruthy()
    expect(screen.queryByLabelText('Live sessions per member')).toBeNull()
    expect(call).not.toHaveBeenCalled()
  })
})
