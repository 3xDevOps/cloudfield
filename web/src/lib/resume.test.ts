import { act, fireEvent, render, renderHook, screen, waitFor, within } from '@testing-library/react'
import { createElement } from 'react'
import { toast } from 'sonner'
import { api, ApiError, codeInvalidState, codeUnavailable } from '@/lib/api'
import { canResume, resumeLabel, useResumeRun } from '@/lib/resume'
import type { Run } from '@/lib/types'
import { ResumeChoice, useResumeAction } from '@/routes/run/resume-action'
import { useStore } from '@/store'
import { optimisticDeadlineMs } from '@/store/optimistic'
import { toRecord } from '@/store/runs'
import { alice, run, serverInfo, workspace } from '@/test/fixtures'

vi.mock('@/lib/api', async (importOriginal) => {
  const actual = await importOriginal<typeof import('@/lib/api')>()
  const { fakeApi } = await import('@/test/fixtures')
  return { ...actual, api: fakeApi() }
})

let previous = useStore.getState()
beforeEach(() => {
  previous = useStore.getState()
  vi.clearAllMocks()
  useStore.setState({
    info: { ...serverInfo, member: alice, features: ['sandbox'] },
    workspaces: { [workspace.id]: workspace },
    capabilities: { gateway: 'remote', methods: ['*'], ws: [] },
    runs: {},
    pausedRuns: {},
  })
})
afterEach(() => useStore.setState(previous))

it('names Resume Retry after a failed start only, not while a release waits after a failed step nor after a removal at the disk limit', () => {
  expect(resumeLabel(toRecord(run({ status: 'needs-attention', sandbox: { state: 'none', error: 'setup script exited 3' } })))).toBe('Retry')
  expect(resumeLabel(toRecord(run({ status: 'needs-attention', sandbox: { state: 'releasing', step: 'Removing the sandbox', error: 'device busy', retry_at: '2026-08-14T10:31:00Z' } })))).toBe('Resume')
  expect(resumeLabel(toRecord(run({ status: 'needs-attention', sandbox: { state: 'none', error: 'the sandbox reached 33.0 GiB, past its disk limit of 32.0 GiB', released_for: 'disk' } })))).toBe('Resume')
})

