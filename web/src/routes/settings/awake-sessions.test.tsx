import { act, cleanup, fireEvent, render, screen } from '@testing-library/react'
import type { Api } from '@/lib/api'
import type { AwakeSettings, ServerAwakeSettings } from '@/lib/types'
import { AwakeSessionsRow } from '@/routes/settings/awake-sessions'
import { useStore } from '@/store'
import { alice, serverInfo } from '@/test/fixtures'

const off: AwakeSettings = {
  max_awake_sessions: 0, max_waiting_starts: 0, start_wait_seconds: 0, cpu_floor: 0, host_cpu_reserve: 0,
  session_slice_weight: 0, max_spares: 0, start_brakes: false,
}
const effective = (s: AwakeSettings): AwakeSettings => ({
  ...s, max_waiting_starts: s.max_waiting_starts || 8, start_wait_seconds: s.start_wait_seconds || 86400, max_spares: s.max_spares || 16,
})

async function open(settings: AwakeSettings, operator?: AwakeSettings) {
  useStore.setState({
    info: { ...serverInfo, features: [...(serverInfo.features ?? []), 'awake-settings'], member: { ...alice, role: 'super_admin' } },
    capabilities: { gateway: 'remote', methods: ['server.awake_settings'], ws: [] },
  })
  const serverAwakeSettings = vi.fn(async (next?: AwakeSettings): Promise<ServerAwakeSettings> => {
    const now = next ?? settings
    return { settings: now, effective: effective(operator ?? now), awake: 3, cores: 16, managed: operator !== undefined }
  })
  render(<AwakeSessionsRow client={{ serverAwakeSettings } as unknown as Api} />)
  await act(async () => {})
  return serverAwakeSettings
}

describe('Awake sessions row', () => {
  afterEach(cleanup)

  test('is off by default, shows each default and saves what is typed in the setting’s own unit', async () => {
    const call = await open(off)

    const limit = screen.getByLabelText('Sessions awake at once') as HTMLInputElement
    expect(limit.value).toBe('')
    expect(limit.placeholder).toBe('No limit')
    expect((screen.getByLabelText('Waiting launches per member') as HTMLInputElement).placeholder).toBe('8')
    expect((screen.getByLabelText('Hours a start waits') as HTMLInputElement).placeholder).toBe('24')
    expect((screen.getByLabelText('Spare sessions') as HTMLInputElement).placeholder).toBe('16')
    expect(screen.getByText(/Now: 3 awake, no limit; the server has 16 cores\./)).toBeTruthy()
    expect((screen.getByRole('button', { name: 'Save' }) as HTMLButtonElement).disabled).toBe(true)

    fireEvent.change(limit, { target: { value: '2' } })
    fireEvent.change(screen.getByLabelText('Cores kept per awake session'), { target: { value: '0.5' } })
    fireEvent.change(screen.getByLabelText('Hours a start waits'), { target: { value: '1.5' } })
    fireEvent.click(screen.getByRole('switch', { name: 'Limit how fast sessions start' }))
    fireEvent.click(screen.getByRole('button', { name: 'Save' }))
    await act(async () => {})

    expect(call).toHaveBeenLastCalledWith({ ...off, max_awake_sessions: 2, cpu_floor: 0.5, start_wait_seconds: 5400, start_brakes: true })
    expect(screen.getByText(/Now: 3 awake of 2; the server has 16 cores\./)).toBeTruthy()
  })

  test('shows what the operator set and takes no change when the operator owns the settings', async () => {
    await open({ ...off, max_awake_sessions: 8 }, { ...off, max_awake_sessions: 2, cpu_floor: 0.5 })

    const limit = screen.getByLabelText('Sessions awake at once') as HTMLInputElement
    expect(limit.value).toBe('2')
    expect(limit.disabled).toBe(true)
    expect((screen.getByLabelText('Cores kept per awake session') as HTMLInputElement).value).toBe('0.5')
    expect((screen.getByRole('switch', { name: 'Limit how fast sessions start' }) as HTMLButtonElement).disabled).toBe(true)
    expect((screen.getByRole('button', { name: 'Save' }) as HTMLButtonElement).disabled).toBe(true)
    expect(screen.getByText(/These are set by your operator\. Now: 3 awake of 2;/)).toBeTruthy()
  })

  test('refuses a fraction where a whole number is needed and a weight past 10000', async () => {
    await open({ ...off, max_awake_sessions: 4 })

    fireEvent.change(screen.getByLabelText('Sessions awake at once'), { target: { value: '2.5' } })
    expect(screen.getByRole('alert').textContent).toBe('Sessions awake at once must be a whole number, 0 or more.')
    expect((screen.getByRole('button', { name: 'Save' }) as HTMLButtonElement).disabled).toBe(true)

    fireEvent.change(screen.getByLabelText('Sessions awake at once'), { target: { value: '4' } })
    fireEvent.change(screen.getByLabelText('CPU weight of all sessions'), { target: { value: '10001' } })
    expect(screen.getByRole('alert').textContent).toBe('CPU weight of all sessions must be a whole number, 0 or more and at most 10000.')
  })
})
