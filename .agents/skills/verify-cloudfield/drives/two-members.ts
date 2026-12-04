#!/usr/bin/env bun
// Two members on one server, each through their own gateway: alice launches
// a session and saves a private preference; bob, a collaborator of
// `project`, sees the session but not the preference; alice hands the
// session to bob. Needs a run launched with --second-member.
// Run: control-cloudfield drive <run> drives/two-members.ts [--viewport phone]

export default async function ({ page, open, step, shot, rpc, cli, note, expect, viewport, bob }) {
  if (!bob) throw new Error('this run has no second member; launch it with `control-cloudfield launch --second-member`')
  const phone = viewport === 'phone'
  const press = (target) => (phone ? target.tap() : target.click())
  // A new name per drive, so a re-run on the same instance finds only its own session and preference.
  const stamp = Date.now().toString(36)
  const task = `Two members ${stamp}`
  const secret = `Prefer tabs over spaces ${stamp}`
  let runID = ''

  await step("both gateways answer as their own member", async () => {
    const [alice, other] = [await rpc('server.info'), await bob.rpc('server.info')]
    if (alice.member.role !== 'super_admin') throw new Error(`alice is ${alice.member.role}, not super_admin`)
    if (other.member.id !== bob.member_id || other.member.role !== 'collaborator') {
      throw new Error(`bob's gateway signs in as ${other.member.id} (${other.member.role}), not ${bob.member_id} (collaborator)`)
    }
    note('alice', { id: alice.member.id, role: alice.member.role })
    note('bob', { id: other.member.id, role: other.member.role })
  })

  await step('alice launches a session from New session', async () => {
    await open()
    const newSession = phone
      ? page.getByRole('navigation', { name: 'Main navigation' }).getByRole('button', { name: 'New session' })
      : page.getByRole('navigation', { name: 'Cloudfield' }).getByRole('button', { name: 'New session' })
    await press(newSession)
    const dialog = page.getByRole('dialog', { name: 'New session' })
    await dialog.getByLabel('Task').fill(task)
    await press(dialog.getByRole('button', { name: 'Launch', exact: true }))
    await expect(dialog).toBeHidden()
    await expect(page.getByRole('log', { name: 'Chat' }).getByText('pong').first()).toBeVisible({ timeout: 120_000 })
    const { runs } = await rpc('run.list')
    runID = runs.find((r) => r.task === task)?.id ?? ''
    if (!runID) throw new Error(`run.list has no session with task ${task}`)
    note('run_id', runID)
  })
  await shot('alice-session')

  await step('alice saves a private preference in Settings → Memory', async () => {
    await open('page=settings&id=memory')
    await expect(page.getByText(/Only you can see these\./)).toBeVisible()
    await page.getByRole('textbox', { name: 'Add a preference' }).fill(secret)
    await press(page.getByRole('button', { name: 'Add', exact: true }))
    await expect(page.getByRole('list', { name: 'Preferences' })).toContainText(secret)
  })
  await shot('alice-preference')

  await step("bob's dashboard shows alice's session in the shared workspace", async () => {
    await bob.open('run=' + runID)
    await expect(bob.page.getByRole('heading', { name: task, exact: true }).first()).toBeVisible()
    await expect(bob.page.getByRole('log', { name: 'Chat' }).getByText('pong').first()).toBeVisible()
  })
  await bob.shot('alice-session')

  await step("bob's Settings → Memory does not show alice's preference", async () => {
    await bob.open('page=settings&id=memory')
    await expect(bob.page.getByText(/Only you can see these\./)).toBeVisible()
    await expect(bob.page.getByRole('heading', { name: 'Nothing remembered yet' })).toBeVisible()
    await expect(bob.page.getByText(secret)).toHaveCount(0)
    const seen = await bob.rpc('preference.list', { include_disabled: true })
    if (seen.preferences.length !== 0) throw new Error(`bob's preference.list holds ${JSON.stringify(seen.preferences)}`)
    const own = await rpc('preference.list', { include_disabled: true })
    if (!own.preferences.some((p) => p.text === secret)) throw new Error("alice's preference.list lacks her preference")
  })
  await bob.shot('no-preference')

  await step('the CLI answers as each member', async () => {
    for (const [who, run] of [['alice', cli], ['bob', bob.cli]]) {
      const res = run('sessions', runID)
      if (res.code !== 0 || !/^agent +mock$/m.test(res.stdout)) throw new Error(`${who}: cloudfield sessions ${runID} exited ${res.code}: ${res.stdout}${res.stderr}`)
    }
  })

  await step('alice hands the session to bob', async () => {
    await rpc('run.handoff', { run_id: runID, to_member_id: bob.member_id })
    await expect.poll(async () => (await bob.rpc('run.get', { run_id: runID })).run.member_id).toBe(bob.member_id)
    note('owner_after_handoff', bob.member_id)
    await bob.open('run=' + runID)
    await expect(bob.page.getByRole('heading', { name: task, exact: true }).first()).toBeVisible()
  })
  await bob.shot('after-handoff')
}
