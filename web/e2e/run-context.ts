// A workspace with the knowledge switch on, rules written through the real
// `cfd knowledge write`, and two sessions: one launched before the
// switch, which got the team memory brief, and one after, which got a
// context pack. The dashboard gateway refuses the knowledge write methods,
// so the rules go through the CLI over the member's own SSH link.

import { execFileSync } from 'node:child_process'
import path from 'node:path'
import { expect } from '@playwright/test'

import type { Cloudfield, Member } from './fixtures'
import { binaries } from './harness/paths'
import { memberID, seedWorkspace } from './harness/setup'

/** Keeps the stub agent running, so the session stays live while Details is read. */
const idleAgent = 'sleep 600'

const shortRules = [
  'Run make lint before every push.',
  'Keep pull requests under 400 lines; say in the description why a larger one cannot be split.',
]

/** Five rules near the 2 KiB limit, so the authority block passes its 8 KiB budget. */
const longRules = ['database migrations', 'release notes', 'dashboard screenshots', 'flaky tests', 'API changes'].map((topic) =>
  `Checklist for ${topic}.\n` +
  Array.from({ length: 19 }, (_, i) => `${i + 1}. Before you finish work on ${topic}, check step ${i + 1} and record it in the pull request.`).join('\n'),
)

function knowledge(member: Member, ...args: string[]): string {
  return execFileSync(binaries().cli, ['knowledge', ...args], {
    env: { ...process.env, HOME: member.home, CLOUDFIELD_CONFIG_DIR: path.join(path.dirname(member.home), 'config'), SSH_AUTH_SOCK: '' },
    encoding: 'utf8',
    timeout: 60_000,
  })
}

export interface ContextScenario {
  alice: Member
  workspaceID: string
  before: string
  after: string
  shortRules: string[]
}

export async function contextScenario(cloudfield: Cloudfield): Promise<ContextScenario> {
  const alice = await cloudfield.member('alice')
  const repo = await cloudfield.seedRepo('project')
  await seedWorkspace(alice, cloudfield.server, repo)
  const workspaceID = (await alice.api.rpc<{ workspaces: { id: string }[] }>('workspace.list')).workspaces[0].id
  cloudfield.installAgent(await memberID(alice), 'claude', idleAgent)
  const launch = async (task: string) =>
    (await alice.api.rpc<{ run: { id: string } }>('run.launch', { workspace_id: workspaceID, harness: 'claude', task })).run.id

  const before = await launch('tidy the README before the switch')
  await alice.api.rpc('workspace.settings', { workspace_id: workspaceID, knowledge: true })
  for (const text of [...shortRules, ...longRules]) knowledge(alice, 'write', text)
  const after = await launch('ship the release notes')
  await expect.poll(async () => (await delivery(alice, after)).delivery?.seq ?? 0, { timeout: 180_000 }).toBe(1)
  return { alice, workspaceID, before, after, shortRules }
}

export function delivery(member: Member, runID: string) {
  return member.api.rpc<{ switched_on: boolean; delivery?: { seq: number } }>('knowledge.delivery', { run_id: runID })
}
