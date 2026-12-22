/**
 * Where a station line's words give way to marks, so each line of New session's stations stays one line in a column
 * down to about 180px. A fold is in em of the line's own text (`@container/line`), so a larger text size folds sooner,
 * and a touch screen's wider segments fold the mode line sooner.
 *
 * The mode line lets go of the login's name, leaving its key, then of the chosen mode's name, leaving the icons; while
 * Set up follows the switch, both go about Set up's width sooner (the login sees it as a `data-set-up` sibling before
 * it). The model line lets go of the effort's name, leaving its drawing. The Guardrails line lets go of the word
 * Subsessions, which the line's icon and tooltip name, and only on the narrowest lines of the word Limits; on a touch
 * screen, where no tooltip opens, Limits goes first, since its popover names it. Set limits fold sooner than the word,
 * their summary being longer. The branch name line lets go of the words of Add repos.
 */
export const stationFold = {
  login: '@max-[22.75em]/line:sr-only coarse:@max-[25.75em]/line:sr-only in-[[data-set-up]~*]:@max-[26em]/line:sr-only in-[[data-set-up]~*]:coarse:@max-[28.75em]/line:sr-only',
  mode: '@max-[15.75em]/line:sr-only coarse:@max-[19.75em]/line:sr-only',
  modeSetUp: '@max-[19em]/line:sr-only coarse:@max-[23em]/line:sr-only',
  effort: '@max-[17.75em]/line:sr-only',
  limits: '@max-[14em]/line:sr-only coarse:@max-[20.75em]/line:sr-only',
  limitsSet: '@max-[20.75em]/line:sr-only',
  subsessions: 'not-coarse:@max-[20.75em]/line:sr-only @max-[17.5em]/line:sr-only',
  repos: '@max-[16.75em]/line:sr-only',
}
