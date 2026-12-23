import type { Aether } from './fixtures'
import { join, memberID, seedWorkspace } from './harness/setup'

/** Two members and one session, and a way for the first to post notes on it. */
export async function sharedSession(aether: Aether) {
  const alice = await aether.member('Alice')
  await seedWorkspace(alice, aether.server, await aether.seedRepo('project'))
  const bob = await aether.member('Bob')
  await join(alice, bob, aether.server, 'Bob Tran')
  const { workspaces } = await alice.api.rpc<{ workspaces: { id: string }[] }>('workspace.list')
  const workspace_id = workspaces[0].id
  const { run } = await alice.api.rpc<{ run: { id: string } }>('run.launch', { workspace_id, harness: 'claude', task: 'Move the totals to cents' })
  const bobID = await memberID(bob)
  return {
    alice,
    bob,
    run,
    /** Posts a note; `mention` names Bob in front of it. */
    post: (text: string, mention = false) => alice.api.rpc('run.room.post', {
      workspace_id,
      run_id: run.id,
      kind: 'comment',
      body: mention ? `Bob Tran ${text}` : text,
      idempotency_key: text,
      ...(mention && { mentions: [{ member_id: bobID, start: 0, length: 'Bob Tran'.length }] }),
    }),
  }
}
