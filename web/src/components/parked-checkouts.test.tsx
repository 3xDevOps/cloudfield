import { act, cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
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

/** The one image's row that carries `label`. */
const row = (label: string) => screen.getByText(label).closest('div')!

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
    { says: 'another member of a session that is closing', over: { self: bob, fields: { sandbox: { state: 'ending' as const } } } },
  ])('asks the server nothing and shows nothing for $says', async ({ over }) => {
    show({ parked: [parked] }, over)
    await Promise.resolve()
    expect(api.runParks).not.toHaveBeenCalled()
    expect(screen.queryByRole('status', { name: 'Parked checkout' })).toBeNull()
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
    expect(screen.queryByText('Resume uses this image')).toBeNull()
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
    expect(screen.queryByText('Unreadable, export only')).toBeNull()
    expect(said()).toContain('Resume starts a new sandbox from the session\'s branch, without an image the server could not read. Export downloads')
    expect(said()).toContain('Only you, the session owner, can see or use this. The server keeps an image it could not read until you discard it or delete the session.')
    expect(said()).not.toContain('work is saved')
    expect(said()).not.toContain('Saving the resumed')
    expect(screen.getByRole('button', { name: 'Export' })).toBeDefined()
    expect(screen.getByRole('button', { name: 'Discard…' })).toBeDefined()
    expect(screen.getByTestId('hint').textContent).toBe('The session has no sandbox. Resume starts a new one from the session\'s branch.')
    expect(screen.getByTestId('ended').textContent).toBe('This session has finished. Resume starts a new sandbox from the session\'s branch; running processes and installed packages do not come back.')
    expect(screen.getByTestId('terminal').textContent).toContain('Resume starts a new one from the session\'s branch.')
  })

  it('says a later image the server could read is what Resume restores and what a save removes, beside one it could not read', async () => {
    const older = { ...parked, readable: false }
    const newer = { ...parked, manifest: 'c5'.repeat(32), sha256: '6f'.repeat(32) }
    show({ parked: [older, newer] })
    // Two images of one checkout are one parked checkout, and every line that says where Resume starts agrees.
    fireEvent.click(await screen.findByRole('button', { name: /Checkout parked.*2 images, 6\.0 GB kept on the server/ }))
    expect(screen.getByTestId('hint').textContent).toBe('The session has no sandbox. Resume starts a new one from the parked checkout.')
    expect(screen.getByTestId('ended').textContent).toBe('This session has finished. Resume starts a new sandbox from the parked checkout; running processes and installed packages do not come back.')
    expect(screen.getByTestId('terminal').textContent).toContain('Resume starts a new one from the parked checkout.')
    fireEvent.click(screen.getByRole('button', { name: 'Discard…' }))
    expect(screen.getByRole('alertdialog').textContent).toContain('Discard the parked checkout?')
    expect(screen.getByRole('alertdialog').textContent).toContain('This deletes the 2 disk images, 6.0 GB in all,')
    fireEvent.click(screen.getByRole('button', { name: 'Cancel' }))
    // Each row says what Resume does with its own image, so nobody has to work out which of the two it restores.
    expect(within(row('Resume uses this image')).getByTitle(newer.sha256)).toBeDefined()
    expect(within(row('Unreadable, export only')).getByTitle(older.sha256)).toBeDefined()
    for (const label of ['Resume uses this image', 'Unreadable, export only']) {
      expect(row(label).textContent).toContain('The server parked the whole checkout as a 3.0 GB disk image 20 minutes ago.')
      expect(row(label).textContent).toContain('To check an export: 3,221,225,472 bytes, SHA-256')
      expect(within(row(label)).getByRole('button', { name: 'Export' })).toBeDefined()
      expect(within(row(label)).getByRole('button', { name: 'Copy SHA-256' })).toBeDefined()
    }
    // One checkout needs no name on its rows, and the reason both images share is said once.
    expect(said()).not.toContain('session repository')
    expect(said()).not.toContain('The server could not read this image.')
    expect(said().split(parked.reason)).toHaveLength(2)
    expect(said()).toContain('Resume starts a new sandbox from the image labelled for it. Export downloads')
    expect(said()).toContain('The server keeps an image it could not read until you discard it or delete the session. Saving the resumed sandbox\'s work removes the image Resume uses.')
    expect(said()).not.toContain('work is saved, or')
    expect(said()).not.toContain(';')
  })

  it('keeps each image\'s own reason on its row when the reasons differ', async () => {
    const older = { ...parked, readable: false, reason: 'The server could not read this sandbox\'s Git work: the checkout disk did not mount.' }
    const newer = { ...parked, manifest: 'c5'.repeat(32), sha256: '6f'.repeat(32) }
    show({ parked: [older, newer] })
    fireEvent.click(await screen.findByRole('button', { name: /Checkout parked/ }))
    expect(row('Unreadable, export only').textContent).toContain(older.reason)
    expect(row('Unreadable, export only').textContent).not.toContain(newer.reason)
    expect(row('Resume uses this image').textContent).toContain(newer.reason)
    expect(row('Resume uses this image').textContent).not.toContain(older.reason)
  })

  it('says which checkouts Resume takes from the branch when the server could read only some', async () => {
    const docs = { ...parked, checkout: 'run_1-docs', repo: 'docs', manifest: 'b4'.repeat(32), readable: false }
    const site = { ...parked, checkout: 'run_1-site', repo: 'site', manifest: 'd6'.repeat(32) }
    show({ parked: [parked, docs, site] })
    fireEvent.click(await screen.findByRole('button', { name: /3 checkouts parked.*9\.0 GB kept on the server/ }))
    expect(screen.getByTestId('hint').textContent).toBe('The session has no sandbox. Resume starts a new one from the images the server could read.')
    expect(screen.getByTestId('ended').textContent).toBe('This session has finished. Resume starts a new sandbox from the images the server could read; running processes and installed packages do not come back.')
    expect(said()).toContain('Resume starts a new sandbox from the images the server could read, and from the session\'s branch for a checkout it could not read. Export downloads')
    expect(said()).toContain('The server keeps an image it could not read until you discard it or delete the session. Saving the resumed sandbox\'s work removes the images Resume uses.')
    expect(screen.getAllByText('Resume uses this image')).toHaveLength(2)
    expect(row('Unreadable, export only').textContent).toContain('docs: Unreadable, export only')
    // Three rows with one reason say it once, above them.
    expect(said().split(parked.reason)).toHaveLength(2)
  })

  it('discards exactly the images it showed, after asking, and reads the server again', async () => {
    const extra = { ...parked, checkout: 'run_1-docs', repo: 'docs', manifest: 'b4'.repeat(32) }
    show({ parked: [parked, extra] })
    fireEvent.click(await screen.findByRole('button', { name: 'Discard…' }))
    expect(api.runParksDiscard).not.toHaveBeenCalled()
    expect(screen.getByRole('alertdialog').textContent).toContain('Discard 2 parked checkouts?')
    expect(screen.getByRole('alertdialog').textContent).toContain('This deletes the 2 disk images, 6.0 GB in all, the server parked for this session. Work saved only there exists nowhere else and is deleted with it. The next sandbox starts from the tip of the session\'s branch. If a checkout is still on the server, nothing is discarded. This cannot be undone.')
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

  it('asks again before it discards an image that replaced the one it asked about', async () => {
    const refusal = 'the parked checkout changed since it was shown; nothing was done. Open the session again to see what the server keeps now'
    const later = { ...parked, manifest: 'c5'.repeat(32), sha256: '6f'.repeat(32) }
    vi.mocked(api.runParksDiscard).mockRejectedValueOnce(new Error(refusal))
    show({ parked: [parked] })
    fireEvent.click(await screen.findByRole('button', { name: 'Discard…' }))
    vi.mocked(api.runParks).mockResolvedValue({ parked: [later] })
    fireEvent.click(screen.getByRole('button', { name: 'Discard' }))
    await waitFor(() => expect(screen.getByRole('alertdialog').textContent).toContain(refusal))
    await waitFor(() => expect(screen.queryByRole('button', { name: 'Discard' })).toBeNull())
    expect(screen.getByRole('alertdialog').textContent).toContain('What the server keeps parked for this session changed while this was open. Close this, then press Discard… to see what it would delete now.')
    expect(screen.getByRole('alertdialog').textContent).toContain(refusal)
    expect(api.runParksDiscard).toHaveBeenCalledTimes(1)
    fireEvent.click(screen.getByRole('button', { name: 'Close' }))
    fireEvent.click(await screen.findByRole('button', { name: 'Discard…' }))
    expect(api.runParksDiscard).toHaveBeenCalledTimes(1)
    vi.mocked(api.runParks).mockResolvedValue({ parked: [] })
    fireEvent.click(screen.getByRole('button', { name: 'Discard' }))
    await waitFor(() => expect(api.runParksDiscard).toHaveBeenLastCalledWith('run_1', [later]))
    await waitFor(() => expect(screen.queryByRole('status')).toBeNull())
  })

  it('exports by a form post that carries the token in its body, and shows a refusal', async () => {
    window.sessionStorage.setItem('cloudfield.token', 'test-token')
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
    window.sessionStorage.removeItem('cloudfield.token')
  })

  it('keeps a row with its own image when one checkout has two images and one of them goes', async () => {
    window.sessionStorage.setItem('cloudfield.token', 'test-token')
    const submit = vi.spyOn(HTMLFormElement.prototype, 'submit').mockImplementation(() => {})
    const older = { ...parked, readable: false }
    const newer = { ...parked, manifest: 'c5'.repeat(32), sha256: '6f'.repeat(32) }
    show({ parked: [older, newer] })
    fireEvent.click(await screen.findByRole('button', { name: /Checkout parked/ }))
    // Without a clipboard, Copy shows the whole digest of its own row.
    fireEvent.click(screen.getAllByRole('button', { name: 'Copy SHA-256' })[1]!)
    await waitFor(() => expect(screen.getByTitle(newer.sha256).className).not.toContain('truncate'))
    expect(screen.getByTitle(older.sha256).className).toContain('truncate')
    // A refused export reads the server again, which now keeps the newer image alone.
    vi.mocked(api.runParks).mockResolvedValue({ parked: [newer] })
    fireEvent.click(screen.getAllByRole('button', { name: 'Export' })[0]!)
    const frame = document.querySelector<HTMLIFrameElement>('iframe[name="park-export"]')!
    Object.defineProperty(frame, 'contentWindow', { value: { location: { href: 'http://localhost/api/runs/run_1/parks' } } })
    Object.defineProperty(frame, 'contentDocument', { value: { body: { textContent: '{"error":{"message":"run.parks: no such parked checkout"}}' } } })
    fireEvent.load(frame)
    await waitFor(() => expect(screen.queryByTitle(older.sha256)).toBeNull())
    expect(screen.getByTitle(newer.sha256).className).not.toContain('truncate')
    submit.mockRestore()
    window.sessionStorage.removeItem('cloudfield.token')
  })

  it('offers only Retry while the park is not finished', async () => {
    const reason = 'copy the checkout disk: write /srv/parks/run_1.img: no space left on device'
    show({ parked: [], incomplete: { retry_at: new Date(Date.now() + 10 * 60_000).toISOString(), reason } }, { fields: { sandbox: { state: 'releasing' } } })
    fireEvent.click(await screen.findByRole('button', { name: /Checkout not parked yet.*next try/ }))
    expect(screen.getByRole('status', { name: 'Parked checkout' }).getAttribute('data-tone')).toBe('warning')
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

  it('keeps the reason and Retry for its member when the session is closed while the park is unfinished', async () => {
    const banner = () => screen.getByRole('status', { name: 'Parked checkout' })
    const text = () => banner().textContent?.replace(/\s+/g, ' ') ?? ''
    const fields = { id: 'run_1', status: 'needs-attention' as const, mode: 'acp' as const, member_id: alice.id }
    show({ parked: [], incomplete: { retry_at: new Date(Date.now() + 10 * 60_000).toISOString(), reason: 'copy the checkout disk: write /srv/parks/run_1.img: no space left on device' } },
      { fields: { sandbox: { state: 'releasing' } } })
    fireEvent.click(await screen.findByRole('button', { name: /Checkout not parked yet/ }))
    const again = 'copy the checkout disk: write /srv/parks/run_1.img: input/output error'
    const retryAt = new Date(Date.now() + 20 * 60_000).toISOString()
    vi.mocked(api.runParks).mockResolvedValue({ parked: [], incomplete: { retry_at: retryAt, reason: again } })
    const closing = toRecord(run({ ...fields, sandbox: { state: 'ending', step: 'Saving work', error: 'the server could not finish removing the sandbox', retry_at: retryAt } }))
    act(() => useStore.setState({ runs: { [closing.id]: closing } }))
    await waitFor(() => expect(text()).toContain(again))
    expect(api.runParks).toHaveBeenCalledTimes(2)
    expect(text()).toContain('Retry tries now. The server retries by itself at ')
    expect(text()).toContain('Closing the session finishes once parking does, and these disks stay on the server until then.')
    expect(text()).toContain('Only you, the session owner, can see or use this.')
    expect(text()).not.toContain('Resume')
    expect(within(banner()).getAllByRole('button').map((b) => b.textContent)).toEqual([expect.stringContaining('Checkout not parked yet'), 'Retry'])
    fireEvent.click(screen.getByRole('button', { name: 'Retry' }))
    await waitFor(() => expect(api.runParksRetry).toHaveBeenCalledWith('run_1'))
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
