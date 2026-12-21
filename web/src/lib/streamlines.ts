// Streamlines of a current flowing down past an elliptic stone (the message
// box), leaning off vertical, with two unequal eddies in its wake. Field units
// are pixels around a 680px-wide box at the origin; y points down. Each line is
// a level of the stream function, traced from where it enters the field and
// held on its level, so lines never cross and keep their spacing.

/** The stone's half-axes: the calm centre a 680 by 136px box sits in. */
export const stone = { a: 420, b: 140 }
/** Half the field's extent. */
export const reach = { x: 1200, y: 760 }
/** The box width the field is drawn for. */
export const boxWidth = 680
const spacing = 15
const step = 6
const tilt = 0.22
const coreShare = 0.4
/** Behind the stone in the circle plane: [downstream, across (signed), strength]; unequal, so the wake never reads as a face. */
const eddies: [number, number, number][] = [[1.08, -0.56, -0.9], [1.24, 0.44, -1.2]]

type C = [number, number]
const mul = (a: C, b: C): C => [a[0] * b[0] - a[1] * b[1], a[0] * b[1] + a[1] * b[0]]
const div = (a: C, b: C): C => {
  const d = b[0] * b[0] + b[1] * b[1]
  return [(a[0] * b[0] + a[1] * b[1]) / d, (a[1] * b[0] - a[0] * b[1]) / d]
}
const sqrt = ([x, y]: C): C => {
  const r = Math.hypot(x, y)
  return [Math.sqrt((r + x) / 2), Math.sign(y || 1) * Math.sqrt(Math.max(0, (r - x) / 2))]
}

const R = (stone.a + stone.b) / 2
const C2 = (R * (stone.a - stone.b)) / 2
const ca = Math.cos(Math.PI / 2 - tilt)
const sa = Math.sin(Math.PI / 2 - tilt)
const core = coreShare * R
const vortices = eddies.map(([down, across, strength]) => {
  const z: C = [ca * down * R - across * sa * R, sa * down * R + across * ca * R]
  return { z, image: div([R * R, 0], [z[0], -z[1]]), g: Math.sign(across) * strength * R }
})
// A vortex with a solid core, so an eddy is a few wide loops rather than a tight spiral.
const lnCore = (r: number) => (r >= core ? Math.log(r) : Math.log(core) + (r * r) / (core * core) / 2 - 0.5)

/** The point of the circle plane the ellipse plane's (x, y) maps to. */
function toCircle(x: number, y: number): C {
  const s = sqrt([x * x - y * y - 4 * C2, 2 * x * y])
  const a: C = [(x + s[0]) / 2, (y + s[1]) / 2]
  const b: C = [(x - s[0]) / 2, (y - s[1]) / 2]
  return Math.hypot(a[0], a[1]) >= Math.hypot(b[0], b[1]) ? a : b
}

/** The stream function; NaN inside the stone. */
export function psiAt(x: number, y: number): number {
  const q = toCircle(x, y)
  const r2 = q[0] * q[0] + q[1] * q[1]
  if (r2 < R * R * 1.0005) return NaN
  let psi = q[1] * ca - q[0] * sa + ((q[0] * sa - q[1] * ca) * R * R) / r2
  for (const v of vortices) psi -= (v.g / (2 * Math.PI)) * (lnCore(Math.hypot(q[0] - v.z[0], q[1] - v.z[1])) - Math.log(Math.hypot(q[0] - v.image[0], q[1] - v.image[1])))
  return psi
}

/** The flow's velocity, about 1 far from the stone. */
export function velocityAt(x: number, y: number): C {
  const q = toCircle(x, y)
  const q2 = mul(q, q)
  const t = div(mul([ca, sa], [R * R, 0]), q2)
  let w: C = [ca - t[0], -sa - t[1]]
  for (const v of vortices) {
    const d: C = [q[0] - v.z[0], q[1] - v.z[1]]
    const near: C = Math.hypot(d[0], d[1]) >= core ? div([1, 0], d) : [d[0] / (core * core), -d[1] / (core * core)]
    const far = div([1, 0], [q[0] - v.image[0], q[1] - v.image[1]])
    const m = mul([0, -v.g / (2 * Math.PI)], [near[0] - far[0], near[1] - far[1]])
    w = [w[0] + m[0], w[1] + m[1]]
  }
  const k = div([C2, 0], q2)
  const u = div(w, [1 - k[0], -k[1]])
  return [u[0], -u[1]]
}

export interface Streamline {
  /** x, y pairs in field units, upstream first. */
  points: Float32Array
  /** The flow's travel time to each point from the line's start, in field units at far-field speed. */
  times: Float32Array
  /** 0, 1 or 2, from heaviest to lightest, so some lines read as heavier currents. */
  weight: number
  /** Every other line, which a narrow field leaves out to keep its spacing. */
  odd: boolean
}