describe('canResume', () => {
  const cap = { hasMethod: () => true, hasLocal: () => false, hasWS: () => true }
  const viewer = { maySteer: true, sandbox: true }
  const can = (over: Partial<Run>, who = viewer) => canResume(toRecord(run(over)), who, cap)
  const open = { status: 'needs-attention', state: 'waiting' } as const
  const agentStopped = { ...open, mode: 'tui', conversation_error: 'the agent exited with code 0', sandbox: { state: 'awake' } } as const

  it('holds for every ended interactive session', () => {
    for (const status of ['completed', 'merged', 'abandoned', 'failed', 'interrupted'] as const) {
      for (const mode of ['tui', 'acp'] as const) expect(can({ status, mode, sandbox: { state: 'none' } }), `${mode} ${status}`).toBe(true)
    }
  })

  it('holds for an open session with no sandbox, and not while a sandbox starts, ends or only sleeps', () => {
    expect(can({ ...open, sandbox: { state: 'none', released_at: '2026-08-14T10:30:00Z' } })).toBe(true)
    expect(can({ status: 'queued', sandbox: { state: 'none' } })).toBe(false)
    expect(can({ ...open, sandbox: { state: 'starting', step: 'Running setup' } })).toBe(false)
    expect(can({ ...open, sandbox: { state: 'ending', step: 'Saving work' } })).toBe(false)
    expect(can({ ...open, sandbox: { state: 'releasing', step: 'Saving work' } })).toBe(true)
    expect(can({ ...open, asleep_since: '2026-08-14T10:30:00Z', sandbox: { state: 'asleep' } })).toBe(false)
    expect(can({ status: 'running', state: 'working', sandbox: { state: 'awake' } })).toBe(false)
    expect(can({ status: 'merged', sandbox: { state: 'ending', step: 'Saving work' } })).toBe(false)
  })

  it('does not hold while the session\'s Resume already waits for a free session', () => {
    expect(can({ status: 'merged', sandbox: { state: 'none' }, resume_waiting: true })).toBe(false)
    expect(can({ ...open, sandbox: { state: 'none' }, resume_waiting: true })).toBe(false)
  })

  it('holds for a Standard session whose agent is not running only where Cloudfield can reopen its conversation', () => {
    expect(can({ ...agentStopped, conversation_resumable: true })).toBe(true)
    expect(can({ ...agentStopped, asleep_since: '2026-08-14T10:30:00Z', conversation_resumable: true, sandbox: { state: 'asleep' } })).toBe(true)
    expect(can(agentStopped)).toBe(false)
    expect(can({ ...agentStopped, conversation_resumable: true, sandbox: { state: 'starting', step: 'Reopening the conversation' } })).toBe(false)
    expect(can({ ...agentStopped, mode: 'acp', conversation_resumable: true })).toBe(false)
  })

  it('holds for an ended Background session only where the server reopens it as a Standard one', () => {
    const background = { status: 'completed', mode: 'headless', sandbox: { state: 'none' } } as const
    expect(can(background)).toBe(false)
    useStore.setState({ info: { ...serverInfo, member: alice, features: ['sandbox', 'resume-background'] } })
    expect(can(background)).toBe(true)
    expect(can({ ...background, status: 'running', state: 'working', sandbox: { state: 'awake' } })).toBe(false)
  })

  it('never holds for a viewer who may not steer', () => {
    const ended = { status: 'merged', mode: 'tui', sandbox: { state: 'none' } } as const
    expect(can(ended, { maySteer: false, sandbox: true })).toBe(false)
    expect(can({ ...open, sandbox: { state: 'none' } }, { maySteer: false, sandbox: true })).toBe(false)
  })

  it('holds on a server that does not report sandboxes only for an ended session whose sandbox it keeps', () => {
    useStore.setState({ info: { ...serverInfo, member: alice, features: [] } })
    const older = { maySteer: true, sandbox: false }
    const ended = { status: 'merged', mode: 'tui' } as const
    expect(can({ ...ended, container_retained_until: '2026-10-18T23:34:23Z' }, older)).toBe(true)
    expect(can(ended, older)).toBe(false)
    expect(can({ ...open, sandbox: { state: 'none' } }, older)).toBe(false)
    expect(can({ ...agentStopped, conversation_resumable: true }, older)).toBe(false)
  })
})

