// What the layout scans share: the pages the dashboard registers, text cut by
// its box without an ellipsis, what a phone cannot use, and text boxes whose
// edge or corner is cut off.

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

/** The page never scrolls sideways, no control a finger hits is under 24px either way, and every button and link has a name. */
export async function phoneProblems(page: Page): Promise<string[]> {
  const found = await page.evaluate(() => {
    const problems: string[] = []
    const root = document.documentElement
    if (root.scrollWidth > root.clientWidth) problems.push(`scrolls sideways by ${root.scrollWidth - root.clientWidth}px`)
    const controls = document.querySelectorAll<HTMLElement>(
      'button, a[href], input:not([type=hidden]):not([type=file]), select, textarea, [role=button], [role=tab], [role=link], [role=checkbox], [role=switch], [role=radio], [role=menuitem], [role=combobox], [role=option], [role=slider]',
    )
    for (const control of controls) {
      if (control.closest('[aria-hidden=true], [inert]') || !control.checkVisibility({ checkOpacity: true, checkVisibilityCSS: true })) continue
      const box = control.getBoundingClientRect()
      const style = getComputedStyle(control)
      // A visually hidden control (Skip to content until it has focus) and a link inside a sentence are exempt, as WCAG 2.5.8 allows.
      if (box.width <= 1 || box.height <= 1 || style.clipPath === 'inset(50%)' || style.display === 'inline') continue
      // A control may reach past its drawn box with an absolutely placed ::after.
      const reach = getComputedStyle(control, '::after')
      const placed = reach.position === 'absolute'
      const width = Math.max(box.width, placed ? parseFloat(reach.width) || 0 : 0)
      const height = Math.max(box.height, placed ? parseFloat(reach.height) || 0 : 0)
      if (width < 24 || height < 24) {
        const name = (control.getAttribute('aria-label') ?? control.textContent ?? '').trim().slice(0, 40)
        problems.push(`${control.getAttribute('role') ?? control.tagName.toLowerCase()} "${name}" is ${Math.round(width)}x${Math.round(height)}px`)
      }
    }
    return problems
  })
  for (const role of ['button', 'link'] as const) {
    const unnamed = await page.getByRole(role, { name: /^$/ }).evaluateAll((elements) =>
      elements.filter((element) => element.checkVisibility()).map((element) => element.outerHTML.slice(0, 160)))
    found.push(...unnamed.map((html) => `${role} with no name: ${html}`))
  }
  return found
}

/**
 * Every text box, at rest and with keyboard focus: the whole edge its box
 * draws (border, outline with its offset, and a ring drawn as a box shadow)
 * lies inside every box that clips it, as far as that box can scroll, and
 * inside the window; no neighbour covers it; and a clipping box's rounded
 * corner does not cut its corner. The box that draws the edge is the field
 * itself or, for a field drawn borderless inside a frame, the nearest
 * ancestor that draws one.
 */
