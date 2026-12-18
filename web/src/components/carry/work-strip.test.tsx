import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react'
import { WorkStrip } from '@/components/carry/work-strip'
import { ApiError, api } from '@/lib/api'
import type * as apiModule from '@/lib/api'
import type { RunCarryState } from '@/lib/types'
import { useStore } from '@/store'
import { toRecord } from '@/store/runs'
import { alice, bob, run, serverInfo, workspace } from '@/test/fixtures'

vi.mock('@/lib/api', async (importOriginal) => {
  const actual = await importOriginal<typeof apiModule>()
  const { fakeApi } = await import('@/test/fixtures')
  return { ...actual, api: fakeApi() }
})

function show(carry: RunCarryState | undefined, owner = alice.id) {
  const record = toRecord(run({ id: 'run_1', member_id: owner, carry }))
  useStore.setState({
    workspaces: { [workspace.id]: workspace },
    runs: { [record.id]: record },
    info: { ...serverInfo, member: alice },
    hydrated: true,
  })
  function Box() {
    const current = useStore((s) => s.runs.run_1)
    return <WorkStrip run={current} />
  }
  return render(<Box />)
}

const buttons = () => screen.queryAllByRole('button').filter((b) => !b.getAttribute('aria-label')?.startsWith('Copy ')).map((b) => b.textContent)
const copies = () => screen.queryAllByRole('button', { name: /^Copy cloudfield / })
const line = () => document.querySelector('[data-slot="work-strip"] p')?.textContent

afterEach(() => {
  cleanup()
  vi.clearAllMocks()
})