describe('useResumeRun', () => {
  const ended = toRecord(run({ status: 'merged', state: 'finished', sandbox: { state: 'none' } }))

  it('resumes, then runs what follows once the server took it', async () => {
    const then = vi.fn(async () => {})
    const { result } = renderHook(() => useResumeRun())
    await act(() => result.current(ended, then))
    expect(api.runResume).toHaveBeenCalledWith('run_1')
    expect(then).toHaveBeenCalledOnce()
    expect(vi.mocked(api.runResume).mock.invocationCallOrder[0]).toBeLessThan(then.mock.invocationCallOrder[0]!)
  })

  it('resumes the agent of a Standard session whose conversation Cloudfield can reopen', async () => {
    const stopped = toRecord(run({ status: 'needs-attention', conversation_error: 'the agent exited with code 0', conversation_resumable: true, sandbox: { state: 'awake' } }))
    const { result } = renderHook(() => useResumeRun())
    await act(() => result.current(stopped))
    expect(api.runResume).toHaveBeenCalledWith('run_1')
  })

  it("shows a refusal in the server's words and runs nothing after it", async () => {
    const refusal = new Error('run.resume: live session limit reached')
    vi.mocked(api.runResume).mockRejectedValueOnce(refusal)
    const failed = vi.spyOn(toast, 'error')
    const then = vi.fn(async () => {})
    const { result } = renderHook(() => useResumeRun())
    await act(() => result.current(ended, then))
    expect(failed).toHaveBeenCalledWith('Resume failed: live session limit reached')
    expect(then).not.toHaveBeenCalled()

    const onFailed = vi.fn()
    failed.mockClear()
    vi.mocked(api.runResume).mockRejectedValueOnce(refusal)
    const quiet = renderHook(() => useResumeRun({ onFailed }))
    await act(() => quiet.result.current(ended, then))
    expect(onFailed).toHaveBeenCalledWith('Resume failed: live session limit reached')
    expect(failed).not.toHaveBeenCalled()
  })

  it("keeps a paused session's refusal where the surface holds it, not in a toast", async () => {
    const paused = toRecord(run({ status: 'running', state: 'working', sandbox: { state: 'awake' } }))
    useStore.setState({ pausedRuns: { run_1: true } })
    vi.mocked(api.runResume).mockRejectedValueOnce(new Error('run.resume: docker unpause failed'))
    const failed = vi.spyOn(toast, 'error')
    const onFailed = vi.fn()
    const { result } = renderHook(() => useResumeRun({ onFailed }))
    await act(() => result.current(paused))
    expect(onFailed).toHaveBeenCalledWith('Resume failed: docker unpause failed')
    expect(failed).not.toHaveBeenCalled()
  })

  it('shows a Resume the server kept to wait as a notice in its words, never as a failure', async () => {
    const reason = 'Waiting for a free session. 1 of 1 awake.'
    const words = `${reason} This session will resume automatically.`
    const refused = `run.resume: ${reason} The session resumes by itself when one is free; pausing it stops the wait.`
    const kept = () => new ApiError(200, refused, codeUnavailable, { resume_waits: true, waiting: `run.resume: ${reason}` })
    const failed = vi.spyOn(toast, 'error')
    const noticed = vi.spyOn(toast, 'info')
    const onFailed = vi.fn()
    const then = vi.fn(async () => {})
    const paused = toRecord(run({ status: 'running', state: 'working', sandbox: { state: 'awake' } }))
    for (const [session, opts] of [[ended, undefined], [ended, { onFailed }], [paused, { onFailed }], [paused, undefined]] as const) {
      useStore.setState({ runs: { run_1: session }, pausedRuns: { run_1: session === paused } })
      noticed.mockClear()
      vi.mocked(api.runResume).mockRejectedValueOnce(kept())
      const { result } = renderHook(() => useResumeRun(opts))
      await act(() => result.current(session, then))
      expect(noticed).toHaveBeenCalledWith(words)
    }
    expect(failed).not.toHaveBeenCalled()
    expect(onFailed).not.toHaveBeenCalled()
    expect(then).not.toHaveBeenCalled()
    // The same refusal without the mark is the failure it was.
    vi.mocked(api.runResume).mockRejectedValueOnce(new ApiError(200, refused, codeUnavailable))
    const { result } = renderHook(() => useResumeRun())
    await act(() => result.current(ended))
    expect(failed).toHaveBeenCalledWith(`Resume failed: ${refused.slice('run.resume: '.length)}`)
  })

  it('shows a Resume answered after the deadline as kept or as failed by its mark, with no Retry left on either', async () => {
    const reason = 'Waiting for a free session. 1 of 1 awake.'
    const refused = `run.resume: ${reason} The session resumes by itself when one is free; pausing it stops the wait.`
    const paused = toRecord(run({ status: 'running', state: 'working', paused: true, sandbox: { state: 'awake' } }))
    vi.mocked(api.runGet).mockResolvedValue(paused)
    const failed = vi.spyOn(toast, 'error')
    const noticed = vi.spyOn(toast, 'info')
    for (const [answer, shown] of [
      [new ApiError(200, refused, codeUnavailable, { resume_waits: true, waiting: `run.resume: ${reason}` }), () => noticed],
      [new ApiError(200, 'run.resume: docker unpause failed', codeInvalidState), () => failed],
    ] as const) {
      useStore.setState({ runs: { run_1: paused }, pausedRuns: { run_1: true } })
      let refuse = (_: Error) => {}
      vi.mocked(api.runResume).mockImplementationOnce(() => new Promise((_, reject) => (refuse = reject)))
      const { result } = renderHook(() => useResumeRun())
      vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout'] })
      try {
        let pressed!: Promise<void>
        act(() => { pressed = result.current(paused) })
        await act(async () => { await vi.advanceTimersByTimeAsync(optimisticDeadlineMs) })
        await act(() => pressed)
      } finally {
        vi.useRealTimers()
      }
      // Unanswered at the deadline, it is a failure that can be tried again.
      await waitFor(() => expect(failed).toHaveBeenCalledWith(
        expect.stringMatching(/^Resume failed: The server did not answer/), expect.objectContaining({ duration: Infinity, action: expect.objectContaining({ label: 'Retry' }) })))
      failed.mockClear()
      noticed.mockClear()
      await act(async () => refuse(answer))
      const text = shown() === noticed ? `${reason} This session will resume automatically.` : 'Resume failed: docker unpause failed'
      await waitFor(() => expect(shown()).toHaveBeenCalledWith(text, expect.objectContaining({ action: undefined, duration: undefined })))
      expect(shown() === noticed ? failed : noticed).not.toHaveBeenCalled()
    }
  })

  it('turns the session\'s Resume into Stop waiting, which pauses nothing, while its Resume waits', async () => {
    const stopped = vi.spyOn(toast, 'success')
    const paused = toRecord(run({ status: 'running', state: 'working', sandbox: { state: 'awake' } }))
    for (const session of [ended, paused]) {
      useStore.setState({ pausedRuns: { run_1: session === paused } })
      vi.mocked(api.runStopWaiting).mockClear()
      const { result } = renderHook(() => useResumeAction({ ...session, resume_waiting: true }))
      expect(result.current.action).toMatchObject({ label: 'Stop waiting', disabled: false })
      act(() => result.current.action!.act())
      await waitFor(() => expect(stopped).toHaveBeenCalledWith('Stopped waiting', undefined))
      expect(api.runStopWaiting).toHaveBeenCalledWith('run_1')
      expect(api.runPause).not.toHaveBeenCalled()
      expect(api.runResume).not.toHaveBeenCalled()
    }
  })

  it('asks first for a subsession whose parent ended, and resumes nothing on Cancel', async () => {
    const parent = run({ id: 'run_parent', task: 'ship the release', status: 'completed', state: 'finished', sandbox: { state: 'none' } })
    useStore.setState({ runs: { run_parent: toRecord(parent) } })
    const child = toRecord(run({ status: 'abandoned', state: 'finished', parent_run_id: 'run_parent', sandbox: { state: 'none' } }))
    render(createElement(ResumeChoice))
    const then = vi.fn(async () => {})
    const { result } = renderHook(() => useResumeRun())

    let pending!: Promise<void>
    act(() => { pending = result.current(child, then) })
    let dialog = await screen.findByRole('alertdialog', { name: 'Resume this subsession?' })
    expect(api.runResume).not.toHaveBeenCalled()
    fireEvent.click(within(dialog).getByRole('button', { name: 'Resume with its parent' }))
    await act(() => pending)
    expect(vi.mocked(api.runResume).mock.calls).toEqual([['run_parent'], ['run_1']])
    expect(then).toHaveBeenCalledOnce()

    vi.mocked(api.runResume).mockClear()
    then.mockClear()
    act(() => { pending = result.current(child, then) })
    dialog = await screen.findByRole('alertdialog', { name: 'Resume this subsession?' })
    fireEvent.click(within(dialog).getByRole('button', { name: 'Cancel' }))
    await act(() => pending)
    await waitFor(() => expect(screen.queryByRole('alertdialog')).toBeNull())
    expect(api.runResume).not.toHaveBeenCalled()
    expect(then).not.toHaveBeenCalled()
  })
})
