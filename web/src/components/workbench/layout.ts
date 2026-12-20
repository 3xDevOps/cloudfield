/**
 * Where a session's panels sit beside its chat: columns of panels, the share of the width they take, how the columns
 * split it and how each column's panels split its height. The sizes mirror the workbench tokens in index.css.
 */
export type BenchLayout = { columns: string[][]; side: number; split: number[]; rows: Record<string, number> }
export type Zone = 'top' | 'bottom' | 'left' | 'right'
export type Rect = { x: number; y: number; w: number; h: number }
export type Divider = { key: string; kind: 'side' | 'col' | 'row'; rect: Rect; a: string; b: string; col: number }
export type Geo = {
  rects: Record<string, Rect>
  folded: Set<string>
  dividers: Divider[]
  cols: string[][]
  widths: number[]
  side: number
  least: number
  /** The columns did not fit beside the chat, so they stack in one. */
  flat: boolean
  /** The panels lie over the chat instead of beside it. */
  overlay: boolean
  /** The panels cover all of the chat but its head. */
  covered: boolean
}

export const GAP = 8
export const HEAD = 34
export const MIN_H = 150
export const CHAT_MIN = 380
export const CHAT_FLOOR = 300
export const PANEL_MIN = 320
/** What panels lying over the chat leave of it, or they cover all of it. */
export const UNCOVERED = 240
export const CHAT = '@chat'
/** A session's panels, in the panel bar's order. */
export const panelOrder = ['details', 'changes', 'files', 'terminal', 'browser'] as const
export const benchPanels = new Set<string>(panelOrder)
const START: Record<string, number> = { details: 0.3, files: 0.3 }

export const presets: { id: string; label: string; note: string; layout: BenchLayout }[] = [
  { id: 'chat', label: 'Chat only', note: 'Nothing beside the chat', layout: { columns: [], side: 0.5, split: [], rows: {} } },
  { id: 'details', label: 'Chat + Details', note: "The session's facts beside it", layout: { columns: [['details']], side: 0.3, split: [1], rows: {} } },
  { id: 'build', label: 'Build', note: 'Browser over Terminal', layout: { columns: [['browser', 'terminal']], side: 0.56, split: [1], rows: { browser: 1.7, terminal: 1 } } },
  { id: 'review', label: 'Review', note: 'Changes wide, Files beside', layout: { columns: [['changes'], ['files']], side: 1, split: [2.2, 1], rows: {} } },
  { id: 'watch', label: 'Watch', note: 'Browser large, Terminal under', layout: { columns: [['browser', 'terminal']], side: 1, split: [1], rows: { browser: 2.6, terminal: 1 } } },
]

export const defaultLayout: BenchLayout = presets[1].layout

const sum = (list: number[]) => list.reduce((total, item) => total + item, 0)
const avg = (list: number[]) => (list.length ? sum(list) / list.length : 1)
const clamp = (value: number, low: number, high: number) => Math.max(low, Math.min(high, value))
const weight = (value: unknown) => (typeof value === 'number' && value > 0 && Number.isFinite(value) ? value : undefined)

/** `value` read as a layout of the panels in `known` only: anything else is dropped, and a panel sits in one place. */
export function normalize(value: unknown, known: Set<string>): BenchLayout {
  const raw = (value && typeof value === 'object' ? value : {}) as Partial<Record<keyof BenchLayout, unknown>>
  const seen = new Set<string>()
  const columns = (Array.isArray(raw.columns) ? raw.columns : []).map((column: unknown) =>
    (Array.isArray(column) ? column : []).filter((id): id is string => typeof id === 'string' && known.has(id) && !seen.has(id) && Boolean(seen.add(id))))
  const split = Array.isArray(raw.split) ? raw.split : []
  const rows = raw.rows && typeof raw.rows === 'object' ? (raw.rows as Record<string, unknown>) : {}
  return {
    columns: columns.filter((column) => column.length),
    side: Math.min(weight(raw.side) ?? 0.5, 1),
    split: columns.flatMap((column, index) => (column.length ? [weight(split[index]) ?? 1] : [])),
    rows: Object.fromEntries([...seen].flatMap((id) => (weight(rows[id]) ? [[id, weight(rows[id])!]] : []))),
  }
}

const widest = (column: string[], mins: Record<string, number>) => Math.max(...column.map((id) => mins[id] ?? PANEL_MIN))
const room = (columns: string[][], mins: Record<string, number>) => sum(columns.map((column) => widest(column, mins))) + GAP * (columns.length - 1)

export const fits = (layout: BenchLayout, width: number, mins: Record<string, number>) =>
  layout.columns.length < 2 || room(layout.columns, mins) <= width - CHAT_MIN - GAP

/** `sizes` raised to their `mins`, then shrunk in proportion to what each has above its minimum until they fill `total`. */
function share(sizes: number[], mins: number[], total: number) {
  const out = sizes.map((size, index) => Math.max(size, mins[index]))
  const over = sum(out) - total
  const slack = out.map((size, index) => size - mins[index])
  const spare = sum(slack)
  return over <= 0 || spare <= 0 ? out : out.map((size, index) => size - (over * slack[index]) / spare)
}

