import { act, cleanup, fireEvent, render, screen } from '@testing-library/react'
import { loweredText, parseLimits } from '@/components/launch/run-limits'
import type { Api } from '@/lib/api'
import type { ServerRunLimits } from '@/lib/types'
import { ServerSection } from '@/routes/settings/server'
import { useStore } from '@/store'
import { alice, serverInfo } from '@/test/fixtures'

const gib = 2 ** 30
const initial: ServerRunLimits = { limits: {}, default: { cpus: 8, memory_bytes: 8 * gib, pids: 4096 }, effective: { cpus: 8, memory_bytes: 8 * gib, pids: 4096 } }

function seed() {
  useStore.setState({
    info: { ...serverInfo, member: alice },
    connection: 'live',
    hydrated: true,
    capabilities: { gateway: 'remote', methods: ['server.info', 'server.run_limits'], ws: [] },
  })
}

describe('Run limits row', () => {
  afterEach(cleanup)

  test('saves the limits an admin types and shows what runs now get', async () => {
    seed()
    const serverRunLimits = vi.fn(async (params?: Parameters<Api['serverRunLimits']>[0]) =>
      params?.memory_bytes === undefined
        ? initial
        : { limits: { memory_bytes: params.memory_bytes }, default: initial.default, effective: { cpus: 8, memory_bytes: params.memory_bytes, pids: 4096 } })
    const client = { serverRunLimits, serverInfo: vi.fn(async () => serverInfo) } as unknown as Api
    render(<ServerSection client={client} />)
    await act(async () => {})

    expect((screen.getByLabelText('Memory (GiB)') as HTMLInputElement).placeholder).toBe('8')
    const save = screen.getByRole('button', { name: 'Save' }) as HTMLButtonElement
    expect(save.disabled).toBe(true)
    fireEvent.change(screen.getByLabelText('Memory (GiB)'), { target: { value: '2' } })
    expect(save.disabled).toBe(false)
    fireEvent.click(save)
    await act(async () => {})

    expect(serverRunLimits).toHaveBeenLastCalledWith({ cpus: 0, memory_bytes: 2 * gib, pids: 0 })
    expect(screen.getByText(/Now: 8 CPUs, 2 GiB memory, 4096 processes\./)).toBeTruthy()
    expect((screen.getByLabelText('Memory (GiB)') as HTMLInputElement).value).toBe('2')
  })

  test('refuses a limit that is not a positive number', async () => {
    seed()
    const client = { serverRunLimits: vi.fn(async () => initial), serverInfo: vi.fn(async () => serverInfo) } as unknown as Api
    render(<ServerSection client={client} />)
    await act(async () => {})

    fireEvent.change(screen.getByLabelText('Processes'), { target: { value: '1.5' } })
    expect(screen.getByRole('alert').textContent).toBe('Processes must be a whole number above 0.')
    expect((screen.getByRole('button', { name: 'Save' }) as HTMLButtonElement).disabled).toBe(true)
  })

  test('never prints the asked memory as the number it is held to', () => {
    const over = (limit: number, typed: string) => {
      const { limits } = parseLimits({ cpus: '', memory: typed, pids: '' })
      return loweredText(limits!, { memory_bytes: limit })
    }
    expect(over(12_000_000_000, '11.176')).toBe('11.1759 GiB memory, not 11.176')
    expect(over(12_000_000_000, '11.180')).toBe('11.176 GiB memory, not 11.18')
    expect(over(12_000_000_000, '16')).toBe('11.18 GiB memory, not 16')
    expect(over(100 * 2 ** 20, '0.0980')).toBe('0.0977 GiB memory, not 0.098')
  })

  test('reads memory as the number typed, not as the limit it rounds to', () => {
    const asked = (memory: string) => parseLimits({ cpus: '', memory, pids: '' }).limits?.memory_bytes
    expect(asked('1')).toBe(1073741824)
    expect(asked('1.0')).toBe(1073741824)
  })

  test('the launch dialog asks for the typed 11.18 and says what it is held to', () => {
    const limit = { memory_bytes: 12_000_000_000 }
    const { limits } = parseLimits({ cpus: '', memory: '11.18', pids: '' })
    expect(limits?.memory_bytes).toBe(Math.round(11.18 * gib))
    expect(loweredText(limits!, limit)).toBe('11.176 GiB memory, not 11.18')
  })

  describe('a limit that is not a whole number of GiB', () => {
    const odd: ServerRunLimits = { limits: { memory_bytes: 12_000_000_000 }, default: initial.default, effective: { cpus: 8, memory_bytes: 12_000_000_000, pids: 4096 } }
    const open = async () => {
      seed()
      const serverRunLimits = vi.fn(async () => odd)
      render(<ServerSection client={{ serverRunLimits, serverInfo: vi.fn(async () => serverInfo) } as unknown as Api} />)
      await act(async () => {})
      return serverRunLimits
    }

    test('keeps its exact bytes when another field is saved', async () => {
      const serverRunLimits = await open()
      fireEvent.change(screen.getByLabelText('Processes'), { target: { value: '2048' } })
      fireEvent.click(screen.getByRole('button', { name: 'Save' }))
      await act(async () => {})
      expect(serverRunLimits).toHaveBeenLastCalledWith({ cpus: 0, memory_bytes: 12_000_000_000, pids: 2048 })
    })

    test('saves the memory typed over it', async () => {
      const serverRunLimits = await open()
      fireEvent.change(screen.getByLabelText('Memory (GiB)'), { target: { value: '' } })
      fireEvent.change(screen.getByLabelText('Memory (GiB)'), { target: { value: '11.18' } })
      fireEvent.click(screen.getByRole('button', { name: 'Save' }))
      await act(async () => {})
      expect(serverRunLimits).toHaveBeenLastCalledWith({ cpus: 0, memory_bytes: 12004433592, pids: 0 })
    })
  })
})
