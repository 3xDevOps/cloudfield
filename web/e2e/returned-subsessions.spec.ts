// Finished subsessions against a real server: three with nothing unsaved end
// on their own once they report success, one with a file no commit holds
// stays open and says so, and neither holds up the parent's own success.
// The parent's message opens an ended one again in the same conversation,
// and the kept one ends once its file is committed and fetched. One with
// only files git ignores ends too, and has them again, a hand edit included,
// after the setup script installed over them.
//
// The agents are the mock ACP agent; the test runs `aether-internal` in
// their containers, the same socket and admission path an agent uses.

import { execFileSync } from 'node:child_process'
import { mkdirSync, readFileSync, writeFileSync } from 'node:fs'
import path from 'node:path'

import { expect, test } from './fixtures'
import { runCoordCLI, waitForCoordCLI } from './harness/coord'
import { runContainer } from './harness/docker'
import { dockerReachable } from './harness/server'
import { memberID, seedWorkspace } from './harness/setup'

test.skip(!dockerReachable(), 'the sessions need a reachable Docker daemon')
test.use({ colorScheme: 'dark', serverOptions: { args: ['--poll-interval', '1s'] } })

const shots = process.env.AETHER_E2E_SHOTS

interface Run { id: string; status: string; state?: string; branch: string; kept_open?: string; publish_refusals?: { error?: string }[]; harness_session_id?: string; sandbox?: { state: string } }

const containerOf = (run: string) => execFileSync('docker', ['ps', '-q', '--filter', `name=^${runContainer(run)}$`], { encoding: 'utf8' }).trim()

