import { squarify, squarifyFolding } from '@/routes/insights/system/map/layout'
import { amountText, mapParts, mapView, partName, reasonText, shareText, stateText, summaryText } from '@/routes/insights/system/map/model'
import { resourceMap, resourceMapSession } from '@/test/fixtures'

const gib = 1024 ** 3

describe('squarify', () => {
  it('gives each item an area in proportion to its value and fills the box', () => {
    const placed = squarify([6, 6, 6, 4, 3, 2, 1, 5].map((value) => ({ item: value, value })), { x: 0, y: 0, w: 660, h: 300 })
    const scale = (660 * 300) / 33

    expect(placed).toHaveLength(8)
    for (const { item, rect } of placed) {
      expect(rect.w * rect.h).toBeCloseTo(item * scale, 6)
      expect(rect.x).toBeGreaterThanOrEqual(-1e-9)
      expect(rect.y).toBeGreaterThanOrEqual(-1e-9)
      expect(rect.x + rect.w).toBeLessThanOrEqual(660 + 1e-6)
      expect(rect.y + rect.h).toBeLessThanOrEqual(300 + 1e-6)
      expect(Math.max(rect.w / rect.h, rect.h / rect.w)).toBeLessThan(4)
    }
    for (const [i, a] of placed.entries()) {
      for (const b of placed.slice(i + 1)) {
        const apart = a.rect.x + a.rect.w <= b.rect.x + 1e-6 || b.rect.x + b.rect.w <= a.rect.x + 1e-6 || a.rect.y + a.rect.h <= b.rect.y + 1e-6 || b.rect.y + b.rect.h <= a.rect.y + 1e-6
        expect(apart).toBe(true)
      }
    }
  })

  it('draws no tile for an item with no value, and none in a box with no size', () => {
    expect(squarify([{ item: 'a', value: 0 }, { item: 'b', value: 2 }], { x: 0, y: 0, w: 100, h: 50 })).toEqual([{ item: 'b', rect: { x: 0, y: 0, w: 100, h: 50 } }])
    expect(squarify([{ item: 'a', value: 1 }], { x: 0, y: 0, w: 0, h: 50 })).toEqual([])
  })
})

describe('squarifyFolding', () => {
  const box = { x: 0, y: 0, w: 600, h: 300 }
  const fold = (values: number[]) => squarifyFolding(values.map((value) => ({ item: value, value })), box, 28)

  it('keeps every tile when all are large enough to press', () => {
    const { placed, folded, foldedRect } = fold([3, 2, 1])
    expect(placed.map((p) => p.item)).toEqual([3, 2, 1])
    expect([folded, foldedRect]).toEqual([[], undefined])
  })

  it('moves only the smallest items into one shared tile that can itself be pressed', () => {
    const { placed, folded, foldedRect } = fold([1000, 0.1, 500, 0, 0.2])
    expect(placed.map((p) => p.item)).toEqual([1000, 500])
    expect(folded).toEqual([0.2, 0.1, 0])
    for (const rect of [...placed.map((p) => p.rect), foldedRect!]) expect(Math.min(rect.w, rect.h)).toBeGreaterThanOrEqual(28)
  })

  it('still draws tiles when many items of one size could not all be pressed', () => {
    const { placed, folded, foldedRect } = fold(Array(2000).fill(1))
    expect(placed.length).toBeGreaterThan(100)
    expect(placed.length + folded.length).toBe(2000)
    expect(foldedRect).toEqual({ x: 450, y: 0, w: 150, h: 300 })
    for (const { rect } of placed) expect(Math.min(rect.w, rect.h)).toBeGreaterThanOrEqual(28)
  })
})

