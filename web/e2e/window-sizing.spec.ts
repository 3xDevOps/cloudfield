// The update prompts at the desktop shell's normal minimum and in a browser.
// The sidebar says in one row that an update exists;
// its Update opens a dialog holding every prompt that applies. However tall
// the prompts grow, the dialog scrolls inside itself and the app behind it
// stays where it was. A computer not signed in yet shows the same row on its
// sign-in screen.
//
// The member is signed in through the harness, so the app opens on the shell
// and its sidebar. The CLI half of `update.check` is answered on the member's
// own machine, and each test answers it here.

import { readFileSync } from 'node:fs'
import path from 'node:path'

import type { Page } from '@playwright/test'

import { type Cloudfield, expect, test } from './fixtures'
import { repoRoot } from './harness/paths'
import { signInAdmin } from './harness/setup'

/**
 * Read the normal minimum from the shell. A smaller display can still
 * constrain the window below this size.
 */
function minimumWindow(): { width: number; height: number } {
  const zoom = readFileSync(path.join(repoRoot, 'desktop', 'zoom.js'), 'utf8')
  const read = (key: string): number => {
    const found = [...zoom.matchAll(new RegExp(`const ${key} = (\\d+)`, 'g'))]
    // None would mean the shell stopped enforcing a floor at all.
    if (found.length !== 1) {
      throw new Error(`desktop/zoom.js sets ${found.length} ${key} values, expected 1`)
    }
    return Number(found[0][1])
  }
  return { width: read('MIN_WIDTH'), height: read('MIN_HEIGHT') }
}

/** update.check with a release out, in the shape internal/localgw answers. */
function available(over: Record<string, unknown> = {}) {
  return {
    cli: {
      version: 'v0.2.0',
      commit: 'abc1234',
      latest: 'v0.3.0',
      update_available: true,
      asset: 'cloudfield-darwin-arm64',
      release_url: 'https://github.com/cloudfield-ai/cloudfield/releases/tag/v0.3.0',
      dev: false,
      disabled: false,
      can_self_update: true,
      checked_at: '2026-09-08T10:00:00Z',
    },
    server_version: '',
    server_behind: false,
    supervised: true,
    cli_path: '/usr/local/bin/cloudfield',
    // The longest of the three explanations, so the prose above the button is
    // as tall as this prompt ever gets.
    install_method: 'admin-prompt',
    client_update_required: false,
    target_version: 'v0.3.0',
    server_first: false,
    can_self_update: true,
    ...over,
  }
}

/** The dashboard URL of a member the harness signed in. */
async function signedIn(cloudfield: Cloudfield): Promise<string> {
  const alice = await cloudfield.member('alice')
  await signInAdmin(alice, cloudfield.server)
  return alice.url
}

/**
 * Makes the page the desktop app's. The bridge in `desktop/preload.js` makes
 * the SPA add window controls to its header and, because the shell version
 * cannot match the CLI serving it, list the stale-shell prompt above the CLI
 * one.
 */
async function asDesktop(page: Page): Promise<void> {
  await page.addInitScript(() => {
    ;(window as unknown as { cloudfieldDesktop: unknown }).cloudfieldDesktop = {
      platform: 'linux',
      // No release carries this, so the prompt cannot go missing because the
      // build under test happened to match.
      shellVersion: '0.0.0-stale',
      controls: {
        minimize: () => {},
        toggleMaximize: () => {},
        close: () => {},
        isMaximized: () => Promise.resolve(false),
        onMaximizedChange: () => () => {},
      },
    }
  })
  // A CI checkout has no tags, so the gateway under test reports a bare
  // commit, which is not a release and so never makes a shell stale. It
  // reports the release update.check names instead.
  await page.route('**/api/v1/capabilities', async (route) => {
    const response = await route.fetch()
    await route.fulfill({ response, json: { ...(await response.json()), version: 'v0.2.0' } })
  })
}

/** Opens the dashboard as the desktop app does, then the updates dialog from
 * the sidebar's notice row. */
async function openDesktop(page: Page, url: string): Promise<void> {
  await asDesktop(page)
  await page.goto(url)
  const sidebar = page.getByRole('navigation', { name: 'Cloudfield' })
  await expect(sidebar.getByText(/is available/)).toBeVisible()
  await sidebar.getByRole('button', { name: 'Update', exact: true }).click()
  await expect(page.getByText('The desktop app is out of date.')).toBeVisible()
}

