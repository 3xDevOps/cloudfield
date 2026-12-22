/**
 * Where a station line's words give way to marks, so each line of New session's stations stays one line in a column
 * down to about 180px. A fold is in em of the line's own text (`@container/line`), so a larger text size folds sooner,
 * and a touch screen's wider segments fold the mode line sooner.
 *
 * The mode line lets go of the login's name, leaving its key, then of the chosen mode's name, leaving the icons. The
 * model line lets go of the effort's name, leaving its drawing. The Guardrails line lets go of the word Limits, then of
 * the word Subsessions, which the line's own icon names. The branch name line lets go of the words of Add repos.
 */
export const stationFold = {
  login: '@max-[22.75em]/line:sr-only coarse:@max-[25.75em]/line:sr-only',
  mode: '@max-[15.75em]/line:sr-only coarse:@max-[19.75em]/line:sr-only',
  effort: '@max-[17.75em]/line:sr-only',
  limits: '@max-[20.75em]/line:sr-only',
  subsessions: '@max-[17.5em]/line:sr-only',
  repos: '@max-[16.75em]/line:sr-only',
}
