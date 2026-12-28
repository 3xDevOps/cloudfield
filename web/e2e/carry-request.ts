// A carried session's request to its owner to start it as an ordinary
// session, planted for carry-request.spec.ts and its phone half. A session
// refused a start it can only make carried takes minutes of sandbox starts
// and a real agent login, so e2e/ended-session.ts plants the session and the
// server's Needs you item for its request is answered here, in the server's
// words.

import type { Locator, Page, WebSocketRoute } from '@playwright/test'
import { plantEnded } from './ended-session'
import { type Cloudfield, expect } from './fixtures'
import { GatewayClient } from './harness/client'

const ago = (minutes: number) => new Date(Date.now() - minutes * 60_000).toISOString()
export const session = 'Add retry to the nightly export job'
// carry.RequestTitle for a start request and its parts (carry.StartParts), and confine.go's refusal, for a repository
// that uses Git LFS. With the failure of the start allowed before, so the request runs long.
export const question = `Start "${session}" as an ordinary session, with your GitHub login?`
export const why = 'It cannot start as a carried session: a repository uses Git LFS.'
export const failed = 'sandbox did not start: git checkout: error: Your local changes to the following files would be overwritten by checkout: ' +
  'docs/export-schedule.md, internal/export/retry.go, internal/export/retry_test.go, internal/export/backoff.go'
const title = `${question} ${why} The start you allowed before failed: ${failed}.`
const refusal = 'sandbox did not start: This session ran as a carried session before and can only run that way. It cannot right now: a repository uses Git LFS. Fix that, or start a new session.'
export const noDevice = 'Starting it needs the Cloudfield app or CLI on a signed-in device.'

/** Plants the session and its start request, on the server's own dashboard when `server`; returns the Needs you URL, the
 * run.input.respond calls the page sends, and `restate`, which sends the page a status event with a new reason only. */
export async function plantRequest(page: Page, cloudfield: Cloudfield, server = false): Promise<{ url: string; sent: unknown[]; restate: () => void }> {
  // The hold's start, HeldForOwnerAt: the request's wait (carry.ShownSince), the session's status_changed_at
  // (Run.StatusSince) and, as the scheduler shows the request among the session's inputs from it, needs_you_since.
  const held = ago(25)
  const { url } = await plantEnded(page, cloudfield, true, {
    status: 'needs-attention', state: 'needs-you', reason: refusal, finished_at: null, finish_unopened: false, status_changed_at: held,
    pending_inputs: [{ id: 'carry-q8w2', session_id: 'cloudfield-carry', kind: 'permission', title }], needs_you_since: held,
  })
  const gateway = new URL(url)
  const { workspaces } = await new GatewayClient(gateway.host, gateway.searchParams.get('token')!).rpc<{ workspaces: { id: string }[] }>('workspace.list')
  let socket: WebSocketRoute | undefined
  await page.routeWebSocket(/\/ws\/events/, (ws) => {
    ws.connectToServer()
    socket = ws
  })
  // A write with a new reason while the hold lasts, such as a failed retry's: its event carries the hold's start.
  // Seq 0 is outside the server's own sequence, so the page applies it without replaying.
  const restate = () => socket!.send(JSON.stringify({
    id: 'evt-run-status-6', seq: 0, time: new Date().toISOString(), workspace_id: workspaces[0].id, run_id: 'run-ended-1', actor_id: '', type: 'run.status',
    payload: { from: 'needs-attention', to: 'needs-attention', state: 'needs-you', reason: `${refusal} It was tried again.`, status_seq: 6, held_since: held },
  }))
  // sshd carryItems: the request's item, with the server's two answers.
  await page.route('**/api/v1/attention.list', (route) => route.fulfill({ json: { items: [{
    kind: 'permission', run_id: 'run-ended-1', workspace_id: workspaces[0].id, title: session, harness: 'claude', reason: 'Permission requested', since: held,
    request: { id: 'carry-q8w2', kind: 'permission', title, carry: true, carry_kind: 'unconfined_start', carry_question: question, carry_reason: why, carry_failed: failed, options: [
      { id: 'allow-once', label: 'Start with my GitHub login', kind: 'allow_once' },
      { id: 'deny-once', label: 'Keep it stopped', kind: 'reject_once' },
    ] },
  }] } }))
  if (server) {
    await page.route('**/api/v1/capabilities', async (route) => {
      const response = await route.fetch()
      await route.fulfill({ response, json: { ...(await response.json()), gateway: 'server' } })
    })
  }
  const sent: unknown[] = []
  await page.route('**/api/v1/server.sysbox.status', (route) => route.fulfill({ json: { state: 'on' } }))
  await page.route('**/api/v1/run.input.respond', (route) => {
    sent.push(route.request().postDataJSON())
    return route.fulfill({ json: {} })
  })
  return { url: `${url}&page=needs-you`, sent, restate }
}

export const requestCard = (page: Page) => page.getByRole('list', { name: 'Needs you' }).getByRole('listitem').filter({ hasText: question })

/** locator's box, read once it is laid out: a list refresh can replace a node between two reads. */
export async function box(locator: Locator) {
  let measured: Awaited<ReturnType<Locator['boundingBox']>> = null
  await expect.poll(async () => (measured = await locator.boundingBox())).not.toBeNull()
  return measured!
}
