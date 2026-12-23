import { act, cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react'
import { UnpublishedBranches } from '@/components/unpublished-branches'
import { api } from '@/lib/api'
import type * as apiModule from '@/lib/api'
import type { PublishRefusal, Run } from '@/lib/types'
import { useStore } from '@/store'
import { toRecord } from '@/store/runs'
import { alice, run, serverInfo, workspace } from '@/test/fixtures'

vi.mock('@/lib/api', async (importOriginal) => {
  const actual = await importOriginal<typeof apiModule>()
  const { fakeApi } = await import('@/test/fixtures')
  return { ...actual, api: fakeApi() }
})

const refused: PublishRefusal = {
  branch: 'cloudfield/run-export-1', outcome: 'refused', head: '5f3e2a1c9b', size: 612368384, whole: true, bound: 536870912,
  command: 'sudo git -C /var/lib/aether/repos/ws-example.git config receive.maxInputSize 612368384', note: 'server words', retry: true,
}

const lockError = "gitengine: git update-ref: exit status 128: fatal: cannot lock ref 'refs/heads/b':\nUnable to create 'refs/heads/b.lock': File exists."

const publishFailed: PublishRefusal = { ...refused, outcome: 'publish-failed', size: 0, bound: 0, command: undefined, error: lockError }

function show(refusals: PublishRefusal[], role: 'admin' | 'viewer' = 'admin', fields: Partial<Run> = {}, features = ['sandbox', 'discard']) {
  const record = toRecord(run({ id: 'run_1', status: 'abandoned', mode: 'acp', member_id: alice.id, publish_refusals: refusals, ...fields }))
  useStore.setState({
    workspaces: { [workspace.id]: { ...workspace, role } },
    runs: { [record.id]: record },
    info: { ...serverInfo, member: alice, features },
    capabilities: { gateway: 'remote', methods: ['*'], ws: ['events'] },
    paletteDialog: null,
    paletteRunID: null,
    hydrated: true,
  })
  function Box() {
    const current = useStore((s) => s.runs.run_1)
    return <UnpublishedBranches run={current} />
  }
  return render(<Box />)
}

const said = () => screen.getByRole('status').textContent?.replace(/\s+/g, ' ') ?? ''
const expand = () => fireEvent.click(screen.getByRole('button', { name: /^Branch not published/ }))

describe('UnpublishedBranches', () => {
  it('says a refusal in readable sizes, with the command on its own line to copy', () => {
    show([refused])
    expect(screen.getByRole('status').getAttribute('data-tone')).toBe('warning')
    expect(screen.getByRole('button', { name: /Branch not published.*over 512 MiB limit/ }).getAttribute('aria-expanded')).toBe('false')
    expect(screen.queryByRole('button', { name: 'Copy command' })).toBeNull()
    expand()
    expect(said()).toContain('its new commits are 584 MiB (612368384 bytes), over this workspace\'s 512 MiB bound.')
    expect(said()).toContain('To publish them, an operator raises the bound on the server, setting it to at least 612368384 bytes:')
    expect(said()).toContain('The commits are kept; the server publishes them within the hour after that, or when it next starts.')
    expect(screen.getByRole('status').querySelector('pre')?.textContent).toBe(refused.command)
    expect(screen.getByRole('button', { name: 'Copy command' })).toBeDefined()
    expect(screen.getByText('cloudfield/run-export-1').tagName).toBe('CODE')
  })

  it('says a size cut short is a lower bound', () => {
    show([{ ...refused, whole: false, size: 20000, bound: 10240, command: 'sudo git -C /r config receive.maxInputSize <bytes>' }])
    expand()
    expect(said()).toContain('its new commits are at least 19.5 KiB (20000 bytes), over this workspace\'s 10 KiB bound.')
    expect(said()).toContain('setting it above 20000 bytes:')
  })

  it('says a member deleted the branch, with no command', () => {
    show([{ ...refused, outcome: 'branch-deleted', command: undefined }])
    expand()
    expect(said()).toContain('a member deleted it, and no ref of the workspace holds the session\'s HEAD 5f3e2a1c9b.')
    expect(screen.queryByRole('button', { name: 'Copy command' })).toBeNull()
  })

  it('names a failed final commit and shows git\'s error as plain wrapped text', () => {
    show([{ ...publishFailed, outcome: 'commit-failed', head: '', error: `${lockError}\n<b>not markup</b>` }])
    expand()
    expect(said()).toContain('Cloudfield could not commit the session\'s changes to branch cloudfield/run-export-1. Git said:')
    expect(said()).toContain('The changes stay in the session\'s checkout; while it is on the server, the server commits and publishes them again within the hour')
    const block = screen.getByRole('status').querySelector('pre')
    expect(block?.textContent).toBe(`${lockError}\n<b>not markup</b>`)
    expect(block?.querySelector('b')).toBeNull()
    expect(block?.className).toContain('whitespace-pre-wrap')
  })

  it('names a failed final publish with the commit it was to publish', () => {
    show([publishFailed])
    expand()
    expect(said()).toContain('Cloudfield could not publish commit 5f3e2a1c9b to branch cloudfield/run-export-1. Git said:')
    expect(screen.getByRole('status').querySelector('pre')?.textContent).toBe(lockError)
    expect(screen.getByRole('button', { name: 'Publish again' })).toBeDefined()
    expect(screen.getByRole('button', { name: 'Copy error' })).toBeDefined()
  })

  it('publishes again: pending while the server tries, then the box goes once the branch is published', async () => {
    let answer!: (rows: PublishRefusal[]) => void
    vi.mocked(api.runRepublish).mockImplementationOnce(() => new Promise((resolve) => { answer = resolve }))
    show([publishFailed])
    fireEvent.click(screen.getByRole('button', { name: 'Publish again' }))
    expect(api.runRepublish).toHaveBeenCalledWith('run_1')
    const pending = screen.getByRole('button', { name: 'Publishing…' })
    expect(pending.getAttribute('aria-busy')).toBe('true')
    expect(pending.getAttribute('aria-disabled')).toBe('true')
    await act(async () => answer([]))
    expect(useStore.getState().runs.run_1.publish_refusals).toBeUndefined()
    expect(screen.queryByRole('status')).toBeNull()
  })

  it('keeps the box with the new error when the try fails again', async () => {
    const again = { ...publishFailed, error: 'fatal: the new error' }
    vi.mocked(api.runRepublish).mockResolvedValueOnce([again])
    show([publishFailed])
    await act(async () => fireEvent.click(screen.getByRole('button', { name: 'Publish again' })))
    expand()
    expect(screen.getByRole('status').querySelector('pre')?.textContent).toBe('fatal: the new error')
    expect(screen.getByRole('button', { name: 'Publish again' })).toBeDefined()
  })

  it('shows the server\'s refusal of Publish again, word for word', async () => {
    const refusal = 'run.republish: session run_1 is on machine "vm-host", and this server cannot publish a session on another machine'
    vi.mocked(api.runRepublish).mockRejectedValueOnce(new Error(refusal))
    show([publishFailed])
    await act(async () => fireEvent.click(screen.getByRole('button', { name: 'Publish again' })))
    expect(screen.getByRole('alert').textContent).toBe(`Publish again failed: ${refusal}`)
    expect(screen.getByRole('button', { name: 'Publish again' }).getAttribute('aria-disabled')).toBeNull()
  })

  it('says why the server does not try a VM\'s failed commit, with no Publish again', () => {
    const reason = 'The changes are on the session VM\'s disk, which the server keeps until a commit of them succeeds or the session is deleted.'
    show([{ ...publishFailed, outcome: 'commit-failed', head: '', error: 'error: pre-commit hook failed', retry: false, retry_reason: reason }])
    expand()
    expect(said()).toContain('Cloudfield could not commit the session\'s changes to branch cloudfield/run-export-1. Git said:')
    expect(said()).toContain(reason)
    expect(said()).not.toContain('within the hour')
    expect(screen.queryByRole('button', { name: 'Publish again' })).toBeNull()
  })

  it('summarizes a local stash and discloses and copies the whole error, with no Publish again', async () => {
    const reason = 'Cloudfield keeps the session\'s checkout for what it holds, and publishing again does not change that.'
    const error = 'gitengine: keep the checkout of session run_1, which holds work its branch lacks: it holds work a commit cannot carry: a stash ("stash@{0}")'
    const copy = vi.fn(async () => undefined)
    Object.defineProperty(navigator, 'clipboard', { value: { writeText: copy }, configurable: true })
    show([{ ...publishFailed, outcome: 'checkout-kept', head: '', error, retry: false, retry_reason: reason }])
    expect(said()).toMatch(/^Checkout kept/)
    expect(said()).not.toContain('Branch not published')
    expect(screen.queryByRole('button', { name: 'Copy error' })).toBeNull()
    fireEvent.click(screen.getByRole('button', { name: /Checkout kept.*local stash/ }))
    expect(said()).toContain('Backup: cloudfield/run-export-1')
    expect(screen.getByRole('status').querySelector('pre')?.textContent).toBe(error)
    expect(said()).toContain('Discard deletes all kept checkouts and any work saved only there.')
    expect(said()).not.toContain(reason)
    expect(screen.queryByRole('button', { name: 'Publish again' })).toBeNull()
    fireEvent.click(screen.getByRole('button', { name: 'Copy error' }))
    await waitFor(() => expect(copy).toHaveBeenCalledWith(error))
    Reflect.deleteProperty(navigator, 'clipboard')
  })

  it('shows a shared error once without losing any of the affected backups', () => {
    const kept = { ...publishFailed, outcome: 'checkout-kept', kept: true, retry: false } as const
    show([{ ...kept, branch: 'app' }, { ...kept, branch: 'docs' }])
    fireEvent.click(screen.getByRole('button', { name: /Checkout kept.*2 repositories/ }))
    expect(screen.getByText('app')).toBeTruthy()
    expect(screen.getByText('docs')).toBeTruthy()
    expect(screen.getByRole('status').querySelector('pre')?.textContent).toBe(lockError)
    expect(screen.getAllByRole('button', { name: 'Copy error' })).toHaveLength(1)
  })

  it('does not present a local branch as the only risk when the checkout also holds a stash', () => {
    const error = `it holds work a commit cannot carry: local branch "wip" at ${'a'.repeat(40)}, which no branch or tag of the workspace holds; a stash ("stash@{0}")`
    show([{ ...publishFailed, outcome: 'checkout-kept', kept: true, error }])
    fireEvent.click(screen.getByRole('button', { name: /Checkout kept.*check local work/ }))
    expect(screen.getByText(error).tagName).toBe('PRE')
  })

  it('says a checkout kept only for ignored files holds those', () => {
    const error = 'it holds files git ignores, which are on no branch: "web/node_modules/", ".env; old"'
    show([{ ...publishFailed, outcome: 'checkout-kept', kept: true, retry: false, error }])
    fireEvent.click(screen.getByRole('button', { name: /Checkout kept.*ignored files/ }))
    expect(screen.getByText(error).tagName).toBe('PRE')
  })

  it('groups same-named branches and keeps each error when a publish also failed', () => {
    const kept = { ...publishFailed, outcome: 'checkout-kept', kept: true, retry: false } as const
    const errors = ['gitengine: keep the checkout of session run_1: objects refused: too large', 'the check did not run: disk full']
    show([...errors.map((error) => ({ ...kept, error })), publishFailed])
    const button = screen.getByRole('button', { name: /Branch not published.*2 checkouts kept/ })
    fireEvent.click(button)
    const panel = document.getElementById(button.getAttribute('aria-controls')!)!
    expect([...panel.querySelectorAll('pre')].map((p) => p.textContent)).toEqual([lockError, ...errors])
    expect(screen.queryByRole('button', { name: 'Resume' })).toBeNull()
    expect(screen.getByRole('button', { name: 'Discard…' })).toBeDefined()
    expect(screen.getByRole('button', { name: 'Publish again' })).toBeDefined()
  })

  it('distinguishes the local tip from the same-named session branch and does not promote git output to a finding', () => {
    const branch = 'cloudfield/retry'
    const error = `it holds work a commit cannot carry: local branch "${branch}" at ${'1234abcd'.repeat(5)}, which no branch or tag of the workspace holds`
    const kept = { ...publishFailed, branch, outcome: 'checkout-kept', kept: true, retry: false, error } as const
    show([kept])
    expect(screen.getByRole('button', { name: /local commit 1234abcd/ })).toBeDefined()
    cleanup()
    show([{ ...kept, error: `git failed: ${error}` }])
    expect(screen.getByRole('button', { name: /check local work/ })).toBeDefined()
    expect(screen.queryByRole('button', { name: 'Resume' })).toBeNull()
  })

  it('shows why the VM of the last end did not boot, from that end\'s note, and not an earlier end\'s', async () => {
    const note = (time: string, cause: string) => ({
      id: `evt-${cause}`, seq: 1, time, workspace_id: workspace.id, run_id: 'run_1', actor_id: '', type: 'workspace.timeline',
      payload: { kind: 'note', message: `Cloudfield could not boot this session's VM before removing it, so it keeps the session's checkout: ${cause}. Resume starts a new sandbox with that checkout, and Discard deletes it.` },
    })
    vi.mocked(api.workspaceTimeline).mockResolvedValueOnce({
      events: [note('2026-08-14T09:00:00Z', 'boot: an earlier end'), note('2026-08-14T11:00:00Z', 'boot: no space left on device')], next_seq: 0, more: false,
    } as never)
    const error = 'gitengine: keep the checkout of session run_1, which holds work its branch lacks: its VM is gone and stopped before the session\'s final commit'
    show([{ ...publishFailed, outcome: 'checkout-kept', head: '', error, retry: false }], 'admin', { started_at: '2026-08-14T10:00:00Z' })
    fireEvent.click(screen.getByRole('button', { name: /Checkout kept/ }))
    await waitFor(() => expect(said()).toContain('The VM did not boot: boot: no space left on device'))
    expect(screen.getByText('boot: no space left on device').tagName).toBe('CODE')
    expect(api.workspaceTimeline).toHaveBeenCalledWith({ workspace_id: workspace.id, run_id: 'run_1', types: ['workspace.timeline'], newest: true })
    cleanup()
    vi.mocked(api.workspaceTimeline).mockClear()
    show([publishFailed])
    expect(api.workspaceTimeline).not.toHaveBeenCalled()
  })

  it('offers no Publish again for a row the server does not say it tries', () => {
    show([{ ...publishFailed, retry: undefined }])
    expect(screen.queryByRole('button', { name: 'Publish again' })).toBeNull()
  })

  it('offers Publish again only to whoever may close the session', () => {
    show([publishFailed], 'viewer')
    expect(screen.queryByRole('button', { name: 'Publish again' })).toBeNull()
  })

  it('groups unpublished branches behind one retry and offers one discard confirmation', () => {
    show([{ ...publishFailed, kept: true }, { ...refused, branch: 'cloudfield/run-export-1-docs', kept: true }])
    expect(screen.getByRole('button', { name: 'Publish again' })).toBeDefined()
    expect(screen.queryByRole('button', { name: 'Resume' })).toBeNull()
    fireEvent.click(screen.getByRole('button', { name: /2 unpublished/ }))
    expect(screen.getByRole('button', { name: 'Copy command' })).toBeDefined()
    expect(screen.getByRole('button', { name: 'Copy error' })).toBeDefined()
    fireEvent.click(screen.getByRole('button', { name: 'Discard…' }))
    expect(useStore.getState().paletteDialog).toBe('discard')
    expect(useStore.getState().paletteRunID).toBe('run_1')
  })

  it('offers retry and discard on an open session left with no sandbox and its checkout', () => {
    show([{ ...publishFailed, outcome: 'commit-failed', head: '', kept: true }], 'admin', { status: 'needs-attention', state: 'waiting', sandbox: { state: 'none' } })
    for (const name of ['Publish again', 'Discard…']) expect(screen.getByRole('button', { name })).toBeDefined()
  })

  it('offers neither while the session\'s end works, nor Publish again, which the end does', () => {
    show([publishFailed], 'admin', { status: 'needs-attention', state: 'waiting', sandbox: { state: 'ending', step: 'Saving work' } })
    expand()
    expect(said()).toContain('Cloudfield could not publish commit 5f3e2a1c9b to branch cloudfield/run-export-1. Git said:')
    for (const name of ['Publish again', 'Resume', 'Discard…']) expect(screen.queryByRole('button', { name })).toBeNull()
  })

  it('offers Discard only to whoever may close the session, on a server that discards', () => {
    show([{ ...publishFailed, kept: true }], 'admin', {}, ['sandbox'])
    expect(screen.queryByRole('button', { name: 'Resume' })).toBeNull()
    expect(screen.queryByRole('button', { name: 'Discard…' })).toBeNull()
    cleanup()
    show([{ ...publishFailed, kept: true }], 'viewer')
    expect(screen.queryByRole('button', { name: 'Discard…' })).toBeNull()
  })

  it('shows nothing without a refusal', () => {
    const { container } = show([])
    expect(container.innerHTML).toBe('')
  })
})
