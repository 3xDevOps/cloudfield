import { act, fireEvent, render, renderHook, screen, waitFor } from '@testing-library/react'
import { autoUpdate, restartHold, safeToRestart } from '@/components/auto-update'
import { useWordDrafts } from '@/components/focus/decision'
import { handLaunchImages, takeLaunchImages } from '@/components/launch/launch-images'
import { UpdateChecks } from '@/components/update-checks'
import { UpdateGate } from '@/components/update-gate'
import { api, ApiError } from '@/lib/api'
import type { UpdateStatus } from '@/lib/types'
import { patchReview } from '@/routes/diff/review'
import { saveComposerDraft } from '@/routes/run/composer-state'
import { useSendLaunchImages } from '@/routes/run/launch-images'
import { useRunRoom } from '@/routes/run/room'
import { EntryEditor } from '@/routes/settings/memory-document'
import { useStore } from '@/store'
import type { AcpSession } from '@/store/sessions'
import { applyClientUpdate, restartClient } from '@/store/updates'
import { fakeApi, roomMessage, run, runRecords, updateStatus } from '@/test/fixtures'
import { caps, seed } from '@/test/update-banner-harness'

vi.mock('@/lib/api', async (importOriginal) => {
  const { fakeApi } = await import('@/test/fixtures')
  return { ...await importOriginal<typeof import('@/lib/api')>(), api: fakeApi() }
})

const image = { id: 1, file: new File(['png'], 'a.png', { type: 'image/png' }) }
const installed = { updated: ['/x/cloudfield'], version: 'v1.3.0', restarting: true, rebuilding: true }
const offer: Partial<UpdateStatus> = { client_update_required: true, target_version: 'v1.3.0', auto_apply: true }

function type(selector: string, text: string) {
  const field = document.querySelector<HTMLInputElement | HTMLTextAreaElement>(selector)!
  field.value = text
  field.dispatchEvent(new Event('input', { bubbles: true }))
}

beforeEach(() => {
  sessionStorage.setItem('cloudfield.tab', 'mine')
  seed({ capabilities: caps({ local: ['update.check', 'update.apply'] }) })
  useStore.setState({ clientApply: { name: 'done', result: installed }, clientBuild: { phase: 'done' } })
  document.body.innerHTML = '<input id="filled" value="filled in"><input id="search" type="search"><textarea></textarea>'
})

