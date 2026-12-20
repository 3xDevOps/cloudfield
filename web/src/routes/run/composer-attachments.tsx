import { useEffect, useRef } from 'react'
import { Check, File as FileIcon, X } from '@/components/icons'
import { Button } from '@/components/ui/button'
import { Spinner } from '@/components/ui/spinner'
import { StatusMark } from '@/components/ui/status-dot'
import { formatBytes } from '@/lib/format'
import { useTimedFlag } from '@/lib/hooks'
import { cn } from '@/lib/utils'
import { attachmentName, attachmentStates, isImage, usePreviewURL, type AttachmentState, type ComposerImageState } from '@/routes/run/composer-images'
import type { ComposerImage } from '@/routes/run/composer-state'

const checkHold = 1000

function ChipState({ state, attached }: { state: AttachmentState; attached: boolean }) {
  const [justAttached, flash] = useTimedFlag(checkHold)
  const was = useRef(attached)
  useEffect(() => {
    if (attached && !was.current) flash()
    was.current = attached
  }, [attached, flash])
  if (state.status === 'uploading') return <Spinner className="size-3" />
  if (state.status === 'failed' || state.status === 'idle') return <StatusMark tone="failed" label="Not uploaded" />
  if (justAttached) return <Check aria-hidden className="size-3 shrink-0 animate-pop-in text-state-done motion-reduce:animate-none" />
  return null
}

function Chip({ image, index, state, disabled, onRemove }: {
  image: ComposerImage
  index: number
  state: AttachmentState
  disabled: boolean
  onRemove: () => void
}) {
  const picture = isImage(image)
  const preview = usePreviewURL(image)
  const name = attachmentName(image)
  const waiting = state.status === 'waiting'
  return (
    <div className="flex h-7.5 max-w-56 min-w-0 shrink-0 items-center gap-1.5 rounded-control bg-soft pr-1 pl-1 shadow-[inset_0_0_0_1px_var(--seam)]" title={name}>
      {picture
        ? <span className="size-5.5 shrink-0 overflow-hidden rounded-chip bg-canvas">{preview && <img src={preview} alt={name} className={cn('size-full object-cover', waiting && 'opacity-muted')} />}</span>
        : <FileIcon aria-hidden className="ml-1 size-3.5 shrink-0 text-muted" />}
      <span className={cn('min-w-0 truncate text-ui-sm font-medium', waiting ? 'text-muted' : 'text-text')}>{name}</span>
      <span className="shrink-0 text-ui-sm text-muted">{formatBytes(image.file.size)}</span>
      <span className="flex size-3.5 shrink-0 items-center justify-center empty:hidden"><ChipState state={state} attached={Boolean(image.path)} /></span>
      <Button
        variant="ghost"
        size="icon-sm"
        className="size-5.5 coarse:size-5.5 after:absolute after:-inset-1.5 coarse:after:-inset-3"
        label={`Remove attached ${picture ? 'image' : 'file'} ${index + 1}: ${name}`}
        disabled={disabled}
        onClick={onRemove}
      >
        <X className="size-3" />
      </Button>
    </div>
  )
}

export function AttachmentChips({ images, disabled }: { images: ComposerImageState; disabled: boolean }) {
  if (!images.previews.length) return null
  const states = attachmentStates(images.previews, images.uploading, images.uploadError)
  return (
    <div role="group" className="flex max-h-32 flex-wrap gap-1.5 overflow-y-auto pb-2" aria-label="Attached files">
      {images.previews.map((image, index) => (
        <Chip
          key={image.id}
          image={image}
          index={index}
          state={states[index]}
          disabled={disabled || images.uploading}
          onRemove={() => images.remove(index)}
        />
      ))}
    </div>
  )
}
