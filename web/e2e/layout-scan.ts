// What the layout scans share: the pages the dashboard registers, and the
// check that no visible text is cut by its box without an ellipsis.

import { readdirSync, readFileSync } from 'node:fs'
import path from 'node:path'

import type { Page } from '@playwright/test'

import { repoRoot } from './harness/paths'

/** The routes the app registers in web/src/routes, so a new page is scanned without an edit to a spec. */
export function registeredRoutes(): string[] {
  const dir = path.join(repoRoot, 'web', 'src', 'routes')
  const names = new Set<string>()
  for (const file of readdirSync(dir, { recursive: true, encoding: 'utf8' })) {
    if (!/\.tsx?$/.test(file) || /\.test\.tsx?$/.test(file)) continue
    for (const found of readFileSync(path.join(dir, file), 'utf8').matchAll(/registerRoute\('([^']+)'/g)) names.add(found[1])
  }
  return [...names].sort()
}

/**
 * Text a box cuts off with no ellipsis or line clamp to say so, and a vertical
 * scroller (a page, a panel, a list) whose content is wider than it. Code,
 * diffs and strips scroll sideways on purpose and use `overflow-x-auto`.
 */
export async function clippedText(page: Page): Promise<string[]> {
  return page.evaluate(() => {
    const problems: string[] = []
    const describe = (element: Element) => `${element.tagName.toLowerCase()} "${(element.textContent ?? '').trim().slice(0, 60)}"`
    for (const scroller of document.querySelectorAll<HTMLElement>('.overflow-y-auto')) {
      if (scroller.checkVisibility() && scroller.scrollWidth > scroller.clientWidth + 1) {
        problems.push(`content ${scroller.scrollWidth - scroller.clientWidth}px wider than ${describe(scroller)}`)
      }
    }
    const seen = new Set<Element>()
    const walker = document.createTreeWalker(document.body, NodeFilter.SHOW_TEXT)
    for (let node = walker.nextNode(); node; node = walker.nextNode()) {
      const element = node.parentElement
      if (!element || seen.has(element) || !node.textContent?.trim()) continue
      seen.add(element)
      if (!element.checkVisibility({ checkOpacity: true, checkVisibilityCSS: true })) continue
      const range = document.createRange()
      range.selectNodeContents(node)
      const text = range.getBoundingClientRect()
      if (text.width < 1 || text.height < 1) continue
      for (let box: Element | null = element; box && box !== document.body; box = box.parentElement) {
        const style = getComputedStyle(box)
        const clipX = style.overflowX === 'hidden' || style.overflowX === 'clip'
        const clipY = style.overflowY === 'hidden' || style.overflowY === 'clip'
        const scrolls = ['auto', 'scroll'].includes(style.overflowX) || ['auto', 'scroll'].includes(style.overflowY)
        if (!clipX && !clipY && !scrolls) continue
        const edge = box.getBoundingClientRect()
        // Visually hidden text and folded-away content are hidden on purpose, not cut.
        if (edge.width <= 2 || edge.height <= 2 || (style.clip !== 'auto' && style.clip !== '') || style.clipPath.startsWith('inset(50%')) break
        if (text.right <= edge.left || text.left >= edge.right || text.bottom <= edge.top || text.top >= edge.bottom) break
        const cutX = clipX && (text.right > edge.right + 1 || text.left < edge.left - 1)
        const cutY = clipY && (text.bottom > edge.bottom + 2 || text.top < edge.top - 2)
        const ellipsis = style.textOverflow === 'ellipsis' || getComputedStyle(element).textOverflow === 'ellipsis'
        const clamped = style.webkitLineClamp !== 'none' && style.webkitLineClamp !== ''
        if ((cutX && !ellipsis) || (cutY && !clamped)) problems.push(`${describe(element)} cut ${cutX ? 'sideways' : 'at the bottom'} by ${describe(box)}`)
        // The nearest box that clips or scrolls decides; an ellipsis there is the cut's own sign.
        break
      }
    }
    return problems
  })
}