// Every case of "is it safe to restart now?" is a row. `start` makes the case; `finish`, where the case can end, ends it.
const rows: { name: string; safe: boolean; start: () => unknown; finish?: () => unknown }[] = [
  { name: 'nothing left to do', safe: true, start: () => {} },
  { name: 'text typed in a session', safe: false, start: () => saveComposerDraft('run_1', { body: 'hi' }), finish: () => saveComposerDraft('run_1', { body: '' }) },
  { name: 'a side question about selected text', safe: false, start: () => saveComposerDraft('run_1', { selectionQuestion: { text: 'tests', body: 'Which?' } }), finish: () => saveComposerDraft('run_1', { selectionQuestion: undefined }) },
  { name: 'a file on a session message', safe: false, start: () => saveComposerDraft('run_1', { images: [image] }), finish: () => saveComposerDraft('run_1', { images: [] }) },
  { name: 'a session send in flight', safe: false, start: () => saveComposerDraft('run_1', { busy: 1 }), finish: () => saveComposerDraft('run_1', { busy: undefined }) },
  { name: 'a session upload in flight', safe: false, start: () => saveComposerDraft('run_1', { uploading: 1 }), finish: () => saveComposerDraft('run_1', { uploading: undefined }) },
  { name: 'Assistant text', safe: false, start: () => useStore.setState({ assistantDraft: 'hi' }), finish: () => useStore.setState({ assistantDraft: '' }) },
  { name: 'an Assistant send in flight', safe: false, start: () => useStore.setState({ assistantSending: true }), finish: () => useStore.setState({ assistantSending: false }) },
  { name: 'a decision reply', safe: false, start: () => useWordDrafts.setState({ q: { text: 'hi', version: 1, pictures: '' } }), finish: () => useWordDrafts.setState({}, true) },
  { name: 'an unsaved file edit', safe: false, start: () => useStore.setState({ drafts: { f: { content: 'b', baseContent: 'a' } } as never }), finish: () => useStore.setState({ drafts: {} }) },
  { name: 'a pinned comment', safe: false, start: () => patchReview('run_1', { comments: [{ id: 'c', path: 'a.go', scope: '', lines: [], body: 'why' }] }), finish: () => patchReview('run_1', { comments: [] }) },
  { name: 'a session note', safe: false, start: () => useStore.getState().setNoteDraft('run_1', 'hi'), finish: () => useStore.getState().setNoteDraft('run_1', '') },
  { name: 'a New session image waiting for its session', safe: false, start: () => handLaunchImages('run_1', [image.file]), finish: () => takeLaunchImages('run_1') },
  { name: 'text typed in any other field', safe: false, start: () => type('textarea', 'hi'), finish: () => type('textarea', '') },
  { name: 'a search', safe: true, start: () => type('#search', 'find') },
  { name: 'an open dialog', safe: false, start: () => document.body.insertAdjacentHTML('beforeend', '<div role="dialog" data-state="open"></div>'), finish: () => document.querySelector('[role=dialog]')!.remove() },
  (() => {
    const upload = Promise.withResolvers<{ path: string }>()
    return {
      name: 'a New session image still uploading',
      safe: false,
      start: () => {
        vi.mocked(api.uploadTerminalImage).mockReturnValueOnce(upload.promise as never)
        vi.mocked(api.runInject).mockResolvedValueOnce({ message: roomMessage({ kind: 'steer_request', state: 'sent' }) })
        handLaunchImages('run_1', [image.file])
        useStore.setState({ acpSessions: { run_1: { stream: 'live', starting: false, turns: [{ turn: 1, items: [], closed: false }], state: {} } as unknown as AcpSession } })
        renderHook(() => useSendLaunchImages(Object.values(runRecords(run({ id: 'run_1', mode: 'acp', acp: true })))[0]!)).unmount()
      },
      finish: () => upload.resolve({ path: '/tmp/a.png' }),
    }
  })(),
  (() => {
    const post = Promise.withResolvers<{ message: ReturnType<typeof roomMessage> }>()
    return {
      name: 'a session note on its way',
      safe: false,
      start: () => {
        const room = renderHook(() => useRunRoom(run(), undefined, fakeApi({ runRoomPost: vi.fn(() => post.promise) })))
        act(() => void room.result.current.note('hi'))
        room.unmount()
      },
      finish: () => post.resolve({ message: roomMessage({ kind: 'comment', body: 'hi' }) }),
    }
  })(),
  { name: 'the server gone mid-update', safe: false, start: () => useStore.setState({ clientApply: { name: 'failed', detail: 'dial: timeout', version: 'v1.3.0' } }) },
  { name: 'the app still building', safe: false, start: () => useStore.setState({ clientBuild: { phase: 'packaging' } }), finish: () => useStore.setState({ clientBuild: { phase: 'done' } }) },
  { name: 'a build nothing is known of yet', safe: false, start: () => useStore.setState({ clientBuild: null }) },
  { name: 'a build that failed, at its start or later', safe: false, start: () => useStore.setState({ clientBuild: { phase: 'error', error: 'no such account' } }) },
  { name: "another tab's update", safe: false, start: () => useStore.setState({ clientApply: { name: 'done', result: { ...installed, held_by: 'other' } } }) },
  {
    name: 'an apply that came just after another tab\'s',
    safe: false,
    start: async () => {
      const client = fakeApi({ localUpdateCheck: vi.fn(async () => updateStatus(offer)), localUpdateApply: vi.fn(async () => ({ ...installed, rebuilding: false, held_by: 'other' })) })
      void applyClientUpdate(useStore, client, { ...restartHold(), auto: true })
      await waitFor(() => expect(useStore.getState().restartHeld).toBe(true))
      expect(client.localUpdateRestart).not.toHaveBeenCalled()
      await restartClient(useStore, client)
    },
  },
  {
    name: 'unsent work in another tab, which the gateway knows of',
    safe: false,
    start: async () => {
      const answers = [{ restarting: false }]
      const client = fakeApi({ localUpdateCheck: vi.fn(async () => updateStatus(offer)), localUpdateApply: vi.fn(async () => ({ ...installed, rebuilding: false })), localUpdateRestart: vi.fn(async () => answers.shift() ?? {}) })
      void applyClientUpdate(useStore, client, { ...restartHold(), auto: true })
      await waitFor(() => expect(useStore.getState().othersUnsent).toBe(true))
      expect(client.localUpdateRestart).toHaveBeenCalledWith('mine')
      expect(useStore.getState()).toMatchObject({ restartHeld: true, gatewayRestarting: false })
    },
    finish: () => {},
  },
  { name: 'this tab reloaded while the server is away', safe: true, start: () => useStore.setState({ clientApply: { name: 'done', result: { ...installed, held_by: 'mine' } }, update: updateStatus({ server_error: 'dial: timeout' }) }) },
]

