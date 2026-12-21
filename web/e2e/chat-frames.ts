// What the Chat list shows on each animation frame, for specs about how it
// scrolls.

import type { Page } from '@playwright/test'

export interface ChatFrame {
  list: number
  top: number
  /** The rows' height together. */
  height: number
  /** The list's own height. */
  box: number
}

/** Records the Chat list's scroll offset, content height and own height on every frame; each mounted list gets its own number. */
export const recordChat = (page: Page) => page.evaluate(() => {
  const w = window as unknown as { chatFrames: ChatFrame[]; chatLists: WeakMap<Element, number> }
  w.chatLists ??= new WeakMap()
  w.chatFrames = []
  let next = Date.now()
  const tick = () => {
    const log = document.querySelector('[role="log"][aria-label="Chat"]')
    if (log) {
      if (!w.chatLists.has(log)) w.chatLists.set(log, next++)
      w.chatFrames.push({ list: w.chatLists.get(log)!, top: Math.round(log.scrollTop), height: log.scrollHeight, box: log.clientHeight })
    }
    requestAnimationFrame(tick)
  }
  requestAnimationFrame(tick)
})

export const chatFrames = (page: Page) => page.evaluate(() => (window as unknown as { chatFrames: ChatFrame[] }).chatFrames)
