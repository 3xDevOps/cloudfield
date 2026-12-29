import { act, cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react'
import { useRef } from 'react'
import { choiceKey, destination, saveChoice } from '@/components/dictation/choice'
import { startLive } from '@/components/dictation/live'
import { Composer } from './composer'
import { composerDraft, saveComposerDraft } from './composer-state'
import { useStore } from '@/store'
import { alice, roomMessage, run, runRecords, serverInfo, workspace } from '@/test/fixtures'

vi.mock('@/components/dictation/capture', () => ({
  startCapture: async () => ({ rate: 48000, level: () => 0, stop: async () => {}, cancel: vi.fn() }),
}))
vi.mock('@/components/dictation/live', () => ({ startLive: vi.fn() }))

const id = 'run_1'
const scope = destination('alice@one', 'one', alice.id)!

function Field() {
  const current = useStore((s) => s.runs[id]!)
  const textarea = useRef<HTMLTextAreaElement>(null)
  return <Composer run={current} agent={{} as never} room={{} as never} textarea={textarea} onFocusChange={() => {}} onEscape={() => {}} />
}

afterEach(() => {
  cleanup()
  saveComposerDraft(id, { body: '', images: [], selectionQuestion: undefined, uploadError: undefined })
  localStorage.removeItem(choiceKey(scope))
  vi.restoreAllMocks()
})

describe.each([{ mode: 'tui', acp: false }, { mode: 'acp', acp: true }] as const)('$mode composer tools', (kind) => {
  it('restores the tools after cancelling a pending result', async () => {
    const caps = { gateway: 'local', dictation_binding: true, methods: ['*'], ws: [] }
    const live = vi.mocked(startLive).mockReset()
    let finish!: (words: string) => void
    const result = new Promise<string>((resolve) => { finish = resolve })
    const pending = vi.fn(() => result)
    live.mockReturnValue({ confirmed: 'first', finish: pending, cancel: vi.fn() })
    saveChoice(scope, { provider: 'deepgram', terms: 2 })
    useStore.setState({
      identityKey: 'alice@one', hydrated: true, connection: 'live', streamDead: false,
      hydrationError: null, staleSince: null, unreachable: null, presence: [],
      capabilities: caps, dictationReady: { identity: 'alice@one', server: 'one', member: alice.id, caps },
      info: { ...serverInfo, member: alice, dictation_server_id: 'one', dictation_terms_version: 2, features: ['dictation.deepgram.versioned', 'draft-previews'] },
      workspaces: { [workspace.id]: workspace }, activeWorkspace: workspace.id,
      roomMessages: { [id]: [roomMessage({ run_id: id, kind: 'steer_request', actor_id: alice.id, body: 'Earlier' })] },
      members: { [alice.id]: alice }, runs: runRecords(run({ ...kind, controller_member_id: alice.id })),
    })
    if (kind.acp) useStore.getState().acpStream(id, 'live')
    render(<Field />)
    const trigger = screen.getByRole('button', { name: 'Insert a template' })
    const box = screen.getByLabelText('Message the agent') as HTMLTextAreaElement
    fireEvent.click(screen.getByRole('button', { name: 'Dictate', pressed: false }))
    expect(trigger.getAttribute('aria-disabled')).toBe('true')
    fireEvent.click(trigger)
    expect(screen.queryByRole('dialog')).toBeNull()
    await waitFor(() => expect(live).toHaveBeenCalledOnce())
    fireEvent.keyDown(box, { key: 'ArrowUp' })
    expect(composerDraft(id).body).toBe('')
    act(() => live.mock.calls[0]![0].onText('first second'))
    expect(box.value).toBe('first second')
    fireEvent.click(screen.getByRole('button', { name: 'Dictate', pressed: true }))
    await waitFor(() => expect(pending).toHaveBeenCalledOnce())
    expect(trigger.getAttribute('aria-disabled')).toBe('true')
    fireEvent.click(screen.getByRole('button', { name: 'Cancel dictation' }))
    await act(async () => finish('finished'))
    expect(trigger.getAttribute('aria-disabled')).not.toBe('true')
    expect(box.value).toBe('')
    if (kind.acp) {
      fireEvent.keyDown(box, { key: 'ArrowUp' })
      expect(box.value).toBe('Earlier')
    }
  })
})
