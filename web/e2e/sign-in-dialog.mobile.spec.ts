import { agentLabels } from '../src/routes/agents/labels'
// The sign-in dialog at phone width: a full-height sheet whose actions stay
// at the bottom, above the keyboard, and whose terminal text a person can
// select and copy, as a device code must be. The sign-in runs the stand-in
// `claude` in a container of its own; see sign-in.ts.

import { expect, type Locator, type Page } from '@playwright/test'

import { dockerReachable } from './harness/server'
import { test } from './mobile'
import { chooseKind, claudeRow, expectLink, memberWithStandIn, openAgents, pasteCode, signInDialog } from './sign-in'

test.skip(!dockerReachable(), 'a sign-in runs in a container of its own')

test.use({ colorScheme: 'dark' })

const keyboard = 300

/** With a keyboard covering the bottom (iOS shrinks only the visual viewport), `field` and `action` stay above it. */
async function aboveKeyboard(page: Page, field: Locator, action: Locator) {
  await field.focus()
  const top = page.viewportSize()!.height - keyboard
  // useKeyboardInset rewrites the property on each visualViewport change, so every attempt writes it again.
  await expect.poll(async () => {
    await page.evaluate((inset) => document.documentElement.style.setProperty('--keyboard-inset', `${inset}px`), keyboard)
    const boxes = [await field.boundingBox(), await action.boundingBox()]
    return Math.max(...boxes.map((box) => (box ? box.y + box.height : Infinity)))
  }).toBeLessThanOrEqual(top)
  await page.evaluate(() => document.documentElement.style.setProperty('--keyboard-inset', '0px'))
}

/** The scrolling boxes in `dialog` that hold wider content than they show, which shifts or clips the step sideways. */
function sidewaysOverflow(dialog: Locator) {
  return dialog.evaluate((root) => [root, ...root.querySelectorAll('*')]
    .filter((el) => ['auto', 'scroll'].includes(getComputedStyle(el).overflowX) && el.scrollWidth > el.clientWidth)
    .map((el) => `${el.tagName.toLowerCase()}.${el.className}: ${el.scrollWidth} > ${el.clientWidth}`))
}

test('adds a login from a full-height sheet whose terminal text can be selected and copied, and returns to it with its link', async ({ page, context, cloudfield }) => {
  await context.grantPermissions(['clipboard-read', 'clipboard-write'])
  const alice = await memberWithStandIn(cloudfield, 'alice')
  await openAgents(page, alice)
  const add = claudeRow(page).getByRole('button', { name: agentLabels.addLogin })
  await expect(add).toBeVisible()
  expect(await add.evaluate((button) => Number.parseFloat(getComputedStyle(button, '::after').height))).toBe(44)
  await add.tap()
  const dialog = signInDialog(page)
  const viewport = page.viewportSize()!
  // The sheet slides up as it opens, so its box is read once it has landed.
  await expect.poll(async () => (await dialog.boundingBox())?.y ?? Infinity).toBeLessThanOrEqual(1)
  const box = (await dialog.boundingBox())!
  expect(Math.round(box.y + box.height)).toBeGreaterThanOrEqual(viewport.height - 1)

  const start = dialog.getByRole('button', { name: 'Start sign-in' })
  const startBox = (await start.boundingBox())!
  expect(startBox.y + startBox.height).toBeGreaterThan(viewport.height - 100)
  const name = dialog.getByRole('textbox', { name: 'Name' })
  await name.fill('phone')
  await chooseKind(dialog, 'Anthropic Console')
  for (const width of [360, 390, 430]) {
    await page.setViewportSize({ width, height: viewport.height })
    await expect.poll(() => sidewaysOverflow(dialog), `at ${width}px`).toEqual([])
  }
  await page.setViewportSize(viewport)
  await chooseKind(dialog, 'Claude subscription')
  await aboveKeyboard(page, name, start)
  await start.click()
  await expect(dialog.getByRole('heading', { name: 'Sign in to phone' })).toBeVisible()
  await expectLink(dialog)
  const code = dialog.getByRole('textbox', { name: 'Paste code' })
  const rows = dialog.locator('.xterm-rows')
  await aboveKeyboard(page, code, dialog.getByRole('button', { name: 'Close' }).last())

  // A keyboard that shrinks the layout viewport (Android) leaves the terminal shorter: its key bar goes while the field
  // has focus, and its last rows, the prompt among them, stay in view.
  await code.focus()
  await page.setViewportSize({ width: 390, height: 544 })
  await expect(dialog.getByRole('toolbar', { name: 'Terminal keys' })).toHaveCount(0)
  const screenBox = dialog.locator('.xterm-screen')
  await expect.poll(async () => {
    const prompt = await rows.getByText('Paste code here if prompted').boundingBox()
    const shown = await screenBox.boundingBox()
    return !!prompt && !!shown && prompt.y >= shown.y && prompt.y + prompt.height <= Math.min(shown.y + shown.height, 544)
  }).toBe(true)
  await expect(dialog.getByRole('button', { name: 'Close' }).last()).toBeInViewport()
  await page.setViewportSize(viewport)
  await code.blur()
  await expect(dialog.getByRole('toolbar', { name: 'Terminal keys' })).toBeVisible()

  // The xterm screen above the text rows takes the pointer, so select by position.
  const opening = rows.getByText(/Opening/).first()
  // The terminal redraws its rows after the viewport grows back.
  await expect(opening).toBeVisible()
  // A refit after the viewport change can still clear a selection made just before it, so select and copy again until it holds.
  await expect(async () => {
    const word = (await opening.boundingBox())!
    await page.mouse.move(word.x + 1, word.y + word.height / 2)
    await page.mouse.down()
    await page.mouse.move(word.x + word.width - 1, word.y + word.height / 2, { steps: 5 })
    await page.mouse.up()
    await dialog.getByRole('button', { name: 'Terminal tools', exact: true }).click()
    await page.getByRole('menuitem', { name: 'Copy selection' }).click()
    expect(await page.evaluate(() => navigator.clipboard.readText())).toMatch(/Opening/)
  }).toPass({ timeout: 20_000 })

  // Returning reattaches to a sign-in that printed its link long before.
  await dialog.getByRole('button', { name: 'Close' }).last().click()
  await expect(dialog).toBeHidden()
  await claudeRow(page).getByRole('button', { name: 'Return to the sign-in' }).click()
  await expect(dialog.getByRole('heading', { name: 'Sign in to phone' })).toBeVisible()
  await expectLink(dialog)

  await pasteCode(dialog, 'sub-phone')
  await expect(dialog.getByRole('heading', { name: 'Added phone' })).toBeVisible({ timeout: 60_000 })
  const done = (await dialog.getByRole('button', { name: 'Done' }).boundingBox())!
  expect(done.y + done.height).toBeGreaterThan(viewport.height - 100)
  await dialog.getByRole('button', { name: 'Done' }).tap()
  await claudeRow(page).getByRole('button', { name: /^Manage logins, / }).tap()
  await expect(page.getByRole('heading', { name: 'Claude Code logins' })).toBeInViewport()
  const logins = page.getByRole('region', { name: 'Claude Code logins' })
  await expect(logins.getByRole('listitem', { name: 'Login phone' }).getByRole('switch', { name: 'Automatic' })).toBeVisible()
  const footer = logins.getByRole('button', { name: agentLabels.addLogin })
  await expect(footer).toBeVisible()
  expect(await footer.evaluate((button) => Number.parseFloat(getComputedStyle(button, '::after').height))).toBe(44)
  await footer.tap()
  await expect(dialog.getByRole('textbox', { name: 'Name' })).toBeEditable()
})