describe('mapView', () => {
  it('keeps only selections with a run ID when a fresh snapshot reorders hidden and spare VMs', () => {
    const vm = { cpu: {}, disk: {}, memory: { value: gib } }
    const hidden = { ...vm, kind: 'hidden' as const }
    const spare = { ...vm, kind: 'spare' as const }
    const sessions = [
      resourceMapSession(),
      { ...hidden, owner_id: 'bob' },
      spare,
      { ...spare, memory: { value: 2 * gib } },
      hidden,
      resourceMapSession({ run_id: 'run_2' }),
    ]
    const snapshot = resourceMap({ sessions })
    const before = mapView(snapshot, 'memory')
    const after = mapView({ ...snapshot, at_ms: snapshot.at_ms + snapshot.interval_ms, sessions: [...sessions].reverse() }, 'memory')

    const keys = after.drawn.map((entry) => entry.key)
    for (const entry of before.drawn) {
      expect(keys.includes(entry.key)).toBe(!!entry.session.run_id)
    }
  })

  it('sizes a partial map by measured use and leaves out zero and missing readings', () => {
    const view = mapView(resourceMap(), 'cpu')

    expect(view.box).toBe(8.25)
    expect(view.free).toBeUndefined()
    expect(view.over).toBe(false)
    expect(view.drawn.map((e) => e.amount.value)).toEqual([2.5, 2.5, 2.5, 0.5, 0.25])
    expect(view.idle.map((e) => e.session.run_id)).toEqual(['run_4'])
    expect(view.missing.map((e) => e.session.kind)).toEqual(['hidden'])
    expect(summaryText(view, 'cpu')).toBe('At least 8.25 of 10 cores used. Shares show measured use only.')
  })

  it('shows only measured use when team capacity is unknown', () => {
    const view = mapView(resourceMap({ memory: { used: 28 * gib } }), 'memory')

    expect(view.box).toBe(28 * gib)
    expect(summaryText(view, 'memory')).toBe('28.0 GB held.')
    expect(summaryText(mapView(resourceMap({ cpu: { used: 8.25, unavailable: 1 } }), 'cpu'), 'cpu')).toBe('At least 8.25 cores used.')
    expect(summaryText(mapView(resourceMap({ disk: { used: 82 * gib, unavailable: 1 } }), 'disk'), 'disk')).toBe('At least 82.0 GB used.')
  })

  it('sizes the box by the use when it is over the limit', () => {
    const view = mapView(resourceMap({ disk: { limit: 80 * gib, used: 82 * gib, free: 0 } }), 'disk')

    expect(view.over).toBe(true)
    expect(view.box).toBe(82 * gib)
    expect(summaryText(view, 'disk')).toBe('82.0 GB used, over the limit of 80.0 GB.')
  })
})

describe('map words', () => {
  it('splits a session only when every part has a reading', () => {
    const whole = resourceMapSession()
    expect(mapParts(whole, 'memory').map((p) => p.value / gib)).toEqual([2, 1, 1.5, 1.5])

    const partial = resourceMapSession({ parts: [{ ...whole.parts![0]!, cpu: { unavailable: 'not_measured' } }, whole.parts![3]!] })
    expect(mapParts(partial, 'cpu')).toEqual([])
    expect(mapParts(partial, 'memory')).toHaveLength(2)
  })

  it('names a part, a state and a missing reading', () => {
    expect(partName({ kind: 'helper', cpu: {}, memory: {}, disk: {} })).toBe('A subsession you cannot open')
    expect(partName({ kind: 'parent', cpu: {}, memory: {}, disk: {} })).toBe('Agent')
    expect(partName({ kind: 'shared', cpu: {}, memory: {}, disk: {} })).toBe('Shared in the VM')
    expect(stateText(resourceMapSession({ state: 'paused', frozen: true }))).toBe('Asleep in memory · Frozen')
    expect(stateText(resourceMapSession({ state: 'stopped' }))).toBe('Asleep on disk')
    expect(stateText(resourceMapSession({ held: true }))).toBe('Held back')
    expect(reasonText({ unavailable: 'no_reading' })).toBe('This server does not measure it')
    expect(reasonText({ unavailable: 'read_failed' })).toBe('The last reading failed')
    expect(amountText('cpu', 0.5)).toBe('0.50 cores')
    expect(amountText('cpu', 0)).toBe('0 cores')
    expect(amountText('memory', 0)).toBe('0 GB')
    expect(amountText('disk', 168 * gib)).toBe('168.0 GB')
    expect(shareText(0, 10)).toBe('0%')
    expect(shareText(6, 33)).toBe('18.2%')
  })
})
