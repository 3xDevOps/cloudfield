// Every sidebar row's status mark sits on its row's centre line, level with
// the title and, on the open session, with the selection fill: a plain row, a
// subsession, a parent whose mark is also its fold button, and a row under
// another workspace's name. Only layout in a real browser shows where a mark lands.

import { expect, test } from './fixtures'
import { memberID, seedWorkspace } from './harness/setup'

test('every sidebar row centres its status mark on the row, the title and the selection fill', async ({ page, cloudfield }) => {
  const alice = await cloudfield.member('alice')
  await seedWorkspace(alice, cloudfield.server, await cloudfield.seedRepo('project'))
  const { workspaces } = await alice.api.rpc<{ workspaces: { id: string }[] }>('workspace.list')
  const owner = await memberID(alice)
  const at = (minutesAgo: number) => new Date(Date.now() - minutesAgo * 60_000).toISOString()
  const base = { workspace_id: workspaces[0].id, member_id: owner, account_member_id: owner, harness: 'claude', mode: 'tui', status_seq: 1, created_at: at(90), started_at: at(90), finished_at: null }
  const run = (id: string, title: string, extra: Record<string, unknown>) => ({ ...base, id, task: title, title, branch: `cloudfield/${id}`, ...extra })
  const runs = [
    run('run-parent', 'Refactor the billing module', { status: 'running', state: 'working' }),
    run('run-child', 'Measure the row heights', { status: 'running', state: 'working', parent_run_id: 'run-parent', created_at: at(80) }),
    run('run-plain', 'Tidy the invoice export', { status: 'running', state: 'working', created_at: at(70) }),
    run('run-ask', 'Pick a schema', { status: 'needs-attention', state: 'needs-you', reason: 'needs input: Which schema?', workspace_id: 'ws-other' }),
    run('run-failed', 'Ship the invoice export', { status: 'needs-attention', state: 'failed', outcome_unseen: true, finished_at: at(5) }),
  ]
  await page.route('**/api/v1/run.list', (route) => route.fulfill({ json: { runs } }))
  await page.route('**/api/v1/run.get', (route) => {
    const { run_id } = route.request().postDataJSON() as { run_id: string }
    return route.fulfill({ json: { run: runs.find((r) => r.id === run_id) } })
  })
  await page.setViewportSize({ width: 1440, height: 900 })
  await page.goto(`${alice.url}&run=run-parent`)

  const sessions = page.getByRole('navigation', { name: 'Cloudfield' }).getByRole('region', { name: 'Sessions' })
  await expect(sessions.locator('[data-run-row="run-child"]')).toBeVisible({ timeout: 30_000 })
  await expect(sessions.locator('[data-slot="sliding-indicator"]')).toHaveCSS('opacity', '1')
  await expect(sessions.getByRole('button', { name: 'Collapse 1 subsession' })).toBeVisible()
  // The pointer away from the list, so no fold button shows its chevron in the mark's place.
  await page.mouse.move(1400, 880)

  const offsets = () => sessions.evaluate((list) => {
    const middle = (box: DOMRect) => box.top + box.height / 2
    const selection = list.querySelector('[data-slot="sliding-indicator"]')!.getBoundingClientRect()
    return Object.fromEntries([...list.querySelectorAll<HTMLElement>('[data-run-row]')].map((button) => {
      const row = button.closest('[data-slot="list-row"]')!
      const mark = middle(row.querySelector('[data-slot="status-mark"]')!.getBoundingClientRect())
      const spans = [...button.querySelectorAll(':scope > .truncate > span')].filter((span) => !span.classList.contains('sr-only'))
      const title = document.createRange()
      title.selectNodeContents(spans[spans.length - 1])
      return [button.dataset.runRow!, {
        row: mark - middle(row.getBoundingClientRect()),
        title: mark - middle(title.getBoundingClientRect()),
        ...(button.getAttribute('aria-current') === 'page' && { fill: mark - middle(selection) }),
      }]
    }))
  })
  // The fill glides to the open row, so the check waits for it to land.
  await expect(async () => {
    const measured = await offsets()
    expect(Object.keys(measured).sort()).toEqual(runs.map((r) => r.id).sort())
    expect(measured['run-parent']).toHaveProperty('fill')
    for (const [id, offset] of Object.entries(measured)) {
      for (const [against, by] of Object.entries(offset)) {
        expect(Math.abs(by), `${id}'s mark is ${by.toFixed(2)}px off the ${against}'s centre`).toBeLessThanOrEqual(0.5)
      }
    }
  }).toPass({ timeout: 10_000 })
})
