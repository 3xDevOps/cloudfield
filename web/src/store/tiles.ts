import { mobileScreen } from '@/lib/breakpoints'
import { capability, type Capability } from '@/lib/capability'
import { randomID } from '@/lib/utils'
import { defaultView, isPanelView, isRunView, offeredViews, runViews, type RunView } from '@/routes/run/views'
import type { RootState } from '@/store'
import type { RunRecord } from '@/store/runs'
import type { SliceCreator } from '@/store/slice'

export interface TileTab {
  id: string
  runId: string
  /** Absent until a view is chosen or the session loads: the tab then follows `runViewMemory`. */
  view?: RunView
  repo?: string
  /** Views open beside `view` on a desktop, in no order. No tab's view is among them. */
  panels?: RunView[]
}

export interface Tile {
  id: string
  /** None makes this the empty picker tile. */
  tabs: TileTab[]
  /** A tab id, or '' in an empty tile. */
  active: string
}

export interface TileSplit {
  id: string
  /** `row` puts `a` left of `b`; `column` puts it above. */
  dir: 'row' | 'column'
  /** `a`'s share of the split, between 0 and 1. */
  ratio: number
  a: TileNode
  b: TileNode
}

export type TileNode = Tile | TileSplit

export interface TileLayout {
  root: TileNode
  /** Always an existing tile. */
  focused: string
  /** The focused tile fills the area and the others are parked. Never true with one tile. */
  maximized: boolean
}

export type TileSide = 'left' | 'right' | 'up' | 'down'

/** What a drag carries: a tab, or a session with the view it opens on. A sidebar row names neither. */
export interface TileDragSource {
  runId: string
  view?: RunView
  tabId?: string
}

/** What decides the view a tab shows. */
export interface ViewContext {
  runs: Record<string, RunRecord>
  cap: Capability
  memory: Record<string, RunView>
  /** A phone shows one view at a time, so a panel view replaces the tab's view instead. */
  phone: boolean
}

export function emptyTiles(): TileLayout {
  const id = randomID('tile')
  return { root: { id, tabs: [], active: '' }, focused: id, maximized: false }
}

/** The view a tab of `run` shows: its own, else the remembered one, and the default when the session does not offer that. */
export function resolveView(tab: Pick<TileTab, 'runId' | 'view'>, run: RunRecord, cap: Capability, memory: Record<string, RunView>): RunView {
  const asked = tab.view ?? memory[tab.runId]
  return asked && offeredViews(run, cap).includes(asked) ? asked : defaultView(run)
}

/** Undefined while the session is not loaded and nothing names a view. */
function shownView(tab: Pick<TileTab, 'runId' | 'view'>, ctx: ViewContext): RunView | undefined {
  const run = ctx.runs[tab.runId]
  return run ? resolveView(tab, run, ctx.cap, ctx.memory) : tab.view ?? ctx.memory[tab.runId]
}

/** Every tile in reading order: left before right, top before bottom. */
export function tileList(node: TileNode): Tile[] {
  return 'tabs' in node ? [node] : [...tileList(node.a), ...tileList(node.b)]
}

export function activeTab(tile: Tile): TileTab | undefined {
  return tile.tabs.find((tab) => tab.id === tile.active)
}

/** The tiles on screen: the focused one alone while maximized. */
export function visibleTiles(layout: TileLayout): Tile[] {
  const tiles = tileList(layout.root)
  return layout.maximized ? tiles.filter((tile) => tile.id === layout.focused) : tiles
}

/** The visible tiles showing `runId`, in reading order. */
export function tilesOf(layout: TileLayout, runId: string): Tile[] {
  return visibleTiles(layout).filter((tile) => activeTab(tile)?.runId === runId)
}

export function onScreenRuns(layout: TileLayout): string[] {
  return [...new Set(visibleTiles(layout).flatMap((tile) => activeTab(tile)?.runId ?? []))]
}

