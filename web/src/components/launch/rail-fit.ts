/** What the agent rail's parts take. None of them changes with how many agents the rail draws. */
export type RailWidths = {
  /** The segments' room: the rail's box less the track's padding, the gap and More. */
  space: number
  /** A segment with its logo alone. */
  logo: number
  /** A segment with its logo and the gap before a name. */
  chrome: number
  /** The longest agent name and the chosen agent's, each capped as a name is; `own` is 0 when none is chosen. */
  longest: number
  own: number
  /** The agents besides the chosen one. */
  others: number
}

/**
 * What the agent rail draws: how many agents beside the chosen one, and the width of the chosen one's name, 0 for its
 * logo alone. The name keeps the longest name's width while another logo fits beside it, so a new choice never moves
 * More; then it takes its own width; then it gives way to its logo, whose tooltip and accessible name still say it.
 */
export function railFit({ space, logo, chrome, longest, own, others }: RailWidths): { beside: number; name: number } {
  const beside = (chosen: number) => Math.min(others, Math.max(0, Math.floor((space - chosen) / logo)))
  if (!own) return { beside: beside(0), name: 0 }
  if (beside(chrome + longest) > 0 || (!others && space >= chrome + longest)) return { beside: beside(chrome + longest), name: longest }
  if (space >= chrome + own) return { beside: beside(chrome + own), name: own }
  return { beside: beside(logo), name: 0 }
}
