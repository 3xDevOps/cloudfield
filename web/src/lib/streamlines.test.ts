import { stone, traceField } from '@/lib/streamlines'

const lines = traceField()

/** Where the lines cross the row at `y`, left to right, and the gaps between them. */
function gapsAt(y: number): number[] {
  const xs: number[] = []
  for (const { points } of lines) {
    for (let n = 2; n < points.length; n += 2) {
      const [y0, y1] = [points[n - 1]!, points[n + 1]!]
      if (y0 !== y1 && (y0 - y) * (y1 - y) <= 0) xs.push(points[n - 2]! + ((points[n]! - points[n - 2]!) * (y - y0)) / (y1 - y0))
    }
  }
  xs.sort((a, b) => a - b)
  return xs.slice(1).map((x, n) => x - xs[n]!).sort((a, b) => a - b)
}

describe('the streamline field', () => {
  it('draws a full current of lines', () => {
    expect(lines.length).toBeGreaterThan(150)
    expect(lines.length).toBeLessThan(185)
  })

  it('parts around the stone and never enters it', () => {
    for (const { points } of lines) {
      for (let n = 0; n < points.length; n += 2) expect((points[n]! / stone.a) ** 2 + (points[n + 1]! / stone.b) ** 2).toBeGreaterThan(1)
    }
  })

  it('keeps its spacing far from the stone, and no two lines touch beside it', () => {
    for (const y of [-700, -400, 500, 700]) {
      const gaps = gapsAt(y)
      expect(gaps[0]).toBeGreaterThan(12)
      expect(gaps[gaps.length >> 1]).toBeGreaterThan(13)
      expect(gaps[gaps.length >> 1]).toBeLessThan(17)
    }
    expect(gapsAt(0)[0]).toBeGreaterThan(3)
  })

  it('runs every line downstream, in three phases', () => {
    const phases = new Set<number>()
    for (const line of lines) {
      const { points } = line
      expect(points.at(-1)! > points[1]! || points.at(-2)! > points[0]!).toBe(true)
      expect(line.phases.length).toBe(points.length / 2)
      for (const phase of line.phases) phases.add(phase)
    }
    expect([...phases].sort()).toEqual([0, 1, 2])
  })
})
