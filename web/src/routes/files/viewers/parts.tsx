import { createContext, type ReactNode, useContext } from 'react'
import { createPortal } from 'react-dom'
import { Download, File, RefreshCw } from '@/components/icons'
import { Button } from '@/components/ui/button'
import { EmptyState } from '@/components/ui/empty-state'
import { formatBytes } from '@/lib/format'
import { baseName } from '@/routes/files/sources'

/** Where the editor header keeps the open viewer's controls. */
export const ViewerSlot = createContext<HTMLElement | null>(null)

/** The viewer's own controls, drawn in the editor header's path row. */
export function ViewerBar({ children, onReload, onDownload }: { children?: ReactNode; onReload?: () => void; onDownload?: () => void }) {
  const slot = useContext(ViewerSlot)
  return slot && createPortal(
    <>
      {children}
      {onReload && <Button variant="ghost" size="icon-sm" label="Reload" onClick={onReload}><RefreshCw /></Button>}
      {onDownload && <Button variant="ghost" size="icon-sm" label="Download" className="@max-[25rem]:hidden" onClick={onDownload}><Download /></Button>}
    </>,
    slot,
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
