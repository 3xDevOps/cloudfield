// A session's image and Markdown file through a real browser, gateway and
// server. The PNG, opened from the terminal, comes from files.download and
// shows as an image with its pixel size, and Download saves those same bytes;
// the Markdown file, opened from the explorer's tree, renders with the PNG it
// names by a relative path drawn from the checkout, and its source one click
// away.

import { execFileSync } from 'node:child_process'
import { readFileSync, writeFileSync } from 'node:fs'
import path from 'node:path'

import { expect, test } from './fixtures'
import { dockerReachable } from './harness/server'
import { memberID, seedWorkspace } from './harness/setup'
import { SessionViews } from './pages/session-views'
import { clickOutput } from './pages/terminal'

// Three by two red pixels.
const png = Buffer.from('iVBORw0KGgoAAAANSUhEUgAAAAMAAAACCAYAAACddGYaAAAAEUlEQVR4nGP4z8DwH4YZkDkAm34L9XKwuTwAAAAASUVORK5CYII=', 'base64')
// Redrawn each second so output printed before the terminal attached is not the only copy.
const agent = `while :; do
  printf '\\033[2J\\033[H'
  printf '%s\\r\\n' 'logo.png'
  sleep 1
done`

test.skip(!dockerReachable(), 'a session needs a reachable Docker daemon')

test('a session shows its PNG as an image and its Markdown rendered', async ({ page, cloudfield }) => {
  const alice = await cloudfield.member('alice')
  const repo = await cloudfield.seedRepo('project')
  writeFileSync(path.join(repo, 'logo.png'), png)
  writeFileSync(path.join(repo, 'notes.md'), '# Notes\n\nSome **bold** text.\n\n![logo](logo.png)\n')
  execFileSync('git', ['-C', repo, 'add', '-A'])
  execFileSync('git', ['-C', repo, '-c', 'user.name=E2E', '-c', 'user.email=e2e@example.invalid', '-c', 'commit.gpgsign=false', 'commit', '-qm', 'viewers'])
  await seedWorkspace(alice, cloudfield.server, repo)
  cloudfield.installAgent(await memberID(alice), 'claude', agent)
  const { workspaces } = await alice.api.rpc<{ workspaces: { id: string }[] }>('workspace.list')
  const { run } = await alice.api.rpc<{ run: { id: string } }>('run.launch', {
    workspace_id: workspaces[0].id,
    harness: 'claude',
    task: 'show the files',
  })

  await page.goto(`${alice.url}&run=${run.id}`)
  const views = new SessionViews(page)
  const rows = page.locator('.xterm-rows:not([data-cloudfield-frozen-view] *)')
  await expect(rows).toContainText('logo.png', { timeout: 3 * 60 * 1000 })

  await expect(async () => {
    await clickOutput(page, rows, 'logo.png')
    await expect(views.toggle('Files')).toHaveAttribute('aria-pressed', 'true', { timeout: 2000 })
  }).toPass({ timeout: 60_000 })
  const viewer = page.getByRole('article')
  await expect(viewer.getByRole('img', { name: 'logo.png' })).toHaveJSProperty('naturalWidth', 3)
  await expect(viewer).toContainText('3 × 2 / 74 B')
  const [download] = await Promise.all([page.waitForEvent('download'), viewer.getByRole('button', { name: 'Download', exact: true }).click()])
  expect(download.suggestedFilename()).toBe('logo.png')
  expect(readFileSync(await download.path())).toEqual(png)

  // The panel is too narrow for the tree beside the viewer, so Files swaps the tree in.
  const tree = page.getByRole('complementary', { name: 'Files' })
  await viewer.getByRole('button', { name: 'Files', exact: true }).click()
  await tree.getByRole('treeitem', { name: 'notes.md', exact: true }).click()
  await expect(tree).toBeHidden()
  await expect(viewer.locator('header')).toContainText('notes.md')
  await expect(viewer.getByRole('heading', { name: 'Notes' })).toBeVisible()
  await expect(viewer.getByRole('img', { name: 'logo' })).toHaveJSProperty('naturalWidth', 3)
  await viewer.getByRole('tab', { name: 'Source', exact: true }).click()
  await expect(viewer.locator('.cm-content')).toContainText('# Notes')
})
