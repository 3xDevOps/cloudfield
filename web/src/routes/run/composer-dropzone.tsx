import { useCallback, useRef, useState } from 'react'
import type * as React from 'react'
import { Plus, Upload } from '@/components/icons'
import { Button } from '@/components/ui/button'
import { DropIllustration, DropZone } from '@/components/ui/drop-zone'
import { Popover, PopoverContent, PopoverTrigger } from '@/components/ui/popover'
import { Spinner } from '@/components/ui/spinner'
import { fitLabel, useFileDrop } from '@/lib/file-drag'
import { coarsePointer, useMediaQuery } from '@/lib/hooks'
import { cn } from '@/lib/utils'
import { AttachmentList } from '@/routes/run/attachment-rows'
import { limitsHint, maxAttachments, type ComposerImageState } from '@/routes/run/composer-images'

export function dropRoom(images: ComposerImageState, disabled: boolean): { limit: number; blocked?: string } {
  if (disabled) return { limit: 0, blocked: 'Files cannot be attached now' }
  if (images.uploading) return { limit: 0, blocked: 'Uploading…' }
  const room = maxAttachments - images.previews.length
  return room > 0 ? { limit: room } : { limit: 0, blocked: `At most ${maxAttachments} files` }
}

export function DropOverlay({ count, refused, blocked, limit, compact }: { count: number; refused: boolean; blocked?: string; limit: number; compact?: boolean }) {
  const label = blocked ?? (refused ? fitLabel(limit) : `Drop to attach ${count} ${count === 1 ? 'file' : 'files'}`)
  return (
    <div
      data-slot="drop-overlay"
      data-drag={blocked || refused ? undefined : ''}
      className={cn('group/zone pointer-events-none absolute inset-0 z-10 flex animate-scrim-in items-center justify-center overflow-hidden rounded-composer border border-dashed border-control data-drag:border-accent motion-reduce:animate-none', compact ? 'bg-chrome' : 'bg-chrome/70')}
    >
      <span aria-hidden className="absolute inset-0 hidden bg-accent-soft group-data-drag/zone:block" />
      <span className={cn('relative flex items-center gap-2 text-ui font-medium', !compact && 'flex-col rounded-panel border border-transparent bg-raised px-4 py-3 shadow-overlay')}>
        {compact ? <Upload className="size-3.5 text-muted group-data-drag/zone:text-accent" /> : <DropIllustration />}
        <span role="status">{label}</span>
      </span>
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
  const icon = images.uploading ? <Spinner className="size-4 text-text" /> : <Plus />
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
        <Button variant="ghost" size="icon-sm" label="Attach files" disabled={Boolean(room.blocked)} onClick={browse}>{icon}</Button>
      ) : (
        <Popover open={open} onOpenChange={setOpen}>
          <PopoverTrigger asChild>
            <Button variant="ghost" size="icon-sm" label="Attach files" disabled={disabled}>{icon}</Button>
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
      {unsupported && <span className="text-ui-sm text-muted">{unsupported}</span>}
      {!images.ready && !images.uploading && (
        <Button size="sm" variant="ghost" disabled={disabled} onClick={() => void images.retry()}>
          Retry upload
        </Button>
      )}
    </>
  )
}
