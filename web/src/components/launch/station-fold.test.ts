import { stationFold } from '@/components/launch/station-fold'

// The width, in em of the line's text, below which a fold hides its words for this pointer and line.
function foldsBelow(fold: string, { coarse = false, setUp = false } = {}): number {
  return Math.max(0, ...fold.split(' ').map((rule) => {
    const [, needsSetUp, pointer, width] = rule.match(/^(in-\[\[data-set-up\]~\*\]:)?(coarse:|not-coarse:)?@max-\[([\d.]+)em\]\/line:sr-only$/)!
    const applies = (!needsSetUp || setUp) && (!pointer || (pointer === 'coarse:') === coarse)
    return applies ? Number(width) : 0
  }))
}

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
