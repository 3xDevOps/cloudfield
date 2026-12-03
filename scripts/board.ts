// Shoot the board after a step of the #1428 proof and count the sessions from the API.
export default async function ({ page, open, step, shot, rpc, note, expect, viewport }) {
  await step('open the board', async () => {
    await open()
    if (viewport === 'phone') await page.getByRole('button', { name: 'Sessions', exact: true }).tap()
    await expect(page.getByText('task X: add a health check').first()).toBeVisible({ timeout: 30_000 })
    await page.waitForTimeout(1500)
  })
  await shot('board')
  await step('second view: run.list', async () => {
    const { runs } = await rpc('run.list', { include_closed: true })
    note('runs', runs.map((r) => ({ id: r.id, status: r.status, task: r.task, member: r.member_id })))
  })
}
