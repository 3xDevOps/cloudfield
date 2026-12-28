// Escape: Radix dismisses dialogs from a capturing document listener without
// stopping propagation, so the same Escape reaches the shell's window keydown.
// jsdom does not reproduce that ordering.
//
// Focus: unit tests only assert class strings; this resolves the computed
// outline and background to painted pixels.

import type { Locator, Page } from '@playwright/test'

import { type Cloudfield, expect, test } from './fixtures'
import { dockerReachable } from './harness/server'
import { memberID, signInAdmin } from './harness/setup'
import { SessionViews } from './pages/session-views'
import { OnboardingWizard } from './pages/wizard'

/** The seed repository's own script, from the run checkout mounted at /workspace. */
const agentShim = 'sh /workspace/agent.sh'

const task = 'write the result file'

test.skip(!dockerReachable(), 'a session needs a reachable Docker daemon')

async function openFirstRun(page: Page, cloudfield: Cloudfield): Promise<void> {
  const alice = await cloudfield.member('alice')
  const repo = await cloudfield.seedRepo('project')

  await signInAdmin(alice, cloudfield.server)
  const wizard = await OnboardingWizard.open(page, alice.url)
  await wizard.repository.createFromClone('project')
  await wizard.repository.addRemote(repo)
  await wizard.repository.push().click()
  await expect(wizard.repository.section).toContainText('Pushed main to cloudfield')
  await wizard.repository.continue().click()
  cloudfield.installAgent(await memberID(alice), 'claude', agentShim)
  await wizard.agent.skip().click()
  await wizard.expectStep('First session')
  await wizard.firstRun.launch('claude', task)

  await expect(page.getByRole('heading', { name: task, exact: true })).toBeVisible()
  // The fake agent waits for input, so the run stays Working.
  await expect(page.locator('.xterm-rows:not([data-cloudfield-frozen-view] *)')).toContainText('agent-ready')
  await expect(page.locator('header').filter({ hasText: task })).toContainText('Working')
}

async function closeFirstRun(page: Page): Promise<void> {
  const header = page.locator('header').filter({ hasText: task })
  await expect(header).toContainText('Working')
  await header.getByRole('button', { name: 'More', exact: true }).click()
  await page.getByRole('menuitem', { name: 'Close session…', exact: true }).click()
  const dialog = page.getByRole('dialog', { name: 'Close this session?' })
  await expect(dialog).toBeVisible()
  await dialog.getByRole('button', { name: 'Close as merged', exact: true }).click()
  await expect(dialog).toHaveCount(0)
  await expect(header).toContainText('Merged')
  await expect(page.getByRole('complementary', { name: 'Session details' })).toContainText('Last reasonClosed')
  await expect(dialog).toHaveCount(0)
}

interface Indicator {
  outlineStyle: string
  outlineWidth: number
  /** Painted RGBA bytes. */
  outline: number[]
  background: number[]
}

async function indicator(el: Locator): Promise<Indicator> {
  return el.evaluate((node: HTMLElement) => {
    /** The colours painted over one another, first one at the bottom. */
    const paint = (...colors: string[]): number[] => {
      const canvas = document.createElement('canvas')
      canvas.width = canvas.height = 1
      const ctx = canvas.getContext('2d')!
      for (const color of colors) {
        ctx.fillStyle = color
        ctx.fillRect(0, 0, 1, 1)
      }
      return Array.from(ctx.getImageData(0, 0, 1, 1).data)
    }

    // A translucent fill, such as a selected row's, shows what lies under it: stack the fills up to the first opaque one.
    const fills: string[] = []
    for (let behind: HTMLElement | null = node; behind; behind = behind.parentElement) {
      const fill = getComputedStyle(behind).backgroundColor
      fills.unshift(fill)
      if (paint(fill)[3] === 255) break
    }
    const background = paint(...fills)

    const style = getComputedStyle(node)
    return {
      outlineStyle: style.outlineStyle,
      outlineWidth: Number.parseFloat(style.outlineWidth),
      outline: paint(style.outlineColor),
      background,
    }
  })
}

/** WCAG relative luminance, from painted sRGB bytes. */
function luminance([r, g, b]: number[]): number {
  const channel = (v: number) => {
    const c = v / 255
    return c <= 0.03928 ? c / 12.92 : ((c + 0.055) / 1.055) ** 2.4
  }
  return 0.2126 * channel(r) + 0.7152 * channel(g) + 0.0722 * channel(b)
}

function contrast(a: number[], b: number[]): number {
  const [light, dark] = [luminance(a), luminance(b)].sort((x, y) => y - x)
  return (light + 0.05) / (dark + 0.05)
}

// Chromium's fallback focus ring is `auto` at 1px, so anything looser than
// this stays green with the app's indicator deleted.
function expectVisibleFocus(what: string, seen: Indicator): void {
  expect(seen.outlineStyle, `${what}: outline-style`).toBe('solid')
  expect(seen.outlineWidth, `${what}: outline-width`).toBeGreaterThanOrEqual(2)
  // WCAG 1.4.11 asks 3:1 of a focus indicator against what it sits on.
  expect(
    contrast(seen.outline, seen.background),
    `${what}: outline contrast`,
  ).toBeGreaterThanOrEqual(3)
}

