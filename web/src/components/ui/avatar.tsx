import type { CSSProperties } from 'react'
import { memberColor } from '@/lib/member-name'
import { usePicture } from '@/lib/pictures'
import type { Member } from '@/lib/types'
import { cn } from '@/lib/utils'

export function initials(name: string): string {
  const parts = name.trim().split(/[\s_-]+/).filter(Boolean)
  if (parts.length === 0) return '?'
  const first = parts[0][0]
  const last = parts.length > 1 ? parts[parts.length - 1][0] : ''
  return (first + last).toUpperCase()
}

/** Online is the plain ring. Away cuts the ring into six strokes; offline drops it to a hairline and dims the face. */
export type Presence = 'away' | 'offline'

export function Avatar({
  name,
  member,
  presence,
  control,
  size = 'row',
  className,
}: {
  name: string
  /** Rings the avatar in the member's colour for the theme on screen and shows their picture once it loads; initials stand in until then. */
  member?: Pick<Member, 'id' | 'color' | 'color_dark' | 'picture'>
  presence?: Presence
  /** In control of a terminal or browser: a second ring outside the first. */
  control?: boolean
  size?: 'row' | 'header'
  className?: string
}) {
  const letters = initials(name)
  const color = memberColor(member)
  const picture = usePicture('member', member?.id, member?.picture)
  return (
    <span
      data-slot="avatar"
      data-presence={presence}
      role="img"
      aria-label={name}
      title={name}
      style={color ? ({ '--member': color } as CSSProperties) : undefined}
      className={cn(
        'inline-flex shrink-0 items-center justify-center rounded-full border-[1.5px] border-[color:var(--member,var(--seam))] bg-chrome text-avatar font-medium text-text',
        size === 'row' ? 'size-4' : 'size-5',
        // Every state keeps 1.5px of border or padding inside the edge, so the picture sits at one inset.
        presence === 'away' && 'relative border-transparent after:absolute after:-inset-[1.5px] after:rounded-full after:border-[1.5px] after:border-[color:var(--member,var(--seam))] after:[mask:repeating-conic-gradient(black_0deg_40deg,transparent_40deg_60deg)]',
        presence === 'offline' && 'border border-seam p-[0.5px] text-muted',
        control && 'outline-[1.5px] outline-offset-[1.5px] outline-[color:var(--member,var(--seam))] outline-solid',
        className,
      )}
    >
      {picture.url ? (
        <img
          src={picture.url}
          alt=""
          onError={picture.failed}
          className={cn('size-full rounded-full object-cover', size === 'row' ? 'p-[0.5px]' : 'p-px', presence === 'offline' && 'opacity-muted grayscale')}
        />
      ) : size === 'row' ? letters[0] : letters}
    </span>
  )
}
