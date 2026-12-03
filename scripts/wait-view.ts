// Shoots a session's Waiting until panel and records the wait from run.get.
// The session id and shot name come from /tmp/proof/drive-target (`<run-id> <name>`).
import { readFileSync } from 'node:fs'

export default async function ({ page, open, step, shot, rpc, note, expect, viewport }) {
  const [runID, name] = readFileSync('/tmp/proof/drive-target', 'utf8').trim().split(/\s+/)
  const region = page.getByRole('region', { name: 'Waiting until' })
  await step(`open session ${runID} and its Waiting until panel`, async () => {
    await open(`run=${runID}`)
    if (viewport === 'phone') {
      await page.getByRole('button', { name: 'More' }).tap()
      await page.getByRole('menuitem', { name: 'Session details' }).tap()
    } else {
      const toggle = page.getByRole('button', { name: /^(Show|Hide) details$/ })
      if ((await toggle.getAttribute('aria-expanded')) !== 'true') await toggle.click()
    }
    await expect(region).toBeVisible()
    await region.scrollIntoViewIfNeeded()
  })
  await step('shoot it', async () => {
    await shot(name)
  })
  await step('second view: run.get wait_conditions', async () => {
    const { run } = await rpc('run.get', { run_id: runID })
    const waits = (run.wait_conditions ?? []).map((w) => ({
      spec: w.spec, state: w.state, outcome: w.outcome, summary: w.summary, detail: w.detail,
      head_sha: w.observed?.head_sha, conflict_since: w.observed?.conflict_since,
      source_checked_at: w.source_checked_at, delivered_at: w.delivered_at,
    }))
    note('run_status', run.status)
    note('wait_conditions', waits)
    console.log(JSON.stringify({ status: run.status, waits }, null, 2))
  })
}
