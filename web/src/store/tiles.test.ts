import { describe, expect, it, vi } from 'vitest'
import { ApiError } from '@/lib/api'
import { capability } from '@/lib/capability'
import { bindRouteToUrl } from '@/lib/url-state'
import { offeredViews, type RunView } from '@/routes/run/views'
import { createRootStore } from '@/store'
import { hydrate } from '@/store/sync'
import {
  activateTab,
  closeRun,
  closeTab,
  controlsTile,
  dropTab,
  emptyTiles,
  focusTile,
  maximizeTile,
  moveTab,
  normalizeTiles,
  onScreenRuns,
  openTab,
  resolveView,
  routeTiles,
  samePlace,
  setRatio,
  settleTiles,
  showsRoute,
  splitTile,
  tileList,
  tilesAfter,
  tilesOf,
  viewHolder,
  visibleTiles,
  withMain,
  withoutPanel,
  type Tile,
  type TileLayout,
  type TileNode,
  type TileSplit,
  type TileTab,
  type ViewContext,
  viewContext,
} from '@/store/tiles'
import { fakeApi, run, runRecords, serverInfo } from '@/test/fixtures'
import { atViewport } from '@/test/viewport'

const tab = (id: string, runId: string, view?: RunView): TileTab => ({ id, runId, ...(view && { view }) })
const withPanels = (held: TileTab, ...panels: RunView[]): TileTab => ({ ...held, panels })
const tile = (id: string, ...tabs: TileTab[]): Tile => ({ id, tabs, active: tabs[0]?.id ?? '' })
const split = (id: string, dir: TileSplit['dir'], a: TileNode, b: TileNode): TileSplit => ({ id, dir, ratio: 0.5, a, b })
const layout = (root: TileNode, focused: string, maximized = false): TileLayout => ({ root, focused, maximized })

const everything = capability({ gateway: 'local', methods: ['*'], ws: [] })
const enhanced = run({ id: 'run_1', mode: 'acp', acp: true })
const standard = run({ id: 'run_2' })
const context = (memory: Record<string, RunView> = {}, phone = false): ViewContext => ({ runs: runRecords(enhanced, standard), cap: everything, memory, phone })

/** The layout as tile ids with their tabs, the active one starred. */
function drawn(l: TileLayout): string[] {
  return tileList(l.root).map((t) => `${t.id}: ${t.tabs.map((x) => `${x.id}${x.id === t.active ? '*' : ''}`).join(' ')}`)
}

const two = () => layout(split('s', 'row', tile('left', tab('a', 'run_1', 'session'), tab('b', 'run_2')), tile('right', tab('c', 'run_1', 'changes'))), 'left')

describe('the view a tab shows', () => {
  it('offers Trace only to an Enhanced session, and Files and Browser only where they can work', () => {
    expect(offeredViews(runRecords(enhanced).run_1, everything)).toEqual(['session', 'trace', 'terminal', 'changes', 'files', 'browser'])
    expect(offeredViews(runRecords(standard).run_2, everything)).toEqual(['session', 'terminal', 'changes', 'files', 'browser'])
    expect(offeredViews(runRecords(run({ status: 'merged' })).run_1, everything)).toEqual(['session', 'terminal', 'changes'])
    expect(offeredViews(runRecords(standard).run_2, capability(null))).toEqual(['session', 'terminal', 'changes'])
  })

  it('is its own view, else the remembered one, else the default', () => {
    const record = runRecords(standard).run_2
    expect(resolveView({ runId: 'run_2', view: 'changes' }, record, everything, { run_2: 'files' })).toBe('changes')
    expect(resolveView({ runId: 'run_2' }, record, everything, { run_2: 'files' })).toBe('files')
    expect(resolveView({ runId: 'run_2' }, record, everything, {})).toBe('terminal')
    expect(resolveView({ runId: 'run_1' }, runRecords(enhanced).run_1, everything, {})).toBe('session')
  })

  it('falls back to the default when the session no longer offers the stored view', () => {
    const ended = runRecords(run({ id: 'run_2', status: 'merged' })).run_2
    expect(resolveView({ runId: 'run_2', view: 'browser' }, ended, everything, {})).toBe('terminal')
    expect(resolveView({ runId: 'run_2', view: 'trace' }, runRecords(standard).run_2, everything, {})).toBe('terminal')
  })
})

