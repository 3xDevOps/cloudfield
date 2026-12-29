// A session that answered, open or closed (an end keeps nothing of its
// sandbox), and a workspace setup script that fails or holds the start of the
// next sandbox. Docker runs the setup script inside Start, so a held script
// keeps a start on its first step for as long as a spec needs to look at it.

import { writeFileSync } from 'node:fs'
import path from 'node:path'
import type { Page } from '@playwright/test'

import { expect, type Cloudfield, type Member } from './fixtures'
import { memberID, seedWorkspace } from './harness/setup'

/** What the failing setup script prints, which the session's start error never quotes. */
export const setupRefusal = 'the package mirror did not answer'

export interface Session {
  status: string
  finished_at: string | null
  sandbox?: { state: string; step?: string; error?: string; ended_before?: string }
}

/** An Enhanced Claude Code session, open in `page`, that answered `demo`. */
export async function answeredSession(page: Page, cloudfield: Cloudfield) {
  const member = await cloudfield.member('alice')
  await seedWorkspace(member, cloudfield.server, await cloudfield.seedRepo('project'))
  const id = await memberID(member)
  cloudfield.installClaudeACPMock(id)
  const { workspaces } = await member.api.rpc<{ workspaces: { id: string }[] }>('workspace.list')
  const workspace = workspaces[0].id
  const { run } = await member.api.rpc<{ run: { id: string } }>('run.launch', { workspace_id: workspace, harness: 'claude', mode: 'acp', task: 'demo' })
  const read = async () => (await member.api.rpc<{ run: Session }>('run.get', { run_id: run.id })).run

  await page.goto(`${member.url}&run=${run.id}`)
  await expect(page.getByRole('log', { name: 'Chat' }).getByText('The totals now round to cents before they are returned.')).toBeVisible({ timeout: 120_000 })
  // The answer shows before its turn ends, and the Close dialog drops a close the turn's end lands under as stale.
  await expect.poll(async () => (await read()).status, { timeout: 60_000 }).toBe('needs-attention')
  return { member, runID: run.id, workspace, home: cloudfield.server.memberHome(id), read }
}

/** The answered session, closed through the API. */
export async function closedSession(page: Page, cloudfield: Cloudfield) {
  const session = await answeredSession(page, cloudfield)
  await session.member.api.rpc('run.close', { run_id: session.runID, outcome: 'abandoned' })
  await expect.poll(async () => {
    const closed = await session.read()
    return [closed.status, closed.sandbox?.state]
  }).toEqual(['abandoned', 'none'])
  return session
}

const setup = (member: Member, workspace: string, script: string) =>
  member.api.rpc('workspace.environment.set', { workspace_id: workspace, setup_script: script })

/** Makes every later sandbox start in the workspace fail in its setup script. */
export const failSetup = (member: Member, workspace: string) => setup(member, workspace, `echo '${setupRefusal}'; exit 3`)

/**
 * Holds every later sandbox start in the workspace in its setup script until
 * the returned call releases it. `home` is the member home a sandbox mounts
 * as $HOME.
 */
export async function holdSetup(member: Member, workspace: string, home: string): Promise<() => void> {
  await setup(member, workspace, 'until [ -e "$HOME/.e2e-setup-go" ]; do sleep 0.2; done')
  return () => writeFileSync(path.join(home, '.e2e-setup-go'), '')
}
