import { expect, test } from './fixtures'
import { join, seedWorkspace } from './harness/setup'
import { assistantMemoryServer, MemorySettings } from './pages/memory-settings'

test.use({ colorScheme: 'dark', serverOptions: assistantMemoryServer })

test('with Team off a shared workspace note stays on its owner’s Memory page', async ({ page, aether }) => {
  const owner = await aether.member('member-a')
  await seedWorkspace(owner, aether.server, await aether.seedRepo('shop'), 'shop')
  const other = await aether.member('member-b')
  await join(owner, other, aether.server, 'member-b')
  const { workspaces } = await owner.api.rpc<{ workspaces: { id: string; name: string }[] }>('workspace.list')
  const workspace = workspaces.find((w) => w.name === 'shop')!.id
  const joined = await other.api.rpc<{ workspaces: { id: string }[] }>('workspace.list')
  expect(joined.workspaces.map((w) => w.id)).toContain(workspace)
  const path = 'context/review.md'
  const { entry } = await owner.api.rpc<{ entry: { id: string; version: number; workspace_id: string } }>('assistant.memory.edit', {
    path, workspace_id: workspace, body: 'Review the release notes.', expected_version: 0,
  })
  expect(entry.workspace_id).toBe(workspace)
  await owner.api.rpc('assistant.memory.share', { id: entry.id, expected_version: entry.version, share: 'shareable' })

  const memory = await MemorySettings.open(page, owner.url, path)
  await expect(memory.document.heading(path)).toBeVisible()
  await expect(page.getByRole('radio', { name: 'Shareable' })).toBeChecked()
  await expect(page.getByRole('button', { name: 'Preview as teammate' })).toHaveCount(0)
  for (const member of [owner, other]) {
    const { features } = await member.api.rpc<{ features: string[] }>('server.info', {})
    expect(features).toContain('assistant-memory')
    expect(features).not.toContain('assistant-memory-peer-preview')
    await expect(member.api.rpc('assistant.memory.peer_preview', {
      workspace_id: workspace, id: entry.id, expected_version: entry.version + 1,
    })).rejects.toThrow(/method not found/)
  }
  await expect(other.api.rpc('assistant.memory.read', { id: entry.id })).rejects.toThrow(/not found/)
})