describe('tile operations', () => {
  it('splits a tile on each side into a new, focused, empty tile', () => {
    const start = layout(tile('one', tab('a', 'run_1')), 'one')
    for (const [side, dir, first] of [['right', 'row', false], ['down', 'column', false], ['left', 'row', true], ['up', 'column', true]] as const) {
      const next = splitTile(start, 'one', side)
      const root = next.root as TileSplit
      const fresh = first ? root.a : root.b
      expect(root).toMatchObject({ dir, ratio: 0.5 })
      expect(first ? root.b : root.a).toBe(start.root)
      expect(fresh).toMatchObject({ tabs: [], active: '' })
      expect(next.focused).toBe(fresh.id)
    }
  })

  it('restores the parked tiles when the maximized tile is split', () => {
    const next = splitTile(maximizeTile(two(), 'left'), 'left', 'down')
    expect(next.maximized).toBe(false)
    expect(tileList(next.root)).toHaveLength(3)
  })

  it('activates a tab and focuses its tile', () => {
    const next = activateTab(layout(two().root, 'right'), 'b')
    expect(drawn(next)).toEqual(['left: a b*', 'right: c*'])
    expect(next.focused).toBe('left')
  })

  it('closes a tab and activates the next one, or the one before the last', () => {
    const three = layout(tile('one', tab('a', 'run_1'), tab('b', 'run_2'), tab('c', 'run_3')), 'one')
    expect(drawn(closeTab(three, 'a'))).toEqual(['one: b* c'])
    expect(drawn(closeTab(activateTab(three, 'c'), 'c'))).toEqual(['one: a b*'])
    expect(drawn(closeTab(three, 'b'))).toEqual(['one: a* c'])
  })

  it('removes a tile with its last tab, and the neighbour takes the space and the focus', () => {
    const start = layout(two().root, 'right')
    const next = closeTab(start, 'c')
    expect(next.root).toBe((start.root as TileSplit).a)
    expect(drawn(next)).toEqual(['left: a* b'])
    expect(next.focused).toBe('left')
  })

  it('moves focus to the nearest tile in reading order when the focused one closes', () => {
    const three = (focused: string) =>
      layout(split('s', 'row', tile('one', tab('a', 'run_1')), split('t', 'column', tile('two', tab('b', 'run_2')), tile('three', tab('c', 'run_3')))), focused)
    expect(closeTab(three('one'), 'a').focused).toBe('two')
    expect(closeTab(three('two'), 'b').focused).toBe('three')
    expect(closeTab(three('three'), 'c').focused).toBe('two')
    expect(closeTab(three('one'), 'c').focused).toBe('one')
  })

  it('leaves one empty tile when the last tab closes', () => {
    const next = closeTab(layout(tile('one', tab('a', 'run_1')), 'one'), 'a')
    expect(next.root).toMatchObject({ tabs: [], active: '' })
    expect(next.focused).toBe(next.root.id)
  })

  it('closes every tab of a session', () => {
    expect(drawn(closeRun(layout(two().root, 'right'), 'run_1'))).toEqual(['left: b*'])
  })

  it('moves a tab to another tile, to a position in its own strip, and out of a tile that then closes', () => {
    expect(drawn(moveTab(two(), 'b', 'right'))).toEqual(['left: a*', 'right: c b*'])
    expect(drawn(moveTab(two(), 'b', 'right', 0))).toEqual(['left: a*', 'right: b* c'])
    expect(drawn(moveTab(two(), 'b', 'left', 0))).toEqual(['left: b* a', 'right: c*'])
    const merged = moveTab(two(), 'c', 'left')
    expect(drawn(merged)).toEqual(['left: a b c*'])
    expect(merged.focused).toBe('left')
  })

  it('focuses a tile, and a parked one becomes the maximized tile', () => {
    expect(focusTile(two(), 'right')).toMatchObject({ focused: 'right', maximized: false })
    const parked = focusTile(maximizeTile(two(), 'left'), 'right')
    expect(parked).toMatchObject({ focused: 'right', maximized: true })
    expect(visibleTiles(parked).map((t) => t.id)).toEqual(['right'])
  })

  it('maximizes a tile, restores, and never maximizes a lone tile', () => {
    const max = maximizeTile(two(), 'right')
    expect(max).toMatchObject({ focused: 'right', maximized: true })
    expect(maximizeTile(max, null)).toMatchObject({ focused: 'right', maximized: false })
    expect(closeTab(max, 'c').maximized).toBe(false)
    expect(maximizeTile(layout(tile('one'), 'one'), 'one').maximized).toBe(false)
  })

  it('sets the ratio of one split', () => {
    const nested = layout(split('s', 'row', tile('one'), split('t', 'column', tile('two'), tile('three'))), 'one')
    const root = setRatio(nested, 't', 0.3).root as TileSplit
    expect(root.ratio).toBe(0.5)
    expect((root.b as TileSplit).ratio).toBe(0.3)
  })
})

describe('opening a session in a tile', () => {
  it('adds a session new to the layout after the active tab, on no view of its own', () => {
    const next = openTab(two(), 'right', 'run_3', context())
    expect(drawn(next)[1]).toMatch(/^right: c \S+\*$/)
    expect(next.focused).toBe('right')
    expect(tileList(next.root)[1].tabs[1]).not.toHaveProperty('view')
  })

  it('gives a session already in the layout its first view not in it', () => {
    const next = openTab(two(), 'right', 'run_1', context())
    expect(tileList(next.root)[1].tabs.map((x) => x.view)).toEqual(['changes', 'trace'])
    const standardTwice = openTab(two(), 'right', 'run_2', context())
    expect(tileList(standardTwice.root)[1].tabs[1]).toMatchObject({ runId: 'run_2', view: 'session' })
  })

  it('counts a view open as a panel as taken', () => {
    const start = layout(split('s', 'row', tile('left', withPanels(tab('a', 'run_1', 'session'), 'terminal')), tile('right', tab('b', 'run_1', 'trace'))), 'right')
    expect(tileList(openTab(start, 'right', 'run_1', context()).root)[1].tabs[1]).toMatchObject({ runId: 'run_1', view: 'changes' })
  })

  it('closes the panel of a view opened or dragged into a tab of its own', () => {
    const start = layout(split('s', 'row', tile('left', withPanels(tab('a', 'run_1', 'session'), 'changes', 'files')), tile('right', tab('b', 'run_2'))), 'right')
    for (const next of [openTab(start, 'right', 'run_1', context(), 'changes'), dropTab(start, { runId: 'run_1', view: 'changes' }, 'right', 'center', context())]) {
      expect(tileList(next.root)[0].tabs).toEqual([withPanels(tab('a', 'run_1', 'session'), 'files')])
      expect(tileList(next.root)[1].tabs[1]).toMatchObject({ runId: 'run_1', view: 'changes' })
    }
  })

  it('focuses the session where it is when every view is taken', () => {
    const ended = { ...context(), runs: runRecords(run({ id: 'run_1', status: 'merged' })) }
    const full = layout(split('s', 'row', tile('left', tab('a', 'run_1', 'terminal'), tab('b', 'run_1', 'session')), tile('right', tab('c', 'run_1', 'changes'), tab('d', 'run_2'))), 'right')
    const next = openTab(activateTab(full, 'd'), 'right', 'run_1', ended)
    expect(drawn(next)).toEqual(['left: a* b', 'right: c d*'])
    expect(next.focused).toBe('left')
  })

  it('shows a named view where another tab already holds it', () => {
    const next = openTab(two(), 'left', 'run_1', context(), 'changes')
    expect(drawn(next)).toEqual(['left: a* b', 'right: c*'])
    expect(next.focused).toBe('right')
    expect(tileList(openTab(two(), 'left', 'run_1', context(), 'files').root)[0].tabs[1]).toMatchObject({ runId: 'run_1', view: 'files' })
  })

  it('fills an empty tile', () => {
    const empty = splitTile(two(), 'right', 'down')
    const next = openTab(empty, empty.focused, 'run_3', context())
    expect(tileList(next.root).map((t) => t.tabs.length)).toEqual([2, 1, 1])
  })
})

