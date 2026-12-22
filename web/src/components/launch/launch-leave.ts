import { useSyncExternalStore } from 'react'
import { flushSync } from 'react-dom'
import { fieldDraws, type FieldLeave, type FieldRows } from '@/components/stream-field'
import { glideFrom } from '@/lib/flip'
import { prefersReducedMotion } from '@/lib/hooks'
import { play, time, type DurationToken } from '@/lib/motion'
import type { LaunchMode } from '@/lib/types'

/**
 * How New session hands over to the session it launched. `chat`: the session's own message box travels from the
 * page's box to its dock while the current surges off. `terminal`: the page's box folds away, its words are carried to
 * the terminal's prompt line and the current combs into the terminal's rows. `plain`: the page fades.
 */
export type Way = 'chat' | 'terminal' | 'plain'

/** The comb's rows, from the field's own rectangle. */
type Rows = (own: DOMRect) => FieldRows

export type Leave =
  /** The launch was accepted; the page holds still over its session until the session is on screen. */
  | { runID: string; phase: 'handing' }
  /** The page leaves: under the session for `chat`, over it otherwise, shown only over the session's card. */
  | { runID: string; phase: 'leaving'; way: Way; rows?: Rows }

export type LeaveEvent =
  | { type: 'accepted'; runID: string }
  | { type: 'claimed'; way: Way; rows?: Rows }
  /** Played out, or cut short. */
  | { type: 'ended' }

/** A new launch replaces one still leaving, and an end from any state drops it. */
export function next(state: Leave | null, event: LeaveEvent): Leave | null {
  switch (event.type) {
    case 'accepted':
      return { runID: event.runID, phase: 'handing' }
    case 'claimed':
      return state?.phase === 'handing' ? { runID: state.runID, phase: 'leaving', way: event.way, rows: event.rows } : state
    case 'ended':
      return null
  }
}

/**
 * How the session takes over once it shows: a chat once its box and its first message or overview do, a terminal once
 * its rows do, any other session once its card does; under reduced motion the page fades. Null while it waits; `late`,
 * a chat takes over with its box alone, and the page fades over anything else.
 */
export function chooseWay(mode: LaunchMode, reduced: boolean, found: { card: boolean; composer: boolean; loaded: boolean; rows: boolean }, late: boolean): Way | null {
  const shown = mode === 'acp' ? found.composer && (found.loaded || late) : mode === 'tui' ? found.rows : found.card
  if (!shown) return late ? 'plain' : null
  return reduced || mode === 'headless' ? 'plain' : mode === 'acp' ? 'chat' : 'terminal'
}

/** The page's field surges toward the dock, combs into the terminal, or goes with the page. */
export function fieldLeave(state: Leave | null | undefined): FieldLeave | undefined {
  if (state?.phase !== 'leaving') return undefined
  if (state.way === 'chat') return 'surge'
  return state.way === 'terminal' && state.rows ? { comb: state.rows } : undefined
}

/** How long a launched session may take to show before the page simply fades. */
const handWait = 1200

let state: Leave | null = null
/** Counts ended leaves, so the page that comes after one is a fresh form. */
let generation = 0
let snapshot: { leave: Leave | null; generation: number } = { leave: state, generation }
/** Sessions launched from the page: their empty field does not enter again. */
const launched = new Set<string>()
const listeners = new Set<() => void>()

function send(event: LeaveEvent) {
  const was = state
  state = next(state, event)
  if (state === was) return
  if (event.type === 'accepted') launched.add(event.runID)
  if (was && !state) generation++
  snapshot = { leave: state, generation }
  for (const listener of listeners) listener()
}

const subscribe = (listener: () => void) => {
  listeners.add(listener)
  return () => listeners.delete(listener)
}

export function useLaunchLeave() {
  return useSyncExternalStore(subscribe, () => snapshot)
}

/** Whether New session is handing over to a session it launched. */
export function useLaunchHeld() {
  return useSyncExternalStore(subscribe, () => state !== null)
}

