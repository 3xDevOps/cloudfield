import { useRef, useState } from 'react'
import { Plus, X } from '@/components/icons'
import { Button } from '@/components/ui/button'
import { isTerminalImageType, MAX_TERMINAL_IMAGE_BYTES, TERMINAL_IMAGE_TYPES } from '@/lib/api'
import { useHoldRestart } from '@/lib/unsent'
import { toolSquare } from '@/routes/run/composer-fold'
import { maxAttachments, usePreviewURL } from '@/routes/run/composer-images'
import type { ComposerImage } from '@/routes/run/composer-state'

/** Images picked for a launch, by the session ID the launch answered with, until its run page sends them. */
const handed = new Map<string, File[]>()

export function handLaunchImages(runID: string, files: File[]) {
  if (files.length) handed.set(runID, files)
}

export function hasLaunchImages(runID: string): boolean {
  return handed.has(runID)
}

/** Whether a launch's images still wait for its run page to send them. */
export function anyLaunchImages(): boolean {
  return handed.size > 0
}

export function takeLaunchImages(runID: string): File[] {
  const files = handed.get(runID) ?? []
  handed.delete(runID)
  return files
}

export interface LaunchImages {
  images: ComposerImage[]
  error: string | null
  add: (files: File[]) => void
  remove: (id: number) => void
  clearError: () => void
}

let nextID = 0

export function useLaunchImages(): LaunchImages {
  const [images, setImages] = useState<ComposerImage[]>([])
  const [error, setError] = useState<string | null>(null)
  useHoldRestart(images.length > 0)
  const add = (files: File[]) => {
    const pictures = files.filter((file) => isTerminalImageType(file.type))
    const fitting = pictures.filter((file) => file.size <= MAX_TERMINAL_IMAGE_BYTES)
    const room = maxAttachments - images.length
    const taken = fitting.slice(0, Math.max(0, room))
    setError(
      pictures.length < files.length ? 'Only PNG, JPEG, GIF and WebP images can be attached.'
        : fitting.length < pictures.length ? `Images must be ${MAX_TERMINAL_IMAGE_BYTES / 1024 / 1024} MiB or smaller.`
          : taken.length < fitting.length ? `Attach at most ${maxAttachments} images.`
            : null,
    )
    if (taken.length) setImages((current) => [...current, ...taken.map((file) => ({ id: nextID++, file }))])
  }
  return {
    images,
    error,
    add,
    remove: (id) => {
      setError(null)
      setImages((current) => current.filter((image) => image.id !== id))
    },
    clearError: () => setError(null),
  }
}

/** `refusal` keeps the button in place, off, and says why the launch takes no images. */
export function LaunchImageButton({ images, refusal, disabled }: { images: LaunchImages; refusal?: string; disabled?: boolean }) {
  const input = useRef<HTMLInputElement>(null)
  return (
    <>
      <input
        ref={input}
        type="file"
        accept={TERMINAL_IMAGE_TYPES.join(',')}
        multiple
        hidden
        tabIndex={-1}
        aria-label="Choose images to attach"
        onChange={(event) => {
          images.add([...(event.target.files ?? [])])
          event.target.value = ''
        }}
      />
      <Button
        type="button"
        size="icon"
        variant="ghost"
        label="Attach images"
        hint={refusal ?? 'Attach, paste or drop images'}
        className={toolSquare}
        aria-disabled={refusal ? true : undefined}
        disabled={disabled || images.images.length >= maxAttachments}
        onClick={() => !refusal && input.current?.click()}
      >
        <Plus />
      </Button>
    </>
  )
}

function Thumb({ image, index, disabled, onRemove }: { image: ComposerImage; index: number; disabled?: boolean; onRemove: () => void }) {
  const preview = usePreviewURL(image)
  const name = image.file.name || 'Pasted image'
  return (
    <li className="flex h-7.5 max-w-full min-w-0 items-center gap-1.75 rounded-control bg-soft pr-1 pl-1.5 ring-1 ring-seam ring-inset" title={name}>
      {preview && <img src={preview} alt={name} className="h-5 w-7 shrink-0 rounded-chip object-cover" />}
      <span className="min-w-0 truncate text-ui-sm font-medium text-text">{name}</span>
      <Button
        type="button"
        variant="ghost"
        size="icon-sm"
        className="size-5.5"
        label={`Remove image ${index + 1}: ${name}`}
        disabled={disabled}
        onClick={onRemove}
      >
        <X className="size-3" />
      </Button>
    </li>
  )
}

export function LaunchImageThumbs({ images, disabled }: { images: LaunchImages; disabled?: boolean }) {
  if (!images.images.length) return null
  return (
    <ul aria-label="Attached images" className="contents">
      {images.images.map((image, index) => (
        <Thumb key={image.id} image={image} index={index} disabled={disabled} onRemove={() => images.remove(image.id)} />
      ))}
    </ul>
  )
}
