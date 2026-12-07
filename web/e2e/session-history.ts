// A long-lived server's sessions, answered in the browser: a workspace with
// a dozen open sessions, 1,500 finished ones and a lead that started 300
// subsessions cannot be launched in a test, so `run.list` and
// `run.overlaps` are answered here the way internal/sshd/run_list.go and
// internal/sshd/overlap.go answer them. The paging itself is tested against
// a real server in internal/sshd/bounded_reads_test.go; what a spec built on
// this tests is what the dashboard does with those answers.

import type { Page } from '@playwright/test'

const page = 100
const minute = 60_000

export interface HistoryRun {
  id: string
  workspace_id: string
  member_id: string
  account_member_id: string
  task: string
  title: string
  harness: string
  mode: string
  status: string
  state?: string
  reason?: string
  review?: string
  status_seq: number
  branch: string
  created_at: string
  started_at: string
  finished_at: string | null
  status_changed_at: string
  archived_at?: string
  parent_run_id?: string
  root_run_id?: string
}

interface ListParams {
  workspace_id?: string
  archived?: boolean
  query?: string
  before?: string
  ids?: string[]
  top_level?: boolean
  parents?: string[]
  ancestors?: boolean
}

const terminal = new Set(['completed', 'merged', 'abandoned', 'failed', 'interrupted'])
const finished = (run: HistoryRun) => terminal.has(run.status)
const failed = (run: HistoryRun) => run.status === 'failed' || run.status === 'interrupted'
const shelved = (run: HistoryRun) => finished(run) && run.archived_at !== undefined
const cursor = (run: HistoryRun) => `${Date.parse(run.status_changed_at) * 1e6}.${run.id}`

/** The sessions of `history`, and the pairs of open ones that change the same files. */
export interface History {
  runs: HistoryRun[]
  lead: HistoryRun
  /** `[a, b, files]`: sessions a and b share `files` files. */
  overlaps: [HistoryRun, HistoryRun, number][]
}

/**
 * Twelve open sessions, one success awaiting review, 1,500 finished sessions
 * and 60 archived ones in `workspace`, all `member`'s. Of the finished, 296
 * are subsessions of an open lead that also has 4 working, 44 are
 * subsessions of 11 finished sessions, and 1,160 are rows of their own. Two
 * pairs of open sessions overlap, on 3 files and on 400.
 */