type ScreenState = Pick<RootState, 'route' | 'tiles' | 'tilesCramped'>

const shownTiles = (s: ScreenState) => onScreenRuns(s.tilesCramped ? { ...s.tiles, maximized: true } : s.tiles)

/** Whether a session is the route's, or the active tab of a tile on screen beside it. */
export function onScreen(s: ScreenState, runID: string): boolean {
  return s.route.name === 'run' && (s.route.params.runId === runID || shownTiles(s).includes(runID))
}

/** Every session `onScreen` holds true for. */
export function runsOnScreen(s: ScreenState): string[] {
  if (s.route.name !== 'run') return []
  return [...(s.route.params.runId ? [s.route.params.runId] : []), ...shownTiles(s)]
}

/** The tile that carries a session's controls: the focused one when it shows the session, else its first. */
export function controlsTile(layout: TileLayout, runId: string): Tile | undefined {
  const tiles = tilesOf(layout, runId)
  return tiles.find((tile) => tile.id === layout.focused) ?? tiles[0]
}

/** The tab, active or not, that holds `view` of `runId`. */
export function viewHolder(layout: TileLayout, runId: string, view: RunView, ctx: ViewContext): { tile: Tile; tab: TileTab } | undefined {
  for (const tile of tileList(layout.root)) {
    const tab = tile.tabs.find((candidate) => candidate.runId === runId && shownView(candidate, ctx) === view)
    if (tab) return { tile, tab }
  }
  return undefined
}

/** Null from `change` removes the tile, and its sibling takes the split's place. */
function mapTiles(node: TileNode, change: (tile: Tile) => TileNode | null): TileNode | null {
  if ('tabs' in node) return change(node)
  const a = mapTiles(node.a, change)
  const b = mapTiles(node.b, change)
  if (a === node.a && b === node.b) return node
  return a && b ? { ...node, a, b } : a ?? b
}

/** The layout around a changed tree: a focus that left with its tile moves to the nearest tile in reading order. */
function settled(before: TileLayout, root: TileNode | null, focused = before.focused, maximized = before.maximized): TileLayout {
  if (!root) return emptyTiles()
  const tiles = tileList(root)
  const kept = (tile: Tile) => tiles.some((other) => other.id === tile.id)
  const order = tileList(before.root)
  const at = order.findIndex((tile) => tile.id === focused)
  const next = tiles.find((tile) => tile.id === focused) ?? [...order.slice(at + 1), ...order.slice(0, at).reverse()].find(kept) ?? tiles[0]
  return { root, focused: next.id, maximized: maximized && tiles.length > 1 }
}

function inTile(layout: TileLayout, tileId: string, change: (tile: Tile) => TileNode | null): TileNode | null {
  return mapTiles(layout.root, (tile) => (tile.id === tileId ? change(tile) : tile))
}

/** `tile` without the tabs `gone` names; the tab after a closed active tab takes over, else the one before. */
function withoutTabs(tile: Tile, gone: (tab: TileTab) => boolean): Tile | null {
  const tabs = tile.tabs.filter((tab) => !gone(tab))
  if (tabs.length === tile.tabs.length) return tile
  if (!tabs.length) return null
  const at = tile.tabs.findIndex((tab) => tab.id === tile.active)
  const active = tile.tabs.slice(at).find((tab) => !gone(tab)) ?? tabs[tabs.length - 1]
  return { ...tile, tabs, active: active.id }
}

function closeTabs(layout: TileLayout, gone: (tab: TileTab) => boolean): TileLayout {
  return settled(layout, mapTiles(layout.root, (tile) => withoutTabs(tile, gone)))
}

/** Focusing a parked tile makes it the maximized one. */
export function focusTile(layout: TileLayout, tileId: string): TileLayout {
  return settled(layout, layout.root, tileId)
}

/** Null restores the parked tiles. */
export function maximizeTile(layout: TileLayout, tileId: string | null): TileLayout {
  return settled(layout, layout.root, tileId ?? layout.focused, tileId !== null)
}