describe('selectors', () => {
  const same = layout(
    split('s', 'row', tile('left', tab('a', 'run_1', 'session'), tab('b', 'run_2')), split('t', 'column', tile('top', tab('c', 'run_1', 'changes')), tile('bottom', tab('d', 'run_3')))),
    'top',
  )

  it('lists the sessions on screen once each, and the tiles of one', () => {
    expect(onScreenRuns(same)).toEqual(['run_1', 'run_3'])
    expect(tilesOf(same, 'run_1').map((t) => t.id)).toEqual(['left', 'top'])
    expect(tilesOf(same, 'run_2')).toEqual([])
    expect(onScreenRuns(maximizeTile(same, 'bottom'))).toEqual(['run_3'])
  })

  it('puts the session controls on its focused tile, else its first', () => {
    expect(controlsTile(same, 'run_1')?.id).toBe('top')
    expect(controlsTile(focusTile(same, 'bottom'), 'run_1')?.id).toBe('left')
    expect(controlsTile(same, 'run_2')).toBeUndefined()
  })

  it('finds the tab that holds a view by what it shows, background tabs included', () => {
    expect(viewHolder(same, 'run_1', 'changes', context())?.tile.id).toBe('top')
    expect(viewHolder(same, 'run_2', 'terminal', context())?.tab.id).toBe('b')
    expect(viewHolder(same, 'run_2', 'files', context({ run_2: 'files' }))?.tab.id).toBe('b')
    expect(viewHolder(same, 'run_1', 'files', context())).toBeUndefined()
  })
})

