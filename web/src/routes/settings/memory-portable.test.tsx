import { createHash } from 'node:crypto'
import { render, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { ApiError } from '@/lib/api'
import { saveFile } from '@/lib/download'
import type { MemberExportResult, MemberImportItem, MemberImportResult, Preference } from '@/lib/types'
import { PortableSection } from '@/routes/settings/memory-portable'
import { PreferenceRow } from '@/routes/settings/memory-row'
import { useStore } from '@/store'
import { fakeApi, otherWorkspace, workspace } from '@/test/fixtures'
import { pickOption } from '@/test/select'

vi.mock('@/lib/download', () => ({ saveFile: vi.fn() }))

const file = '{"format":"cloudfield-export","version":1}\n'
const b64 = Buffer.from(file).toString('base64')
const sum = createHash('sha256').update(file).digest('hex')

function plan(over: Partial<MemberExportResult> = {}): MemberExportResult {
  return {
    size: file.length,
    sections: ['preferences', 'notes'],
    preferences: 3,
    notes: 2,
    note_workspaces: 1,
    scan: { scanner: 'gitleaks', version: '8.30.1' },
    left_out: [{ item: 'preference added 2026-11-02', reason: 'secret detected at 1:9 (generic-api-key)' }],
    never_included: ['agent logins', 'tokens'],
    ...over,
  }
}

function item(over: Partial<MemberImportItem>): MemberImportItem {
  return { item: 'preference 1', text: 'Prefer table output', outcome: 'add', enabled: true, ...over }
}

function preview(items: MemberImportItem[], plan = 'plan-1'): MemberImportResult {
  return { sha256: sum, plan, exported_at: '2026-12-01T10:00:00Z', version: 1, items, left_alone: [] }
}

const twin = { ...otherWorkspace, id: 'wsp_twin', name: 'api' }
const api = { ...otherWorkspace, name: 'api' }

beforeEach(() => {
  vi.clearAllMocks()
  useStore.setState({ ...useStore.getInitialState(), workspaces: { [workspace.id]: workspace, [api.id]: api, [twin.id]: twin } }, true)
})

describe('export', () => {
  it('shows what the file holds, then saves it once its SHA-256 matches', async () => {
    const memberExport = vi.fn(async (p: { dry_run?: boolean }) => (p.dry_run ? plan() : plan({ content_base64: b64, sha256: sum })))
    render(<PortableSection client={fakeApi({ memberExport })} onImported={() => {}} />)
    await userEvent.click(screen.getByRole('button', { name: 'Export…' }))
    const dialog = await screen.findByRole('dialog', { name: 'Export' })
    expect(memberExport).toHaveBeenCalledWith({ only: ['preferences', 'notes'], dry_run: true })
    await within(dialog).findByText('2 notes in 1 workspace')
    expect(within(dialog).getByText('3 preferences')).toBeDefined()
    expect(dialog.textContent).toContain('preference added 2026-11-02: secret detected at 1:9 (generic-api-key)')
    expect(dialog.textContent).toContain('Never included: agent logins, tokens.')
    expect(dialog.textContent).toContain('Secret scan: gitleaks 8.30.1, 1 item left out.')

    await userEvent.click(within(dialog).getByRole('checkbox', { name: /Preferences/ }))
    expect(memberExport).toHaveBeenLastCalledWith({ only: ['notes'], dry_run: true })
    await userEvent.click(await within(dialog).findByRole('button', { name: /^Download cloudfield-export-\d{4}-\d{2}-\d{2}\.json/ }))
    expect(memberExport).toHaveBeenLastCalledWith({ only: ['notes'] })
    await waitFor(() => expect(saveFile).toHaveBeenCalledOnce())
    expect(vi.mocked(saveFile).mock.calls[0]![1]).toMatch(/^cloudfield-export-\d{4}-\d{2}-\d{2}\.json$/)
    expect((await screen.findByRole('status')).textContent).toContain(sum)
  })

  it('says why Download is off when there is nothing to export or no section chosen', async () => {
    const memberExport = vi.fn(async () => plan({ preferences: 0, notes: 0, note_workspaces: 0, left_out: [] }))
    render(<PortableSection client={fakeApi({ memberExport })} onImported={() => {}} />)
    await userEvent.click(screen.getByRole('button', { name: 'Export…' }))
    const dialog = await screen.findByRole('dialog', { name: 'Export' })
    expect((await within(dialog).findByRole('button', { name: 'Nothing to export yet' })).hasAttribute('disabled')).toBe(true)
    await userEvent.click(within(dialog).getByRole('checkbox', { name: /Preferences/ }))
    await userEvent.click(within(dialog).getByRole('checkbox', { name: /notes/ }))
    expect(within(dialog).getByText('Choose at least one section.')).toBeDefined()
    expect(within(dialog).getByRole('button', { name: /^Download/ }).hasAttribute('disabled')).toBe(true)
  })

  it('saves nothing when the file arrives damaged, and shows the server’s own refusal', async () => {
    const memberExport = vi.fn(async (p: { dry_run?: boolean }) => (p.dry_run ? plan() : plan({ content_base64: b64, sha256: 'f'.repeat(64) })))
    render(<PortableSection client={fakeApi({ memberExport })} onImported={() => {}} />)
    await userEvent.click(screen.getByRole('button', { name: 'Export…' }))
    await userEvent.click(await screen.findByRole('button', { name: /^Download/ }))
    expect((await screen.findByRole('alert')).textContent).toBe(`the file arrived damaged: its SHA-256 is ${sum}, the server sent ${'f'.repeat(64)}; nothing was saved`)
    expect(saveFile).not.toHaveBeenCalled()

    memberExport.mockRejectedValueOnce(new Error('member.export: the export is 5000000 bytes, over the 4194304-byte limit'))
    await userEvent.click(screen.getByRole('button', { name: /^Download/ }))
    expect((await screen.findByRole('alert')).textContent).toContain('over the 4194304-byte limit')
  })
})

describe('import', () => {
  async function pick(memberImport: ReturnType<typeof vi.fn>, onImported = vi.fn()) {
    const client = fakeApi({ memberImport: memberImport as never, memoryPin: vi.fn(async () => ({ item: {} as never })) })
    render(<PortableSection client={client} onImported={onImported} />)
    await userEvent.upload(screen.getByLabelText('Export file to import'), new File([file], 'cloudfield-export-2026-12-01.json', { type: 'application/json' }))
    return { client, dialog: await screen.findByRole('dialog', { name: 'Import' }) }
  }

  it('previews every item, maps a workspace two of yours share a name with, and writes only on Import', async () => {
    const ambiguous = '2 workspaces you reach are named "api"; pick one by id with --workspace api=<id> (cloudfield workspace list shows ids)'
    const memberImport = vi.fn(async (p: { workspaces?: Record<string, string>; dry_run?: boolean }) => {
      const mapped = p.workspaces?.api === twin.id
      const note = mapped
        ? item({ item: 'note 1', text: 'Use bun in web/', kind: 'convention', workspace: 'api', workspace_id: twin.id, scope: 'member', files: ['web/package.json'], pinned_for_me: true, outcome: 'add', ...(p.dry_run ? {} : { id: 'note-new' }) })
        : item({ item: 'note 1', text: 'Use bun in web/', kind: 'convention', workspace: 'api', scope: 'member', files: ['web/package.json'], pinned_for_me: true, outcome: 'leave', reason: ambiguous })
      return preview([
        item({}),
        item({ item: 'preference 2', text: 'Always open drafts', enabled: false, outcome: 'skip', reason: 'already saved' }),
        item({ item: 'preference 3', text: undefined, enabled: undefined, outcome: 'leave', reason: 'secret detected at 1:9 (generic-api-key)' }),
        note,
      ], mapped ? 'plan-mapped' : 'plan-1')
    })
    const onImported = vi.fn()
    const { client, dialog } = await pick(memberImport, onImported)
    await within(dialog).findByText('Use bun in web/')
    expect(memberImport).toHaveBeenCalledWith({ content_base64: b64, workspaces: {}, dry_run: true })
    expect(dialog.textContent).toContain('From cloudfield-export-2026-12-01.json, exported 2026-12-01, format 1.')
    expect(dialog.textContent).toContain(ambiguous)
    expect(within(dialog).getByText('Off')).toBeDefined()
    expect(dialog.textContent).toContain('preference 3, text not shown')
    expect(dialog.textContent).toContain('Files: web/package.json')
    expect(within(dialog).getByText('Member note')).toBeDefined()
    const prefs = within(within(dialog).getByRole('list', { name: 'Preferences' })).getAllByRole('listitem')
    expect(prefs.map((row) => row.textContent)).toEqual([
      expect.stringMatching(/Left out$/),
      expect.stringMatching(/^Prefer table output.*New$/),
      expect.stringMatching(/^Always open drafts.*Already here$/),
    ])
    expect(within(dialog).getByText('2 workspaces you reach have this name. Choose one.')).toBeDefined()
    expect(within(dialog).getByRole('button', { name: 'Import 1 item' })).toBeDefined()

    await pickOption(within(dialog).getByRole('combobox', { name: /“api”/ }), `api · ${twin.id}`)
    await within(dialog).findByRole('button', { name: 'Import 2 items' })
    expect(memberImport).toHaveBeenLastCalledWith({ content_base64: b64, workspaces: { api: twin.id }, dry_run: true })
    expect(dialog.textContent).toContain('Imported notes are yours, unpinned, and readable by everyone in their workspace.')
    expect(memberImport.mock.calls.every(([p]) => p.dry_run)).toBe(true)

    await userEvent.click(within(dialog).getByRole('button', { name: 'Import 2 items' }))
    const done = await screen.findByRole('dialog', { name: 'Imported' })
    expect(memberImport).toHaveBeenLastCalledWith({ content_base64: b64, workspaces: { api: twin.id }, plan: 'plan-mapped' })
    expect(done.textContent).toContain('Added 1 preference and 1 note.')
    expect(onImported).toHaveBeenCalledOnce()
    await userEvent.click(within(done).getByRole('button', { name: 'Pin for me' }))
    await within(done).findByText('Pinned for you')
    expect(client.memoryPin).toHaveBeenCalledWith(twin.id, 'note-new', 'member')
  })

  it('writes nothing on Cancel', async () => {
    const memberImport = vi.fn(async () => preview([item({})]))
    const { dialog } = await pick(memberImport)
    await within(dialog).findByText('Prefer table output')
    await userEvent.click(within(dialog).getByRole('button', { name: 'Cancel' }))
    expect(screen.queryByRole('dialog')).toBeNull()
    expect(memberImport).toHaveBeenCalledOnce()
    expect(memberImport).toHaveBeenCalledWith(expect.objectContaining({ dry_run: true }))
  })

  it('says so when nothing is new, and offers only Close', async () => {
    const memberImport = vi.fn(async () => preview([item({ outcome: 'skip', reason: 'already saved' })]))
    const { dialog } = await pick(memberImport)
    await within(dialog).findByText('Nothing new: every item is already here.')
    expect(within(dialog).queryByRole('button', { name: /^Import/ })).toBeNull()
    await userEvent.click(within(dialog).getByRole('button', { name: 'Close' }))
    expect(screen.queryByRole('dialog')).toBeNull()
  })

  it('folds more than three already-here items behind their count', async () => {
    const memberImport = vi.fn(async () => preview([item({ item: 'preference 9', text: 'Brand new' }), ...[1, 2, 3, 4, 5].map((n) => item({ item: `preference ${n}`, text: `Kept ${n}`, outcome: 'skip', reason: 'already saved' }))]))
    const { dialog } = await pick(memberImport)
    const list = await within(dialog).findByRole('list', { name: 'Preferences' })
    expect(within(list).queryByText('Kept 1')).toBeNull()
    await userEvent.click(within(list).getByRole('button', { name: 'Show 5 already here' }))
    expect(within(list).getAllByRole('listitem')).toHaveLength(6)
  })

  it('refuses a write whose plan changed and previews again on request', async () => {
    const memberImport = vi.fn(async (p: { dry_run?: boolean }) => {
      if (!p.dry_run) throw new ApiError(409, 'member.import: what this server would do changed since the preview, so nothing was imported; run the import again to see the new preview', -32003)
      return preview([item({})])
    })
    const { dialog } = await pick(memberImport)
    await userEvent.click(await within(dialog).findByRole('button', { name: 'Import 1 item' }))
    expect((await within(dialog).findByRole('alert')).textContent).toContain('what this server would do changed since the preview, so nothing was imported')
    expect(within(dialog).getByRole('button', { name: 'Import 1 item' }).hasAttribute('disabled')).toBe(true)
    await userEvent.click(within(dialog).getByRole('button', { name: 'Preview again' }))
    await waitFor(() => expect(within(dialog).getByRole('button', { name: 'Import 1 item' }).hasAttribute('disabled')).toBe(false))
    expect(memberImport).toHaveBeenLastCalledWith(expect.objectContaining({ dry_run: true }))
  })

  it('refuses a file over 4 MiB before reading it', async () => {
    const memberImport = vi.fn()
    render(<PortableSection client={fakeApi({ memberImport: memberImport as never })} onImported={() => {}} />)
    await userEvent.upload(screen.getByLabelText('Export file to import'), new File([new Uint8Array(5 << 20)], 'big.json'))
    expect((await screen.findByRole('alert')).textContent).toBe('big.json is 5.0 MB, over the 4.0 MB limit of an export file (4194304 bytes)')
    expect(memberImport).not.toHaveBeenCalled()
  })

  it('shows a refused file’s real error and offers no Import', async () => {
    const refused = vi.fn(async () => {
      throw new Error('member.import: not a Cloudfield export file: its format is not "cloudfield-export"')
    })
    const { dialog } = await pick(refused)
    expect((await within(dialog).findByRole('alert')).textContent).toBe('not a Cloudfield export file: its format is not "cloudfield-export"')
    expect(within(dialog).getByRole('button', { name: 'Import 0 items' }).hasAttribute('disabled')).toBe(true)
  })
})

it('labels an imported preference as imported', () => {
  const preference: Preference = { id: 'pref-1', text: 'Prefer table output', enabled: true, source: 'import', created_at: '2026-12-01T10:00:00Z', updated_at: '2026-12-01T10:00:00Z' }
  render(<ul><PreferenceRow preference={preference} client={fakeApi()} workspaceName={undefined} activeWorkspace="" highlighted={false} onChanged={() => {}} onForgotten={() => {}} /></ul>)
  expect(screen.getByText('Imported')).toBeDefined()
})
