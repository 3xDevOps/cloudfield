import { Bell } from '@/components/icons'
import { Button } from '@/components/ui/button'
import { CountBadge } from '@/components/ui/count-badge'
import { cn } from '@/lib/utils'
import { useAttentionSupported } from '@/routes/needs-you/attention'
import { useStore } from '@/store'
import { useSidebarGroups } from '@/store/hooks'

/** Mounted beside the Assistant button: the sidebar's action row, or the top bar while the sidebar is hidden. A phone has its Needs you tab instead. */
export function NeedsYouButton({ variant = 'ghost' }: { variant?: 'ghost' | 'secondary' }) {
  const supported = useAttentionSupported()
  // The sidebar's Needs you group counts the same, so the two never disagree.
  const count = useSidebarGroups().find((group) => group.key === 'needs-you')?.count ?? 0
  const current = useStore((s) => s.route.name === 'needs-you')
  const navigate = useStore((s) => s.navigate)
  if (!supported) return null
  const name = count > 0 ? `Needs you, ${count} waiting` : 'Needs you'
  return (
    <Button
      variant={variant}
      aria-label={name}
      hint={name}
      aria-current={current ? 'page' : undefined}
      className={cn('px-1.5 coarse:px-3.5', current && 'bg-selection text-text')}
      onClick={() => !current && navigate('needs-you')}
    >
      <Bell className="size-4" />
      {count > 0 && <CountBadge>{count}</CountBadge>}
    </Button>
  )
}