/** `landing` while New session hands over to this session, `landed` after; null for a session not launched from the page. */
export function useLanding(runID: string): 'landing' | 'landed' | null {
  return useSyncExternalStore(subscribe, () => (state?.runID === runID ? 'landing' : launched.has(runID) ? 'landed' : null))
}

interface Job {
  runID: string
  mode: LaunchMode
  page: HTMLElement
  shield: HTMLElement
  box: DOMRect
  text: HTMLTextAreaElement | null
  frame: number
  timer: number
  animations: Animation[]
  undo: (() => void)[]
}

let job: Job | null = null

const escape = (event: KeyboardEvent) => {
  if (event.key === 'Escape') endLeave()
}

/**
 * Starts the hand-off from New session's `page` to the session `runID` it launched. The page stays as it is until the
 * session is on screen under it, then leaves the way the session's mode asks. Without a drawn field nothing plays and
 * the page closes at once.
 */
export function beginLeave(page: HTMLElement, runID: string, mode: LaunchMode) {
  const box = page.querySelector<HTMLElement>('[data-slot=launch-box] [data-slot=composer]')
  if (!fieldDraws() || !box) return
  endLeave()
  // The page holds no focus, so the session's box or heading takes it as it would from a closed page.
  if (document.activeElement instanceof HTMLElement && page.contains(document.activeElement)) document.activeElement.blur()
  const shield = document.createElement('div')
  const current: Job = { runID, mode, page, shield, box: box.getBoundingClientRect(), text: page.querySelector('[data-slot=launch-box] textarea'), frame: 0, timer: 0, animations: [], undo: [] }
  job = current
  // Written here, not rendered, so the hand-off never renders the whole form again; a fresh page follows it.
  page.setAttribute('inert', '')
  page.dataset.leaving = 'handing'
  // Held where it is, so the frame changing around the session, as a phone's tab bar going, never moves it.
  const at = page.getBoundingClientRect()
  const pin = { position: 'fixed', left: `${at.left}px`, top: `${at.top}px`, width: `${at.width}px`, height: `${at.height}px` }
  Object.assign(page.style, pin)
  // Inert, the page lets clicks through to the session it hides; this layer takes them until the session shows.
  Object.assign(shield.style, pin, { zIndex: getComputedStyle(page).zIndex })
  page.after(shield)
  current.undo.push(() => shield.remove())
  send({ type: 'accepted', runID })
  window.addEventListener('keydown', escape, true)
  let since = 0
  const look = (now: number) => {
    current.frame = 0
    since ||= now
    if (job === current && !claim(current, now - since >= handWait)) current.frame = requestAnimationFrame(look)
  }
  current.frame = requestAnimationFrame(look)
}

/** Ends the hand-off now: what moves lands, the copy goes and the page closes. */
export function endLeave() {
  const current = job
  job = null
  if (current) {
    cancelAnimationFrame(current.frame)
    clearTimeout(current.timer)
    window.removeEventListener('keydown', escape, true)
    for (const animation of current.animations) animation.finish()
    for (const undo of current.undo) undo()
  }
  if (state) send({ type: 'ended' })
}

function endIn(current: Job, length: DurationToken) {
  current.timer = window.setTimeout(endLeave, time(length))
}

function keep(current: Job, animation: Animation | null) {
  if (animation) current.animations.push(animation)
}

