#!/usr/bin/env bun
// Feature 1 of features/launch-session.md, driven through the dashboard:
// launch a session on the mock agent, watch its first reply and one full
// turn, then check the run from the API and the CLI.
// Run: control-cloudfield drive <run> drives/launch-session.ts [--viewport phone]

export default async function ({ page, open, step, shot, rpc, cli, note, expect, viewport, state }) {
  // A new name per drive, so a re-run on the same instance finds only its own session.
  const task = `${viewport === 'phone' ? 'Summarize the README from a phone' : 'Summarize the README'} ${Date.now().toString(36)}`

  await step('open the dashboard', async () => {
    await open()
    const nav = viewport === 'phone' ? 'Main navigation' : 'Cloudfield'
    await expect(page.getByRole('navigation', { name: nav }).getByRole('button', { name: 'New session' })).toBeVisible({ timeout: 30_000 })
  })

  const dialog = page.getByRole('dialog', { name: 'New session' })
  await step('open New session', async () => {
    if (viewport === 'phone') {
      await page.getByRole('navigation', { name: 'Main navigation' }).getByRole('button', { name: 'New session' }).tap()
      await expect(dialog.getByRole('combobox', { name: 'Agent' })).toHaveText('mock')
      await expect(dialog.getByRole('button', { name: 'More options · Enhanced' })).toBeVisible()
    } else {
      await page.getByRole('navigation', { name: 'Cloudfield' }).getByRole('button', { name: 'New session' }).click()
      await expect(dialog.getByRole('radiogroup', { name: 'Agent' }).getByRole('radio', { name: 'mock' })).toBeChecked()
      await expect(dialog.getByRole('radiogroup', { name: 'Mode' }).getByRole('radio', { name: 'Enhanced' })).toBeChecked()
    }
    await dialog.getByLabel('Task').fill(task)
  })
  await shot('launch-form')

  await step('launch', async () => {
    const launchButton = dialog.getByRole('button', { name: 'Launch', exact: true })
    if (viewport === 'phone') await launchButton.tap()
    else await launchButton.click()
    await expect(dialog).toBeHidden()
    await expect(page.getByRole('heading', { name: task, exact: true }).first()).toBeVisible()
  })

  const log = page.getByRole('log', { name: 'Chat' })
  await step('watch the first reply', async () => {
    // The first launch on a daemon starts a container; the mock answers the wrapped task with its recorded reply.
    await expect(log.getByText('pong').first()).toBeVisible({ timeout: 120_000 })
  })
  await shot('first-reply')

  await step('send demo and watch the turn finish', async () => {
    const box = page.getByRole('combobox', { name: 'Message the agent' })
    await box.fill('demo')
    // On a touch screen Enter is a new line; the Send button sends.
    if (viewport === 'phone') await page.getByRole('button', { name: 'Send', exact: true }).tap()
    else await box.press('Enter')
    await expect(log.getByText('The totals now round to cents before they are returned.')).toBeVisible({ timeout: 60_000 })
    await expect(log.getByText(/^Finished in \d+s$/).last()).toBeVisible({ timeout: 60_000 })
  })
  await shot('turn-finished')

  await step('second view: the server and the CLI agree', async () => {
    const { runs } = await rpc('run.list')
    const run = runs.find((r) => r.task === task)
    if (!run) throw new Error(`run.list has no run with task ${JSON.stringify(task)}`)
    const { run: got } = await rpc('run.get', { run_id: run.id })
    note(`${viewport}_run`, { id: got.id, status: got.status, mode: got.mode, harness: got.harness, workspace_id: got.workspace_id })
    if (got.mode !== 'acp' || got.harness !== 'mock' || got.workspace_id !== state.workspace_id) {
      throw new Error(`run.get answered mode ${got.mode}, harness ${got.harness}, workspace ${got.workspace_id}`)
    }
    const shown = cli('sessions', got.id)
    if (shown.code !== 0 || !shown.stdout.includes(got.id)) throw new Error(`cloudfield sessions ${got.id} exited ${shown.code}: ${shown.stdout}${shown.stderr}`)
  })
}