export function activateTab(layout: TileLayout, tabId: string): TileLayout {
  const tile = tileList(layout.root).find((candidate) => candidate.tabs.some((tab) => tab.id === tabId))
  if (!tile) return layout
  return settled(layout, inTile(layout, tile.id, () => ({ ...tile, active: tabId })), tile.id)
}

export function closeTab(layout: TileLayout, tabId: string): TileLayout {
  return closeTabs(layout, (tab) => tab.id === tabId)
}

/** For the empty picker tile, which has no tab to close. */
export function closeTile(layout: TileLayout, tileId: string): TileLayout {
  return settled(layout, inTile(layout, tileId, () => null))
}

export function closeRun(layout: TileLayout, runId: string): TileLayout {
  return closeTabs(layout, (tab) => tab.runId === runId)
}

export function splitTile(layout: TileLayout, tileId: string, side: TileSide): TileLayout {
  const fresh: Tile = { id: randomID('tile'), tabs: [], active: '' }
  const first = side === 'left' || side === 'up'
  const root = inTile(layout, tileId, (tile) => ({
    id: randomID('split'),
    dir: side === 'left' || side === 'right' ? 'row' : 'column',
    ratio: 0.5,
    a: first ? fresh : tile,
    b: first ? tile : fresh,
  }))
  return settled(layout, root, fresh.id, false)
}

export function setRatio(layout: TileLayout, splitId: string, ratio: number): TileLayout {
  const withRatio = (node: TileNode): TileNode =>
    'tabs' in node ? node : node.id === splitId ? { ...node, ratio } : { ...node, a: withRatio(node.a), b: withRatio(node.b) }
  return { ...layout, root: withRatio(layout.root) }
}

/** Moves a tab to `tileId`, active and focused there. `index` counts the target's other tabs; omitted, the tab goes last. */
export function moveTab(layout: TileLayout, tabId: string, tileId: string, index?: number): TileLayout {
  const moved = tileList(layout.root).flatMap((tile) => tile.tabs).find((tab) => tab.id === tabId)
  if (!moved) return layout
  const root = mapTiles(layout.root, (tile) => {
    if (tile.id !== tileId) return withoutTabs(tile, (tab) => tab.id === tabId)
    const rest = tile.tabs.filter((tab) => tab.id !== tabId)
    const at = index ?? rest.length
    return { ...tile, tabs: [...rest.slice(0, at), moved, ...rest.slice(at)], active: tabId }
  })
  return settled(layout, root, tileId)
}

/**
 * Lands what a drag carries in `tileId`: in a new tile on `zone`'s side of it,
 * or as a tab of it at `index`. A view that a tab already holds moves that tab.
 */
export function dropTab(layout: TileLayout, source: TileDragSource, tileId: string, zone: TileSide | 'center', ctx: ViewContext, index?: number): TileLayout {
  const held = source.tabId ?? (source.view && viewHolder(layout, source.runId, source.view, ctx)?.tab.id)
  const split = zone === 'center' ? layout : splitTile(layout, tileId, zone)
  const target = zone === 'center' ? tileId : split.focused
  return held ? moveTab(split, held, target, index) : pickTab(split, target, source.runId, ctx, source.view)
}

function addTab(layout: TileLayout, tileId: string, tab: TileTab, replace: boolean): TileLayout {
  const root = inTile(layout, tileId, (tile) => {
    const at = tile.tabs.findIndex((other) => other.id === tile.active)
    return { ...tile, tabs: [...tile.tabs.slice(0, replace ? at : at + 1), tab, ...tile.tabs.slice(at + 1)], active: tab.id }
  })
  return settled(layout, root && tab.view ? closePanels(root, tab.runId, tab.view) : root, tileId)
}

