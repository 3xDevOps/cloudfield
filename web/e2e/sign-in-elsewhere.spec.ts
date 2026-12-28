// A server may sign a default login in in a sandbox the CLI starts, or
// nowhere (agent.list's sign_in_sandbox and sign_in_refused). The dialog
// then gives the command or the server's reason, and starts nothing. The
// server under test does neither, so agent.list is planted.

import { expect, test } from './fixtures'
import { signInAdmin } from './harness/setup'

test.use({ colorScheme: 'dark' })

const claude = {
  name: 'claude', display_name: 'Claude Code', source: 'shipped', installed: true, login_found: false,
  login_command: 'claude auth login', console_login_command: 'claude auth login --console', sign_in_sandbox: true,
}
const gemini = {
  name: 'gemini', display_name: 'Gemini CLI', source: 'shipped', installed: true, login_found: false, login_command: 'NO_BROWSER=true gemini',
  sign_in_refused: 'scoped_sign_in: This server supports sign-in only for Claude Code and Codex.',
}

for (const width of [390, 1440]) {
  test(`a default sign-in the server keeps out of the dashboard shows the CLI command or the reason at ${width}px`, async ({ page, cloudfield }) => {
    const member = await cloudfield.member('alice')
    await signInAdmin(member, cloudfield.server)
    await page.setViewportSize({ width, height: 844 })
    await page.route('**/api/v1/agent.list', (route) => route.fulfill({ json: { agents: [claude, gemini] } }))
    await page.route('**/api/v1/agent.models', (route) => route.fulfill({ json: { models: [] } }))
    const started: string[] = []
    page.on('websocket', (socket) => started.push(socket.url()))
    page.on('request', (request) => started.push(request.url()))
    const url = new URL(member.url)
    url.searchParams.set('page', 'agents')
    await page.goto(url.toString())

    // The refused agent is neither ready nor one sign-in away.
    await expect(page.getByRole('heading', { name: '2 need attention' })).toBeVisible()
    await expect(page.getByRole('button', { name: /^Sign in( again)? to Gemini CLI$/ })).toHaveCount(0)

    await page.getByRole('button', { name: 'Sign in to Claude Code' }).click()
    const dialog = page.getByRole('dialog', { name: 'Sign in to Claude Code' })
    await expect(dialog).toContainText('Run this command in your terminal to sign in.')
    const command = dialog.getByLabel('Sign-in command', { exact: true })
    await expect(command).toHaveText(/^\S+ agent login claude$/)
    const typed = (await command.textContent())!
    // One line, whole, at this width: no wrap and nothing scrolled out of view.
    const box = await command.evaluate((el) => {
      const range = document.createRange()
      range.selectNodeContents(el)
      return { lines: range.getClientRects().length, clipped: el.scrollWidth > el.clientWidth }
    })
    expect(box).toEqual({ lines: 1, clipped: false })
    await page.context().grantPermissions(['clipboard-read', 'clipboard-write'])
    await dialog.getByRole('button', { name: 'Copy sign-in command' }).click()
    await expect(dialog.getByRole('button', { name: 'Copied' })).toBeVisible()
    expect(await page.evaluate(() => navigator.clipboard.readText())).toBe(typed)
    await expect(dialog.getByRole('button', { name: /^Start/ })).toHaveCount(0)
    await expect(dialog.locator('.xterm')).toHaveCount(0)
    expect(await dialog.evaluate((root) => root.scrollWidth <= root.clientWidth)).toBe(true)
    await dialog.getByRole('button', { name: 'Close' }).last().click()
    await expect(dialog).toHaveCount(0)

    await page.getByRole('button', { name: 'See why Gemini CLI sign-in is unavailable' }).click()
    const refused = page.getByRole('dialog', { name: 'Gemini CLI sign-in is unavailable' })
    await expect(refused.getByRole('alert')).toHaveText(gemini.sign_in_refused)
    await expect(refused.getByRole('alert').locator('.font-code')).toHaveCount(0)
    await expect(refused.getByLabel('Sign-in command', { exact: true })).toHaveCount(0)
    await expect(refused.getByRole('button', { name: /^Start/ })).toHaveCount(0)
    expect(await refused.evaluate((root) => root.scrollWidth <= root.clientWidth)).toBe(true)
    await refused.getByRole('button', { name: 'Close' }).last().click()
    await expect(refused).toHaveCount(0)

    expect(started.filter((address) => /tab=login-|agent_login=|agent\.login\.(add|api_key)/.test(address))).toEqual([])
  })
}