test.each(rows)('safe to restart with $name: $safe', async ({ safe, start, finish }) => {
  expect(safeToRestart()).toBe(true)
  await start()
  expect(safeToRestart()).toBe(safe)
  if (!finish) return
  await act(async () => finish())
  await waitFor(() => expect(safeToRestart()).toBe(true))
})

test('a Restart now that failed is not repeated over unsent text', async () => {
  useStore.setState({ clientApply: { name: 'idle' }, clientBuild: null })
  type('textarea', 'half a reply')
  const client = fakeApi({
    localUpdateCheck: vi.fn(async () => updateStatus(offer)),
    localUpdateApply: vi.fn(async () => ({ ...installed, rebuilding: false })),
    localUpdateRestart: vi.fn(async () => { throw new ApiError(500, 'gateway did not answer') }),
  })
  const done = applyClientUpdate(useStore, client, { ...restartHold(), auto: true })
  await waitFor(() => expect(useStore.getState().restartHeld).toBe(true))
  await restartClient(useStore, client)
  await done
  expect(client.localUpdateRestart).toHaveBeenCalledOnce()
  expect(useStore.getState().clientApply).toMatchObject({ name: 'failed', detail: 'gateway did not answer' })
}, 10_000)

test('a server that goes away before the install leaves the typed text on the page with the reason', async () => {
  useStore.setState({ clientApply: { name: 'idle' }, clientBuild: null })
  type('textarea', 'half a reply')
  const answers = [updateStatus(offer), updateStatus({ auto_apply: false, server_error: 'dial: timeout' })]
  const client = fakeApi({ localUpdateCheck: vi.fn(async () => answers.shift() ?? updateStatus({ server_error: 'dial: timeout' })) })
  useStore.setState({ updateRequired: { message: 'too old', client_version: 'v1.2.3', server_version: 'v1.3.0', min_client_version: 'v1.3.0' } as never })
  expect(useStore.getState().updateBehindShell).toBe(true)
  const done = autoUpdate(client)
  await waitFor(() => expect(useStore.getState().clientApply).toMatchObject({ name: 'failed', detail: 'dial: timeout' }))
  expect(useStore.getState().updateBehindShell).toBe(true)
  expect(client.localUpdateApply).not.toHaveBeenCalled()
  type('textarea', '')
  await done
  expect(useStore.getState().updateBehindShell).toBe(false)
}, 10_000)