describe('navigating to a session', () => {
  const go = (l: TileLayout, params: Record<string, string>, ctx = context(), lastPanels?: RunView[]) => routeTiles(l, params, ctx, lastPanels)

  it('rule 1: shows the tab that already holds the named view, wherever it is', () => {
    const background = layout(split('s', 'row', tile('left', tab('a', 'run_2'), tab('b', 'run_1', 'changes')), tile('right', tab('c', 'run_1', 'session'))), 'right')
    const next = go(background, { runId: 'run_1', view: 'changes' })
    expect(drawn(next)).toEqual(['left: a b*', 'right: c*'])
    expect(next.focused).toBe('left')
  })

  it('rule 1 counts a view open as a panel as held', () => {
    const start = layout(split('s', 'row', tile('left', tab('a', 'run_2')), tile('right', withPanels(tab('c', 'run_1', 'session'), 'changes'))), 'left')
    const next = go(start, { runId: 'run_1', view: 'changes' })
    expect(next).toEqual({ ...start, focused: 'right' })
  })

  it('rule 1 reads the view a tab resolves to, not only the stored one', () => {
    const next = go(layout(split('s', 'row', tile('left', tab('a', 'run_2')), tile('right', tab('c', 'run_1'))), 'right'), { runId: 'run_2', view: 'terminal' })
    expect(next.focused).toBe('left')
    expect(drawn(next)).toEqual(['left: a*', 'right: c*'])
  })

  it('rule 2: changes the focused tile in place, and keeps the route repo on the tab', () => {
    const next = go(two(), { runId: 'run_1', view: 'trace' })
    expect(tileList(next.root)[0].tabs[0]).toEqual({ id: 'a', runId: 'run_1', view: 'trace' })
    expect(next.focused).toBe('left')
    const changes = go(layout(tile('one', tab('a', 'run_1', 'changes')), 'one'), { runId: 'run_1', view: 'changes', repo: 'wsp_2' })
    expect(tileList(changes.root)[0].tabs[0]).toEqual({ id: 'a', runId: 'run_1', view: 'changes', repo: 'wsp_2' })
    expect(tileList(go(changes, { runId: 'run_1', view: 'changes' }).root)[0].tabs[0]).toEqual({ id: 'a', runId: 'run_1', view: 'changes' })
  })

  it('rule 2 keeps the view when none is named', () => {
    expect(go(two(), { runId: 'run_1' })).toEqual(two())
  })

  it('rule 3: focuses another tile that shows the session', () => {
    const next = go(layout(split('s', 'row', tile('left', tab('b', 'run_2')), tile('right', tab('c', 'run_1', 'changes'))), 'left'), { runId: 'run_1' })
    expect(next.focused).toBe('right')
    expect(tileList(next.root)[1].tabs[0].view).toBe('changes')
    const viewed = go(layout(split('s', 'row', tile('left', tab('b', 'run_2')), tile('right', tab('c', 'run_1', 'changes'))), 'left'), { runId: 'run_1', view: 'files' })
    expect(tileList(viewed.root)[1].tabs[0]).toEqual(withPanels(tab('c', 'run_1', 'changes'), 'files'))
  })

  it('rule 4: activates the first background tab of the session', () => {
    const next = go(layout(split('s', 'row', tile('left', tab('a', 'run_3')), tile('right', tab('c', 'run_3'), tab('b', 'run_2', 'changes'))), 'left'), { runId: 'run_2', view: 'files' })
    expect(drawn(next)).toEqual(['left: a*', 'right: c b*'])
    expect(next.focused).toBe('right')
    expect(tileList(next.root)[1].tabs[1]).toEqual(withPanels(tab('b', 'run_2', 'changes'), 'files'))
  })

  it('opens a panel view beside the view a tab shows on a desktop, and in its place on a phone', () => {
    expect(tileList(go(two(), { runId: 'run_1', view: 'files' }).root)[0].tabs[0]).toEqual(withPanels(tab('a', 'run_1', 'session'), 'files'))
    expect(tileList(go(two(), { runId: 'run_1', view: 'files' }, context({}, true)).root)[0].tabs[0]).toEqual(tab('a', 'run_1', 'files'))
  })

  it('opens a new tab for a panel view on Chat, so a Standard session takes no control for a review', () => {
    const fresh = go(emptyTiles(), { runId: 'run_2', view: 'changes' })
    expect(tileList(fresh.root)[0].tabs).toEqual([withPanels(tab(tileList(fresh.root)[0].active, 'run_2', 'session'), 'changes')])
  })

  it('opens a link to a session not loaded yet beside Chat for Changes, Files and the Browser, and on the Terminal itself', () => {
    const unloaded: ViewContext = { ...context(), runs: {} }
    for (const view of ['changes', 'files', 'browser'] as const) {
      const fresh = go(emptyTiles(), { runId: 'run_9', view }, unloaded)
      expect(tileList(fresh.root)[0].tabs).toEqual([withPanels(tab(tileList(fresh.root)[0].active, 'run_9', 'session'), view)])
    }
    const terminal = go(emptyTiles(), { runId: 'run_9', view: 'terminal' }, unloaded)
    expect(tileList(terminal.root)[0].tabs).toEqual([tab(tileList(terminal.root)[0].active, 'run_9', 'terminal')])
  })

  it('keeps the open panels when a main view replaces the view beside them', () => {
    const start = layout(tile('one', withPanels(tab('a', 'run_1', 'session'), 'changes', 'files')), 'one')
    expect(tileList(go(start, { runId: 'run_1', view: 'trace' }).root)[0].tabs[0]).toEqual(withPanels(tab('a', 'run_1', 'trace'), 'changes', 'files'))
  })

  it('puts a panel view beside the main view its address names, as Back to an entry does, and names that view in the route', () => {
    const start = layout(tile('one', withPanels(tab('a', 'run_1', 'trace'), 'changes')), 'one')
    const back = go(start, { runId: 'run_1', view: 'changes', main: 'session' })
    expect(tileList(back.root)[0].tabs[0]).toEqual(withPanels(tab('a', 'run_1', 'session'), 'changes'))
    expect(samePlace(start, back, 'run_1', context())).toBe(false)
    expect(samePlace(start, go(start, { runId: 'run_1', view: 'files' }), 'run_1', context())).toBe(true)
    expect(withMain(back, { runId: 'run_1', view: 'changes' }, context())).toEqual({ runId: 'run_1', view: 'changes', main: 'session' })
    expect(withMain(back, { runId: 'run_1', view: 'changes', main: 'trace' }, context({}, true))).toEqual({ runId: 'run_1', view: 'changes' })
    const fresh = go(emptyTiles(), { runId: 'run_1', view: 'changes', main: 'trace' })
    expect(tileList(fresh.root)[0].tabs).toEqual([withPanels(tab(tileList(fresh.root)[0].active, 'run_1', 'trace'), 'changes')])
  })

  it('keeps a tab on its own view when the main view its address names is shown by another tab of the session', () => {
    const beside = withPanels(tab('a', 'run_1', 'session'), 'changes')
    for (const start of [
      layout(split('s', 'row', tile('left', beside), tile('right', tab('b', 'run_1', 'trace'))), 'left'),
      layout(tile('one', beside, tab('b', 'run_1', 'trace')), 'one'),
    ]) {
      expect(tileList(go(start, { runId: 'run_1', view: 'changes', main: 'trace' }).root).flatMap((t) => t.tabs)).toEqual([beside, tab('b', 'run_1', 'trace')])
    }
  })

  it('opens a new tab for a panel view with the panels the session last had open that it still offers', () => {
    const fresh = go(emptyTiles(), { runId: 'run_1', view: 'files', main: 'session' }, context(), ['changes', 'trace', 'files'])
    expect(tileList(fresh.root)[0].tabs).toEqual([withPanels(tab(tileList(fresh.root)[0].active, 'run_1', 'session'), 'changes', 'files')])
    const unloaded = go(emptyTiles(), { runId: 'run_9', view: 'files' }, { ...context(), runs: {} }, ['terminal', 'browser'])
    expect(tileList(unloaded.root)[0].tabs).toEqual([withPanels(tab(tileList(unloaded.root)[0].active, 'run_9', 'session'), 'browser', 'files')])
  })

  it('shows a view a tab keeps as a panel in its place on a phone, which draws no panels', () => {
    const start = layout(tile('one', withPanels(tab('a', 'run_1', 'session'), 'changes', 'files')), 'one')
    const phone = context({}, true)
    expect(showsRoute(start, { runId: 'run_1', view: 'changes' }, phone)).toBe(false)
    expect(showsRoute(start, { runId: 'run_1', view: 'changes' }, context())).toBe(true)
    expect(tileList(go(start, { runId: 'run_1', view: 'changes' }, phone).root)[0].tabs[0]).toEqual(withPanels(tab('a', 'run_1', 'changes'), 'files'))
    // A desktop reloaded on an open Terminal panel keeps it a panel before the session list says the session is Enhanced.
    const terminal = layout(tile('one', withPanels(tab('a', 'run_1', 'session'), 'terminal')), 'one')
    expect(go(terminal, { runId: 'run_1', view: 'terminal' }, { ...context(), runs: {} })).toEqual(terminal)
  })

  it('keeps the repo picked in Changes on the tab until a navigation to Changes names another', () => {
    const start = layout(tile('one', { ...withPanels(tab('a', 'run_1', 'session'), 'changes'), repo: 'wsp_2' }), 'one')
    for (const params of [{ view: 'files' }, { view: 'trace' }, {}] as Record<string, string>[]) {
      expect(tileList(go(start, { runId: 'run_1', ...params }).root)[0].tabs[0].repo).toBe('wsp_2')
    }
    expect(tileList(go(start, { runId: 'run_1', view: 'changes' }).root)[0].tabs[0]).not.toHaveProperty('repo')
    expect(tileList(go(start, { runId: 'run_1', view: 'changes', repo: 'all' }).root)[0].tabs[0].repo).toBe('all')
  })

  it('opens a new tab with the panels the session last had, those it still offers, when it names no view or Back restores one', () => {
    expect(tileList(go(emptyTiles(), { runId: 'run_1' }, context(), ['files', 'changes']).root)[0].tabs[0]).toMatchObject({ runId: 'run_1', panels: ['files', 'changes'] })
    const ended: ViewContext = { ...context(), runs: runRecords(run({ id: 'run_1', mode: 'acp', acp: true, status: 'merged' })) }
    expect(tileList(go(emptyTiles(), { runId: 'run_1' }, ended, ['browser', 'changes', 'trace']).root)[0].tabs[0]).toMatchObject({ panels: ['changes'] })
    expect(tileList(go(emptyTiles(), { runId: 'run_1', view: 'trace' }, context(), ['changes']).root)[0].tabs[0]).not.toHaveProperty('panels')
    expect(tileList(routeTiles(emptyTiles(), { runId: 'run_1', view: 'trace' }, context(), ['changes'], true).root)[0].tabs[0]).toMatchObject({ view: 'trace', panels: ['changes'] })
    expect(tileList(go(emptyTiles(), { runId: 'run_9' }, context(), ['changes']).root)[0].tabs[0]).not.toHaveProperty('panels')
  })

  it('rule 5: replaces the active tab of the focused tile, or fills an empty one', () => {
    const next = go(two(), { runId: 'run_3', view: 'terminal', repo: 'all' })
    const [left, right] = tileList(next.root)
    expect(left.tabs.map((x) => x.runId)).toEqual(['run_3', 'run_2'])
    expect(left.tabs[0]).toMatchObject({ view: 'terminal', repo: 'all' })
    expect(left.active).toBe(left.tabs[0].id)
    expect(right.tabs).toEqual([tab('c', 'run_1', 'changes')])

    const filled = go(emptyTiles(), { runId: 'run_3' })
    expect(tileList(filled.root)[0].tabs).toEqual([{ id: tileList(filled.root)[0].active, runId: 'run_3' }])
  })

  it('moves maximize to a parked tile the navigation lands in', () => {
    const next = go(maximizeTile(two(), 'left'), { runId: 'run_1', view: 'changes' })
    expect(next).toMatchObject({ focused: 'right', maximized: true })
  })

  it('lands a view the session no longer offers on the tab that shows its fallback', () => {
    const ended: ViewContext = { ...context(), runs: runRecords(run({ id: 'run_1', status: 'merged' })) }
    const start = layout(split('s', 'row', tile('left', tab('a', 'run_1', 'terminal')), tile('right', tab('c', 'run_1', 'changes'))), 'right')
    const next = go(start, { runId: 'run_1', view: 'browser' }, ended)
    expect(next.focused).toBe('left')
    expect(settleTiles(next, ended)).toEqual({ ...start, focused: 'left' })
  })

  it('ignores a view name that is not a view', () => {
    expect(go(two(), { runId: 'run_1', view: 'nope' })).toEqual(two())
  })
})