/** Takes the session over once it shows; false while it is not there yet. */
function claim(current: Job, late: boolean): boolean {
  const frame = [...document.querySelectorAll('[data-run-frame]')].find((el) => el.getAttribute('data-run-frame') === current.runID)
  const card = frame?.querySelector<HTMLElement>('[data-slot=chat-card]')
  const composer = card?.querySelector<HTMLElement>('[data-slot=composer]') ?? null
  const rows = card?.querySelector<HTMLElement>('.xterm-rows')
  const loaded = Boolean(card?.querySelector('[data-slot=first-message], [aria-label="Session overview"]'))
  const way = chooseWay(current.mode, prefersReducedMotion(), { card: card !== undefined, composer: composer !== null, loaded, rows: Boolean(rows?.firstElementChild) }, late)
  if (!way) return false
  current.shield.remove()
  if (way === 'plain' || !card) {
    current.page.dataset.leaving = 'plain'
    flushSync(() => send({ type: 'claimed', way }))
    endIn(current, '--duration-200')
    return true
  }
  // The launch takes the place of the card's own rise.
  for (const animation of card.getAnimations()) animation.finish()
  const shown = card.getBoundingClientRect()
  const layer = current.page.getBoundingClientRect()
  const clip = `inset(${shown.top - layer.top}px ${layer.right - shown.right}px ${layer.bottom - shown.bottom}px ${shown.left - layer.left}px round ${getComputedStyle(card).borderTopLeftRadius})`
  if (way === 'chat') chat(current, card, composer!)
  else terminal(current, rows!)
  const { page } = current
  page.dataset.leaving = way
  page.style.clipPath = clip
  // Leaving for a chat, the page goes under the session, whose card it shows through.
  if (way === 'chat') page.style.zIndex = 'auto'
  return true
}

/** The session's box travels from the page's box to its dock with its tools fading in; the words rise into the first message. */
function chat(current: Job, card: HTMLElement, composer: HTMLElement) {
  const to = composer.getBoundingClientRect()
  const head = card.querySelector('[data-slot=pane-header]')?.getBoundingClientRect().bottom ?? card.getBoundingClientRect().top
  const message = textIn(card.querySelector('[data-slot=first-message]'), current.text?.value ?? '')
  // The checkpoints go on in the session, from where the page showed them.
  const track = card.querySelector<HTMLElement>('[data-slot=launch-track]')
  const shown = track && current.page.querySelector<HTMLElement>('[data-slot=launch-track]')
  const start = shown?.getBoundingClientRect()
  const conversation = card.querySelectorAll(`[role=log], [data-slot=session-overview] > ${start ? ':not([data-slot=launch-track])' : '*'}`)
  flushSync(() => send({ type: 'claimed', way: 'chat' }))
  // The card's fill is the page's own, which shows through it while the page leaves under the session; the box starts
  // where the page's box was, which can be past the card's edge, over a panel beside it.
  const slot = card.parentElement
  const was = { fill: card.style.backgroundColor, overflow: card.style.overflow, z: slot?.style.zIndex ?? '' }
  Object.assign(card.style, { backgroundColor: 'transparent', overflow: 'visible' })
  if (slot) slot.style.zIndex = '1'
  current.undo.push(() => {
    Object.assign(card.style, { backgroundColor: was.fill, overflow: was.overflow })
    if (slot) slot.style.zIndex = was.z
  })
  const { box } = current
  keep(current, glideFrom(composer, { left: box.left + (box.width - to.width) / 2, top: box.top + (box.height - to.height) / 2 }, { duration: '--duration-launch-travel', easing: '--ease-standard' }))
  if (track && shown && start) {
    shown.style.visibility = 'hidden'
    // The overview scrolls, and would cut the track where it starts past the card's edge.
    const overview = track.closest('section')
    if (overview) {
      overview.style.overflow = 'visible'
      current.undo.push(() => { overview.style.overflow = '' })
    }
    const end = track.getBoundingClientRect()
    keep(current, glideFrom(track, { left: start.left + (start.width - end.width) / 2, top: start.top }, { duration: '--duration-launch-travel', easing: '--ease-standard' }))
  }
  // The box's tools, and the conversation over the page's heading and options, arrive once those have gone.
  const parts = [...composer.children].flatMap((child, index) => (index ? [child] : [...child.children]))
  const arrive = (part: Element, delay: DurationToken) => keep(current, play(part, [{ opacity: 0 }, { opacity: 1 }], { duration: '--duration-200', easing: '--ease-enter', delay }, { fill: 'backwards' }))
  for (const part of parts) arrive(part, '--duration-150')
  // The checkpoints cross the title's place on their way.
  for (const part of conversation) arrive(part, start ? '--duration-360' : '--duration-150')
  // shortcut: a session whose log is slow to load gets the words aimed at where a one-line message lands; aim at the row once a session shows its task before its log loads.
  // The session's title says a starting session's task, so there the words go where they are.
  const words = rise(current, (copy) => (start ? copy : message ?? { left: to.right - 16 - copy.width, top: head + 34 }))
  if (words && start) keep(current, play(words.copy, [{ opacity: 1 }, { opacity: 0 }], { duration: '--duration-100', easing: '--ease-exit' }, { fill: 'forwards' }))
  else if (words && message) {
    // The words wrap as the message does, so they land on its own lines.
    const wrap = blockOf(message.text).getBoundingClientRect()
    Object.assign(words.copy.style, { maxWidth: `${wrap.width}px`, maxHeight: `${wrap.height}px` })
    // The message's own words show as the copy lands on them.
    let hidden = message.text
    hidden.style.color = 'transparent'
    const land = () => {
      hidden.style.color = ''
      words.copy.remove()
    }
    current.undo.push(land)
    words.flight.finished.then(land, () => {})
    // The message can still settle while the words fly, so they follow it over the last of their flight.
    const follow = window.setTimeout(() => {
      const there = textIn(card.querySelector('[data-slot=first-message]'), current.text?.value ?? '')
      if (!there) return
      hidden.style.color = ''
      hidden = there.text
      hidden.style.color = 'transparent'
      keep(current, play(words.copy, [{ translate: '0 0' }, { translate: `${there.left - message.left}px ${there.top - message.top}px` }], { duration: '--duration-100', easing: '--ease-standard' }, { composite: 'add', fill: 'forwards' }))
    }, time('--duration-launch-rise'))
    current.undo.push(() => clearTimeout(follow))
  } else if (words) fade(current, words.copy)
  endIn(current, '--duration-launch-handoff')
}

