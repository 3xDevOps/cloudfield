import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react'
import { ParkedCheckouts } from '@/components/parked-checkouts'
import { api } from '@/lib/api'
import type * as apiModule from '@/lib/api'
import type { Member, ParkedCheckout, Run, RunParks } from '@/lib/types'
import { headerStateName } from '@/lib/status'
import { endedHint, noSandboxHint } from '@/routes/run/composer-state'
import { container } from '@/routes/run/details'
import { SleepCallout } from '@/routes/run/sleep-callout'
import { useStore } from '@/store'
import { useParks } from '@/store/parks'
import { toRecord } from '@/store/runs'
import { alice, bob, run, serverInfo, workspace } from '@/test/fixtures'

vi.mock('@/lib/api', async (importOriginal) => {
  const actual = await importOriginal<typeof apiModule>()
  const { fakeApi } = await import('@/test/fixtures')
  return { ...actual, api: fakeApi() }
})

const parked: ParkedCheckout = {
  checkout: 'run_1', manifest: 'a3'.repeat(32), size: 3 * 1024 ** 3, sha256: '5e'.repeat(32),
  at: new Date(Date.now() - 20 * 60_000).toISOString(), reason: 'The server could not verify all the Git work in this sandbox: the archive of cloudfield/run_1 lacks commit 5f3e2a1c9b.', readable: true,
}

function show(answer: RunParks, over: { self?: Member; features?: string[]; fields?: Partial<Run> } = {}) {
  vi.mocked(api.runParks).mockResolvedValue(answer)
  const record = toRecord(run({ id: 'run_1', status: 'needs-attention', mode: 'acp', member_id: alice.id, sandbox: { state: 'none' }, ...over.fields }))
  useStore.setState({
    workspaces: { [workspace.id]: { ...workspace, role: 'admin' } },
    runs: { [record.id]: record },
    info: { ...serverInfo, member: over.self ?? alice, features: over.features ?? ['sandbox', 'parked-checkouts'] },
    capabilities: { gateway: 'remote', methods: ['*'], ws: ['events'] },
    hydrated: true,
  })
  return render(<Box />)
}

/** The banner of the session on screen, with what the header, the message box, Details and the Terminal view's line read of the same answer. */
function Box({ id = 'run_1' }: { id?: string }) {
  const current = useStore((s) => s.runs[id]!)
  const parks = useParks(current)
  return (
    <>
      <ParkedCheckouts run={current} />
      <p data-testid="state">{headerStateName(current, { state: 'ended' }, parks)}</p>
      <p data-testid="hint">{noSandboxHint(current, false, parks)}</p>
      <p data-testid="ended">{endedHint(current, parks)}</p>
      <p data-testid="details">{container(current, parks)}</p>
      <div data-testid="terminal"><SleepCallout run={current} noComposer /></div>
    </>
  )
}

const said = () => screen.getByRole('status').textContent?.replace(/\s+/g, ' ') ?? ''

