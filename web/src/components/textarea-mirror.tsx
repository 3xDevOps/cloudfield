import { Fragment, useLayoutEffect, useRef } from 'react'
import { createPortal } from 'react-dom'

// Everything that decides where a glyph of the box's text lands.
const mirrored = [
  'box-sizing', 'width', 'height',
  'padding-top', 'padding-right', 'padding-bottom', 'padding-left',
  'border-top-width', 'border-right-width', 'border-bottom-width', 'border-left-width',
  'border-top-style', 'border-right-style', 'border-bottom-style', 'border-left-style',
  'font-family', 'font-size', 'font-weight', 'font-style', 'font-stretch', 'font-variant',
  'font-feature-settings', 'font-variation-settings', 'font-kerning', 'font-optical-sizing',
  'line-height', 'letter-spacing', 'word-spacing', 'text-indent', 'text-transform', 'text-align',
  'text-rendering', 'tab-size', 'white-space', 'overflow-wrap', 'word-break', 'direction',
]

/** The first background painted behind `el`: the box's own, or the frame of an embedded box. */
function backdrop(el: Element | null): string {
  for (; el; el = el.parentElement) {
    const color = getComputedStyle(el).backgroundColor
    if (color && color !== 'rgba(0, 0, 0, 0)' && color !== 'transparent') return color
  }
  return 'Canvas'
}

/**
 * Paints ranges of `body` in `box`, a textarea, which cannot colour part of its text: a copy of the text laid exactly
 * over the box, invisible but for the ranges, each under its translucent `fill`, which leaves the box's own text, caret
 * and selection in sight. A range with a `color` covers those with `--canvas`, which fills such a box in either theme,
 * and draws its text itself: beside the box's letters, which the copy can miss by part of a pixel, it would look
 * smeared. In a fill, `--backdrop` is the box's own background, and for `rangeClassName` `--fill` is the range's
 * and `--cover` what hides the box's text. The ranges are in body order and do not overlap.
 */
export function TextareaMirror({ box, body, ranges, slot, rangeSlot, rangeClassName }: {
  box: HTMLTextAreaElement
  body: string
  ranges: { start: number; end: number; fill: string; color?: string }[]
  slot: string
  rangeSlot: string
  /** Nothing that takes room, or the copy's text leaves the box's. */
  rangeClassName?: string
}) {
  const mirror = useRef<HTMLDivElement>(null)
  useLayoutEffect(() => {
    const el = mirror.current
    if (!el) return
    const follow = () => {
      const style = getComputedStyle(box)
      for (const name of mirrored) el.style.setProperty(name, style.getPropertyValue(name))
      // A classic scrollbar narrows the box's text; the mirror has none.
      const scrollbar = box.offsetWidth - box.clientWidth - Number.parseFloat(style.borderLeftWidth) - Number.parseFloat(style.borderRightWidth)
      el.style.paddingRight = `${Number.parseFloat(style.paddingRight) + scrollbar}px`
      el.style.top = `${box.offsetTop}px`
      el.style.left = `${box.offsetLeft}px`
      el.style.setProperty('--backdrop', backdrop(box))
      el.scrollTop = box.scrollTop
      el.scrollLeft = box.scrollLeft
    }
    follow()
    const observer = new ResizeObserver(follow)
    observer.observe(box)
    // The frame grows when something above the box, such as an attached image, moves it down.
    if (box.parentElement) observer.observe(box.parentElement)
    box.addEventListener('scroll', follow)
    return () => {
      observer.disconnect()
      box.removeEventListener('scroll', follow)
    }
  }, [box, body])
  if (!box.parentElement) return null
  // The zero-width space: a trailing newline opens a line in a textarea, but in a div only with a character after it.
  return createPortal(
    <div ref={mirror} aria-hidden data-slot={slot} className="pointer-events-none absolute overflow-hidden border-transparent text-transparent select-none">
      {ranges.map(({ start, end, fill, color }, index) => (
        <Fragment key={start}>
          {body.slice(ranges[index - 1]?.end ?? 0, start)}
          <span
            data-slot={rangeSlot}
            className={rangeClassName}
            style={{
              ['--fill' as string]: fill,
              ['--cover' as string]: color ? 'var(--canvas)' : 'transparent',
              color,
              backgroundColor: color ? 'var(--cover)' : fill,
              backgroundImage: color && 'linear-gradient(var(--fill), var(--fill))',
            }}
          >
            {body.slice(start, end)}
          </span>
        </Fragment>
      ))}
      {body.slice(ranges.at(-1)?.end ?? 0)}{'\u200b'}
    </div>,
    box.parentElement,
  )
}