/** The page's box folds away, and its words are carried to the terminal's prompt line, turning monospace under a short dip. */
function terminal(current: Job, rows: HTMLElement) {
  const lines = [...rows.children] as HTMLElement[]
  const first = lines[0]!.getBoundingClientRect()
  const block = rows.getBoundingClientRect()
  const cursor = rows.querySelector('.xterm-cursor')
  const at = Math.max(0, cursor ? lines.findIndex((line) => line.contains(cursor)) : 0)
  const mono = getComputedStyle(lines[at] ?? rows)
  const size = Number.parseFloat(mono.fontSize)
  const written = lines.map((line) => (line.textContent?.trim() ? textBox(line) : null))
  const count = Math.min(lines.length, Math.max(written.reduce((last, box, row) => (box ? row : last), -1), at) + 4)
  const start = cursor?.getBoundingClientRect().left ?? block.left
  const words = current.text?.value.trim().split('\n')[0] ?? ''
  // shortcut: a cell is taken as 0.6 of the font size; read xterm's measured cell if the row must end on the exact pixel.
  const end = Math.min(block.right, start + [...words].length * size * 0.6)
  const comb: Rows = (own) => {
    const text: FieldRows['text'] = {}
    written.slice(0, count).forEach((box, row) => {
      if (box) text[row] = [box.left - own.left, box.right - own.left, 0.5]
    })
    if (words) text[at] = [start - own.left, end - own.left, 0.79]
    return { top: first.top + first.height / 2 - own.top, pitch: first.height, count, left: block.left - own.left, right: block.right - own.left, text }
  }
  flushSync(() => send({ type: 'claimed', way: 'terminal', rows: comb }))
  const line = lines[at]?.getBoundingClientRect() ?? first
  const carried = rise(current, () => ({ left: start, top: line.top }), { fontFamily: mono.fontFamily, fontSize: mono.fontSize, lineHeight: `${first.height}px`, color: mono.color })
  // The line is the agent's to print; the words go as they reach it.
  if (carried) fade(current, carried.copy)
  endIn(current, '--duration-field-comb')
}

