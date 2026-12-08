import { describe, expect, it } from 'vitest'
import { createRootStore } from '@/store'
import { filesKey, followKey, homeKey, normalizeSavedFileTabs } from '@/store/files'
import { run } from '@/test/fixtures'

const document = {
  content: 'package main\n',
  truncated: false,
  binary: false,
  size: 13,
  revision: 'r1',
  writable: true,
}

describe('files cache', () => {
  it('stores entries and invalidates every cached run value', () => {
    const store = createRootStore()
    const runKey = filesKey('ws-1', 'run-1', 'src')
    const baseKey = filesKey('ws-1', '', '')
    store.getState().setTree(runKey, {
      entries: [{ name: 'main.go', kind: 'file', size: 12 }],
    })
    store.getState().setDocument(runKey, document)
    store.getState().setTree(baseKey, { entries: [] })

    expect(store.getState().trees[runKey]?.entries[0].name).toBe('main.go')
    expect(store.getState().documents[runKey]?.content).toBe('package main\n')
    store.getState().invalidateRun('run-1')
    expect(store.getState().trees[runKey]).toBeUndefined()
    expect(store.getState().documents[runKey]).toBeUndefined()
    expect(store.getState().trees[baseKey]?.entries).toEqual([])
  })

  it('invalidates a run file cache when a diff snapshot lands unmounted', () => {
    const store = createRootStore()
    const runKey = filesKey('ws-1', 'run-1', 'src')
    store.getState().setTree(runKey, { entries: [] })
    store.getState().setDocument(runKey, {
      content: 'stale\n',
      truncated: false,
      binary: false,
      size: 6,
      revision: 'stale',
      writable: true,
    })
    store.getState().setFileDiff(runKey, { patch: 'stale', truncated: false })

    store.getState().noteDiffSnapshot('run-1', { time: '2026-09-03T00:00:00Z', files: [] })

    const state = store.getState()
    expect(state.diffs['run-1']?.revision).toBe(1)
    expect(state.trees[runKey]).toBeUndefined()
    expect(state.documents[runKey]).toBeUndefined()
    expect(state.fileDiffs[runKey]).toBeUndefined()
  })

  it('keeps edits typed while a captured save is in flight', () => {
    const store = createRootStore()
    const key = filesKey('ws-1', 'run-1', 'settings.json')
    store.getState().setDocument(key, { ...document, content: '{"old":true}\n', revision: 'r1', size: 13 })
    store.getState().updateDraft(key, '{"old":false}\n')
    store.getState().updateDraft(key, '{"new":true}\n')

    store.getState().markDraftSaved(key, '{"old":false}\n', {
      content: '{"old":false}\n',
      truncated: false,
      binary: false,
      size: 14,
      revision: 'r2',
      writable: true,
    })

    const draft = store.getState().drafts[key]
    expect(draft?.content).toBe('{"new":true}\n')
    expect(draft?.baseContent).toBe('{"old":false}\n')
    expect(draft?.baseRevision).toBe('r2')
  })
  it('preserves an undo back to the original while that save is pending', () => {
    const store = createRootStore()
    const key = filesKey('ws-1', 'run-1', 'settings.json')
    store.getState().setDocument(key, { ...document, content: 'A\n', revision: 'r1', size: 2 })
    store.getState().updateDraft(key, 'B\n')
    store.getState().setDraft(key, { ...store.getState().drafts[key]!, content: 'B\n', saving: true })
    store.getState().updateDraft(key, 'A\n')
    store.getState().markDraftSaved(key, 'B\n', {
      content: 'B\n',
      truncated: false,
      binary: false,
      size: 2,
      revision: 'r2',
      writable: true,
    })

    const draft = store.getState().drafts[key]
    expect(draft?.content).toBe('A\n')
    expect(draft?.baseContent).toBe('B\n')
    expect(draft?.baseRevision).toBe('r2')
    expect(draft?.saving).toBe(false)
  })

  it('keeps dirty drafts when a live run cache is invalidated', () => {
    const store = createRootStore()
    const key = filesKey('ws-1', 'run-1', 'settings.json')
    store.getState().setDocument(key, document)
    store.getState().updateDraft(key, 'changed\n')
    store.getState().invalidateRun('run-1')

    expect(store.getState().drafts[key]?.content).toBe('changed\n')
  })

  it('carries a moved home folder and drops what is left of a deleted one', () => {
    const store = createRootStore()
    const s = store.getState
    const tab = (path: string) => ({ key: homeKey(path), kind: 'home' as const, path, label: 'My files' })
    const workspace = filesKey('ws-1', '', 'notes/a.md')
    for (const path of ['notes/a.md', 'notes/sub/b.md', 'notebook.md', 'archive/a.md']) {
      s().setDocument(homeKey(path), { ...document, content: path })
      s().openFileTab(tab(path))
    }
    s().setDocument(workspace, document)
    s().updateDraft(homeKey('notes/sub/b.md'), 'draft\n')
    s().setTree(homeKey('notes/sub'), { entries: [{ name: 'b.md', kind: 'file', size: 1 }] })
    s().setActiveFileKey(homeKey('notes/sub/b.md'))

    // archive/a.md is a leftover of a path deleted elsewhere: the move lands on it.
    s().movePath(homeKey('notes'), homeKey('archive'))
    expect(s().fileTabs.map((open) => open.path)).toEqual(['archive/a.md', 'archive/sub/b.md', 'notebook.md'])
    expect(s().activeFileKey).toBe(homeKey('archive/sub/b.md'))
    expect(s().documents[homeKey('archive/a.md')]?.content).toBe('notes/a.md')
    expect(s().drafts[homeKey('archive/sub/b.md')]?.content).toBe('draft\n')
    expect(s().trees[homeKey('archive/sub')]?.entries).toHaveLength(1)
    expect(s().documents[homeKey('notes/a.md')]).toBeUndefined()
    expect(s().documents[workspace]).toBeDefined()

    s().dropPath(homeKey('archive'))
    expect(s().fileTabs.map((open) => open.path)).toEqual(['notebook.md'])
    expect(s().activeFileKey).toBe(homeKey('notebook.md'))
    expect(s().drafts).toEqual({})
    expect(Object.keys(s().documents).sort()).toEqual([workspace, homeKey('notebook.md')].sort())

    s().setTree(homeKey(''), { entries: [] })
    s().setTree(filesKey('ws-1', '', ''), { entries: [] })
    s().refreshTrees(homeKey(''))
    expect(Object.keys(s().trees)).toEqual([filesKey('ws-1', '', '')])
  })

  it('asks again for what was loading under a moved path, and lets a save in flight follow its file', () => {
    const s = createRootStore().getState
    const blank = { content: '', truncated: false, binary: false, size: 0, revision: '', writable: false }
    s().setTree(homeKey('notes'), { entries: [], loading: true })
    s().setTree(homeKey('other'), { entries: [], loading: true })
    s().setDocument(homeKey('notes/a.md'), { ...blank, loading: true })
    s().setDocument(homeKey('other/a.md'), { ...blank, loading: true })
    s().setDraft(homeKey('notes/b.md'), { content: 'draft\n', saving: true })
    s().setDraft(homeKey('other/b.md'), { content: 'draft\n', saving: true })
    const before = s().pathMoves.length

    s().movePath(homeKey('notes'), homeKey('archive'))
    // The answers arrive for the old keys; what was not moved is untouched.
    expect(Object.keys(s().trees)).toEqual([homeKey('other')])
    expect(Object.keys(s().documents)).toEqual([homeKey('other/a.md')])
    expect(s().drafts[homeKey('archive/b.md')]?.saving).toBe(true)
    expect(s().drafts[homeKey('other/b.md')]?.saving).toBe(true)

    s().movePath(homeKey('archive/b.md'), homeKey('archive/c.md'))
    const moves = s().pathMoves.slice(before)
    expect(followKey(moves, homeKey('notes/b.md'))).toBe(homeKey('archive/c.md'))
    expect(followKey(moves, homeKey('other/b.md'))).toBe(homeKey('other/b.md'))
    expect(followKey(moves, filesKey('ws-1', '', 'notes/b.md'))).toBe(filesKey('ws-1', '', 'notes/b.md'))

    s().dropPath(homeKey('archive'))
    expect(followKey(s().pathMoves.slice(before), homeKey('notes/b.md'))).toBeNull()
  })

  it('carries a renamed session file in one repo and leaves the same path in another repo alone', () => {
    const s = createRootStore().getState
    const key = (path: string, repo = 'wsp_api') => filesKey('ws-1', 'run-1', path, repo)
    const tab = (path: string, repo = 'wsp_api') => ({ key: key(path, repo), kind: 'workspace' as const, workspaceID: 'ws-1', runID: 'run-1', repo, path, label: 'run' })
    s().openFileTab(tab('src/a.ts', ''))
    s().openFileTab(tab('src/a.ts'))
    s().updateDraft(key('src/a.ts'), 'draft\n')

    s().movePath(key('src'), key('lib'))
    expect(s().fileTabs.map((open) => open.key)).toEqual([key('src/a.ts', ''), key('lib/a.ts')])
    expect(s().fileTabs[1]?.path).toBe('lib/a.ts')
    expect(s().activeFileKey).toBe(key('lib/a.ts'))
    expect(s().drafts[key('lib/a.ts')]?.content).toBe('draft\n')
    expect(followKey(s().pathMoves, key('src/a.ts'))).toBe(key('lib/a.ts'))
  })
})

