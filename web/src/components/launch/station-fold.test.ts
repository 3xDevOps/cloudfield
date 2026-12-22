import { stationFold } from '@/components/launch/station-fold'

// The width, in em of the line's text, below which a fold hides its words, or shows its short form, for this pointer and line.
function foldsBelow(fold: string, { coarse = false, setUp = false } = {}): number {
  return Math.max(0, ...fold.split(' ').filter((rule) => rule !== 'hidden').map((rule) => {
    const [, needsSetUp, pointer, width] = rule.match(/^(in-\[\[data-set-up\]~\*\]:)?(coarse:|not-coarse:)?@max-\[([\d.]+)em\]\/line:(sr-only|hidden|inline)$/)!
    const applies = (!needsSetUp || setUp) && (!pointer || (pointer === 'coarse:') === coarse)
    return applies ? Number(width) : 0
  }))
}

// The Guardrails line at the narrowest the stations stand in columns: 180.7px of 13px text, measured in Chromium.
const narrowestColumn = 13.9

it('lets the subsession agents shrink to a count, then go, while Subsessions and Limits keep their words in columns', () => {
  expect(foldsBelow(stationFold.agentLogos)).toBe(foldsBelow(stationFold.agentCount))
  expect(foldsBelow(stationFold.agentLogos)).toBeGreaterThan(foldsBelow(stationFold.agents))
  for (const coarse of [false, true]) {
    for (const words of [stationFold.subsessions, stationFold.limits]) expect(foldsBelow(words, { coarse })).toBeLessThan(narrowestColumn)
  }
})

it('lets the word Subsessions go before Limits where its tooltip names it, and Limits first on a touch screen', () => {
  expect(foldsBelow(stationFold.subsessions)).toBeGreaterThan(foldsBelow(stationFold.limits))
  expect(foldsBelow(stationFold.limits, { coarse: true })).toBeGreaterThan(foldsBelow(stationFold.subsessions, { coarse: true }))
  expect(foldsBelow(stationFold.limitsSet)).toBeGreaterThan(foldsBelow(stationFold.limits))
})

it('folds the mode line by about Set up\'s width sooner while Set up follows the switch', () => {
  for (const coarse of [false, true]) {
    expect(foldsBelow(stationFold.modeSetUp, { coarse }) - foldsBelow(stationFold.mode, { coarse })).toBeGreaterThanOrEqual(3)
    expect(foldsBelow(stationFold.login, { coarse, setUp: true }) - foldsBelow(stationFold.login, { coarse })).toBeGreaterThanOrEqual(3)
  }
})
