import { LayoutGrid } from '@/components/icons'
import { cn } from '@/lib/utils'

/** A workspace's letter tile; `all` stands for All workspaces. The name beside it says which, so the tile is hidden from screen readers. */
export function WorkspaceIcon({ name = '', all = false, className }: { name?: string; all?: boolean; className?: string }) {
  return (
    <span
      aria-hidden
      data-slot="workspace-icon"
      className={cn('grid size-4.5 shrink-0 place-items-center rounded-chip bg-accent/16 text-avatar font-semibold text-accent', className)}
    >
      {all ? <LayoutGrid className="size-2.75" /> : (name.trim()[0] ?? '?').toUpperCase()}
    </span>
  )
}