describe('file tabs', () => {
  const tab = (path: string, runID = 'run-1') => ({ key: filesKey('ws-1', runID, path), kind: 'workspace' as const, workspaceID: 'ws-1', runID, path, label: 'run' })
  const shown = (s: ReturnType<ReturnType<typeof createRootStore>['getState']>) => s.fileTabs.map((open) => `${open.path}${open.preview ? ' (preview)' : ''}`)

  it('replaces a preview with the next one of its location and pins on double click, edit or a plain open', () => {
    const s = createRootStore().getState
    s().openFileTab(tab('a.go'), true)
    s().openFileTab(tab('b.go'), true)
    s().openFileTab(tab('x.go', 'run-2'), true)
    expect(shown(s())).toEqual(['b.go (preview)', 'x.go (preview)'])

    s().openFileTab(tab('b.go'))
    expect(shown(s())[0]).toBe('b.go (preview)')
    s().pinFileTab(tab('b.go').key)
    s().openFileTab(tab('c.go'), true)
    s().setDocument(tab('c.go').key, document)
    s().updateDraft(tab('c.go').key, 'edited\n')
    s().openFileTab(tab('d.go'), true)
    s().openFileTab(tab('d.go'), false)
    s().openFileTab(tab('e.go'), true)
    expect(shown(s())).toEqual(['b.go', 'x.go (preview)', 'c.go', 'd.go', 'e.go (preview)'])
    expect(s().activeFileKey).toBe(tab('e.go').key)
  })

  it('keeps each member their open tabs across a reload, without drafts or closed sessions', () => {
    const alice = 'origin\u0000\u0000mem_alice'
    const store = createRootStore()
    store.getState().setIdentityKey(alice)
    store.setState({ runs: { 'run-1': { id: 'run-1', status: 'running' } as never, 'run-2': { id: 'run-2', status: 'abandoned' } as never } })
    store.getState().openFileTab({ key: homeKey('notes.md'), kind: 'home', path: 'notes.md', label: 'My files' })
    store.getState().openFileTab(tab('gone.go', 'run-2'))
    store.getState().openFileTab(tab('a.go'), true)
    store.getState().setDocument(tab('a.go').key, document)
    store.getState().updateDraft(tab('a.go').key, 'unsaved\n')

    const reloaded = createRootStore()
    reloaded.getState().setIdentityKey(alice)
    expect(shown(reloaded.getState())).toEqual(['notes.md', 'a.go'])
    expect(reloaded.getState().activeFileKey).toBe(tab('a.go').key)
    expect(reloaded.getState().drafts).toEqual({})
    reloaded.getState().resetFiles()
    reloaded.getState().setIdentityKey('origin\u0000\u0000mem_bob')
    expect(reloaded.getState().fileTabs).toEqual([])
    expect(reloaded.getState().savedFileTabs[alice]?.tabs).toHaveLength(2)
  })

  it('forgets the tabs of a session that ended, and a list of the sessions closes them unless they hold edits', () => {
    const alice = 'origin\u0000\u0000mem_alice'
    const store = createRootStore()
    store.getState().setIdentityKey(alice)
    store.getState().setRuns([run({ id: 'run-1' }), run({ id: 'run-2' })])
    store.getState().openFileTab(tab('a.go'))
    store.getState().openFileTab(tab('b.go', 'run-2'))
    store.getState().setRuns([run({ id: 'run-1' }), run({ id: 'run-2', status: 'abandoned' })])
    expect(store.getState().savedFileTabs[alice]?.tabs.map((saved) => saved.path)).toEqual(['a.go'])

    store.setState({ savedFileTabs: { [alice]: { tabs: [tab('a.go'), tab('b.go', 'run-2'), tab('c.go', 'run-2')], active: tab('b.go', 'run-2').key } } })
    const reloaded = createRootStore()
    reloaded.setState({ savedFileTabs: store.getState().savedFileTabs })
    reloaded.getState().setIdentityKey(alice)
    reloaded.getState().setDocument(tab('c.go', 'run-2').key, document)
    reloaded.getState().updateDraft(tab('c.go', 'run-2').key, 'unsaved\n')
    reloaded.getState().setRuns([run({ id: 'run-1' }), run({ id: 'run-2', status: 'abandoned' })])
    expect(shown(reloaded.getState())).toEqual(['a.go', 'c.go'])
    expect(reloaded.getState().activeFileKey).toBe(tab('c.go', 'run-2').key)
  })

  it('drops saved tabs it cannot show', () => {
    expect(normalizeSavedFileTabs({ alice: { tabs: [tab('a.go'), { key: 'k', kind: 'workspace', path: 'b.go', label: 'run' }], active: 'missing' }, bob: { tabs: 'x' } })).toEqual({ alice: { tabs: [tab('a.go')], active: null } })
  })
})
