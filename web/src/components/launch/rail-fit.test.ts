import { railFit } from '@/components/launch/rail-fit'

// As measured in Chromium: 29px logo segments, 35px of padding, logo and gap before a name, "Claude Code" 73.31px at
// the segment's type and "Codex" 37px, and 42px of track padding, gap and More beside the segments.
const parts = { logo: 29, chrome: 35, longest: 73.3125, others: 5 }
const frame = 42

const segment = (name: number) => (name ? parts.chrome + name : parts.logo)

for (const [chosen, own] of [['the longest name', 73.3125], ['a short name', 37]] as const) {
  it(`gives way with ${chosen} in order at every width from 150px to 400px: the reserve, the logos, then the name`, () => {
    let was = { beside: 0, name: 0 }
    for (let box = 150; box <= 400; box += 0.25) {
      const widths = { ...parts, own, space: box - frame }
      const fit = railFit(widths)
      const drawn = segment(fit.name) + fit.beside * parts.logo
      expect(drawn, `${box}px`).toBeLessThanOrEqual(widths.space)
      expect([0, own, parts.longest], `${box}px`).toContain(fit.name)
      expect(fit.name === parts.longest && fit.beside === parts.others, `${box}px`).toBe(segment(parts.longest) + parts.others * parts.logo <= widths.space)
      expect(fit.name, `${box}px`).toBeGreaterThanOrEqual(segment(own) <= widths.space ? own : 0)
      if (!fit.name) expect(fit.beside, `${box}px`).toBe(0)
      if (fit.name && fit.beside < parts.others) expect(drawn + parts.logo, `${box}px`).toBeGreaterThan(widths.space)
      // Nothing a narrower rail draws is missing from a wider one.
      expect(fit.name, `${box}px`).toBeGreaterThanOrEqual(was.name)
      expect(fit.beside, `${box}px`).toBeGreaterThanOrEqual(was.beside)
      was = fit
    }
  })
}

it('fits every logo it has room for at every width from 150px to 400px when no agent is chosen', () => {
  for (let box = 150; box <= 400; box += 0.25) {
    const space = box - frame
    const fit = railFit({ ...parts, own: 0, space })
    expect(fit.name, `${box}px`).toBe(0)
    expect(fit.beside * parts.logo, `${box}px`).toBeLessThanOrEqual(space)
    if (fit.beside < parts.others) expect((fit.beside + 1) * parts.logo, `${box}px`).toBeGreaterThan(space)
  }
})

it('keeps the longest name with no other agent while it fits', () => {
  expect(railFit({ ...parts, own: 37, others: 0, space: 110 })).toEqual({ beside: 0, name: parts.longest })
  expect(railFit({ ...parts, own: 37, others: 0, space: 100 })).toEqual({ beside: 0, name: 37 })
})