test('a reloaded page finishes its own held update while the server is away', async () => {
  useStore.setState({ clientApply: { name: 'idle' }, clientBuild: null })
  const status = updateStatus({ server_error: 'dial: timeout', held_update: { version: 'v1.3.0', tab: 'mine', rebuilding: true } })
  const client = fakeApi({ localUpdateCheck: vi.fn(async () => status), localUpdateStatus: vi.fn(async () => ({ phase: 'done' as const })) })
  render(<UpdateChecks client={client} />)
  await waitFor(() => expect(client.localUpdateRestart).toHaveBeenCalledOnce(), { timeout: 5000 })
  expect(client.localUpdateApply).not.toHaveBeenCalled()
}, 10_000)

test('text in an open editor stays while another tab claims the update, installs it and holds the restart', async () => {
  useStore.setState({ clientApply: { name: 'idle' }, clientBuild: null })
  render(<EntryEditor initial="old" phone={false} onSave={vi.fn(async () => {})} onCancel={vi.fn()} />)
  const body = screen.getByLabelText<HTMLTextAreaElement>('Body')
  fireEvent.input(body, { target: { value: 'half an entry' } })
  const claimed = { client_update_required: true, target_version: 'v1.3.0', auto_blocked: 'already tried', installing: true }
  let answer: Partial<UpdateStatus> = offer
  const client = fakeApi({
    localUpdateCheck: vi.fn(async () => {
      const now = updateStatus(answer)
      if (answer === offer) answer = claimed
      return now
    }),
  })
  useStore.setState({ updateRequired: { message: 'too old', client_version: 'v1.2.3', server_version: 'v1.3.0', min_client_version: 'v1.3.0' } as never })
  void autoUpdate(client)
  await waitFor(() => expect(vi.mocked(client.localUpdateCheck).mock.calls.length).toBeGreaterThan(2), { timeout: 5000 })
  expect(useStore.getState().updateBehindShell).toBe(true)
  answer = { client_update_required: true, target_version: 'v1.3.0', auto_blocked: 'already tried', held_update: { version: 'v1.3.0', tab: 'other', rebuilding: false } }
  await waitFor(() => expect(useStore.getState().restartHeld).toBe(true), { timeout: 5000 })
  expect(useStore.getState().updateBehindShell).toBe(true)
  expect(body.value).toBe('half an entry')
  expect(client.localUpdateApply).not.toHaveBeenCalled()
  expect(client.localUpdateRestart).not.toHaveBeenCalled()
  await restartClient(useStore, client)
}, 15_000)

test("another gateway's install shows as under way, then as installed, and never as failed", async () => {
  useStore.setState({ clientApply: { name: 'idle' }, clientBuild: null })
  const gated = { client_update_required: true, target_version: 'v1.3.0' }
  let answer: () => UpdateStatus = () => updateStatus({ ...gated, installing: true })
  const client = fakeApi({ localUpdateCheck: vi.fn(async () => answer()) })
  const states: string[] = []
  const stop = useStore.subscribe((s) => states.push(s.clientApply.name))
  onTestFinished(stop)
  render(<UpdateGate client={client} />)
  const done = autoUpdate(client)
  expect(await screen.findByRole('heading', { name: 'Updating Cloudfield' })).toBeDefined()
  expect(screen.queryByText(/from a terminal/)).toBeNull()
  // One poll fails before the install ends.
  let polls = 0
  answer = () => {
    if (++polls === 1) throw new Error('gateway did not answer')
    return updateStatus({ ...gated, installed: 'v1.3.0' })
  }
  expect(await screen.findByText('Cloudfield v1.3.0 is installed.', {}, { timeout: 5000 })).toBeDefined()
  await done
  expect(states).not.toContain('failed')
  expect(client.localUpdateApply).not.toHaveBeenCalled()
}, 15_000)

