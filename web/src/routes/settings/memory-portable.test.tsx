import { createHash } from 'node:crypto'
import { cleanup, render, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { toast } from 'sonner'
import { type Api, ApiError } from '@/lib/api'
import { saveFile } from '@/lib/download'
import type { MemberExportResult, MemberImportItem, MemberImportResult, Preference } from '@/lib/types'
import { PortableSection, quoted, visible } from '@/routes/settings/memory-portable'
import { PreferenceRow } from '@/routes/settings/memory-row'
import { useStore } from '@/store'
import { alice, bob, fakeApi, memoryItem, otherWorkspace, serverInfo, workspace } from '@/test/fixtures'
import { openSelect, pickOption } from '@/test/select'

vi.mock('@/lib/download', () => ({ saveFile: vi.fn() }))

const file = '{"format":"cloudfield-export","version":1}\n'
const b64 = Buffer.from(file).toString('base64')
const sum = createHash('sha256').update(file).digest('hex')
const recipePath = '~/.cloudfield/environment.sh'
const recipeScript = '#!/bin/sh\nset -e\nsudo apt-get install -y jq\n'
const recipeFile = `${JSON.stringify({ format: 'cloudfield-export', version: 1, recipe: { sha256: createHash('sha256').update(recipeScript).digest('hex'), lines: recipeScript.split('\n') } })}\n`
const recipeB64 = Buffer.from(recipeFile).toString('base64')
const recipeSum = createHash('sha256').update(recipeFile).digest('hex')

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

const conflict = new ApiError(409, 'member.import: what this server would do changed since the preview, so nothing was imported; run the import again to see the new preview', -32003)
const twin = { ...otherWorkspace, id: 'wsp_twin', name: 'api', base_branch: 'release', owner_member_id: bob.id, origin: 'https://git.example.test/team/api.git' }
const api = { ...otherWorkspace, name: 'api', owner_member_id: alice.id }

beforeEach(() => {
  vi.clearAllMocks()
  useStore.setState({ ...useStore.getInitialState(), info: serverInfo, members: { [alice.id]: alice, [bob.id]: bob }, workspaces: { [workspace.id]: workspace, [api.id]: api, [twin.id]: twin } }, true)
})

describe('export', () => {
  it('shows what the file holds, then saves it once its SHA-256 matches', async () => {
    const memberExport = vi.fn(async (p: { dry_run?: boolean }) => (p.dry_run ? plan() : plan({ content_base64: b64, sha256: sum })))
    render(<PortableSection client={fakeApi({ memberExport })} onImported={() => {}} />)
    await userEvent.click(screen.getByRole('button', { name: 'Export…' }))
    const dialog = await screen.findByRole('dialog', { name: 'Export' })
    expect(memberExport).toHaveBeenCalledWith({ only: ['preferences', 'notes', 'recipe'], recipe: true, dry_run: true })
    await within(dialog).findByText('2 notes in 1 workspace')
    expect(within(dialog).getByText('3 preferences')).toBeDefined()
    expect(dialog.textContent).toContain('preference added 2026-11-02: secret detected at 1:9 (generic-api-key)')
    expect(dialog.textContent).toContain('Never in the JSON file: agent logins, tokens.')
    expect(dialog.textContent).toContain('Secret scan: gitleaks 8.30.1, 1 item left out.')

    await userEvent.click(within(dialog).getByRole('checkbox', { name: /Preferences/ }))
    expect(memberExport).toHaveBeenLastCalledWith({ only: ['notes', 'recipe'], recipe: true, dry_run: true })
    expect(await within(dialog).findByText(/^cloudfield-export-\d{4}-\d{2}-\d{2}\.json, /)).toBeDefined()
    await userEvent.click(within(dialog).getByRole('button', { name: 'Download' }))
    expect(memberExport).toHaveBeenLastCalledWith({ only: ['notes', 'recipe'], recipe: true })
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
    await userEvent.click(within(dialog).getByRole('checkbox', { name: /Environment recipe/ }))
    expect(within(dialog).getByText('Choose at least one section.')).toBeDefined()
    expect(within(dialog).getByRole('button', { name: 'Nothing to export yet' }).hasAttribute('disabled')).toBe(true)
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

  it('saves nothing from a download its dialog was closed during, and leaves a new dialog open', async () => {
    const write = Promise.withResolvers<MemberExportResult>()
    const memberExport = vi.fn(async (p: { dry_run?: boolean }) => (p.dry_run ? plan() : write.promise))
    render(<PortableSection client={fakeApi({ memberExport })} onImported={() => {}} />)
    await userEvent.click(screen.getByRole('button', { name: 'Export…' }))
    await userEvent.click(await screen.findByRole('button', { name: 'Download' }))
    await userEvent.click(screen.getByRole('button', { name: 'Cancel' }))
    await userEvent.click(screen.getByRole('button', { name: 'Export…' }))
    await screen.findByRole('button', { name: 'Download' })
    write.resolve(plan({ content_base64: b64, sha256: sum }))
    await new Promise((resolve) => setTimeout(resolve, 50))
    expect(saveFile).not.toHaveBeenCalled()
    expect(screen.getByRole('dialog', { name: 'Export' })).toBeDefined()
    expect(screen.queryByRole('status')).toBeNull()
  })

  it('keeps the sections fixed while a download runs, and shows left-out names as the CLI does', async () => {
    const write = Promise.withResolvers<MemberExportResult>()
    const memberExport = vi.fn(async (p: { dry_run?: boolean }) => (p.dry_run
      ? plan({ left_out: [{ item: 'note in ev\u202eil\nname', reason: 'secret detected at 1:9 (generic-api-key)' }] })
      : write.promise))
    render(<PortableSection client={fakeApi({ memberExport })} onImported={() => {}} />)
    await userEvent.click(screen.getByRole('button', { name: 'Export…' }))
    const dialog = await screen.findByRole('dialog', { name: 'Export' })
    expect(await within(dialog).findByText('note in ev\\u202eil\\u000aname: secret detected at 1:9 (generic-api-key)')).toBeDefined()
    await userEvent.click(within(dialog).getByRole('button', { name: 'Download' }))
    expect(within(dialog).getAllByRole('checkbox').map((c) => c.hasAttribute('disabled'))).toEqual([true, true, true])
    expect(within(dialog).getByRole('button', { name: 'Cancel' }).hasAttribute('disabled')).toBe(false)
  })

  it('counts a section unticked before the first dry run once it is ticked again', async () => {
    const first = Promise.withResolvers<MemberExportResult>()
    const memberExport = vi.fn(async (p: { only?: string[] }) => {
      if (memberExport.mock.calls.length === 1) return first.promise
      return p.only?.includes('notes') ? plan({ notes: 5, note_workspaces: 2 }) : plan({ notes: 0, note_workspaces: 0 })
    })
    render(<PortableSection client={fakeApi({ memberExport })} onImported={() => {}} />)
    await userEvent.click(screen.getByRole('button', { name: 'Export…' }))
    const dialog = await screen.findByRole('dialog', { name: 'Export' })
    await userEvent.click(within(dialog).getByRole('checkbox', { name: /notes/ }))
    await within(dialog).findByText('3 preferences')
    await userEvent.click(within(dialog).getByRole('checkbox', { name: /notes/ }))
    expect(await within(dialog).findByText('5 notes in 2 workspaces')).toBeDefined()
  })
  it('shows for the recipe row what the dry run of the ticked sections says: its size, none, or left out and why', async () => {
    const control = 'control character at 2:17; Cloudfield carries only text you can read'
    const viewer = 'permission denied: launching sessions requires the collaborator role'
    const cases: [Partial<MemberExportResult>, string, string][] = [
      [{ sections: ['preferences', 'notes', 'recipe'], recipe: { label: recipePath, size: recipeScript.length } }, `1 script, ${recipeScript.length} B`, `${recipePath}, the setup script you keep in your home and run yourself.`],
      [{ sections: ['preferences', 'notes', 'recipe'] }, 'None', `No ${recipePath} yet; cloudfield env draft writes one.`],
      [{ sections: ['preferences', 'notes', 'recipe'], left_out: [{ item: recipePath, reason: control }] }, 'Left out', `Left out: ${control}`],
      [{ sections: ['preferences', 'notes'], left_out: [{ item: recipePath, reason: viewer }] }, 'Left out', `Left out: ${viewer}`],
    ]
    for (const [over, count, help] of cases) {
      const download = over.recipe ? { content_base64: recipeB64, sha256: recipeSum } : { content_base64: b64, sha256: sum }
      const memberExport = vi.fn(async (p: { dry_run?: boolean }) => (p.dry_run ? plan(over) : plan({ ...over, ...download })))
      const { unmount } = render(<PortableSection client={fakeApi({ memberExport })} onImported={() => {}} />)
      await userEvent.click(screen.getByRole('button', { name: 'Export…' }))
      const dialog = await screen.findByRole('dialog', { name: 'Export' })
      const row = within(dialog).getByRole('checkbox', { name: /Environment recipe/ }).closest('li')!
      await within(row).findByText(count)
      expect(row.textContent).toContain(help)
      if (over.left_out) expect(dialog.textContent).toContain(`${recipePath}: ${over.left_out[0]!.reason}`)
      await userEvent.click(within(dialog).getByRole('button', { name: 'Download' }))
      await waitFor(() => expect(saveFile).toHaveBeenCalledOnce())
      expect(memberExport).toHaveBeenLastCalledWith({ only: ['preferences', 'notes', 'recipe'], recipe: true })
      const saved = await (vi.mocked(saveFile).mock.calls[0]![0] as Blob).text()
      if (over.recipe) expect(JSON.parse(saved).recipe.lines.join('\n')).toBe(recipeScript)
      vi.mocked(saveFile).mockClear()
      unmount()
    }
  })

  it('saves nothing when the export changed since its dry run, and shows what it holds now', async () => {
    const shown = plan({ sections: ['preferences', 'notes', 'recipe'] })
    const now = plan({ sections: ['preferences', 'notes', 'recipe'], recipe: { label: recipePath, size: recipeScript.length } })
    const memberExport = vi.fn(async (p: { dry_run?: boolean }) => {
      if (p.dry_run) return shown
      return { ...now, content_base64: recipeB64, sha256: recipeSum }
    })
    render(<PortableSection client={fakeApi({ memberExport })} onImported={() => {}} />)
    await userEvent.click(screen.getByRole('button', { name: 'Export…' }))
    const dialog = await screen.findByRole('dialog', { name: 'Export' })
    const row = within(dialog).getByRole('checkbox', { name: /Environment recipe/ }).closest('li')!
    await within(row).findByText('None')
    await userEvent.click(within(dialog).getByRole('button', { name: 'Download' }))
    expect((await within(dialog).findByRole('alert')).textContent).toBe('the export changed since it was shown, so nothing was saved; check what it holds now and download again')
    expect(saveFile).not.toHaveBeenCalled()
    expect(within(row).getByText(`1 script, ${recipeScript.length} B`)).toBeDefined()
    await userEvent.click(within(dialog).getByRole('button', { name: 'Download' }))
    await waitFor(() => expect(saveFile).toHaveBeenCalledOnce())
    expect(memberExport).toHaveBeenLastCalledWith({ only: ['preferences', 'notes', 'recipe'], recipe: true })
  })

  it('saves nothing when only the file size changed since its dry run, and shows the new size', async () => {
    const memberExport = vi.fn(async (p: { dry_run?: boolean }) => (p.dry_run ? plan({ size: 600 }) : { ...plan({ size: file.length }), content_base64: b64, sha256: sum }))
    render(<PortableSection client={fakeApi({ memberExport })} onImported={() => {}} />)
    await userEvent.click(screen.getByRole('button', { name: 'Export…' }))
    const dialog = await screen.findByRole('dialog', { name: 'Export' })
    await within(dialog).findByText(/, 600 B$/)
    await userEvent.click(within(dialog).getByRole('button', { name: 'Download' }))
    expect((await within(dialog).findByRole('alert')).textContent).toBe('the export changed since it was shown, so nothing was saved; check what it holds now and download again')
    expect(saveFile).not.toHaveBeenCalled()
    expect(within(dialog).getByText(new RegExp(`, ${file.length} B$`))).toBeDefined()
  })

  it('says there is nothing to download when the only thing shown is gone at Download', async () => {
    const only = plan({ preferences: 0, notes: 0, note_workspaces: 0, left_out: [], sections: ['preferences', 'notes', 'recipe'] })
    const memberExport = vi.fn(async (p: { dry_run?: boolean }) => (p.dry_run ? { ...only, recipe: { label: recipePath, size: 40 } } : { ...only, content_base64: b64, sha256: sum }))
    render(<PortableSection client={fakeApi({ memberExport })} onImported={() => {}} />)
    await userEvent.click(screen.getByRole('button', { name: 'Export…' }))
    const dialog = await screen.findByRole('dialog', { name: 'Export' })
    await userEvent.click(await within(dialog).findByRole('button', { name: 'Download' }))
    expect((await within(dialog).findByRole('alert')).textContent).toBe('the export changed since it was shown, so nothing was saved; it now holds nothing to export')
    expect(saveFile).not.toHaveBeenCalled()
    expect(within(dialog).getByRole('button', { name: 'Nothing to export yet' }).hasAttribute('disabled')).toBe(true)
  })

  it('counts a recipe-only export as something to download', async () => {
    const memberExport = vi.fn(async () => plan({ preferences: 0, notes: 0, note_workspaces: 0, left_out: [], recipe: { label: recipePath, size: 40 } }))
    render(<PortableSection client={fakeApi({ memberExport })} onImported={() => {}} />)
    await userEvent.click(screen.getByRole('button', { name: 'Export…' }))
    const dialog = await screen.findByRole('dialog', { name: 'Export' })
    expect((await within(dialog).findByRole('button', { name: 'Download' })).hasAttribute('disabled')).toBe(false)
  })

  it('shows a row’s answer only from the dry run of the boxes ticked now, and downloads exactly that request', async () => {
    const answers = new Map<string, PromiseWithResolvers<MemberExportResult>>()
    const memberExport = vi.fn((p: { only: string[]; dry_run?: boolean }) => {
      if (!p.dry_run) return Promise.resolve(plan({ content_base64: b64, sha256: sum }))
      const answer = Promise.withResolvers<MemberExportResult>()
      answers.set(p.only.join(','), answer)
      return answer.promise
    })
    render(<PortableSection client={fakeApi({ memberExport })} onImported={() => {}} />)
    await userEvent.click(screen.getByRole('button', { name: 'Export…' }))
    const dialog = await screen.findByRole('dialog', { name: 'Export' })
    const recipeRow = () => within(dialog).getByRole('checkbox', { name: /Environment recipe/ }).closest('li')!
    await userEvent.click(within(dialog).getByRole('checkbox', { name: /Environment recipe/ }))
    // The answer for all three sections arrives after the recipe was unticked: it is never shown.
    answers.get('preferences,notes,recipe')!.resolve(plan({ sections: ['preferences', 'notes', 'recipe'], recipe: { label: recipePath, size: 1204 } }))
    await new Promise((resolve) => setTimeout(resolve, 20))
    expect(recipeRow().textContent).not.toContain('1 script')
    expect(within(dialog).getByRole('button', { name: 'Download' }).hasAttribute('disabled')).toBe(true)
    answers.get('preferences,notes')!.resolve(plan())
    await within(dialog).findByText('3 preferences')
    expect(recipeRow().textContent).not.toMatch(/1 script|None|Left out/)
    await userEvent.click(within(dialog).getByRole('checkbox', { name: /Environment recipe/ }))
    expect(within(dialog).queryByText('3 preferences')).toBeNull()
    expect(within(dialog).getByRole('button', { name: 'Download' }).hasAttribute('disabled')).toBe(true)
    await userEvent.click(within(dialog).getByRole('checkbox', { name: /Environment recipe/ }))
    answers.get('preferences,notes')!.resolve(plan())
    await within(dialog).findByText('3 preferences')
    await userEvent.click(within(dialog).getByRole('button', { name: 'Download' }))
    await waitFor(() => expect(saveFile).toHaveBeenCalledOnce())
    expect(memberExport).toHaveBeenLastCalledWith({ only: ['preferences', 'notes'] })
  })

  it('says plainly that an older server does not carry the recipe, and exports the rest once it is unticked', async () => {
    const refusal = 'member.export: unknown section "recipe"; the sections are preferences, notes'
    const memberExport = vi.fn(async (p: { only: string[]; dry_run?: boolean }) => {
      if (p.only.includes('recipe')) throw new ApiError(400, refusal, -32602)
      return p.dry_run ? plan() : plan({ content_base64: b64, sha256: sum })
    })
    render(<PortableSection client={fakeApi({ memberExport })} onImported={() => {}} />)
    await userEvent.click(screen.getByRole('button', { name: 'Export…' }))
    const dialog = await screen.findByRole('dialog', { name: 'Export' })
    const alert = await within(dialog).findByRole('alert')
    expect(alert.textContent).toContain('unknown section "recipe"; the sections are preferences, notes')
    expect(alert.textContent).toContain('This server does not carry the environment recipe. Untick Environment recipe to export the rest.')
    expect(within(dialog).getByRole('checkbox', { name: /Environment recipe/ }).getAttribute('aria-checked')).toBe('true')
    expect(within(dialog).getByRole('button', { name: 'Download' }).hasAttribute('disabled')).toBe(true)
    await userEvent.click(within(dialog).getByRole('checkbox', { name: /Environment recipe/ }))
    await within(dialog).findByText('3 preferences')
    expect(within(dialog).queryByRole('alert')).toBeNull()
    await userEvent.click(within(dialog).getByRole('button', { name: 'Download' }))
    await waitFor(() => expect(saveFile).toHaveBeenCalledOnce())
    expect(memberExport).toHaveBeenLastCalledWith({ only: ['preferences', 'notes'] })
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
    await within(dialog).findByText('"Use bun in web/"')
    expect(memberImport).toHaveBeenCalledWith({ content_base64: b64, workspaces: {}, recipe: true, dry_run: true })
    expect(dialog.textContent).toContain('From cloudfield-export-2026-12-01.json, exported 2026-12-01, format 1.')
    expect(dialog.textContent).toContain('Choose it under Workspaces in the file.')
    expect(dialog.textContent).not.toContain(ambiguous)
    expect(within(dialog).getByText('1 needs a workspace')).toBeDefined()
    expect(dialog.textContent).not.toContain('already saved')
    expect(dialog.textContent).toContain('Choose a workspace for "api" to import its items.')
    expect(within(dialog).getByText('Off')).toBeDefined()
    expect(dialog.textContent).toContain('preference 3, text not shown')
    expect(dialog.textContent).toContain('Files: "web/package.json"')
    expect(within(dialog).getByText('Member note')).toBeDefined()
    const prefs = within(within(dialog).getByRole('list', { name: 'Preferences' })).getAllByRole('listitem')
    expect(prefs.map((row) => row.textContent)).toEqual([
      expect.stringMatching(/^"Prefer table output".*New$/),
      expect.stringMatching(/^"Always open drafts".*Already here$/),
      expect.stringMatching(/Left out$/),
    ])
    expect(within(dialog).getByRole('list', { name: 'Team-memory notes' }).previousElementSibling!.textContent).toBe('Imported notes are yours, unpinned, and readable by everyone in their workspace.')
    expect(within(dialog).getByText('2 workspaces you reach have this name. Choose one.')).toBeDefined()
    expect(within(dialog).getByRole('button', { name: 'Import 1 item' })).toBeDefined()

    await openSelect(within(dialog).getByRole('combobox', { name: /"api"/ }))
    expect(screen.getAllByRole('option').map((o) => o.textContent)).toEqual(['Leave its items out', `"api" (${api.id}), main, Owner: you`, `"api" (${twin.id}), release, Owner: Bob${twin.origin}`, '"main-repo"'])
    await userEvent.keyboard('{Escape}')
    await pickOption(within(dialog).getByRole('combobox', { name: /"api"/ }), /release/)
    await within(dialog).findByRole('button', { name: 'Import 2 items' })
    expect(memberImport).toHaveBeenLastCalledWith({ content_base64: b64, workspaces: { api: twin.id }, recipe: true, dry_run: true })
    expect(within(dialog).getByRole('list', { name: 'Team-memory notes' }).previousElementSibling!.textContent).toBe('Imported notes are yours, unpinned, and readable by everyone in their workspace.')
    expect(dialog.textContent).toContain(`convention in "api" (${twin.id})`)
    expect(memberImport.mock.calls.every(([p]) => p.dry_run)).toBe(true)

    await userEvent.click(within(dialog).getByRole('button', { name: 'Import 2 items' }))
    const done = await screen.findByRole('dialog', { name: 'Imported' })
    expect(memberImport).toHaveBeenLastCalledWith({ content_base64: b64, workspaces: { api: twin.id }, recipe: true, plan: 'plan-mapped' })
    expect(done.textContent).toContain('Added 1 preference and 1 note.')
    expect(onImported).toHaveBeenCalledOnce()
    await userEvent.click(within(done).getByRole('button', { name: 'Pin for me' }))
    await within(done).findByText('Pinned for you')
    expect(client.memoryPin).toHaveBeenCalledWith(twin.id, 'note-new', 'member')
  })

  it('shows the environment recipe by where it is written, says it is not run, and confirms it by its SHA-256', async () => {
    const memberImport = vi.fn(async () => preview([
      item({}),
      item({ item: 'recipe', text: undefined, enabled: undefined, path: '.cloudfield/environment.sh', size: 1204, sha256: 'ab12', outcome: 'add' }),
    ]))
    const { dialog } = await pick(memberImport)
    const list = await within(dialog).findByRole('list', { name: 'Environment recipe' })
    expect(within(list).getByRole('listitem').textContent).toMatch(/^~\/\.cloudfield\/environment\.sh \(1\.2 KB\)New$/)
    expect(list.previousElementSibling!.textContent).toBe('Read it in the export file first.')
    expect(within(dialog).getByRole('button', { name: 'Import 2 items' }).parentElement!.textContent).toContain('Writes ~/.cloudfield/environment.sh without running it. When you run it, it runs as you, with sudo.')
    await userEvent.click(within(dialog).getByRole('button', { name: 'Import 2 items' }))
    const done = await screen.findByRole('dialog', { name: 'Imported' })
    expect(memberImport).toHaveBeenLastCalledWith({ content_base64: b64, workspaces: {}, recipe: true, plan: 'plan-1', recipe_sha256: 'ab12' })
    expect(done.textContent).toContain('Added 1 preference. Wrote your environment recipe, not run.')
    expect(within(done).getByRole('list', { name: 'Environment recipe' }).previousElementSibling!.textContent).toBe('Read it, then run bash ~/.cloudfield/environment.sh in cloudfield terminal and save with cloudfield env save.')
  })

  it('says only that it wrote the recipe when the recipe is all it added', async () => {
    const memberImport = vi.fn(async () => preview([item({ item: 'recipe', text: undefined, enabled: undefined, path: '.cloudfield/environment.sh', size: 44, sha256: 'ab12', outcome: 'add' })]))
    const { dialog } = await pick(memberImport)
    await userEvent.click(await within(dialog).findByRole('button', { name: 'Import 1 item' }))
    const done = await screen.findByRole('dialog', { name: 'Imported' })
    expect(done.textContent).toContain('Wrote your environment recipe, not run.')
    expect(done.textContent).not.toContain('Added 0')
  })

  it('leaves out a different recipe already there and says the CLI replaces it, and sends no recipe SHA-256', async () => {
    const reason = 'a different file is already there; --overwrite replaces it'
    const memberImport = vi.fn(async () => preview([
      item({}),
      item({ item: 'recipe', text: undefined, enabled: undefined, path: '.cloudfield/environment.sh', size: 1204, sha256: 'ab12', outcome: 'leave', reason }),
    ]))
    const { dialog } = await pick(memberImport)
    const list = await within(dialog).findByRole('list', { name: 'Environment recipe' })
    expect(within(list).getByRole('listitem').textContent).toBe(`~/.cloudfield/environment.sh (1.2 KB)${reason}Left out`)
    expect(list.previousElementSibling!.textContent).toBe('The dashboard does not replace a recipe. cloudfield import with --overwrite on this file does, after its own preview.')
    expect(dialog.textContent).not.toContain('does not run it')
    expect(dialog.textContent).not.toContain('Writes ~/.cloudfield/environment.sh')
    await userEvent.click(within(dialog).getByRole('button', { name: 'Import 1 item' }))
    await screen.findByRole('dialog', { name: 'Imported' })
    expect(memberImport).toHaveBeenLastCalledWith({ content_base64: b64, workspaces: {}, recipe: true, plan: 'plan-1' })
  })

  it('shows the same recipe already there as already here, and a recipe left out for a control character with its reason', async () => {
    const control = 'control character at 2:17; Cloudfield carries only text you can read'
    for (const [over, row] of [
      [{ outcome: 'skip', reason: 'already there' }, /^~\/\.cloudfield\/environment\.sh \(1\.2 KB\)Already here$/],
      [{ outcome: 'leave', reason: control }, new RegExp(`^~/\\.cloudfield/environment\\.sh \\(1\\.2 KB\\)${control}Left out$`)],
    ] as const) {
      const memberImport = vi.fn(async () => preview([item({}), item({ item: 'recipe', text: undefined, enabled: undefined, path: '.cloudfield/environment.sh', size: 1204, sha256: 'ab12', ...over })]))
      const { dialog } = await pick(memberImport)
      const list = await within(dialog).findByRole('list', { name: 'Environment recipe' })
      expect(within(list).getByRole('listitem').textContent).toMatch(row)
      expect(list.previousElementSibling!.textContent).toBe('Environment recipe1 ' + (over.outcome === 'skip' ? 'already here' : 'left out'))
      await userEvent.click(within(dialog).getByRole('button', { name: 'Import 1 item' }))
      await screen.findByRole('dialog', { name: 'Imported' })
      expect(memberImport).toHaveBeenLastCalledWith({ content_base64: b64, workspaces: {}, recipe: true, plan: 'plan-1' })
      cleanup()
    }
  })

  it('names no recipe in an empty file’s sentence when this server left the recipe alone', async () => {
    const memberImport = vi.fn(async () => ({ ...preview([]), left_alone: ['recipe'] }))
    const { dialog } = await pick(memberImport)
    await within(dialog).findByText('The file holds no preferences or notes.')
    expect(dialog.textContent).toContain('Left alone, since this server does not read them: "recipe".')
    expect(dialog.textContent).not.toContain('or recipe')
  })

  it('counts the items that need a workspace beside Import', async () => {
    const memberImport = vi.fn(async (p: { leave_out?: string[] }) => preview([
      item({}),
      ...[1, 2].map((n) => p.leave_out
        ? item({ item: `note ${n}`, text: `Use bun ${n}`, kind: 'convention', workspace: 'docs', outcome: 'leave', reason: 'you chose to leave out workspace "docs"' })
        : item({ item: `note ${n}`, text: `Use bun ${n}`, kind: 'convention', workspace: 'docs', outcome: 'leave', reason: 'no workspace named "docs" that you reach' })),
    ], p.leave_out ? 'plan-left' : 'plan-1'))
    const { dialog } = await pick(memberImport)
    const button = await within(dialog).findByRole('button', { name: 'Import 1 item' })
    expect(button.parentElement!.textContent).toContain('2 items need a workspace')
    await pickOption(within(dialog).getByRole('combobox', { name: /"docs"/ }), 'Leave its items out')
    await waitFor(() => expect(within(dialog).queryByText(/need a workspace$/)).toBeNull())
  })

  it('shows the file’s workspace name beside the one it is mapped to', async () => {
    const memberImport = vi.fn(async (p: { workspaces?: Record<string, string> }) => preview([
      p.workspaces?.['old-api'] === twin.id
        ? item({ item: 'note 1', text: 'Use bun', kind: 'convention', workspace: 'api', workspace_id: twin.id })
        : item({ item: 'note 1', text: 'Use bun', kind: 'convention', workspace: 'old-api', outcome: 'leave', reason: 'no workspace named "old-api" that you reach' }),
    ], p.workspaces?.['old-api'] ? 'plan-mapped' : 'plan-1'))
    const { dialog } = await pick(memberImport)
    await pickOption(await within(dialog).findByRole('combobox', { name: /"old-api"/ }), /release/)
    await within(dialog).findByRole('button', { name: 'Import 1 item' })
    const notes = within(dialog).getByRole('list', { name: 'Team-memory notes' })
    expect(within(notes).getByRole('listitem').textContent).toContain(`convention in "old-api" → "api" (${twin.id})`)
  })

  it('writes nothing on Cancel', async () => {
    const memberImport = vi.fn(async () => preview([item({})]))
    const { dialog } = await pick(memberImport)
    await within(dialog).findByText('"Prefer table output"')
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

  it('says nothing is left to import when the rest is left out', async () => {
    const memberImport = vi.fn(async () => preview([
      item({ item: 'preference 1', text: undefined, enabled: undefined, outcome: 'leave', reason: 'secret detected at 1:9 (generic-api-key)' }),
      item({ item: 'note 1', text: 'Squash-merge', kind: 'decision', workspace: 'main-repo', workspace_id: workspace.id, outcome: 'skip', reason: 'superseded on 2026-12-04' }),
    ]))
    const { dialog } = await pick(memberImport)
    await within(dialog).findByText('Nothing to import: every item is already here, left out, or was removed, superseded or invalidated in this workspace.')
  })

  it('says why it will not bring back a note removed, superseded or invalidated in this workspace', async () => {
    const memberImport = vi.fn(async () => preview([
      item({ item: 'note 1', text: 'Use bun', kind: 'convention', workspace: 'main-repo', workspace_id: workspace.id, outcome: 'skip', reason: 'already a note' }),
      item({ item: 'note 2', text: 'Squash-merge', kind: 'decision', workspace: 'main-repo', workspace_id: workspace.id, outcome: 'skip', reason: 'removed by Alice on 2026-12-04' }),
    ]))
    const { dialog } = await pick(memberImport)
    await within(dialog).findByText('Nothing new: every item is already here, or was removed, superseded or invalidated in this workspace.')
    const notes = within(within(dialog).getByRole('list', { name: 'Team-memory notes' })).getAllByRole('listitem')
    expect(notes.map((row) => row.textContent)).toEqual([
      expect.stringMatching(/^"Use bun".*Already here$/),
      expect.stringMatching(/^"Squash-merge".*Removed by Alice on 2026-12-04Skipped$/),
    ])
    expect(notes[0]!.textContent).not.toContain('already a note')
    expect(within(dialog).getByRole('list', { name: 'Team-memory notes' }).previousElementSibling!.textContent).toBe('Team-memory notes1 already here, 1 skipped')
  })

  it('keeps rows in file order as a workspace is chosen', async () => {
    const memberImport = vi.fn(async (p: { workspaces?: Record<string, string> }) => preview([
      item({ item: 'note 1', text: 'Use bun', kind: 'convention', workspace: 'main-repo', workspace_id: workspace.id }),
      p.workspaces?.['old-api'] === twin.id
        ? item({ item: 'note 2', text: 'Releases go out on Tuesdays.', kind: 'decision', workspace: 'api', workspace_id: twin.id })
        : item({ item: 'note 2', text: 'Releases go out on Tuesdays.', kind: 'decision', workspace: 'old-api', outcome: 'leave', reason: 'no workspace named "old-api" that you reach' }),
    ], p.workspaces?.['old-api'] ? 'plan-mapped' : 'plan-1'))
    const { dialog } = await pick(memberImport)
    const notes = await within(dialog).findByRole('list', { name: 'Team-memory notes' })
    const texts = () => within(notes).getAllByRole('listitem').map((row) => row.textContent!.match(/^"[^"]*"/)?.[0])
    expect(texts()).toEqual(['"Use bun"', '"Releases go out on Tuesdays."'])
    await pickOption(within(dialog).getByRole('combobox', { name: /"old-api"/ }), /release/)
    await within(dialog).findByRole('button', { name: 'Import 2 items' })
    expect(texts()).toEqual(['"Use bun"', '"Releases go out on Tuesdays."'])
  })

  it('shows twenty rows a group and twenty names in file order, with tallies over the whole file', async () => {
    const left = Array.from({ length: 45 }, (_, n) => item({ item: `preference ${n + 1}`, text: `Scoped ${n + 1}`, workspace: `w${n + 1}`, outcome: 'leave', reason: `no workspace named "w${n + 1}" that you reach` }))
    const memberImport = vi.fn(async () => preview([...left, item({ item: 'preference 46', text: 'Brand new' })]))
    const { dialog } = await pick(memberImport)
    const list = await within(dialog).findByRole('list', { name: 'Preferences' })
    expect(within(dialog).getByText('45 need a workspace, 1 new')).toBeDefined()
    expect(within(list).getAllByRole('listitem')).toHaveLength(21)
    expect(within(list).queryByText('Brand new')).toBeNull()
    const names = within(dialog).getByRole('list', { name: 'Workspaces in the file' })
    expect(within(names).getAllByRole('combobox')).toHaveLength(20)
    expect(names.textContent).toContain('Show 20 more of 25 names not shown; their items stay left out until you choose')
    await userEvent.click(within(list).getByRole('button', { name: 'Show 20 more of 26 not shown' }))
    await userEvent.click(within(list).getByRole('button', { name: 'Show 6 more of 6 not shown' }))
    expect(within(list).getAllByRole('listitem')).toHaveLength(46)
    expect(within(list).getAllByRole('listitem').at(-1)!.textContent).toMatch(/^"Brand new".*New$/)
  }, 20_000) // twenty selects render slowly in jsdom on a loaded machine

  it('keeps Import off after Preview again until the new preview returns, and while it fails', async () => {
    let previews = 0
    const again = Promise.withResolvers<MemberImportResult>()
    const memberImport = vi.fn(async (p: { dry_run?: boolean }) => {
      if (!p.dry_run) throw conflict
      return ++previews === 1 ? preview([item({})]) : again.promise
    })
    const { dialog } = await pick(memberImport)
    await userEvent.click(await within(dialog).findByRole('button', { name: 'Import 1 item' }))
    expect((await within(dialog).findByRole('alert')).textContent).toContain('what this server would do changed since the preview, so nothing was imported')
    expect(within(dialog).getByRole('button', { name: 'Import 1 item' }).hasAttribute('disabled')).toBe(true)
    await userEvent.click(within(dialog).getByRole('button', { name: 'Preview again' }))
    await waitFor(() => expect(memberImport).toHaveBeenCalledTimes(3))
    expect(within(dialog).getByRole('button', { name: 'Import 1 item' }).hasAttribute('disabled')).toBe(true)
    again.reject(new Error('member.import: the server is shutting down'))
    expect((await within(dialog).findByRole('alert')).textContent).toContain('the server is shutting down')
    expect(within(dialog).getByRole('button', { name: 'Import 1 item' }).hasAttribute('disabled')).toBe(true)
    expect(memberImport.mock.calls.filter(([p]) => !p.dry_run)).toHaveLength(1)
  })

  it('stops asking for a workspace once a later preview resolves the name', async () => {
    let previews = 0
    const memberImport = vi.fn(async (p: { dry_run?: boolean }) => {
      if (!p.dry_run) throw conflict
      return ++previews === 1
        ? preview([item({}), item({ item: 'note 1', text: 'Use bun', kind: 'convention', workspace: 'docs-site', outcome: 'leave', reason: 'no workspace named "docs-site" that you reach' })])
        : preview([item({}), item({ item: 'note 1', text: 'Use bun', kind: 'convention', workspace: 'docs-site', workspace_id: otherWorkspace.id })], 'plan-2')
    })
    const { dialog } = await pick(memberImport)
    expect(await within(dialog).findByText((_, el) => el?.tagName === 'P' && el.textContent === 'Choose a workspace for "docs-site" to import its items.')).toBeDefined()
    await userEvent.click(within(dialog).getByRole('button', { name: 'Import 1 item' }))
    await userEvent.click(await within(dialog).findByRole('button', { name: 'Preview again' }))
    await within(dialog).findByRole('button', { name: 'Import 2 items' })
    expect(within(dialog).queryByText(/^Choose a workspace for/)).toBeNull()
    expect(within(dialog).queryByText('Needs a workspace')).toBeNull()
    expect(within(dialog).getByRole('combobox', { name: /"docs-site"/ })).toBeDefined()
  })

  it('offers a name that a later preview no longer resolves', async () => {
    let previews = 0
    const memberImport = vi.fn(async (p: { dry_run?: boolean }) => {
      if (!p.dry_run) throw conflict
      return ++previews === 1
        ? preview([item({}), item({ item: 'note 1', text: 'Use bun', kind: 'convention', workspace: 'docs-site', workspace_id: otherWorkspace.id })])
        : preview([item({}), item({ item: 'note 1', text: 'Use bun', kind: 'convention', workspace: 'docs-site', outcome: 'leave', reason: 'no workspace named "docs-site" that you reach' })], 'plan-2')
    })
    const { dialog } = await pick(memberImport)
    await userEvent.click(await within(dialog).findByRole('button', { name: 'Import 2 items' }))
    expect(within(dialog).queryByRole('combobox')).toBeNull()
    await userEvent.click(await within(dialog).findByRole('button', { name: 'Preview again' }))
    expect(await within(dialog).findByRole('combobox', { name: /"docs-site"/ })).toBeDefined()
  })

  it('leaves a name out by sending it, the same on preview and write, and shows the server’s answer', async () => {
    const chosen = 'you chose to leave out workspace "docs"'
    const memberImport = vi.fn(async (p: { leave_out?: string[]; dry_run?: boolean }) => preview([
      item({}),
      p.leave_out?.includes('docs')
        ? item({ item: 'note 1', text: 'Use bun', kind: 'convention', workspace: 'docs', outcome: 'leave', reason: chosen })
        : item({ item: 'note 1', text: 'Use bun', kind: 'convention', workspace: 'docs', outcome: 'leave', reason: 'no workspace named "docs" that you reach' }),
    ], p.leave_out ? 'plan-left' : 'plan-1'))
    const { dialog } = await pick(memberImport)
    const notes = await within(dialog).findByRole('list', { name: 'Team-memory notes' }, { timeout: 10000 })
    expect(within(notes).getByRole('listitem').textContent).toMatch(/Choose it under Workspaces in the file\.Needs a workspace$/)
    await pickOption(within(dialog).getByRole('combobox', { name: /"docs"/ }), 'Leave its items out')
    await waitFor(() => expect(within(notes).getByRole('listitem').textContent).toContain(`${chosen}Left out`))
    expect(within(notes).getByRole('listitem').querySelector('svg')).toBeNull()
    expect(memberImport).toHaveBeenLastCalledWith({ content_base64: b64, workspaces: {}, leave_out: ['docs'], recipe: true, dry_run: true })
    await userEvent.click(within(dialog).getByRole('button', { name: 'Import 1 item' }))
    await screen.findByRole('dialog', { name: 'Imported' })
    expect(memberImport).toHaveBeenLastCalledWith({ content_base64: b64, workspaces: {}, leave_out: ['docs'], recipe: true, plan: 'plan-left' })
  })

  it('offers a select for the name the server reads', async () => {
    const b = { ...otherWorkspace, id: 'wsp_b', name: 'b' }
    useStore.setState({ workspaces: { [b.id]: b } })
    const memberImport = vi.fn(async () => preview([
      item({ item: 'note 1', text: 'one', kind: 'convention', workspace: 'zzz', outcome: 'leave', reason: 'no workspace named "zzz" that you reach' }),
      item({ item: 'note 2', text: 'two', kind: 'convention', workspace: 'b', workspace_id: b.id }),
    ]))
    const { dialog } = await pick(memberImport)
    expect(await within(dialog).findByRole('combobox', { name: /"zzz"/ })).toBeDefined()
    expect(within(dialog).queryByRole('combobox', { name: /"b"/ })).toBeNull()
  })

  it('reads a workspace named like an object property as a name still to choose for', async () => {
    const memberImport = vi.fn(async () => preview(['constructor', '__proto__'].map((name, n) => item({ item: `note ${n + 1}`, text: `In ${name}`, kind: 'convention', workspace: name, outcome: 'leave', reason: `no workspace named "${name}" that you reach` }))))
    const { dialog } = await pick(memberImport)
    expect(await within(dialog).findByText('Choose a workspace for 2 names under Workspaces in the file to import their items.')).toBeDefined()
    expect(within(dialog).getAllByRole('combobox').map((c) => c.textContent)).toEqual(['Choose a workspace', 'Choose a workspace'])
    expect(within(dialog).queryByText(/^Nothing to import/)).toBeNull()
    expect(within(dialog).getByRole('button', { name: 'Cancel' })).toBeDefined()
  })

  it('locks the choices and dismissal while the write runs', async () => {
    const write = Promise.withResolvers<MemberImportResult>()
    const memberImport = vi.fn(async (p: { dry_run?: boolean }) => (p.dry_run
      ? preview([item({}), item({ item: 'note 1', text: 'Use bun', kind: 'convention', workspace: 'api', outcome: 'leave', reason: 'two workspaces' })])
      : write.promise))
    const { dialog } = await pick(memberImport)
    await userEvent.click(await within(dialog).findByRole('button', { name: 'Import 1 item' }))
    expect(within(dialog).getByRole('button', { name: 'Cancel' }).hasAttribute('disabled')).toBe(true)
    expect(within(dialog).getByRole('combobox').hasAttribute('disabled')).toBe(true)
    await userEvent.keyboard('{Escape}')
    expect(screen.getByRole('dialog', { name: 'Import' })).toBeDefined()
    write.resolve(preview([item({ id: 'pref-1' })]))
    expect(await screen.findByRole('dialog', { name: 'Imported' })).toBeDefined()
  })

  it('pins once on a double click and offers the button again when pinning fails', async () => {
    const pinning = Promise.withResolvers<never>()
    const memberImport = vi.fn(async (p: { dry_run?: boolean }) => preview([item({ item: 'note 1', text: 'Use bun', kind: 'convention', workspace: 'docs-site', workspace_id: otherWorkspace.id, pinned_for_me: true, ...(p.dry_run ? {} : { id: 'note-new' }) })]))
    const { client, dialog } = await pick(memberImport)
    vi.mocked(client.memoryPin).mockReturnValueOnce(pinning.promise)
    await userEvent.click(await within(dialog).findByRole('button', { name: 'Import 1 item' }))
    const done = await screen.findByRole('dialog', { name: 'Imported' })
    await userEvent.dblClick(within(done).getByRole('button', { name: 'Pin for me' }))
    expect(client.memoryPin).toHaveBeenCalledOnce()
    pinning.reject(new Error('memory.pin: the note is gone'))
    expect((await within(done).findByRole('alert')).textContent).toBe('the note is gone')
    expect(within(done).getByRole('button', { name: 'Pin for me' }).hasAttribute('disabled')).toBe(false)
  })

  it('shows what a stored pin of an imported note could not do', async () => {
    const said = 'Activity may not show that note-new was pinned: bus down'
    const memberImport = vi.fn(async (p: { dry_run?: boolean }) => preview([item({ item: 'note 1', text: 'Use bun', kind: 'convention', workspace: 'docs-site', workspace_id: otherWorkspace.id, pinned_for_me: true, ...(p.dry_run ? {} : { id: 'note-new' }) })]))
    const { client, dialog } = await pick(memberImport)
    vi.mocked(client.memoryPin).mockResolvedValueOnce({ item: memoryItem({ id: 'note-new' }), warnings: [said] })
    await userEvent.click(await within(dialog).findByRole('button', { name: 'Import 1 item' }))
    const done = await screen.findByRole('dialog', { name: 'Imported' })
    await userEvent.click(within(done).getByRole('button', { name: 'Pin for me' }))
    expect((await within(done).findByRole('status')).textContent).toBe(`Pinned ${said}`)
    expect(within(done).getByText('Pinned for you')).toBeDefined()
    expect(within(done).queryByRole('alert')).toBeNull()
  })

  it('shows a pin warning as a toast when the import dialog closed before the pin answered', async () => {
    const said = 'Activity may not show that note-new was pinned: bus down'
    const warning = vi.spyOn(toast, 'warning')
    const pinning = Promise.withResolvers<Awaited<ReturnType<Api['memoryPin']>>>()
    const memberImport = vi.fn(async (p: { dry_run?: boolean }) => preview([item({ item: 'note 1', text: 'Use bun', kind: 'convention', workspace: 'docs-site', workspace_id: otherWorkspace.id, pinned_for_me: true, ...(p.dry_run ? {} : { id: 'note-new' }) })]))
    const { client, dialog } = await pick(memberImport)
    vi.mocked(client.memoryPin).mockReturnValueOnce(pinning.promise)
    await userEvent.click(await within(dialog).findByRole('button', { name: 'Import 1 item' }))
    const done = await screen.findByRole('dialog', { name: 'Imported' })
    await userEvent.click(within(done).getByRole('button', { name: 'Pin for me' }))
    await userEvent.click(within(done).getByRole('button', { name: 'Close' }))
    await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull())
    pinning.resolve({ item: memoryItem({ id: 'note-new' }), warnings: [said] })
    await waitFor(() => expect(warning).toHaveBeenCalledWith(said))
    warning.mockRestore()
  })

  it('shows file text, a note’s kind and its files the way the CLI does', async () => {
    const memberImport = vi.fn(async () => preview([item({ item: 'note 1', text: 'Use bun in web/.\x1b[2J ‮gnp.', kind: 'con‮vention', workspace: 'docs-site', workspace_id: otherWorkspace.id, files: ['a⁦b'] })]))
    const { dialog } = await pick(memberImport)
    await within(dialog).findByText('"Use bun in web/.\\u001b[2J \\u202egnp."')
    expect(within(dialog).getByText('"con\\u202evention"')).toBeDefined()
    expect(dialog.textContent).toContain('Files: "a\\u2066b"')
  })

  it('names the sections it leaves alone, and counts apart those whose names the secret scanner flags', async () => {
    const memberImport = vi.fn(async () => ({ ...preview([item({})]), left_alone: ['sessions'], left_alone_flagged: 2 }))
    const { dialog } = await pick(memberImport)
    await within(dialog).findByText((_, el) => el?.tagName === 'P' && el.textContent === 'Left alone, since this server does not read them: "sessions".')
    expect(within(dialog).getByText('Left alone and not named: 2 sections whose names the secret scanner flags.')).toBeDefined()
  })

  it('refuses a file over 4 MiB before reading it', async () => {
    const memberImport = vi.fn()
    render(<PortableSection client={fakeApi({ memberImport: memberImport as never })} onImported={() => {}} />)
    await userEvent.upload(screen.getByLabelText('Export file to import'), new File([new Uint8Array(5 << 20)], 'big.json'))
    expect((await screen.findByRole('alert')).textContent).toBe('big.json is 5.0 MB, over the 4.0 MB limit of an export file (4194304 bytes)')
    expect(memberImport).not.toHaveBeenCalled()
  })

  it('offers Preview again when the upload timed out', async () => {
    const memberImport = vi.fn(async () => {
      if (memberImport.mock.calls.length === 1) throw new ApiError(408, 'member.import: the import body did not arrive in time', -32602)
      return preview([item({})])
    })
    const { dialog } = await pick(memberImport)
    expect((await within(dialog).findByRole('alert')).textContent).toContain('the import body did not arrive in time')
    await userEvent.click(within(dialog).getByRole('button', { name: 'Preview again' }))
    expect(await within(dialog).findByRole('button', { name: 'Import 1 item' })).toBeDefined()
  })

  it('offers Preview again when the server is busy, and shows a lost write as it is', async () => {
    let calls = 0
    const memberImport = vi.fn(async (p: { dry_run?: boolean }) => {
      calls++
      if (calls === 1) throw new ApiError(503, 'member.import: member import capacity is busy; retry later', -32010)
      if (!p.dry_run && calls === 3) throw new TypeError('Failed to fetch')
      return preview([item({})])
    })
    const { dialog } = await pick(memberImport)
    expect((await within(dialog).findByRole('alert')).textContent).toContain('member import capacity is busy; retry later')
    await userEvent.click(within(dialog).getByRole('button', { name: 'Preview again' }))
    await userEvent.click(await within(dialog).findByRole('button', { name: 'Import 1 item' }))
    expect((await within(dialog).findByRole('alert')).textContent).toBe('Failed to fetch')
    await userEvent.click(within(dialog).getByRole('button', { name: 'Import 1 item' }))
    expect(await screen.findByRole('dialog', { name: 'Imported' })).toBeDefined()
    expect(memberImport.mock.calls.filter(([p]) => !p.dry_run)).toEqual([[expect.objectContaining({ plan: 'plan-1' })], [expect.objectContaining({ plan: 'plan-1' })]])
  })

  it('shows a refused file’s real error and offers only Close', async () => {
    const refused = vi.fn(async () => {
      throw new ApiError(400, 'member.import: not a Cloudfield export file: its format is not "cloudfield-export"', -32602)
    })
    const { dialog } = await pick(refused)
    expect((await within(dialog).findByRole('alert')).textContent).toBe('not a Cloudfield export file: its format is not "cloudfield-export"')
    expect(dialog.textContent).not.toContain('Nothing is saved until')
    expect(within(dialog).getAllByRole('button').map((b) => b.textContent)).toEqual(['Close'])
  })
})

// What a person sees, not the DOM: outside white-space: pre or pre-wrap a
// browser collapses spaces, tabs and newlines; every space separator draws as
// a space and a private-use or unassigned code point as the same blank box.
function seen(root: Element): string {
  const walker = document.createTreeWalker(root, NodeFilter.SHOW_TEXT)
  let out = ''
  for (let node = walker.nextNode(); node; node = walker.nextNode()) {
    let text = node.textContent!.replace(/[\p{Co}\p{Cn}]/gu, '□').replace(/\p{Zs}/gu, ' ')
    if (!node.parentElement?.closest('.whitespace-pre-wrap, .whitespace-pre')) text = text.replace(/[ \t\n\r\f]+/g, ' ')
    out += text
  }
  return out
}

describe('import shows every value exactly', () => {
  async function rows(items: MemberImportItem[], extra: Partial<MemberImportResult> = {}) {
    const memberImport = vi.fn(async () => ({ ...preview(items), ...extra }))
    const client = fakeApi({ memberImport: memberImport as never })
    const view = render(<PortableSection client={client} onImported={() => {}} />)
    await userEvent.upload(screen.getByLabelText('Export file to import'), new File([file], 'cloudfield-export-2026-12-01.json', { type: 'application/json' }))
    const dialog = await screen.findByRole('dialog', { name: 'Import' }, { timeout: 10000 })
    const list = await within(dialog).findByRole('list', { name: 'Team-memory notes' }, { timeout: 10000 })
    return { dialog, view, rows: within(list).getAllByRole('listitem').map(seen) }
  }
  const note = (n: number, over: Partial<MemberImportItem>) => item({ item: `note ${n}`, text: 'Use bun', kind: 'convention', workspace: 'docs-site', workspace_id: otherWorkspace.id, ...over })
  const allDifferent = (list: string[]) => expect(new Set(list).size).toBe(list.length)

  it.each([
    ['newline, tab and space', ['Use\nbun', 'Use\tbun', 'Use bun']],
    ['two spaces and one', ['Use  bun', 'Use bun']],
    ['NBSP and space', ['Use bun', 'Use bun']],
    ['a typed \\u202e and a real U+202E', ['a\\u202eb', 'a‮b']],
    ['two private-use code points', ['a', 'a']],
    ['a text and the text-not-shown placeholder', [undefined, 'note 1, text not shown']],
  ])('tells apart texts: %s', async (_, texts) => {
    const { rows: shown } = await rows(texts.map((text, n) => note(n + 1, { text })))
    allDifferent(shown)
  })

  it('tells apart a kind and workspace split differently', async () => {
    const waiting = { workspace_id: undefined, outcome: 'leave' as const, reason: 'no workspace named that you reach' }
    const { rows: shown } = await rows([note(1, { ...waiting, kind: 'gotcha in api', workspace: 'web' }), note(2, { ...waiting, kind: 'gotcha', workspace: 'api in web' })])
    allDifferent(shown)
  })

  it('tells apart one cited file from two', async () => {
    const { rows: shown } = await rows([note(1, { files: ['a.go, b.go'] }), note(2, { files: ['a.go', 'b.go'] })])
    allDifferent(shown)
  })

  it('tells apart notes mapped to two workspaces that share a name', async () => {
    const { dialog, rows: shown } = await rows([note(1, { workspace: 'api', workspace_id: api.id }), note(2, { workspace: 'api', workspace_id: twin.id })])
    allDifferent(shown)
    expect(shown[1]).toContain(twin.id)
    expect(within(dialog).getByText(`(${twin.id})`).className).toBe('whitespace-nowrap')
  })

  it('tells apart one left-alone section from two', async () => {
    const leftAlone = async (names: string[]) => {
      const { dialog, view } = await rows([note(1, {})], { left_alone: names })
      const text = seen(within(dialog).getByText(/^Left alone, since/))
      view.unmount()
      return text
    }
    allDifferent([await leftAlone(['x, y']), await leftAlone(['x', 'y'])])
  })

  it('tells apart workspace names in the file that differ only in spaces', async () => {
    const waiting = (n: number, workspace: string) => note(n, { workspace, workspace_id: undefined, outcome: 'leave', reason: `no workspace named ${JSON.stringify(workspace)} that you reach` })
    const { dialog } = await rows([waiting(1, 'a  b'), waiting(2, 'a b'), waiting(3, 'a b')])
    const names = within(within(dialog).getByRole('list', { name: 'Workspaces in the file' })).getAllByRole('listitem').map(seen)
    allDifferent(names)
  })

  it('keeps right-to-left letters of a value in stored order', async () => {
    const { dialog } = await rows([note(1, { text: 'א 12', files: ['ב.go'] })])
    for (const value of ['"א 12"', '"ב.go"']) {
      const el = within(dialog).getByText(value)
      expect(el.tagName).toBe('BDO')
      expect(el.getAttribute('dir')).toBe('ltr')
    }
  })

  const choosing = note(1, { workspace: 'zzz', workspace_id: undefined, outcome: 'leave', reason: 'no workspace named "zzz" that you reach' })

  it('shows the name in a workspace choice in stored order, apart from its id, branch and owner', async () => {
    const { dialog } = await rows([choosing])
    const list = await openSelect(within(dialog).getByRole('combobox', { name: /"zzz"/ }))
    const option = within(list).getByRole('option', { name: /^"api" \(wsp_twin\), release, Owner: Bob$/ })
    const name = within(option).getByText('"api"')
    expect(name.tagName).toBe('BDO')
    expect(name.getAttribute('dir')).toBe('ltr')
  })

  it('tells apart workspace choices whose names hold the same right-to-left letters in another order', async () => {
    const a = { ...otherWorkspace, id: 'wsp_rtl_a', name: 'אב 1' }
    const b = { ...otherWorkspace, id: 'wsp_rtl_b', name: '1 אב' }
    useStore.setState({ workspaces: { [a.id]: a, [b.id]: b } })
    const { dialog } = await rows([choosing])
    const trigger = within(dialog).getByRole('combobox', { name: /"zzz"/ })
    const names = within(await openSelect(trigger)).getAllByRole('option').slice(1).map((o) => o.querySelector('bdo'))
    expect(names.map((n) => [n?.tagName, n?.getAttribute('dir')])).toEqual([['BDO', 'ltr'], ['BDO', 'ltr']])
    allDifferent(names.map((n) => n!.textContent!))
    await userEvent.keyboard('{Escape}')
    await pickOption(trigger, '"1 אב"')
    await waitFor(() => expect(trigger.querySelector('bdo')?.textContent).toBe('"1 אב"'))
  })
})

describe('visible', () => {
  // The CLI's cases: TestImportPreviewShowsInvisibleCharacters and TestImportPreviewIsOneToOne in cmd/cloudfield/import_test.go, then printable's in control_char_output_test.go.
  it.each([
    ['Use tabs.', 'Use tabs.'],
    ['café naïve', 'café naïve'],
    ['é and \u{1F600}', 'é and \u{1F600}'],
    ['Use tabs.\u{1F600}︀\u{E0100}\u{E01EF}', 'Use tabs.\u{1F600}\\ufe00\\U000e0100\\U000e01ef'],
    ['❤️', '❤\\ufe0f'],
    ['a‮b​c\u{E0041}', 'a\\u202eb\\u200bc\\U000e0041'],
    ['line para end', 'line\\u2028para\\u2029end'],
    ['a͏bᅟᅠㅤﾠ឴', 'a\\u034fb\\u115f\\u1160\\u3164\\uffa0\\u17b4'],
    ['blank⠀here', 'blank\\u2800here'],
    ['bell\x07', 'bell\\u0007'],
    ['a\x1bb\x07\x7fc\u009bd', 'a\\u001bb\\u0007\\u007fc\\u009bd'],
    ['\\u202e', '\\\\u202e'],
    ['a\u00a0b', 'a\\u00a0b'],
    ['a\nb', 'a\\u000ab'],
    ['a\tb', 'a\\u0009b'],
    ['a\ue000', 'a\\ue000'],
    ['東京の設定', '東京の設定'],
  ])('%j shows as %j', (text, want) => {
    expect(visible(text)).toBe(want)
  })

  it('quotes a value with its quotes escaped', () => {
    expect(quoted('say "hi" \\ \u05d0')).toBe('"say \\"hi\\" \\\\ \u05d0"')
  })
})

it('labels an imported preference as imported', () => {
  const preference: Preference = { id: 'pref-1', text: 'Prefer table output', enabled: true, source: 'import', created_at: '2026-12-01T10:00:00Z', updated_at: '2026-12-01T10:00:00Z' }
  render(<ul><PreferenceRow preference={preference} client={fakeApi()} workspaceName={undefined} activeWorkspace="" highlighted={false} onChanged={() => {}} onForgotten={() => {}} /></ul>)
  expect(screen.getByText('Imported')).toBeDefined()
})
