import { type ComponentProps, type CSSProperties, useEffect, useRef } from 'react'
import { cn, focusRingInset } from '@/lib/utils'

/**
 * A native range input, its drawing in `slider` (index.css). `onChange` hears every step of a drag, `onRelease` its end:
 * the pointer let go anywhere, a key let go or the focus leaving. `onCancel` hears the browser take the pointer to scroll.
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
  const held = useRef<AbortController>(undefined)
  useEffect(() => () => held.current?.abort(), [])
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
      onPointerDown={() => {
        held.current?.abort()
        held.current = new AbortController()
        window.addEventListener('pointerup', () => release.current(), { once: true, signal: held.current.signal })
      }}
      onPointerCancel={() => { held.current?.abort(); onCancel() }}
      onKeyUp={onRelease}
      onBlur={onRelease}
      {...props}
    />
  )
}
