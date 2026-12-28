// A long-lived server's sessions on a phone, against a real server and
// gateway: the Sessions list counts every finished row and reads a lead's
// finished subsessions and the older rows a page at a time. The sessions
// are answered in the browser (session-history.ts).

import { memberID, seedWorkspace } from './harness/setup'
import { expect, test } from './mobile'
import { history, serveHistory } from './session-history'

test('the phone Sessions list counts every finished session and reads older ones on request', async ({ page, cloudfield }) => {
  const alice = await cloudfield.member('alice')
  await seedWorkspace(alice, cloudfield.server, await cloudfield.seedRepo('billing'), 'billing')
  const { workspaces } = await alice.api.rpc<{ workspaces: { id: string }[] }>('workspace.list')
  await serveHistory(page, history(workspaces[0].id, await memberID(alice)))
  await page.goto(alice.url)
  await page.getByRole('button', { name: 'Sessions', exact: true }).tap()

  const sessions = page.getByRole('region', { name: 'Sessions' })
  await expect(sessions.getByRole('button', { name: /^Finished\s*1160$/ })).toBeVisible()
  const lead = sessions.getByRole('list', { name: 'Sessions in Lead the billing migration' })
  await lead.getByRole('button', { name: '296 finished' }).tap()
  await expect(lead.getByRole('button', { name: 'Show older (196)' })).toBeVisible()
  await lead.getByRole('button', { name: 'Show older (196)' }).tap()
  await expect(lead.getByRole('button', { name: 'Show older (96)' })).toBeVisible()
  await lead.getByRole('button', { name: 'Hide finished' }).tap()

  await sessions.getByRole('button', { name: 'Show older (961)' }).tap()
  await expect(sessions.getByRole('button', { name: 'Show older (861)' })).toBeVisible()
  await expect(sessions.getByRole('button', { name: /^Finished\s*1160$/ })).toBeVisible()
})