export async function fieldEdgeProblems(page: Page): Promise<string[]> {
  const selector = 'input:not([type=hidden]):not([type=checkbox]):not([type=radio]):not([type=range]):not([type=file]), textarea, [contenteditable=true], [contenteditable=""], [role=combobox], [role=searchbox], [role=textbox]'
  const problems: string[] = []
  for (const focused of [false, true]) {
    // A key press first, so focus from script shows the keyboard ring.
    if (focused) await page.keyboard.press('Shift')
    problems.push(...(await page.evaluate(({ selector, focused }) => [...document.querySelectorAll<HTMLElement>(selector)].flatMap((field) => {
      if (field.closest('[aria-hidden=true], [inert]') || !field.checkVisibility({ checkOpacity: true, checkVisibilityCSS: true })) return []
      const own = field.getBoundingClientRect()
      if (own.width < 8 || own.height < 8) return []
      if (focused) field.focus({ preventScroll: true })
      const visible = (color: string) => color !== 'transparent' && !/(,\s*0|\/\s*0)\)$/.test(color)
      const sides = ['top', 'right', 'bottom', 'left'] as const
      const reach = (el: Element) => {
        const style = getComputedStyle(el)
        let out = 0
        if (style.outlineStyle !== 'none' && parseFloat(style.outlineWidth) > 0 && visible(style.outlineColor)) out = parseFloat(style.outlineOffset) + parseFloat(style.outlineWidth)
        // Outer box-shadows only: each is "color x y blur spread"; a ring has no offset and no blur.
        for (const shadow of style.boxShadow === 'none' ? [] : style.boxShadow.split(/,(?![^(]*\))/)) {
          if (/inset/.test(shadow) || !visible(shadow.match(/^\S+\([^)]*\)|^\S+/)?.[0] ?? '')) continue
          const lengths = shadow.replace(/[a-z-]+\([^)]*\)/g, '').match(/-?[\d.]+px/g)?.map(parseFloat) ?? []
          const [x = 0, y = 0, blur = 0, spread = 0] = lengths
          if (x === 0 && y === 0 && blur === 0 && spread > 0) out = Math.max(out, spread)
        }
        const painted = Object.fromEntries(sides.map((side) => [side, out > 0 || (parseFloat(style.getPropertyValue(`border-${side}-width`)) > 0 && visible(style.getPropertyValue(`border-${side}-color`)))]))
        return { out, painted, draws: sides.some((side) => painted[side]) }
      }
      // The frame of a borderless field is a near ancestor not much larger than it; a field inside no frame paints no edge.
      let painter: Element | null = null
      for (let el: Element | null = field, depth = 0; el && depth < 6 && !painter; el = el.parentElement, depth++) if (reach(el).draws) painter = el
      const area = (el: Element) => el.getBoundingClientRect().width * el.getBoundingClientRect().height
      if (!painter || area(painter) > 4 * area(field)) return []
      const { out, painted } = reach(painter)
      const box = painter.getBoundingClientRect()
      // Up to the nearest box that scrolls: past it, where the field sits is a scroll position.
      const clippers: Element[] = []
      let scrolls = false
      for (let el = painter.parentElement; el && !scrolls; el = el.parentElement) {
        const style = getComputedStyle(el)
        if (style.overflowX !== 'visible' || style.overflowY !== 'visible' || /paint|strict|content/.test(style.contain)) clippers.push(el)
        scrolls = /auto|scroll/.test(style.overflowX + style.overflowY)
      }
      // A box partly scrolled out of sight is a scroll position, not a cut edge.
      const shows = (el: Element) => {
        const b = el.getBoundingClientRect()
        return box.left >= b.left + el.clientLeft - 0.5 && box.top >= b.top + el.clientTop - 0.5 && box.right <= b.left + el.clientLeft + el.clientWidth + 0.5 && box.bottom <= b.top + el.clientTop + el.clientHeight + 0.5
      }
      if (!clippers.every(shows) || box.left < 0 || box.top < 0 || box.right > innerWidth || box.bottom > innerHeight) return []
      const edge = { left: box.left - out, top: box.top - out, right: box.right + out, bottom: box.bottom + out }
      const radius = parseFloat(getComputedStyle(painter).borderTopLeftRadius) + out
      const name = field.getAttribute('aria-label') || field.getAttribute('placeholder') || (field as HTMLInputElement).labels?.[0]?.textContent || field.id || field.tagName.toLowerCase()
      const where = `${focused ? 'focused' : 'at rest'}: "${name.trim().slice(0, 40)}"`
      const named = (el: Element) => (el === document.documentElement ? 'the window' : `<${el.tagName.toLowerCase()} class="${(el.getAttribute('class') ?? '').slice(0, 60)}">`)
      const found: string[] = []
      const cut = (side: (typeof sides)[number], by: number, clipper: Element) => {
        if (painted[side] && by > 0.5) found.push(`${where} loses ${by.toFixed(1)}px of its ${side} edge to ${named(clipper)}`)
      }
      for (const el of clippers) {
        const b = el.getBoundingClientRect()
        // The padding box at the scroll origin, grown to all it can scroll to: ink outside that never shows.
        const left = b.left + el.clientLeft - el.scrollLeft
        const top = b.top + el.clientTop - el.scrollTop
        const right = left + Math.max(el.scrollWidth, el.clientWidth)
        const bottom = top + Math.max(el.scrollHeight, el.clientHeight)
        cut('left', left - edge.left, el)
        cut('top', top - edge.top, el)
        cut('right', edge.right - right, el)
        cut('bottom', edge.bottom - bottom, el)
        // A rounded clip cuts a corner of the edge that sits inside its own corner.
        const inner = Math.max(0, parseFloat(getComputedStyle(el).borderTopLeftRadius) - el.clientLeft)
        if (inner === 0) continue
        const corners = [['top', 'left', left, top, 1, 1, edge.left, edge.top], ['top', 'right', right, top, -1, 1, edge.right, edge.top], ['bottom', 'left', left, bottom, 1, -1, edge.left, edge.bottom], ['bottom', 'right', right, bottom, -1, -1, edge.right, edge.bottom]] as const
        for (const [a, c, cx0, cy0, sx, sy, ex, ey] of corners) {
          if (!painted[a] || !painted[c]) continue
          const cx = cx0 + sx * inner, cy = cy0 + sy * inner
          const px = ex + sx * radius, py = ey + sy * radius
          const outside = Array.from({ length: 9 }, (_, step) => (step / 8) * (Math.PI / 2)).some((angle) => {
            const x = px - sx * radius * Math.cos(angle), y = py - sy * radius * Math.sin(angle)
            return (x - cx) * sx < 0 && (y - cy) * sy < 0 && Math.hypot(x - cx, y - cy) > inner + 0.75
          })
          if (outside) found.push(`${where} has its ${a} ${c} corner cut by the rounded corner of ${named(el)}`)
        }
      }
      const root = document.documentElement
      if (!scrolls) {
        cut('left', -edge.left, root)
        cut('top', -edge.top, root)
        cut('right', edge.right - root.clientWidth, root)
        cut('bottom', edge.bottom - root.clientHeight, root)
      }
      // A neighbour drawn over the edge: what is on top of the middle of the ring, or of the border, four points a side.
      const mid = out > 0 ? -out / 2 : 0.75
      for (const t of [0.2, 0.4, 0.6, 0.8]) {
        const x = box.left + radius + (box.width - 2 * radius) * t, y = box.top + radius + (box.height - 2 * radius) * t
        const points: [(typeof sides)[number], number, number][] = [['top', x, box.top + mid], ['bottom', x, box.bottom - mid], ['left', box.left + mid, y], ['right', box.right - mid, y]]
        for (const [side, px, py] of points) {
          if (!painted[side] || px < 0 || py < 0 || px >= innerWidth || py >= innerHeight) continue
          const top = document.elementFromPoint(px, py)
          if (!top || top === painter || top.contains(painter) || painter.contains(top)) continue
          const style = getComputedStyle(top)
          if (!visible(style.backgroundColor) && sides.every((s) => !(parseFloat(style.getPropertyValue(`border-${s}-width`)) > 0))) continue
          found.push(`${where} has its ${side} edge covered at ${Math.round(px)},${Math.round(py)} by ${named(top)}`)
        }
      }
      if (focused) field.blur()
      return found
    }), { selector, focused })))
  }
  return [...new Set(problems)]
}

