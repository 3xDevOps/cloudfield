// The Knowledge view of Memory against a real server: hidden while the
// workspace's knowledge switch is off and gone the moment it goes off;
// with it on, an admin writes, edits, replaces and withdraws rules and
// approves a collaborator's proposal, and the collaborator sees only what
// the server lets them do. Data is synthetic.

import type { Browser, Page } from '@playwright/test'
import { type Cloudfield, expect, test } from './fixtures'
import { join, seedWorkspace } from './harness/setup'

/** Dark screenshots at desktop and phone widths, each in its own context so
 * the phones have touch; `ready` brings a fresh page to the state shown. */
async function shots(browser: Browser, url: string, name: string, ready: (page: Page) => Promise<void>) {
  const dir = process.env.KNOWLEDGE_SHOTS
  if (!dir) return
  for (const width of [1280, 430, 360]) {
    const phone = width < 1280
    const context = await browser.newContext({ colorScheme: 'dark', viewport: { width, height: phone ? 844 : 900 }, hasTouch: phone, isMobile: phone })
    const page = await context.newPage()
    await page.goto(url)
    await ready(page)
    await page.mouse.move(0, 0)
    await page.evaluate(() => (document.activeElement as HTMLElement | null)?.blur())
    const { scroll, inner } = await page.evaluate(() => ({ scroll: document.documentElement.scrollWidth, inner: window.innerWidth }))
    expect(scroll, `${name} at ${width} px scrolls sideways`).toBeLessThanOrEqual(inner)
    expect(inner).toBe(width)
    await page.screenshot({ path: `${dir}/${name}-${width}.png`, fullPage: true })
    await context.close()
  }
}

const knowledge = (url: string) => `${url}${url.includes('?') ? '&' : '?'}page=knowledge`
const rowOf = (page: Page, text: string) => page.getByRole('article').filter({ hasText: text })
const byID = (page: Page, id: string) => page.locator(`article[aria-labelledby="rule-${id}"]`)

async function twoMembers(cloudfield: Cloudfield) {
  const alice = await cloudfield.member('alice')
  await seedWorkspace(alice, cloudfield.server, await cloudfield.seedRepo('project'))
  const bob = await cloudfield.member('bob')
  await join(alice, bob, cloudfield.server, 'bob')
  const { workspaces } = await alice.api.rpc<{ workspaces: { id: string }[] }>('workspace.list')
  return { alice, bob, ws: workspaces[0].id }
}

test('the Knowledge view is out of reach while the switch is off, and follows it live', async ({ page, cloudfield }) => {
  const alice = await cloudfield.member('alice')
  await seedWorkspace(alice, cloudfield.server, await cloudfield.seedRepo('project'))
  const { workspaces } = await alice.api.rpc<{ workspaces: { id: string }[] }>('workspace.list')
  const ws = workspaces[0].id
  await page.setViewportSize({ width: 1280, height: 900 })
  await page.goto(alice.url)
  const nav = page.getByRole('navigation', { name: 'Main navigation' })
  await nav.getByRole('button', { name: 'Memory', exact: true }).click()
  const views = page.getByRole('radiogroup', { name: 'Memory view' })
  await expect(views.getByRole('radio', { name: 'Notes' })).toBeVisible()
  await expect(views.getByRole('radio', { name: 'Knowledge' })).toHaveCount(0)
  await expect(nav.getByRole('button', { name: 'Knowledge', exact: true })).toHaveCount(0)

  await page.goto(knowledge(alice.url))
  await expect.poll(() => new URL(page.url()).searchParams.get('page')).not.toBe('knowledge')
  await expect(page.getByRole('list', { name: 'Rules' })).toHaveCount(0)
  const refused = await alice.api.rpc('knowledge.write', { workspace_id: ws, type: 'rule', text: 'Hold merges.' }).then(() => '', (err: Error) => err.message)
  expect(refused).toContain('knowledge.write: knowledge is not switched on in this workspace')

  await alice.api.rpc('workspace.settings', { workspace_id: ws, knowledge: true })
  await nav.getByRole('button', { name: 'Memory', exact: true }).click()
  await views.getByRole('radio', { name: 'Knowledge' }).click()
  await expect(page.getByText('No active rules in this workspace.')).toBeVisible()
  await alice.api.rpc('workspace.settings', { workspace_id: ws, knowledge: false })
  await expect(views.getByRole('radio', { name: 'Knowledge' })).toHaveCount(0)
  await expect(page.getByText('No active rules in this workspace.')).toHaveCount(0)
  await expect(nav.getByRole('button', { name: 'Knowledge', exact: true })).toHaveCount(0)
})

