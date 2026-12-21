import { sendFold, shelfFold, toolFold } from '@/routes/run/composer-fold'

/** The width under which a class list's query applies, for a mouse or for a touch screen. */
function under(classes: string, coarse = false): number {
  const query = classes.split(' ').find((name) => name.startsWith(coarse ? 'coarse:@max-[' : '@max-['))
  return Number(/@max-\[([\d.]+)r?em\]/.exec(query ?? '')?.[1])
}

const widestFirst = (widths: number[]) => [...new Set(widths)].sort((a, b) => b - a)

describe('the composer folds', () => {
  it.each([false, true])('its tools one at a time: the mode, the effort, the context percentage, the model (touch: %s)', (coarse) => {
    const order = [toolFold.mode, toolFold.effort, toolFold.percent, toolFold.model].map((classes) => under(classes, coarse))
    expect(order).toEqual(widestFirst(order))
  })

  it('a touch screen\'s wider tools sooner than a mouse\'s', () => {
    for (const classes of [toolFold.mode, toolFold.effort, toolFold.percent, toolFold.model, toolFold.modelGone, toolFold.modeGone]) {
      expect(under(classes, true)).toBeGreaterThan(under(classes))
    }
  })

  it('lets go of the model and the context window before the mode when not even the icons fit', () => {
    for (const coarse of [false, true]) expect(under(toolFold.modelGone, coarse)).toBeGreaterThan(under(toolFold.modeGone, coarse))
  })

  it('the send slot last: the word Queue, the keycap, then the button\'s word', () => {
    const order = [sendFold.queue, sendFold.keycap, sendFold.word].map((classes) => under(classes))
    expect(order).toEqual(widestFirst(order))
    expect(sendFold.capped).toContain(`@max-[${under(sendFold.keycap)}em]/composer:pr-`)
    expect(sendFold.capped).toContain(`@max-[${under(sendFold.word)}em]/composer:px-`)
    expect(sendFold.bare).toContain(`@max-[${under(sendFold.word)}em]/composer:px-`)
  })

  it('the shelf: the to-do in hand, the words, the chevrons and changed lines, then Interrupt\'s word', () => {
    const order = [shelfFold.entry, shelfFold.words, shelfFold.detail, shelfFold.stop].map((classes) => under(classes))
    expect(order).toEqual(widestFirst(order))
    expect(shelfFold.count, 'the count stands in exactly where the words go').toBe(shelfFold.words.replace(':hidden', ':inline'))
  })
})