/**
 * Boxes whose inner space is uneven. A box is an element that paints its own
 * edge: a border, a ring or shadow, or a fill that differs from what lies
 * behind it; a lit edge alone, a 1px highlight along the top, draws none.
 * Top and bottom are measured from its inner edge to what it paints in its
 * flow (not a hit area or a turning mark's drawing placed over it): text by
 * its glyph box (the font's ascent to descent, so a line's leading counts as
 * space, as the eye reads it); an icon, a picture or a control that paints
 * its own box by its box; a button that paints nothing at rest, such as a
 * ghost or quiet one, by what it draws. Left and right are measured
 * to what its own children lay out in, and only where they reach the trailing
 * edge or sit in the middle: a ragged line's end, or a row's, is not an edge.
 * Each side may differ from its opposite by 1px. A box its row or grid
 * stretches is judged at its own height. Not judged: boxes as large as a page
 * panel, boxes that scroll or clip what they hold, a text box's frame
 * (fieldEdgeProblems has those), switches, whose thumb sits at one end to say
 * on or off, buttons, tabs, segmented controls and pills, whose size
 * controls.md sets, and the boxes `uneven` names.
 */
export async function boxSpacingProblems(page: Page): Promise<string[]> {
  return page.evaluate(() => {
    const visible = (color: string) => color !== 'transparent' && !/(,\s*0|\/\s*0)\)$/.test(color)
    const behind = (el: Element) => {
      for (let up = el.parentElement; up; up = up.parentElement) {
        const fill = getComputedStyle(up).backgroundColor
        if (visible(fill)) return fill
      }
      return getComputedStyle(document.documentElement).backgroundColor
    }
    const paints = (el: Element) => {
      const style = getComputedStyle(el)
      if (visible(style.backgroundColor) && style.backgroundColor !== behind(el)) return true
      if (['top', 'right', 'bottom', 'left'].every((side) => parseFloat(style.getPropertyValue(`border-${side}-width`)) > 0 && visible(style.getPropertyValue(`border-${side}-color`)))) return true
      // A ring or a drop shadow draws the box's edge too; a lit edge alone is too faint to.
      return style.boxShadow !== 'none' && style.boxShadow.split(/,(?![^(]*\))/).some((shadow) => visible(shadow.match(/[a-z-]+\([^)]*\)/)?.[0] ?? '') && !/\) 0px 1px 0px 0px inset$/.test(shadow.trim()))
    }
    const fields = 'input, textarea, select, [contenteditable=true], [role=textbox], [role=combobox], [role=searchbox]'
    const replaced = `svg, img, canvas, video, iframe, ${fields}, [role=progressbar], [role=meter], [role=separator], [role=switch], hr`
    // A tab, a choice, a menu item or a card's title keeps its box as its room, drawn or not; a button that draws no box is read by what it draws.
    const items = '[role=tab], [role=radio], [role=checkbox], [role=menuitem], [role=option], [data-card-open]'
    const pills = 'button, a[data-slot=button], [role=button], [role=tab], [data-slot=state-badge], [data-slot=badge], [data-slot=radio-pills], kbd'
    const hidden = (el: Element) => {
      const box = el.getBoundingClientRect()
      const style = getComputedStyle(el)
      return !el.checkVisibility({ checkOpacity: true, checkVisibilityCSS: true }) || box.width <= 1 || box.height <= 1 || style.clipPath.startsWith('inset(50%') || (style.clip !== 'auto' && style.clip !== '')
    }
    const textRects = (node: Node) => {
      const range = document.createRange()
      range.selectNodeContents(node)
      return [...range.getClientRects()]
    }
    const measure = (box: HTMLElement) => {
      const own = box.getBoundingClientRect()
      const inner = { left: own.left + box.clientLeft, top: own.top + box.clientTop, right: own.left + box.clientLeft + box.clientWidth, bottom: own.top + box.clientTop + box.clientHeight }
      const ink = { top: Infinity, bottom: -Infinity }
      const add = (r: DOMRect) => {
        if (r.width < 1 || r.height < 1 || r.bottom <= inner.top || r.top >= inner.bottom) return
        ink.top = Math.min(ink.top, Math.max(r.top, inner.top))
        ink.bottom = Math.max(ink.bottom, Math.min(r.bottom, inner.bottom))
      }
      const walk = (el: Element) => {
        for (const node of el.childNodes) {
          if (node.nodeType === Node.TEXT_NODE) {
            if (node.textContent?.trim()) textRects(node).forEach(add)
          } else if (node instanceof Element && !hidden(node) && !['absolute', 'fixed'].includes(getComputedStyle(node).position)) {
            if (node.matches(replaced) || node.matches(items) || paints(node)) add(node.getBoundingClientRect())
            else walk(node)
          }
        }
      }
      walk(box)
      const laid = { left: Infinity, right: -Infinity, reach: -Infinity }
      for (const node of box.childNodes) {
        const placed = node instanceof Element && !hidden(node) && !['absolute', 'fixed'].includes(getComputedStyle(node).position)
        const rects = node.nodeType === Node.TEXT_NODE ? (node.textContent?.trim() ? textRects(node) : []) : placed ? [node.getBoundingClientRect()] : []
        for (const r of rects) {
          laid.left = Math.min(laid.left, r.left)
          laid.right = Math.max(laid.right, r.right)
        }
        laid.reach = Math.max(laid.reach, placed ? node.getBoundingClientRect().right : laid.right)
      }
      return {
        own,
        top: ink.top - inner.top,
        bottom: inner.bottom - ink.bottom,
        left: laid.left - inner.left,
        right: inner.right - laid.right,
        empty: ink.top === Infinity,
        ragged: inner.right - parseFloat(getComputedStyle(box).paddingRight) - laid.reach > 1 && !/center/.test(getComputedStyle(box).justifyContent + getComputedStyle(box).textAlign),
      }
    }
    const describe = (el: Element) => {
      const name = el.getAttribute('aria-label') ?? (el.textContent ?? '').trim().replace(/\s+/g, ' ').slice(0, 40)
      const slot = el.getAttribute('data-slot')
      return `${el.tagName.toLowerCase()}${slot ? `[data-slot=${slot}]` : ''}${el.getAttribute('role') ? `[role=${el.getAttribute('role')}]` : ''} "${name}"`
    }
    // Uneven on purpose, each by the design system page that says so.
    const uneven = [
      // chat.md, The composer: the text box sits flush in the shell, with the tray under it.
      '[data-slot=composer]',
      // chat.md, The composer, item 4: the shelf tucks 14px behind the box.
      '[data-slot=composer-shelf]',
      // screens.md, New session, Panel: the task box sits in the panel's top as in a shell, with the stations under it.
      ':has(> [data-slot=launch-box])',
    ].join(', ')
    const problems: string[] = []
    for (const box of document.body.querySelectorAll<HTMLElement>('*')) {
      if (box.matches(replaced) || box.matches(pills) || box.matches(uneven) || box.closest('[aria-hidden=true], [inert], .xterm, .cm-editor') || hidden(box) || !paints(box)) continue
      const own = box.getBoundingClientRect()
      if (own.width < 24 || own.height < 16 || own.width > innerWidth * 0.9 || own.height > innerHeight * 0.8) continue
      const style = getComputedStyle(box)
      if (!/^visible(visible)?$/.test(style.overflowX + style.overflowY) || box.scrollHeight > box.clientHeight + 1 || box.scrollWidth > box.clientWidth + 1) continue
      // The frame a text box draws itself in is the text box's own edge.
      if ([...box.querySelectorAll(fields)].some((field) => { const f = field.getBoundingClientRect(); return f.width * f.height * 4 > own.width * own.height })) continue
      let at = measure(box)
      if (at.empty) continue
      if (Math.abs(at.top - at.bottom) > 1) {
        // At its own height: a row or grid that stretches it gives it room that is the row's.
        const saved = box.getAttribute('style')
        box.style.setProperty('align-self', 'start', 'important')
        box.style.setProperty('flex-grow', '0', 'important')
        if (box.getBoundingClientRect().height < own.height - 1) at = measure(box)
        if (saved === null) box.removeAttribute('style')
        else box.setAttribute('style', saved)
      }
      const found: string[] = []
      if (Math.abs(at.top - at.bottom) > 1) found.push(`top ${at.top.toFixed(1)}px, bottom ${at.bottom.toFixed(1)}px`)
      if (Number.isFinite(at.left) && !at.ragged && Math.abs(at.left - at.right) > 1) found.push(`left ${at.left.toFixed(1)}px, right ${at.right.toFixed(1)}px`)
      if (found.length) problems.push(`${describe(box)} at ${Math.round(own.left)},${Math.round(own.top)} ${Math.round(own.width)}x${Math.round(own.height)}: ${found.join('; ')}`)
    }
    return problems
  })
}

