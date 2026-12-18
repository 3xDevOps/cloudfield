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
    return {
      settings: now, effective: effective(operator ?? now), defaults: effective(operator ?? off), awake: 3, cores: 16,
      managed: operator !== undefined, start_limits: { minute: 6, hour: 30, day: 120 },
    }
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
    expect(limit.placeholder).toBe('Default: no limit')
    expect((screen.getByLabelText('Waiting launches per member') as HTMLInputElement).placeholder).toBe('Default: 8')
    expect((screen.getByLabelText('Hours a start waits') as HTMLInputElement).placeholder).toBe('Default: 24')
    expect((screen.getByLabelText('Spare sessions') as HTMLInputElement).placeholder).toBe('Default: 16')
    expect(screen.getByText('Awake now').nextElementSibling?.textContent).toBe('3, no limit')
    expect(screen.getByText('Server').nextElementSibling?.textContent).toBe('16 cores')
    expect(screen.getByText(/With 16 cores, 2 kept for the host and a minimum of 0\.5, at most 28 sessions are awake\./)).toBeTruthy()
    expect(screen.getByText(/With the settings in force: 6 a minute, 30 an hour and 120 a day\./)).toBeTruthy()
    expect((screen.getByRole('button', { name: 'Save' }) as HTMLButtonElement).disabled).toBe(true)
    expect(screen.getByRole('status').textContent).toBe('Save keeps every field and the switch.')

    fireEvent.change(limit, { target: { value: '2' } })
    expect(screen.getByRole('status').textContent).toBe('Unsaved changes. Save keeps every field and the switch.')
    fireEvent.change(screen.getByLabelText('Minimum cores per awake session'), { target: { value: '0.5' } })
    fireEvent.change(screen.getByLabelText('Hours a start waits'), { target: { value: '1.5' } })
    fireEvent.click(screen.getByRole('switch', { name: 'Limit how fast sessions start' }))
    fireEvent.click(screen.getByRole('button', { name: 'Save' }))
    await act(async () => {})

    expect(call).toHaveBeenLastCalledWith({ ...off, max_awake_sessions: 2, cpu_floor: 0.5, start_wait_seconds: 5400, start_brakes: true })
    expect(screen.getByText('Awake now').nextElementSibling?.textContent).toBe('3 of 2')
    expect(screen.getByRole('status').textContent).toBe('Save keeps every field and the switch.')
  })

  test('shows what the operator set and takes no change when the operator owns the settings', async () => {
    await open({ ...off, max_awake_sessions: 8 }, { ...off, max_awake_sessions: 2, cpu_floor: 0.5 })

    const limit = screen.getByLabelText('Sessions awake at once') as HTMLInputElement
    expect(limit.value).toBe('2')
    expect(limit.disabled).toBe(true)
    expect((screen.getByLabelText('Minimum cores per awake session') as HTMLInputElement).value).toBe('0.5')
    expect((screen.getByRole('switch', { name: 'Limit how fast sessions start' }) as HTMLButtonElement).disabled).toBe(true)
    expect(screen.queryByRole('button', { name: 'Save' })).toBeNull()
    expect(screen.getByText(/These are set by your operator\./)).toBeTruthy()
    expect(screen.getByText('Awake now').nextElementSibling?.textContent).toBe('3 of 2')
  })

  test('a cleared field shows what Save will leave in force, not the value it had', async () => {
    const call = await open({ ...off, max_awake_sessions: 2, start_wait_seconds: 5400, max_spares: 4, cpu_floor: 0.5, max_waiting_starts: 12 })
    const cleared = ['Sessions awake at once', 'Hours a start waits', 'Spare sessions', 'Minimum cores per awake session', 'Waiting launches per member']
      .map((label) => screen.getByLabelText(label) as HTMLInputElement)
    for (const field of cleared) fireEvent.change(field, { target: { value: '' } })
    const previews = cleared.map((field) => field.placeholder)
    expect(previews).toEqual(['Default: no limit', 'Default: 24', 'Default: 16', 'Default: off', 'Default: 8'])

    fireEvent.click(screen.getByRole('button', { name: 'Save' }))
    await act(async () => {})

    expect(call).toHaveBeenLastCalledWith(off)
    expect(cleared.map((field) => field.placeholder)).toEqual(previews)
  })

  test('a cleared waiting-launches field shows the sessions awake at once where that is more than its default', async () => {
    const call = await open({ ...off, max_awake_sessions: 12, max_waiting_starts: 20 })
    const waiting = screen.getByLabelText('Waiting launches per member') as HTMLInputElement
    fireEvent.change(waiting, { target: { value: '' } })
    expect(waiting.placeholder).toBe('Default: 12')

    fireEvent.click(screen.getByRole('button', { name: 'Save' }))
    await act(async () => {})

    expect(call).toHaveBeenLastCalledWith({ ...off, max_awake_sessions: 12 })
    expect(waiting.placeholder).toBe('Default: 12')
    fireEvent.change(screen.getByLabelText('Sessions awake at once'), { target: { value: '4' } })
    expect(waiting.placeholder).toBe('Default: 8')
  })

  test('refuses a fraction where a whole number is needed and a weight past 10000', async () => {
    await open({ ...off, max_awake_sessions: 4 })

    fireEvent.change(screen.getByLabelText('Sessions awake at once'), { target: { value: '2.5' } })
    expect(screen.getByRole('alert').textContent).toBe('Sessions awake at once must be a whole number, 0 or more.')
    expect((screen.getByRole('button', { name: 'Save' }) as HTMLButtonElement).disabled).toBe(true)

    fireEvent.change(screen.getByLabelText('Sessions awake at once'), { target: { value: '4' } })
    const wait = screen.getByLabelText('Hours a start waits')
    fireEvent.change(wait, { target: { value: '0.0001' } })
    expect(screen.getByRole('alert').textContent).toBe('Hours a start waits must come to a whole number of seconds.')
    fireEvent.change(wait, { target: { value: '2562048' } })
    expect(screen.getByRole('alert').textContent).toBe('Hours a start waits must be a number, 0 or more and at most 2562047.')
    fireEvent.change(wait, { target: { value: '1.1' } })
    expect(screen.queryByRole('alert')).toBeNull()
    fireEvent.change(wait, { target: { value: '' } })
    fireEvent.change(screen.getByLabelText('CPU weight of all sessions'), { target: { value: '10001' } })
    expect(screen.getByRole('alert').textContent).toBe('CPU weight of all sessions must be a whole number, 0 or more and at most 10000.')
  })
})
