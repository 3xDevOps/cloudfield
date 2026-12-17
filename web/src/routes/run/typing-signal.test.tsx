import { act, cleanup, render, screen } from '@testing-library/react'
import { api } from '@/lib/api'
import { saveComposerDraft, sentDraft } from '@/routes/run/composer-state'
import { TypingSignal, useSharingDrafts } from '@/routes/run/typing-signal'
import { useStore } from '@/store'
import { typingTtlMs } from '@/store/typing'
import { alice, bob, run, runRecords, serverInfo, vera, workspace } from '@/test/fixtures'

const runID = 'run_1'

function watching(...ids: string[]) {
  return ids.map((member_id) => ({ member_id, watching: [runID], state: 'watching' as const, last_seen: serverInfo.time }))
}

function Field() {
  const sharing = useSharingDrafts(runID)
  return sharing ? <span>Shared</span> : null
}

function Session({ fields = 1 }: { fields?: number }) {
  return <><TypingSignal runID={runID} />{fields > 0 && <Field />}{fields > 1 && <Field />}</>
}

function edit(body: string) {
  act(() => saveComposerDraft(runID, { body }))
}

beforeEach(() => {
  vi.useFakeTimers()
  vi.spyOn(api, 'presenceTyping').mockResolvedValue(undefined)
  useStore.setState({
    info: { ...serverInfo, features: ['draft-previews'] },
    capabilities: { gateway: 'remote', methods: ['*'], ws: ['events', 'attach'] },
    connection: 'live', hydrated: true, unreachable: null,
    workspaces: { [workspace.id]: workspace },
    runs: runRecords(run({ controller_member_id: alice.id })),
    presence: watching(alice.id, bob.id),
  })
})

afterEach(async () => {
  cleanup()
  await vi.advanceTimersByTimeAsync(0)
  saveComposerDraft(runID, { ...sentDraft, busy: undefined })
  vi.restoreAllMocks()
  vi.useRealTimers()
})

it('sends one leading and one final draft across tiles; only the last field leaving stops it', async () => {
  const view = render(<Session fields={2} />)
  edit('a')
  edit('ab')
  edit('abc')
  expect(vi.mocked(api.presenceTyping).mock.calls).toEqual([[runID, { text: 'a' }]])
  await vi.advanceTimersByTimeAsync(200)
  view.rerender(<Session />)
  expect(vi.mocked(api.presenceTyping).mock.calls).toEqual([[runID, { text: 'a' }], [runID, { text: 'abc' }]])
  view.rerender(<Session fields={0} />)
  expect(api.presenceTyping).toHaveBeenLastCalledWith(runID, { stopped: true })
  await vi.advanceTimersByTimeAsync(typingTtlMs)
  expect(api.presenceTyping).toHaveBeenCalledTimes(3)
})

it('does not restore a stale preview after leaving and reopening the session', () => {
  const view = render(<Session />)
  const { noteTyping } = useStore.getState()
  act(() => {
    noteTyping(runID, bob.id, Date.now(), 'pending')
    noteTyping('other', bob.id, Date.now(), 'still here')
  })
  view.unmount()
  render(<Session />)
  expect(useStore.getState().typing[runID]).toBeUndefined()
  expect(useStore.getState().typing.other?.[bob.id]?.text).toBe('still here')
})

it('serializes a stop behind a slow preview and discards the unsent edit', async () => {
  const first = Promise.withResolvers<undefined>()
  vi.mocked(api.presenceTyping).mockReturnValueOnce(first.promise)
  render(<Session />)
  edit('first')
  edit('discard')
  await vi.advanceTimersByTimeAsync(500)
  edit('')
  expect(api.presenceTyping).toHaveBeenCalledTimes(1)
  first.resolve(undefined)
  await vi.advanceTimersByTimeAsync(500)
  expect(vi.mocked(api.presenceTyping).mock.calls).toEqual([[runID, { text: 'first' }], [runID, { stopped: true }]])
})

it('shares an existing draft on join and renewal, never as new typing', async () => {
  useStore.setState({ presence: watching(alice.id) })
  const view = render(<Session />)
  edit('waiting')
  expect(screen.queryByText('Shared')).toBeNull()
  expect(api.presenceTyping).not.toHaveBeenCalled()
  act(() => useStore.getState().setPresence(watching(alice.id, bob.id)))
  expect(screen.queryByText('Shared')).not.toBeNull()
  const resting = [runID, { text: 'waiting', idle: true }]
  expect(api.presenceTyping).toHaveBeenLastCalledWith(...resting)
  await vi.advanceTimersByTimeAsync(500)
  act(() => useStore.getState().setPresence(watching(alice.id, bob.id, vera.id)))
  expect(api.presenceTyping).toHaveBeenCalledTimes(2)
  await vi.advanceTimersByTimeAsync(typingTtlMs / 3)
  expect(vi.mocked(api.presenceTyping).mock.calls).toEqual([resting, resting, resting])
  view.unmount()
  expect(api.presenceTyping).toHaveBeenLastCalledWith(runID, { stopped: true })
})

it('publishes only the prompt body and stops for private questions, oversize text and sends', async () => {
  saveComposerDraft(runID, { images: [{ file: new File([], 'secret'), path: '/private/path', id: 1 }], body: 'restored' })
  render(<Session />)
  expect(api.presenceTyping).toHaveBeenLastCalledWith(runID, { text: 'restored', idle: true })
  edit('  /btw\nprivate')
  edit('/btw')
  edit('/bt')
  edit('é'.repeat(32_769))
  await vi.advanceTimersByTimeAsync(typingTtlMs)
  expect(vi.mocked(api.presenceTyping).mock.calls).toEqual([[runID, { text: 'restored', idle: true }], [runID, { stopped: true }]])
  const body = 'é'.repeat(32_768)
  edit(body)
  expect(api.presenceTyping).toHaveBeenLastCalledWith(runID, { text: body })
  act(() => saveComposerDraft(runID, { busy: 1 }))
  await vi.advanceTimersByTimeAsync(0)
  expect(api.presenceTyping).toHaveBeenLastCalledWith(runID, { stopped: true })
})

it('never shares without permission or a capable gateway, including on access loss', async () => {
  useStore.setState({ capabilities: { gateway: 'remote', methods: [], ws: [] } })
  render(<Session />)
  edit('not shared')
  expect(api.presenceTyping).not.toHaveBeenCalled()
  act(() => useStore.setState({ capabilities: { gateway: 'remote', methods: ['presence.typing'], ws: [] } }))
  expect(api.presenceTyping).toHaveBeenLastCalledWith(runID, { text: 'not shared', idle: true })
  act(() => useStore.getState().upsertWorkspace({ ...workspace, role: 'viewer' }))
  edit('private')
  await vi.advanceTimersByTimeAsync(typingTtlMs)
  expect(screen.queryByText('Shared')).toBeNull()
  expect(api.presenceTyping).toHaveBeenCalledTimes(2)
  expect(api.presenceTyping).toHaveBeenLastCalledWith(runID, { stopped: true })
})

it('sends legacy names only on edits without the server feature', async () => {
  useStore.setState({ info: serverInfo })
  saveComposerDraft(runID, { body: 'old' })
  render(<Session />)
  expect(screen.queryByText('Shared')).toBeNull()
  expect(api.presenceTyping).not.toHaveBeenCalled()
  edit('new')
  await vi.advanceTimersByTimeAsync(typingTtlMs)
  expect(vi.mocked(api.presenceTyping).mock.calls).toEqual([[runID, {}]])
})