/** The opening words of the two prompts a stale desktop shell puts up. */
const prompts = ['The desktop app is out of date.', 'is available.']

/** The same pair once update.apply has answered: the CLI prompt reports
 * what it installed rather than what is on offer. */
const installedPrompts = ['The desktop app is out of date.', 'is installed.']

/** Every prompt's actions are on screen, inside the dialog that holds them. */
async function expectControlsInView(page: Page, headlines: string[] = prompts): Promise<void> {
  const dialog = page.getByRole('dialog', { name: 'Updates' })
  for (const headline of headlines) {
    const prompt = dialog.getByRole('status').filter({ hasText: headline })
    await expect(prompt).toBeVisible()
    for (const control of await prompt.getByRole('button').all()) {
      await control.scrollIntoViewIfNeeded()
      await expect(control).toBeInViewport({ ratio: 1 })
    }
  }
}

/** The app behind the dialog keeps its whole sidebar on screen. The modal
 * hides it from the accessibility tree, so it is found by its id. */
async function expectAppInView(page: Page): Promise<void> {
  await expect(page.locator('#sidebar')).toBeInViewport({ ratio: 1 })
}

const { width, height } = minimumWindow()
test.use({ viewport: { width, height } })

test('window controls survive a move into the narrow layout', async ({ page, cloudfield }) => {
  await asDesktop(page)
  await page.goto(await signedIn(cloudfield))
  await expect(page.getByRole('navigation', { name: 'Main navigation' })).toBeVisible()
  await page.setViewportSize({ width: 640, height: 480 })
  await expect(page.getByRole('navigation', { name: 'Main navigation' }).getByRole('button', { name: 'More' })).toBeVisible()
  await expect(page.getByRole('button', { name: 'Maximize', exact: true })).toBeInViewport({ ratio: 1 })
})

test('the update prompt offers its button where the prompt starts', async ({
  page,
  cloudfield,
}) => {
  await page.route('**/local/v1/update.check', (route) =>
    route.fulfill({ json: available() }),
  )
  // Held open, so the prompt stays in its applying state to be measured.
  let releaseApply = () => {}
  const applyStarted = new Promise<void>((resolve) => {
    releaseApply = resolve
  })
  const held = new Promise<void>((resolve) => page.on('close', () => resolve()))
  await page.route('**/local/v1/update.apply', async (route) => {
    releaseApply()
    await held
    await route.abort()
  })

  await openDesktop(page, await signedIn(cloudfield))

  const button = page.getByRole('button', { name: 'Update now' })
  await expect(button).toBeInViewport({ ratio: 1 })
  await expect(page.getByRole('button', { name: 'Dismiss' }).first()).toBeInViewport({
    ratio: 1,
  })
  await expectControlsInView(page)
  await expectAppInView(page)

  await button.click()
  await applyStarted
  await expect(page.getByRole('button', { name: 'Updating…' })).toBeInViewport({
    ratio: 1,
  })
  await expectControlsInView(page)
})

test('the update prompt keeps its button in place while the app rebuilds', async ({
  page,
  cloudfield,
}) => {
  await page.route('**/local/v1/update.check', (route) =>
    route.fulfill({ json: available() }),
  )
  await page.route('**/local/v1/update.apply', (route) =>
    route.fulfill({
      json: {
        updated: ['/usr/local/bin/cloudfield'],
        version: 'v0.3.0',
        restarting: false,
        rebuilding: true,
      },
    }),
  )
  await page.route('**/local/v1/update.status', (route) =>
    route.fulfill({ json: { phase: 'installing dependencies' } }),
  )

  await openDesktop(page, await signedIn(cloudfield))
  await page.getByRole('button', { name: 'Update now' }).click()
  await expect(page.getByRole('button', { name: 'Rebuilding…' })).toBeInViewport({
    ratio: 1,
  })
  await expectControlsInView(page, installedPrompts)
})