/** Every card's place in a `width` by `height` area. `recent` lists panels most recently used first: the rest fold first. */
export function geometry(layout: BenchLayout, width: number, height: number, mins: Record<string, number>, recent: string[]): Geo {
  const flat = !fits(layout, width, mins)
  const cols = flat ? [layout.columns.flat()] : layout.columns
  const weights = flat ? [1] : layout.split
  const rects: Record<string, Rect> = {}
  const folded = new Set<string>()
  const dividers: Divider[] = []
  if (!cols.length) {
    rects[CHAT] = { x: 0, y: 0, w: width, h: height }
    return { rects, folded, dividers, cols, widths: [], side: 0, least: 0, flat, overlay: false, covered: false }
  }
  const least = room(cols, mins)
  let side = clamp(layout.side * width, least, Math.max(least, width - CHAT_MIN - GAP))
  const overlay = width - side - GAP < CHAT_FLOOR
  const covered = overlay && width - side < UNCOVERED + GAP
  if (covered) side = width
  rects[CHAT] = { x: 0, y: 0, w: overlay ? width : width - side - GAP, h: height }
  if (!overlay) dividers.push({ key: 'side', kind: 'side', rect: { x: width - side - GAP, y: 0, w: GAP, h: height }, a: CHAT, b: '', col: -1 })
  const total = side - GAP * (cols.length - 1)
  const scale = sum(weights)
  // Covering all of the chat, the panels take the area as it is, narrower than their minimums if it must be.
  const widths = share(weights.map((item) => (item / scale) * total), cols.map((column) => (covered ? 0 : widest(column, mins))), total)
  const rank = (id: string) => (recent.includes(id) ? recent.indexOf(id) : recent.length + 1)
  // Covering the chat, the panels start under its head, so its view switch stays in reach.
  const top = covered ? HEAD + GAP : 0
  const tall = height - top
  let x = width - side
  cols.forEach((column, index) => {
    const w = widths[index]
    const fit = Math.max(1, Math.floor((tall - GAP * (column.length - 1) - HEAD * column.length) / (MIN_H - HEAD)))
    if (column.length > fit) [...column].sort((a, b) => rank(a) - rank(b)).slice(fit).forEach((id) => folded.add(id))
    const shown = column.filter((id) => !folded.has(id))
    const free = tall - GAP * (column.length - 1) - HEAD * (column.length - shown.length)
    const scaleRows = sum(shown.map((id) => layout.rows[id] ?? 1))
    const heights = share(shown.map((id) => ((layout.rows[id] ?? 1) / scaleRows) * free), shown.map(() => MIN_H), free)
    let y = top
    let next = 0
    column.forEach((id, row) => {
      const h = folded.has(id) ? HEAD : heights[next++]
      rects[id] = { x, y, w, h }
      const below = column[row + 1]
      if (below && !folded.has(id) && !folded.has(below)) dividers.push({ key: `row:${id}:${below}`, kind: 'row', rect: { x, y: y + h, w, h: GAP }, a: id, b: below, col: index })
      y += h + GAP
    })
    if (index < cols.length - 1) dividers.push({ key: `col:${index}`, kind: 'col', rect: { x: x + w, y: top, w: GAP, h: tall }, a: String(index), b: String(index + 1), col: index })
    x += w + GAP
  })
  return { rects, folded, dividers, cols, widths, side, least, flat, overlay, covered }
}

/** The stored heights of a column's shown panels, so a resize starts from what is on screen. */
const heightsOf = (layout: BenchLayout, geo: Geo, col: number) => {
  const rows = { ...layout.rows }
  for (const id of geo.cols[col]) if (!geo.folded.has(id)) rows[id] = geo.rects[id].h
  return rows
}

/** What a handle sizes now (the chat's width, the left column's width or the upper panel's height), and its least and most. */
export function measure(geo: Geo, divider: Divider, width: number, mins: Record<string, number>): [now: number, low: number, high: number] {
  if (divider.kind === 'side') {
    const most = width - geo.least - GAP
    return [width - geo.side - GAP, Math.min(CHAT_MIN, most), most]
  }
  if (divider.kind === 'col') {
    const a = geo.widths[divider.col]
    return [a, widest(geo.cols[divider.col], mins), a + geo.widths[divider.col + 1] - widest(geo.cols[divider.col + 1], mins)]
  }
  const a = geo.rects[divider.a].h
  return [a, MIN_H, a + geo.rects[divider.b].h - MIN_H]
}

