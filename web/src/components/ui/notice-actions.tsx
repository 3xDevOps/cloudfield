import { useLayoutEffect, useRef, useState, type ReactNode } from 'react'
import { Ellipsis } from '@/components/icons'
import { Button } from '@/components/ui/button'
import { Popover, PopoverContent, PopoverTrigger } from '@/components/ui/popover'

export const noticeFold = '[button[data-compact]_&]:sr-only'
/** A main action's one word, which stands in for its folded words and its icon (`noticeShortIcon`) while there is room for it. */
export const noticeShort = 'hidden [button[data-compact=short]_&]:inline'
export const noticeShortIcon = '[button[data-compact=short]_&]:hidden'

export function NoticeActions({ children, label = 'More actions' }: { children: ReactNode; label?: string }) {
  const ref = useRef<HTMLDivElement>(null)
  const [menu, setMenu] = useState(false)
  useLayoutEffect(() => {
    const group = ref.current!
    const row = group.parentElement!
    const measure = () => {
      if (!row.clientWidth) return
      const summary = group.previousElementSibling!
      group.style.display = ''
      const trigger = group.nextElementSibling as HTMLElement | null
      if (trigger) trigger.style.display = 'none'
      const buttons = [...group.querySelectorAll('button')]
      for (const button of buttons) button.removeAttribute('data-compact')
      const heading = summary.querySelector('[data-notice-title]')
      const title = heading ?? summary.querySelector('button > span') ?? summary
      // Past the title: the first of the detail, then the row's trailing arrow and its gap.
      const past = heading ? (heading.closest('button') ? 38 : 16) : 0
      const fits = () => group.getBoundingClientRect().right <= row.getBoundingClientRect().right + 1 && title.getBoundingClientRect().right + past <= summary.getBoundingClientRect().right && title.scrollWidth <= title.clientWidth
      for (const button of buttons.reverse()) {
        if (fits()) break
        if (button.querySelector('svg')) button.setAttribute('data-compact', button.querySelector('[data-short]') ? 'short' : '')
      }
      if (!fits()) for (const button of buttons) if (button.dataset.compact === 'short') button.setAttribute('data-compact', '')
      const overflow = !fits() && buttons.length > 0
      group.style.display = overflow ? 'none' : 'flex'
      if (trigger) trigger.style.display = ''
      setMenu(overflow)
    }
    const resize = new ResizeObserver(measure)
    resize.observe(row)
    resize.observe(group.previousElementSibling!)
    resize.observe(group)
    const mutations = new MutationObserver(measure)
    mutations.observe(row, { subtree: true, childList: true, characterData: true })
    measure()
    return () => {
      resize.disconnect()
      mutations.disconnect()
    }
  }, [])
  return (
    <>
      <div ref={ref} data-flow className="relative flex shrink-0 items-center gap-1 empty:hidden">{children}</div>
      {menu && (
        <Popover>
          <PopoverTrigger asChild>
            <Button size="icon-sm" variant="ghost" label={label}><Ellipsis /></Button>
          </PopoverTrigger>
          <PopoverContent side="top" align="end" className="flex w-fit flex-col gap-1 p-1">{children}</PopoverContent>
        </Popover>
      )}
    </>
  )
}