export function history(workspace: string, member: string, now = Date.now()): History {
  const runs: HistoryRun[] = []
  const iso = (minutesAgo: number) => new Date(now - minutesAgo * minute).toISOString()
  const add = (id: string, title: string, status: string, startedAgo: number, endedAgo: number | null, over: Partial<HistoryRun> = {}): HistoryRun => {
    const run: HistoryRun = {
      id, workspace_id: workspace, member_id: member, account_member_id: member, task: `${title}. Keep the nightly job green and report what changed.`, title,
      harness: 'claude', mode: 'tui', status, status_seq: 0, branch: `aether/${id}`, created_at: iso(startedAgo), started_at: iso(startedAgo),
      finished_at: endedAgo === null ? null : iso(endedAgo), status_changed_at: iso(endedAgo ?? startedAgo), ...over,
    }
    runs.push(run)
    return run
  }
  const lead = add('run-lead', 'Lead the billing migration', 'running', 3 * 24 * 60, null, { state: 'waiting-agents', reason: 'Waiting for 4 subsessions' })
  const areas = ['ledger export', 'invoice totals', 'tax tables', 'refund flow', 'currency rounding', 'usage metering', 'dunning emails', 'proration']
  for (let i = 0; i < 4; i++) add(`run-lead-open-${i}`, `Migrate ${areas[i]}`, 'running', 30 + i * 7, null, { state: 'working', parent_run_id: lead.id, root_run_id: lead.id })
  for (let i = 0; i < 296; i++) {
    add(`run-lead-done-${i}`, `Port ${areas[i % areas.length]} batch ${i + 1}`, i % 50 === 7 ? 'failed' : 'merged', 60 + i * 14, 45 + i * 14, {
      parent_run_id: lead.id, root_run_id: lead.id, ...(i % 50 === 7 && { reason: 'agent exited 1' }),
    })
  }
  const open = [
    add('run-open-question', 'Choose the retry policy for webhooks', 'needs-attention', 95, null, { state: 'needs-you', reason: 'needs input: Exponential backoff or a fixed schedule?' }),
    add('run-open-blocked', 'Rotate the staging signing keys', 'needs-attention', 140, null, { state: 'needs-you', reason: 'blocked: the vault token expired' }),
    add('run-open-review', 'Add pagination to the audit log', 'completed', 300, 50, { review: 'ready', reason: 'agent reported success' }),
    add('run-open-api', 'Tighten the public API rate limits', 'running', 20, null, { state: 'working' }),
    add('run-open-search', 'Rebuild the search index incrementally', 'running', 55, null, { state: 'working' }),
    add('run-open-cache', 'Cache the pricing table per region', 'running', 75, null, { state: 'working' }),
    add('run-open-ci', 'Split the integration suite into shards', 'running', 110, null, { state: 'waiting-ci', reason: 'Waiting for CI' }),
    add('run-open-docs', 'Document the workspace export format', 'running', 160, null, { state: 'working' }),
  ]
  for (let i = 0; i < 11; i++) {
    const root = add(`run-family-${i}`, `Upgrade the ${areas[i % areas.length]} service`, 'merged', 3000 + i * 900, 2800 + i * 900)
    for (let j = 0; j < 4; j++) add(`run-family-${i}-${j}`, `Check ${areas[(i + j) % areas.length]} after the upgrade`, 'merged', 2990 + i * 900, 2900 + i * 900, { parent_run_id: root.id, root_run_id: root.id })
  }
  for (let i = 0; i < 1149; i++) {
    const status = i % 9 === 4 ? 'abandoned' : i % 23 === 11 ? 'failed' : 'merged'
    add(`run-done-${i}`, `Fix ${areas[i % areas.length]} regression #${4000 - i}`, status, 200 + i * 37, 170 + i * 37)
  }
  for (let i = 0; i < 60; i++) add(`run-filed-${i}`, `Retire the ${areas[i % areas.length]} shim v${60 - i}`, 'merged', 90_000 + i * 600, 89_000 + i * 600, { archived_at: iso(80_000 + i * 600) })
  return { runs, lead, overlaps: [[open[3], open[4], 3], [open[5], lead, 400]] }
}

