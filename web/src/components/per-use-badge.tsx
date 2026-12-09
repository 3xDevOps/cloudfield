import { Coins } from '@/components/icons'
import { Badge } from '@/components/ui/badge'

/**
 * Marks a login, or a session on one, that is billed per use. `payer` ("yours", "Ada's") shortens the words to
 * "Per use · <payer>" where nothing beside the badge names who pays; `folded` leaves only the coins for a row out of room.
 * `title` says whom the use is charged to, and is then also what a screen reader reads.
 */
export function PerUseBadge({ className, payer, folded = false, title }: { className?: string; payer?: string; folded?: boolean; title?: string }) {
  return (
    <Badge className={className} title={title}>
      <Coins aria-hidden />
      {!folded && <span aria-hidden={title ? true : undefined}>{payer ? `Per use · ${payer}` : 'Billed per use'}</span>}
      {title && <span className="sr-only">{title}</span>}
    </Badge>
  )
}
