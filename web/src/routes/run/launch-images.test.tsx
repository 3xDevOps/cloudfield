import { act, renderHook, waitFor } from '@testing-library/react'
import { toast } from 'sonner'
import { handLaunchImages, hasLaunchImages } from '@/components/launch/launch-images'
import { api } from '@/lib/api'
import { composerDraft } from '@/routes/run/composer-state'
import { useSendLaunchImages } from '@/routes/run/launch-images'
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
  vi.mocked(api.uploadTerminalImage).mockImplementation(async (file: File) => ({ path: `/home/alice/.cloudfield/terminal-images/${file.name}` }))
})

describe('useSendLaunchImages', () => {
  it('never sends a Standard session images, since nothing says its terminal takes input yet', async () => {
    handLaunchImages('run-tui', [png('a.png')])
    renderHook(() => useSendLaunchImages(record({ id: 'run-tui', status: 'running' })))
    await new Promise((resolve) => setTimeout(resolve, 20))
    expect(api.uploadTerminalImage).not.toHaveBeenCalled()
    expect(api.runInject).not.toHaveBeenCalled()
  })

  it('waits in an Enhanced session for the task turn, not what the agent reports on turn 0, then steers it', async () => {
    handLaunchImages('run-acp', [png('a.png')])
    useStore.setState({ acpSessions: { 'run-acp': session([0]) } })
    renderHook(() => useSendLaunchImages(record({ id: 'run-acp', mode: 'acp', acp: true })))
    await new Promise((resolve) => setTimeout(resolve, 20))
    expect(api.uploadTerminalImage).not.toHaveBeenCalled()

    act(() => useStore.setState({ acpSessions: { 'run-acp': session([0, 1], true) } }))
    await waitFor(() => expect(api.runInject).toHaveBeenCalledWith('run-acp', '', expect.any(String), expect.objectContaining({
      steer: true,
      attachments: ['/home/alice/.cloudfield/terminal-images/a.png'],
    })))
    expect(hasLaunchImages('run-acp')).toBe(false)
  })

  it('does not render again for each streamed message', () => {
    let renders = 0
    useStore.setState({ acpSessions: { 'run-stream': session([0, 1]) } })
    renderHook(() => {
      renders++
      useSendLaunchImages(record({ id: 'run-stream', mode: 'acp', acp: true }))
    })
    act(() => useStore.setState({ acpSessions: { 'run-stream': session([0, 1]) } }))
    expect(renders).toBe(1)
  })

  it('leaves refused images in the composer with the server error', async () => {
    const error = vi.spyOn(toast, 'error')
    vi.mocked(api.runInject).mockResolvedValueOnce({ message: roomMessage({ kind: 'steer_request', state: 'not_sent', failure: { code: 'unsupported_image', message: 'This agent does not support image prompts.' } }) })
    handLaunchImages('run-refused', [png('a.png')])
    useStore.setState({ acpSessions: { 'run-refused': session([0, 1]) } })
    renderHook(() => useSendLaunchImages(record({ id: 'run-refused', mode: 'acp', acp: true })))
    await waitFor(() => expect(composerDraft('run-refused').images.map((image) => image.file.name)).toEqual(['a.png']))
    expect(error).toHaveBeenCalledWith('Image not sent: This agent does not support image prompts.', expect.anything())
  })
})
