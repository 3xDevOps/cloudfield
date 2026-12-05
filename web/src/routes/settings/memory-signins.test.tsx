import { createHash } from 'node:crypto'
import { render, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { ApiError } from '@/lib/api'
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
    left_out: [{ item: 'copilot', reason: 'no list of its fields exists yet; sign in again on the other server' }],
    never_included: ['accounts teammates share with you', 'workspace secrets', "the server's keys"],
    ...over,
  }
}

function sealedResult(over: Partial<MemberSignInsExportResult> = {}): MemberSignInsExportResult {
  return signInsList({ content_base64: b64(sealed), size: sealed.length, sha256: sealedSum, ...over })
}

const exported = /^cloudfield-export-\d{4}-\d{2}-\d{2}\.json$/
const logins = /^cloudfield-logins-\d{4}-\d{2}-\d{2}\.age$/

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
  it('lists the sign-ins only once ticked, makes a passphrase shown once, and saves both files', async () => {
    const memberExport = vi.fn(async (p: { dry_run?: boolean }) => (p.dry_run ? exportPlan() : exportPlan({ content_base64: b64(readable), sha256: readableSum })))
    const memberSignInsExport = vi.fn(async (p: { dry_run?: boolean }) => (p.dry_run ? signInsList() : sealedResult({ slack_error: 'channel_not_found' })))
    const dialog = await openExport(fakeApi({ memberExport, memberSignInsExport }))
    const box = within(dialog).getByRole('checkbox', { name: /Sign-ins/ })
    expect(box.getAttribute('aria-checked')).toBe('false')
    expect(memberSignInsExport).not.toHaveBeenCalled()

    await userEvent.click(box)
    expect(memberSignInsExport).toHaveBeenCalledWith({ dry_run: true })
    const rows = await within(dialog).findByRole('list', { name: 'Sign-ins in the file' })
    expect(within(rows).getAllByRole('listitem').map((r) => r.textContent)).toEqual([
      'claude · defaultsubscription, max, ada@example.com2 other fields of its file left out, never copiedMOVES',
      'codex · defaultAPI keycopy',
    ])
    expect(dialog.textContent).toContain('copilot: no list of its fields exists yet; sign in again on the other server')
    expect(dialog.textContent).toContain("Never included: accounts teammates share with you, workspace secrets, the server's keys.")
    expect(dialog.textContent).toContain('Cloudfield cannot check whose account a subscription login is.')
    expect(within(dialog).getByText('Type a passphrase twice, or select Make one for me.')).toBeDefined()
    expect(within(dialog).getByRole('button', { name: 'Download both files' }).hasAttribute('disabled')).toBe(true)

    await userEvent.click(within(dialog).getByRole('button', { name: 'Make one for me' }))
    const made = within(dialog).getByText(/^[a-z]+(-[a-z]+){9}$/).textContent!
    expect(dialog.textContent).toContain('Write it down. Without it the file cannot be opened, by you or by Cloudfield.')
    await userEvent.click(within(dialog).getByRole('button', { name: 'Download both files' }))

    await waitFor(() => expect(saveFile).toHaveBeenCalledTimes(2))
    expect(memberExport).toHaveBeenLastCalledWith({ only: ['preferences', 'notes', 'recipe'], recipe: true })
    expect(memberSignInsExport).toHaveBeenLastCalledWith({ passphrase: made, inventory: 'inventory-1' })
    expect(vi.mocked(saveFile).mock.calls.map((c) => c[1])).toEqual([expect.stringMatching(exported), expect.stringMatching(logins)])
    expect(await (vi.mocked(saveFile).mock.calls[1]![0] as Blob).text()).toBe(sealed)
    const status = await screen.findByRole('status')
    expect(status.textContent).toContain(readableSum)
    expect(status.textContent).toContain(sealedSum)
    expect(screen.getByRole('alert').textContent).toBe('Slack notice failed: channel_not_found')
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
    expect(download.hasAttribute('disabled')).toBe(true)
    await userEvent.type(first!, '-but-long-now')
    expect(dialog.textContent).toContain('The two passphrases differ.')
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
    expect(alert.textContent).toMatch(/^your sign-ins changed since the list; run the export again; cloudfield-export-\d{4}-\d{2}-\d{2}\.json was saved, the sign-ins file was not$/)
    expect(alert.textContent).not.toContain(pass)
    expect(saveFile).toHaveBeenCalledOnce()
    await waitFor(() => expect(memberSignInsExport).toHaveBeenLastCalledWith({ dry_run: true }))
    await userEvent.click(await within(dialog).findByRole('button', { name: 'Download the sign-ins file' }))
    await waitFor(() => expect(saveFile).toHaveBeenCalledTimes(2))
    expect(memberExport.mock.calls.filter(([p]) => !p.dry_run)).toHaveLength(1)
    expect(memberSignInsExport).toHaveBeenLastCalledWith({ passphrase: pass, inventory: 'inventory-2' })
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
    const memberSignInsImport = vi.fn(async (p: { dry_run?: boolean }) => (p.dry_run ? importPreview() : importPreview({ slack_error: 'channel_not_found' })))
    const memberImport = vi.fn()
    const dialog = await pick(fakeApi({ memberSignInsImport, memberImport }))
    await userEvent.type(within(dialog).getByLabelText('Passphrase'), pass)
    await userEvent.click(within(dialog).getByRole('button', { name: 'Preview' }))
    expect(memberSignInsImport).toHaveBeenCalledWith({ content_base64: b64(sealed), passphrase: pass, dry_run: true })
    const rows = await within(dialog).findByRole('list', { name: 'Sign-ins in the file' })
    expect(within(rows).getAllByRole('listitem').map((r) => r.textContent)).toEqual([
      'claude · importedsubscription; the file says max, ada@example.comWould add as login "imported", not sharedMOVES',
      'codex · defaultAPI keyWould skip: sign in again here: in cloudfield terminal, run codex login --with-api-key, which reads the key from stdin',
    ])
    expect(dialog.textContent).toContain('From cloudfield-logins-2026-12-03.age, exported 2026-12-03, format 1.')
    expect(dialog.textContent).toContain(`SHA-256 ${sealedSum}`)
    expect(dialog.textContent).toContain('Sign in again here: codex.')
    expect(within(dialog).getByRole('status').textContent).toBe('Import only a file you made: a sign-in from someone else runs your sessions on their account.')

    await userEvent.click(within(dialog).getByRole('button', { name: 'Import 1 sign-in' }))
    expect(memberSignInsImport).toHaveBeenLastCalledWith({ content_base64: b64(sealed), passphrase: pass, plan: 'plan-1' })
    await within(dialog).findByText('Added as logins: imported (claude).')
    expect(dialog.textContent).toContain('Moved here: claude imported. The vendor replaces these at each refresh, so each works on one server at a time: stop using them on the old server.')
    expect(within(dialog).getByRole('alert').textContent).toBe('Slack notice failed: channel_not_found')
    expect(memberImport).not.toHaveBeenCalled()
    await userEvent.click(within(dialog).getByRole('button', { name: 'Close' }))
    expect(screen.queryByRole('dialog')).toBeNull()
    expect(document.body.innerHTML).not.toContain(pass)
  })

  it('shows a wrong passphrase and a changed plan in the server’s words, and previews again', async () => {
    const memberSignInsImport = vi.fn(async () => importPreview())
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
    await waitFor(() => expect(memberSignInsImport).toHaveBeenLastCalledWith(expect.objectContaining({ dry_run: true })))
    await waitFor(() => expect(within(dialog).getByRole('button', { name: 'Import 1 sign-in' }).hasAttribute('disabled')).toBe(false))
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
  return { seq: 1, at: '2026-12-03T10:00:00Z', member_id: alice.id, via: 'cli', method: 'member.signins.export', target: sealedSum, outcome: 'ok', ...over }
}

describe('last sign-ins export and import', () => {
  it('reads each from the member’s own security entries, naming how the call came', async () => {
    const at = '2026-12-03T10:00:00Z'
    const auditList = vi.fn(async (p: { method?: string }) => ({
      entries: p.method === 'member.signins.export'
        ? [entry({ member_id: bob.id, via: 'dashboard' }), entry({ client: 'v1.2.3', at })]
        : [],
    }))
    render(<PortableSection client={fakeApi({ auditList })} onImported={() => {}} />)
    const when = new Date(at).toLocaleString([], { dateStyle: 'medium', timeStyle: 'short' })
    expect(await screen.findByText(`Last sign-ins export: ${when}, from a cloudfield client at release v1.2.3`)).toBeDefined()
    expect(screen.getByText('Last sign-ins import: none')).toBeDefined()
    expect(auditList).toHaveBeenCalledWith({ method: 'member.signins.export', security: true, limit: 200 })
    expect(auditList).toHaveBeenCalledWith({ method: 'member.signins.import', security: true, limit: 200 })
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
