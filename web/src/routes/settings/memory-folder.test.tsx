import { act, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { strFromU8, strToU8, unzipSync, Zip, ZipPassThrough, zipSync } from 'fflate'
import { saveFile } from '@/lib/download'
import type { MemoryPushItem, MemoryPushParams } from '@/lib/memory-types'
import { MemorySection } from '@/routes/settings/memory'
import { pushCounts, pushedWords, refusedWords, zipFiles } from '@/routes/settings/memory-folder'
import { useStore } from '@/store'
import { fakeApi, serverInfo, workspace } from '@/test/fixtures'
import { memoryEntry, memoryServer, sampleEntries, shop } from '@/test/memory-fake'
import { atViewport } from '@/test/viewport'

vi.mock('@/lib/download', () => ({ saveFile: vi.fn() }))

const lesson = '---\nid: mem-1\npath: lessons/flaky-ci.md\nversion: 1\n---\nretry once'

function seed(features: string[], entry?: string) {
  useStore.setState({
    ...useStore.getInitialState(),
    info: { ...serverInfo, features: [...(serverInfo.features ?? []), ...features] },
    hydrated: true,
    identityKey: 'member-a',
    capabilities: { gateway: 'remote', methods: ['*'], ws: [] },
    route: { name: 'settings', params: { section: 'memory', ...(entry ? { entry } : {}) } },
  }, true)
}

const edit: MemoryPushItem = { path: 'lessons/flaky-ci.md', outcome: 'edit', id: 'mem-1', from_version: 1, patch: 'diff --git a/lessons/flaky-ci.md b/lessons/flaky-ci.md\n--- a/lessons/flaky-ci.md\n+++ b/lessons/flaky-ci.md\n@@ -5 +5 @@\n-retry once\n+retry twice\n' }
const header = (old: string[], next: string[]) => ['diff --git a/lessons/flaky-ci.md b/lessons/flaky-ci.md', '--- a/lessons/flaky-ci.md', '+++ b/lessons/flaky-ci.md', '@@ -5,11 +5,10 @@', ' scope: all', ' share: mine', ' state: active', ...old.map((l) => `-${l}`), ...next.map((l) => `+${l}`), ' ---']
const assistantWrote = ['written_by: assistant', 'source: session:run-1', 'trust: own', 'confirmed: false', "reason: CI failed twice (the Assistant's summary)", 'version: 1']
const youWrote = ['written_by: person', 'source: import', 'trust: person', 'confirmed: true', 'version: 2']
const fullEdit: MemoryPushItem = { path: 'lessons/flaky-ci.md', outcome: 'edit', id: 'mem-1', from_version: 1, patch: [...header(assistantWrote, youWrote), '-retry once', '+retry twice', ''].join('\n') }
const headerOnly: MemoryPushItem = { path: 'lessons/flaky-ci.md', outcome: 'edit', id: 'mem-1', from_version: 1, patch: [...header(['version: 1'], ['reason: seen on two runners', 'version: 2']), ' retry once', ''].join('\n') }
const pushed = memoryEntry({ path: 'context/new.md', id: 'mem-pushed', state: 'quarantined', trust: 'outside', written_by: 'person', confirmed: false, source: 'import', body: 'new' })
const rule: MemoryPushItem = { path: 'rules/merges.md', outcome: 'refused', reason: 'assistant.memory.push: rules/merges.md: rules are changed on the Rules page; a push changes no rule' }

function show(preview: MemoryPushItem[], written: MemoryPushItem[] = preview, entries = sampleEntries()) {
  const server = memoryServer(entries)
  const client = fakeApi({
    ...server.api,
    assistantSettings: vi.fn(async () => ({ auto_approve: false, suggest_auto_approve: false, suggestion_off: false, share_view: false, preferences_enabled: true })),
    assistantMemoryExport: vi.fn(async ({ private: priv }: { private?: boolean } = {}) => ({
      files: [{ path: 'lessons/flaky-ci.md', content: lesson }, ...(priv ? [{ path: 'private/diary.md', content: '---\n---\nmine' }] : [])],
      private: !!priv,
      at: '2026-12-18T10:00:00Z',
    })),
    assistantMemoryPush: vi.fn(async (p: MemoryPushParams) => (p.dry_run ? { items: preview, plan: 'plan-1', written: false } : { items: written, plan: 'plan-1', written: true })),
  })
  render(<MemorySection client={client} />)
  return client
}

function pickZip(files: Record<string, string>) {
  const zip = new File([zipSync(Object.fromEntries(Object.entries(files).map(([k, v]) => [k, strToU8(v)])))], 'cloudfield-memory-2026-12-18.zip', { type: 'application/zip' })
  fireEvent.change(screen.getByTestId('memory-folder-picker'), { target: { files: [zip] } })
}

async function previewRow(path: string) {
  const dialog = await screen.findByRole('dialog')
  return waitFor(() => {
    const row = dialog.querySelector<HTMLElement>(`[data-push-row="${path}"]`)
    if (!row) throw new Error(`the preview has no row for ${path}`)
    return row
  })
}

describe('Memory as files', () => {
  beforeEach(() => {
    vi.clearAllMocks()
  })

  it('reads a zip of the folder itself and leaves out dot files', () => {
    const zip = zipSync({ 'memory/lessons/a.md': strToU8('a'), 'memory/.git/config': strToU8('x'), 'memory/context/.b.md.swp': strToU8('x') })
    expect(zipFiles(zip)).toEqual([{ path: 'lessons/a.md', content: 'a' }])
    expect(zipFiles(zipSync({ 'lessons/a.md': strToU8('a'), 'notes.md': strToU8('b') }))).toEqual([{ path: 'lessons/a.md', content: 'a' }, { path: 'notes.md', content: 'b' }])
  })

  it('refuses a zip holding one path twice, and one past the bounds, before the preview', () => {
    const chunks: Uint8Array[] = []
    const twice = new Zip((err, chunk) => {
      if (err) throw err
      chunks.push(chunk)
    })
    for (const words of ['retry once', 'retry twice']) {
      const file = new ZipPassThrough('memory/lessons/flaky-ci.md')
      twice.add(file)
      file.push(strToU8(words), true)
    }
    twice.end()
    expect(() => zipFiles(new Uint8Array(chunks.flatMap((c) => [...c])))).toThrow('the folder holds lessons/flaky-ci.md twice')
    expect(() => zipFiles(zipSync({ 'context/big.md': strToU8('x'.repeat((4 << 20) + 1)) }))).toThrow('assistant.memory.push: a push takes at most 1,050 files and 4 MiB')
    expect(() => zipFiles(zipSync(Object.fromEntries(Array.from({ length: 1051 }, (_, i) => [`context/n-${i}.md`, strToU8('n')]))))).toThrow('a push takes at most 1,050 files')
  })

  it('measures a zip after dropping its one top folder', () => {
    const body = 'x'.repeat((4 << 20) - 'context/big.md'.length)
    expect(zipFiles(zipSync({ 'context/big.md': strToU8(body) }))).toHaveLength(1)
    expect(zipFiles(zipSync({ 'exported-memory/context/big.md': strToU8(body) }))).toEqual([{ path: 'context/big.md', content: body }])
  })

  it('counts 0, 1 and 2 of each outcome in the plural they need', () => {
    const many = (outcome: MemoryPushItem['outcome'], n: number) => Array.from({ length: n }, (_, i) => ({ path: `${outcome}-${i}`, outcome }))
    expect(pushCounts([])).toBe('0 unchanged · 0 edits · 0 new · 0 refused')
    expect(pushCounts([...many('unchanged', 1), ...many('edit', 1), ...many('new', 1), ...many('refused', 1)])).toBe('1 unchanged · 1 edit · 1 new · 1 refused')
    expect(pushCounts([...many('unchanged', 2), ...many('edit', 2), ...many('new', 2), ...many('refused', 2)])).toBe('2 unchanged · 2 edits · 2 new · 2 refused')
    expect(pushedWords([...many('edit', 1), ...many('new', 1)])).toBe('Pushed: 1 edit saved, 1 new entry kept apart in Quarantined for your review.')
    expect(pushedWords([...many('edit', 2), ...many('new', 2)])).toBe('Pushed: 2 edits saved, 2 new entries kept apart in Quarantined for your review.')
    expect(pushedWords([...many('edit', 1)])).toBe('Pushed: 1 edit saved.')
    expect(refusedWords(1)).toBe('Push is off: 1 file is refused. Undo that change and push again.')
    expect(refusedWords(2)).toBe('Push is off: 2 files are refused. Undo those changes and push again.')
  })

  it('counts a preview and words a push as the design does', () => {
    expect(pushCounts([edit, rule, { path: 'a', outcome: 'unchanged' }])).toBe('1 unchanged · 1 edit · 0 new · 1 refused')
    expect(pushedWords([{ path: 'a', outcome: 'unchanged' }])).toBe('Nothing changed: the folder matches your memory.')
    expect(pushedWords([edit, { path: 'context/n.md', outcome: 'new' }])).toBe('Pushed: 1 edit saved, 1 new entry kept apart in Quarantined for your review.')
  })

  it('is not shown while assistant-actions is off', async () => {
    seed(['assistant-memory'])
    show([])
    expect(await screen.findByText('Assistant memory · only you can read it.')).toBeDefined()
    expect(screen.queryByRole('heading', { name: 'Memory as files' })).toBeNull()
  })

  it('exports a zip of Markdown files, private notes only when ticked', async () => {
    seed(['assistant-memory', 'assistant-actions'])
    const client = show([])
    const section = (await screen.findByRole('heading', { name: 'Memory as files' })).closest('section')!
    expect(within(section).getByText('Downloads your memory as Markdown files on this device. Cloudfield keeps no copy of the download.')).toBeDefined()
    expect(within(section).getByText('Upload an edited export to update your memory. Edits to your entries are saved as new versions. New files are kept apart until you keep them. Rules and decisions are changed only on their pages. Push never deletes or forgets anything.')).toBeDefined()
    fireEvent.click(within(section).getByRole('checkbox', { name: 'Include private notes' }))
    fireEvent.click(within(section).getByRole('button', { name: 'Export as .zip' }))
    await waitFor(() => expect(saveFile).toHaveBeenCalled())
    expect(client.assistantMemoryExport).toHaveBeenCalledWith({ private: true })
    const [blob, name] = vi.mocked(saveFile).mock.calls[0]!
    expect(name).toMatch(/^cloudfield-memory-\d{4}-\d{2}-\d{2}\.zip$/)
    const files = unzipSync(new Uint8Array(await blob.arrayBuffer()))
    expect(Object.keys(files).sort()).toEqual(['lessons/flaky-ci.md', 'private/diary.md'])
    expect(strFromU8(files['lessons/flaky-ci.md']!)).toBe(lesson)
  })

  it('previews a push refused first, then edits, then new, and says why Push is off', async () => {
    seed(['assistant-memory', 'assistant-actions'])
    const client = show([{ path: 'context/b.md', outcome: 'new' }, edit, rule, { path: 'context/a.md', outcome: 'unchanged' }])
    await screen.findByRole('heading', { name: 'Memory as files' })
    pickZip({ 'lessons/flaky-ci.md': lesson.replace('retry once', 'retry twice'), 'rules/merges.md': '---\n---\nnever ask', 'context/a.md': 'x', 'context/b.md': '---\n---\nb' })
    const dialog = await screen.findByRole('dialog')
    expect(await within(dialog).findByText('1 unchanged · 1 edit · 1 new · 1 refused')).toBeDefined()
    expect(within(dialog).getByText('Push is off: 1 file is refused. Undo that change and push again.').className).toMatch(/text-state-failed/)
    const rows = within(dialog).getByRole('list', { name: 'Files that change' })
    expect(within(rows).getAllByRole('listitem').map((li) => li.getAttribute('data-push-row'))).toEqual(['rules/merges.md', 'lessons/flaky-ci.md', 'context/b.md'])
    expect(within(rows).getByText(rule.reason!)).toBeDefined()
    expect(within(rows).getByText('retry twice')).toBeDefined()
    expect(within(dialog).getByRole('button', { name: 'Push' })).toHaveProperty('disabled', true)
    expect(client.assistantMemoryPush).toHaveBeenCalledTimes(1)
    expect(vi.mocked(client.assistantMemoryPush).mock.calls[0]![0].dry_run).toBe(true)
  })

  it('pushes what the preview showed with its plan and offers Review for new entries', async () => {
    seed(['assistant-memory', 'assistant-actions'])
    const added: MemoryPushItem = { path: 'context/new.md', outcome: 'new' }
    const client = show([edit, added], [edit, added], [...sampleEntries(), pushed])
    await screen.findByRole('heading', { name: 'Memory as files' })
    pickZip({ 'lessons/flaky-ci.md': lesson.replace('retry once', 'retry twice'), 'context/new.md': '---\n---\nnew' })
    const dialog = await screen.findByRole('dialog')
    await within(dialog).findByText('0 unchanged · 1 edit · 1 new · 0 refused')
    fireEvent.click(within(dialog).getByRole('button', { name: 'Push' }))
    expect(await screen.findByText('Pushed: 1 edit saved, 1 new entry kept apart in Quarantined for your review.')).toBeDefined()
    const write = vi.mocked(client.assistantMemoryPush).mock.calls[1]![0]
    expect(write.plan).toBe('plan-1')
    expect(write.dry_run).toBeUndefined()
    expect(write.files.map((f) => f.path)).toEqual(['context/new.md', 'lessons/flaky-ci.md'])
    for (const [call] of vi.mocked(client.assistantMemoryPush).mock.calls) expect(call.expected_member_id).toBe(serverInfo.member!.id)
    const scrolled = vi.fn()
    Element.prototype.scrollIntoView = scrolled
    fireEvent.click(screen.getByRole('button', { name: 'Review' }))
    const list = await screen.findByRole('region', { name: 'Quarantined' })
    await waitFor(() => expect(list.querySelector('[data-entry="mem-pushed"]')?.getAttribute('aria-current')).toBe('true'))
    expect(useStore.getState().route.params.entry).toBe('context/new.md')
    expect(within(list.querySelector<HTMLElement>('[data-entry="mem-pushed"]')!).getByText('from a pushed folder')).toBeDefined()
    expect(await screen.findByRole('button', { name: 'Keep' })).toBeDefined()
    expect(screen.getByRole('button', { name: 'Drop' })).toBeDefined()
    expect(scrolled.mock.contexts).toContain(document.getElementById('memory-browser'))
  })

  it('shows an edit as its body diff under the header lines that change, in words', async () => {
    seed(['assistant-memory', 'assistant-actions'])
    show([fullEdit])
    await screen.findByRole('heading', { name: 'Memory as files' })
    pickZip({ 'lessons/flaky-ci.md': 'x' })
    const row = await previewRow('lessons/flaky-ci.md')
    expect(await within(row).findByText("Header: written by you, confirmed, version 1 → 2; the Assistant's reason is removed.")).toBeDefined()
    expect(within(row).getByText('retry twice')).toBeDefined()
    expect(within(row).queryByText('written_by: assistant')).toBeNull()
    expect(within(row).getByText('+1')).toBeDefined()
    expect(within(row).getByText('−1')).toBeDefined()
    const toggle = within(row).getByRole('button', { name: 'Show header lines' })
    expect(toggle.getAttribute('aria-expanded')).toBe('false')
    fireEvent.click(toggle)
    expect(within(row).getByText('-written_by: assistant')).toBeDefined()
    expect(within(row).getByText('+version: 2')).toBeDefined()
  })

  it('shows the move from shareable to mine before pushing an edit', async () => {
    seed(['assistant-memory', 'assistant-actions', 'assistant-team'])
    const patch = [
      `diff --git a/${edit.path} b/${edit.path}`, `--- a/${edit.path}`, `+++ b/${edit.path}`, '@@ -3,12 +3,12 @@',
      ` path: ${edit.path}`, ' kind: lesson', ' scope: all', '-share: shareable', '+share: mine', ' state: active',
      ' written_by: person', '-source: settings', '+source: import', ' trust: person', ' confirmed: true',
      '-version: 2', '+version: 3', ' ---', '-retry once', '+retry twice', '',
    ].join('\n')
    show([{ ...edit, from_version: 2, patch }])
    await screen.findByRole('heading', { name: 'Memory as files' })
    pickZip({ [edit.path]: 'x' })
    const row = (await screen.findByRole('dialog')).querySelector<HTMLElement>('[data-push-row="lessons/flaky-ci.md"]')!
    expect(await within(row).findByText(/shareable → mine/)).toBeDefined()
    fireEvent.click(within(row).getByRole('button', { name: 'Show header lines' }))
    expect(within(row).getByText('-share: shareable')).toBeDefined()
    expect(within(row).getByText('+share: mine')).toBeDefined()
  })

  it.each([true, false])('refreshes a search hit from a different folder after a push with Team %s', async (team) => {
    atViewport(1440, { pointer: 'fine' })
    seed(['assistant-memory', 'assistant-actions', ...(team ? ['assistant-team', 'assistant-memory-peer-preview'] : [])], 'lessons/')
    useStore.setState({ workspaces: { [shop.id]: { ...workspace, ...shop } } })
    const note = memoryEntry({ path: 'context/tools.md', id: 'mem-tools', workspace_id: shop.id, body: 'retry once', share: 'shareable', version: 2 })
    const latest = memoryEntry({ ...note, share: 'mine', body: 'retry twice', version: 3 })
    const item = { ...edit, id: note.id, path: note.path, from_version: note.version, patch: edit.patch!.replaceAll(edit.path, note.path) }
    const client = show([item], [item], [note])
    const fetch = vi.fn().mockResolvedValueOnce(Response.json({ quote: { ...note, source_kind: 'settings' } }))
    vi.stubGlobal('fetch', fetch)
    try {
      fireEvent.change(await screen.findByRole('searchbox', { name: 'Search memory' }), { target: { value: 'retry' } })
      fireEvent.click(await screen.findByRole('button', { name: /context\/tools\.md/ }))
      await screen.findByRole('radio', { name: 'Shareable', checked: true })
      if (team) {
        fireEvent.click(screen.getByRole('button', { name: 'Preview as teammate' }))
        expect((await screen.findByRole('blockquote')).textContent).toBe(note.body)
        vi.mocked(client.assistantMemorySearch).mockResolvedValue({ entries: [latest] })
      }
      pickZip({ [note.path]: 'retry twice' })
      const dialog = await screen.findByRole('dialog')
      const push = await within(dialog).findByRole('button', { name: 'Push' })
      await act(async () => { fireEvent.click(push) })
      await screen.findByText('Pushed: 1 edit saved.')
      if (!team) {
        expect(screen.getByRole('radio', { name: 'Shareable', checked: true })).toBeDefined()
        expect(client.assistantMemorySearch).toHaveBeenCalledTimes(1)
        expect(fetch).not.toHaveBeenCalled()
        return
      }
      expect(screen.queryByRole('blockquote')).toBeNull()
      expect(screen.queryByRole('radio', { name: 'Shareable' })).toBeNull()
      expect(within(screen.getByRole('article', { name: note.path })).queryByText('Shareable')).toBeNull()
      const results = screen.getByRole('region', { name: 'Search results' })
      await waitFor(() => expect(results.textContent).toContain('retry twice'))
      expect(within(results).queryByText('Shareable')).toBeNull()
      const read = Promise.withResolvers<Awaited<ReturnType<typeof client.assistantMemoryRead>>>()
      vi.mocked(client.assistantMemoryRead).mockReturnValueOnce(read.promise)
      fireEvent.click(screen.getByRole('button', { name: 'Show the new version' }))
      expect(screen.queryByRole('button', { name: 'Edit' })).toBeNull()
      await act(async () => read.resolve({ entry: latest, markdown: latest.body }))
      expect(await screen.findByRole('radio', { name: 'Mine', checked: true })).toBeDefined()
      fireEvent.click(screen.getByRole('button', { name: 'Edit' }))
      expect(screen.getByLabelText('Body')).toHaveProperty('value', latest.body)
      expect(fetch).toHaveBeenCalledTimes(1)
    } finally {
      vi.unstubAllGlobals()
    }
  })

  it('keeps an open draft while a Team folder push updates the same entry', async () => {
    seed(['assistant-memory', 'assistant-actions', 'assistant-team'], edit.path)
    const client = show([edit], [edit], [memoryEntry({ id: edit.id, path: edit.path, body: 'retry once', share: 'shareable' })])
    fireEvent.click(await screen.findByRole('button', { name: 'Edit' }))
    fireEvent.change(screen.getByLabelText('Body'), { target: { value: 'My draft' } })
    pickZip({ [edit.path]: 'retry twice' })
    const dialog = await screen.findByRole('dialog')
    const push = await within(dialog).findByRole('button', { name: 'Push' })
    await act(async () => { fireEvent.click(push) })
    await screen.findByText('Pushed: 1 edit saved.')
    expect(screen.getByLabelText('Body')).toHaveProperty('value', 'My draft')
    expect(screen.getByText(/The folder push changed this entry\. Copy any draft/)).toBeDefined()
    expect(screen.getByRole('button', { name: 'Save' })).toHaveProperty('disabled', true)
    fireEvent.submit(screen.getByLabelText('Body').closest('form')!)
    fireEvent.click(screen.getByRole('button', { name: 'Cancel' }))
    expect(client.assistantMemoryEdit).not.toHaveBeenCalled()
    expect(screen.getByRole('button', { name: 'Show the new version' })).toBeDefined()
  })

  it('shows the header lines of an edit whose body did not change', async () => {
    seed(['assistant-memory', 'assistant-actions'])
    show([headerOnly])
    await screen.findByRole('heading', { name: 'Memory as files' })
    pickZip({ 'lessons/flaky-ci.md': 'x' })
    const row = await previewRow('lessons/flaky-ci.md')
    expect(await within(row).findByText('Header: version 1 → 2; a reason is added.')).toBeDefined()
    expect(within(row).getByText('+reason: seen on two runners')).toBeDefined()
    expect(within(row).queryByRole('region')).toBeNull()
  })

  it('offers only Close when the folder cannot be read or nothing changed', async () => {
    seed(['assistant-memory', 'assistant-actions'])
    const client = show([])
    vi.mocked(client.assistantMemoryPush).mockRejectedValueOnce(new Error('assistant.memory.push: signed in as a different member'))
    await screen.findByRole('heading', { name: 'Memory as files' })
    pickZip({ 'lessons/flaky-ci.md': 'x' })
    const dialog = await screen.findByRole('dialog')
    expect((await within(dialog).findByRole('alert')).textContent).toBe('signed in as a different member. Reload the page to push as the member you are signed in as.')
    expect(within(dialog).queryByText(/^Reading/)).toBeNull()
    const footer = dialog.querySelector<HTMLElement>('[data-slot="dialog-footer"]')!
    expect(within(footer).getAllByRole('button').map((b) => b.textContent)).toEqual(['Close'])
    fireEvent.click(within(footer).getByRole('button', { name: 'Close' }))
    await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull())
    pickZip({ 'lessons/flaky-ci.md': lesson })
    const again = await screen.findByRole('dialog')
    await within(again).findByText('Nothing changed: the folder matches your memory.')
    expect(within(again.querySelector<HTMLElement>('[data-slot="dialog-footer"]')!).getAllByRole('button').map((b) => b.textContent)).toEqual(['Close'])
  })

  it('on a phone offers Review as a full-size button naming the count', async () => {
    seed(['assistant-memory', 'assistant-actions'])
    atViewport(390, { pointer: 'coarse' })
    const added = (path: string): MemoryPushItem => ({ path, outcome: 'new' })
    show([added('context/a.md'), added('context/b.md')])
    fireEvent.click(within(await screen.findByRole('list', { name: 'Memory as files' })).getByRole('button'))
    pickZip({ 'context/a.md': 'a', 'context/b.md': 'b' })
    const dialog = await screen.findByRole('dialog')
    await within(dialog).findByText('0 unchanged · 0 edits · 2 new · 0 refused')
    fireEvent.click(within(dialog).getByRole('button', { name: 'Push' }))
    const review = await screen.findByRole('button', { name: 'Review 2 new entries' })
    expect(review.className).toMatch(/\bh-11\b/)
    fireEvent.click(review)
    expect(useStore.getState().route.params.entry).toBe(':quarantined')
  })

  it('shows the server refusing a stale plan and writes nothing else', async () => {
    seed(['assistant-memory', 'assistant-actions'])
    const client = show([edit])
    vi.mocked(client.assistantMemoryPush).mockImplementation(async (p: MemoryPushParams) => {
      if (p.dry_run) return { items: [edit], plan: 'plan-1', written: false }
      throw new Error('assistant.memory.push: your memory or the folder changed since the preview; preview again')
    })
    await screen.findByRole('heading', { name: 'Memory as files' })
    pickZip({ 'lessons/flaky-ci.md': 'x' })
    const dialog = await screen.findByRole('dialog')
    await within(dialog).findByText('0 unchanged · 1 edit · 0 new · 0 refused')
    fireEvent.click(within(dialog).getByRole('button', { name: 'Push' }))
    expect((await within(dialog).findByRole('alert')).textContent).toBe('your memory or the folder changed since the preview; preview again')
  })

  it('on a phone is a row of the Memory list that opens the section as a page, taking a .zip', async () => {
    seed(['assistant-memory', 'assistant-actions'])
    atViewport(390, { pointer: 'coarse' })
    show([])
    const row = within(await screen.findByRole('list', { name: 'Memory as files' })).getByRole('button')
    fireEvent.click(row)
    expect(useStore.getState().route.params.entry).toBe(':files')
    expect(await screen.findByRole('heading', { name: 'Memory as files' })).toBeDefined()
    expect(screen.getByRole('button', { name: 'Push a folder…' })).toBeDefined()
    expect(screen.getByTestId('memory-folder-picker').getAttribute('accept')).toBe('.zip,application/zip')
    pickZip({ 'lessons/flaky-ci.md': lesson })
    const dialog = await screen.findByRole('dialog')
    await within(dialog).findByText('Nothing changed: the folder matches your memory.')
    expect(dialog.className).not.toMatch(/h-\[100dvh\]/)
    expect(dialog.querySelector('[data-slot="dialog-footer"]')!.className).toMatch(/\bsticky\b/)
  })
})
