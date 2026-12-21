import { createHash } from 'node:crypto'
import userEvent from '@testing-library/user-event'
import { toast } from 'sonner'
import { fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { api, ApiError } from '@/lib/api'
import { saveFile } from '@/lib/download'
import type { AuditEntry, MemberExportResult, MemberSignInsExportResult, MemberSignInsImportResult } from '@/lib/types'
import { PortableSection } from '@/routes/settings/memory-portable'
import { useStore } from '@/store'
import { alice, bob, fakeApi, serverInfo } from '@/test/fixtures'

vi.mock('@/lib/download', () => ({ saveFile: vi.fn() }))

const readable = '{"format":"cloudfield-export","version":1}\n'
const readableSum = createHash('sha256').update(readable).digest('hex')
const sealed = '-----BEGIN AGE ENCRYPTED FILE-----\nmade-up\n-----END AGE ENCRYPTED FILE-----\n'
const sealedSum = createHash('sha256').update(sealed).digest('hex')
const b64 = (text: string) => Buffer.from(text).toString('base64')

function exportPlan(over: Partial<MemberExportResult> = {}): MemberExportResult {
  return { size: readable.length, sections: ['preferences'], preferences: 1, notes: 0, note_workspaces: 0, scan: { scanner: 'gitleaks', version: '8.30.1' }, left_out: [], never_included: ['agent logins'], ...over }
}

function signInsList(over: Partial<MemberSignInsExportResult> = {}): MemberSignInsExportResult {
  return {
    inventory: 'inventory-1',
    sign_ins: [
      { agent: 'claude', login: 'default', kind: 'subscription', account: 'max, ada@example.com', moves: true, dropped: 2 },
      { agent: 'codex', login: 'default', kind: 'API key' },
    ],
    left_out: [
      { item: 'copilot', reason: 'no list of its fields exists yet; sign in again on the other server' },
      { item: 'your commit signing key', reason: 'cloudfield github connect makes a new one there' },
    ],
    never_included: ['accounts teammates share with you', 'workspace secrets', "the server's keys"],
    ...over,
  }
}

function sealedResult(over: Partial<MemberSignInsExportResult> = {}): MemberSignInsExportResult {
  return signInsList({ content_base64: b64(sealed), size: sealed.length, sha256: sealedSum, ...over })
}

/** The made passphrase, set in one code element with a break chance after each hyphen. */
const madeWords = (_: string, el: Element | null) => el?.tagName === 'CODE' && /^[a-z]+(-[a-z]+){9}$/.test(el.textContent ?? '')
const exported = /^cloudfield-export-\d{4}-\d{2}-\d{2}\.json$/
const logins = /^cloudfield-logins-\d{4}-\d{2}-\d{2}\.age$/

afterEach(() => {
  vi.restoreAllMocks()
  vi.unstubAllGlobals()
  Reflect.deleteProperty(window, 'isSecureContext')
  window.history.replaceState(null, '', '/')
})

type Answer = { status?: number; body: unknown }

/** The real API client against a fetch that answers as cloudfield gui does, by method. */
function gateway(answers: Record<string, (params: Record<string, unknown>) => Answer>) {
  const fetch = vi.fn(async (url: string, init: RequestInit) => {
    const method = url.replace('/api/v1/', '')
    const answer = answers[method]?.(JSON.parse(String(init.body))) ?? { body: { entries: [] } }
    return new Response(JSON.stringify(answer.body), { status: answer.status ?? 200, headers: { 'content-type': 'application/json' } })
  })
  vi.stubGlobal('fetch', fetch)
  return fetch
}

const refusedWith = (code: number, message: string): Answer => ({ status: code === -32004 ? 503 : 500, body: { error: { code, message } } })

/** Whether leaving the page now would ask first. */
function leaveAsks(): boolean {
  const event = new Event('beforeunload', { cancelable: true })
  window.dispatchEvent(event)
  return event.defaultPrevented
}

beforeEach(() => {
  vi.clearAllMocks()
  useStore.setState({ ...useStore.getInitialState(), info: serverInfo, members: { [alice.id]: alice, [bob.id]: bob }, capabilities: { gateway: 'remote', methods: ['*'], ws: [] } }, true)
})

async function openExport(client: ReturnType<typeof fakeApi>) {
  render(<PortableSection client={client} onImported={() => {}} />)
  await userEvent.click(screen.getByRole('button', { name: 'Export…' }))
  return screen.findByRole('dialog', { name: 'Export' })
}

describe('sign-ins export', () => {
  it('lists the sign-ins only once ticked, makes a passphrase shown until the dialog closes, and saves the sealed file from its own button', async () => {
    const memberExport = vi.fn(async (p: { dry_run?: boolean }) => (p.dry_run ? exportPlan() : exportPlan({ content_base64: b64(readable), sha256: readableSum })))
    const memberSignInsExport = vi.fn(async (p: { dry_run?: boolean }) => (p.dry_run ? signInsList() : sealedResult({ slack_error: 'channel_not_found', panel_error: 'publish the assistant panel notice: bus closed' })))
    const dialog = await openExport(fakeApi({ memberExport, memberSignInsExport }))
    const box = within(dialog).getByRole('checkbox', { name: /Sign-ins/ })
    expect(box.getAttribute('aria-checked')).toBe('false')
    expect(memberSignInsExport).not.toHaveBeenCalled()

    await userEvent.click(box)
    expect(memberSignInsExport).toHaveBeenCalledWith({ dry_run: true })
    const rows = await within(dialog).findByRole('list', { name: 'Sign-ins in the file' })
    expect(within(rows).getAllByRole('listitem').map((r) => r.textContent)).toEqual([
      'claude / defaultsubscription, max, ada@example.com2 other fields of its file left out, never copiedMoves',
      'codex / defaultAPI keyCopy',
    ])
    const leftOut = within(dialog).getByRole('list', { name: 'Left out' })
    expect(within(leftOut).getAllByRole('listitem').map((l) => l.textContent)).toEqual([
      'Copilot: no list of its fields exists yet; sign in again on the other server',
      'Your commit signing key: cloudfield github connect makes a new one there',
    ])
    expect([...leftOut.querySelectorAll('code')].map((c) => c.textContent)).toEqual(['cloudfield github connect'])
    expect(dialog.textContent).toContain("Never included: accounts teammates share with you, workspace secrets, the server's keys.")
    expect(dialog.textContent).toContain('Cloudfield cannot check whose account a subscription login is.')
    expect(within(dialog).getByText('Type a passphrase twice, or select Make one for me.')).toBeDefined()
    expect(within(dialog).getByRole('button', { name: 'Download both files' }).hasAttribute('disabled')).toBe(true)

    await userEvent.click(within(dialog).getByRole('button', { name: 'Make one for me' }))
    const words = within(dialog).getByText(madeWords)
    const made = words.textContent!
    expect(words.querySelectorAll('wbr')).toHaveLength(9)
    expect(dialog.textContent).toContain('Write it down. Without it the file cannot be opened, by you or by Cloudfield.')
    await userEvent.click(within(dialog).getByRole('button', { name: 'Download both files' }))

    const save = await within(dialog).findByRole('button', { name: 'Save the sign-ins file' })
    expect(saveFile).toHaveBeenCalledOnce()
    expect(memberExport).toHaveBeenLastCalledWith({ only: ['preferences', 'notes', 'recipe'], recipe: true })
    expect(memberSignInsExport).toHaveBeenLastCalledWith({ passphrase: made, inventory: 'inventory-1' })
    await userEvent.click(save)
    expect(vi.mocked(saveFile).mock.calls.map((c) => c[1])).toEqual([expect.stringMatching(exported), expect.stringMatching(logins)])
    expect(await (vi.mocked(saveFile).mock.calls[1]![0] as Blob).text()).toBe(sealed)
    expect(dialog.textContent).toContain(made)
    await userEvent.click(within(dialog).getByRole('button', { name: 'Save the sign-ins file again' }))
    expect(saveFile).toHaveBeenCalledTimes(3)
    expect(memberSignInsExport).toHaveBeenCalledTimes(2)
    await userEvent.click(within(dialog).getByRole('button', { name: 'Done' }))
    const status = await screen.findByRole('status')
    expect(status.textContent).toContain(readableSum)
    expect(status.textContent).toMatch(/Download started for cloudfield-logins-\d{4}-\d{2}-\d{2}\.age/)
    expect(status.textContent).toContain(sealedSum)
    expect(screen.getAllByRole('alert').map((a) => a.textContent)).toEqual(['Slack notice failed: channel_not_found', 'Assistant panel notice failed: publish the assistant panel notice: bus closed'])
    expect(document.body.textContent).not.toContain(made)
    expect(JSON.stringify({ ...localStorage }) + JSON.stringify({ ...sessionStorage }) + window.location.href).not.toContain(made)

    await userEvent.click(screen.getByRole('button', { name: 'Export…' }))
    const again = await screen.findByRole('dialog', { name: 'Export' })
    expect(within(again).getByRole('checkbox', { name: /Sign-ins/ }).getAttribute('aria-checked')).toBe('false')
  })

  it('takes a typed passphrase only at 15 characters and the same twice', async () => {
    const memberExport = vi.fn(async (p: { dry_run?: boolean }) => (p.dry_run ? exportPlan() : exportPlan({ content_base64: b64(readable), sha256: readableSum })))
    const memberSignInsExport = vi.fn(async (p: { dry_run?: boolean }) => (p.dry_run ? signInsList() : sealedResult()))
    const dialog = await openExport(fakeApi({ memberExport, memberSignInsExport }))
    await userEvent.click(within(dialog).getByRole('checkbox', { name: /Sign-ins/ }))
    const [first, second] = [await within(dialog).findByLabelText('Passphrase'), within(dialog).getByLabelText('Again')]
    const download = within(dialog).getByRole('button', { name: 'Download both files' })
    await userEvent.type(first!, 'too-short')
    await userEvent.type(second!, 'too-short')
    expect(dialog.textContent).toContain('A passphrase you type needs at least 15 characters, a floor that does not stop guessing on a stolen file.')
    // The length rule stays out of Again's line, so typing there moves neither field.
    expect(second!.getAttribute('aria-invalid')).toBeNull()
    expect(download.hasAttribute('disabled')).toBe(true)
    await userEvent.type(first!, '-but-long-now')
    expect(dialog.textContent).toContain('The two passphrases differ.')
    expect(second!.getAttribute('aria-invalid')).toBe('true')
    await userEvent.type(second!, '-but-long-now')
    expect(download.hasAttribute('disabled')).toBe(false)
    await userEvent.click(download)
    await waitFor(() => expect(memberSignInsExport).toHaveBeenLastCalledWith({ passphrase: 'too-short-but-long-now', inventory: 'inventory-1' }))
  })

  it('shows the server’s refusal of a changed list, keeps the readable file and fetches only the sign-ins file again', async () => {
    const pass = 'made-up-passphrase-of-this-test'
    const memberExport = vi.fn(async (p: { dry_run?: boolean }) => (p.dry_run ? exportPlan() : exportPlan({ content_base64: b64(readable), sha256: readableSum })))
    let lists = 0
    const memberSignInsExport = vi.fn(async (p: { dry_run?: boolean }) => (p.dry_run ? signInsList({ inventory: `inventory-${++lists}` }) : sealedResult()))
    memberSignInsExport.mockImplementationOnce(async () => signInsList({ inventory: `inventory-${++lists}` }))
    memberSignInsExport.mockImplementationOnce(async () => {
      throw new ApiError(409, 'member.signins.export: your sign-ins changed since the list; run the export again', -32003)
    })
    const dialog = await openExport(fakeApi({ memberExport, memberSignInsExport }))
    await userEvent.click(within(dialog).getByRole('checkbox', { name: /Sign-ins/ }))
    await userEvent.type(await within(dialog).findByLabelText('Passphrase'), pass)
    await userEvent.type(within(dialog).getByLabelText('Again'), pass)
    await userEvent.click(within(dialog).getByRole('button', { name: 'Download both files' }))

    const alert = await within(dialog).findByRole('alert')
    expect(alert.textContent).toMatch(/^your sign-ins changed since the list; run the export again; the download of cloudfield-export-\d{4}-\d{2}-\d{2}\.json started; no sign-ins file was returned$/)
    expect(alert.textContent).not.toContain(pass)
    expect(saveFile).toHaveBeenCalledOnce()
    await waitFor(() => expect(memberSignInsExport).toHaveBeenLastCalledWith({ dry_run: true }))
    await userEvent.click(await within(dialog).findByRole('button', { name: 'Make the sign-ins file' }))
    await userEvent.click(await within(dialog).findByRole('button', { name: 'Save the sign-ins file' }))
    expect(saveFile).toHaveBeenCalledTimes(2)
    expect(memberExport.mock.calls.filter(([p]) => !p.dry_run)).toHaveLength(1)
    expect(memberSignInsExport).toHaveBeenLastCalledWith({ passphrase: pass, inventory: 'inventory-2' })
  })

  it('cannot be closed, and warns before the page is left, while the sign-ins file is being made or is unsaved', async () => {
    const seal = Promise.withResolvers<MemberSignInsExportResult>()
    const memberExport = vi.fn(async (p: { dry_run?: boolean }) => (p.dry_run ? exportPlan() : exportPlan({ content_base64: b64(readable), sha256: readableSum })))
    const memberSignInsExport = vi.fn(async (p: { dry_run?: boolean }) => (p.dry_run ? signInsList() : seal.promise))
    const dialog = await openExport(fakeApi({ memberExport, memberSignInsExport }))
    await userEvent.click(within(dialog).getByRole('checkbox', { name: /Sign-ins/ }))
    await userEvent.click(await within(dialog).findByRole('button', { name: 'Make one for me' }))
    await userEvent.click(within(dialog).getByRole('button', { name: 'Download both files' }))
    await waitFor(() => expect(memberSignInsExport).toHaveBeenCalledTimes(2))
    expect(within(dialog).getByRole('button', { name: 'Cancel' }).hasAttribute('disabled')).toBe(true)
    fireEvent.keyDown(dialog, { key: 'Escape' })
    expect(screen.getByRole('dialog', { name: 'Export' })).toBe(dialog)
    expect(leaveAsks()).toBe(true)
    seal.resolve(sealedResult())
    expect(await within(dialog).findByRole('button', { name: 'Save the sign-ins file' })).toBeDefined()
    fireEvent.keyDown(dialog, { key: 'Escape' })
    expect(within(dialog).queryByRole('button', { name: 'Close' })).toBeNull()
    expect(screen.getByRole('dialog', { name: 'Export' })).toBe(dialog)
    expect(leaveAsks()).toBe(true)
    await userEvent.click(within(dialog).getByRole('button', { name: 'Done' }))
    expect(screen.queryByRole('dialog')).toBeNull()
    expect(leaveAsks()).toBe(false)
  })

  it('lists again after a failed list, and lets Sign-ins be unticked once the readable file is saved', async () => {
    const memberExport = vi.fn(async (p: { dry_run?: boolean }) => (p.dry_run ? exportPlan() : exportPlan({ content_base64: b64(readable), sha256: readableSum })))
    const memberSignInsExport = vi.fn(async (p: { dry_run?: boolean }) => (p.dry_run ? signInsList() : sealedResult()))
    memberSignInsExport.mockImplementationOnce(async () => signInsList())
    memberSignInsExport.mockImplementationOnce(async () => {
      throw new ApiError(409, 'member.signins.export: your sign-ins changed since the list; run the export again', -32003)
    })
    memberSignInsExport.mockImplementationOnce(async () => {
      throw new ApiError(503, 'server unreachable: connection reset', -32004)
    })
    const auditList = vi.fn(async () => ({ entries: [] }))
    render(<PortableSection client={fakeApi({ memberExport, memberSignInsExport, auditList })} onImported={() => {}} />)
    await userEvent.click(screen.getByRole('button', { name: 'Export…' }))
    const dialog = await screen.findByRole('dialog', { name: 'Export' })
    await userEvent.click(within(dialog).getByRole('checkbox', { name: /Sign-ins/ }))
    await userEvent.click(await within(dialog).findByRole('button', { name: 'Make one for me' }))
    await userEvent.click(within(dialog).getByRole('button', { name: 'Download both files' }))
    expect((await within(dialog).findByText('server unreachable: connection reset')).textContent).toBe('server unreachable: connection reset')
    await userEvent.click(within(dialog).getByRole('button', { name: 'List again' }))
    expect(await within(dialog).findByRole('button', { name: 'Make the sign-ins file' })).toBeDefined()
    await userEvent.click(within(dialog).getByRole('checkbox', { name: /Sign-ins/ }))
    const reads = auditList.mock.calls.length
    await userEvent.click(within(dialog).getByRole('button', { name: 'Done' }))
    expect(screen.queryByRole('dialog')).toBeNull()
    await waitFor(() => expect(auditList.mock.calls.length).toBe(reads + 2))
    expect((await screen.findByRole('status')).textContent).toContain(readableSum)
    expect(memberExport.mock.calls.filter(([p]) => !p.dry_run)).toHaveLength(1)
  })

  it.each([
    ['nothing else to export', { preferences: 0, notes: 0 }, [] as RegExp[]],
    ['every readable section unticked', {}, [/Preferences/, /notes/, /Environment recipe/]],
  ])('exports sign-ins alone, with no readable file, when there is %s', async (_, held, untick) => {
    const memberExport = vi.fn(async (p: { dry_run?: boolean }) => (p.dry_run ? exportPlan(held) : exportPlan({ ...held, content_base64: b64(readable), sha256: readableSum })))
    const memberSignInsExport = vi.fn(async (p: { dry_run?: boolean }) => (p.dry_run ? signInsList() : sealedResult()))
    const dialog = await openExport(fakeApi({ memberExport, memberSignInsExport }))
    await within(dialog).findByRole('button', { name: untick.length ? 'Download' : 'Nothing to export yet' })
    for (const name of untick) await userEvent.click(within(dialog).getByRole('checkbox', { name }))
    expect(within(dialog).getByRole('button', { name: 'Nothing to export yet' }).hasAttribute('disabled')).toBe(true)
    await userEvent.click(within(dialog).getByRole('checkbox', { name: /Sign-ins/ }))
    expect(await within(dialog).findByText('Type a passphrase twice, or select Make one for me.')).toBeDefined()
    await userEvent.click(await within(dialog).findByRole('button', { name: 'Make one for me' }))
    await userEvent.click(within(dialog).getByRole('button', { name: 'Make the sign-ins file' }))
    await userEvent.click(await within(dialog).findByRole('button', { name: 'Save the sign-ins file' }))
    expect(vi.mocked(saveFile).mock.calls.map(([, name]) => name)).toEqual([expect.stringMatching(logins)])
    expect(memberExport.mock.calls.filter(([p]) => !p.dry_run)).toHaveLength(0)
    await userEvent.click(within(dialog).getByRole('button', { name: 'Done' }))
    const status = await screen.findByRole('status')
    expect(status.textContent).toContain(sealedSum)
    expect(status.textContent).not.toContain('Saved cloudfield-export')
  })

  it('copies the made words without ever putting them in a toast', async () => {
    const memberExport = vi.fn(async () => exportPlan())
    const memberSignInsExport = vi.fn(async () => signInsList())
    const toasts = [vi.spyOn(toast, 'error'), vi.spyOn(toast, 'info'), vi.spyOn(toast, 'success'), vi.spyOn(toast, 'warning')]
    const writeText = vi.fn(async () => {
      throw new Error('denied')
    })
    Object.defineProperty(navigator, 'clipboard', { value: { writeText }, configurable: true })
    const dialog = await openExport(fakeApi({ memberExport, memberSignInsExport }))
    await userEvent.click(within(dialog).getByRole('checkbox', { name: /Sign-ins/ }))
    await userEvent.click(await within(dialog).findByRole('button', { name: 'Make one for me' }))
    await userEvent.click(within(dialog).getByRole('button', { name: 'Copy' }))
    expect(await within(dialog).findByText('Selected; press Ctrl+C to copy.')).toBeDefined()
    expect(writeText).toHaveBeenCalledOnce()
    for (const t of toasts) expect(t).not.toHaveBeenCalled()
  })

  it('asks for no passphrase on a page that is not a secure context', async () => {
    Object.defineProperty(window, 'isSecureContext', { value: false, configurable: true })
    const memberExport = vi.fn(async () => exportPlan())
    const memberSignInsExport = vi.fn(async () => signInsList())
    const dialog = await openExport(fakeApi({ memberExport, memberSignInsExport }))
    await userEvent.click(within(dialog).getByRole('checkbox', { name: /Sign-ins/ }))
    expect((await within(dialog).findByRole('alert')).textContent).toContain('This page is not a secure context (plain HTTP)')
    expect(within(dialog).queryByLabelText('Passphrase')).toBeNull()
    expect(within(dialog).queryByRole('button', { name: 'Make one for me' })).toBeNull()
    expect(within(dialog).getByRole('button', { name: 'Download both files' }).hasAttribute('disabled')).toBe(true)
  })

  it('offers no sign-ins on a server without the method', async () => {
    useStore.setState({ capabilities: { gateway: 'remote', methods: ['member.export', 'member.import'], ws: [] } })
    const memberExport = vi.fn(async () => exportPlan())
    const dialog = await openExport(fakeApi({ memberExport }))
    await within(dialog).findByText('1 preference')
    expect(within(dialog).queryByRole('checkbox', { name: /Sign-ins/ })).toBeNull()
    expect(screen.getByLabelText('Export file to import').getAttribute('accept')).toBe('.json,application/json')
  })
})

function importPreview(over: Partial<MemberSignInsImportResult> = {}): MemberSignInsImportResult {
  return {
    sha256: sealedSum,
    plan: 'plan-1',
    exported_at: '2026-12-03T10:00:00Z',
    format: 1,
    sign_ins: [
      { agent: 'claude', login: 'imported', kind: 'subscription', account: 'max, ada@example.com', moves: true, outcome: 'add' },
      { agent: 'codex', login: 'default', kind: 'API key', outcome: 'skip', reason: 'sign in again here: in cloudfield terminal, run codex login --with-api-key, which reads the key from stdin' },
    ],
    sign_in_again: ['codex'],
    ...over,
  }
}

async function pick(client: ReturnType<typeof fakeApi>, file = new File([sealed], 'cloudfield-logins-2026-12-03.age')) {
  render(<PortableSection client={client} onImported={() => {}} />)
  await userEvent.upload(screen.getByLabelText('Export file to import'), file)
  return screen.findByRole('dialog', { name: 'Import sign-ins' })
}

describe('sign-ins import', () => {
  it('asks the passphrase, shows the server’s preview as it returns it, then imports with the plan and sums up', async () => {
    const pass = 'made-up-passphrase-of-this-test'
    const memberSignInsImport = vi.fn(async (p: { dry_run?: boolean }) => (p.dry_run ? importPreview() : importPreview({ slack_error: 'channel_not_found', panel_error: 'publish the assistant panel notice: bus closed' })))
    const memberImport = vi.fn()
    const dialog = await pick(fakeApi({ memberSignInsImport, memberImport }))
    await userEvent.type(within(dialog).getByLabelText('Passphrase'), pass)
    await userEvent.click(within(dialog).getByRole('button', { name: 'Preview' }))
    expect(memberSignInsImport).toHaveBeenCalledWith({ content_base64: b64(sealed), passphrase: pass, dry_run: true }, expect.any(AbortSignal))
    const rows = await within(dialog).findByRole('list', { name: 'Sign-ins in the file' })
    expect(within(rows).getAllByRole('listitem').map((r) => r.textContent)).toEqual([
      'claude / importedsubscription; the file says max, ada@example.comWould add as login "imported", not sharedMoves',
      'codex / defaultAPI keyWould skip: sign in again here: in cloudfield terminal, run codex login --with-api-key, which reads the key from stdin',
    ])
    expect([...rows.querySelectorAll('code')].map((c) => c.textContent)).toEqual(['cloudfield terminal', 'codex login --with-api-key'])
    expect(dialog.textContent).toContain('From cloudfield-logins-2026-12-03.age, exported 2026-12-03, format 1.')
    expect(within(dialog).getByText(sealedSum).tagName).toBe('CODE')
    expect(within(dialog).getByRole('button', { name: "Copy the sign-ins file's SHA-256" })).toBeDefined()
    expect(dialog.textContent).toContain('Sign in again here: codex.')
    expect(within(dialog).getByRole('status').textContent).toBe('Import only a file you made: a sign-in from someone else runs your sessions on their account.')

    await userEvent.click(within(dialog).getByRole('button', { name: 'Import 1 sign-in' }))
    expect(memberSignInsImport).toHaveBeenLastCalledWith({ content_base64: b64(sealed), passphrase: pass, plan: 'plan-1' })
    await within(dialog).findByText('Added as logins: imported (claude).')
    expect(dialog.textContent).toContain('Moved here: claude imported. The vendor replaces these at each refresh, so each works on one server at a time: stop using them on the old server.')
    expect(within(dialog).getAllByRole('alert').map((a) => a.textContent)).toEqual(['Slack notice failed: channel_not_found', 'Assistant panel notice failed: publish the assistant panel notice: bus closed'])
    expect(memberImport).not.toHaveBeenCalled()
    await userEvent.click(within(dialog).getByRole('button', { name: 'Close' }))
    expect(screen.queryByRole('dialog')).toBeNull()
    expect(document.body.innerHTML).not.toContain(pass)
  })

  it('says a Linear key is saved as your Linear key, not added as a login', async () => {
    const signIns = [importPreview().sign_ins[0], { agent: 'linear', login: 'default', kind: 'API key', outcome: 'add' } as const]
    const memberSignInsImport = vi.fn(async (_p: { dry_run?: boolean }) => importPreview({ sign_ins: signIns, sign_in_again: [] }))
    const dialog = await pick(fakeApi({ memberSignInsImport }))
    await userEvent.type(within(dialog).getByLabelText('Passphrase'), 'made-up-passphrase-of-this-test')
    await userEvent.click(within(dialog).getByRole('button', { name: 'Preview' }))
    const rows = await within(dialog).findByRole('list', { name: 'Sign-ins in the file' })
    expect(within(rows).getAllByRole('listitem')[1].textContent).toBe('linear / defaultAPI keyWould save as your Linear key')
    await userEvent.click(within(dialog).getByRole('button', { name: 'Import 2 sign-ins' }))
    await within(dialog).findByText('Added as logins: imported (claude).')
    expect(within(within(dialog).getByRole('list', { name: 'Sign-ins in the file' })).getAllByRole('listitem')[1].textContent).toBe('linear / defaultAPI keySaved as your Linear key')
  })

  it('reads the Linear status again after the import saves a Linear key', async () => {
    useStore.setState({ linear: { connected: false }, capabilities: { gateway: 'test', methods: ['*'], ws: [] } })
    const signIns = [importPreview().sign_ins[0], { agent: 'linear', login: 'default', kind: 'API key', outcome: 'add' } as const]
    const memberSignInsImport = vi.fn(async (_p: { dry_run?: boolean }) => importPreview({ sign_ins: signIns, sign_in_again: [] }))
    const linearStatus = vi.fn(async () => ({ connected: true, name: 'Ada Lovelace' }))
    const dialog = await pick(fakeApi({ memberSignInsImport, linearStatus }))
    await userEvent.type(within(dialog).getByLabelText('Passphrase'), 'made-up-passphrase-of-this-test')
    await userEvent.click(within(dialog).getByRole('button', { name: 'Preview' }))
    await userEvent.click(await within(dialog).findByRole('button', { name: 'Import 2 sign-ins' }))
    await within(dialog).findByText('Added as logins: imported (claude).')
    await waitFor(() => expect(useStore.getState().linear).toEqual({ connected: true, name: 'Ada Lovelace' }))
  })

  it('names Settings > Connections > Linear when a lost reply may have saved a Linear key', async () => {
    const signIns = [importPreview().sign_ins[0], { agent: 'linear', login: 'default', kind: 'API key', outcome: 'add' } as const]
    const memberSignInsImport = vi.fn(async (p: { dry_run?: boolean }) => {
      if (p.dry_run) return importPreview({ sign_ins: signIns, sign_in_again: [] })
      throw new ApiError(503, 'member.signins.import: server unreachable: connection reset', -32004)
    })
    const dialog = await pick(fakeApi({ memberSignInsImport }))
    await userEvent.type(within(dialog).getByLabelText('Passphrase'), 'made-up-passphrase-of-this-test')
    await userEvent.click(within(dialog).getByRole('button', { name: 'Preview' }))
    await userEvent.click(await within(dialog).findByRole('button', { name: 'Import 2 sign-ins' }))
    expect((await within(dialog).findByRole('alert')).textContent).toContain('check your logins in Settings > Agents, your Linear key in Settings > Connections > Linear and the Last sign-ins import line')
  })

  it('shows a wrong passphrase and a changed plan in the server’s words, and previews again', async () => {
    const memberSignInsImport = vi.fn(async (_p: { dry_run?: boolean }) => importPreview())
    memberSignInsImport.mockRejectedValueOnce(new ApiError(400, 'member.signins.import: the passphrase is wrong or the file is damaged', -32602))
    const dialog = await pick(fakeApi({ memberSignInsImport }))
    await userEvent.type(within(dialog).getByLabelText('Passphrase'), 'not-the-passphrase')
    await userEvent.click(within(dialog).getByRole('button', { name: 'Preview' }))
    expect((await within(dialog).findByRole('alert')).textContent).toBe('the passphrase is wrong or the file is damaged')
    await userEvent.click(within(dialog).getByRole('button', { name: 'Preview' }))
    await within(dialog).findByRole('list', { name: 'Sign-ins in the file' })

    memberSignInsImport.mockRejectedValueOnce(new ApiError(409, 'member.signins.import: what this server would do changed since the preview, so nothing was imported; run the import again to see the new preview', -32003))
    await userEvent.click(within(dialog).getByRole('button', { name: 'Import 1 sign-in' }))
    expect((await within(dialog).findByRole('alert')).textContent).toContain('what this server would do changed since the preview, so nothing was imported')
    expect(within(dialog).getByRole('button', { name: 'Import 1 sign-in' }).hasAttribute('disabled')).toBe(true)
    await userEvent.click(within(dialog).getByRole('button', { name: 'Preview again' }))
    await waitFor(() => expect(memberSignInsImport.mock.lastCall?.[0]).toMatchObject({ dry_run: true }))
    await waitFor(() => expect(within(dialog).getByRole('button', { name: 'Import 1 sign-in' }).hasAttribute('disabled')).toBe(false))
  })

  it('stops a preview on Cancel, keeps a write open and warns before leaving until it answers, and says a lost reply leaves the outcome unknown', async () => {
    const pending = Promise.withResolvers<MemberSignInsImportResult>()
    let signal: AbortSignal | undefined
    const memberSignInsImport = vi.fn((_: unknown, s?: AbortSignal) => {
      signal = s
      return pending.promise
    })
    const dialog = await pick(fakeApi({ memberSignInsImport }))
    await userEvent.type(within(dialog).getByLabelText('Passphrase'), 'made-up-passphrase-of-this-test')
    await userEvent.click(within(dialog).getByRole('button', { name: 'Preview' }))
    await userEvent.click(within(dialog).getByRole('button', { name: 'Cancel' }))
    expect(screen.queryByRole('dialog')).toBeNull()
    expect(signal?.aborted).toBe(true)

    const write = Promise.withResolvers<MemberSignInsImportResult>()
    memberSignInsImport.mockImplementation(async (p: unknown) => ((p as { dry_run?: boolean }).dry_run ? importPreview() : write.promise))
    await userEvent.upload(screen.getByLabelText('Export file to import'), new File([sealed], 'cloudfield-logins-2026-12-04.age'))
    const again = await screen.findByRole('dialog', { name: 'Import sign-ins' })
    await userEvent.type(within(again).getByLabelText('Passphrase'), 'made-up-passphrase-of-this-test')
    await userEvent.click(within(again).getByRole('button', { name: 'Preview' }))
    await userEvent.click(await within(again).findByRole('button', { name: 'Import 1 sign-in' }))
    expect(within(again).getByRole('button', { name: 'Cancel' }).hasAttribute('disabled')).toBe(true)
    fireEvent.keyDown(again, { key: 'Escape' })
    expect(screen.getByRole('dialog', { name: 'Import sign-ins' })).toBe(again)
    expect(leaveAsks()).toBe(true)
    write.reject(new ApiError(503, 'member.signins.import: server unreachable: connection reset', -32004))
    const alert = await within(again).findByRole('alert')
    expect(alert.textContent).toContain('server unreachable: connection reset. No answer arrived, so whether the import went ahead is unknown')
    expect(alert.textContent).not.toContain('nothing was imported')
    expect(leaveAsks()).toBe(false)
    expect(within(again).getByRole('button', { name: 'Import 1 sign-in' }).hasAttribute('disabled')).toBe(true)
  })

  it('asks for no passphrase on a page that is not a secure context', async () => {
    Object.defineProperty(window, 'isSecureContext', { value: false, configurable: true })
    const memberSignInsImport = vi.fn()
    const dialog = await pick(fakeApi({ memberSignInsImport }))
    expect(within(dialog).getByRole('alert').textContent).toContain('This page is not a secure context (plain HTTP)')
    expect(within(dialog).queryByLabelText('Passphrase')).toBeNull()
  })

  it('reads the Last line again on leaving after a refused import, which may be audited already', async () => {
    const memberSignInsImport = vi.fn(async (p: { dry_run?: boolean }) => {
      if (p.dry_run) return importPreview()
      throw new ApiError(403, 'member.signins.import: you may not launch sessions; nothing was imported', -32001)
    })
    const auditList = vi.fn(async () => ({ entries: [] }))
    const dialog = await pick(fakeApi({ memberSignInsImport, auditList }))
    await userEvent.type(within(dialog).getByLabelText('Passphrase'), 'made-up-passphrase-of-this-test')
    await userEvent.click(within(dialog).getByRole('button', { name: 'Preview' }))
    await userEvent.click(await within(dialog).findByRole('button', { name: 'Import 1 sign-in' }))
    expect((await within(dialog).findByRole('alert')).textContent).toContain('you may not launch sessions; nothing was imported')
    const reads = auditList.mock.calls.length
    await userEvent.click(within(dialog).getByRole('button', { name: 'Cancel' }))
    await waitFor(() => expect(auditList.mock.calls.length).toBe(reads + 2))
  })

  it('refuses a file over 1 MiB before reading it', async () => {
    const memberSignInsImport = vi.fn()
    const dialog = await pick(fakeApi({ memberSignInsImport }), new File([new Uint8Array((1 << 20) + 1)], 'big.age'))
    expect(within(dialog).getByRole('alert').textContent).toBe('big.age is over the 1048576-byte limit of a sign-ins file')
    expect(within(dialog).queryByLabelText('Passphrase')).toBeNull()
    expect(memberSignInsImport).not.toHaveBeenCalled()
  })
})

function entry(over: Partial<AuditEntry>): AuditEntry {
  return { seq: 1, at: '2026-12-03T10:00:00Z', member_id: alice.id, via: 'cli', method: 'member.signins.export', target: sealedSum, outcome: 'ok', security: true, ...over }
}

describe('under cloudfield gui', () => {
  const pass = 'made-up-passphrase-of-this-test'
  const link = { server_configured: true, linked: false, addr: 'a.example:2222', user: 'u', repo: '' }
  beforeEach(() => useStore.setState({ capabilities: { gateway: 'local', methods: ['*'], ws: [], local: ['link.status'] } }))

  it('binds each call that carries the passphrase to the link the dialog opened against, and shows the refusal after a relink', async () => {
    const localLinkStatus = vi.fn(async () => ({ ...link, link_key: 'key-a' }))
    const memberExport = vi.fn(async (p: { dry_run?: boolean }) => (p.dry_run ? exportPlan() : exportPlan({ content_base64: b64(readable), sha256: readableSum })))
    const memberSignInsExport = vi.fn(async (p: { dry_run?: boolean }) => {
      if (p.dry_run) return signInsList()
      throw new ApiError(409, 'member.signins.export: cloudfield gui now points at another server than the one this dialog opened against, so nothing was sent; close the dialog and open it again', -32002)
    })
    const memberSignInsImport = vi.fn(async (_: { gateway_link?: string }) => importPreview())
    const dialog = await openExport(fakeApi({ localLinkStatus, memberExport, memberSignInsExport, memberSignInsImport }))
    await userEvent.click(within(dialog).getByRole('checkbox', { name: /Sign-ins/ }))
    await userEvent.click(await within(dialog).findByRole('button', { name: 'Make one for me' }))
    await userEvent.click(within(dialog).getByRole('button', { name: 'Download both files' }))
    expect((await within(dialog).findByRole('alert')).textContent).toContain('cloudfield gui now points at another server than the one this dialog opened against, so nothing was sent; close the dialog and open it again')
    expect(memberSignInsExport).toHaveBeenLastCalledWith({ passphrase: expect.any(String), inventory: 'inventory-1', gateway_link: 'key-a' })
    await userEvent.click(within(dialog).getByRole('button', { name: 'Cancel' }))

    await userEvent.upload(screen.getByLabelText('Export file to import'), new File([sealed], 'cloudfield-logins-2026-12-03.age'))
    const importing = await screen.findByRole('dialog', { name: 'Import sign-ins' })
    await userEvent.type(within(importing).getByLabelText('Passphrase'), pass)
    await userEvent.click(within(importing).getByRole('button', { name: 'Preview' }))
    await userEvent.click(await within(importing).findByRole('button', { name: 'Import 1 sign-in' }))
    expect(memberSignInsImport.mock.calls.map(([p]) => p.gateway_link)).toEqual(['key-a', 'key-a'])
  })

  it.each([
    ['cannot read link.status', async () => {
      throw new ApiError(503, 'link.status: server unreachable: connection refused', -32004)
    }, 'server unreachable: connection refused; without the server cloudfield gui reaches, the dashboard sends no passphrase'],
    ['is too old to name its link', async () => link, 'link.status has no link_key'],
  ])('sends no passphrase when the gateway %s', async (_, localLinkStatus, words) => {
    const memberExport = vi.fn(async () => exportPlan())
    const memberSignInsExport = vi.fn(async (_: { dry_run?: boolean }) => signInsList())
    const memberSignInsImport = vi.fn(async (_: { gateway_link?: string }) => importPreview())
    const dialog = await openExport(fakeApi({ localLinkStatus: vi.fn(localLinkStatus), memberExport, memberSignInsExport, memberSignInsImport }))
    await userEvent.click(within(dialog).getByRole('checkbox', { name: /Sign-ins/ }))
    expect((await within(dialog).findByRole('alert')).textContent).toContain(words)
    expect(within(dialog).queryByRole('button', { name: 'Make one for me' })).toBeNull()
    expect(within(dialog).getByRole('button', { name: 'Download both files' }).hasAttribute('disabled')).toBe(true)
    await userEvent.click(within(dialog).getByRole('button', { name: 'Cancel' }))

    await userEvent.upload(screen.getByLabelText('Export file to import'), new File([sealed], 'cloudfield-logins-2026-12-03.age'))
    const importing = await screen.findByRole('dialog', { name: 'Import sign-ins' })
    expect((await within(importing).findByRole('alert')).textContent).toContain(words)
    expect(within(importing).queryByLabelText('Passphrase')).toBeNull()
    expect(memberSignInsImport).not.toHaveBeenCalled()
    expect(memberSignInsExport.mock.calls.every(([p]) => p.dry_run)).toBe(true)
  })
})

describe('through the real API client', () => {
  const pass = 'made-up-passphrase-of-this-test'

  it.each([
    ['a dropped connection', 'server unreachable: ssh: connection reset by peer'],
    ['the gateway watchdog', 'server did not answer member.signins.import within 1m0s'],
  ])('reads %s on an import as an unknown outcome, with no retry', async (_, message) => {
    gateway({ 'member.signins.import': (p) => (p.dry_run ? { body: importPreview() } : refusedWith(-32004, message)) })
    const dialog = await pick(api)
    await userEvent.type(within(dialog).getByLabelText('Passphrase'), pass)
    await userEvent.click(within(dialog).getByRole('button', { name: 'Preview' }))
    await userEvent.click(await within(dialog).findByRole('button', { name: 'Import 1 sign-in' }))
    const alert = await within(dialog).findByRole('alert')
    expect(alert.textContent).toBe(`${message}. No answer arrived, so whether the import went ahead is unknown: check your logins in Settings > Agents and the Last sign-ins import line on Settings > Memory before you import again.`)
    expect(within(dialog).getByRole('button', { name: 'Import 1 sign-in' }).hasAttribute('disabled')).toBe(true)
    expect(within(dialog).queryByRole('button', { name: 'Preview again' })).toBeNull()
  })

  it('lets a definite refusal of an import be retried and previewed again', async () => {
    let writes = 0
    const fetch = gateway({
      'member.signins.import': (p) => {
        if (p.dry_run) return { body: importPreview() }
        return ++writes === 1 ? refusedWith(-32004, 'sign-ins import capacity is busy; retry later') : { body: importPreview() }
      },
    })
    const dialog = await pick(api)
    await userEvent.type(within(dialog).getByLabelText('Passphrase'), pass)
    await userEvent.click(within(dialog).getByRole('button', { name: 'Preview' }))
    await userEvent.click(await within(dialog).findByRole('button', { name: 'Import 1 sign-in' }))
    expect((await within(dialog).findByRole('alert')).textContent).toContain('sign-ins import capacity is busy; retry later')
    expect(within(dialog).getByRole('button', { name: 'Preview again' })).toBeDefined()
    await userEvent.click(within(dialog).getByRole('button', { name: 'Import 1 sign-in' }))
    await within(dialog).findByText('Added as logins: imported (claude).')
    expect(fetch.mock.calls.filter(([url]) => url === '/api/v1/member.signins.import')).toHaveLength(3)
  })

  it('says a lost export reply may have made the file, and a damaged one arrived', async () => {
    let seals = 0
    gateway({
      'member.export': (p) => ({ body: p.dry_run ? exportPlan() : exportPlan({ content_base64: b64(readable), sha256: readableSum }) }),
      'member.signins.export': (p) => {
        if (p.dry_run) return { body: signInsList() }
        return ++seals === 1 ? refusedWith(-32004, 'server unreachable: ssh: connection reset by peer') : { body: sealedResult({ sha256: 'f'.repeat(64) }) }
      },
    })
    const dialog = await openExport(api)
    await userEvent.click(await within(dialog).findByRole('checkbox', { name: /Sign-ins/ }))
    await userEvent.click(await within(dialog).findByRole('button', { name: 'Make one for me' }))
    await userEvent.click(within(dialog).getByRole('button', { name: 'Download both files' }))
    expect((await within(dialog).findByRole('alert')).textContent).toMatch(/^server unreachable: ssh: connection reset by peer; the download of cloudfield-export-[\d-]+\.json started; no answer arrived, so the server may have made the sign-ins file: the Last sign-ins export line on Settings > Memory shows the time and caller of your latest one, which this attempt may or may not be$/)
    expect(leaveAsks()).toBe(false)
    await userEvent.click(within(dialog).getByRole('button', { name: 'Make the sign-ins file' }))
    await waitFor(() => expect(within(dialog).getByRole('alert').textContent).toMatch(/^the download of cloudfield-export-[\d-]+\.json started; the sign-ins file arrived damaged: its SHA-256 is [0-9a-f]{64}, the server sent f{64}; it was not saved, and its export is in your audit history$/))
    expect(vi.mocked(saveFile)).toHaveBeenCalledOnce()
  })
})

describe('a passphrase', () => {
  it('never reaches an error, a toast or the console on any failing path', async () => {
    const typed = 'made-up-typed-passphrase-of-this-test'
    const toasts = [vi.spyOn(toast, 'error'), vi.spyOn(toast, 'info'), vi.spyOn(toast, 'success'), vi.spyOn(toast, 'warning'), vi.spyOn(toast, 'message')]
    const logs = (['log', 'info', 'warn', 'error', 'debug'] as const).map((level) => vi.spyOn(console, level).mockImplementation(() => {}))
    const seen: string[] = []
    const record = () => {
      seen.push(...screen.queryAllByRole('alert').map((a) => a.textContent ?? ''))
      seen.push(...screen.queryAllByRole('status').map((a) => a.textContent ?? ''))
    }
    const lost = new ApiError(503, 'member.signins.export: server unreachable: connection reset', -32004)
    const refused = new ApiError(500, 'member.signins.export: encrypting failed in this test', -32603)
    const failures = [lost, refused, refused]
    const memberExport = vi.fn(async (p: { dry_run?: boolean }) => (p.dry_run ? exportPlan() : exportPlan({ content_base64: b64(readable), sha256: readableSum })))
    const memberSignInsExport = vi.fn(async (p: { dry_run?: boolean }) => {
      if (p.dry_run) return signInsList()
      throw failures.shift()
    })
    let rejectCopy: (err: Error) => void = () => {}
    const writeText = vi.fn(() => new Promise<void>((_, reject) => {
      rejectCopy = reject
    }))
    Object.defineProperty(navigator, 'clipboard', { value: { writeText }, configurable: true })
    const memberSignInsImport = vi.fn(async (p: { dry_run?: boolean }) => {
      if (!p.dry_run) throw lost
      if (memberSignInsImport.mock.calls.length === 1) throw new ApiError(400, 'member.signins.import: the passphrase is wrong or the file is damaged', -32602)
      return importPreview()
    })
    render(<PortableSection client={fakeApi({ memberExport, memberSignInsExport, memberSignInsImport })} onImported={() => {}} />)

    // Made words: the copy fails, the server refuses, then the reply is lost.
    await userEvent.click(screen.getByRole('button', { name: 'Export…' }))
    let dialog = await screen.findByRole('dialog', { name: 'Export' })
    await userEvent.click(within(dialog).getByRole('checkbox', { name: /Sign-ins/ }))
    await userEvent.click(await within(dialog).findByRole('button', { name: 'Make one for me' }))
    const made = within(dialog).getByText(madeWords).textContent!
    await userEvent.click(within(dialog).getByRole('button', { name: 'Copy' }))
    rejectCopy(new Error(`denied ${made}`))
    await within(dialog).findByText('Selected; press Ctrl+C to copy.')
    await userEvent.click(within(dialog).getByRole('button', { name: 'Download both files' }))
    await within(dialog).findByText(/no answer arrived/)
    record()
    await userEvent.click(within(dialog).getByRole('button', { name: 'Make the sign-ins file' }))
    await within(dialog).findByText(/encrypting failed in this test/)
    record()

    // A copy that completes after the dialog closed.
    await userEvent.click(within(dialog).getByRole('button', { name: 'Copy' }))
    await userEvent.click(within(dialog).getByRole('button', { name: 'Cancel' }))
    rejectCopy(new Error(`denied ${made}`))
    await new Promise((resolve) => setTimeout(resolve, 20))
    record()

    // A typed passphrase, refused by the server.
    await userEvent.click(screen.getByRole('button', { name: 'Export…' }))
    dialog = await screen.findByRole('dialog', { name: 'Export' })
    await userEvent.click(within(dialog).getByRole('checkbox', { name: /Sign-ins/ }))
    await userEvent.type(await within(dialog).findByLabelText('Passphrase'), typed)
    await userEvent.type(within(dialog).getByLabelText('Again'), typed)
    await userEvent.click(within(dialog).getByRole('button', { name: 'Download both files' }))
    await within(dialog).findByRole('alert')
    record()
    await userEvent.click(within(dialog).getByRole('button', { name: 'Cancel' }))

    // Import: a wrong passphrase, then a lost reply to the write.
    await userEvent.upload(screen.getByLabelText('Export file to import'), new File([sealed], 'cloudfield-logins-2026-12-03.age'))
    dialog = await screen.findByRole('dialog', { name: 'Import sign-ins' })
    await userEvent.type(within(dialog).getByLabelText('Passphrase'), typed)
    await userEvent.click(within(dialog).getByRole('button', { name: 'Preview' }))
    await within(dialog).findByText('the passphrase is wrong or the file is damaged')
    record()
    await userEvent.click(within(dialog).getByRole('button', { name: 'Preview' }))
    await userEvent.click(await within(dialog).findByRole('button', { name: 'Import 1 sign-in' }))
    await within(dialog).findByText(/whether the import went ahead is unknown/)
    record()
    await userEvent.click(within(dialog).getByRole('button', { name: 'Cancel' }))

    // A page that is not a secure context takes none.
    Object.defineProperty(window, 'isSecureContext', { value: false, configurable: true })
    await userEvent.upload(screen.getByLabelText('Export file to import'), new File([sealed], 'cloudfield-logins-2026-12-04.age'))
    await screen.findByText(/This page is not a secure context/)
    record()

    const told = JSON.stringify([seen, toast.getHistory(), toasts.map((t) => t.mock.calls), logs.map((l) => l.mock.calls)])
    expect(seen.length).toBeGreaterThan(5)
    expect(told).not.toContain(made)
    expect(told).not.toContain(typed)
    expect(document.body.innerHTML).not.toContain(made)
    expect(document.body.innerHTML).not.toContain(typed)
  })
})

describe('last sign-ins export and import', () => {
  it('reads each from the member’s own security entries, naming how the call came', async () => {
    const at = '2026-12-03T10:00:00Z'
    const auditList = vi.fn(async (p: { method?: string }) => ({
      entries: p.method === 'member.signins.export' ? [entry({ client: 'v1.2.3', at })] : [],
    }))
    render(<PortableSection client={fakeApi({ auditList })} onImported={() => {}} />)
    const when = new Date(at).toLocaleString([], { dateStyle: 'medium', timeStyle: 'short' })
    expect(await screen.findByText(`Last sign-ins export: ${when}, from a Cloudfield client at release v1.2.3`)).toBeDefined()
    expect(screen.getByText('Last sign-ins import: none')).toBeDefined()
    expect(auditList).toHaveBeenCalledWith({ method: 'member.signins.export', security: true, mine: true, limit: 1 })
    expect(auditList).toHaveBeenCalledWith({ method: 'member.signins.import', security: true, mine: true, limit: 1 })
  })

  it('reads both lines again on Refresh', async () => {
    const at = '2026-12-03T10:00:00Z'
    const auditList = vi.fn(async () => ({ entries: [] as AuditEntry[] }))
    render(<PortableSection client={fakeApi({ auditList })} onImported={() => {}} />)
    expect(await screen.findByText('Last sign-ins export: none')).toBeDefined()
    auditList.mockImplementation(async (p?: { method?: string }) => ({ entries: p?.method === 'member.signins.export' ? [entry({ at, via: 'dashboard' })] : [] }))
    await userEvent.click(screen.getByRole('button', { name: 'Refresh' }))
    const when = new Date(at).toLocaleString([], { dateStyle: 'medium', timeStyle: 'short' })
    expect(await screen.findByText(`Last sign-ins export: ${when}, from the dashboard this server hosts`)).toBeDefined()
    expect(auditList).toHaveBeenCalledTimes(4)
  })

  it('says unavailable when the server ignored the filters', async () => {
    const auditList = vi.fn(async (p: { method?: string }) => ({
      entries: p.method === 'member.signins.export' ? [entry({ security: undefined })] : [entry({ method: 'member.signins.import', member_id: bob.id })],
    }))
    render(<PortableSection client={fakeApi({ auditList })} onImported={() => {}} />)
    expect(await screen.findByText('Last sign-ins export: unavailable; this server cannot list it yet (cloudfield audit shows your history)')).toBeDefined()
    expect(screen.getByText('Last sign-ins import: unavailable; this server cannot list it yet (cloudfield audit shows your history)')).toBeDefined()
  })

  it('says the dashboard this server hosts, and shows a read that failed', async () => {
    const auditList = vi.fn(async (p: { method?: string }) => {
      if (p.method === 'member.signins.import') throw new ApiError(503, 'the store does not keep audit history', -32004)
      return { entries: [entry({ via: 'dashboard' })] }
    })
    render(<PortableSection client={fakeApi({ auditList })} onImported={() => {}} />)
    expect(await screen.findByText(/^Last sign-ins export: .*, from the dashboard this server hosts$/)).toBeDefined()
    expect(screen.getByText('Last sign-ins import: could not be read: the store does not keep audit history')).toBeDefined()
  })
})
