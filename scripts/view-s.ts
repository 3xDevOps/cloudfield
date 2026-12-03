// #1469 proof: session S in sam's dashboard, its Details showing the owner. Second view: run.get.
export default async function ({ page, open, step, shot, rpc, note, expect, viewport }) {
  const { runs } = await rpc('run.list', { include_closed: true, all: true })
  const s = runs.find((r) => r.task === 'big build')
  if (!s) throw new Error('no session big build')
  await step('open session S', async () => {
    await open('run=' + s.id)
    await expect(page.getByRole('heading', { name: 'big build', exact: true }).first()).toBeVisible()
    await page.waitForTimeout(1500)
  })
  await shot('session-s')
  const { run } = await rpc('run.get', { run_id: s.id })
  note('S', { id: run.id, member_id: run.member_id, viewport })
}
