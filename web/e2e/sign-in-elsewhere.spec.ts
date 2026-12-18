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
  sign_in_refused: 'this server runs scoped sessions, which cannot sign gemini in: its sign-in would run in your terminal, which holds no agent login on this server; only Claude Code and Codex sign in here',
}

for (const width of [390, 1440]) {
  test(`a default sign-in the server keeps out of the dashboard shows the CLI command or the reason at ${width}px`, async ({ page, aether }) => {
    const member = await aether.member('alice')
    await signInAdmin(member, aether.server)
    await page.setViewportSize({ width, height: 844 })
    await page.route('**/api/v1/agent.list', (route) => route.fulfill({ json: { agents: [claude, gemini] } }))
    await page.route('**/api/v1/agent.models', (route) => route.fulfill({ json: { models: [] } }))
    const started: string[] = []
    page.on('websocket', (socket) => started.push(socket.url()))
    page.on('request', (request) => started.push(request.url()))
    const url = new URL(member.url)
    url.searchParams.set('page', 'agents')
    await page.goto(url.toString())

    await page.getByRole('button', { name: 'Sign in to Claude Code' }).click()
    const dialog = page.getByRole('dialog')
    await expect(dialog).toContainText(/Sign in from the CLI with \S+ agent login claude\. This server runs sign-in in a separate sandbox\./)
    await expect(dialog.getByRole('button', { name: /^Start/ })).toHaveCount(0)
    await expect(dialog.locator('.xterm')).toHaveCount(0)
    expect(await dialog.evaluate((root) => root.scrollWidth <= root.clientWidth)).toBe(true)
    await dialog.getByRole('button', { name: 'Close' }).last().click()
    await expect(dialog).toHaveCount(0)

    await page.getByRole('button', { name: 'Sign in to Gemini CLI' }).click()
    await expect(dialog.getByRole('alert')).toContainText(gemini.sign_in_refused)
    await expect(dialog.getByRole('button', { name: /^Start/ })).toHaveCount(0)
    await dialog.getByRole('button', { name: 'Close' }).last().click()

    expect(started.filter((address) => /tab=login-|agent_login=|agent\.login\.(add|api_key)/.test(address))).toEqual([])
  })
}