/** `root` with no tab of `runId` showing `view` as a panel. */
function closePanels(root: TileNode, runId: string, view: RunView): TileNode {
  const open = (tab: TileTab) => tab.runId === runId && tab.panels?.includes(view)
  return mapTiles(root, (tile) => (tile.tabs.some(open)
    ? { ...tile, tabs: tile.tabs.map((tab) => (open(tab) ? withPanels(tab, tab.panels!.filter((item) => item !== view)) : tab)) }
    : tile))!
}

/**
 * Opens `runId` as a new tab of `tileId`. A view another tab already holds is
 * shown where it is. With no view named, a session already in the layout
 * takes its first view not in it, and its own tile is focused when it has none
 * left.
 */
export function openTab(layout: TileLayout, tileId: string, runId: string, ctx: ViewContext, view?: RunView): TileLayout {
  const tabs = tileList(layout.root).flatMap((tile) => tile.tabs).filter((tab) => tab.runId === runId)
  const run = ctx.runs[runId]
  const taken = tabs.flatMap((tab) => [shownView(tab, ctx), ...(tab.panels ?? [])])
  const free = view ?? (tabs.length ? (run ? offeredViews(run, ctx.cap) : []).find((offered) => !taken.includes(offered)) : undefined)
  if (tabs.length && !free) {
    const tile = controlsTile(layout, runId)
    return tile ? focusTile(layout, tile.id) : activateTab(layout, tabs[0].id)
  }
  const holder = free && viewHolder(layout, runId, free, ctx)
  if (holder) return activateTab(layout, holder.tab.id)
  // Changes leaving a panel for a tab of its own takes the repo picked in it along.
  const repo = free === 'changes' ? tabs.find((tab) => tab.panels?.includes('changes'))?.repo : undefined
  return addTab(layout, tileId, { id: randomID('tab'), runId, ...(free && { view: free }), ...(repo && { repo }) }, false)
}

/** `openTab` from a picker: an empty tile the session did not land in closes. */
export function pickTab(layout: TileLayout, tileId: string, runId: string, ctx: ViewContext, view?: RunView): TileLayout {
  const opened = openTab(layout, tileId, runId, ctx, view)
  const tile = tileList(opened.root).find((candidate) => candidate.id === tileId)
  return tile && !tile.tabs.length ? closeTile(opened, tileId) : opened
}

/** Whether the focused tile shows the session and view `params` name, comparing what each view resolves to. */
export function showsRoute(layout: TileLayout, params: Record<string, string>, ctx: ViewContext): boolean {
  const tab = tileList(layout.root).flatMap((tile) => (tile.id === layout.focused ? activeTab(tile) ?? [] : []))[0]
  if (tab?.runId !== params.runId) return false
  if (!isRunView(params.view)) return true
  const named = shownView({ runId: params.runId, view: params.view }, ctx)
  // A phone draws no panels, so the ones a tab keeps for a desktop show nothing there.
  return named === shownView(tab, ctx) || Boolean(named && !ctx.phone && tab.panels?.includes(named))
}

function focusedTab(layout: TileLayout): TileTab | undefined {
  return activeTab(tileList(layout.root).find((tile) => tile.id === layout.focused)!)
}

/**
 * `params` with `main` naming the view the focused tab shows beside the panel
 * `params.view` names, so an address keeps both halves; without it when the
 * route names no panel there, as on a phone. It names the repo the tab keeps
 * too, so Back to the address shows the repo it showed.
 */
export function withMain(layout: TileLayout, { main: _, ...params }: Record<string, string>, ctx: ViewContext): Record<string, string> {
  const tab = focusedTab(layout)
  if (tab?.runId !== params.runId) return params
  const main = !ctx.phone && isRunView(params.view) && tab.panels?.includes(params.view) ? shownView(tab, ctx) : undefined
  return { ...params, ...(main && { main }), ...(tab.repo && { repo: tab.repo }) }
}

