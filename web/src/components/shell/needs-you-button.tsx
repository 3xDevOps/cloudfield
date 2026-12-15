import { Bell } from '@/components/icons'
import { Button } from '@/components/ui/button'
import { cn } from '@/lib/utils'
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
        className={cn(current && 'bg-selection text-text')}
        onClick={() => !current && navigate('needs-you')}
      >
        <Bell />
      </Button>
      {count > 0 && (
        <span aria-hidden className="pointer-events-none absolute -top-1 -right-0.5 inline-flex h-4 min-w-4 items-center justify-center rounded-chip bg-state-needs-you px-1 text-ui-xs leading-none font-semibold text-canvas tabular-nums">
          {count > 99 ? '99+' : count}
        </span>
      )}
    </span>
  )
}