describe('settling a layout', () => {
  it('writes resolved views onto the tabs of loaded sessions', () => {
    const next = settleTiles(layout(tile('one', tab('a', 'run_1'), tab('b', 'run_2', 'trace'), tab('c', 'run_9')), 'one'), context({ run_1: 'changes' }))
    expect(tileList(next.root)[0].tabs).toEqual([tab('a', 'run_1', 'changes'), tab('b', 'run_2', 'terminal'), tab('c', 'run_9')])
  })

  it('closes a later tab that shows what an earlier one does', () => {
    const next = settleTiles(layout(split('s', 'row', tile('left', tab('a', 'run_2', 'terminal')), tile('right', tab('b', 'run_2', 'trace'))), 'right'), context())
    expect(drawn(next)).toEqual(['left: a*'])
    expect(next.focused).toBe('left')
  })

  it('drops a panel that a tab shows, that is not offered or is a main view, or that an earlier tab has open', () => {
    const start = layout(
      split('s', 'row',
        tile('left', withPanels(tab('a', 'run_1', 'session'), 'changes', 'trace', 'browser'), tab('c', 'run_1', 'changes')),
        tile('right', withPanels(tab('e', 'run_1', 'terminal'), 'browser', 'files'), withPanels(tab('d', 'run_2', 'terminal'), 'trace', 'changes'), withPanels(tab('f', 'run_2', 'session'), 'terminal'))),
      'left',
    )
    expect(tileList(settleTiles(start, context()).root).map((t) => t.tabs)).toEqual([
      [withPanels(tab('a', 'run_1', 'session'), 'browser'), tab('c', 'run_1', 'changes')],
      [withPanels(tab('e', 'run_1', 'terminal'), 'files'), withPanels(tab('d', 'run_2', 'terminal'), 'changes'), tab('f', 'run_2', 'session')],
    ])
  })

  it('returns the same tiles when nothing changes', () => {
    const start = layout(two().root, 'left')
    const pinned = settleTiles(start, context({ run_2: 'terminal' }))
    expect(settleTiles(pinned, context()).root).toBe(pinned.root)
  })

  it('closes the tabs of unknown sessions only when asked to prune', () => {
    const start = layout(split('s', 'row', tile('left', tab('a', 'run_9')), tile('right', tab('b', 'run_1'), tab('c', 'run_8'))), 'left')
    expect(drawn(settleTiles(start, context()))).toEqual(['left: a*', 'right: b* c'])
    const pruned = settleTiles(start, context(), true)
    expect(drawn(pruned)).toEqual(['right: b*'])
    expect(pruned.focused).toBe('right')
  })
})

