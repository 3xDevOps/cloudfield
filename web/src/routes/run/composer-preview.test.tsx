import { act, cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react'
import { useRef } from 'react'
import { choiceKey, destination, saveChoice } from '@/components/dictation/choice'
import { startLive } from '@/components/dictation/live'
import { api } from '@/lib/api'
import { Composer } from './composer'
import { beginDraftRequest, composerDraft, saveComposerDraft } from './composer-state'
import { TypingSignal, useSharingDrafts } from './typing-signal'
import { useStore } from '@/store'
import { state } from '@/test/acp-stream'
import { alice, bob, run, runRecords, serverInfo, workspace } from '@/test/fixtures'

vi.mock('@/components/dictation/capture', () => ({
  startCapture: async () => ({ rate: 48000, level: () => 0, stop: async () => {}, cancel: vi.fn() }),
}))
vi.mock('@/components/dictation/live', () => ({ startLive: vi.fn() }))

const id = 'run_1'
const scope = destination('alice@one', 'one', alice.id)!

function Field({ localControl }: { localControl?: boolean }) {
  const current = useStore((s) => s.runs[id]!)
  const textarea = useRef<HTMLTextAreaElement>(null)
  useSharingDrafts(id)
  return <Composer run={current} agent={{ localControl } as never} room={{} as never} textarea={textarea} onFocusChange={() => {}} onEscape={() => {}} />
}

afterEach(() => {
  cleanup()
  saveComposerDraft(id, { body: '', images: [], selectionQuestion: undefined, uploadError: undefined })
  localStorage.removeItem(choiceKey(scope))
  vi.restoreAllMocks()
})

describe.each([{ mode: 'tui', acp: false }, { mode: 'acp', acp: true }] as const)('$mode composer preview', (kind) => {
  async function record(localControl?: boolean) {
    const caps = { gateway: 'local', dictation_binding: true, methods: ['*'], ws: [] }
    const typing = vi.spyOn(api, 'presenceTyping').mockResolvedValue(undefined)
    const live = vi.mocked(startLive).mockReset()
    let finish!: (words: string) => void
    const result = new Promise<string>((resolve) => { finish = resolve })
    live.mockReturnValue({ confirmed: 'first', finish: () => result, cancel: vi.fn() })
    saveChoice(scope, { provider: 'deepgram', terms: 2 })
    useStore.setState({
      identityKey: 'alice@one', hydrated: true, connection: 'live', streamDead: false,
      hydrationError: null, staleSince: null, unreachable: null, presence: [],
      capabilities: caps, dictationReady: { identity: 'alice@one', server: 'one', member: alice.id, caps },
      info: { ...serverInfo, member: alice, dictation_server_id: 'one', dictation_terms_version: 2, features: ['dictation.deepgram.versioned', 'draft-previews'] },
      workspaces: { [workspace.id]: workspace }, activeWorkspace: workspace.id,
      members: { [alice.id]: alice }, runs: runRecords(run({ ...kind, controller_member_id: alice.id })), acpSessions: {},
    })
    if (kind.acp) useStore.getState().acpStream(id, 'live')
    const view = render(<><TypingSignal runID={id} /><Field localControl={localControl} /><Field /></>)
    const [box, sibling] = screen.getAllByLabelText('Message the agent') as HTMLTextAreaElement[]
    fireEvent.click(screen.getAllByRole('button', { name: 'Dictate', pressed: false })[0]!)
    await waitFor(() => expect(live).toHaveBeenCalledOnce())
    const callbacks = live.mock.calls[0]![0]
    act(() => callbacks.onText('first second'))
    expect(box!.value).toBe('first second')
    expect(sibling!.value).toBe('')
    expect(composerDraft(id).body).toBe('')
    act(() => useStore.setState({ presence: [{ member_id: bob.id, watching: [id], state: 'watching', last_seen: serverInfo.time }] }))
    expect(typing).not.toHaveBeenCalled()
    return { view, box: box!, callbacks, typing, finish, sibling: sibling! }
  }

  it.each([[undefined, 'one'], ['one', undefined], ['one', 'two']] as const)(
    'restores the local selection when the server changes from %s to %s', async (from, to) => {
      const info = { ...serverInfo, member: alice, features: ['dictation', 'dictation.live'] }
      useStore.setState({
        identityKey: 'alice@one', hydrated: true, connection: 'live', streamDead: false,
        hydrationError: null, staleSince: null, unreachable: null, presence: [],
        capabilities: { gateway: 'local', methods: ['*'], ws: [] }, dictationReady: null,
        info: { ...info, dictation_server_id: from },
        workspaces: { [workspace.id]: workspace }, activeWorkspace: workspace.id,
        members: { [alice.id]: alice }, runs: runRecords(run({ ...kind, controller_member_id: alice.id })),
      })
      if (kind.acp) useStore.getState().acpStream(id, 'live')
      const live = vi.mocked(startLive).mockReset()
      const cancel = vi.fn()
      live.mockReturnValue({ confirmed: 'first', finish: async () => 'unused', cancel })
      saveComposerDraft(id, { body: 'fix the bug' })
      render(<Field />)
      const box = screen.getByLabelText('Message the agent') as HTMLTextAreaElement
      box.setSelectionRange(4, 7)
      fireEvent.click(screen.getByRole('button', { name: 'Dictate', pressed: false }))
      await waitFor(() => expect(live).toHaveBeenCalledOnce())
      const callbacks = live.mock.calls[0]![0]
      act(() => callbacks.onText('first second'))
      expect(box.value).toBe('fix first second bug')
      act(() => useStore.setState({ info: { ...info, dictation_server_id: to } }))
      expect(cancel).toHaveBeenCalledOnce()
      act(() => callbacks.onText('late'))
      expect(composerDraft(id).body).toBe('fix the bug')
      await waitFor(() => expect([box.value, box.selectionStart, box.selectionEnd]).toEqual(['fix the bug', 4, 7]))
    },
  )

  it('shares the finished text after stop', async () => {
    const { finish, typing, sibling } = await record()
    fireEvent.click(screen.getByRole('button', { name: 'Dictate', pressed: true }))
    expect(composerDraft(id).body).toBe('')
    await act(async () => finish('finished'))
    expect(sibling.value).toBe('finished')
    await waitFor(() => expect(typing).toHaveBeenCalledWith(id, { text: 'finished' }))
    expect(typing).toHaveBeenCalledOnce()
  })

  it('keeps the preview local across attachment and question updates', async () => {
    const { box, sibling, finish, callbacks, typing } = await record()
    const image = { id: 1, file: new File([], 'one.png', { type: 'image/png' }) }
    const uploaded = { ...image, path: 'one.png' }
    const selectionQuestion = { text: 'selection', body: 'question' }
    const update = (change: () => void) => {
      act(() => { change() })
      expect(box.value).toBe('first second')
      expect(sibling.value).toBe('')
      expect(composerDraft(id).body).toBe('')
      expect(typing).not.toHaveBeenCalled()
      expect(screen.getByRole('button', { name: 'Dictate', pressed: true })).toBeTruthy()
    }
    let upload!: ReturnType<typeof beginDraftRequest>
    update(() => { upload = beginDraftRequest(id, 'uploading', { images: [image] }) })
    update(() => upload.settle({ images: [uploaded] }))
    update(() => saveComposerDraft(id, { mentions: [] }))
    update(() => saveComposerDraft(id, { images: [] }))
    update(() => saveComposerDraft(id, { images: [uploaded], uploadError: 'partial' }))
    update(() => saveComposerDraft(id, { selectionQuestion }))
    act(() => callbacks.onText('more words'))
    expect(box.value).toBe('more words')
    expect(sibling.value).toBe('')
    expect(typing).not.toHaveBeenCalled()
    fireEvent.click(screen.getByRole('button', { name: 'Dictate', pressed: true }))
    const latest = composerDraft(id)
    await act(async () => finish('finished'))
    expect(composerDraft(id)).toEqual({ ...latest, body: 'finished' })
    expect(sibling.value).toBe('finished')
  })

  it('retires a pending finish across edits in a single render', async () => {
    const { finish, box, callbacks } = await record()
    fireEvent.click(screen.getByRole('button', { name: 'Dictate', pressed: true }))
    act(() => {
      saveComposerDraft(id, { body: 'edited' })
      saveComposerDraft(id, { body: '' })
      callbacks.onText('late')
    })
    await act(async () => finish('late'))
    expect(box.value).toBe('')
    expect(composerDraft(id).body).toBe('')
  })

  it('keeps a cleared sibling draft after a pending finish', async () => {
    const { finish, sibling, box, callbacks } = await record()
    fireEvent.click(screen.getByRole('button', { name: 'Dictate', pressed: true }))
    fireEvent.change(sibling, { target: { value: 'edited' } })
    fireEvent.change(sibling, { target: { value: '' } })
    act(() => callbacks.onText('late'))
    await act(async () => finish('late'))
    expect(box.value).toBe('')
    expect(composerDraft(id).body).toBe('')
  })

  it('clears a cancelled preview and ignores late words', async () => {
    const { callbacks, typing } = await record()
    fireEvent.click(screen.getByRole('button', { name: 'Cancel dictation' }))
    act(() => callbacks.onText('late'))
    expect(composerDraft(id).body).toBe('')
    expect(typing).not.toHaveBeenCalled()
  })

  it('keeps a sibling edit across a pending finish', async () => {
    const { finish, sibling } = await record()
    fireEvent.click(screen.getByRole('button', { name: 'Dictate', pressed: true }))
    fireEvent.change(sibling, { target: { value: 'edited' } })
    await act(async () => finish('late'))
    expect(composerDraft(id).body).toBe('edited')
  })

  if (kind.acp) it('discards the preview when a request replaces the message box', async () => {
    const { box, callbacks, typing } = await record(true)
    const request = {
      id: 'req_1', kind: 'permission' as const, title: 'Read file', tool_call_id: 'tool_1', status: 'pending' as const,
      options: [{ id: 'reject', name: 'Reject', kind: 'reject_once' }],
    }
    act(() => useStore.getState().acpAck(id, {
      ok: true, seq: 0, replay: 0, epoch: 0, live: true, has_control: true, control_generation: 4,
      state: state({ turn_in_flight: true, pending: [request] }),
    }))
    await waitFor(() => expect(box.isConnected).toBe(false))
    act(() => callbacks.onText('late'))
    expect(composerDraft(id).body).toBe('')
    expect(typing).not.toHaveBeenCalled()
  })

  it('keeps only confirmed words on interruption', async () => {
    const { callbacks, sibling } = await record()
    act(() => callbacks.onFail(new Error('Interrupted'), 'first'))
    expect(sibling.value).toBe('first')
    expect(composerDraft(id).body).toBe('first')
  })

  it('keeps recording after blur but discards an unfinished result when the box closes', async () => {
    const { box, finish, view, typing } = await record()
    fireEvent.blur(box)
    expect(box.value).toBe('first second')
    fireEvent.click(screen.getByRole('button', { name: 'Dictate', pressed: true }))
    view.unmount()
    await act(async () => finish('finished'))
    expect(composerDraft(id).body).toBe('')
    expect(typing).not.toHaveBeenCalled()
  })

  it('ignores updates after unmount', async () => {
    const { view, callbacks, typing } = await record()
    view.unmount()
    act(() => callbacks.onText('late'))
    expect(composerDraft(id).body).toBe('')
    expect(typing).not.toHaveBeenCalled()
  })
})
