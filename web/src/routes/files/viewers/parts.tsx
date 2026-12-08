import type { ReactNode } from 'react'
import { Download, File, RefreshCw } from '@/components/icons'
import { Button } from '@/components/ui/button'
import { EmptyState } from '@/components/ui/empty-state'
import { formatBytes } from '@/lib/format'
import { baseName } from '@/routes/files/sources'

export function ViewerBar({ children, onReload, onDownload }: { children?: ReactNode; onReload?: () => void; onDownload?: () => void }) {
  return (
    <div className="flex min-h-9 min-w-0 shrink-0 items-center gap-2 border-b border-seam px-2 py-1 coarse:min-h-13">
      {children}
      <div className="ml-auto flex shrink-0 items-center gap-0.5">
        {onReload && <Button variant="ghost" size="icon-sm" label="Reload" onClick={onReload}><RefreshCw /></Button>}
        {onDownload && <Button variant="ghost" size="icon-sm" label="Download" onClick={onDownload}><Download /></Button>}
      </div>
    </div>
  )
}

/** A file shown by name and size instead of its content. */
export function FileCard({ path, size, children, actions }: { path: string; size?: number; children?: ReactNode; actions?: ReactNode }) {
  return (
    <div className="flex min-h-0 flex-1 items-center overflow-y-auto">
      <EmptyState icon={<File />} title={<span className="break-all">{baseName(path)}</span>} action={actions && <div className="flex flex-wrap items-center justify-center gap-2">{actions}</div>}>
        {size !== undefined && <span className="block">{formatBytes(size)}</span>}
        {children && <span role="status" className="block break-words">{children}</span>}
      </EmptyState>
    </div>
  )
}
