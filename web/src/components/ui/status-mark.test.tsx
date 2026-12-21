import { readFileSync } from 'node:fs'
import path from 'node:path'
import { fileURLToPath } from 'node:url'
import { act, render, screen } from '@testing-library/react'
import { Spinner } from '@/components/ui/spinner'
import { type MarkSize, StatusMark } from '@/components/ui/status-dot'

const motion = readFileSync(path.join(path.dirname(fileURLToPath(import.meta.url)), '../../motion.css'), 'utf8')
const slots = ['translate(0%, 0%)', 'translate(100%, 0%)', 'translate(100%, 100%)', 'translate(0%, 100%)']
const levels = ['var(--mark-tile-dim)', 'var(--mark-tile-mid)', '1']

/** A keyframes rule's stops, by offset in percent, for one property. */
function stops(name: string, property: string): [number, string][] {
  const body = motion.match(new RegExp(`@keyframes ${name} \\{([\\s\\S]*?)\\n  \\}`))![1]
  return [...body.matchAll(/([\d.%,\s]+)\{\s*([\w-]+):\s*([^;]+);/g)]
    .filter(([, , prop]) => prop === property)
    .flatMap(([, offsets, , value]) => offsets.split(',').map((offset): [number, string] => [Number(offset.trim().replace('%', '')), value.trim()]))
    .sort(([a], [b]) => a - b)
}

/** The value a loop shows at rest, `steps` into it: the last stop at or before that point. */
function at(rule: [number, string][], steps: number, length: number): string {
  const offset = ((steps % length) / length) * 100
  return rule.filter(([stop]) => stop <= offset + 0.001).at(-1)![1]
}

const slotOf = (transform: string) => slots.indexOf(transform === 'none' ? slots[0] : transform.replace(/\b0\b(?!%)/g, '0%'))

const tilesOf = (root: Element) => [...root.querySelectorAll<SVGSVGElement>('[data-slot] > span > svg:not(.opacity-track)')]

test('the working tiles are one loop replayed from motion.css: each step one tile slides into the empty slot beside it, and the loop closes', () => {
  const lags = tilesOf(render(<StatusMark tone="working" />).container).map((tile) => Number(tile.style.animationDelay.match(/\* -(\d+)\)$/)![1]))
  expect(motion).toContain('mark-slide calc(var(--duration-mark-slide) * 12)')
  const [slide, shade] = [stops('mark-slide', 'transform'), stops('mark-slide', 'opacity')]
  const frame = (step: number) => lags.map((lag) => ({ slot: slotOf(at(slide, step + lag, 12)), level: levels.indexOf(at(shade, step + lag, 12)) }))
  for (let step = 0; step < 12; step++) {
    const [now, next] = [frame(step), frame(step + 1)]
    const gap = [0, 1, 2, 3].find((slot) => !now.some((tile) => tile.slot === slot))!
    expect(now.map((tile) => tile.slot).sort()).toEqual([0, 1, 2, 3].filter((slot) => slot !== gap))
    // Clockwise from the gap the tiles brighten: the newest sits just behind the gap.
    expect([1, 2, 3].map((ahead) => now.find((tile) => tile.slot === (gap + ahead) % 4)!.level)).toEqual([0, 1, 2])
    const moved = now.flatMap((tile, index) => (tile.slot === next[index].slot ? [] : [index]))
    expect(moved).toHaveLength(1)
    expect([now[moved[0]].slot, next[moved[0]].slot]).toEqual([(gap + 1) % 4, gap])
    expect(next[moved[0]].level).toBe(2)
  }
  expect(frame(12)).toEqual(frame(0))
})

test('at rest, still and under reduced motion the tiles show the frame the loop starts on', () => {
  const { container } = render(
    <>
      <StatusMark tone="working" />
      <StatusMark tone="working" still />
      <StatusMark tone="neutral" mark="slide" />
    </>,
  )
  const marks = [...container.querySelectorAll<HTMLElement>('[data-slot="status-mark"]')]
  const [slide, shade] = [stops('mark-slide', 'transform'), stops('mark-slide', 'opacity')]
  for (const [index, mark] of marks.entries()) {
    const tiles = tilesOf(mark.parentElement!).filter((tile) => mark.contains(tile))
    expect(tiles.map((tile) => [slotOf(tile.style.transform), levels.indexOf(tile.style.opacity)])).toEqual([[0, 0], [1, 1], [2, 2]])
    for (const tile of tiles) {
      const lag = Number(tile.style.animationDelay.match(/\* -(\d+)\)$/)![1])
      expect([at(slide, lag, 12), at(shade, lag, 12)].map((value, i) => (i === 0 ? slotOf(value) : levels.indexOf(value)))).toEqual([slotOf(tile.style.transform), levels.indexOf(tile.style.opacity)])
      expect(tile.getAttribute('class')!.includes('motion-safe:animate-mark-slide')).toBe(index === 0)
    }
  }
})

