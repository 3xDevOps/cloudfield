import type { Member } from '@/lib/types'
import type { RootState } from '@/store'

type Names = Pick<RootState, 'members' | 'mergedInto'>

/** The member an id names, following merges to the member it is now. */
export function resolveMember(s: Names, id: string): { member?: Member; merged: boolean } {
  let current = id
  for (let hops = 0; s.mergedInto[current] && hops < 16; hops++) current = s.mergedInto[current]
  return { member: s.members[current], merged: current !== id }
}

/** The display name for an id history names: a merged-away id shows the
 * member it became, marked merged; an unknown id shows itself. */
export function memberName(s: Names, id: string): string {
  const { member, merged } = resolveMember(s, id)
  if (!member) return id
  return merged ? `${member.display_name} (merged)` : member.display_name
}

/** `memberName`, but an id with no member record shows `snapshot`, the name the message carried, before the raw id. */
export function memberNameOr(s: Names, id: string, snapshot?: string): string {
  return resolveMember(s, id).member ? memberName(s, id) : snapshot || id
}

// Safari before 17.5 cannot parse light-dark(); there every theme shows `color`, which reads on both.
const themed = typeof CSS !== 'undefined' && CSS.supports?.('color', 'light-dark(#000, #fff)')

/** A member's colour for the theme on screen, as a CSS colour: `color` on the light theme, `color_dark` on the dark one when the server sends it. */
export function memberColor(member?: Pick<Member, 'color' | 'color_dark'>): string | undefined {
  return themed && member?.color_dark ? `light-dark(${member.color}, ${member.color_dark})` : member?.color || undefined
}

/** The member's colour for words. The server draws colours to read as a ring, at 3:1; mixed this far into the text's own, each reads at 4.5:1. */
export function memberInk(member?: Pick<Member, 'color' | 'color_dark'>): string | undefined {
  const color = memberColor(member)
  return color && `color-mix(in srgb, ${color} 55%, var(--text))`
}
