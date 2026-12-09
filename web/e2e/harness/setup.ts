// The setup a scenario is not about: an admin who has already linked,
// created the workspace and seeded it. It runs through the same gateway the
// browser drives, so nothing here is a stand-in for the real path - it is
// the real path, without spending a browser on it. The one exception is
// sign-in: a member is written into the server's database as a first
// GitHub sign-in through the relay leaves it, since the suite has no relay.

import { execFileSync } from 'node:child_process'
import path from 'node:path'
import type { Page } from '@playwright/test'

import type { Member } from '../fixtures'
import type { InviteResult, RepoPushResult, WorkspaceResult } from './client'
import { repoRoot, scratchDir } from './paths'
import type { Server } from './server'

/** The server's id for whoever this gateway is linked as. */
export async function memberID(member: Member): Promise<string> {
  const info = await member.api.rpc<{ member: { id: string } }>('server.info')
  return info.member.id
}

/**
 * Mints an invite code, which only an admin may do. The member it admits is
 * granted every workspace the admin reaches now. Only scenarios about
 * joining by code use it; `join` adds a member otherwise.
 */
export async function invite(admin: Member): Promise<string> {
  const { workspaces } = await admin.api.rpc<{ workspaces: { id: string }[] }>('workspace.list')
  const workspace_ids = workspaces.map((w) => w.id)
  return (await admin.api.rpc<InviteResult>('member.invite', { workspace_ids })).code
}

/**
 * internal/store/storetest/seedmember, built once per worker, or the one
 * CLOUDFIELD_E2E_SEEDMEMBER names, which verify-cloudfield builds ahead.
 */
let seeder = process.env.CLOUDFIELD_E2E_SEEDMEMBER || undefined

function seedMemberBinary(): string {
  if (!seeder) {
    seeder = path.join(scratchDir(), 'seedmember')
    execFileSync('go', ['build', '-o', seeder, './internal/store/storetest/seedmember'], {
      cwd: repoRoot,
      stdio: 'inherit',
    })
  }
  return seeder
}

/**
 * No edge listens here. The link is by server id and the server's direct
 * address, which every call reaches first; a call the address cannot take
 * fails at once instead of reaching a real relay.
 */
const noEdge = 'http://127.0.0.1:9'

/**
 * A claim link through `noEdge`, for the sign-in screen: signing in there
 * fails at once with the gateway's own error rather than reaching a real
 * relay.
 */
export const unreachableClaimLink = `cloudfield://claim?edge=${encodeURIComponent(noEdge)}&server=abcdefghijklmnopqrstuvwxyz#abcdefghijklmnop`

/**
 * Makes `member` a member of `server` with `role` and the display name
 * `displayName`: a GitHub identity whose device key, made in the member's
 * config directory as `cloudfield login` would, is approved. The gateway
 * then links by server id and the server's direct address, as a link named
 * `link`. Returns the member's id.
 */
async function signIn(member: Member, server: Server, role: string, displayName: string, link: string): Promise<string> {
  const out = execFileSync(seedMemberBinary(), ['--data-dir', server.dataDir, '--name', displayName, '--role', role], {
    env: { ...process.env, AETHER_CONFIG_DIR: member.configDir },
    encoding: 'utf8',
  })
  const seeded = JSON.parse(out) as { member_id: string; server_id: string }
  await member.api.local('edge.link', { server_id: seeded.server_id, addr: server.addr, edge: noEdge, name: link })
  return seeded.member_id
}

/**
 * Shows `page` its link without the edge. A page linked through an edge
 * keeps no saved state and no unfinished New session form across a reload
 * (docs/privacy.md), so scenarios about those need a page that keeps them,
 * as the server's own dashboard does. Every call still takes the link
 * signIn made.
 */
export async function keepSavedState(page: Page): Promise<void> {
  await page.route('**/local/v1/link.status', async (route) => {
    const response = await route.fetch()
    const { edge_url: _edge, ...status } = (await response.json()) as Record<string, unknown>
    await route.fulfill({ response, json: status })
  })
}

/**
 * Signs `member` in as the server's super admin. It is named admin, as the
 * first member of a fresh server was before members signed in with GitHub.
 */
export async function signInAdmin(member: Member, server: Server, link = member.name): Promise<void> {
  await signIn(member, server, 'super_admin', 'admin', link)
}

/**
 * Adds `member` as a collaborator named `name`, granted every workspace the
 * admin reaches now, as an invitation does, and signs it in.
 */
export async function join(admin: Member, member: Member, server: Server, name = member.name): Promise<void> {
  const id = await signIn(member, server, 'collaborator', name, name)
  const { workspaces } = await admin.api.rpc<{ workspaces: { id: string }[] }>('workspace.list')
  for (const w of workspaces) {
    await admin.api.rpc('workspace.access.grant', { workspace_id: w.id, member_ids: [id] })
  }
}

/**
 * Signs the admin in, creates a workspace and pushes `repo`'s base branch
 * into it, which is the state a second member joins. Returns the commit the
 * workspace's base branch now points at.
 */
export async function seedWorkspace(
  admin: Member,
  server: Server,
  repo: string,
  name = 'project',
): Promise<string> {
  await signInAdmin(admin, server)
  const { workspace } = await admin.api.rpc<WorkspaceResult>('workspace.add', {
    name,
    base_branch: 'main',
    environment: {},
  })
  await admin.api.local('link.repo', { repo, workspace_id: workspace.id })
  const push = await admin.api.local<RepoPushResult>('repo.push', {
    workspace_id: workspace.id,
  })
  if (push.state !== 'pushed') {
    throw new Error(`seedWorkspace: repo.push answered ${push.state}: ${push.output}`)
  }
  return push.local_commit
}