for (const [state, status, detail] of [
  ['fails', 500, 'writing /usr/local/bin/cloudfield: permission denied'],
  ['is cancelled', 403, 'the administrator dialog was dismissed'],
] as const) {
  test(`the update prompt keeps its button in place when the update ${state}`, async ({
    page,
    cloudfield,
  }) => {
    await page.route('**/local/v1/update.check', (route) =>
      route.fulfill({ json: available() }),
    )
    await page.route('**/local/v1/update.apply', (route) =>
      route.fulfill({ status, json: { error: { message: detail } } }),
    )

    await openDesktop(page, await signedIn(cloudfield))
    const button = page.getByRole('button', { name: 'Update now' })
    await button.click()
    // The failure is shown in full, and the button that produced it is still
    // where it was.
    await expect(page.getByText(detail)).toBeVisible()
    await expect(button).toBeInViewport({ ratio: 1 })
    await expectControlsInView(page)
  })
}

test('a long build error cannot hide the prompt underneath it', async ({
  page,
  cloudfield,
}) => {
  // A stress value, not a shape the gateway produces: it records the build's
  // error as one line. The stale-shell prompt prints whatever it gets
  // verbatim, and sits above the prompt carrying Update now, so this is the
  // output that used to push that button out of sight.
  const buildError = Array.from(
    { length: 40 },
    (_, line) => `npm ERR! line ${line}: gyp: build failed with exit status 1`,
  ).join('\n')
  await page.route('**/local/v1/update.check', (route) =>
    route.fulfill({ json: available({ shell_build_error: buildError }) }),
  )

  await openDesktop(page, await signedIn(cloudfield))
  // The seed really did reach the bound: without this the case cannot tell a
  // clamped error from one that was short enough all along. Locate the exact
  // provided text so the assertion does not depend on how it is styled.
  const output = page.getByText(buildError, { exact: true })
  await expect(output).toBeVisible()
  const clamped = await output.evaluate(
    (element) => element.scrollHeight > element.clientHeight,
  )
  expect(clamped).toBe(true)

  // Bounded where it is printed, so however long it runs it cannot scroll the
  // next prompt's controls out of the dialog.
  await expect(page.getByRole('button', { name: 'Update now' })).toBeInViewport({
    ratio: 1,
  })
  await expectAppInView(page)
})

// A browser tab has no minimum: `cloudfield gui` prints a URL and the member can
// make that window any size at all, which is what the desktop shell allowed
// before this ticket. The prompts must keep every action usable rather than
// taking the window over.
test.describe('a short browser window', () => {
  test.use({ viewport: { width: 960, height: 440 } })

  test('keeps the app on screen and the prompt controls where they belong', async ({
    page,
    cloudfield,
  }) => {
    await page.route('**/local/v1/update.check', (route) =>
      route.fulfill({ json: available() }),
    )
    await openDesktop(page, await signedIn(cloudfield))

    // The shell itself survives at this size: the app is not pushed off the
    // bottom, and every prompt action remains measurable and in reach.
    await expect(page.getByRole('button', { name: 'Update now' })).toBeInViewport({
      ratio: 1,
    })
    await expectAppInView(page)
    await expectControlsInView(page)
  })
})

test('the sign-in screen offers the update below the sign-in button, and leaves the logo where it was', async ({
  page,
  cloudfield,
}) => {
  let update = available()
  await page.route('**/local/v1/update.check', (route) => route.fulfill({ json: update }))
  const alice = await cloudfield.member('alice')
  await asDesktop(page)
  await page.goto(alice.url)

  const signIn = page.getByRole('button', { name: 'Sign in with GitHub' })
  const line = page.getByRole('status').filter({ hasText: 'is available' })
  await expect(signIn).toBeInViewport({ ratio: 1 })
  await expect(line).toBeInViewport({ ratio: 1 })
  const button = (await signIn.boundingBox())!
  expect((await line.boundingBox())!.y).toBeGreaterThanOrEqual(button.y + button.height)
  const logo = page.locator('[data-splash-target]')
  const withUpdate = await logo.boundingBox()

  await line.getByRole('button', { name: 'Update', exact: true }).click()
  await expectControlsInView(page)

  update = available({ cli: { ...available().cli, latest: 'v0.2.0', update_available: false } })
  await page.reload()
  await expect(signIn).toBeVisible()
  await expect(line).toHaveCount(0)
  expect(await logo.boundingBox()).toEqual(withUpdate)
})