export function resize(layout: BenchLayout, geo: Geo, divider: Divider, delta: number, width: number, mins: Record<string, number>): BenchLayout {
  const [now, low, high] = measure(geo, divider, width, mins)
  const next = clamp(now + delta, low, high)
  if (divider.kind === 'side') return { ...layout, side: (width - next - GAP) / width }
  if (divider.kind === 'col') {
    const index = divider.col
    const total = now + geo.widths[index + 1]
    return { ...layout, split: geo.widths.map((size, at) => (at === index ? next : at === index + 1 ? total - next : size)) }
  }
  const total = now + geo.rects[divider.b].h
  return { ...layout, rows: { ...heightsOf(layout, geo, divider.col), [divider.a]: next, [divider.b]: total - next } }
}

export function even(layout: BenchLayout, geo: Geo, divider: Divider): BenchLayout {
  if (divider.kind === 'side') return { ...layout, side: 0.5 }
  if (divider.kind === 'col') {
    const half = (geo.widths[divider.col] + geo.widths[divider.col + 1]) / 2
    return { ...layout, split: geo.widths.map((size, at) => (at === divider.col || at === divider.col + 1 ? half : size)) }
  }
  const half = (geo.rects[divider.a].h + geo.rects[divider.b].h) / 2
  return { ...layout, rows: { ...heightsOf(layout, geo, divider.col), [divider.a]: half, [divider.b]: half } }
}

/** The layout as drawn: stacked columns become the one column a person sees, so a move starts from there. */
export const seen = (layout: BenchLayout, geo: Geo): BenchLayout => (geo.flat ? { ...layout, columns: geo.cols, split: [1] } : layout)

export function without(layout: BenchLayout, id: string): BenchLayout {
  const kept = layout.columns.map((column) => column.filter((item) => item !== id))
  return { ...layout, columns: kept.filter((column) => column.length), split: layout.split.filter((_, index) => kept[index].length) }
}

/**
 * `id` under the last panel of the last column, or in a column of its own once that column holds two and there is room. The
 * panels take at least the share of the width `id` starts with.
 */
export function open(layout: BenchLayout, id: string, width: number, mins: Record<string, number>): BenchLayout {
  const side = START[id] ?? 0.5
  if (!layout.columns.length) return { ...layout, columns: [[id]], split: [1], side }
  const last = layout.columns.at(-1)!
  const beside = { ...layout, side: Math.max(layout.side, side), columns: [...layout.columns, [id]], split: [...layout.split, avg(layout.split)] }
  if (last.length >= 2 && fits(beside, width, mins)) return beside
  return {
    ...layout,
    side: Math.max(layout.side, side),
    columns: layout.columns.map((column) => (column === last ? [...column, id] : column)),
    rows: { ...layout.rows, [id]: avg(last.map((item) => layout.rows[item] ?? 1)) },
  }
}

/** `id` put on the `zone` half of `target`; on the chat, as the first column. */
export function place(layout: BenchLayout, id: string, target: string, zone: Zone): BenchLayout {
  const base = without(layout, id)
  if (target === CHAT) return { ...base, columns: [[id], ...base.columns], split: [avg(base.split), ...base.split], side: base.columns.length ? base.side : (START[id] ?? 0.5) }
  const index = base.columns.findIndex((column) => column.includes(target))
  if (index < 0) return layout
  if (zone === 'top' || zone === 'bottom') {
    const half = (base.rows[target] ?? 1) / 2
    const column = base.columns[index]
    const at = column.indexOf(target) + (zone === 'bottom' ? 1 : 0)
    return { ...base, columns: base.columns.map((item, i) => (i === index ? [...column.slice(0, at), id, ...column.slice(at)] : item)), rows: { ...base.rows, [target]: half, [id]: half } }
  }
  const at = index + (zone === 'right' ? 1 : 0)
  const half = base.split[index] / 2
  const split = base.split.map((item, i) => (i === index ? half : item))
  const columns = [...base.columns]
  split.splice(at, 0, half)
  columns.splice(at, 0, [id])
  return { ...base, columns, split }
}

export function swap(layout: BenchLayout, id: string, by: -1 | 1): BenchLayout {
  return {
    ...layout,
    columns: layout.columns.map((column) => {
      const at = column.indexOf(id)
      if (at < 0 || !column[at + by]) return column
      const next = [...column]
      ;[next[at], next[at + by]] = [next[at + by], next[at]]
      return next
    }),
  }
}

/** The half of `rect` nearest the point. */
export function zoneAt(rect: Rect, x: number, y: number): Zone {
  const rx = (x - rect.x) / rect.w
  const ry = (y - rect.y) / rect.h
  const reach = [ry, 1 - ry, rx, 1 - rx]
  return (['top', 'bottom', 'left', 'right'] as const)[reach.indexOf(Math.min(...reach))]
}

/** The stored layout of just the panels open here, each open one missing from it placed as `open` would. */
export function reconcile(layout: BenchLayout, panels: string[], width: number, mins: Record<string, number>): BenchLayout {
  const kept = normalize(layout, new Set(panels))
  return panels.filter((id) => !kept.columns.flat().includes(id)).reduce((next, id) => open(next, id, width, mins), kept)
}

export const same = (a: BenchLayout, b: BenchLayout) => JSON.stringify(a) === JSON.stringify(b)