/**
 * A copy of the page's words, laid over them, rises to `to` once the heading has gone. With `face`, the words change
 * typeface in one step at the bottom of a short dip, so no frame shows two copies.
 */
function rise(current: Job, to: (copy: DOMRect) => { left: number; top: number }, face?: Partial<CSSStyleDeclaration>): { copy: HTMLElement; flight: Animation } | null {
  const text = current.text
  if (!text?.value.trim()) return null
  const style = getComputedStyle(text)
  const rect = text.getBoundingClientRect()
  const px = (value: string) => Number.parseFloat(value) || 0
  const left = rect.left + px(style.borderLeftWidth) + px(style.paddingLeft)
  const top = rect.top + px(style.borderTopWidth) + px(style.paddingTop)
  const copy = document.createElement('div')
  copy.className = 'launch-words'
  copy.setAttribute('aria-hidden', 'true')
  copy.textContent = text.value
  const from = { fontFamily: style.fontFamily, fontSize: style.fontSize, lineHeight: style.lineHeight, color: style.color }
  Object.assign(copy.style, from, {
    left: `${left}px`,
    top: `${top}px`,
    maxWidth: `${text.clientWidth - px(style.paddingLeft) - px(style.paddingRight)}px`,
    maxHeight: `${text.clientHeight - px(style.paddingTop) - px(style.paddingBottom)}px`,
    fontWeight: style.fontWeight,
    letterSpacing: style.letterSpacing,
  })
  document.body.append(copy)
  current.undo.push(() => copy.remove())
  const own = copy.getBoundingClientRect()
  const end = to(own)
  const motion = { duration: '--duration-launch-rise', easing: '--ease-glide', delay: '--duration-100' } as const
  const flight = play(copy, [{ translate: '0 0' }, { translate: `${end.left - own.left}px ${end.top - own.top}px` }], motion, { fill: 'both' })
  keep(current, flight)
  if (face) {
    // The dip runs on the compositor; the typeface changes once, at its bottom.
    keep(current, play(copy, [{ opacity: 1 }, { opacity: 0.3, offset: 0.3 }, { opacity: 1, offset: 0.55 }, { opacity: 1 }], { ...motion, easing: '--ease-linear' }, { fill: 'both' }))
    const swap = window.setTimeout(() => Object.assign(copy.style, face), time('--duration-100') + 0.3 * time('--duration-launch-rise'))
    current.undo.push(() => clearTimeout(swap))
  }
  return { copy, flight }
}

/** The words fade over the last of their flight. */
function fade(current: Job, copy: HTMLElement) {
  keep(current, play(copy, [{ opacity: 1 }, { opacity: 0 }], { duration: '--duration-100', easing: '--ease-standard' }, { extraDelay: time('--duration-launch-rise'), fill: 'forwards' }))
}

/** Where the first line of `words` starts in `row`, and the element that holds it, when the row shows them. */
function textIn(row: Element | null, words: string): { left: number; top: number; text: HTMLElement } | null {
  const line = words.trim().split('\n')[0]
  if (!row || !line) return null
  const walker = document.createTreeWalker(row, NodeFilter.SHOW_TEXT)
  for (let node = walker.nextNode(); node; node = walker.nextNode()) {
    if (!node.textContent?.includes(line) || !node.parentElement) continue
    const box = textBox(node)
    return { left: box.left, top: box.top, text: node.parentElement }
  }
  return null
}

/** The nearest element that lays out the lines `el` sits in. */
function blockOf(el: HTMLElement): HTMLElement {
  return getComputedStyle(el).display === 'inline' && el.parentElement ? blockOf(el.parentElement) : el
}

function textBox(node: Node): DOMRect {
  const range = document.createRange()
  range.selectNodeContents(node)
  return range.getBoundingClientRect()
}