/** Whether the focused tile shows the same tab of `runId` on the same view in `before` and `after`: only its panels may differ. */
export function samePlace(before: TileLayout, after: TileLayout, runId: string, ctx: ViewContext): boolean {
  const was = focusedTab(before)
  const is = focusedTab(after)
  return was?.runId === runId && is?.id === was.id && shownView(was, ctx) === shownView(is, ctx)
}

/** The views that are panels whatever the session's mode. */
const alwaysPanels: RunView[] = ['changes', 'files', 'browser']

/** On a desktop a panel view opens beside the view a tab shows; a phone shows it in place. */
export function opensBeside(ctx: ViewContext, runId: string, view: RunView): boolean {
  const run = ctx.runs[runId]
  // A link can arrive before the session list.
  return !ctx.phone && (run ? isPanelView(run, view) : alwaysPanels.includes(view))
}

export function withoutPanel(layout: TileLayout, runId: string, view: RunView): TileLayout {
  const root = closePanels(layout.root, runId, view)
  return root === layout.root ? layout : { ...layout, root }
}

function withPanels({ panels: _, ...tab }: TileTab, panels: RunView[]): TileTab {
  return panels.length ? { ...tab, panels } : tab
}

/**
 * Where a navigation to a session lands, first match wins:
 * 1. a tab already holds the session on the named view: that tab;
 * 2. the focused tile shows the session: in place;
 * 3. another tile shows it: that tile;
 * 4. it is a background tab: the first one;
 * 5. else it replaces the focused tile's active tab, or fills an empty tile.
 * The tab takes the named view and the route's repo, and its tile the focus.
 * Rule 1 compares what the named view resolves to, so a view the session does
 * not offer lands on the tab that already shows its fallback. A panel view
 * goes beside the main view `params.main` names, as a history entry's address
 * gives, unless another tab of the session shows it, else beside the tab's
 * own. A new tab on a panel, with no view named, or `restoring` a history
 * entry opens the panels `lastPanels` holds that the session still offers.
 */
export function routeTiles(layout: TileLayout, params: Record<string, string>, ctx: ViewContext, lastPanels: RunView[] = [], restoring = false): TileLayout {
  const view = isRunView(params.view) ? params.view : undefined
  const shown = view && shownView({ runId: params.runId, view }, ctx)
  const panel = Boolean(shown && opensBeside(ctx, params.runId, shown))
  const mainNamed = isRunView(params.main) && params.main !== shown ? params.main : undefined
  // A phone draws no panels: the named view replaces the tab's view there, whatever it keeps for a desktop.
  const besideIn = (tab: TileTab) => !ctx.phone && Boolean(shown && tab.panels?.includes(shown))
  const here = showsRoute(layout, params, ctx)
  const placed = (tab: TileTab): TileTab => {
    const { id, runId, view: own, panels = [] } = tab
    // Changes naming no repo is the primary repo for a pick in the focused Changes, for a file, which is the primary
    // repo's, and on Back, whose address names any other; a jump to Changes from anywhere else keeps the tab's repo.
    const kept = params.repo ?? (shown === 'changes' && (here || restoring || params.file) ? undefined : tab.repo)
    const repo = kept ? { repo: kept } : {}
    if (shown && (besideIn(tab) || (panel && shownView(tab, ctx) !== shown))) {
      // A main view another tab of the session shows stays there, so no view is drawn twice.
      const beside = mainNamed && !held.some(({ tab: other }) => other.id !== id && shownView(other, ctx) === mainNamed) ? mainNamed : own
      return withPanels({ id, runId, ...(beside && { view: beside }), ...repo }, [...panels.filter((item) => item !== shown && item !== beside), shown])
    }
    const next = view ?? own
    return withPanels({ id, runId, ...(next && { view: next }), ...repo }, panels.filter((item) => item !== next))
  }
  const held = tileList(layout.root).flatMap((tile) => tile.tabs.filter((tab) => tab.runId === params.runId).map((tab) => ({ tile, tab })))
  const active = held.filter(({ tile, tab }) => tile.active === tab.id)
  const target =
    (shown && held.find(({ tab }) => shownView(tab, ctx) === shown || besideIn(tab))) ||
    active.find(({ tile }) => tile.id === layout.focused) ||
    active[0] ||
    held[0]
  if (!target) {
    const run = ctx.runs[params.runId]
    // Beside Chat in either mode: not a remembered Trace, nor a Standard session's terminal, which would take control just to review.
    const fresh = { id: randomID('tab'), runId: params.runId, ...(panel && { view: mainNamed ?? 'session' }) }
    const main = shownView(fresh, ctx)
    const offers = (item: RunView) => item !== main && item !== shown && (run ? isPanelView(run, item) && offeredViews(run, ctx.cap).includes(item) : alwaysPanels.includes(item))
    if (panel) return addTab(layout, layout.focused, withPanels({ ...fresh, ...(params.repo && { repo: params.repo }) }, [...lastPanels.filter(offers), shown!]), true)
    const reopened = run && (!view || restoring) ? lastPanels.filter(offers) : []
    return addTab(layout, layout.focused, withPanels(placed(fresh), reopened), true)
  }
  const root = inTile(layout, target.tile.id, (tile) => ({
    ...tile,
    active: target.tab.id,
    tabs: tile.tabs.map((tab) => (tab === target.tab ? placed(tab) : tab)),
  }))
  return settled(layout, root, target.tile.id)
}

