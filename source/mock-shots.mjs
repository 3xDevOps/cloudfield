import { chromium } from '@playwright/test'

const base = 'http://127.0.0.1:3100'
const out = '/tmp/kl/shots'
const names = ['01-overview', '02-rules', '03-rule-detail', '04-preferences', '05-knowledge', '06-lessons', '07-decisions', '07b-decisions-other', '08-review', '08b-review-other', '09-run-context', '09b-run-context-outdated', '09c-run-context-bottom', '09d-run-context-other', '10-fleet']
const only = process.argv[2]
const probe = process.argv[3] === 'probe'

const alice = { id: 'mem_dana', display_name: 'Dana', color: '#89b4fa', role: 'super_admin' }
const alex = { id: 'mem_alex', display_name: 'Alex', color: '#a6e3a1', role: 'collaborator' }
const sam = { id: 'mem_sam', display_name: 'Sam', color: '#f9e2af', role: 'collaborator' }
const ws = { id: 'wsp_api', name: 'api', base_branch: 'main', created_at: '2026-11-01T08:00:00Z' }
const now = '2026-12-04T14:10:00Z'
const info = {
  server_version: '1.2.3', protocol_version: '1', time: now, member: alice, features: ['workspace-access'],
  disk: { used_bytes: 1, total_bytes: 10, free_bytes: 9, worktree_bytes: 1, transcript_bytes: 1, database_bytes: 1, repo_bytes: 1 },
}
const methods = ['workspace.timeline', 'insights.get', 'memory.search', 'memory.brief', 'memory.show', 'preference.list', 'files.tree', 'agent.list', 'template.save', 'workspace.list', 'member.list', 'run.list', 'server.info']
const seen = new Set()
const mk = (id, task, member, model, branch) => ({ id, workspace_id: ws.id, member_id: member, account_member_id: member, task, harness: 'claude', mode: 'tui', model, status: 'running', state: 'working', status_seq: 0, branch, created_at: '2026-12-04T13:00:00Z', started_at: '2026-12-04T13:01:00Z', finished_at: null })
const runs = [
  mk('run-fix-reattach', 'Fix reattach after a server restart', alice.id, 'claude-opus', 'cloudfield/run-fix-reattach'),
  mk('run-docs-sweep', 'Sweep the docs for stale commands', alex.id, 'claude-opus', 'cloudfield/run-docs-sweep'),
  mk('run-api-lint', 'Fix lint findings in acme/api', sam.id, 'claude-sonnet', 'cloudfield/run-api-lint'),
]

async function shoot(browser, name, kind) {
  const phone = kind === 'phone'
  const ctx = await browser.newContext({
    viewport: phone ? { width: 390, height: 844 } : { width: 1440, height: 900 },
    isMobile: phone, hasTouch: phone, deviceScaleFactor: phone ? 2 : 1,
    colorScheme: 'dark', reducedMotion: 'reduce',
  })
  const page = await ctx.newPage()
  page.on('pageerror', (e) => console.log('pageerror', e.message.slice(0, 200)))
  await page.route('**/capabilities', (r) => r.fulfill({ json: { gateway: 'cloudfield', methods, ws: ['events'], local: [] } }))
  await page.route('**/api/v1/**', (r) => {
    const m = new URL(r.request().url()).pathname.replace('/api/v1/', '')
    if (!seen.has(m)) { seen.add(m); if (probe) console.log('rpc', m) }
    const j = {
      capabilities: { gateway: 'cloudfield', methods, ws: ['events'], local: [] },
      'server.info': name.endsWith('-other') ? { ...info, member: sam } : info,
      'member.list': { members: [alice, alex, sam] },
      'workspace.list': { workspaces: [ws] },
      'run.list': { runs },
      'agent.list': { agents: [] },
      'run.overlaps': { overlaps: [] },
      'presence.roster': { members: [] },
      'memory.search': { items: [] },
    }[m] ?? {}
    return r.fulfill({ json: j })
  })
  await page.routeWebSocket(/\/ws\//, (ws) => ws.onMessage(() => ws.send(JSON.stringify({ ok: true }))))
  await page.goto(`${base}/?token=x&page=${name.startsWith('09') ? 'session-mock' : 'knowledge-mock'}&screen=${name.startsWith('09c') ? '09' : name.split('-')[0]}&mock=1`)
  await page.addStyleTag({ content: 'nextjs-portal{display:none!important}' })
  await page.waitForTimeout(4000)
  if (name.startsWith('09c')) { await page.evaluate(() => { for (const el of document.querySelectorAll('*')) if (el.scrollHeight > el.clientHeight + 20 && getComputedStyle(el).overflowY !== 'visible') el.scrollTop = 1e6 }); await page.waitForTimeout(500) }
  await page.screenshot({ path: `${out}/${name}-${kind}.png`, fullPage: false })
  await ctx.close()
}

const browser = await chromium.launch()
for (const n of names) {
  if (only && only !== 'all' && !n.startsWith(only)) continue
  for (const kind of ['desktop', 'phone']) await shoot(browser, n, kind)
}
await browser.close()
