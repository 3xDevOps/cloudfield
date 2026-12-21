import { LayoutGrid } from '@/components/icons'
import { usePicture } from '@/lib/pictures'
import type { Workspace } from '@/lib/types'
import { cn } from '@/lib/utils'

/**
 * A workspace's icon: its GitHub owner's picture once it loads, else its letter tile; `all` stands for All workspaces.
 * The name beside it says which, so the icon is hidden from screen readers.
 */
export function WorkspaceIcon({ workspace, all = false, className }: { workspace?: Pick<Workspace, 'id' | 'name' | 'icon'>; all?: boolean; className?: string }) {
  const picture = usePicture('workspace', workspace?.id, workspace?.icon)
  return (
    <span
      aria-hidden
      data-slot="workspace-icon"
      className={cn('grid size-4.5 shrink-0 place-items-center rounded-chip text-avatar font-semibold', picture.url ? 'bg-chrome' : 'bg-accent/16 text-accent', className)}
    >
      {all ? <LayoutGrid className="size-2.75" />
        : picture.url ? <img src={picture.url} alt="" onError={picture.failed} className="size-full rounded-[inherit] object-cover outline-1 -outline-offset-1 outline-text/12" />
        : ((workspace?.name ?? '').trim()[0] ?? '?').toUpperCase()}
    </span>
  )
}
