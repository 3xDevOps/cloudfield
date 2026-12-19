import { Bell } from '@/components/icons'
import { Button } from '@/components/ui/button'
import { CountBadge } from '@/components/ui/count-badge'
import { useAttentionSupported, useWaitingCards } from '@/routes/needs-you/attention'
import { useStore } from '@/store'
import { useSidebarGroups } from '@/store/hooks'

/** Mounted beside the Assistant button: the sidebar's action row, or the top bar while the sidebar is hidden. A phone has its Needs you tab instead. */
export function NeedsYouButton({ variant = 'ghost' }: { variant?: 'ghost' | 'secondary' }) {
  const supported = useAttentionSupported()
  // The sidebar's Needs you group counts the same sessions, so the two never disagree; cards are not sessions.
  const count = (useSidebarGroups().find((group) => group.key === 'needs-you')?.count ?? 0) + useWaitingCards()
  const current = useStore((s) => s.route.name === 'needs-you')
  const navigate = useStore((s) => s.navigate)
  if (!supported) return null
  return (
    <span className="relative shrink-0">
      <Button
        variant={variant}
        size="icon"
        label={count > 0 ? `Needs you, ${count} waiting` : 'Needs you'}
        hint="Needs you"
        aria-current={current ? 'page' : undefined}
        onClick={() => !current && navigate('needs-you')}
      >
        <Bell />
      </Button>
      {count > 0 && (
        // The tint lies over the bar's own fill, not over the icon.
        <span aria-hidden className="pointer-events-none absolute -top-1.5 -right-1.5 rounded-full bg-chrome">
          <CountBadge tone="needs-you">{count}</CountBadge>
        </span>
      )}
    </span>
  )
}
