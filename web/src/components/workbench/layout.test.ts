import { describe, expect, it } from 'vitest'
import { CHAT, defaultLayout, even, geometry, MIN_H, normalize, open, place, presets, reconcile, resize, seen, swap, without } from '@/components/workbench/layout'

const mins = { details: 300, changes: 360, files: 260, terminal: 340, browser: 360 }
const known = new Set(Object.keys(mins))
const empty = normalize({ columns: [] }, known)

describe('workbench layout', () => {
  it('opens Browser then Terminal as Browser above Terminal, and a third panel beside them when it fits', () => {
    const two = open(open(empty, 'browser', 1440, mins), 'terminal', 1440, mins)
    expect(two.columns).toEqual([['browser', 'terminal']])
    expect(open(two, 'details', 1440, mins).columns).toEqual([['browser', 'terminal'], ['details']])
    expect(open(two, 'details', 1000, mins).columns).toEqual([['browser', 'terminal', 'details']])
  })

  it('starts Details and Files at 30% of the width and the others at half, and widens for a panel that starts wider', () => {
    expect(open(empty, 'details', 1440, mins).side).toBe(0.3)
    expect(open(empty, 'browser', 1440, mins).side).toBe(0.5)
    expect(open(open(empty, 'details', 1440, mins), 'changes', 1440, mins).side).toBe(0.5)
    expect(open(open(empty, 'browser', 1440, mins), 'files', 1440, mins).side).toBe(0.5)
  })

  it('keeps the chat at its minimum and stacks columns that do not fit beside it', () => {
    const review = normalize(presets.find((item) => item.id === 'review')!.layout, known)
    const wide = geometry(review, 1500, 800, mins, [])
    expect(wide.flat).toBe(false)
    expect(wide.rects[CHAT].w).toBe(1500 - wide.side - 8)
    expect(wide.rects[CHAT].w).toBeGreaterThanOrEqual(380)
    const narrow = geometry(review, 1000, 800, mins, [])
    expect(narrow.flat).toBe(true)
    expect(narrow.cols).toEqual([['changes', 'files']])
    expect(seen(review, narrow).columns).toEqual([['changes', 'files']])
  })

  it('lays the panels over the chat when the chat would fall under its floor, and over all of it but its head below that', () => {
    const one = normalize({ columns: [['browser']], side: 0.5 }, known)
    expect(geometry(one, 640, 600, mins, []).overlay).toBe(true)
    expect(geometry(one, 640, 600, mins, []).covered).toBe(false)
    const covered = geometry(one, 500, 600, mins, [])
    expect(covered.covered).toBe(true)
    expect(covered.rects.browser).toEqual({ x: 0, y: 42, w: 500, h: 558 })
  })

  it('folds the least recently used panels of a column too tall to hold them all', () => {
    const all = normalize({ columns: [['details', 'changes', 'files', 'terminal', 'browser']] }, known)
    const geo = geometry(all, 1440, 700, mins, ['browser', 'details', 'files', 'terminal'])
    expect([...geo.folded]).toEqual(['changes'])
    expect(geo.rects.changes.h).toBe(34)
    for (const id of ['details', 'files', 'terminal', 'browser']) expect(geo.rects[id].h).toBeGreaterThanOrEqual(MIN_H)
  })

  it('resizes within the minimums and splits evenly on double-click', () => {
    const build = normalize(presets.find((item) => item.id === 'build')!.layout, known)
    const geo = geometry(build, 1440, 800, mins, [])
    const row = geo.dividers.find((divider) => divider.kind === 'row')!
    const shrunk = resize(build, geo, row, -2000, 1440, mins)
    expect(geometry(shrunk, 1440, 800, mins, []).rects.browser.h).toBeCloseTo(MIN_H)
    const halves = geometry(even(build, geo, row), 1440, 800, mins, [])
    expect(halves.rects.browser.h).toBeCloseTo(halves.rects.terminal.h)
    const side = geo.dividers.find((divider) => divider.kind === 'side')!
    expect(geometry(resize(build, geo, side, 4000, 1440, mins), 1440, 800, mins, []).side).toBe(geo.least)
    expect(geometry(resize(build, geo, side, -4000, 1440, mins), 1440, 800, mins, []).rects[CHAT].w).toBe(380)
  })

  it('moves a panel to a half of another, up and down, and out', () => {
    const build = normalize({ columns: [['browser', 'terminal']] }, known)
    expect(place(build, 'terminal', 'browser', 'top').columns).toEqual([['terminal', 'browser']])
    expect(place(build, 'terminal', 'browser', 'right').columns).toEqual([['browser'], ['terminal']])
    expect(place(build, 'details', CHAT, 'right').columns).toEqual([['details'], ['browser', 'terminal']])
    expect(swap(build, 'terminal', -1).columns).toEqual([['terminal', 'browser']])
    expect(without(place(build, 'terminal', 'browser', 'right'), 'browser')).toMatchObject({ columns: [['terminal']], split: [0.5] })
  })

  it('keeps the stored places of the open panels and places the others as opening would', () => {
    const stored = normalize({ columns: [['browser'], ['details']], split: [2, 1] }, known)
    expect(reconcile(stored, ['details', 'terminal'], 1440, mins).columns).toEqual([['details', 'terminal']])
    expect(reconcile(defaultLayout, [], 1440, mins).columns).toEqual([])
  })

  it('reads a stored layout safely', () => {
    expect(normalize({ columns: [['browser', 'nope', 'browser'], 'x', []], side: -1, split: ['a'], rows: { browser: 2, nope: 3 } }, known))
      .toEqual({ columns: [['browser']], side: 0.5, split: [1], rows: { browser: 2 } })
    expect(normalize(null, known)).toEqual({ columns: [], side: 0.5, split: [], rows: {} })
  })
})
