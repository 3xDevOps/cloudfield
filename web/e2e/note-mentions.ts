import type { Cloudfield } from './fixtures'
import { join, memberID, seedWorkspace } from './harness/setup'

/** Two members and one session, `enhanced` with the mock agent, and ways for the first to post notes on it and message its agent. */
export async function sharedSession(cloudfield: Cloudfield, enhanced = false) {
  const alice = await cloudfield.member('Alice')
  await seedWorkspace(alice, cloudfield.server, await cloudfield.seedRepo('project'))
  const bob = await cloudfield.member('Bob')
  await join(alice, bob, cloudfield.server, 'Bob Tran')
  const { workspaces } = await alice.api.rpc<{ workspaces: { id: string }[] }>('workspace.list')
  const workspace_id = workspaces[0].id
  if (enhanced) await cloudfield.installACPMock(alice, await memberID(alice))
  const agent = enhanced ? { harness: 'mock', mode: 'acp' } : { harness: 'claude' }
  const { run } = await alice.api.rpc<{ run: { id: string } }>('run.launch', { workspace_id, ...agent, task: 'Move the totals to cents' })
  const bobID = await memberID(bob)
  const naming = (text: string, mention: boolean) => ({
    text: mention ? `Bob Tran ${text}` : text,
    ...(mention && { mentions: [{ member_id: bobID, start: 0, length: 'Bob Tran'.length }] }),
  })
  return {
    alice,
    bob,
    run,
    /** Posts a note; `mention` names Bob in front of it. */
    post: (note: string, mention = false) => {
      const { text: body, ...named } = naming(note, mention)
      return alice.api.rpc('run.room.post', { workspace_id, run_id: run.id, kind: 'comment', body, idempotency_key: note, ...named })
    },
    /** Messages the agent; `mention` names Bob in front of it. */
    tell: (words: string, mention = false) => {
      const { text: message, ...named } = naming(words, mention)
      return alice.api.rpc('run.inject', { run_id: run.id, message, idempotency_key: words, ...named })
    },
  }
}
