// Test data only: the joined machines and which session is on which are stand-ins laid over a real instance's answers.
const G = 2 ** 30
const ago = (min: number) => new Date(Date.now() - min * 60_000).toISOString()
const report = (cpu: number, mem: number, free: number, disk: number, dfree: number, load: number) => ({
  mem_total_bytes: mem * G, mem_available_bytes: free * G, mem_floor_bytes: 8 * G, stall_avg60: 0, stall_measured: true,
  disk_total_bytes: disk * G, disk_free_bytes: dfree * G, disk_floor_bytes: 100 * G, cpu_count: cpu, load1: load,
  vms_awake: 2, vms_paused: 0, vms_frozen: 0, vms_saved: 0, kvm: true,
})
export default async ({ page, open, step, shot: take, rpc, expect, viewport, state }: any) => {
  const shot = async (name: string) => {
    await expect(page.getByText('Saved state from')).toHaveCount(0)
    await page.waitForTimeout(300)
    await take(name)
  }
  const base = { session_cap: 0, release: 'v0.11.0-nightly.233', protocol: 1, joined_at: ago(4000), report_at: ago(0), home_allowed: true, workspaces: [state.workspace_id] }
  const big = { ...base, id: 'host-big1', name: 'big-1', fingerprint: 'SHA256:qcY8vT1cWm2kL0bQ9xYfZp3RjN7uDsE4aHgK6tVwX5o', mode: 'on', link: 'connected', round_trip_ms: 8.2, sessions: 2, report: report(192, 755, 701.3, 3000, 2901.4, 12.4) }
  const box = { ...base, id: 'host-box', name: 'build-box', fingerprint: 'SHA256:Zp3RjN7uDsE4aHgK6tVwX5oqcY8vT1cWm2kL0bQ9xYf', mode: 'off', link: 'unreachable', link_since: ago(12), sessions: 1, report: undefined, report_at: ago(12) }
  const fresh = { ...base, id: 'host-new', name: 'spare-01', fingerprint: 'SHA256:L0bQ9xYfZp3RjN7uDsE4aHgK6tVwX5oqcY8vT1cWm2k', mode: 'joined', link: 'connected', round_trip_ms: 21, sessions: 0, report: report(64, 256, 240, 1800, 1700, 0.3) }
  const full = { ...base, id: 'host-gpu', name: 'gpu-2', fingerprint: 'SHA256:7uDsE4aHgK6tVwX5oqcY8vT1cWm2kL0bQ9xYfZp3RjN', mode: 'on', link: 'connected', round_trip_ms: 9.6, sessions: 0, takes_none: 'Takes no new session: its disk is full.', report: report(64, 256, 212, 500, 98, 1.1) }
  let hosts: any[] = [full, big, box, fresh]
  const tasks = ['Speed up the search index', 'Fix the flaky login test', 'Port the importer to Go', 'Add dark mode to the invoice', 'Rename the billing table']
  const ids: string[] = []
  await step('launch sessions', async () => {
    for (const task of tasks) ids.push((await rpc('run.launch', { workspace_id: state.workspace_id, harness: 'mock', mode: 'acp', task })).run.id)
  })
  const machine: Record<string, any> = {
    [ids[0]]: { id: 'host-big1', name: 'big-1', state: 'connected' },
    [ids[1]]: { id: 'host-big1', name: 'big-1', state: 'connected' },
    [ids[2]]: { id: 'host-box', name: 'build-box', state: 'unreachable', since: ago(12), saved_at: ago(19) },
    [ids[3]]: { id: 'host-old', name: 'old-box', state: 'lost', since: ago(60), saved_at: ago(68) },
  }
  const mark = (run: any) => (run && machine[run.id] ? { ...run, machine: machine[run.id] } : run)
  const over = (method: string, change: (body: any) => any) => page.route(new RegExp(`/api/v1/${method.replace('.', '\\.')}(\\?|$)`), async (route: any) => {
    const answer = await route.fetch()
    if (!answer.ok()) return route.fulfill({ response: answer })
    const body = await answer.json()
    await route.fulfill({ response: answer, json: 'result' in body ? { ...body, result: change(body.result) } : change(body) })
  })
  await over('host.list', () => ({ hosts, server_name: 'Main server' }))
  await over('run.list', (r) => ({ ...r, runs: (r.runs ?? []).map(mark) }))
  await over('run.get', (r) => ({ ...r, run: mark(r.run) }))
  await over('attention.list', (r) => ({ ...r, items: [{ kind: 'machine-gone', run_id: ids[3], workspace_id: state.workspace_id, title: tasks[3], harness: 'mock', reason: 'old-box is gone. Start again to go on from the last save.', since: ago(60) }, ...(r.items ?? []).filter((i: any) => i.run_id !== ids[3])] }))
  // A window tall enough for a page's whole content, which scrolls inside a panel.
  const size = page.viewportSize()
  const tall = (height: number) => page.setViewportSize({ width: viewport === 'phone' ? size.width : 1440, height })
  await step('settings', async () => {
    await tall(viewport === 'phone' ? 4400 : 3000)
    await open('page=settings&id=machines')
    await expect(page.getByRole('heading', { name: 'big-1' })).toBeVisible()
    await page.waitForTimeout(800)
    await shot('settings-machines')
    await page.getByRole('region', { name: 'big-1' }).getByRole('button', { name: /^big-1/ }).click()
    await page.waitForTimeout(400)
  })
  await step('turn on a new machine', async () => {
    await tall(viewport === 'phone' ? 839 : 900)
    await page.getByRole('region', { name: 'spare-01' }).getByRole('radio', { name: 'On', exact: true }).click()
    await expect(page.getByRole('dialog')).toBeVisible()
    await page.waitForTimeout(400)
    await shot('turn-on')
    await page.getByRole('button', { name: 'Cancel' }).click()
  })
  await step('remove', async () => {
    await page.getByRole('region', { name: 'big-1' }).getByRole('button', { name: 'Remove…' }).click()
    await page.waitForTimeout(400)
    await shot('remove')
    await page.getByRole('button', { name: 'Cancel' }).click()
  })
  await step('add', async () => {
    await page.getByRole('button', { name: 'Add machine…' }).click()
    await page.getByLabel('Address of the main server').fill('server.example:2222')
    await page.getByRole('button', { name: 'Make a join code' }).click()
    await expect(page.getByText('Paste this code when it asks:')).toBeVisible()
    // The real code is a secret of this instance: a stand-in takes its place.
    await page.locator('ol code').nth(1).evaluate((el: any) => { el.textContent = 'example-server-id-EXAMPLECODE' })
    await page.waitForTimeout(400)
    await shot('add')
    await page.getByRole('button', { name: 'Done' }).click()
  })
  await step('needs you', async () => {
    await open('page=needs-you')
    await expect(page.getByText('Machine gone').first()).toBeVisible()
    await page.waitForTimeout(700)
    await shot('needs-you')
  })
  await step('home', async () => {
    await open('page=board')
    await page.waitForTimeout(2500)
    await shot('home-board')
    const list = page.getByRole('radio', { name: 'List' })
    if (await list.count()) { await list.first().click(); await page.waitForTimeout(700); await shot('home-list') }
    if (viewport === 'phone') { await open('page=sessions'); await page.waitForTimeout(1500); await shot('sessions') }
  })
  await step('details', async () => {
    await open(`run=${ids[0]}`)
    await page.waitForTimeout(1500)
    if (viewport === 'phone') { await page.getByRole('button', { name: 'More', exact: true }).tap(); await page.getByRole('menuitem', { name: 'Session details' }).tap(); await page.waitForTimeout(700) }
    await expect(page.getByText('big-1', { exact: true }).last()).toBeVisible()
    await shot('details')
  })
  for (const [name, i] of [['unreachable', 2], ['gone', 3]] as const) await step(name, async () => {
    await open(`run=${ids[i]}`)
    const row = page.getByRole('button', { name: name === 'gone' ? /^old-box is gone/ : /^build-box (is )?unreachable/ })
    await expect(row).toBeVisible()
    await expect(page.getByText('Saved state from')).toHaveCount(0)
    await page.waitForTimeout(600)
    await shot(`session-${name}`)
    await row.click()
    await page.waitForTimeout(500)
    await shot(`session-${name}-open`)
  })
  await step('launch', async () => {
    await open('page=launch')
    const pick = page.getByRole('combobox', { name: 'Machine' })
    await expect(pick).toBeVisible()
    await page.waitForTimeout(1200)
    await pick.click()
    await page.waitForTimeout(400)
    await shot('launch')
  })
}
