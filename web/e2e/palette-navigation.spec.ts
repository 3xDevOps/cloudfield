import type { Locator } from '@playwright/test'
import { expect, test } from './fixtures'
import type { WorkspaceResult } from './harness/client'
import { dockerReachable } from './harness/server'
import { seedWorkspace } from './harness/setup'
import { closedSession } from './new-sandbox'

// Workspace setup needs the real gateway/server, but does not launch a Docker run.
// A short touch viewport exercises the group heading plus coarse option heights.
test.use({ viewport: { width: 640, height: 420 }, hasTouch: true })

async function expectActiveVisible(input: Locator, list: Locator, option: Locator) {
  await expect(option).toHaveAttribute('aria-selected', 'true')
  await expect(input).toHaveAttribute('aria-activedescendant', (await option.getAttribute('id'))!)
  await expect(input).toBeFocused()
  await expect.poll(async () => {
    const row = await option.boundingBox()
    const viewport = await list.boundingBox()
    if (!row || !viewport) return false
    return row.y >= viewport.y - 1 && row.y + row.height <= viewport.y + viewport.height + 1
  }).toBe(true)
}

test('filtering desktop commands keeps the search box in place', async ({ page, cloudfield }) => {
  const alice = await cloudfield.member('alice')
  await seedWorkspace(alice, cloudfield.server, await cloudfield.seedRepo('project'))
  await page.setViewportSize({ width: 1280, height: 840 })
  await page.emulateMedia({ reducedMotion: 'reduce' })
  await page.goto(alice.url)
  await page.getByRole('button', { name: 'Search', exact: true }).click()
  const dialog = page.getByRole('dialog', { name: 'Command Palette' })
  const input = dialog.getByRole('combobox')
  await expect(dialog.getByRole('option').first()).toBeVisible()
  const before = await input.boundingBox()
  await input.fill('no-matching-command-zzzzzz')
  await expect(dialog.getByRole('option')).toHaveCount(0)
  await expect.poll(async () => (await input.boundingBox())?.y).toBe(before!.y)
})

test('palette announces initial selection, scrolls keyboard results, restores browse order and navigates', async ({ page, cloudfield }) => {
  const alice = await cloudfield.member('alice')
  const repo = await cloudfield.seedRepo('project')
  await seedWorkspace(alice, cloudfield.server, repo)
  const workspaceIDs: string[] = []
  for (let index = 0; index < 24; index++) {
    const { workspace } = await alice.api.rpc<WorkspaceResult>('workspace.add', {
      name: `Palette workspace ${String(index).padStart(2, '0')}`,
      base_branch: 'main',
      environment: {},
    })
    workspaceIDs.push(workspace.id)
  }
  await page.goto(alice.url)
  const trigger = page.getByRole('button', { name: 'Search', exact: true })
  await trigger.click()
  const dialog = page.getByRole('dialog', { name: 'Command Palette' })
  const input = dialog.getByRole('combobox')
  const list = dialog.getByRole('listbox')
  const options = list.getByRole('option')
  const enabled = list.locator('[role="option"]:not([aria-disabled="true"])')
  await expectActiveVisible(input, list, enabled.first())
  const browse = await options.allTextContents()

  await input.press('End')
  await expectActiveVisible(input, list, enabled.last())
  await input.press('ArrowUp')
  await expectActiveVisible(input, list, enabled.nth((await enabled.count()) - 2))
  await input.press('Home')
  await expectActiveVisible(input, list, enabled.first())

  await input.fill('Palette workspace 23')
  const destination = list.getByRole('option').filter({ hasText: 'Palette workspace 23' })
  await expectActiveVisible(input, list, destination)
  await input.fill('no-matching-command-zzzzzz')
  await expect(options).toHaveCount(0)
  await expect(input).not.toHaveAttribute('aria-activedescendant')
  await input.fill('')
  await expect(options).toHaveText(browse)
  await expectActiveVisible(input, list, enabled.first())

  // workspace.add has no catalog event; workspace.deleted updates the live catalog.
  await input.fill('Palette workspace 23')
  await expectActiveVisible(input, list, destination)
  const removedText = (await destination.textContent())!
  const filtered = await options.allTextContents()
  const remainingResults = filtered.filter((text) => text !== removedText)
  await alice.api.rpc('workspace.delete', { workspace_id: workspaceIDs[23] })
  await expect(destination).toHaveCount(0)
  await expect(input).toHaveValue('Palette workspace 23')
  await expect(options).toHaveText(remainingResults)
  if (remainingResults.length > 0) {
    await expectActiveVisible(input, list, enabled.first())
  } else {
    await expect(input).not.toHaveAttribute('aria-activedescendant')
    await expect(input).toBeFocused()
  }
  await input.fill('')
  await expect(options).toHaveText(browse.filter((text) => text !== removedText))
  await expectActiveVisible(input, list, enabled.first())

  await input.fill('Palette workspace 22')
  const remaining = list.getByRole('option').filter({ hasText: 'Palette workspace 22' })
  await expectActiveVisible(input, list, remaining)
  await input.press('Enter')
  await expect(dialog).toHaveCount(0)
  // Under 768px the top bar carries the view title.
  await expect(page.getByRole('banner')).toContainText('Palette workspace 22')

  await trigger.click()
  await expectActiveVisible(input, list, enabled.first())
  await input.press('Tab')
  await expect.poll(() => dialog.evaluate((node) => node.contains(document.activeElement))).toBe(true)
  await page.keyboard.press('Escape')
  await expect(dialog).toHaveCount(0)
  await expect(trigger).toBeFocused()
})

test.describe('an archived session', () => {
  test.use({ viewport: { width: 1280, height: 800 }, hasTouch: false })

  test('is found by search, opens, and Resume brings it back out of the archive', async ({ page, cloudfield }) => {
    test.skip(!dockerReachable(), 'a session needs a reachable Docker daemon')
    const { member, runID } = await closedSession(page, cloudfield)
    const read = async () => (await member.api.rpc<{ run: { status: string; archived_at?: string } }>('run.get', { run_id: runID })).run
    await member.api.rpc('run.archive', { run_id: runID, archived: true })
    await page.goto(member.url)
    const row = page.getByRole('navigation', { name: 'Cloudfield' }).getByRole('region', { name: 'Sessions' }).locator(`[data-run-row="${runID}"]`)
    await expect(row).toHaveCount(0)

    await page.getByRole('button', { name: 'Search', exact: true }).click()
    const dialog = page.getByRole('dialog', { name: 'Command Palette' })
    await dialog.getByRole('combobox').fill(runID)
    const hit = dialog.getByRole('group', { name: 'Archived' }).getByRole('option')
    await hit.click()
    await expect(page.getByRole('region', { name: 'Finish' })).toContainText('Archived')
    await page.locator('[data-slot="pane-header"]').getByRole('button', { name: 'Resume', exact: true }).click()
    await expect.poll(async () => {
      const resumed = await read()
      return [resumed.archived_at ?? null, ['completed', 'merged', 'abandoned', 'failed', 'interrupted'].includes(resumed.status)]
    }, { timeout: 60_000 }).toEqual([null, false])
    await expect(row).toBeVisible()
  })
})
