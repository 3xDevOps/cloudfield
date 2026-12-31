export interface Rect {
  x: number
  y: number
  w: number
  h: number
}

export interface Placed<T> {
  item: T
  rect: Rect
}

function worst(row: number[], side: number): number {
  const sum = row.reduce((a, b) => a + b, 0)
  const max = Math.max(...row)
  const min = Math.min(...row)
  return Math.max((side * side * max) / (sum * sum), (sum * sum) / (side * side * min))
}

/**
 * The squarified treemap of Bruls, Huizing and van Wijk: each item gets an area in proportion to its value inside rect,
 * laid in rows along the shorter side so tiles stay close to square. An item with no value gets no tile.
 */
export function squarify<T>(items: { item: T; value: number }[], rect: Rect): Placed<T>[] {
  const drawn = items.filter((i) => i.value > 0).sort((a, b) => b.value - a.value)
  const total = drawn.reduce((sum, i) => sum + i.value, 0)
  if (total <= 0 || rect.w <= 0 || rect.h <= 0) return []
  const scale = (rect.w * rect.h) / total
  const out: Placed<T>[] = []
  let { x, y, w, h } = rect
  let from = 0
  while (from < drawn.length) {
    const side = Math.min(w, h)
    const areas = [drawn[from]!.value * scale]
    let to = from + 1
    while (to < drawn.length && worst([...areas, drawn[to]!.value * scale], side) <= worst(areas, side)) {
      areas.push(drawn[to]!.value * scale)
      to++
    }
    const thickness = areas.reduce((a, b) => a + b, 0) / side
    let offset = 0
    areas.forEach((area, i) => {
      const length = area / thickness
      out.push({ item: drawn[from + i]!.item, rect: w >= h ? { x, y: y + offset, w: thickness, h: length } : { x: x + offset, y, w: length, h: thickness } })
      offset += length
    })
    if (w >= h) {
      x += thickness
      w -= thickness
    } else {
      y += thickness
      h -= thickness
    }
    from = to
  }
  return out
}

/**
 * squarify for tiles a person presses: while a tile would be under `min` on a side, the smallest item moves into one
 * shared strip along the end of the box's longer side. The strip keeps its share of the box within bounds: at least
 * twice `min`, so it can be pressed and named, and at most a quarter, so many items of one size still get tiles. The
 * tiles stay in proportion to each other.
 */
export function squarifyFolding<T>(items: { item: T; value: number }[], rect: Rect, min: number): { placed: Placed<T>[]; folded: T[]; foldedRect?: Rect } {
  if (rect.w <= 0 || rect.h <= 0 || items.length === 0) return { placed: [], folded: [] }
  const order = [...items].sort((a, b) => b.value - a.value)
  const total = order.reduce((sum, i) => sum + i.value, 0)
  const { x, y, w, h } = rect
  const long = Math.max(w, h)
  let rest = 0
  for (let count = order.length; count > 0; rest += order[--count]!.value) {
    const strip = count === order.length ? 0 : Math.max(2 * min, Math.min(long / 4, (rest / total) * long))
    // The smallest tile's area alone rules most counts out, without laying them out.
    const area = (order[count - 1]!.value / (total - rest)) * (long - strip) * Math.min(w, h)
    if (!(area >= min * min)) continue
    const placed = squarify(order.slice(0, count), w >= h ? { x, y, w: w - strip, h } : { x, y, w, h: h - strip })
    if (placed.length === count && placed.every((t) => t.rect.w >= min && t.rect.h >= min)) {
      const folded = order.slice(count).map((i) => i.item)
      if (folded.length === 0) return { placed, folded }
      return { placed, folded, foldedRect: w >= h ? { x: x + w - strip, y, w: strip, h } : { x, y: y + h - strip, w, h: strip } }
    }
  }
  return { placed: [], folded: order.map((i) => i.item), foldedRect: rect }
}