describe('WorkStrip', () => {
  it('says a confined carried session answers and cannot merge, with its buttons', () => {
    show({ mode: 'confined', mark: 'carried', version: 1, liftable: true })
    expect(line()).toBe('Carried by your Assistant: answers routine questions and one-time permissions · cannot merge')
    expect(buttons()).toEqual(['Ask me first on this one', 'Let this one merge', 'Take over'])
  })

  it('says a fallback session answers only with its own default, and why', () => {
    show({ mode: 'fallback', reason: 'a repository uses Git LFS', mark: 'carried', version: 2 })
    expect(line()).toBe("Carried by your Assistant: answers only with this session's own default · cannot merge · a repository uses Git LFS")
    expect(buttons()).toEqual(['Ask me first on this one', 'Take over'])
  })

  it('says a lifted session may merge, and stops it merging', () => {
    show({ mode: 'confined', mark: 'carried', version: 1, lifted_at: '2026-12-15T09:00:00Z' })
    expect(line()).toBe('Carried by your Assistant · may merge')
    expect(buttons()).toEqual(['Ask me first on this one', 'Stop merging', 'Take over'])
    vi.mocked(api.carryLiftUndo).mockReturnValueOnce(new Promise(() => {}))
    fireEvent.click(screen.getByRole('button', { name: 'Stop merging' }))
    expect(api.carryLiftUndo).toHaveBeenCalledWith('run_1', 1)
    cleanup()
    show({ mode: 'confined', mark: 'ask_first', version: 2, lifted_at: '2026-12-15T09:00:00Z' })
    expect(line()).toBe('Your Assistant asks you first on this one · may merge')
    expect(buttons()).toEqual(['Let it answer', 'Stop merging', 'Take over'])
  })

  it('says a carried session\'s Assistant is paused, in the tone of what waits on the owner, and keeps its buttons', () => {
    show({ mode: 'confined', mark: 'carried', version: 1, paused: true, paused_by: ['own'], lifted_at: '2026-12-15T09:00:00Z', subsessions: 2 })
    expect(line()).toBe('Carried, but your Assistant is paused: it answers nothing · may merge · with 2\u00a0subsessions · resume it with cloudfield grant resume')
    expect(copies().map((b) => b.parentElement!.className)).toEqual([''])
    expect(document.querySelector('[data-slot="work-strip"]')!.className).toContain('bg-state-needs-you-soft')
    expect(buttons()).toEqual(['Ask me first on this one', 'Stop merging', 'Take over'])
    cleanup()
    show({ mode: 'confined', mark: 'carried', version: 1, paused: true, paused_by: ['own'] })
    expect(line()).toBe('Carried, but your Assistant is paused: it answers nothing · cannot merge · resume it with cloudfield grant resume')
    cleanup()
    show({ mode: 'confined', mark: 'ask_first', version: 1, paused: true, paused_by: ['own'] })
    expect(line()).toBe('Your Assistant asks you first on this one')
    expect(document.querySelector('[data-slot="work-strip"]')!.className).not.toContain('bg-state-needs-you-soft')
  })

  it('says a fallback session that runs unconfined runs with the owner\'s GitHub login, paused or not', () => {
    show({ mode: 'fallback', reason: 'a repository uses Git LFS', mark: 'carried', version: 2, unconfined: true })
    expect(line()).toBe("Carried by your Assistant: answers only with this session's own default · runs with your GitHub login · a repository uses Git LFS")
    expect(screen.getByText('runs with your GitHub login').className).toBe('text-text')
    cleanup()
    show({ mode: 'fallback', reason: 'a repository uses Git LFS', mark: 'carried', version: 2, unconfined: true, paused: true, paused_by: ['own'] })
    expect(line()).toBe('Carried, but your Assistant is paused: it answers nothing · runs with your GitHub login · resume it with cloudfield grant resume')
  })

  it('names the workspace whose Pause holds when it is not the session\'s own', () => {
    show({ mode: 'confined', mark: 'carried', version: 1, paused: true, paused_by: ['workspace'], paused_workspace: 'app' })
    expect(line()).toBe('Carried, but Assistants are paused in this workspace: it answers nothing · cannot merge · a workspace admin resumes them with cloudfield grant resume --workspace app')
    cleanup()
    show({ mode: 'confined', mark: 'carried', version: 1, paused: true, paused_by: ['workspace', 'server'], paused_workspace: 'lib', paused_elsewhere: true })
    expect(line()).toBe('Carried, but Assistants are paused in the workspace lib: it answers nothing · cannot merge' +
      'A workspace admin resumes them with cloudfield grant resume --workspace lib' + 'A super admin resumes them with cloudfield grant resume --server')
  })

  it('names each Pause that holds and who resumes it, the owner\'s own first', () => {
    show({ mode: 'confined', mark: 'carried', version: 1, paused: true, paused_by: ['workspace'], paused_workspace: 'acme' })
    expect(line()).toBe('Carried, but Assistants are paused in this workspace: it answers nothing · cannot merge · a workspace admin resumes them with cloudfield grant resume --workspace acme')
    cleanup()
    show({ mode: 'confined', mark: 'carried', version: 1, paused: true, paused_by: ['server'] })
    expect(line()).toBe('Carried, but Assistants are paused on this server: it answers nothing · cannot merge · a super admin resumes them with cloudfield grant resume --server')
    cleanup()
    show({ mode: 'confined', mark: 'carried', version: 1, paused: true, paused_by: ['own', 'workspace', 'server'], paused_workspace: "Ada's team" })
    expect(line()).toBe("Carried, but your Assistant is paused: it answers nothing · cannot merge" +
      "Resume it with cloudfield grant resume" + "A workspace admin resumes them with cloudfield grant resume --workspace 'Ada'\\''s team'" +
      'A super admin resumes them with cloudfield grant resume --server')
    expect(copies().map((b) => b.parentElement!.className)).toEqual(['block', 'block', 'block'])
  })

  it('copies each resume command from the button that shows it', async () => {
    const writeText = vi.fn(() => Promise.resolve())
    Object.defineProperty(navigator, 'clipboard', { value: { writeText }, configurable: true })
    show({ mode: 'confined', mark: 'carried', version: 1, paused: true, paused_by: ['own', 'workspace'], paused_workspace: "Ada's team" })
    const commands = ['cloudfield grant resume', "cloudfield grant resume --workspace 'Ada'\\''s team'"]
    expect(copies().map((b) => b.textContent)).toEqual(commands)
    for (const command of commands) {
      fireEvent.click(screen.getByRole('button', { name: `Copy ${command}` }))
      await waitFor(() => expect(writeText).toHaveBeenLastCalledWith(command))
    }
  })

  it('counts the tree\'s subsessions on any line', () => {
    show({ mode: 'confined', mark: 'carried', version: 1, subsessions: 1 })
    expect(line()).toBe('Carried by your Assistant: answers routine questions and one-time permissions · cannot merge · with 1\u00a0subsession')
    cleanup()
    show({ mode: 'off', mark: 'taken_over', version: 1, subsessions: 3 })
    expect(line()).toBe('You took this over. Your Assistant does nothing here. · with 3\u00a0subsessions')
  })

  it('says an ask-first session asks first, and lets it answer again', async () => {
    show({ mode: 'confined', mark: 'ask_first', version: 3 })
    expect(line()).toBe('Your Assistant asks you first on this one')
    expect(buttons()).toEqual(['Let it answer', 'Take over'])
    vi.mocked(api.carrySet).mockResolvedValueOnce({ run_id: 'run_1', root_run_id: 'run_1', mark: 'carried', version: 4 })
    vi.mocked(api.runGet).mockResolvedValueOnce(run({ id: 'run_1', member_id: alice.id, carry: { mode: 'confined', mark: 'carried', version: 4 } }))
    fireEvent.click(screen.getByRole('button', { name: 'Let it answer' }))
    expect(api.carrySet).toHaveBeenCalledWith('run_1', 'carried', 3)
    await waitFor(() => expect(line()).toBe('Carried by your Assistant: answers routine questions and one-time permissions · cannot merge'))
  })

  it('says a taken-over session is the person\'s, and carries it again', () => {
    show({ mode: 'off', mark: 'taken_over', version: 2 })
    expect(line()).toBe('You took this over. Your Assistant does nothing here.')
    expect(buttons()).toEqual(['Carry it again'])
    vi.mocked(api.carrySet).mockReturnValueOnce(new Promise(() => {}))
    fireEvent.click(screen.getByRole('button', { name: 'Carry it again' }))
    expect(api.carrySet).toHaveBeenCalledWith('run_1', 'carried', 2)
  })

  it('offers to carry a session started before setup', () => {
    show({ mode: 'off', version: 0, pre_setup: true })
    expect(line()).toBe('Not carried: started before you set up your Assistant')
    expect(buttons()).toEqual(['Carry this one'])
    vi.mocked(api.carryAdopt).mockReturnValueOnce(new Promise(() => {}))
    fireEvent.click(screen.getByRole('button', { name: 'Carry this one' }))
    expect(api.carryAdopt).toHaveBeenCalledWith(['run_1'])
  })

  it('offers to carry an ordinary session started after setup', () => {
    show({ mode: 'off', version: 0, ordinary: true })
    expect(line()).toBe('Not carried: it started as an ordinary session')
    expect(buttons()).toEqual(['Carry this one'])
    const what = screen.getByText("Until its next start it runs with your GitHub login and your Assistant answers only with this session's own default; from its next start it runs in a restricted sandbox and cannot merge until you allow it.")
    expect(screen.getByRole('button', { name: 'Carry this one' }).compareDocumentPosition(what) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy()
    expect(what.className).toContain('pl-5')
    expect(what.className).toContain('max-w-[68ch]')
    vi.mocked(api.carryAdopt).mockReturnValueOnce(new Promise(() => {}))
    fireEvent.click(screen.getByRole('button', { name: 'Carry this one' }))
    expect(api.carryAdopt).toHaveBeenCalledWith(['run_1'])
  })

  it('says a session that started carried still runs as one while the server carries none, with no control', () => {
    show({ mode: 'confined', version: 0, still_carried: true })
    expect(line()).toBe('This session started as a carried session and still runs as one. Its merges come to you as requests on Needs you.')
    expect(buttons()).toEqual([])
  })

  it('shows a refusal as the server says it, and the tree as it is now', async () => {
    show({ mode: 'confined', mark: 'carried', version: 1, liftable: true })
    const refusal = 'assistant.carry.set: carrying is not switched on on this server (assistant-carry-answers)'
    vi.mocked(api.carrySet).mockRejectedValueOnce(new ApiError(200, refusal, -32004))
    vi.mocked(api.runGet).mockResolvedValueOnce(run({ id: 'run_1', member_id: alice.id, carry: { mode: 'confined', mark: 'carried', version: 2, lifted_at: '2026-12-15T09:00:00Z' } }))
    fireEvent.click(screen.getByRole('button', { name: 'Take over' }))
    await waitFor(() => expect(line()).toBe('Carried by your Assistant · may merge'))
    expect(screen.getByRole('alert').textContent).toBe(`Could not take over: ${refusal}`)
    expect(api.runGet).toHaveBeenCalledWith('run_1')
  })

  it('says a lifted fallback session cannot merge, and why, and stops it merging', () => {
    show({ mode: 'fallback', reason: 'a repository uses Git LFS', mark: 'carried', version: 2, lifted_at: '2026-12-15T09:00:00Z' })
    expect(line()).toBe("Carried by your Assistant: answers only with this session's own default · cannot merge · a repository uses Git LFS")
    expect(buttons()).toEqual(['Ask me first on this one', 'Stop merging', 'Take over'])
  })

  it('says why its owner cannot change the mark here, and lets the tree merge only from a signed-in device', () => {
    const locked = 'Change this from the Cloudfield app or the cloudfield CLI on a signed-in device'
    show({ mode: 'confined', mark: 'carried', version: 1, liftable: true, locked })
    expect(screen.getByText(locked)).toBeTruthy()
    expect(screen.getByRole('button', { name: 'Take over' }).hasAttribute('disabled')).toBe(true)
    expect(screen.getByRole('button', { name: 'Ask me first on this one' }).hasAttribute('disabled')).toBe(true)
    expect(screen.getByRole('button', { name: 'Let this one merge' }).hasAttribute('disabled')).toBe(false)
    cleanup()
    // With no signed-in device the tree cannot be let merge either; stopping it stays open.
    show({ mode: 'confined', mark: 'carried', version: 1, liftable: true, locked, no_device: true })
    expect(screen.getByText(locked)).toBeTruthy()
    expect(screen.getByRole('button', { name: 'Let this one merge' }).hasAttribute('disabled')).toBe(true)
    cleanup()
    show({ mode: 'confined', mark: 'carried', version: 1, lifted_at: '2026-12-15T09:00:00Z', locked, no_device: true })
    expect(screen.getByRole('button', { name: 'Stop merging' }).hasAttribute('disabled')).toBe(false)
  })

  it('claims no state after a change it cannot confirm, until the session is read again', async () => {
    show({ mode: 'confined', mark: 'carried', version: 1 })
    vi.mocked(api.carrySet).mockRejectedValueOnce(new TypeError('Failed to fetch'))
    vi.mocked(api.runGet).mockRejectedValueOnce(new TypeError('Failed to fetch'))
    fireEvent.click(screen.getByRole('button', { name: 'Take over' }))
    await waitFor(() => expect(line()).toBe('Not known until this session is read again'))
    expect(buttons()).toEqual(['Read again'])
    expect(screen.getByRole('alert').textContent).toBe('Could not take over: Failed to fetch')
    vi.mocked(api.runGet).mockResolvedValueOnce(run({ id: 'run_1', member_id: alice.id, carry: { mode: 'off', mark: 'taken_over', version: 2 } }))
    fireEvent.click(screen.getByRole('button', { name: 'Read again' }))
    await waitFor(() => expect(line()).toBe('You took this over. Your Assistant does nothing here.'))
    expect(screen.queryByRole('alert')).toBeNull()
    expect(buttons()).toEqual(['Carry it again'])
  })

  it('claims no state when the local gateway got no answer to a change', async () => {
    show({ mode: 'confined', mark: 'carried', version: 1, liftable: true })
    const lost = 'server unreachable: read tcp 127.0.0.1:52100->127.0.0.1:7000: i/o timeout'
    vi.mocked(api.carryLift).mockRejectedValueOnce(new ApiError(503, lost, -32004))
    vi.mocked(api.runGet).mockRejectedValueOnce(new ApiError(503, lost, -32004))
    fireEvent.click(screen.getByRole('button', { name: 'Let this one merge' }))
    await waitFor(() => expect(line()).toBe('Not known until this session is read again'))
    expect(buttons()).toEqual(['Read again'])
    expect(screen.getByRole('alert').textContent).toBe(`Could not let this one merge: ${lost}`)
    cleanup()
    // The server's own refusal, though it has the same code, wrote nothing: the strip keeps its state and buttons.
    show({ mode: 'confined', mark: 'carried', version: 1, liftable: true })
    const refusal = 'carry.lift: carrying is not switched on on this server (assistant-carry-answers)'
    vi.mocked(api.carryLift).mockRejectedValueOnce(new ApiError(200, refusal, -32004))
    vi.mocked(api.runGet).mockRejectedValueOnce(new ApiError(503, lost, -32004))
    fireEvent.click(screen.getByRole('button', { name: 'Let this one merge' }))
    await waitFor(() => expect(screen.getByRole('alert').textContent).toBe(`Could not let this one merge: ${refusal}`))
    expect(line()).toBe('Carried by your Assistant: answers routine questions and one-time permissions · cannot merge')
    expect(buttons()).toEqual(['Ask me first on this one', 'Let this one merge', 'Take over'])
  })

  it('says a change went through when only the read after it failed', async () => {
    show({ mode: 'confined', mark: 'carried', version: 1 })
    vi.mocked(api.carrySet).mockResolvedValueOnce({ run_id: 'run_1', root_run_id: 'run_1', mark: 'taken_over', version: 2 })
    vi.mocked(api.runGet).mockRejectedValueOnce(new TypeError('Failed to fetch'))
    fireEvent.click(screen.getByRole('button', { name: 'Take over' }))
    await waitFor(() => expect(screen.getByRole('alert').textContent).toBe('Take over went through, but reading this session again failed: Failed to fetch'))
    expect(screen.getByRole('status').textContent).toBe('Not known until this session is read again')
  })

  it('keeps a conflict\'s words after it shows the tree as another device left it', async () => {
    show({ mode: 'confined', mark: 'carried', version: 1 })
    const conflict = 'assistant.carry.set: changed on another device: it is now ask me first on this one'
    vi.mocked(api.carrySet).mockRejectedValueOnce(new ApiError(409, conflict, -32003))
    vi.mocked(api.runGet).mockResolvedValueOnce(run({ id: 'run_1', member_id: alice.id, carry: { mode: 'confined', mark: 'ask_first', version: 2 } }))
    fireEvent.click(screen.getByRole('button', { name: 'Take over' }))
    await waitFor(() => expect(line()).toBe('Your Assistant asks you first on this one'))
    expect(screen.getByRole('alert').textContent).toBe(`Could not take over: ${conflict}`)
  })

  it('draws nothing for another member\'s session or without a carried state', () => {
    show({ mode: 'confined', mark: 'carried', version: 1 }, bob.id)
    expect(document.body.textContent).toBe('')
    cleanup()
    show(undefined)
    expect(document.body.textContent).toBe('')
  })
})
