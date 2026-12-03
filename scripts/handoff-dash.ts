// #1469 proof, as sam in the dashboard: open session S, Hand off… → Hand off to bob,
// and capture what the dashboard says. Second view: run.get's owner.
export default async function ({ page, open, step, shot, rpc, note, expect, viewport }) {
  const phone = viewport === 'phone'
  const { runs } = await rpc('run.list')
  const s = runs.find((r) => r.task === 'big build')
  if (!s) throw new Error('no session big build')
  await step('open session S', async () => {
    await open('run=' + s.id)
    await expect(page.getByRole('heading', { name: 'big build', exact: true }).first()).toBeVisible()
    await page.waitForTimeout(1000)
  })
  await shot('session-before')
  await step('Session actions → Hand off… → Hand off to bob', async () => {
    const more = page.getByRole('button', { name: 'More', exact: true }).first()
    if (phone) await more.tap()
    else await more.click()
    const handoff = page.getByRole('menuitem', { name: 'Hand off…' })
    await expect(handoff).toBeVisible()
    await shot('actions-menu')
    if (phone) await handoff.tap()
    else await handoff.click()
    const dialog = page.getByRole('dialog', { name: 'Hand off this session' })
    await expect(dialog).toBeVisible()
    await shot('handoff-dialog')
    const bob = dialog.getByRole('button', { name: 'Hand off to bob' })
    if (phone) await bob.tap()
    else await bob.click()
    await expect(page.getByText(/run\.handoff|cannot hand off|Handed off/).first()).toBeVisible({ timeout: 30_000 })
    await page.waitForTimeout(500)
  })
  await shot('after-handoff')
  await step('second view: run.get', async () => {
    const { run } = await rpc('run.get', { run_id: s.id })
    note('S_after', { id: run.id, member_id: run.member_id })
    note('toast', await page.getByText(/run\.handoff|cannot hand off|Handed off/).first().innerText())
  })
}
