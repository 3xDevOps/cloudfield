import type { Locator, Page } from '@playwright/test'

/** Clicks a line of terminal output. xterm asks for a line's links when the
 * pointer reaches the line and applies the answer on the next move, so this
 * moves twice before it clicks. */
export async function clickOutput(page: Page, rows: Locator, text: string) {
  const box = (await rows.locator('> div').filter({ hasText: text }).first().boundingBox())!
  const y = box.y + box.height / 2
  await page.mouse.move(box.x + 12, y)
  await page.mouse.move(box.x + 16, y)
  await page.mouse.click(box.x + 16, y)
}
