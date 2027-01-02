// Agent setup for agents the dashboard has no guided sign-in for: their own
// sign-in runs in a terminal under the step, and a custom agent's install
// does too. Scripts stand in for the agents; the terminals, the containers
// behind them and what agent.list reads are real.

import { readFileSync, writeFileSync } from 'node:fs'
import path from 'node:path'
import type { Locator, Page } from '@playwright/test'

import { type Cloudfield, expect, test } from './fixtures'
import { dockerReachable } from './harness/server'
import { memberID, seedWorkspace } from './harness/setup'

test.skip(!dockerReachable(), 'the Environment terminal needs a reachable Docker daemon')

/** A full-screen agent: it prints no link, and /login saves a login. */
const fullScreenAgent = `#!/bin/sh
trap 'printf "\\033[?1049l"; exit 0' INT
printf '\\033[?1049h\\033[2J\\033[H pi stand-in\\r\\n\\r\\n Not signed in. Type /login to choose a provider.\\r\\n\\r\\n> '
while read -r line; do
	if [ "$line" = /login ]; then
		mkdir -p "$HOME/.pi/agent"
		echo '{"anthropic":{"type":"api_key"}}' > "$HOME/.pi/agent/auth.json"
		printf '\\r\\n Signed in.\\r\\n\\r\\n> '
	fi
done
`

/** An agent that prints a page to open, and ends once `~/approved` or `~/denied` exists. */
const linkAgent = `#!/bin/sh
echo 'To sign in, open https://github.com/login/device and enter ABCD-1234.'
while [ ! -f "$HOME/approved" ]; do
	[ -f "$HOME/denied" ] && { echo 'The sign-in was denied.'; exit 1; }
	sleep 0.1
done
mkdir -p "$HOME/.copilot"
echo '{"logged_in_users":["octocat"]}' > "$HOME/.copilot/config.json"
`

async function agentsPage(page: Page, cloudfield: Cloudfield) {
  const alice = await cloudfield.member('alice')
  await seedWorkspace(alice, cloudfield.server, await cloudfield.seedRepo('project'))
  const id = await memberID(alice)
  await page.goto(alice.url)
  await page.getByRole('button', { name: 'Agents', exact: true }).first().click()
  return { id, home: cloudfield.server.memberHome(id) }
}

const step = (page: Page, name: string) => page.getByRole('region', { name, exact: true })
const rows = (within: Locator) => within.locator('.xterm-rows')

test('a full-screen agent signs in under its step, which goes on once the login is saved', async ({ page, cloudfield }) => {
  const { id, home } = await agentsPage(page, cloudfield)
  cloudfield.installStubNpm(id)
  writeFileSync(path.join(home, 'npm-pi'), fullScreenAgent, { mode: 0o755 })

  await page.getByRole('button', { name: 'Set up pi', exact: true }).click()
  await expect(step(page, 'Sign in')).toContainText('Opens once pi is installed')
  await page.getByRole('button', { name: 'Install pi', exact: true }).click()
  await expect(page.getByRole('button', { name: /^Installed in/ })).toBeVisible({ timeout: 5 * 60_000 })

  const signIn = step(page, 'Sign in')
  await signIn.getByRole('button', { name: 'Sign in to pi', exact: true }).click()
  await expect(rows(signIn)).toContainText('Type /login', { timeout: 60_000 })
  await expect(signIn).toContainText('Use /login in pi to choose a provider.')
  await expect(signIn.locator('.xterm')).toBeInViewport({ ratio: 0.9 })
  await expect(signIn.locator('.xterm-helper-textarea')).toBeFocused()
  await expect(signIn.getByText('Starting the sign-in')).toHaveCount(0)

  // The grip is under the terminal, and dragging it down makes it taller.
  const grip = signIn.getByRole('separator', { name: 'Resize terminal' })
  const before = (await grip.boundingBox())!
  expect(before.y).toBeGreaterThan((await signIn.locator('.xterm').boundingBox())!.y)
  await page.mouse.move(before.x + before.width / 2, before.y + before.height / 2)
  await page.mouse.down()
  await page.mouse.move(before.x + before.width / 2, before.y + before.height / 2 + 60)
  await page.mouse.up()
  await expect(grip).toHaveAttribute('aria-valuenow', '420')
  await grip.focus()
  await page.keyboard.press('ArrowUp')
  await expect(grip).not.toHaveAttribute('aria-valuenow', '420')

  await signIn.locator('.xterm').click()
  await page.keyboard.type('/login')
  await page.keyboard.press('Enter')
  await expect(signIn.getByRole('status')).toContainText('Login found', { timeout: 30_000 })
  await expect(signIn.locator('.xterm')).toHaveCount(0, { timeout: 30_000 })
  await expect(page.getByRole('heading', { name: 'Finish' })).toBeFocused()
  await expect(page.getByRole('list', { name: 'pi status' })).toContainText('Login found')
  await page.getByRole('button', { name: 'Done', exact: true }).click()
  await expect(page.getByRole('button', { name: 'Run pi', exact: true })).toBeVisible()
})

