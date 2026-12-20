import { useLayoutEffect, useRef } from 'react'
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
 * Dims `start` to `end` of `body` in `box`, a textarea, which cannot colour part of its text: a copy of the
 * text laid exactly over the box, invisible but for that range, which wears the box's background translucent.
 */
export function DictationVeil({ box, body, start, end }: { box: HTMLTextAreaElement; body: string; start: number; end: number }) {
  const veil = useRef<HTMLDivElement>(null)
  const range = useRef<HTMLSpanElement>(null)
  useLayoutEffect(() => {
    const el = veil.current
    const mark = range.current
    if (!el || !mark) return
    const follow = () => {
      const style = getComputedStyle(box)
      for (const name of mirrored) el.style.setProperty(name, style.getPropertyValue(name))
      // A classic scrollbar narrows the box's text; the veil has none.
      const scrollbar = box.offsetWidth - box.clientWidth - Number.parseFloat(style.borderLeftWidth) - Number.parseFloat(style.borderRightWidth)
      el.style.paddingRight = `${Number.parseFloat(style.paddingRight) + scrollbar}px`
      el.style.top = `${box.offsetTop}px`
      el.style.left = `${box.offsetLeft}px`
      el.scrollTop = box.scrollTop
      el.scrollLeft = box.scrollLeft
      // 40% of the background over the text lands near the icon-faint token in both themes.
      mark.style.backgroundColor = `color-mix(in srgb, ${backdrop(box)} 40%, transparent)`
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
    <div ref={veil} aria-hidden data-slot="dictation-veil" className="pointer-events-none absolute overflow-hidden border-transparent text-transparent select-none">
      {body.slice(0, start)}
      <span ref={range} data-slot="dictation-live">{body.slice(start, end)}</span>
      {body.slice(end)}{'​'}
    </div>,
    box.parentElement,
  )
}
