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
