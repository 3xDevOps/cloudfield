import { act, renderHook, waitFor } from '@testing-library/react'
import { toast } from 'sonner'
import { handLaunchImages, hasLaunchImages } from '@/components/launch/launch-images'
import { api } from '@/lib/api'
import { composerDraft } from '@/routes/run/composer-state'
import { useLaunchImages } from '@/routes/run/launch-images'
import { useStore } from '@/store'
import type { AcpSession } from '@/store/sessions'
import { roomMessage, run, runRecords } from '@/test/fixtures'

vi.mock('@/lib/api', async (importOriginal) => {
  const { fakeApi } = await import('@/test/fixtures')
  return { ...await importOriginal<typeof import('@/lib/api')>(), api: fakeApi() }
})

const png = (name: string) => new File(['png'], name, { type: 'image/png' })
const record = (over: Parameters<typeof run>[0]) => Object.values(runRecords(run(over)))[0]
const session = (turns: number[], inFlight = false) =>
  ({ stream: 'live', starting: false, turns: turns.map((turn) => ({ turn, items: [], closed: false })), state: { turn_in_flight: inFlight } }) as unknown as AcpSession

beforeEach(() => {
  vi.clearAllMocks()
  useStore.setState({ acpSessions: {} })
  vi.mocked(api.uploadTerminalImage).mockImplementation(async (file: File) => ({ path: `/home/alice/.aether/terminal-images/${file.name}` }))
})

describe('useLaunchImages', () => {
  it('sends a Standard session its images once it runs, from the run page whatever its view', async () => {
    handLaunchImages('run-tui', [png('a.png'), png('b.png')])
    const { rerender } = renderHook(({ r }) => useLaunchImages(r), { initialProps: { r: record({ id: 'run-tui', status: 'provisioning' }) } })
    expect(api.uploadTerminalImage).not.toHaveBeenCalled()

    rerender({ r: record({ id: 'run-tui', status: 'running' }) })
    await waitFor(() => expect(api.runInject).toHaveBeenCalledOnce())
    expect(api.runInject).toHaveBeenCalledWith('run-tui', '', expect.any(String), expect.objectContaining({
      steer: false,
      attachments: ['/home/alice/.aether/terminal-images/a.png', '/home/alice/.aether/terminal-images/b.png'],
    }))
    expect(hasLaunchImages('run-tui')).toBe(false)
  })

  it('waits in an Enhanced session for the task turn, not what the agent reports on turn 0, then steers it', async () => {
    handLaunchImages('run-acp', [png('a.png')])
    useStore.setState({ acpSessions: { 'run-acp': session([0]) } })
    renderHook(() => useLaunchImages(record({ id: 'run-acp', mode: 'acp', acp: true })))
    await new Promise((resolve) => setTimeout(resolve, 20))
    expect(api.uploadTerminalImage).not.toHaveBeenCalled()

    act(() => useStore.setState({ acpSessions: { 'run-acp': session([0, 1], true) } }))
    await waitFor(() => expect(api.runInject).toHaveBeenCalledWith('run-acp', '', expect.any(String), expect.objectContaining({ steer: true })))
  })

  it('leaves refused images in the composer with the server error', async () => {
    const error = vi.spyOn(toast, 'error')
    vi.mocked(api.runInject).mockResolvedValueOnce({ message: roomMessage({ kind: 'steer_request', state: 'not_sent', failure: { code: 'unsupported_image', message: 'This agent does not support image prompts.' } }) })
    handLaunchImages('run-refused', [png('a.png')])
    renderHook(() => useLaunchImages(record({ id: 'run-refused' })))
    await waitFor(() => expect(composerDraft('run-refused').images.map((image) => image.file.name)).toEqual(['a.png']))
    expect(error).toHaveBeenCalledWith('Image not sent: This agent does not support image prompts.', expect.anything())
  })
})
