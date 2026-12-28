// A carried session, planted in the browser for the work strip's specs. The
// server sends a session's carried state to its owner only while
// assistant-carry-answers is on, and a sandbox's confinement is fixed when
// it starts, so the session, its state and the server's answers to the
// strip's buttons are answered here, by the server's rules for them; what is
// under test is what the strip says and what each button sends.

import type { Locator, Page } from '@playwright/test'
import { expect, type Cloudfield } from './fixtures'
import { memberID, seedWorkspace } from './harness/setup'

export type Mark = 'carried' | 'ask_first' | 'taken_over'

export interface CarryState {
  mode: 'confined' | 'fallback' | 'off'
  reason?: string
  lifted_at?: string
  liftable?: boolean
  mark?: Mark
  version: number
  pre_setup?: boolean
  ordinary?: boolean
  subsessions?: number
  paused?: boolean
  paused_by?: ('own' | 'workspace' | 'server')[]
  paused_workspace?: string
  unconfined?: boolean
}

export interface Sent {
  method: string
  params: Record<string, unknown>
}

export interface Plant {
  carry?: CarryState
  /** The sandbox's mode, why it is fallback, and the tree's lift, which a change of mark keeps. */
  sandbox: { mode: 'confined' | 'fallback'; reason?: string }
  lifted?: string
  sent: Sent[]
  /** Answers the next set, adopt or lift with this refusal. */
  refuse?: { status: number; code: number; message: string }
  /** Another device's change, made just before the server answers the next set. */
  before?: CarryState
}

export const runID = 'run-carry-1'
const title = 'Add retry to the nightly export job'

const allowed: Record<string, Mark[]> = { '': ['carried'], carried: ['ask_first', 'taken_over'], ask_first: ['carried', 'taken_over'], taken_over: ['carried'] }
// store.CarryStateWords.
const words: Record<string, string> = { '': 'not carried', carried: 'carried', ask_first: 'ask me first on this one', taken_over: 'taken over' }

function marked(plant: Plant, mark: Mark, version: number): CarryState {
  const mode = mark === 'taken_over' ? 'off' : plant.sandbox.mode
  const lifted = mark === 'taken_over' ? undefined : plant.lifted
  return {
    mode, mark, version, lifted_at: lifted,
    reason: mode === 'fallback' ? plant.sandbox.reason : undefined,
    liftable: mode === 'confined' && !lifted ? true : undefined,
    subsessions: plant.carry?.subsessions, paused: plant.carry?.paused,
  }
}

