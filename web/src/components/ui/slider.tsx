import { type ComponentProps, type CSSProperties, useEffect, useRef } from 'react'
import { cn, focusRingInset } from '@/lib/utils'

/**
 * A native range input, its drawing in `slider` (index.css). `onChange` hears every step of a drag, `onRelease` its end:
 * the pointer that drags let go anywhere, or without a drag a key let go or the focus leaving. `onCancel` hears the
 * browser take that pointer to scroll.
 */
export function Slider({ value, min, max, onChange, onRelease, onCancel, className, ...props }: Omit<ComponentProps<'input'>, 'type' | 'value' | 'min' | 'max' | 'onChange'> & {
  value: number
  min: number
  max: number
  onChange: (value: number) => void
  onRelease: () => void
  onCancel: () => void
}) {
  const release = useRef(onRelease)
  useEffect(() => { release.current = onRelease })
  // The pointer that drags, until it is let go; the release can land off the track.
  const drag = useRef<{ pointer: number; stop: () => void }>(undefined)
  const endDrag = () => {
    drag.current?.stop()
    drag.current = undefined
  }
  useEffect(() => endDrag, [])
  const releaseUnlessDragged = () => { if (!drag.current) onRelease() }
  return (
    <input
      type="range"
      data-slot="slider"
      value={value}
      min={min}
      max={max}
      style={{ '--filled': `${((value - min) / (max - min)) * 100}%` } as CSSProperties}
      className={cn(
        focusRingInset,
        'slider block h-7 w-full min-w-0 flex-1 cursor-pointer rounded-chip coarse:h-11 aria-disabled:cursor-not-allowed aria-disabled:opacity-muted',
        className,
      )}
      onChange={(event) => onChange(event.target.valueAsNumber)}
      onPointerDown={(event) => {
        const pointer = event.pointerId
        if (drag.current && drag.current.pointer !== pointer) return
        endDrag()
        const up = (released: PointerEvent) => {
          if (released.pointerId !== pointer) return
          endDrag()
          release.current()
        }
        window.addEventListener('pointerup', up)
        drag.current = { pointer, stop: () => window.removeEventListener('pointerup', up) }
      }}
      onPointerCancel={(event) => {
        if (event.pointerId !== drag.current?.pointer) return
        endDrag()
        onCancel()
      }}
      onKeyUp={releaseUnlessDragged}
      onBlur={releaseUnlessDragged}
      {...props}
    />
  )
}