/** Answers `run.list`, `run.get`, `run.overlaps` and `attention.list` from `data`; `asked` collects each `run.list` params for a spec to read. */
export async function serveHistory(target: Page, data: History, asked: ListParams[] = []) {
  const byID = new Map(data.runs.map((run) => [run.id, run]))
  const under = (run: HistoryRun) => {
    const parent = run.parent_run_id ? byID.get(run.parent_run_id) : undefined
    return parent && shelved(parent) === shelved(run) ? parent : undefined
  }
  const below = (root: HistoryRun) => data.runs.filter((run) => {
    for (let parent = under(run); parent; parent = under(parent)) if (parent === root) return true
    return false
  })
  type Order = (a: HistoryRun, b: HistoryRun) => number
  const newestFirst: Order = (a, b) => Date.parse(b.status_changed_at) - Date.parse(a.status_changed_at) || (a.id < b.id ? 1 : -1)
  // The order of a list that draws subsessions under their parent: failures lead it, and Archived goes by when each was archived.
  const failedFirst: Order = (a, b) => Number(failed(b)) - Number(failed(a)) || newestFirst(a, b)
  const lastArchivedFirst: Order = (a, b) => Date.parse(b.archived_at ?? '') - Date.parse(a.archived_at ?? '') || (a.id < b.id ? 1 : -1)
  const pageOf = (runs: HistoryRun[], order: Order, before?: string) => {
    const sorted = [...runs].sort(order)
    const from = before ? sorted.findIndex((run) => cursor(run) === before) + 1 : 0
    const rows = sorted.slice(from, from + page)
    return { rows, next: from + page < sorted.length ? cursor(rows[rows.length - 1]) : undefined }
  }
  const answer = (params: ListParams) => {
    let rows: HistoryRun[] = []
    let next: string | undefined
    let history: object[] | undefined
    if (params.ids) rows = params.ids.flatMap((id) => byID.get(id) ?? [])
    else if (params.parents) {
      const parents = params.parents.flatMap((id) => byID.get(id) ?? [])
      const read = pageOf([...new Set(parents.flatMap((parent) => below(parent).filter(finished)))], failedFirst, params.before)
      rows = [...parents, ...read.rows]
      next = read.next
    } else {
      const words = (params.query ?? '').toLowerCase().split(/\s+/).filter(Boolean)
      const kept = data.runs.filter((run) => words.every((word) => `${run.title}\n${run.task}\n${run.branch}\n${run.id}`.toLowerCase().includes(word)))
      const listed = kept.filter((run) => finished(run) && !(params.top_level && under(run)))
      const count = (archived: boolean) => listed.filter((run) => shelved(run) === archived).length
      const bad = (archived: boolean) => kept.filter((run) => failed(run) && shelved(run) === archived).length
      const order = !params.top_level ? newestFirst : params.archived ? lastArchivedFirst : failedFirst
      const read = pageOf(listed.filter((run) => shelved(run) === (params.archived === true)), order, params.before)
      const current = params.archived || params.before ? [] : kept.filter((run) => !finished(run) || (run.status === 'completed' && run.review === 'ready'))
      rows = [...current, ...read.rows]
      history = [{
        workspace_id: data.lead.workspace_id, next_before: read.next, finished: count(false), finished_mine: count(false), archived: count(true), archived_mine: count(true),
        failed: bad(false), failed_mine: bad(false), archived_failed: bad(true), archived_failed_mine: bad(true),
      }]
    }
    if (params.ancestors) for (const run of [...rows]) for (let parent = under(run); parent; parent = under(parent)) rows.push(parent)
    const runs = [...new Set(rows)].map((run) => {
      const subsessions = below(run).filter(finished)
      return subsessions.length === 0 ? run : {
        ...run,
        subsessions: {
          finished: subsessions.length,
          failed: subsessions.filter(failed).length,
          ...(next && params.parents?.includes(run.id) && { next_before: next }),
        },
      }
    })
    return { runs, ...(history && { history }) }
  }
  const files = (n: number) => Array.from({ length: n }, (_, i) => `internal/billing/ledger/export_${String(i).padStart(5, '0')}.go`)
  await target.route('**/api/v1/run.list', (route) => {
    const params = (route.request().postDataJSON() ?? {}) as ListParams
    asked.push(params)
    return route.fulfill({ json: answer(params) })
  })
  await target.route('**/api/v1/run.get', (route) => {
    const run = byID.get((route.request().postDataJSON() as { run_id: string }).run_id)
    return run ? route.fulfill({ json: { run } }) : route.fulfill({ status: 404, json: { error: 'session not found' } })
  })
  await target.route('**/api/v1/run.overlaps', (route) => {
    const pair = (route.request().postDataJSON() ?? {}) as { run_id?: string; peer_run_id?: string }
    const sides = data.overlaps.flatMap(([a, b, n]) => [[a, b, n], [b, a, n]] as const)
      .filter(([a, b]) => !pair.run_id || (a.id === pair.run_id && b.id === pair.peer_run_id))
    return route.fulfill({
      json: {
        overlaps: sides.map(([a, b, n]) => ({
          run_id: a.id, file_count: n,
          with: [{ run_id: b.id, member_id: b.member_id, files: pair.run_id ? files(n) : files(Math.min(n, 3)), file_count: n }],
        })),
      },
    })
  })
  await target.route('**/api/v1/workspace.timeline', (route) => route.fulfill({ json: { events: [], next_seq: 1, more: false } }))
  // The phone's Needs you and Sessions lists follow the server's attention list.
  const waits = data.runs.filter((run) => run.state === 'needs-you' || (run.status === 'completed' && run.review === 'ready'))
  await target.route('**/api/v1/attention.list', (route) => route.fulfill({
    json: {
      items: waits.map((run) => ({
        kind: run.review === 'ready' ? 'ready' : run.reason?.startsWith('blocked: ') ? 'blocked' : 'needs-input',
        run_id: run.id, workspace_id: run.workspace_id, title: run.title, harness: run.harness, since: run.status_changed_at,
        reason: run.review === 'ready' ? 'Finished: review the result' : (run.reason ?? '').replace(/^blocked: /, 'Blocked: ').replace(/^needs input: /, 'Agent asks: '),
      })),
    },
  }))
}