test('finished subsessions end once their work is saved, and a message opens one again', async ({ page, aether, browser }) => {
  test.setTimeout(8 * 60 * 1000)
  await page.setViewportSize({ width: 1440, height: 900 })
  const alice = await aether.member('alice')
  await seedWorkspace(alice, aether.server, await aether.seedRepo('project'))
  const aliceID = await memberID(alice)
  aether.installClaudeACPMock(aliceID)
  const claudeHome = path.join(aether.server.memberHome(aliceID), '.claude')
  mkdirSync(claudeHome, { recursive: true })
  writeFileSync(path.join(claudeHome, '.credentials.json'), '{}\n')
  const { workspaces } = await alice.api.rpc<{ workspaces: { id: string }[] }>('workspace.list')
  await alice.api.rpc('workspace.environment.set', {
    workspace_id: workspaces[0].id,
    setup_script: '[ ! -e .git/info/installs ] || { rm -rf node_modules; mkdir -p node_modules/dep; echo fresh > node_modules/dep/index.js; touch .git/info/installed; }',
  })
  const read = async (id: string) => (await alice.api.rpc<{ run: Run }>('run.get', { run_id: id })).run
  const idle = (id: string) => expect.poll(async () => (await read(id)).status, { timeout: 90_000 }).toBe('needs-attention')

  const { run: parent } = await alice.api.rpc<{ run: Run }>('run.launch', {
    workspace_id: workspaces[0].id, task: 'Round invoice totals to cents', harness: 'claude', mode: 'acp',
  })
  await waitForCoordCLI(parent.id, aether.server.dataDir)
  await idle(parent.id)

  const purposes = ['Review the rounding change', 'Check the invoice export', 'Read the tax rules', 'Write the migration notes']
  const kids: string[] = []
  for (const [i, purpose] of purposes.entries()) {
    kids.push(runCoordCLI<{ run_id: string }>(parent.id, [
      'subsession', 'start', '--harness', 'claude', '--mode', 'enhanced', '--purpose', purpose, '--task', purpose, '--idempotency-key', `kid-${i}`,
    ]).run_id)
  }
  for (const kid of kids) {
    await expect.poll(async () => read(kid).then((r) => r.status, () => 'queued'), { timeout: 120_000 }).toBe('needs-attention')
  }
  const [reviewed, patched, , unsaved] = kids
  const inPatched = (cmd: string) => execFileSync('docker', ['exec', runContainer(patched), 'sh', '-ec', `cd /workspace; ${cmd}`], { encoding: 'utf8' })
  const checkoutOf = (id: string) => path.join(aether.server.dataDir, 'checkouts', id)
  execFileSync('sh', ['-ec', `cd "$1"; echo node_modules/ >> .gitignore
    git -c safe.directory='*' add .gitignore; git -c safe.directory='*' -c user.name=Agent -c user.email=agent@example.com commit -qm ignore`, 'sh', checkoutOf(patched)])
  inPatched('touch .git/info/installs; mkdir -p node_modules/dep; echo "patched by hand" > node_modules/dep/index.js')
  runCoordCLI(parent.id, ['subsession', 'fetch', '--run-id', patched])
  const checkout = checkoutOf(unsaved)
  execFileSync('docker', ['exec', runContainer(unsaved), 'sh', '-c', 'echo "Run the migration twice." > /workspace/notes.txt'])
  for (const kid of kids) {
    runCoordCLI(kid, ['report', '--outcome', 'success', '--summary', 'Done: nothing left to do.', '--idempotency-key', 'done'])
  }

  for (const kid of kids.slice(0, 3)) {
    await expect.poll(async () => (await read(kid)).status, { timeout: 60_000 }).toBe('completed')
    await expect.poll(() => containerOf(kid), { timeout: 60_000 }).toBe('')
  }
  await expect.poll(async () => (await read(unsaved)).kept_open, { timeout: 60_000 }).toContain('files that are not committed')
  expect(containerOf(unsaved)).not.toBe('')
  expect((await read(unsaved)).status).toBe('needs-attention')

  // The parent reads its mail, then reports success once, beside the kept one.
  const mail: string[] = []
  await expect.poll(() => {
    const { messages } = runCoordCLI<{ messages: { from_run_id: string; body: string }[] }>(parent.id, ['inbox'])
    mail.push(...messages.map((m) => m.body))
    return messages.length === 0 && mail.some((body) => body.includes(`Subsession ${patched} (Check the invoice export) reported success and ended.`) && body.includes('"node_modules/"'))
  }, { timeout: 60_000 }).toBe(true)

  const board = new URL(alice.url)
  board.searchParams.set('page', 'board')
  const kept = /Stays open: it has work that is on no branch: it has files that are not committed/
  const parentURL = new URL(alice.url)
  parentURL.searchParams.set('run', parent.id)
  await page.goto(parentURL.toString())
  const section = page.getByRole('region', { name: 'Subsessions' })
  await expect(section.getByText(kept)).toBeVisible({ timeout: 60_000 })
  await section.getByText(kept).scrollIntoViewIfNeeded()
  if (shots) await page.screenshot({ path: `${shots}/parent.png` })
  await page.goto(board.toString())
  const boardLine = /^Write the migration notes stays open: it has work that is on no branch: it has files that are not committed$/
  await expect(page.getByRole('main').getByText(boardLine)).toBeVisible({ timeout: 60_000 })
  if (shots) {
    await expect(page.getByText('Saved state from')).toBeHidden()
    await page.screenshot({ path: `${shots}/board.png` })
  }
  for (const width of [360, 430]) {
    const phone = await browser.newPage({ viewport: { width, height: 800 }, isMobile: true, hasTouch: true, colorScheme: 'dark' })
    if (shots) {
      await phone.goto(parentURL.toString())
      await phone.getByRole('button', { name: 'More' }).click()
      await phone.getByRole('menuitem', { name: 'Session details' }).click()
      await phone.getByRole('region', { name: 'Subsessions' }).getByText('Write the migration notes').evaluate((el) => el.scrollIntoView({ block: 'center' }))
      await phone.screenshot({ path: `${shots}/parent-${width}.png` })
    }
    await phone.goto(board.toString())
    const line = phone.getByRole('main').getByText(boardLine)
    await expect(line).toBeVisible({ timeout: 60_000 })
    expect(await line.evaluate((el) => el.scrollHeight <= el.clientHeight), `the reason is cut at ${width}px`).toBe(true)
    if (shots) {
      await expect(phone.getByText('Saved state from')).toBeHidden()
      await phone.screenshot({ path: `${shots}/board-${width}.png` })
    }
    await phone.close()
  }
  runCoordCLI(parent.id, ['report', '--outcome', 'success', '--summary', 'Totals round to cents.', '--idempotency-key', 'parent-done'])

  // An ended subsession's branch is still there to fetch, and a message opens it again.
  expect(runCoordCLI<{ commit: string }>(parent.id, ['subsession', 'fetch', '--run-id', reviewed]).commit).toMatch(/^[0-9a-f]{40}$/)
  const before = await read(reviewed)
  const sent = runCoordCLI<{ recipient_status: string; hint: string }>(parent.id, ['send', '--to', reviewed, '--body', 'Check negative totals too.', '--idempotency-key', 'fix-1'])
  expect(sent).toMatchObject({ recipient_status: 'completed', hint: expect.stringContaining('opens again in the same conversation') })
  await expect.poll(async () => (await read(reviewed)).status, { timeout: 60_000 }).toMatch(/running|needs-attention/)
  await expect.poll(async () => {
    const { frames } = await alice.api.rpc<{ frames: { item?: { kind?: string; message?: { role: string; text: string } } }[] }>('run.acp.history', { run_id: reviewed })
    return new Set(frames.flatMap(({ item }) => (item?.message?.role === 'user' && item.message.text.includes('unacknowledged inbox item') ? [item.message.text] : []))).size
  }, { timeout: 90_000 }).toBe(1)
  await waitForCoordCLI(reviewed, aether.server.dataDir)
  const again = await read(reviewed)
  expect(again.branch).toBe(before.branch)
  const inbox = runCoordCLI<{ messages: { from_run_id: string; body: string }[] }>(reviewed, ['inbox'])
  expect(inbox.messages.map((m) => m.body)).toEqual(['Check negative totals too.'])

  // The one with ignored files opens again with them, past its setup script.
  const index = path.join(checkoutOf(patched), 'node_modules', 'dep', 'index.js')
  await expect.poll(async () => (await read(patched)).publish_refusals?.[0]?.error, { timeout: 60_000 }).toBe('it holds files git ignores, which are on no branch: "node_modules/"')
  expect(readFileSync(index, 'utf8')).toBe('patched by hand\n')
  const patchedURL = new URL(alice.url)
  patchedURL.searchParams.set('run', patched)
  await page.goto(patchedURL.toString())
  await page.getByRole('button', { name: /Checkout kept.*ignored files/ }).click()
  await expect(page.getByText('it holds files git ignores, which are on no branch: "node_modules/"', { exact: true })).toBeVisible()
  await expect(page.getByText(/\([0-9.]+ [KM]iB on the server\)/).first()).toBeVisible()
  if (shots) {
    await page.screenshot({ path: `${shots}/ignored.png` })
    const phone = await browser.newPage({ viewport: { width: 360, height: 800 }, isMobile: true, hasTouch: true, colorScheme: 'dark' })
    await phone.goto(patchedURL.toString())
    await phone.getByRole('button', { name: /Checkout kept.*ignored files/ }).click()
    await phone.screenshot({ path: `${shots}/ignored-360.png` })
    await phone.close()
  }
  await aether.server.restart()
  expect(readFileSync(index, 'utf8')).toBe('patched by hand\n')
  await waitForCoordCLI(parent.id, aether.server.dataDir)
  runCoordCLI(parent.id, ['send', '--to', patched, '--body', 'Check the export again.', '--idempotency-key', 'fix-2'])
  await expect.poll(async () => (await read(patched)).status, { timeout: 60_000 }).toMatch(/running|needs-attention/)
  await expect.poll(() => { try { return inPatched('ls .git/info/installed; cat node_modules/dep/index.js') } catch { return '' } }, { timeout: 60_000 }).toBe('.git/info/installed\npatched by hand\n')
  await waitForCoordCLI(patched, aether.server.dataDir)
  expect(runCoordCLI<{ messages: { body: string }[] }>(patched, ['inbox']).messages.map((m) => m.body)).toEqual(['Check the export again.'])

  // The restart changed nothing for the kept one, which ends once its file is on its branch.
  await expect.poll(async () => read(unsaved).then((r) => r.kept_open, () => ''), { timeout: 60_000 }).toContain('files that are not committed')
  const git = (...args: string[]) => execFileSync('git', ['-C', checkout, '-c', 'safe.directory=*', '-c', 'user.name=Agent', '-c', 'user.email=agent@example.com', ...args])
  git('add', 'notes.txt')
  git('commit', '-q', '-m', 'add migration notes')
  await waitForCoordCLI(parent.id, aether.server.dataDir)
  runCoordCLI(parent.id, ['subsession', 'fetch', '--run-id', unsaved])
  await expect.poll(async () => (await read(unsaved)).status, { timeout: 60_000 }).toBe('completed')
})