test('Escape closes a dialog on a run without leaving the run', async ({
  page,
  cloudfield,
}) => {
  await openFirstRun(page, cloudfield)

  // The shortcut stands down inside the terminal, which takes focus on mount.
  await page.getByRole('heading', { name: task, exact: true }).focus()
  await page.keyboard.press('?')

  const dialog = page.getByRole('dialog', { name: 'Keyboard shortcuts' })
  await expect(dialog).toBeVisible()

  await page.keyboard.press('Escape')

  await expect(dialog).toHaveCount(0)
  const views = new SessionViews(page)
  await views.expectShown('Terminal')
  await expect(page.getByRole('heading', { name: task, exact: true })).toBeVisible()

  await closeFirstRun(page)

  // Proves the shell shortcut registered at all.
  await page.keyboard.press('Escape')
  await expect(page.getByRole('heading', { name: 'Home', exact: true })).toBeVisible()
  await expect(views.tabs).toHaveCount(0)
})

test('Escape closes the footer menu without leaving the run', async ({
  page,
  cloudfield,
}) => {
  await openFirstRun(page, cloudfield)

  // The shortcut stands down inside the terminal, which takes focus on mount.
  await page.getByRole('heading', { name: task, exact: true }).focus()

  await page.getByRole('navigation', { name: 'Cloudfield' }).getByRole('button', { name: /, Live$/ }).click()
  const menu = page.getByRole('menu')
  await expect(menu).toBeVisible()

  await page.keyboard.press('Escape')

  await expect(menu).toHaveCount(0)
  await expect(page.getByRole('heading', { name: task, exact: true })).toBeVisible()

  await closeFirstRun(page)

  // Proves the shell shortcut registered at all.
  await page.keyboard.press('Escape')
  await expect(page.getByRole('heading', { name: 'Home', exact: true })).toBeVisible()
})

test('keyboard focus paints a visible outline on the shell controls', async ({
  page,
  cloudfield,
}) => {
  await openFirstRun(page, cloudfield)

  // `:focus-visible` follows the last input, and the wizard used the mouse, so
  // a scripted focus() does not match in Chromium. Every focus ends on a key press,
  // after a Tab: outlines also need one since the last pointer press.
  await page.keyboard.press('Tab')
  // Tab enters the Main view tab on its current part.
  const view = new SessionViews(page).tabs.getByRole('tab', { selected: true })
  await view.focus()
  await page.keyboard.press('Shift+Tab')
  await page.keyboard.press('Tab')
  await expect(view).toBeFocused()
  expectVisibleFocus('the main view tab', await indicator(view))
  const row = page
    .getByRole('navigation', { name: 'Cloudfield' }).getByRole('region', { name: 'Sessions' })
    .getByRole('button', { name: new RegExp(task) })
  await row.focus()
  await page.keyboard.press('Shift+Tab')
  await page.keyboard.press('Tab')
  await expect(row).toBeFocused()
  expectVisibleFocus('the sidebar session row', await indicator(row))

  const surfaces = page.getByRole('navigation', { name: 'Main navigation' })
  const home = surfaces.getByRole('button', { name: 'Home', exact: true })
  await surfaces.getByRole('button', { name: /^Review/ }).focus()
  await page.keyboard.press('Tab')
  const agents = surfaces.getByRole('button', { name: 'Agents', exact: true })
  await expect(agents).toBeFocused()
  expectVisibleFocus('the Agents navigation button', await indicator(agents))

  await closeFirstRun(page)
  await page.keyboard.press('Escape')

  // Mouse focus must not outline, or the checks above pass on an always-outlined control.
  await home.click()
  await expect(home).toBeFocused()
  expect((await indicator(home)).outlineStyle).toBe('none')

  // Nor may any other key followed by a scripted focus move, as when Enter sends.
  await page.keyboard.press('Shift')
  await agents.focus()
  expect((await indicator(agents)).outlineStyle).toBe('none')
})

test('resizing the sidebar follows the pointer delta and keeps minimum controls reachable', async ({
  page,
  cloudfield,
}) => {
  await page.setViewportSize({ width: 1280, height: 720 })
  await openFirstRun(page, cloudfield)

  const sidebar = page.locator('#sidebar')
  const separator = page.getByRole('separator', { name: 'Resize sidebar' })
  const before = await sidebar.boundingBox()
  const handle = await separator.boundingBox()
  if (!before || !handle) {
    throw new Error('sidebar splitter did not render')
  }

  const startX = handle.x + handle.width / 2
  const startY = handle.y + handle.height / 2
  await page.mouse.move(startX, startY)
  await page.mouse.down()
  await page.mouse.move(startX + 1, startY)
  await expect
    .poll(async () => (await sidebar.boundingBox())?.width ?? 0)
    .toBe(before.width + 1)
  await page.mouse.up()

  const after = await sidebar.boundingBox()
  if (!after) throw new Error('sidebar disappeared after resize')
  expect(after.x).toBe(before.x)

  await separator.focus()
  await page.keyboard.press('Home')
  const minimumWidth = Number(await separator.getAttribute('aria-valuemin'))
  await expect(separator).toHaveAttribute('aria-valuenow', String(minimumWidth))
  await expect
    .poll(async () => (await sidebar.boundingBox())?.width ?? 0)
    .toBe(minimumWidth)

  const minimum = await sidebar.boundingBox()
  if (!minimum) throw new Error('minimum-width sidebar did not render')
  for (const control of [
    sidebar.getByRole('button', { name: 'Search', exact: true }),
    sidebar.getByRole('button', { name: 'New session', exact: true }),
    sidebar.getByRole('combobox', { name: 'Session owner' }),
  ]) {
    const box = await control.boundingBox()
    if (!box) throw new Error('a minimum-width sidebar control did not render')
    expect(box.x).toBeGreaterThanOrEqual(minimum.x)
    expect(box.x + box.width).toBeLessThanOrEqual(minimum.x + minimum.width)
  }
  await closeFirstRun(page)
})
