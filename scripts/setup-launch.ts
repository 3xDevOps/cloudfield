// #1469 proof, as sam (super admin) in the dashboard: set the server's session
// limits in Settings → Server → Session limits, then launch session S from
// New session with Resource limits above them.
export default async function ({ page, open, step, shot, rpc, note, expect, state }) {
  await step('setup: name the first member sam', async () => {
    await rpc('member.rename', { display_name: 'sam' })
  })

  await step('Settings → Server → Session limits: 1 CPU, 1 GiB, 512 processes', async () => {
    await open('page=settings&id=server')
    await expect(page.locator('#run-limit-cpus')).toBeVisible()
    await page.locator('#run-limit-cpus').fill('1')
    await page.locator('#run-limit-memory').fill('1')
    await page.locator('#run-limit-pids').fill('512')
    await page.locator('#run-limit-pids').scrollIntoViewIfNeeded()
    await shot('server-limits-filled')
    await page.locator('#run-limit-pids').locator('xpath=ancestor::section[1]').getByRole('button', { name: 'Save' }).click()
    await expect.poll(async () => (await rpc('server.run_limits', {})).limits).toEqual({ cpus: 1, memory_bytes: 1 << 30, pids: 512 })
    await page.waitForTimeout(800)
    await shot('server-limits-saved')
    note('server_run_limits', await rpc('server.run_limits', {}))
  })

  const task = 'big build'
  const dialog = page.getByRole('dialog', { name: 'New session' })
  await step('New session with Resource limits 2 CPUs, 2 GiB, 1024 processes', async () => {
    await open()
    await page.getByRole('navigation', { name: 'Cloudfield' }).getByRole('button', { name: 'New session' }).click()
    await expect(dialog.getByRole('radiogroup', { name: 'Agent' }).getByRole('radio', { name: 'mock' })).toBeChecked()
    await dialog.getByLabel('Task').fill(task)
    if (!(await dialog.locator('#launch-limit-cpus').isVisible())) {
      const more = dialog.getByRole('button', { name: /More options/ })
      if (await more.isVisible()) await more.click()
      const session = dialog.getByRole('tab', { name: 'Session' })
      if (await session.isVisible()) await session.click()
      await dialog.getByRole('button', { name: /Resource limits/ }).click()
    }
    await dialog.locator('#launch-limit-cpus').fill('2')
    await dialog.locator('#launch-limit-memory').fill('2')
    await dialog.locator('#launch-limit-pids').fill('1024')
    await shot('launch-form-limits')
    await dialog.getByRole('button', { name: 'Launch', exact: true }).click()
    await expect(dialog).toBeHidden()
    await expect(page.getByRole('heading', { name: task, exact: true }).first()).toBeVisible()
    await shot('launched')
  })

  await step('second view: run.list', async () => {
    const { runs } = await rpc('run.list')
    const s = runs.find((r) => r.task === task)
    if (!s) throw new Error('no session ' + task)
    note('S', { id: s.id, member_id: s.member_id, status: s.status })
    note('sam', state.member_id)
  })
}