test('a live mark pins its tiles to the start of the document timeline, so marks mounted apart step together', () => {
  const pinned: { startTime: number | null }[] = []
  const tiles = vi.spyOn(Element.prototype, 'getAnimations').mockImplementation(() => {
    const animation = { startTime: null }
    pinned.push(animation)
    return [animation] as unknown as Animation[]
  })
  const { rerender } = render(<StatusMark tone="working" />)
  rerender(<StatusMark tone="working" />)
  expect(pinned.map((animation) => animation.startTime)).toEqual([0])
  expect(tiles).toHaveBeenCalledWith({ subtree: true })
  rerender(<StatusMark tone="working" still />)
  rerender(<StatusMark tone="working" />)
  render(<StatusMark tone="working" still />)
  expect(pinned.map((animation) => animation.startTime)).toEqual([0, 0])
  tiles.mockRestore()
})

test('a live mark mounted under reduced motion pins its tiles when motion is allowed, so it steps with marks mounted later', () => {
  let reduced = true
  const changes = new Set<() => void>()
  const media = vi.spyOn(window, 'matchMedia').mockImplementation(
    (query: string) =>
      ({
        get matches() {
          return reduced && query.includes('prefers-reduced-motion')
        },
        addEventListener: (_: string, change: () => void) => changes.add(change),
        removeEventListener: (_: string, change: () => void) => changes.delete(change),
      }) as unknown as MediaQueryList,
  )
  const pinned: { startTime: number | null }[] = []
  const tiles = vi.spyOn(Element.prototype, 'getAnimations').mockImplementation(() => {
    if (reduced) return []
    const animation = { startTime: null }
    pinned.push(animation)
    return [animation] as unknown as Animation[]
  })
  render(<StatusMark tone="working" />)
  expect(pinned).toEqual([])
  act(() => {
    reduced = false
    for (const change of changes) change()
  })
  expect(pinned.map((animation) => animation.startTime)).toEqual([0])
  media.mockRestore()
  tiles.mockRestore()
})

test.each([
  [12, 'size-3', 0.5],
  [14, 'size-3.5', 0.5],
  [16, 'size-4', 1],
  [20, 'size-5', 1],
] as const)('a %ipx working mark fills a %s box with tiles a quarter of it, each square 1px inside on whole pixels', (size: MarkSize, box, radius) => {
  const { container } = render(<StatusMark tone="working" size={size} />)
  expect(container.querySelector('[data-slot="status-mark"]')!.className).toContain(box)
  const [tray, ...tiles] = container.querySelectorAll('svg')
  const quarter = size / 2
  const rect = (svg: Element) => [...svg.querySelectorAll('rect')].map((r) => ['x', 'y', 'width', 'height', 'rx'].map((key) => Number(r.getAttribute(key))))
  expect(rect(tray)).toEqual([[1, 1], [quarter + 1, 1], [quarter + 1, quarter + 1], [1, quarter + 1]].map(([x, y]) => [x, y, quarter - 2, quarter - 2, radius]))
  expect(tray.getAttribute('class')).toContain('opacity-track')
  for (const tile of tiles) expect(rect(tile)).toEqual([[1, 1, quarter - 2, quarter - 2, radius]])
})

test('the spinner is a turning ring, not the working tiles, at its size in the muted colour, and a status only when it is labelled', () => {
  const { container } = render(
    <>
      <Spinner label="Loading sessions" />
      <Spinner size={20} className="text-current" />
    </>,
  )
  const labelled = screen.getByRole('status', { name: 'Loading sessions' })
  expect(labelled.tagName).toBe('svg')
  expect(labelled.querySelectorAll('circle')).toHaveLength(2)
  for (const name of ['size-3.5', 'text-muted', 'animate-spin', 'motion-reduce:animate-none']) expect(labelled.getAttribute('class')).toContain(name)
  expect(tilesOf(container)).toHaveLength(0)
  const plain = container.querySelectorAll('[data-slot="spinner"]')[1]
  expect(plain.getAttribute('aria-hidden')).toBe('true')
  expect(plain.getAttribute('class')).toContain('size-5')
  expect(plain.getAttribute('class')).not.toContain('text-muted')
})