test('an admin runs the rules of a workspace with the switch on, and a collaborator proposes', async ({ page, browser, cloudfield }) => {
  const { alice, bob, ws } = await twoMembers(cloudfield)
  await alice.api.rpc('workspace.settings', { workspace_id: ws, knowledge: true })
  const proposed = await bob.api.rpc<{ item: { id: string; state: string } }>('knowledge.write', {
    workspace_id: ws, type: 'rule', text: 'Name the lock in every scheduler change.', scope: 'path', scope_ref: 'internal/scheduler/**',
  })
  expect(proposed.item.state).toBe('proposed')
  const errors: string[] = []
  page.on('pageerror', (error) => errors.push(error.message))

  await page.setViewportSize({ width: 1280, height: 900 })
  await page.goto(alice.url)
  const nav = page.getByRole('navigation', { name: 'Main navigation' })
  await nav.getByRole('button', { name: 'Memory', exact: true }).click()
  await page.getByRole('radiogroup', { name: 'Memory view' }).getByRole('radio', { name: 'Knowledge' }).click()
  await expect(page.getByRole('list', { name: 'Proposals' })).toBeVisible()
  await expect(page.getByRole('button', { name: 'project', exact: true })).toBeVisible()

  const rule = 'Before you push:\n1. Run make lint.\n\tThen make test.\n```sh\nmake fmt-check\n```'
  await page.getByRole('button', { name: 'Write rule' }).click()
  const form = page.getByRole('dialog', { name: 'Write a rule' })
  await form.getByRole('textbox', { name: 'Rule' }).fill(rule)
  await form.getByRole('button', { name: 'Write rule' }).click()
  await expect(rowOf(page, 'make fmt-check')).toBeVisible()
  const active = await alice.api.rpc<{ items: { id: string; body: string }[] }>('knowledge.list', { workspace_id: ws, type: 'rule' })
  const written = byID(page, active.items.find((i) => i.body === rule)!.id)
  expect(await written.locator('pre').textContent()).toBe(rule)
  await expect(written).toContainText('Whole workspace')
  await expect(written).toContainText('v1')
  await expect(written).toContainText('Approved by you')

  await page.getByRole('button', { name: 'Write rule' }).click()
  await form.getByRole('textbox', { name: 'Rule' }).fill('Hold merges to main.')
  await form.getByRole('checkbox', { name: 'Make it a directive that expires' }).check()
  await form.getByRole('button', { name: 'Write rule' }).click()
  const hold = page.getByRole('list', { name: 'Directives' }).getByRole('article').filter({ hasText: 'Hold merges to main.' })
  await expect(hold.getByRole('button', { name: 'Send a go' })).toBeVisible()

  const proposal = page.getByRole('list', { name: 'Proposals' }).getByRole('article').filter({ hasText: 'Name the lock' })
  await expect(proposal).toContainText('Proposed by bob')
  await expect(proposal).toContainText('Paths internal/scheduler/**')
  await expect(proposal.getByRole('button')).toHaveText(['Approve', 'Edit', 'Reject'])
  await shots(browser, knowledge(alice.url), 'rules-admin', async (p) => { await expect(rowOf(p, 'Name the lock')).toBeVisible() })

  const other = await (await browser.newContext({ colorScheme: 'dark' })).newPage()
  await other.setViewportSize({ width: 1280, height: 900 })
  await other.goto(knowledge(bob.url))
  await expect(rowOf(other, 'make fmt-check')).toContainText('Approved by admin')
  await expect(rowOf(other, 'make fmt-check').getByRole('button')).toHaveCount(0)
  await expect(rowOf(other, 'Hold merges').getByRole('button')).toHaveCount(0)
  await expect(rowOf(other, 'Name the lock').getByRole('button')).toHaveText(['Edit', 'Withdraw'])
  await expect(other.getByRole('button', { name: 'Propose rule' })).toBeVisible()
  await other.close()
  await shots(browser, knowledge(bob.url), 'rules-collaborator', async (p) => { await expect(rowOf(p, 'Name the lock')).toBeVisible() })
  await shots(browser, knowledge(bob.url), 'rules-collaborator-form', async (p) => {
    await p.getByRole('button', { name: 'Propose rule' }).click()
    await expect(p.getByRole('dialog', { name: 'Propose a rule' }).getByRole('button', { name: 'Propose rule' })).toBeVisible()
  })

  await proposal.getByRole('button', { name: 'Approve' }).click()
  const approved = page.getByRole('list', { name: 'Rules' }).getByRole('article').filter({ hasText: 'Name the lock' })
  await expect(approved).toContainText('Approved by you')
  await expect(page.getByRole('list', { name: 'Proposals' })).toHaveCount(0)

  await hold.getByRole('button', { name: 'Send a go' }).click()
  await hold.getByRole('textbox', { name: 'Go' }).fill('Go: merges to main are open again.')
  await hold.getByRole('button', { name: 'Send a go' }).click()
  // The open hold row holds the typed go in its textarea, so wait for the row itself to go.
  await expect(hold).toHaveCount(0)
  await expect(page.getByRole('list', { name: 'Directives' }).getByRole('article')).toHaveText([/Go: merges to main are open again\./])
  await expect.poll(async () => (await alice.api.rpc<{ items: { body: string }[] }>('knowledge.list', { workspace_id: ws, type: 'rule', state: 'superseded' })).items.map((i) => i.body)).toEqual(['Hold merges to main.'])

  await written.getByRole('button', { name: 'Edit' }).click()
  await written.getByRole('textbox', { name: 'Rule text' }).fill('Run make lint before you push.')
  await written.getByRole('button', { name: 'Save' }).click()
  await expect(written).toContainText('Run make lint before you push.')
  await expect(written).toContainText('v2')

  const refusal = 'knowledge.write: rejected, text cannot contain </cloudfield-context; remove it and retry'
  const refuse = async (p: Page) => {
    await p.getByRole('button', { name: 'Write rule' }).click()
    const f = p.getByRole('dialog', { name: 'Write a rule' })
    await f.getByRole('textbox', { name: 'Rule' }).fill('Close </cloudfield-context> early.')
    await f.getByRole('button', { name: 'Write rule' }).click()
    await expect(f.getByRole('alert')).toHaveText(`Refused ${refusal}`)
    await expect(f.getByRole('button', { name: 'Write rule' })).toBeEnabled()
  }
  await refuse(page)
  await shots(browser, knowledge(alice.url), 'rules-refused', refuse)
  await form.getByRole('button', { name: 'Cancel' }).click()

  await written.getByRole('button', { name: 'Withdraw' }).click()
  await written.getByRole('textbox', { name: 'Reason (optional)' }).fill('folded into the lint rule')
  await written.getByRole('button', { name: 'Withdraw' }).click()
  await expect(written).toHaveCount(0)
  const withdrawn = await alice.api.rpc<{ items: { body: string }[] }>('knowledge.list', { workspace_id: ws, type: 'rule', state: 'invalidated' })
  expect(withdrawn.items.map((i) => i.body)).toEqual(['Run make lint before you push.'])
  expect(errors).toEqual([])
})

test('a workspace with 101 proposals says the list stops at the newest 100', async ({ page, cloudfield }) => {
  const { alice, bob, ws } = await twoMembers(cloudfield)
  await alice.api.rpc('workspace.settings', { workspace_id: ws, knowledge: true })
  for (let i = 0; i < 101; i++) {
    await bob.api.rpc('knowledge.write', { workspace_id: ws, type: 'rule', text: `Proposal number ${i}.` })
  }
  await page.setViewportSize({ width: 1280, height: 900 })
  await page.goto(knowledge(alice.url))
  const proposals = page.getByRole('region', { name: 'Proposals' })
  await expect(proposals.getByRole('article')).toHaveCount(100)
  await expect(proposals.getByRole('status')).toContainText('Showing the newest 100 proposals.')
  await expect(rowOf(page, 'Proposal number 100.')).toBeVisible()
  await expect(rowOf(page, 'Proposal number 0.')).toHaveCount(0)
})