describe('a stored layout', () => {
  it('is kept when well formed, with unknown fields dropped', () => {
    const stored = { ...two(), extra: 1, root: { ...two().root, extra: 1 } }
    expect(normalizeTiles(JSON.parse(JSON.stringify(stored)))).toEqual(two())
  })

  it('has its focus, maximize, active tab and views repaired', () => {
    const repaired = normalizeTiles({
      root: { id: 'one', tabs: [{ id: 'a', runId: 'run_1', view: 'nope', repo: 7 }, { id: 'b', runId: 'run_2', view: 'files' }], active: 'gone' },
      focused: 'gone',
      maximized: true,
    })
    expect(repaired).toEqual(layout({ id: 'one', tabs: [tab('a', 'run_1'), tab('b', 'run_2', 'files')], active: 'a' }, 'one'))
  })

  it.each([
    ['nothing', undefined],
    ['a string', 'tiles'],
    ['no root', { focused: 'one' }],
    ['a tile without tabs', { root: { id: 'one' }, focused: 'one' }],
    ['a tab without a session', { root: { id: 'one', tabs: [{ id: 'a' }], active: 'a' }, focused: 'one' }],
    ['a tab that is not an object', { root: { id: 'one', tabs: ['a'], active: 'a' }, focused: 'one' }],
    ['a split missing a side', { root: { id: 's', dir: 'row', ratio: 0.5, a: { id: 'one', tabs: [], active: '' } }, focused: 'one' }],
    ['a ratio outside the split', { root: { ...two().root, ratio: 1 }, focused: 'left' }],
    ['an unknown direction', { root: { ...two().root, dir: 'diagonal' }, focused: 'left' }],
    ['a repeated id', { root: { ...two().root, b: { id: 'left', tabs: [], active: '' } }, focused: 'left' }],
  ])('becomes the empty layout from %s', (_, stored) => {
    const empty = normalizeTiles(stored)
    expect(empty.root).toMatchObject({ tabs: [], active: '' })
    expect(empty).toMatchObject({ focused: empty.root.id, maximized: false })
  })
})