/**
 * Rows that break: every visible flex or grid row with two or more children in the flow, where a child starts on a
 * later line than another ends (wraps), two children's boxes cross (overlaps), or a child reaches past the row's own
 * box (spills, or is cut where the row clips it). A row marked `data-flow` is a group of peers that may wrap on
 * purpose, so only its overlaps and spills count; rows inside an `except` selector are skipped. The chat thread,
 * terminals, editors, charts, hidden children, children a clipping box hides completely and rows of cards are not
 * rows. Each problem names the row's place, its nearest name, its data-slot and its children's words.
 */
export async function rowProblems(page: Page, except: string[] = []): Promise<string[]> {
  return page.evaluate((except) => {
    const problems: string[] = []
    const ignore = ['[role=log]', '.xterm', '.cm-editor', 'svg', 'canvas', '[aria-hidden=true]', ...except].join(', ')
    const visible = (el: Element) => el.checkVisibility({ checkOpacity: true, checkVisibilityCSS: true })
    const words = (node: Node) => (node.textContent ?? '').replace(/\s+/g, ' ').trim().slice(0, 40)
    const place = (el: Element) => {
      const mark = el.closest('[role=dialog], [role=menu], [data-slot=popover-content], aside[aria-label], [role=region][aria-label], header, main, #sidebar')
      return mark ? `${mark.getAttribute('role') ?? mark.tagName.toLowerCase()} "${(mark.getAttribute('aria-label') ?? mark.id).slice(0, 30)}"` : 'page'
    }
    const nameOf = (el: Element) => {
      for (let a: Element | null = el, i = 0; a && i < 6; a = a.parentElement, i++) {
        const label = a.getAttribute('aria-label')
        if (label) return label.slice(0, 40)
      }
      return ''
    }
    // A child an overflow-hidden box hides completely is hidden on purpose: a dropped crumb, a hover action at rest.
    const hiddenByClip = (r: DOMRect, from: Element) => {
      let { left, right, top, bottom } = r
      for (let a: Element | null = from; a && a !== document.body; a = a.parentElement) {
        const style = getComputedStyle(a)
        const x = style.overflowX === 'hidden' || style.overflowX === 'clip'
        const y = style.overflowY === 'hidden' || style.overflowY === 'clip'
        if (!x && !y) continue
        const edge = a.getBoundingClientRect()
        if (x) { left = Math.max(left, edge.left); right = Math.min(right, edge.right) }
        if (y) { top = Math.max(top, edge.top); bottom = Math.min(bottom, edge.bottom) }
        if (right - left < 1 || bottom - top < 1) return true
      }
      return false
    }
    type Kid = { node: Node; r: DOMRect; pulled: boolean }
    const kidsOf = (el: Element): Kid[] => [...el.childNodes].flatMap((k): Kid[] => {
      if (k.nodeType === Node.TEXT_NODE) {
        if (!k.textContent?.trim()) return []
        const range = document.createRange()
        range.selectNodeContents(k)
        const r = range.getBoundingClientRect()
        return r.width >= 1 && r.height >= 1 && !hiddenByClip(r, el) ? [{ node: k, r, pulled: false }] : []
      }
      if (!(k instanceof HTMLElement || k instanceof SVGElement)) return []
      const style = getComputedStyle(k)
      if (style.display === 'none') return []
      if (style.display === 'contents') return kidsOf(k)
      if (style.position === 'absolute' || style.position === 'fixed' || !visible(k)) return []
      const r = k.getBoundingClientRect()
      if (r.width < 1 || r.height < 1 || hiddenByClip(r, el)) return []
      // A stack of avatars overlaps on purpose, drawn with a negative margin.
      return [{ node: k, r, pulled: (parseFloat(style.marginLeft) || 0) < 0 }]
    })
    for (const el of document.body.querySelectorAll<HTMLElement>('*')) {
      if (el.closest(ignore) || !visible(el)) continue
      const style = getComputedStyle(el)
      const flexRow = (style.display === 'flex' || style.display === 'inline-flex') && style.flexDirection.startsWith('row')
      const gridRow = (style.display === 'grid' || style.display === 'inline-grid') && style.gridAutoFlow.startsWith('column')
      if (!flexRow && !gridRow) continue
      const box = el.getBoundingClientRect()
      if (box.width < 1 || box.height < 1) continue
      const kids = kidsOf(el)
      if (kids.length < 2) continue
      // A list of cards or a wall of tiles wraps on purpose.
      if (kids.filter((k) => k.node instanceof HTMLElement && k.node.matches('[data-slot=card], article')).length >= 2) continue
      const said = `${place(el)} "${nameOf(el)}" [${el.dataset.slot ?? el.closest('[data-slot]')?.getAttribute('data-slot') ?? ''}]: ${kids.map((k) => words(k.node) || (k.node as Element).getAttribute?.('aria-label') || `<${(k.node as Element).tagName?.toLowerCase()}>`).slice(0, 8).join(' | ')}`
      const lowest = Math.min(...kids.map((k) => k.r.height))
      const wraps = kids.some((a) => kids.some((b) => a !== b && b.r.top >= a.r.bottom - 1 && Math.abs(b.r.top + b.r.height / 2 - a.r.top - a.r.height / 2) > lowest / 2))
      if (wraps && !el.matches('[data-flow]')) {
        problems.push(`wraps: ${said}`)
        continue
      }
      const crossed = kids.some((a, i) => kids.slice(i + 1).some((b) => {
        if (a.pulled || b.pulled) return false
        return Math.min(a.r.right, b.r.right) - Math.max(a.r.left, b.r.left) > 2 && Math.min(a.r.bottom, b.r.bottom) - Math.max(a.r.top, b.r.top) > 2
      }))
      if (crossed) {
        problems.push(`overlaps: ${said}`)
        continue
      }
      if (['auto', 'scroll'].includes(style.overflowX)) continue
      if (kids.some((k) => k.r.right > box.right + 2 || k.r.left < box.left - 2)) {
        problems.push(`${style.overflowX === 'hidden' || style.overflowX === 'clip' ? 'cut' : 'spills'}: ${said}`)
      }
    }
    return problems
  }, except)
}