/**
 * Writes each loaded session's resolved view onto its tabs and closes a later
 * tab that repeats an earlier one. `prune` also closes the tabs of sessions
 * the store does not hold, so it is only for a store that knows every session;
 * `keep` holds the IDs that are not sessions yet, launches waiting for room.
 */
export function settleTiles(layout: TileLayout, ctx: ViewContext, prune = false, keep: Record<string, unknown> = {}): TileLayout {
  const seen = new Set<string>()
  const gone = new Set<string>()
  // A view a tab shows leaves every panel, and a panel open in two tabs stays in the first.
  const tabViews = new Set(tileList(layout.root).flatMap((tile) => tile.tabs.flatMap((tab) => {
    const run = ctx.runs[tab.runId]
    return run ? [JSON.stringify([tab.runId, resolveView(tab, run, ctx.cap, ctx.memory)])] : []
  })))
  const root = mapTiles(layout.root, (tile) => {
    const tabs = tile.tabs.map((tab) => {
      const run = ctx.runs[tab.runId]
      if (!run) {
        if (prune && !keep[tab.runId]) gone.add(tab.id)
        return tab
      }
      const view = resolveView(tab, run, ctx.cap, ctx.memory)
      const key = JSON.stringify([tab.runId, view])
      if (seen.has(key)) gone.add(tab.id)
      seen.add(key)
      const offered = offeredViews(run, ctx.cap)
      const panels = (tab.panels ?? []).filter((panel) => {
        const panelKey = JSON.stringify([tab.runId, panel])
        if (!offered.includes(panel) || !isPanelView(run, panel) || tabViews.has(panelKey) || seen.has(panelKey)) return false
        seen.add(panelKey)
        return true
      })
      const same = tab.view === view && panels.length === (tab.panels?.length ?? 0)
      return same ? tab : withPanels({ ...tab, view }, panels)
    })
    return tabs.every((tab, index) => tab === tile.tabs[index]) ? tile : { ...tile, tabs }
  })!
  return root === layout.root && !gone.size ? layout : closeTabs({ ...layout, root }, (tab) => gone.has(tab.id))
}

