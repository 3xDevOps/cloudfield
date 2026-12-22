import { railFit } from '@/components/launch/rail-fit'

// As measured in Chromium: 29px logo segments, 35px of padding, logo and gap before a name, "Claude Code" 73.31px at
// the segment's type and "Codex" 37px, and 42px of track padding, gap and More beside the segments.
const parts = { logo: 29, chrome: 35, longest: 73.3125, others: 5 }
const frame = 42

for (const [chosen, own] of [['the longest name', 73.3125], ['a short name', 37]] as const) {
  it(`draws ${chosen} and the logos that fit at every width from 150px to 400px, and the same again once drawn`, () => {
    for (let box = 150; box <= 400; box += 0.25) {
      const widths = { ...parts, own, space: box - frame }
      const fit = railFit(widths)
      // The widths it reads after drawing are the same, since none of them is the rail's own.
      expect(railFit(widths), `${box}px`).toEqual(fit)
      const segment = (name: number) => (name ? parts.chrome + name : parts.logo)
      const drawn = segment(fit.name) + fit.beside * parts.logo
      expect(drawn, `${box}px`).toBeLessThanOrEqual(widths.space)
      if (fit.beside < parts.others) expect(drawn + parts.logo, `${box}px`).toBeGreaterThan(widths.space)
      if (fit.name !== parts.longest) expect(segment(parts.longest) + parts.logo, `${box}px`).toBeGreaterThan(widths.space)
      if (!fit.name) expect(segment(own), `${box}px`).toBeGreaterThan(widths.space)
    }
  })
}

it('fits every logo it has room for when no agent is chosen', () => {
  expect(railFit({ ...parts, own: 0, space: 100 })).toEqual({ beside: 3, name: 0 })
})

it('keeps the longest name with no other agent while it fits', () => {
  expect(railFit({ ...parts, own: 37, others: 0, space: 110 })).toEqual({ beside: 0, name: parts.longest })
  expect(railFit({ ...parts, own: 37, others: 0, space: 100 })).toEqual({ beside: 0, name: 37 })
})