test('a sign-in that prints a page says how it ended, and can be tried again', async ({ page, cloudfield }) => {
  const { id, home } = await agentsPage(page, cloudfield)
  cloudfield.installAgent(id, 'copilot', linkAgent.replace('#!/bin/sh\n', ''))
  await page.reload()

  await page.getByRole('button', { name: /^(Log in|Sign in to) GitHub Copilot CLI$/ }).click()
  const signIn = step(page, 'Sign in')
  await signIn.getByRole('button', { name: 'Sign in to GitHub Copilot CLI', exact: true }).click()
  await expect(rows(signIn)).toContainText('enter ABCD-1234', { timeout: 5 * 60_000 })
  await signIn.getByRole('button', { name: 'Check now' }).click()
  await expect(signIn.getByRole('status')).toContainText('No login found yet.')

  writeFileSync(path.join(home, 'denied'), '')
  await expect(signIn.getByRole('alert')).toContainText('ended, but no login was found in your home')
  await expect(rows(signIn)).toContainText('The sign-in was denied.')

  writeFileSync(path.join(home, 'approved'), '')
  await signIn.getByRole('button', { name: 'Try again' }).click()
  await expect(page.getByRole('heading', { name: 'Finish' })).toBeFocused({ timeout: 60_000 })
})

test('a custom agent installs with its own command, is found where it landed, and needs no login', async ({ page, cloudfield }) => {
  const { home } = await agentsPage(page, cloudfield)
  await page.getByRole('button', { name: 'Add agent…' }).click()
  const form = page.getByRole('form', { name: 'Add agent' })
  await form.getByLabel('Name').fill('weird')
  await expect(form.getByLabel('Command that starts it')).toHaveValue('weird {task}')
  await form.getByRole('button', { name: 'Add agent' }).click()

  const install = step(page, 'Install')
  await install.getByRole('button', { name: 'Find installed command' }).click()
  await expect(install.getByRole('status')).toContainText('~/.local/bin/weird, and there is no such file', { timeout: 5 * 60_000 })

  const command = install.getByLabel('Install command')
  await command.fill('echo no such package >&2; exit 3')
  await install.getByRole('button', { name: 'Run install' }).click()
  await expect(rows(install)).toContainText('no such package', { timeout: 60_000 })
  await install.getByRole('button', { name: 'Stop and change the command' }).click()

  await command.fill(`mkdir -p ~/.cargo/bin && printf '#!/bin/sh\\necho "weird is ready"\\n' > ~/.cargo/bin/weird && chmod +x ~/.cargo/bin/weird`)
  await install.getByRole('button', { name: 'Run install' }).click()
  await expect(install.getByText('weird is installed, but sessions cannot find it yet.')).toBeVisible({ timeout: 60_000 })
  await expect(install.getByText('mkdir -p ~/.local/bin && ln -sf ~/.cargo/bin/weird ~/.local/bin/weird')).toBeVisible()
  await install.getByRole('button', { name: 'Link it' }).click()

  const signIn = step(page, 'Sign in')
  await expect(page.getByRole('heading', { name: 'Sign in' })).toBeFocused({ timeout: 60_000 })
  expect(readFileSync(path.join(home, '.cargo/bin/weird'), 'utf8')).toContain('weird is ready')
  await expect(signIn.getByLabel('Command')).toHaveValue('weird')
  await signIn.getByRole('button', { name: 'Start weird' }).click()
  await expect(rows(signIn)).toContainText('weird is ready', { timeout: 60_000 })
  await signIn.getByRole('button', { name: 'I signed in' }).click()
  await expect(page.getByRole('heading', { name: 'Finish' })).toBeFocused({ timeout: 30_000 })
  await page.getByRole('button', { name: 'Done', exact: true }).click()
  await expect(page.getByRole('button', { name: 'Run weird', exact: true })).toBeVisible()
})