/** Plants alice's session with `carry`. */
export async function plantCarried(page: Page, cloudfield: Cloudfield, carry: CarryState | undefined, sandbox: Plant['sandbox'] = { mode: 'confined' }) {
  const alice = await cloudfield.member('alice')
  await seedWorkspace(alice, cloudfield.server, await cloudfield.seedRepo('shop'), 'shop')
  const { workspaces } = await alice.api.rpc<{ workspaces: { id: string }[] }>('workspace.list')
  const owner = await memberID(alice)
  const plant: Plant = { carry, sandbox, lifted: carry?.lifted_at, sent: [] }
  const iso = (minutesAgo: number) => new Date(Date.now() - minutesAgo * 60_000).toISOString()
  // Fixed once: the page keys a session's frames by its created_at, as a real session's never changes.
  const created = iso(30)
  const run = () => ({
    id: runID, workspace_id: workspaces[0].id, member_id: owner, account_member_id: owner, task: title, title, harness: 'claude', mode: 'acp', acp: true,
    status: 'running', state: 'working', status_seq: 5, branch: `cloudfield/${runID}`, created_at: created, started_at: created,
    status_changed_at: created, sandbox: { state: 'running' }, carry: plant.carry,
  })
  const open = async (on: Page) => {
    await on.route('**/api/v1/run.list', (route) => {
      const { ids } = (route.request().postDataJSON() ?? {}) as { ids?: string[] }
      return route.fulfill({ json: { runs: !ids || ids.includes(runID) ? [run()] : [] } })
    })
    await on.route('**/api/v1/run.get', (route) => route.fulfill({ json: { run: run() } }))
    const workspace = workspaces[0].id
    const child = (n: number) => ({
      run_id: `${runID}-sub-${n}`, parent_run_id: runID, root_run_id: runID, purpose: `Check export batch ${n}`, harness: 'claude', mode: 'acp',
      owner_member_id: owner, account_member_id: owner, state: 'working', created_at: iso(20),
    })
    await on.route('**/api/v1/run.children', (route) => {
      const n = plant.carry?.subsessions ?? 0
      return route.fulfill({ json: {
        root_run_id: runID, children: Array.from({ length: n }, (_, i) => child(i + 1)), limits: { max_live: 4 },
        usage: { runs: n + 1, metered_runs: 0, unmetered_runs: n + 1, input_tokens: 0, output_tokens: 0, cost_usd: 0, by_account: [] },
      } })
    })
    await on.route('**/api/v1/run.room.list', (route) => route.fulfill({ json: { messages: [] } }))
    await on.route('**/api/v1/run.room.status', (route) => route.fulfill({ json: { workspace_id: workspace, run_id: runID, protected: false, watchers: [], queued_steers: 0 } }))
    await on.route('**/api/v1/run.held', (route) => route.fulfill({ json: { lines: [] } }))
    await on.route('**/api/v1/knowledge.delivery', (route) => route.fulfill({ json: { switched_on: false } }))
    await on.route('**/api/v1/dev.terminal.list', (route) => route.fulfill({ json: { terminals: [] } }))
    await on.routeWebSocket(new RegExp(`/ws/acp/${runID}`), (ws) => {
      let opened = false
      ws.onMessage(() => {
        if (opened) return
        opened = true
        ws.send(JSON.stringify({
          ok: true, seq: 0, replay: 0, epoch: 0, live: true, has_control: true, control_generation: 1,
          state: { turn_in_flight: false, queued: 0, pending: [], last_activity: iso(2), prompt_images: false },
        }))
      })
    })
    const answer = (method: string, change: (params: Record<string, unknown>) => { status: number; json: unknown }) =>
      on.route(`**/api/v1/${method}`, (route) => {
        const params = (route.request().postDataJSON() ?? {}) as Record<string, unknown>
        plant.sent.push({ method, params })
        const refused = plant.refuse
        plant.refuse = undefined
        if (refused) return route.fulfill({ status: refused.status, json: { error: { code: refused.code, message: refused.message } } })
        return route.fulfill(change(params))
      })
    await answer('assistant.carry.set', ({ state, expected_version }) => {
      if (plant.before) [plant.carry, plant.before] = [plant.before, undefined]
      const now: CarryState = plant.carry ?? { mode: 'off', version: 0 }
      const result = (c: CarryState) => ({ run_id: runID, root_run_id: runID, mark: c.mark, version: c.version })
      if (expected_version !== now.version) {
        return { status: 409, json: { error: { code: -32003, message: `changed on another device: it is now ${words[now.mark ?? '']}`, data: result(now) } } }
      }
      if (!allowed[now.mark ?? ''].includes(state as Mark)) {
        return { status: 400, json: { error: { code: -32602, message: `${words[now.mark ?? '']} cannot change to ${words[state as string]}` } } }
      }
      plant.carry = marked(plant, state as Mark, now.version + 1)
      return { status: 200, json: result(plant.carry) }
    })
    // A tree carried after its launch keeps the sandbox it started with, which is not confined.
    await answer('assistant.carry.adopt', () => {
      plant.sandbox = { mode: 'fallback', reason: 'running' }
      plant.carry = marked(plant, 'carried', 1)
      return { status: 200, json: [{ run_id: runID, root_run_id: runID, mark: 'carried', version: 1 }] }
    })
    // A lift and its undo are refused when the mark changed since the page read it, as assistant.carry.set is, and each advances its version.
    const stale = (expected: unknown) => {
      const now: CarryState = plant.carry ?? { mode: 'off', version: 0 }
      if (expected === now.version) return undefined
      return { status: 409, json: { error: { code: -32003, message: `changed on another device: it is now ${words[now.mark ?? '']}` } } }
    }
    await answer('carry.lift.undo', ({ expected_version }) => {
      const refused = stale(expected_version)
      if (refused) return refused
      plant.lifted = undefined
      plant.carry = plant.carry && { ...plant.carry, lifted_at: undefined, liftable: plant.carry.mode === 'confined' || undefined, version: plant.carry.version + 1 }
      return { status: 200, json: {} }
    })
    await answer('carry.lift', ({ expected_version }) => {
      const refused = stale(expected_version)
      if (refused) return refused
      plant.lifted = new Date().toISOString()
      plant.carry = plant.carry && { ...plant.carry, lifted_at: plant.lifted, liftable: undefined, version: plant.carry.version + 1 }
      return { status: 200, json: {} }
    })
  }
  await open(page)
  return { url: `${alice.url}&run=${runID}`, plant }
}

/** The work strip of the session's header. */
export const strip = (page: Page): Locator => page.locator('[data-slot="work-strip"]:visible')

export const lines = {
  confined: 'Carried by your Assistant: answers routine questions and one-time permissions / cannot merge',
  fallback: "Carried by your Assistant: answers only with this session's own default / cannot merge",
  lifted: 'Carried by your Assistant / may merge',
  askFirst: 'Your Assistant asks you first on this one',
  takenOver: 'You took this over. Your Assistant does nothing here.',
  preSetup: 'Not carried: started before you set up your Assistant',
  paused: 'Carried, but your Assistant is paused',
  unconfined: "Carried by your Assistant: answers only with this session's own default / runs with your GitHub login",
  pausedWorkspace: 'Carried, but Assistants are paused in this workspace',
  pausedServer: 'Carried, but Assistants are paused on this server',
  ordinary: 'Not carried: it started as an ordinary session',
}

/** What carrying an ordinary session changes: it starts at the line's text, not its icon, and keeps to the measure of prose. */
export async function expectOrdinaryText(bar: Locator) {
  const text = bar.getByText("Until its next start it runs with your GitHub login and your Assistant answers only with this session's own default; from its next start it runs in a restricted sandbox and cannot merge until you allow it.")
  await expect(text).toBeVisible()
  const box = (await text.boundingBox())!
  const words = (await bar.getByText(lines.ordinary).boundingBox())!
  const indent = await text.evaluate((el) => parseFloat(getComputedStyle(el).paddingLeft))
  expect(box.x + indent, 'starts at the line\'s text').toBeCloseTo(words.x, 0)
  const measure = await text.evaluate((el) => parseFloat(getComputedStyle(el).maxWidth))
  expect(box.width, 'within the measure of prose').toBeLessThanOrEqual(measure)
}
