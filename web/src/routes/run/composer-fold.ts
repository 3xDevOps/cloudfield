/**
 * Where the composer's words give way to their icons, so each row stays one line. A fold is in em of the box's own
 * text, so a larger text size folds sooner; what is left once every word is gone is icons, measured in rem.
 *
 * `toolFold` reads the room the tools have (`@container/tools`: the row less Dictate and the send slot) and folds in
 * this order: the mode's name, the effort, the context percentage, the model's name. A touch screen's controls are
 * wider, so each fold comes sooner there. A row with no room for the icons alone lets go of the model and the context
 * window, then the mode, until it has: only a recording on a phone takes that much.
 */
export const toolFold = {
  mode: '@max-[36em]/tools:hidden coarse:@max-[39.5em]/tools:hidden',
  effort: '@max-[24.75em]/tools:hidden coarse:@max-[28.5em]/tools:hidden',
  percent: '@max-[21.5em]/tools:hidden coarse:@max-[25.25em]/tools:hidden',
  model: '@max-[18.75em]/tools:hidden coarse:@max-[22.75em]/tools:hidden',
  modelGone: '@max-[9.75rem]/tools:hidden coarse:@max-[11.75rem]/tools:hidden',
  modeGone: '@max-[5.875rem]/tools:hidden coarse:@max-[7rem]/tools:hidden',
}

/**
 * The send slot folds last, by the box's own width: the word Queue, the Enter keycap, then the button's word. A
 * button that ends in its keycap sits closer to its edge (`capped`); its padding evens out as the cap, then the
 * word, fold.
 */
export const sendFold = {
  queue: '@max-[38.5em]/composer:hidden',
  keycap: '@max-[28.5em]/composer:hidden',
  word: '@max-[25em]/composer:hidden coarse:@max-[29em]/composer:hidden',
  capped: 'gap-1.5 pr-1.25 @max-[28.5em]/composer:pr-2.25 @max-[25em]/composer:px-2 coarse:px-2.75',
  bare: '@max-[25em]/composer:px-2 coarse:px-2.75',
}

/** An icon control of the tools row: 30px, or a touch screen's 44px, which narrows to 36px in a box under 30em. */
export const toolSquare = 'size-7.5 coarse:@max-[30em]/composer:w-9'

/** The tools keep the room of two `toolSquare`s, so a long word in the send slot shortens instead of covering them. */
export const toolsFloor = 'min-w-15.5 coarse:min-w-22.5 coarse:@max-[30em]/composer:min-w-18.5'

/**
 * The shelf's items fold by the box's width: the to-do in hand, then the words (To-dos, the subagents' summary,
 * files), then the chevrons and the changed lines, and last the word on Interrupt.
 */
export const shelfFold = {
  entry: '@max-[46em]/composer:hidden',
  words: '@max-[43em]/composer:hidden',
  count: '@max-[43em]/composer:inline',
  detail: '@max-[34em]/composer:hidden',
  stop: '@max-[23em]/composer:hidden',
}

/**
 * A sleeping session's state in the shelf: what stopped, the time, then the word. Beside to-dos or subagents, which
 * stand before it, each gives way sooner.
 */
export const sleepFold = {
  detail: '@max-[43em]/composer:hidden [[data-slot=plan-bar]~*_&]:hidden [[data-slot=agents-bar]~*_&]:hidden',
  time: '@max-[34em]/composer:hidden [[data-slot=plan-bar]~*_&]:@max-[50em]/composer:hidden [[data-slot=agents-bar]~*_&]:@max-[50em]/composer:hidden',
  word: '@max-[23em]/composer:hidden [[data-slot=plan-bar]~*_&]:@max-[30em]/composer:hidden [[data-slot=agents-bar]~*_&]:@max-[30em]/composer:hidden coarse:[[data-slot=plan-bar]~*_&]:@max-[39em]/composer:hidden coarse:[[data-slot=agents-bar]~*_&]:@max-[39em]/composer:hidden',
}
