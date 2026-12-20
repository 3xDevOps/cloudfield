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
  color,
  presence,
  control,
  size = 'row',
  className,
}: {
  name: string
  color?: string
  presence?: Presence
  /** In control of a terminal or browser: a second ring outside the first. */
  control?: boolean
  size?: 'row' | 'header'
  className?: string
}) {
  const letters = initials(name)
  return (
    <span
      data-slot="avatar"
      data-presence={presence}
      role="img"
      aria-label={name}
      title={name}
      style={color && presence !== 'offline' ? { borderColor: color, outlineColor: color } : undefined}
      className={cn(
        'inline-flex shrink-0 items-center justify-center rounded-full border-[1.5px] border-seam bg-chrome text-avatar font-medium text-text',
        size === 'row' ? 'size-4' : 'size-5',
        presence === 'away' && 'relative border-none after:absolute after:inset-0 after:rounded-full after:border-[1.5px] after:[border-color:inherit] after:[mask:repeating-conic-gradient(black_0deg_40deg,transparent_40deg_60deg)]',
        presence === 'offline' && 'border text-muted',
        control && 'outline-[1.5px] outline-offset-[1.5px] outline-seam outline-solid',
        className,
      )}
    >
      {size === 'row' ? letters[0] : letters}
    </span>
  )
}