export async function composerCoverageProblems(page: Page): Promise<string[]> {
  return page.getByRole('log', { name: 'Chat' }).evaluate((log) => {
    const pane = log.closest<HTMLElement>('[style*="--composer-height"]')!
    const box = pane.querySelector('[data-slot=composer]')!.getBoundingClientRect()
    const problems: string[] = []
    if (log.getBoundingClientRect().bottom < box.bottom) problems.push('Chat stops above the composer')
    const walker = document.createTreeWalker(log, NodeFilter.SHOW_TEXT)
    const range = document.createRange()
    while (walker.nextNode()) {
      range.selectNodeContents(walker.currentNode)
      for (const rect of range.getClientRects()) {
        if (rect.bottom <= box.top || rect.top >= box.bottom) continue
        if ((rect.left < box.left || rect.right > box.right) && getComputedStyle(log).maskImage === 'none') {
          problems.push('Unmasked text beside the composer')
        }
      }
    }
    const width = pane.getBoundingClientRect().width
    for (let node = pane.querySelector('[data-slot=composer]')!.parentElement; node && node !== pane; node = node.parentElement) {
      const style = getComputedStyle(node)
      if (node.getBoundingClientRect().width >= width && (style.backgroundColor !== 'rgba(0, 0, 0, 0)' || style.backgroundImage !== 'none')) {
        problems.push('Painted background across the pane')
      }
    }
    return problems
  })
}
