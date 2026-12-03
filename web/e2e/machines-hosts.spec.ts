// Settings -> Machines with a host, against a real server and gateways. No
// test can run a second machine that joins, so the host's row is planted in
// the server's database as `host join` would leave it: mode joined, never
// connected.

import { createHash, generateKeyPairSync } from 'node:crypto'
import path from 'node:path'
import { DatabaseSync } from 'node:sqlite'
import type { Page } from '@playwright/test'
import { expect, test } from './fixtures'
import { seedWorkspace } from './harness/setup'

/** An ed25519 key line as the store keeps it, and its SHA256 fingerprint as `ssh-keygen -l` prints it. */
function hostKey(): { line: string; fingerprint: string } {
  const der = generateKeyPairSync('ed25519').publicKey.export({ type: 'spki', format: 'der' })
  const field = (b: Buffer) => Buffer.concat([Buffer.from([0, 0, 0, b.length]), b])
  const blob = Buffer.concat([field(Buffer.from('ssh-ed25519')), field(der.subarray(der.length - 32))])
  return {
    line: `ssh-ed25519 ${blob.toString('base64')}`,
    fingerprint: `SHA256:${createHash('sha256').update(blob).digest('base64').replace(/=+$/, '')}`,
  }
}

function db(dataDir: string, readOnly = true) {
  return new DatabaseSync(path.join(dataDir, 'aether.db'), { readOnly })
}

const card = (page: Page) => page.getByRole('region', { name: 'build-box' })

test('a super admin turns a joined host on after comparing its fingerprint, sets who may use it and removes it; a member allows it for their home', async ({ page, browser, aether }) => {
  const alice = await aether.member('alice')
  await seedWorkspace(alice, aether.server.addr, await aether.seedRepo('project'))
  const invite = await aether.invite(alice)
  const bob = await aether.member('bob')
  await bob.api.local('link.apply', { addr: aether.server.addr, invite, name: 'bob' })

  const key = hostKey()
  const planted = db(aether.server.dataDir, false)
  planted.prepare('INSERT INTO hosts (id, name, public_key, joined_at) VALUES (?, ?, ?, ?)')
    .run('host-e2etest001', 'build-box', key.line, BigInt(Date.now()) * 1_000_000n)
  planted.close()

  await page.goto(`${alice.url}&page=settings&id=machines`)
  await expect(page.getByRole('heading', { name: 'This server (primary)' })).toBeVisible()
  const host = card(page)
  await expect(host.getByText(key.fingerprint)).toBeVisible()
  await expect(host.getByText('Joined, not taking sessions. Compare this fingerprint with the one the command printed, then turn the machine on.')).toBeVisible()
  await expect(host.getByText('Has not connected since this server started.')).toBeVisible()
  await expect(page.getByText('A host runs no sessions in this release. Turning one on does not start sessions there yet.')).toBeVisible()
  await expect(host.getByLabel('Session cap')).toBeDisabled()

  await host.getByRole('radio', { name: 'Only when named' }).click()
  const compare = page.getByRole('dialog', { name: 'Is this the machine you joined?' })
  await expect(compare.getByText(key.fingerprint)).toBeVisible()
  await compare.getByRole('button', { name: 'They match: set to Only when named' }).click()
  await expect(host.getByRole('radio', { name: 'Only when named' })).toHaveAttribute('aria-checked', 'true')

  await host.getByLabel('Session cap').fill('2')
  await host.getByRole('button', { name: 'Save' }).click()
  await host.getByRole('checkbox', { name: 'project' }).click()
  await expect(host.getByRole('checkbox', { name: 'project' })).toHaveAttribute('aria-checked', 'true')

  // What the page shows after a reload is what the server keeps.
  await page.reload()
  await expect(card(page).getByRole('radio', { name: 'Only when named' })).toHaveAttribute('aria-checked', 'true')
  await expect(card(page).getByLabel('Session cap')).toHaveValue('2')
  await expect(card(page).getByRole('checkbox', { name: 'project' })).toHaveAttribute('aria-checked', 'true')

  const context = await browser.newContext({ colorScheme: 'dark' })
  const bobPage = await context.newPage()
  await bobPage.goto(`${bob.url}&page=settings&id=machines`)
  const bobHost = card(bobPage)
  // Wait for his card before checking what it lacks, or the checks pass on an empty page.
  await expect(bobHost.getByRole('switch', { name: 'Let this machine serve my home' })).toBeVisible()
  await expect(bobHost.getByText('Only when named')).toBeVisible()
  await expect(bobHost.getByRole('radiogroup')).toHaveCount(0)
  await expect(bobHost.getByRole('button', { name: 'Remove' })).toHaveCount(0)
  await bobHost.getByRole('switch', { name: 'Let this machine serve my home' }).click()
  await expect(bobHost.getByRole('switch', { name: 'Let this machine serve my home' })).toHaveAttribute('aria-checked', 'true')
  await bobPage.reload()
  await expect(card(bobPage).getByRole('switch', { name: 'Let this machine serve my home' })).toHaveAttribute('aria-checked', 'true')
  await context.close()
  const allowed = db(aether.server.dataDir)
  const homes = allowed.prepare('SELECT COUNT(*) AS n FROM host_members WHERE host_id = ?').get('host-e2etest001') as { n: number }
  allowed.close()
  expect(homes.n).toBe(1)
  // Bob's switch is his own: Alice's stays off.
  await page.reload()
  await expect(card(page).getByRole('switch', { name: 'Let this machine serve my home' })).toHaveAttribute('aria-checked', 'false')

  await card(page).getByRole('button', { name: 'Remove' }).click()
  const remove = page.getByRole('dialog', { name: 'Remove build-box?' })
  await expect(remove.getByText(/Nothing on that machine is erased/)).toBeVisible()
  await remove.getByRole('button', { name: 'Remove build-box' }).click()
  await expect(card(page)).toHaveCount(0)
  await expect(page.getByRole('heading', { name: "The server's machine" })).toBeVisible()

  const stored = db(aether.server.dataDir)
  const row = stored.prepare('SELECT mode, session_cap, removed_at IS NOT NULL AS removed FROM hosts WHERE id = ?').get('host-e2etest001') as { mode: string; session_cap: number; removed: number }
  stored.close()
  expect(row.mode).toBe('named')
  expect(row.session_cap).toBe(2)
  expect(row.removed).toBe(1)
})