describe('the tiles in the store', () => {
  const alice = 'origin\u0000\u0000mem_alice'
  const bob = 'origin\u0000\u0000mem_bob'
  /** Each tile's tabs as `run:view+panel`. */
  const tabs = (s: { tiles: TileLayout }) =>
    tileList(s.tiles.root).map((t) => t.tabs.map((x) => `${x.runId}${x.view ? `:${x.view}` : ''}${x.panels ? `+${x.panels.join('+')}` : ''}`).join(' '))

  it('follows navigate in the same change as the route', () => {
    const store = createRootStore()
    const seen: string[] = []
    store.subscribe((s) => seen.push(`${s.route.params.runId} ${tabs(s).join('|')}`))
    store.getState().navigate('run', { runId: 'run_1', view: 'changes' })
    expect(seen).toEqual(['run_1 run_1:session+changes'])
    store.getState().navigate('board')
    expect(tabs(store.getState())).toEqual(['run_1:session+changes'])
  })

  it('writes no saved layout before sign-in', () => {
    const store = createRootStore()
    store.getState().navigate('run', { runId: 'run_1' })
    expect(tabs(store.getState())).toEqual(['run_1'])
    expect(store.getState().savedTiles).toEqual({})
  })

  it('keeps each member their own layout across a reload', () => {
    const store = createRootStore()
    store.getState().setIdentityKey(alice)
    store.getState().navigate('run', { runId: 'run_1', view: 'changes' })
    store.setState((s) => ({ tiles: splitTile(s.tiles, s.tiles.focused, 'right') }))
    store.getState().navigate('run', { runId: 'run_2' })
    store.getState().navigate('board')
    const saved = store.getState().tiles
    expect(tabs(store.getState())).toEqual(['run_1:session+changes', 'run_2'])

    const reloaded = createRootStore()
    expect(tabs(reloaded.getState())).toEqual([''])
    reloaded.getState().setIdentityKey(alice)
    expect(reloaded.getState().tiles).toEqual(saved)
    reloaded.getState().setIdentityKey(bob)
    expect(tabs(reloaded.getState())).toEqual([''])
    reloaded.getState().setIdentityKey(alice)
    expect(reloaded.getState().tiles).toEqual(saved)
  })

  it('replaces the layout on sign-in, then lands the current route in it', () => {
    const store = createRootStore()
    store.getState().setIdentityKey(alice)
    store.getState().navigate('run', { runId: 'run_1', view: 'changes' })
    store.setState((s) => ({ tiles: splitTile(s.tiles, s.tiles.focused, 'right') }))
    store.getState().navigate('run', { runId: 'run_2' })
    store.getState().navigate('board')

    const linked = createRootStore()
    linked.getState().navigate('run', { runId: 'run_1', view: 'changes' })
    linked.getState().setIdentityKey(alice)
    expect(tabs(linked.getState())).toEqual(['run_1:session+changes', 'run_2'])
    expect(tileList(linked.getState().tiles.root)[0].id).toBe(linked.getState().tiles.focused)
    expect(linked.getState().savedTiles[alice]).toBe(linked.getState().tiles)

    const fresh = createRootStore()
    fresh.getState().navigate('run', { runId: 'run_3' })
    fresh.getState().setIdentityKey(alice)
    expect(tabs(fresh.getState())).toEqual(['run_3', 'run_2'])
  })

  it('loads a stored payload without tiles, and makes a malformed one empty', () => {
    window.localStorage.setItem('cloudfield.ui', JSON.stringify({ state: { theme: 'light' }, version: 12 }))
    expect(createRootStore().getState().savedTiles).toEqual({})
    window.localStorage.setItem('cloudfield.ui', JSON.stringify({ state: { savedTiles: { [alice]: { root: 3 } } }, version: 12 }))
    const store = createRootStore()
    store.getState().setIdentityKey(alice)
    expect(tabs(store.getState())).toEqual([''])
  })

  it('opens a view that filled a tile before side panels beside the main view, once, on a desktop', () => {
    const before = {
      savedRunViews: { [alice]: { run_1: 'changes', run_2: 'trace', run_3: 'browser' } },
      savedTiles: {
        [alice]: layout(split('s', 'row', tile('left', { ...tab('a', 'run_1', 'changes'), repo: 'wsp_2' }, tab('b', 'run_2', 'session')), tile('right', tab('c', 'run_2', 'files'))), 'left'),
      },
    }
    window.localStorage.setItem('cloudfield.ui', JSON.stringify({ state: before, version: 12 }))
    const store = createRootStore()
    expect(store.getState().savedRunViews).toEqual({ [alice]: { run_2: 'trace' } })
    expect(store.getState().savedRunPanels).toEqual({ [alice]: { run_1: ['changes'], run_3: ['browser'] } })
    store.getState().setIdentityKey(alice)
    expect(tabs(store.getState())).toEqual(['run_1+changes run_2:session', 'run_2:files'])
    expect(tileList(store.getState().tiles.root)[0].tabs[0].repo).toBe('wsp_2')

    window.localStorage.setItem('cloudfield.ui', JSON.stringify({ state: before, version: 14 }))
    expect(createRootStore().getState().savedRunViews).toEqual(before.savedRunViews)
    atViewport(390, { pointer: 'coarse' })
    window.localStorage.setItem('cloudfield.ui', JSON.stringify({ state: before, version: 12 }))
    expect(createRootStore().getState().savedRunViews).toEqual(before.savedRunViews)
  })

  it('closes the tabs of a deleted session', () => {
    const store = createRootStore()
    store.getState().setIdentityKey(alice)
    store.getState().navigate('run', { runId: 'run_1' })
    store.getState().removeRun('run_1')
    expect(tabs(store.getState())).toEqual([''])
    expect(store.getState().savedTiles[alice]).toBe(store.getState().tiles)
  })

  it('closes the tabs of a removed workspace', async () => {
    const store = createRootStore()
    await hydrate(store, fakeApi())
    store.getState().navigate('run', { runId: 'run_1' })
    store.getState().removeWorkspace('wsp_1')
    expect(tabs(store.getState())).toEqual([''])
  })

  it('prunes unknown sessions only after a live hydration, never from a stale snapshot', async () => {
    const store = createRootStore()
    await hydrate(store, fakeApi())
    store.setState({ staleSince: 1 })
    store.getState().navigate('run', { runId: 'run_gone', view: 'changes' })
    store.setState((s) => ({ tiles: splitTile(s.tiles, s.tiles.focused, 'right') }))
    store.getState().navigate('run', { runId: 'run_1', view: 'trace' })
    store.getState().navigate('run', { runId: 'run_gone' })
    store.getState().navigate('run', { runId: 'run_1' })
    expect(tabs(store.getState())).toEqual(['run_gone:session+changes', 'run_1:trace'])

    await hydrate(store, fakeApi())
    expect(tabs(store.getState())).toEqual(['run_1:terminal'])
    expect(store.getState().savedTiles[store.getState().identityKey!]).toBe(store.getState().tiles)
  })

  it('keeps the tab of a launch waiting for room, which is no session yet, through a live hydration', async () => {
    const waiting = {
      id: 'run_waiting', workspace_id: 'ws_1', harness: 'claude', state: 'waiting' as const, refusal: 'no room',
      attempts: 1, passed: 0, created_at: '2026-08-14T10:00:00Z', expires_at: '2026-08-15T10:00:00Z',
    }
    const client = fakeApi({
      serverInfo: async () => ({ ...serverInfo, features: ['launch-wait'] }),
      launchWaitingList: vi.fn(async (id?: string) => (id === 'run_gone' ? Promise.reject(new ApiError(404, 'launch.waiting.list: no waiting launch run_gone')) : [waiting])),
    })
    const store = createRootStore()
    await hydrate(store, client)
    store.setState({ staleSince: 1 })
    store.getState().navigate('run', { runId: 'run_gone' })
    store.setState((s) => ({ tiles: splitTile(s.tiles, s.tiles.focused, 'right') }))
    store.getState().navigate('run', { runId: 'run_waiting' })
    expect(tabs(store.getState())).toEqual(['run_gone', 'run_waiting'])

    await hydrate(store, client)
    expect(tabs(store.getState())).toEqual(['run_waiting'])
    expect(client.launchWaitingList).toHaveBeenCalledWith('run_gone', undefined)
  })

  /** Chat in one tile and the Browser in a tile of its own beside it. */
  async function chatAndBrowser() {
    const store = createRootStore()
    await hydrate(store, fakeApi({ runList: async () => ({ runs: [run({ mode: 'acp', acp: true })] }) }))
    store.getState().navigate('run', { runId: 'run_1', view: 'session' })
    const empty = splitTile(store.getState().tiles, store.getState().tiles.focused, 'right')
    store.setState({ tiles: openTab(empty, empty.focused, 'run_1', viewContext(store.getState()), 'browser') })
    expect(tabs(store.getState())).toEqual(['run_1:session', 'run_1:browser'])
    return store
  }

  it('settles the live layout before a change, so a view that ended cannot repeat another', async () => {
    const store = await chatAndBrowser()
    store.getState().patchRun('run_1', { status: 'merged' })
    store.getState().navigate('run', { runId: 'run_1', view: 'trace' })
    expect(tabs(store.getState())).toEqual(['run_1:trace'])
  })

  it('remembers a main view a navigation chooses, never a panel it opens beside it', async () => {
    const store = createRootStore()
    await hydrate(store, fakeApi({ runList: async () => ({ runs: [run({ mode: 'acp', acp: true })] }) }))
    store.getState().navigate('run', { runId: 'run_1', view: 'trace' })
    store.getState().navigate('run', { runId: 'run_1', view: 'changes' })
    expect(store.getState().runViewMemory.run_1).toBe('trace')
    expect(tabs(store.getState())).toEqual(['run_1:trace+changes'])
  })

  it('reopens a session switched away from in its tile with the panels it had open, as it last left them', async () => {
    const store = createRootStore()
    await hydrate(store, fakeApi({ runList: async () => ({ runs: [run({ mode: 'acp', acp: true }), run({ id: 'run_2' })] }) }))
    const who = store.getState().identityKey!
    store.getState().navigate('run', { runId: 'run_1', view: 'changes' })
    store.getState().navigate('run', { runId: 'run_1', view: 'files' })
    store.getState().navigate('run', { runId: 'run_2' })
    store.getState().navigate('run', { runId: 'run_1' })
    expect(tabs(store.getState())).toEqual(['run_1+changes+files'])
    expect(store.getState().savedRunPanels[who]).toEqual({ run_1: ['changes', 'files'] })

    store.setState((s) => tilesAfter(s, (l) => withoutPanel(l, 'run_1', 'changes')))
    store.getState().navigate('run', { runId: 'run_2' })
    store.getState().navigate('run', { runId: 'run_1' })
    expect(tabs(store.getState())).toEqual(['run_1+files'])
  })

  it('reopens every panel a session had open when Back returns to it after a switch', async () => {
    const store = createRootStore()
    await hydrate(store, fakeApi({ runList: async () => ({ runs: [run({ mode: 'acp', acp: true }), run({ id: 'run_2' })] }) }))
    const who = store.getState().identityKey!
    store.getState().navigate('run', { runId: 'run_1', view: 'changes' })
    store.getState().navigate('run', { runId: 'run_1', view: 'files' })
    store.getState().navigate('run', { runId: 'run_2' })
    store.getState().navigate('run', { runId: 'run_1', view: 'files', main: 'session' })
    expect(tabs(store.getState())).toEqual(['run_1:session+changes+files'])
    expect(store.getState().savedRunPanels[who]).toEqual({ run_1: ['changes', 'files'] })
  })

  it('reopens the panels a session had open when Back returns to an entry naming its main view, and not those Reply left shut', async () => {
    const store = createRootStore()
    await hydrate(store, fakeApi({ runList: async () => ({ runs: [run({ mode: 'acp', acp: true }), run({ id: 'run_2' })] }) }))
    const stop = bindRouteToUrl(store)
    onTestFinished(() => {
      stop()
      window.history.replaceState(null, '', '/')
    })
    store.getState().navigate('run', { runId: 'run_1', view: 'changes' })
    store.getState().navigate('run', { runId: 'run_1', view: 'trace' })
    store.getState().navigate('run', { runId: 'run_2' })
    window.history.back()
    await vi.waitFor(() => expect(tabs(store.getState())).toEqual(['run_1:trace+changes']))
    store.getState().navigate('run', { runId: 'run_2' })
    store.getState().navigate('run', { runId: 'run_1', view: 'session', focus: 'composer' }, { remember: false })
    expect(tabs(store.getState())).toEqual(['run_1:session'])
    store.getState().navigate('run', { runId: 'run_2' })
    window.history.back()
    await vi.waitFor(() => expect(tabs(store.getState())).toEqual(['run_1:session']))
  })

  it('leaves the layout alone when a change names a tab the settle closed', async () => {
    const store = await chatAndBrowser()
    const [first, second] = tileList(store.getState().tiles.root)
    store.getState().patchRun('run_1', { status: 'merged' })

    store.setState((s) => tilesAfter(s, (l) => activateTab(l, second.active)))
    expect(tabs(store.getState())).toEqual(['run_1:session'])
    store.setState({ tiles: layout(split('s', 'row', first, second), first.id) })
    store.setState((s) => tilesAfter(s, (l) => moveTab(l, second.active, first.id)))
    expect(tabs(store.getState())).toEqual(['run_1:session'])
  })
})
