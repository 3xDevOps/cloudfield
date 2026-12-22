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
 * logo alone. The name keeps the longest name's width while every other logo fits too, so a new choice never moves
 * More. As the rail narrows, that reserve goes first, then the other logos one by one into More, and last the name,
 * once it does not fit alone; its logo then stands alone, its tooltip and accessible name still saying it.
 */
export function railFit({ space, logo, chrome, longest, own, others }: RailWidths): { beside: number; name: number } {
  if (!own) return { beside: Math.min(others, Math.max(0, Math.floor(space / logo))), name: 0 }
  if (space >= chrome + longest + others * logo) return { beside: others, name: longest }
  if (space < chrome + own) return { beside: 0, name: 0 }
  return { beside: Math.min(others, Math.floor((space - chrome - own) / logo)), name: own }
}
