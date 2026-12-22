// New session's options stand on the page as three named stations, Where,
// Agent and Guardrails, at desktop and phone width: no choice waits behind a
// More options control, mode, sandbox access and New or Continue each change
// with one press, another agent leaves the message box where it was, no row
// breaks onto a second line, and the stations keep three columns beside a
// sidebar at 1100px.

import { expect, test } from './fixtures'
import { memberID, seedWorkspace } from './harness/setup'
import { rowProblems } from './layout-scan'
import { open } from './rows-one-line'

for (const { width, height } of [{ width: 1440, height: 900 }, { width: 1100, height: 720 }, { width: 390, height: 844 }]) {
  test(`New session's options take one press at ${width}px`, async ({ page, aether }) => {
    await page.setViewportSize({ width, height })
    const alice = await aether.member('alice')
    await seedWorkspace(alice, aether.server, await aether.seedRepo('project'))
    const id = await memberID(alice)
    aether.installClaudeACPMock(id)
    await aether.installACPMock(alice, id)

    await page.goto(alice.url)
    await page.getByRole('navigation', { name: width < 768 ? 'Main navigation' : 'Cloudfield' }).getByRole('button', { name: 'New session', exact: true }).click()
    const launch = page.getByRole('region', { name: 'New session' })
    const [where, agent, guardrails] = ['Where', 'Agent', 'Guardrails'].map((name) => launch.getByRole('group', { name: new RegExp(`^${name}$`, 'i') }))
    const agents = agent.getByRole('radiogroup', { name: 'Agent', exact: true })
    const claude = agents.getByRole('radio', { name: 'Claude Code', exact: true })
    const mock = agents.getByRole('radio', { name: 'mock', exact: true })
    await expect(mock).toBeEnabled()

    await expect(launch.getByRole('button', { name: /more options/i })).toHaveCount(0)
    // Beside a sidebar at 1100px the stations still stand in three columns.
    const tops = await Promise.all([where, agent, guardrails].map(async (station) => (await station.boundingBox())!.y))
    expect(new Set(tops).size, `${width}px station tops ${tops}`).toBe(width < 768 ? 3 : 1)
    for (const control of [
      where.getByRole('radiogroup', { name: 'Session branch' }),
      where.getByRole('textbox', { name: 'New branch name' }),
      agents,
      agent.getByRole('combobox', { name: 'Model' }),
      agent.getByRole('radiogroup', { name: 'Mode', exact: true }),
      guardrails.getByRole('radiogroup', { name: 'Sandbox access' }),
      guardrails.getByRole('radiogroup', { name: 'Permission prompts' }),
      guardrails.getByRole('checkbox', { name: 'Subsessions' }),
      guardrails.getByRole('button', { name: /^Session limits/ }),
    ]) await expect(control).toBeVisible()

    await claude.click()
    await expect(claude).toBeChecked()
    // The stations rise in after the box, and Claude Code's model and logins fill in from live reads.
    await page.waitForTimeout(1500)
    expect.soft(await rowProblems(page, open), `${width}px with Claude Code`).toEqual([])

    for (const [station, group, choice] of [[agent, 'Mode', 'Standard'], [guardrails, 'Sandbox access', 'Isolated'], [where, 'Session branch', 'Continue']] as const) {
      const radio = station.getByRole('radiogroup', { name: group, exact: true }).getByRole('radio', { name: choice, exact: true })
      await expect(radio).not.toBeChecked()
      await radio.click()
      await expect(radio).toBeChecked()
    }
    await expect(page.getByRole('listbox').or(page.getByRole('dialog'))).toHaveCount(0)
    await expect(where.getByRole('button', { name: 'Starting point: on main' })).toBeVisible()
    await expect(where.getByRole('textbox', { name: 'New branch name' })).toHaveCount(0)

    const box = launch.getByLabel('Task')
    const top = async () => (await box.boundingBox())!.y
    const before = await top()
    await mock.click()
    await expect(mock).toBeChecked()
    await page.waitForTimeout(800)
    expect(await top()).toBe(before)
    expect.soft(await rowProblems(page, open), `${width}px with mock`).toEqual([])
  })
}
