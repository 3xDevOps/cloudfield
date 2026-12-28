#!/usr/bin/env bun
// features/launch-session.md, driven through the dashboard and the CLI:
// open New session by key and by link, launch on the mock agent, watch the
// first reply and one full turn, find the session in every list, then launch
// and watch one from the CLI. Entry points a viewport cannot reach are
// reported with unreached().
// Run: control-cloudfield drive <run> drives/launch-session.ts [--viewport phone]

export default async function ({ page, open, step, shot, rpc, cli, note, unreached, expect, viewport, state }) {
  const phone = viewport === 'phone'
  // A new name per drive, so a re-run on the same instance finds only its own session.
  const stamp = Date.now().toString(36)
  const task = `${phone ? 'Summarize the README from a phone' : 'Summarize the README'} ${stamp}`
  const dialog = page.getByRole('region', { name: 'New session' })
  const newSession = phone
    ? page.getByRole('navigation', { name: 'Main navigation' }).getByRole('button', { name: 'New session' })
    : page.getByRole('navigation', { name: 'Cloudfield' }).getByRole('button', { name: 'New session' })

  await step('open the dashboard', async () => {
    await open()
    await expect(newSession).toBeVisible()
  })

  // First, while no New session draft exists: a shared prompt never replaces a draft (web/src/components/launch/shared-prompt.ts).
  await step('a link with new=1&prompt= opens New session with the task filled, without launching', async () => {
    const prompt = `Linked task ${stamp}`
    const before = (await rpc('run.list')).runs?.length ?? 0
    await open(`new=1&prompt=${encodeURIComponent(prompt)}`)
    await expect(dialog.getByLabel('Task')).toHaveValue(prompt)
    await shot('linked-prompt')
    if (phone) await dialog.getByRole('button', { name: 'Close', exact: true }).tap()
    else await page.keyboard.press('Escape')
    await expect(dialog).toBeHidden()
    const after = (await rpc('run.list')).runs?.length ?? 0
    if (after !== before) throw new Error(`run.list grew from ${before} to ${after}: the link launched a session`)
  })

  if (phone) {
    unreached('key n (New session)', 'needs a keyboard; a phone has none')
  } else {
    await step('launch-dashboard: n opens New session', async () => {
      await page.locator('body').click({ position: { x: 5, y: 5 } })
      await page.keyboard.press('n')
      await expect(dialog).toBeVisible()
      await page.keyboard.press('Escape')
      await expect(dialog).toBeHidden()
    })
  }

  await step('open New session', async () => {
    if (phone) {
      await newSession.tap()
      await expect(dialog.getByRole('combobox', { name: 'Agent' })).toHaveText('mock')
      await expect(dialog.getByRole('combobox', { name: 'Mode' })).toHaveText('Enhanced')
    } else {
      await newSession.click()
      await expect(dialog.getByRole('combobox', { name: 'Agent' })).toHaveText('mock')
      await expect(dialog.getByRole('combobox', { name: 'Mode' })).toHaveText('Enhanced')
    }
    await dialog.getByLabel('Task').fill(task)
  })
  await shot('launch-form')

  await step('launch', async () => {
    const launchButton = dialog.getByRole('button', { name: 'Launch', exact: true })
    if (phone) await launchButton.tap()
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
    // A message sent while the first turn still runs steers it, and the mock drops a steer.
    await expect(page.getByRole('button', { name: 'Interrupt the agent' })).toBeHidden({ timeout: 60_000 })
    await box.fill('demo')
    // On a touch screen Enter is a new line; the Send button sends.
    if (phone) await page.getByRole('button', { name: 'Send', exact: true }).tap()
    else await box.press('Enter')
    await expect(log.getByText('The totals now round to cents before they are returned.')).toBeVisible({ timeout: 60_000 })
    await expect(log.getByText(/^Finished in \d+s$/).last()).toBeVisible({ timeout: 60_000 })
  })
  await shot('turn-finished')

  let id = ''
  await step('second view: run.get and cloudfield sessions <id> agree', async () => {
    const { runs } = await rpc('run.list')
    const found = runs.find((r) => r.task === task)
    if (!found) throw new Error(`run.list has no run with task ${JSON.stringify(task)}`)
    id = found.id
    // The mock never reports, so the turn ends as needs-attention (features/launch-session.md, Gotchas).
    await expect.poll(async () => (await rpc('run.get', { run_id: id })).run.status).toBe('needs-attention')
    const { run: got } = await rpc('run.get', { run_id: id })
    note(`${viewport}_run`, { id: got.id, status: got.status, mode: got.mode, harness: got.harness, workspace_id: got.workspace_id })
    if (got.mode !== 'acp' || got.harness !== 'mock' || got.workspace_id !== state.workspace_id) {
      throw new Error(`run.get answered mode ${got.mode}, harness ${got.harness}, workspace ${got.workspace_id}`)
    }
    const shown = cli('sessions', id)
    const want = [/^status\s+Waiting$/m, /^state\s+needs-attention$/m, /^agent\s+mock$/m, /^mode\s+enhanced$/m, new RegExp(`^reason\\s+turn ended without a report$`, 'm')]
    const missing = want.filter((re) => !re.test(shown.stdout))
    if (shown.code !== 0 || missing.length > 0) throw new Error(`cloudfield sessions ${id} exited ${shown.code} without ${missing.join(', ')}: ${shown.stdout}${shown.stderr}`)
  })

  await step('launch-lists: Sessions and the board list it', async () => {
    if (phone) {
      await page.getByRole('button', { name: 'Back' }).tap()
      await page.getByRole('navigation', { name: 'Main navigation' }).getByRole('button', { name: 'Sessions' }).tap()
      await expect(page.getByRole('main').getByText(task)).toBeVisible()
    } else {
      await expect(page.getByRole('navigation', { name: 'Cloudfield' }).getByRole('region', { name: 'Sessions' }).getByRole('button', { name: new RegExp(task) })).toBeVisible()
    }
    await open('page=board')
    const finished = page.getByRole('main').getByRole('region', { name: 'Finished', exact: true })
    if (phone) await finished.getByRole('button', { name: /^Finished\s*\d+/ }).tap()
    await expect(finished.getByRole('heading', { name: 'Turn ended', exact: true })).toBeVisible()
    await expect(finished.getByRole('heading', { name: task })).toBeVisible()
    const listed = cli('sessions')
    const row = listed.stdout.split('\n').find((line) => line.startsWith(id))
    if (!row || !/\bmock\b/.test(row) || !/\benhanced\b/.test(row)) throw new Error(`cloudfield sessions has no row for ${id} with mock and enhanced: ${listed.stdout}`)
  })
  await shot('board-turn-ended')

  await step('launch-cli: cloudfield session, then wait and logs', async () => {
    const cliTask = `Summarize the README from the CLI ${stamp}`
    const launched = cli('session', cliTask, '--agent', 'mock', '--no-wait')
    const started = launched.stdout.match(/^session (run-\S+) running$/m)
    if (launched.code !== 0 || !started) throw new Error(`cloudfield session: ${launched.stdout}${launched.stderr}`)
    note(`${viewport}_cli_launch`, launched.stdout.trim())
    const waited = cli('wait', started[1], '--timeout', '3m')
    note(`${viewport}_cli_wait`, { code: waited.code, out: waited.stdout + waited.stderr })
    // Exit 4: parked until a message, what a mock turn ends as (cmd/cloudfield/wait.go).
    if (waited.code !== 4 || !(waited.stdout + waited.stderr).includes(`session ${started[1]} is parked and waits for a message`)) {
      throw new Error(`cloudfield wait ${started[1]} exited ${waited.code}: ${waited.stdout}${waited.stderr}`)
    }
    const logs = cli('logs', started[1])
    note(`${viewport}_cli_logs`, { code: logs.code, out: logs.stdout + logs.stderr })
    if (logs.code !== 0 || !/\bpong\b/.test(logs.stdout)) throw new Error(`cloudfield logs ${started[1]} has no pong: ${logs.stdout}${logs.stderr}`)
    await open('run=' + started[1])
    await expect(log.getByText('pong').first()).toBeVisible({ timeout: 120_000 })
  })
  await shot('cli-session')
}
