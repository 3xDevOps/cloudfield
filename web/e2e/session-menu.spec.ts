// A right-click on Chat opens the session's More menu at the cursor, and
// Leave a comment, from there or from More, puts the cursor in the note field.
// A right-click on the session's sidebar row opens its menu there, closing
// verbs first, from Free sandbox to Delete: Kill saves the work to the branch
// and ends the session, Resume starts it again in a new sandbox, and Delete
// removes it.

import { expect, test } from './fixtures'
import { dockerReachable } from './harness/server'
import { memberID, signInAdmin } from './harness/setup'
import { SessionViews } from './pages/session-views'
import { OnboardingWizard } from './pages/wizard'

const agentShim = 'sh /workspace/agent.sh'
const task = 'write the result file'

test.skip(!dockerReachable(), 'a session needs a reachable Docker daemon')

test('right-click on Chat opens the session menu at the cursor, and the sidebar row’s menu kills, resumes and deletes the session', async ({ page, cloudfield }, info) => {
  await page.emulateMedia({ colorScheme: 'dark' })
  const alice = await cloudfield.member('alice')
  const repo = await cloudfield.seedRepo('project')
  await signInAdmin(alice, cloudfield.server)
  const wizard = await OnboardingWizard.open(page, alice.url)
  await wizard.repository.createFromClone('project')
  await wizard.repository.addRemote(repo)
  await wizard.repository.push().click()
  await expect(wizard.repository.section).toContainText('Pushed main to cloudfield')
  await wizard.repository.continue().click()
  cloudfield.installAgent(await memberID(alice), 'claude', agentShim)
  await wizard.agent.skip().click()
  await wizard.expectStep('First session')
  await wizard.firstRun.launch('claude', task)
  await expect(page.getByRole('heading', { name: task, exact: true })).toBeVisible()

  await new SessionViews(page).show('Chat')
  const chat = page.getByRole('tabpanel', { name: 'Chat' })
  const box = (await chat.boundingBox())!
  const point = { x: box.x + box.width / 2, y: box.y + 80 }
  await page.mouse.click(point.x, point.y, { button: 'right' })

  const menu = page.getByRole('menu')
  await expect(menu).toBeVisible()
  const opened = (await menu.boundingBox())!
  expect(Math.abs(opened.x - point.x)).toBeLessThan(2)
  expect(Math.abs(opened.y - point.y)).toBeLessThan(2)
  await page.screenshot({ path: info.outputPath('session-menu.png') })

  await menu.getByRole('menuitem', { name: 'Leave a comment…' }).click()
  const note = page.getByRole('textbox', { name: 'Add a note' })
  await expect(note).toBeFocused()
  await page.screenshot({ path: info.outputPath('leave-comment.png') })

  await note.blur()
  await page.locator('header').filter({ hasText: task }).getByRole('button', { name: 'More', exact: true }).click()
  await page.getByRole('menuitem', { name: 'Leave a comment…' }).click()
  await expect(note).toBeFocused()
  // The closing menu would restore focus to More a moment later.
  await page.waitForTimeout(300)
  await expect(note).toBeFocused()

  const { runs } = await alice.api.rpc<{ runs: { id: string; task: string }[] }>('run.list')
  const id = runs.find((run) => run.task === task)!.id
  const read = async () => (await alice.api.rpc<{ run: { finished_at: string | null; sandbox?: { state: string } } }>('run.get', { run_id: id })).run
  const row = page.locator('#sidebar-runs [data-run-row]').filter({ hasText: task })
  await row.click({ button: 'right' })
  const rowMenu = page.getByRole('menu', { name: 'Session actions' })
  await expect(rowMenu.getByRole('menuitem').first()).toHaveText('Free sandbox…')
  await expect(rowMenu.getByRole('menuitem').nth(1)).toHaveText('Close session…')
  await page.screenshot({ path: info.outputPath('sidebar-menu.png') })
  await rowMenu.getByRole('menuitem', { name: 'Kill session' }).click()
  const kill = page.getByRole('alertdialog', { name: 'Kill this session?' })
  await expect(kill).toContainText(/The agent stops now and the session ends as Closed without merging\. .*Its work is committed to \S+, then its sandbox is removed with the files git ignores and the processes in it\. Resume starts a new sandbox on that branch\./)
  await kill.getByRole('button', { name: 'Kill session' }).click()
  await expect(page.getByRole('region', { name: 'Finish' })).toContainText(/Closed without merging .*Work is on \S+ at [0-9a-f]{8}\./, { timeout: 60_000 })
  await page.locator('[data-slot="pane-header"]').getByRole('button', { name: 'Resume', exact: true }).click()
  await expect.poll(async () => {
    const resumed = await read()
    return [resumed.sandbox?.state, resumed.finished_at]
  }, { timeout: 60_000 }).toEqual(['awake', null])

  await row.click({ button: 'right' })
  await rowMenu.getByRole('menuitem', { name: 'Delete session' }).click()
  await page.getByRole('alertdialog').getByRole('button', { name: 'Delete session' }).click()
  await expect(row).toHaveCount(0)
})