function normalNode(value: unknown, ids: Set<string>): TileNode | null {
  if (!value || typeof value !== 'object') return null
  const { id, tabs, active, dir, ratio, a, b } = value as Record<string, unknown>
  if (typeof id !== 'string' || ids.has(id)) return null
  ids.add(id)
  if (Array.isArray(tabs)) {
    const kept: TileTab[] = []
    for (const tab of tabs as unknown[]) {
      if (!tab || typeof tab !== 'object') return null
      const { id: tabId, runId, view, repo, panels } = tab as Record<string, unknown>
      if (typeof tabId !== 'string' || ids.has(tabId) || typeof runId !== 'string' || !runId) return null
      ids.add(tabId)
      const open = Array.isArray(panels) ? runViews.filter((item) => panels.includes(item)) : []
      kept.push(withPanels({ id: tabId, runId, ...(typeof view === 'string' && isRunView(view) && { view }), ...(typeof repo === 'string' && repo && { repo }) }, open))
    }
    return { id, tabs: kept, active: kept.find((tab) => tab.id === active)?.id ?? kept[0]?.id ?? '' }
  }
  const first = normalNode(a, ids)
  const second = normalNode(b, ids)
  if ((dir !== 'row' && dir !== 'column') || typeof ratio !== 'number' || !(ratio > 0 && ratio < 1) || !first || !second) return null
  return { id, dir, ratio, a: first, b: second }
}

/** A stored layout made safe to render: a malformed tree becomes the empty layout. */
export function normalizeTiles(value: unknown): TileLayout {
  const { root, focused, maximized } = (value ?? {}) as Record<string, unknown>
  const node = normalNode(root, new Set())
  if (!node) return emptyTiles()
  const tiles = tileList(node)
  return {
    root: node,
    focused: tiles.find((tile) => tile.id === focused)?.id ?? tiles[0].id,
    maximized: maximized === true && tiles.length > 1,
  }
}

export function normalizeSavedTiles(value: unknown): Record<string, TileLayout> {
  if (!value || typeof value !== 'object' || Array.isArray(value)) return {}
  return Object.fromEntries(Object.entries(value).map(([who, layout]) => [who, normalizeTiles(layout)]))
}

/** Stored panel memory made safe to read: each session keeps the views its list names, and anything not a list is dropped. */
export function normalizeSavedRunPanels(value: unknown): Record<string, Record<string, RunView[]>> {
  const entries = (record: unknown) => (record && typeof record === 'object' && !Array.isArray(record) ? Object.entries(record) : [])
  return Object.fromEntries(entries(value).map(([who, memory]) => [
    who,
    Object.fromEntries(entries(memory).flatMap(([runId, panels]) => (Array.isArray(panels) ? [[runId, runViews.filter((view) => panels.includes(view))]] : []))),
  ]))
}

export interface TilesSlice {
  /** The signed-in member's session tiles. */
  tiles: TileLayout
  /** The tile area is too small for `tiles`, so it draws the focused tile alone. */
  tilesCramped: boolean
  /** What is being dragged to a tile, where the pointer was when it lifted, and the rectangle of what it lifted from. */
  tileDrag: (TileDragSource & { x: number; y: number; from: DOMRect }) | null
  /** Each member's `tiles` on this browser, by identity key. */
  savedTiles: Record<string, TileLayout>
  /** The panels the signed-in member last had open beside each session's view, oldest first, for a tab of it opened later. */
  runPanelMemory: Record<string, RunView[]>
  /** Each member's `runPanelMemory` on this browser, by identity key. */
  savedRunPanels: Record<string, Record<string, RunView[]>>
  /** For a store that just read every session from the server: closes the tabs of sessions that are gone. */
  pruneTiles: () => void
}

export function viewContext(s: RootState): ViewContext {
  return { runs: s.runs, cap: capability(s.capabilities), memory: s.runViewMemory, phone: typeof window !== 'undefined' && window.matchMedia(mobileScreen).matches }
}

const rememberedRuns = 200

/** `memory` with `value` as `runId`'s newest entry, or without one for null, the oldest dropped past the bound. */
export function remembered<T>(memory: Record<string, T>, runId: string, value: T | null): Record<string, T> {
  const { [runId]: _, ...others } = memory
  return Object.fromEntries([...Object.entries(others), ...(value === null ? [] : [[runId, value] as const])].slice(-rememberedRuns))
}