/** The levels that enter the field, each with the point on its upstream edge where it does. */
export function seeds(): { level: number; k: number; x: number; y: number }[] {
  // The inflow edges, walked so the stream function falls: the left edge upward, then the top edge rightward.
  const path: C[] = []
  for (let y = reach.y; y > -reach.y; y -= 2) path.push([-reach.x, y])
  for (let x = -reach.x; x <= reach.x; x += 2) path.push([x, -reach.y])
  const out: { level: number; k: number; x: number; y: number }[] = []
  for (let n = 1; n < path.length; n++) {
    const [ax, ay] = path[n - 1]!
    const [bx, by] = path[n]!
    const pa = psiAt(ax, ay)
    const pb = psiAt(bx, by)
    for (let k = Math.ceil((pb - spacing / 2) / spacing); k * spacing + spacing / 2 <= pa; k++) {
      const level = k * spacing + spacing / 2
      if (level > pa || level <= pb) continue
      const f = (pa - level) / (pa - pb)
      out.push({ level, k, x: ax + (bx - ax) * f, y: ay + (by - ay) * f })
    }
  }
  return out
}

const smooth = (e0: number, e1: number, x: number) => {
  const t = Math.max(0, Math.min(1, (x - e0) / (e1 - e0)))
  return t * t * (3 - 2 * t)
}
const inside = (x: number, y: number) => Math.abs(x) <= reach.x && Math.abs(y) <= reach.y

/** Keeps the points of `xs`, `ys` from `from` to `to` that a line within `eps` of the rest needs. */
function simplify(xs: number[], ys: number[], from: number, to: number, keep: Uint8Array, eps: number) {
  keep[from] = keep[to] = 1
  const stack: [number, number][] = [[from, to]]
  while (stack.length) {
    const [s, e] = stack.pop()!
    const dx = xs[e]! - xs[s]!
    const dy = ys[e]! - ys[s]!
    const len = Math.hypot(dx, dy) || 1
    let best = -1
    let at = -1
    for (let k = s + 1; k < e; k++) {
      const d = Math.abs((xs[k]! - xs[s]!) * dy - (ys[k]! - ys[s]!) * dx) / len
      if (d > best) {
        best = d
        at = k
      }
    }
    if (best > eps) {
      keep[at] = 1
      stack.push([s, at], [at, e])
    }
  }
}

/** One streamline from its seed downstream to where it leaves the field, or null when it is too short to draw. */
export function traceLine(seed: { level: number; k: number; x: number; y: number }): Streamline | null {
  const xs = [seed.x]
  const ys = [seed.y]
  const ts = [0]
  let [x, y] = [seed.x, seed.y]
  for (let n = 0; n < 4000; n++) {
    const [vx, vy] = velocityAt(x, y)
    const speed = Math.hypot(vx, vy)
    if (!(speed > 1e-3)) break
    let nx = x + (vx / speed) * step
    let ny = y + (vy / speed) * step
    // Back onto the line's level, across the flow.
    const off = seed.level - psiAt(nx, ny)
    if (Number.isNaN(off)) break
    nx += (off * -vy) / (speed * speed)
    ny += (off * vx) / (speed * speed)
    xs.push(nx)
    ys.push(ny)
    ts.push(ts.at(-1)! + step / speed)
    x = nx
    y = ny
    if (!inside(x, y)) break
  }
  // The line that meets the stone head on stalls against it: it would draw the stone's outline.
  if (xs.length < 8 || inside(x, y)) return null
  // A slow meander far from the stone, so the lines never read as ruled.
  for (let n = 0; n < xs.length; n++) {
    const w = smooth(1.15, 2.6, Math.hypot(xs[n]! / stone.a, ys[n]! / stone.b))
    xs[n] = xs[n]! + w * (9 * Math.sin(ys[n]! / 230 + 0.6) + 4 * Math.sin(ys[n]! / 97 + 2.1 + xs[n]! / 400))
  }
  const keep = new Uint8Array(xs.length)
  simplify(xs, ys, 0, xs.length - 1, keep, 0.35)
  const kept = [...keep.keys()].filter((n) => keep[n])
  const points = new Float32Array(kept.length * 2)
  const times = new Float32Array(kept.length)
  kept.forEach((n, i) => {
    points[i * 2] = xs[n]!
    points[i * 2 + 1] = ys[n]!
    times[i] = ts[n]!
  })
  const weight = 0.5 + 0.5 * Math.sin(seed.level / 61 + 1.3) * Math.sin(seed.level / 23 + 0.4)
  return { points, times, weight: weight > 0.62 ? 0 : weight > 0.32 ? 1 : 2, odd: seed.k % 2 !== 0 }
}

/** Every streamline at once, for a check; the dashboard uses `streamlines()`. */
export function traceField(): Streamline[] {
  return seeds().flatMap((seed) => traceLine(seed) ?? [])
}

let field: Promise<Streamline[]> | null = null

/**
 * The field, traced once per window and shared by every view that draws it.
 * The work yields to the page every few milliseconds, so it never holds up a
 * frame.
 */
export function streamlines(): Promise<Streamline[]> {
  field ??= (async () => {
    const lines: Streamline[] = []
    const all = seeds()
    let slice = performance.now()
    for (let n = 0; n < all.length; n++) {
      const line = traceLine(all[n]!)
      if (line) lines.push(line)
      if (performance.now() - slice > 4) {
        await new Promise((resolve) => setTimeout(resolve))
        slice = performance.now()
      }
    }
    return lines
  })()
  return field
}