describe('ParkedCheckouts', () => {
  afterEach(() => {
    cleanup()
    vi.clearAllMocks()
    document.querySelector('iframe[name="park-export"]')?.remove()
  })

  it.each([
    { says: 'another member, even a super admin', over: { self: { ...bob, role: 'super_admin' as const } } },
    { says: 'a server that parks nothing', over: { features: ['sandbox'] } },
    { says: 'a session whose sandbox is up', over: { fields: { sandbox: { state: 'awake' as const } } } },
  ])('asks the server nothing and shows nothing for $says', async ({ over }) => {
    show({ parked: [parked] }, over)
    await Promise.resolve()
    expect(api.runParks).not.toHaveBeenCalled()
    expect(screen.queryByRole('status')).toBeNull()
  })

  it('shows nothing when the server keeps nothing parked', async () => {
    show({ parked: [] })
    await waitFor(() => expect(api.runParks).toHaveBeenCalled())
    expect(screen.queryByRole('status')).toBeNull()
  })

  it('says why the checkout is parked, how big it is and its digest', async () => {
    show({ parked: [parked] })
    fireEvent.click(await screen.findByRole('button', { name: /Checkout parked.*3\.0 GB kept on the server/ }))
    expect(said()).toContain('The server parked the whole checkout as a 3.0 GB disk image 20 minutes ago.')
    expect(said()).toContain(parked.reason)
    expect(said()).toContain(`To check an export: 3,221,225,472 bytes, SHA-256${parked.sha256}`)
    expect(screen.getByTitle(parked.sha256).className).toContain('truncate')
    expect(said()).toContain('Resume starts a new sandbox from the parked checkout. Export downloads the raw disk image as it is. Discard deletes it and any work saved only there.')
    expect(said()).toContain('Only you, the session owner, can see or use this. The server keeps it until you discard it, a resumed sandbox\'s work is saved, or the session is deleted.')
    expect(said()).not.toContain(';')
    expect(screen.getAllByRole('button').map((b) => b.textContent)).toEqual(expect.arrayContaining(['Export', 'Discard…']))
    expect(screen.getByTestId('state').textContent).toBe('No sandbox')
    expect(screen.getByTestId('hint').textContent).toBe('The session has no sandbox. Resume starts a new one from the parked checkout.')
    expect(screen.getByTestId('ended').textContent).toBe('This session has finished. Resume starts a new sandbox from the parked checkout; running processes and installed packages do not come back.')
    expect(screen.getByTestId('terminal').textContent).toContain('The session has no sandbox. Resume starts a new one from the parked checkout.')
    expect(screen.getByTestId('terminal').textContent).not.toContain('on its branch')
  })

  it('says an unreadable image is left out of Resume, and still offers Export and Discard', async () => {
    show({ parked: [{ ...parked, readable: false }] })
    fireEvent.click(await screen.findByRole('button', { name: /Checkout parked/ }))
    expect(said()).toContain('The server could not read this image.')
    expect(said()).toContain('Resume starts a new sandbox from the last recorded commit, without an image the server could not read.')
    expect(screen.getByRole('button', { name: 'Export' })).toBeDefined()
    expect(screen.getByRole('button', { name: 'Discard…' })).toBeDefined()
    expect(screen.getByTestId('hint').textContent).toBe('The session has no sandbox. Resume starts a new one from the last recorded commit.')
    expect(screen.getByTestId('ended').textContent).toBe('This session has finished. Resume starts a new sandbox from the last recorded commit; running processes and installed packages do not come back.')
    expect(screen.getByTestId('terminal').textContent).toContain('Resume starts a new one from the last recorded commit.')
  })

  it('discards exactly the images it showed, after asking, and reads the server again', async () => {
    const extra = { ...parked, checkout: 'run_1-docs', repo: 'docs', manifest: 'b4'.repeat(32) }
    show({ parked: [parked, extra] })
    fireEvent.click(await screen.findByRole('button', { name: 'Discard…' }))
    expect(api.runParksDiscard).not.toHaveBeenCalled()
    expect(screen.getByRole('alertdialog').textContent).toContain('Discard 2 parked checkouts?')
    expect(screen.getByRole('alertdialog').textContent).toContain('This deletes the 2 disk images, 6.0 GB in all, the server parked for this session. Work saved only there exists nowhere else and is deleted with it.')
    vi.mocked(api.runParks).mockResolvedValue({ parked: [] })
    fireEvent.click(screen.getByRole('button', { name: 'Discard' }))
    await waitFor(() => expect(api.runParksDiscard).toHaveBeenCalledWith('run_1', [parked, extra]))
    await waitFor(() => expect(screen.queryByRole('status')).toBeNull())
  })

  it('keeps the server\'s refusal of a discard on screen', async () => {
    vi.mocked(api.runParksDiscard).mockRejectedValueOnce(new Error('the parked checkout changed since it was shown; nothing was done'))
    show({ parked: [parked] })
    fireEvent.click(await screen.findByRole('button', { name: 'Discard…' }))
    fireEvent.click(screen.getByRole('button', { name: 'Discard' }))
    await waitFor(() => expect(screen.getByRole('alertdialog').textContent).toContain('the parked checkout changed since it was shown; nothing was done'))
  })

  it('exports by a form post that carries the token in its body, and shows a refusal', async () => {
    window.sessionStorage.setItem('aether.token', 'test-token')
    let posted: { action: string; target: string; token: string | undefined } | undefined
    const submit = vi.spyOn(HTMLFormElement.prototype, 'submit').mockImplementation(function (this: HTMLFormElement) {
      posted = { action: new URL(this.action).pathname, target: this.target, token: this.querySelector<HTMLInputElement>('input[name="token"]')?.value }
    })
    show({ parked: [parked] })
    fireEvent.click(await screen.findByRole('button', { name: 'Export' }))
    expect(posted).toEqual({ action: `/api/runs/run_1/parks/run_1/${parked.manifest}`, target: 'park-export', token: 'test-token' })
    expect(document.querySelector('form')).toBeNull()
    const frame = document.querySelector<HTMLIFrameElement>('iframe[name="park-export"]')!
    Object.defineProperty(frame, 'contentWindow', { value: { location: { href: 'http://localhost/api/runs/run_1/parks' } } })
    Object.defineProperty(frame, 'contentDocument', { value: { body: { textContent: '{"error":{"message":"run.parks: only the member who owns session run_1 may"}}' } } })
    fireEvent.load(frame)
    expect((await screen.findByRole('alert')).textContent).toBe('Export failed: run.parks: only the member who owns session run_1 may')
    submit.mockRestore()
    window.sessionStorage.removeItem('aether.token')
  })

  it('offers only Retry while the park is not finished', async () => {
    const reason = 'copy the checkout disk: write /srv/parks/run_1.img: no space left on device'
    show({ parked: [], incomplete: { retry_at: new Date(Date.now() + 10 * 60_000).toISOString(), reason } }, { fields: { sandbox: { state: 'releasing' } } })
    fireEvent.click(await screen.findByRole('button', { name: /Checkout not parked yet.*next try/ }))
    expect(said()).toContain(`The server could not finish parking this session's checkout. It removed nothing: the sandbox's disks stay on the server until the park is complete and checked.${reason}Retry tries now. The server retries by itself at `)
    expect(said()).toContain('Resume does not skip the park: the new sandbox starts once parking finishes, and these disks stay on the server until then.')
    expect(said()).toContain('Only you, the session owner, can see or use this.')
    expect(said()).not.toContain(';')
    expect(screen.getAllByRole('button').map((b) => b.textContent)).toEqual([expect.stringContaining('Checkout not parked yet'), 'Retry'])
    expect(screen.getByTestId('state').textContent).toBe('Checkout not parked yet')
    expect(screen.getByTestId('hint').textContent).toBe('The checkout is not parked yet. Resume starts a new sandbox once parking finishes.')
    expect(screen.getByTestId('details').textContent).toBe('Checkout not parked yet')
    expect(screen.getByTestId('terminal').textContent).toBe('')
    fireEvent.click(screen.getByRole('button', { name: 'Retry' }))
    await waitFor(() => expect(api.runParksRetry).toHaveBeenCalledWith('run_1'))
    await waitFor(() => expect(api.runParks).toHaveBeenCalledTimes(2))
  })

  it('offers only Retry while one park is unfinished, whatever else is parked', async () => {
    show({ parked: [parked], incomplete: {} }, { fields: { sandbox: { state: 'releasing' } } })
    fireEvent.click(await screen.findByRole('button', { name: /Checkout not parked yet.*waiting to try again/ }))
    expect(screen.getAllByRole('button').map((b) => b.textContent)).toEqual([expect.stringContaining('Checkout not parked yet'), 'Retry'])
  })

  it('drops a session\'s answer when another session is shown, and a late reply to a session no longer shown', async () => {
    const view = show({ parked: [parked] })
    await screen.findByRole('button', { name: /Checkout parked/ })
    const other = toRecord(run({ id: 'run_2', status: 'needs-attention', mode: 'acp', member_id: alice.id, sandbox: { state: 'none' } }))
    useStore.setState({ runs: { ...useStore.getState().runs, [other.id]: other } })
    let late: (answer: RunParks) => void = () => {}
    vi.mocked(api.runParks).mockImplementationOnce(() => new Promise<RunParks>((resolve) => { late = resolve }))
    view.rerender(<Box id="run_2" />)
    expect(screen.queryByRole('status')).toBeNull()
    expect(screen.getByTestId('hint').textContent).toBe('The session has no sandbox. Resume starts a new one on its branch.')
    expect(screen.getByTestId('ended').textContent).toBe('This session has finished. Resume starts a new sandbox on its branch; running processes and installed packages do not come back.')
    expect(screen.getByTestId('terminal').textContent).toContain('Resume starts a new one on its branch.')
    vi.mocked(api.runParks).mockResolvedValue({ parked: [] })
    view.rerender(<Box />)
    await waitFor(() => expect(api.runParks).toHaveBeenCalledTimes(3))
    late({ parked: [parked] })
    await new Promise((resolve) => setTimeout(resolve))
    view.rerender(<Box id="run_2" />)
    expect(screen.queryByRole('status')).toBeNull()
  })

  it('shows a Retry in progress as busy and does not send another', async () => {
    show({ parked: [], incomplete: { retrying: true } }, { fields: { sandbox: { state: 'releasing' } } })
    const retry = await screen.findByRole('button', { name: 'Retrying…' })
    expect(retry.getAttribute('aria-disabled')).toBe('true')
    fireEvent.click(retry)
    expect(api.runParksRetry).not.toHaveBeenCalled()
  })
})