test('the Android app can ask whether the page holds unsent work', () => {
  const ask = (window as unknown as { cloudfieldUnsent: () => boolean }).cloudfieldUnsent
  expect(ask()).toBe(false)
  act(() => saveComposerDraft('run_a', { body: 'half a thought' }))
  expect(ask()).toBe(true)
  act(() => saveComposerDraft('run_a', { body: '' }))
  expect(ask()).toBe(false)
})

test('a page with unsent work says so to the gateway until it is gone', async () => {
  useStore.setState({ clientApply: { name: 'idle' }, clientBuild: null, updateRequired: { message: 'too old', client_version: 'v1.2.3', server_version: 'v1.3.0', min_client_version: 'v1.3.0' } as never })
  type('textarea', 'half a task')
  const client = fakeApi({ localUpdateCheck: vi.fn(async () => updateStatus({ client_update_required: true })) })
  render(<UpdateChecks client={client} />)
  await waitFor(() => expect(client.localUpdateUnsent).toHaveBeenLastCalledWith('mine', true, expect.any(Number)))
  // A hold that shows up must not make the page take its word back.
  act(() => useStore.getState().setUpdate(updateStatus({ client_update_required: true, held_update: { version: 'v1.3.0', tab: 'other', rebuilding: false } })))
  expect(vi.mocked(client.localUpdateUnsent).mock.calls.every(([, unsent]) => unsent)).toBe(true)
  type('textarea', '')
  await waitFor(() => expect(client.localUpdateUnsent).toHaveBeenLastCalledWith('mine', false, expect.any(Number)), { timeout: 5000 })
  const seqs = vi.mocked(client.localUpdateUnsent).mock.calls.map(([, , seq]) => seq)
  expect(seqs).toEqual([...new Set(seqs)].sort((a, b) => a - b))
  await restartClient(useStore, client)
}, 10_000)

test('a gateway that goes away after another page\'s install is not a failure', async () => {
  useStore.setState({ clientApply: { name: 'idle' }, clientBuild: null, updateBehindShell: true })
  type('textarea', 'half a task')
  let gone = false
  const client = fakeApi({
    localUpdateCheck: vi.fn(async () => {
      if (gone) throw new TypeError('Failed to fetch')
      gone = true
      return updateStatus({ client_update_required: true, target_version: 'v1.3.0', installing: true })
    }),
  })
  await autoUpdate(client)
  expect(useStore.getState()).toMatchObject({ clientApply: { name: 'done' }, gatewayRestarting: true, updateBehindShell: true })
}, 10_000)

test("an apply refused because another tab's runs follows that one and is no failure", async () => {
  useStore.setState({ clientApply: { name: 'idle' }, clientBuild: null })
  // The first checks still offer the update: nothing shows the other install yet.
  const held = { client_update_required: true, target_version: 'v1.3.0', held_update: { version: 'v1.3.0', tab: 'other', rebuilding: false } }
  const answers = [updateStatus(offer), updateStatus(offer), updateStatus({ ...offer, auto_apply: false, installing: true })]
  let exited = false
  const client = fakeApi({
    localUpdateCheck: vi.fn(async () => answers.shift() ?? updateStatus(held)),
    localUpdateApply: vi.fn(async () => { throw new ApiError(409, 'a release lookup or install is already running in this gateway', -32003) }),
    localUpdateStatus: vi.fn(async () => {
      if (exited) throw new TypeError('Failed to fetch')
      return { phase: 'idle' as const }
    }),
  })
  const states: string[] = []
  onTestFinished(useStore.subscribe((s) => states.push(s.clientApply.name)))
  const done = autoUpdate(client)
  await waitFor(() => expect(useStore.getState().restartHeld).toBe(true), { timeout: 6000 })
  expect(client.localUpdateApply).toHaveBeenCalledOnce()
  expect(client.localUpdateRestart).not.toHaveBeenCalled()
  // The other tab restarts the gateway.
  exited = true
  await done
  expect(useStore.getState()).toMatchObject({ restartHeld: false, gatewayRestarting: true })
  expect(states).not.toContain('failed')
}, 15_000)
