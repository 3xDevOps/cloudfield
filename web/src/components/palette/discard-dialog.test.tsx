import { act, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { toast } from 'sonner'
import { DiscardDialog } from '@/components/palette/discard-dialog'
import { api } from '@/lib/api'
import type { PublishRefusal } from '@/lib/types'
import { useStore } from '@/store'
import { toRecord } from '@/store/runs'
import { run } from '@/test/fixtures'

vi.mock('@/lib/api', async (importOriginal) => {
  const actual = await importOriginal<typeof import('@/lib/api')>()
  const { fakeApi } = await import('@/test/fixtures')
  return { ...actual, api: fakeApi() }
})
vi.mock('sonner', () => ({ toast: { success: vi.fn(), error: vi.fn() } }))

const stash: PublishRefusal = {
  branch: 'cloudfield/run_1', outcome: 'checkout-kept', head: '9f3c2a1b', size: 0, whole: true, bound: 0, note: '', kept: true,
  error: 'gitengine: keep the checkout of session run_1, which holds work its branch lacks: it holds work a commit cannot carry: a stash',
}
const extra: PublishRefusal = { branch: 'cloudfield/run_1-docs', outcome: 'publish-failed', head: '41d07e5c', size: 0, whole: true, bound: 0, error: 'remote: rejected', note: '', kept: true }

beforeEach(() => {
  vi.clearAllMocks()
  useStore.setState({
    paletteDialog: 'discard',
    paletteRunID: 'run_1',
    runs: { run_1: toRecord(run({ id: 'run_1', status: 'abandoned', title: 'Retry uploads', publish_refusals: [stash] })) },
  })
})

describe('discard dialog', () => {
  it('reads what the checkout holds before Discard is live, then discards it', async () => {
    const read = Promise.withResolvers<ReturnType<typeof run>>()
    vi.mocked(api.runGet).mockReturnValueOnce(read.promise)
    render(<DiscardDialog />)
    const dialog = within(screen.getByRole('alertdialog', { name: 'Discard this session’s kept checkout?' }))
    expect(dialog.getByRole('button', { name: 'Discard' })).toHaveProperty('disabled', true)
    expect(dialog.getByRole('button', { name: 'Cancel' })).toBe(document.activeElement)
    expect(screen.getByRole('alertdialog').textContent).toContain('Discard deletes every kept checkout for this session. Any work saved only there will be lost. Workspace branches and session history stay.')
    await act(async () => read.resolve(run({ id: 'run_1', status: 'abandoned', publish_refusals: [stash, extra] })))
    expect(dialog.getAllByRole('listitem').map((item) => item.textContent)).toEqual([
      'In the checkout of cloudfield/run_1:it holds work a commit cannot carry: a stash',
      'Branch cloudfield/run_1-docs: the final publish failed, commit 41d07e5cremote: rejected',
    ])
    fireEvent.click(dialog.getByRole('button', { name: 'Discard' }))
    await waitFor(() => expect(useStore.getState().paletteDialog).toBeNull())
    expect(api.runDiscard).toHaveBeenCalledWith('run_1')
    expect(useStore.getState().runs.run_1?.publish_refusals).toBeUndefined()
    expect(toast.success).toHaveBeenCalledWith('Discarded the kept checkout', { description: 'Retry uploads' })
  })

  it('reads Discard as unavailable while it runs', async () => {
    const discarded = Promise.withResolvers<Record<string, never>>()
    vi.mocked(api.runGet).mockResolvedValueOnce(run({ id: 'run_1', status: 'abandoned', publish_refusals: [stash] }))
    vi.mocked(api.runDiscard).mockReturnValueOnce(discarded.promise)
    render(<DiscardDialog />)
    await screen.findByRole('list', { name: 'What discarding deletes' })
    fireEvent.click(screen.getByRole('button', { name: 'Discard' }))
    const discard = screen.getByRole('button', { name: 'Discard' })
    expect(discard.getAttribute('aria-busy')).toBe('true')
    expect(discard.getAttribute('aria-disabled')).toBe('true')
    await act(async () => discarded.resolve({}))
  })

  it('keeps the dialog and shows the server’s refusal', async () => {
    vi.mocked(api.runGet).mockResolvedValueOnce(run({ id: 'run_1', status: 'abandoned', publish_refusals: [stash] }))
    vi.mocked(api.runDiscard).mockRejectedValueOnce(new Error('session run_1 has a sandbox; discard its kept checkout once it is gone'))
    render(<DiscardDialog />)
    await screen.findByRole('list', { name: 'What discarding deletes' })
    fireEvent.click(screen.getByRole('button', { name: 'Discard' }))
    expect((await screen.findByRole('alert')).textContent).toBe('Discard failed: session run_1 has a sandbox; discard its kept checkout once it is gone')
    expect(useStore.getState().paletteDialog).toBe('discard')
    expect(useStore.getState().runs.run_1?.publish_refusals).toEqual([stash])
  })

  it('offers nothing to discard once the server keeps no checkout', async () => {
    vi.mocked(api.runGet).mockResolvedValueOnce(run({ id: 'run_1', status: 'abandoned', publish_refusals: [{ ...stash, kept: false }] }))
    render(<DiscardDialog />)
    expect(await screen.findByText('Cloudfield keeps no checkout for this session now, so there is nothing to discard.')).toBeDefined()
    expect(screen.getByRole('button', { name: 'Discard' })).toHaveProperty('disabled', true)
    expect(api.runDiscard).not.toHaveBeenCalled()
  })

  it('shows why it could not read what the checkout holds, and discards nothing', async () => {
    vi.mocked(api.runGet).mockRejectedValueOnce(new Error('run.get: database is locked'))
    render(<DiscardDialog />)
    expect((await screen.findByRole('alert')).textContent).toBe('Could not read what the checkout holds: database is locked')
    expect(screen.getByRole('button', { name: 'Discard' })).toHaveProperty('disabled', true)
  })
})