/**
 * `tiles` after `change`, saved under the signed-in member, with the panels of
 * each tab that opened or closed one, or that opened as its session's only
 * tab, remembered for its session. Every layout
 * change goes through here: once the store holds live sessions, the layout is
 * settled first, so a view that stopped being offered cannot make two tabs
 * show the same thing.
 */
export function tilesAfter(
  s: RootState,
  change: (layout: TileLayout, ctx: ViewContext) => TileLayout,
): Pick<TilesSlice, 'tiles' | 'savedTiles' | 'runPanelMemory' | 'savedRunPanels'> {
  const ctx = viewContext(s)
  const tiles = change(s.hydrated && s.staleSince === null ? settleTiles(s.tiles, ctx) : s.tiles, ctx)
  const before = new Map(tileList(s.tiles.root).flatMap((tile) => tile.tabs.map((tab) => [tab.id, String(tab.panels ?? '')])))
  const tabs = tileList(tiles.root).flatMap((tile) => tile.tabs)
  const runPanelMemory = tabs.reduce((memory, tab) => {
    const was = before.get(tab.id)
    // A session's only tab, new, remembers what it shows, even no panel, so Back to it shows the same.
    const alone = was === undefined && tabs.every((other) => other === tab || other.runId !== tab.runId)
    return !alone && String(tab.panels ?? '') === (was ?? '') ? memory : remembered(memory, tab.runId, tab.panels ?? null)
  }, s.runPanelMemory)
  return {
    tiles,
    savedTiles: s.identityKey && tiles !== s.tiles ? { ...s.savedTiles, [s.identityKey]: tiles } : s.savedTiles,
    runPanelMemory,
    savedRunPanels: s.identityKey && runPanelMemory !== s.runPanelMemory ? { ...s.savedRunPanels, [s.identityKey]: runPanelMemory } : s.savedRunPanels,
  }
}

/**
 * Saved state from before side panels, when Changes, Files and the Browser
 * filled a tile: a session remembered on one of them, or saved in a tab on one
 * with no other tab of it saved, gets its main view with that one beside it.
 */
export function panelsFromSavedViews(savedRunViews: Record<string, Record<string, RunView>> | undefined, savedTiles: Record<string, TileLayout>) {
  // Read from storage: null where an object belongs is skipped, not thrown on.
  const members = Object.entries(savedRunViews ?? {}).map(([who, memory]) => [who, Object.entries(memory ?? {})] as const)
  const panel = ([, view]: [string, RunView]) => alwaysPanels.includes(view)
  return {
    savedRunViews: Object.fromEntries(members.map(([who, entries]) => [who, Object.fromEntries(entries.filter((entry) => !panel(entry)))])),
    savedRunPanels: Object.fromEntries(members.map(([who, entries]) => [who, Object.fromEntries(entries.filter(panel).map(([runId, view]) => [runId, [view]]))])),
    savedTiles: Object.fromEntries(Object.entries(savedTiles).map(([who, layout]) => {
      const tabs = tileList(layout.root).flatMap((tile) => tile.tabs)
      const lone = (tab: TileTab) => tab.view && alwaysPanels.includes(tab.view) && tabs.every((other) => other === tab || other.runId !== tab.runId)
      const beside = ({ view, ...tab }: TileTab): TileTab => ({ ...tab, panels: [view!] })
      return [who, { ...layout, root: mapTiles(layout.root, (tile) => ({ ...tile, tabs: tile.tabs.map((tab) => (lone(tab) ? beside(tab) : tab)) }))! }]
    })),
  }
}

export const createTilesSlice: SliceCreator<TilesSlice> = (set) => ({
  tiles: emptyTiles(),
  tilesCramped: false,
  tileDrag: null,
  savedTiles: {},
  runPanelMemory: {},
  savedRunPanels: {},
  pruneTiles: () => set((s) => tilesAfter(s, (layout, ctx) => settleTiles(layout, ctx, true, s.waitingLaunches))),
})
