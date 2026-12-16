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

const buttons = () => screen.queryAllByRole('button').map((b) => b.textContent)

afterEach(() => {
  cleanup()
  vi.clearAllMocks()
})

describe('WorkStrip', () => {
  it('says a confined carried session answers and cannot merge, with its buttons', () => {
    show({ mode: 'confined', mark: 'carried', version: 1, liftable: true })
    screen.getByText('Carried by your Assistant: answers routine questions and one-time permissions · cannot merge')
    expect(buttons()).toEqual(['Ask me first on this one', 'Take over', 'Let this one merge'])
  })

  it('says a fallback session answers only with its own default, and why', () => {
    show({ mode: 'fallback', reason: 'a repository uses Git LFS', mark: 'carried', version: 2 })
    screen.getByText("Carried by your Assistant: answers only with this session's own default · cannot merge · a repository uses Git LFS")
    expect(buttons()).toEqual(['Ask me first on this one', 'Take over'])
  })

  it('says a lifted session may merge', () => {
    show({ mode: 'confined', mark: 'carried', version: 1, lifted_at: '2026-12-15T09:00:00Z' })
    screen.getByText('Carried by your Assistant · may merge')
    expect(buttons()).toEqual(['Ask me first on this one', 'Take over'])
  })

  it('says a carried session\'s Assistant is paused, and keeps its buttons', () => {
    show({ mode: 'confined', mark: 'carried', version: 1, paused: true, lifted_at: '2026-12-15T09:00:00Z' })
    screen.getByText('Carried, but your Assistant is paused')
    expect(buttons()).toEqual(['Ask me first on this one', 'Take over'])
    cleanup()
    show({ mode: 'confined', mark: 'ask_first', version: 1, paused: true })
    screen.getByText('Your Assistant asks you first on this one')
  })

  it('counts the tree\'s subsessions on any line', () => {
    show({ mode: 'confined', mark: 'carried', version: 1, subsessions: 1 })
    screen.getByText('Carried by your Assistant: answers routine questions and one-time permissions · cannot merge · with 1 subsession')
    cleanup()
    show({ mode: 'off', mark: 'taken_over', version: 1, subsessions: 3 })
    screen.getByText('You took this over. Your Assistant does nothing here. · with 3 subsessions')
  })

  it('says an ask-first session asks first, and lets it answer again', async () => {
    show({ mode: 'confined', mark: 'ask_first', version: 3 })
    screen.getByText('Your Assistant asks you first on this one')
    expect(buttons()).toEqual(['Let it answer', 'Take over'])
    vi.mocked(api.carrySet).mockResolvedValueOnce({ run_id: 'run_1', root_run_id: 'run_1', mark: 'carried', version: 4 })
    vi.mocked(api.runGet).mockResolvedValueOnce(run({ id: 'run_1', member_id: alice.id, carry: { mode: 'confined', mark: 'carried', version: 4 } }))
    fireEvent.click(screen.getByRole('button', { name: 'Let it answer' }))
    expect(api.carrySet).toHaveBeenCalledWith('run_1', 'carried', 3)
    await screen.findByText('Carried by your Assistant: answers routine questions and one-time permissions · cannot merge')
  })

  it('says a taken-over session is the person\'s, and carries it again', () => {
    show({ mode: 'off', mark: 'taken_over', version: 2 })
    screen.getByText('You took this over. Your Assistant does nothing here.')
    expect(buttons()).toEqual(['Carry it again'])
    vi.mocked(api.carrySet).mockReturnValueOnce(new Promise(() => {}))
    fireEvent.click(screen.getByRole('button', { name: 'Carry it again' }))
    expect(api.carrySet).toHaveBeenCalledWith('run_1', 'carried', 2)
  })

  it('offers to carry a session started before setup', () => {
    show({ mode: 'off', version: 0, pre_setup: true })
    screen.getByText('Not carried: started before you set up your Assistant')
    expect(buttons()).toEqual(['Carry this one'])
    vi.mocked(api.carryAdopt).mockReturnValueOnce(new Promise(() => {}))
    fireEvent.click(screen.getByRole('button', { name: 'Carry this one' }))
    expect(api.carryAdopt).toHaveBeenCalledWith(['run_1'])
  })

  it('shows a refusal as the server says it', async () => {
    show({ mode: 'confined', mark: 'carried', version: 1 })
    const refusal = 'assistant.carry.set: carrying is not switched on on this server (assistant-carry-answers)'
    vi.mocked(api.carrySet).mockRejectedValueOnce(new ApiError(200, refusal, -32004))
    fireEvent.click(screen.getByRole('button', { name: 'Take over' }))
    await waitFor(() => expect(screen.getByRole('alert').textContent).toBe(refusal))
    expect(api.runGet).not.toHaveBeenCalled()
  })

  it('keeps a conflict\'s words after it shows the tree as another device left it', async () => {
    show({ mode: 'confined', mark: 'carried', version: 1 })
    const conflict = 'assistant.carry.set: changed on another device: it is now ask me first on this one'
    vi.mocked(api.carrySet).mockRejectedValueOnce(new ApiError(409, conflict, -32003))
    vi.mocked(api.runGet).mockResolvedValueOnce(run({ id: 'run_1', member_id: alice.id, carry: { mode: 'confined', mark: 'ask_first', version: 2 } }))
    fireEvent.click(screen.getByRole('button', { name: 'Take over' }))
    await screen.findByText('Your Assistant asks you first on this one')
    expect(screen.getByRole('alert').textContent).toBe(conflict)
  })

  it('draws nothing for another member\'s session or without a carried state', () => {
    show({ mode: 'confined', mark: 'carried', version: 1 }, bob.id)
    expect(document.body.textContent).toBe('')
    cleanup()
    show(undefined)
    expect(document.body.textContent).toBe('')
  })
})
