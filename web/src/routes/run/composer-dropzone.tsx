import { useCallback, useRef, useState } from 'react'
import type * as React from 'react'
import { Plus, Upload } from '@/components/icons'
import { Button } from '@/components/ui/button'
import { DropZone } from '@/components/ui/drop-zone'
import { Popover, PopoverContent, PopoverTrigger } from '@/components/ui/popover'
import { Spinner } from '@/components/ui/spinner'
import { fitLabel, useFileDrop } from '@/lib/file-drag'
import { coarsePointer, useMediaQuery } from '@/lib/hooks'
import { cn } from '@/lib/utils'
import { AttachmentList } from '@/routes/run/attachment-rows'
import { toolSquare } from '@/routes/run/composer-fold'
import { limitsHint, maxAttachments, type ComposerImageState } from '@/routes/run/composer-images'

export function dropRoom(images: ComposerImageState, disabled: boolean): { limit: number; blocked?: string } {
  if (disabled) return { limit: 0, blocked: 'Files cannot be attached now' }
  if (images.uploading) return { limit: 0, blocked: 'Uploading…' }
  const room = maxAttachments - images.previews.length
  return room > 0 ? { limit: room } : { limit: 0, blocked: `At most ${maxAttachments} files` }
}

/** Over the box, or over the whole chat: a dashed edge and one line on what a drop does. Only a drop that attaches washes it in sky. */
export function DropOverlay({ count, refused, blocked, limit, compact }: { count: number; refused: boolean; blocked?: string; limit: number; compact?: boolean }) {
  const label = blocked ?? (refused ? fitLabel(limit) : `Drop to attach ${count} ${count === 1 ? 'file' : 'files'}`)
  return (
    <div data-slot="drop-overlay" className={cn('pointer-events-none absolute inset-0 z-10 animate-scrim-in motion-reduce:animate-none', compact ? 'rounded-composer bg-canvas' : 'bg-canvas/80')}>
      <div
        data-drag={blocked || refused ? undefined : ''}
        className={cn('group/zone absolute inset-1.5 flex items-center justify-center gap-2 border-[1.5px] border-dashed border-control px-3 text-center text-ui font-medium text-muted data-drag:border-accent data-drag:bg-accent/(--tone-wash) data-drag:text-text', compact ? 'rounded-control' : 'rounded-panel')}
      >
        <span className={cn('flex items-center gap-2', !compact && 'rounded-panel bg-raised px-3 py-2 shadow-overlay')}>
          <Upload aria-hidden className="size-4 shrink-0 text-icon-faint group-data-drag/zone:text-accent" />
          <span role="status">{label}</span>
        </span>
      </div>
    </div>
  )
}

export interface ComposerDropStatus {
  limit: number
  blocked?: string
  upload?: (files: File[]) => Promise<void>
}

export function useComposerDrop(compact?: boolean) {
  const [status, setStatus] = useState<ComposerDropStatus>({ limit: 0, blocked: 'Files cannot be attached now' })
  const upload = useRef<ComposerDropStatus['upload']>(undefined)
  const reportStatus = useCallback(({ limit, blocked, upload: next }: ComposerDropStatus) => {
    upload.current = next
    setStatus((current) => current.limit === limit && current.blocked === blocked ? current : { limit, blocked })
  }, [])
  const { handlers, count, refused } = useFileDrop({
    limit: status.limit,
    onFiles: (files) => void upload.current?.(files),
  })
  const overlay = count === null ? null : <DropOverlay count={count} refused={refused} blocked={status.blocked} limit={status.limit} compact={compact} />
  return { handlers, overlay, reportStatus }
}

export function AttachButton({ images, disabled, unsupported, textarea }: {
  images: ComposerImageState
  disabled: boolean
  unsupported?: string
  textarea?: React.RefObject<HTMLTextAreaElement | null>
}) {
  const coarse = useMediaQuery(coarsePointer)
  const picker = useRef<HTMLInputElement>(null)
  const [open, setOpen] = useState(false)
  const room = dropRoom(images, disabled)
  const browse = () => picker.current?.click()
  const icon = images.uploading ? <Spinner size={16} className="text-text" /> : <Plus className="size-4" />
  return (
    <>
      <input
        ref={picker}
        type="file"
        multiple
        className="sr-only"
        tabIndex={-1}
        aria-label="Choose files to attach"
        disabled={Boolean(room.blocked)}
        onChange={(event) => {
          const files = Array.from(event.currentTarget.files ?? [])
          event.currentTarget.value = ''
          void images.upload(files)
        }}
      />
      {coarse ? (
        <Button variant="ghost" size="icon" label="Attach files" disabled={Boolean(room.blocked)} className={toolSquare} onClick={browse}>{icon}</Button>
      ) : (
        <Popover open={open} onOpenChange={setOpen}>
          <PopoverTrigger asChild>
            <Button variant="ghost" size="icon" label="Attach files" disabled={disabled} className={toolSquare}>{icon}</Button>
          </PopoverTrigger>
          <PopoverContent
            side="top"
            aria-label="Attach files"
            className="overflow-x-hidden overflow-y-auto p-0"
            onCloseAutoFocus={(event) => {
              const active = document.activeElement
              if (images.previews.length === 0 || !textarea?.current || (active && active !== document.body)) return
              event.preventDefault()
              textarea.current.focus()
            }}
          >
            <div className="p-2">
              <DropZone onBrowse={browse} onFiles={(files) => void images.upload(files)} limit={room.limit} blocked={room.blocked} hint={limitsHint} />
            </div>
            <AttachmentList images={images} noImages={Boolean(unsupported)} locked={images.uploading} />
          </PopoverContent>
        </Popover>
      )}
      {unsupported && <span className="min-w-0 truncate px-1 text-ui-sm text-muted" title={unsupported}>{unsupported}</span>}
      {!images.ready && !images.uploading && (
        <Button size="sm" variant="ghost" disabled={disabled} className="h-7.5" onClick={() => void images.retry()}>
          Retry upload
        </Button>
      )}
    </>
  )
}
