#!/usr/bin/env bun
// features/message-and-permission.md, every entry point in the order that
// feature file gives: send, ask and answer (Needs you, board, `u`, keys,
// click), queue and interrupt, then the same from the CLI. Entry points a
// viewport cannot reach are reported with unreached().
// Run: control-cloudfield drive <run> drives/message-permission.ts [--viewport phone]

export default async function ({ page, open, step, shot, rpc, cli, note, unreached, expect, viewport, state }) {
  const phone = viewport === 'phone'
  unreached('cloudfield message --steer', 'the mock accepts a steer and does not change its turn, so steering is not provable here')
  const press = async (locator) => (phone ? locator.tap() : locator.click())
  // A new name per drive, so a re-run on the same instance finds only its own session in the lists.
  const task = `Message and permission on ${viewport} ${Date.now().toString(36)}`

  const { run } = await rpc('run.launch', { workspace_id: state.workspace_id, harness: 'mock', mode: 'acp', task })
  const id = run.id
  note('run_id', id)

  const log = page.getByRole('log', { name: 'Chat' })
  // Chat renders only the rows near the bottom, so assert on the newest row, never on a count.
  const newest = log.getByRole('article').last()
  const box = page.getByRole('combobox', { name: 'Message the agent' })
  const card = page.locator(`[id="session-request-docked-${id}"]`)
  const interrupt = page.getByRole('button', { name: 'Interrupt the agent' })
  const send = async (text) => {
    // A message sent while a turn runs steers it, and the mock drops a steer: wait for the turn to end.
    await expect(interrupt).toBeHidden({ timeout: 60_000 })
    await box.fill(text)
    if (phone) await page.getByRole('button', { name: 'Send', exact: true }).tap()
    else await box.press('Enter')
  }
  const ask = async () => {
    await send('ask permission')
    await expect(card).toContainText('rm -rf build', { timeout: 60_000 })
    // The step row (`Running rm -rf build`, `Waiting for approval`) or the live row after it
    // (`Waiting for your approval: rm -rf build`), web/src/store/session-rows.ts liveActivity.
    await expect(newest).toContainText(/Running rm -rf build\s*Waiting for approval|Waiting for your approval: rm -rf build/)
  }
  const attention = () => rpc('attention.list').then((a) => a.items.filter((item) => item.run_id === id))

  await step('open the session; the first reply is pong', async () => {
    await open('run=' + id)
    await expect(log.getByText('pong', { exact: true }).first()).toBeVisible({ timeout: 120_000 })
  })

  await step('message-send: demo from the composer', async () => {
    await send('demo')
    await expect(newest).toContainText('The totals now round to cents before they are returned.', { timeout: 60_000 })
  })
  await shot('message-send')

  await step('permission: ask; card, page status and Chat', async () => {
    await ask()
    await expect(page.getByText('Answer the request above to continue.')).toBeVisible()
  })
  await shot('permission-card')

  await step('permission-needs-you: attention.list has the request', async () => {
    await expect.poll(async () => (await attention()).map((item) => item.kind)).toEqual(['permission'])
    note('attention_waiting', await attention())
  })

  await step('permission-needs-you: page Needs you lists the session', async () => {
    await open('page=needs-you')
    await expect(page.getByRole('heading', { name: 'Needs you', level: 1 })).toBeVisible()
    await expect(page.getByRole('list', { name: 'Needs you' }).getByRole('group', { name: task })).toBeVisible()
  })
  await shot('needs-you-page')

  await step('permission-needs-you: board column Needs you holds the session', async () => {
    await open('page=board')
    const column = page.getByRole('main').getByRole('region', { name: 'Needs you', exact: true })
    await expect(column.getByRole('heading', { name: task })).toBeVisible()
    await expect(page.getByRole('main').getByRole('region', { name: 'Working', exact: true }).getByRole('heading', { name: task })).toHaveCount(0)
  })
  await shot('board-needs-you')

  if (phone) {
    unreached('u (next session that needs you)', 'needs a keyboard; a phone has none')
    await step('reopen the session', async () => {
      await open('run=' + id)
      await expect(card).toContainText('rm -rf build')
    })
  } else {
    await step('permission-needs-you: u opens the session that needs you', async () => {
      // u steps through the sidebar's Needs you group in turn; other waiting sessions come first.
      const waiting = (await rpc('attention.list')).items.length
      for (let i = 0; i < waiting && !page.url().includes(`run=${id}`); i++) {
        const before = page.url()
        // A text field takes the key as typing, so focus leaves it first.
        await page.locator('body').click({ position: { x: 5, y: 5 } })
        await page.keyboard.press('u')
        await expect.poll(() => page.url()).not.toBe(before)
      }
      await expect(page).toHaveURL(new RegExp(`run=${id}`))
      await expect(card).toContainText('rm -rf build')
    })
  }

  const answerButton = phone
    ? page.getByRole('main').getByRole('button', { name: 'Answer', exact: true })
    : page.getByRole('toolbar', { name: 'Session actions' }).getByRole('button', { name: 'Answer', exact: true })
  const answer = async () => {
    await press(answerButton)
    await expect(card).toBeFocused()
  }
  if (phone) {
    unreached('keys 1 and 2 on the card', 'need a keyboard; a phone has none')
    await step('permission-dashboard: tap Answer, then Allow on the card', async () => {
      await answer()
      await card.getByRole('button', { name: 'Allow', exact: true }).tap()
      await expect(newest).toContainText('permission: allow', { timeout: 30_000 })
      await expect(card).toHaveCount(0)
    })
    await shot('answered-allow')
  } else {
    await step('permission-dashboard: Answer focuses the card, 2 rejects', async () => {
      await answer()
      await page.keyboard.press('2')
      await expect(newest).toContainText('permission: reject', { timeout: 30_000 })
      await expect(card).toHaveCount(0)
    })
    await shot('answered-key-2')
    await step('permission-dashboard: ask again, Answer, 1 allows', async () => {
      await ask()
      await answer()
      await page.keyboard.press('1')
      await expect(newest).toContainText('permission: allow', { timeout: 30_000 })
      await expect(card).toHaveCount(0)
    })
    await shot('answered-key-1')
  }

  await step('permission-dashboard: ask again, click Reject', async () => {
    await ask()
    await press(card.getByRole('button', { name: 'Reject', exact: true }))
    await expect(newest).toContainText('permission: reject', { timeout: 30_000 })
    await expect.poll(attention).toEqual([])
  })
  await shot('answered-reject')

  await step('message-queue: type during a running turn', async () => {
    await send('wait')
    await expect(interrupt).toBeVisible({ timeout: 30_000 })
    await box.fill('after the wait')
    await expect(interrupt).toBeHidden()
    // The mock can steer, so the pill reads Steer until the queue chord is held (pillFor, composer-state.ts).
    await expect(page.getByRole('button', { name: 'Steer', exact: true })).toBeVisible()
  })
  if (phone) {
    await step('message-queue: a phone has no Queue control', async () => {
      await expect(page.getByRole('button', { name: 'Queue', exact: true })).toHaveCount(0)
    })
    unreached('message-queue', 'a coarse pointer has no Queue control: the pill reads Steer while the agent steers, and Ctrl/Cmd+Shift+Enter needs a keyboard')
    await shot('queue-unreached')
    await box.fill('')
  } else {
    await step('message-queue: Ctrl/Cmd+Shift+Enter queues', async () => {
      await box.press('ControlOrMeta+Shift+Enter')
      await expect(page.locator('[data-slot="message-row"]').filter({ hasText: 'after the wait' })).toContainText('Queued')
    })
    await shot('queued')
  }

  await step('message-interrupt: Interrupt the agent', async () => {
    await press(interrupt)
    const cancelled = phone ? newest : log.getByRole('article').filter({ hasText: /^Cancelled in/ }).last()
    await expect(cancelled).toContainText(/^Cancelled in/, { timeout: 30_000 })
  })
  if (!phone) {
    await step('message-queue: the queued message is delivered after the interrupt', async () => {
      const delivery = async () => {
        const { messages } = await rpc('run.room.list', { workspace_id: state.workspace_id, run_id: id })
        const queued = messages.find((m) => m.body === 'after the wait')
        return queued && `${queued.state} ${queued.agent_delivery}`
      }
      await expect.poll(delivery, { timeout: 30_000 }).toBe('sent delivered')
      note('queued_delivery', await delivery())
      await expect(newest).toContainText('pong', { timeout: 30_000 })
    })
  }
  await shot('interrupted')

  await step('message-cli: cloudfield message', async () => {
    // Sent while the last turn still runs, it prints `queued behind the agent's current turn` instead.
    await expect(interrupt).toBeHidden({ timeout: 60_000 })
    const sent = cli('message', id, 'hello from the terminal')
    if (sent.code !== 0 || !sent.stdout.includes(`delivered to session ${id}`)) throw new Error(JSON.stringify(sent))
    await expect(log.getByRole('article').filter({ hasText: 'hello from the terminal' })).toBeVisible({ timeout: 30_000 })
    await expect(newest).toContainText('pong', { timeout: 30_000 })
    await expect(newest).not.toContainText('hello from the terminal')
  })
  await shot('cli-message')

  let requestID = ''
  await step('permission-cli: cloudfield sessions shows the waiting request', async () => {
    const sent = cli('message', id, 'ask permission')
    if (sent.code !== 0) throw new Error(JSON.stringify(sent))
    await expect(card).toContainText('rm -rf build', { timeout: 60_000 })
    // The server lists the session a moment after the card shows; a failed call is not retried.
    for (const deadline = Date.now() + 30_000; ;) {
      const listed = cli('sessions', '--needs-you')
      if (listed.code !== 0) throw new Error(`cloudfield sessions --needs-you failed: ${JSON.stringify(listed)}`)
      if (listed.stdout.includes(id)) break
      if (Date.now() > deadline) throw new Error(`cloudfield sessions --needs-you lacks ${id} after 30 s: ${listed.stdout}`)
      await page.waitForTimeout(500)
    }
    const shown = cli('sessions', id)
    const found = shown.stdout.match(/pending\s+permission\s+(\S+)/)
    if (!found || !/status\s+Needs you/.test(shown.stdout)) throw new Error(`cloudfield sessions ${id}: ${shown.stdout}${shown.stderr}`)
    requestID = found[1]
    // One command per once option, and an --always line under allow (cmd/aether/answer.go answerOptions).
    const commands = shown.stdout.split('\n').map((line) => line.split('#')[0].trim())
    for (const option of ['allow', 'allow --always', 'reject']) {
      if (!commands.some((command) => command.endsWith(` answer ${id} ${requestID} ${option}`))) throw new Error(`cloudfield sessions ${id} has no answer command for ${option}: ${shown.stdout}${shown.stderr}`)
    }
    const always = cli('answer', id, requestID, 'allow-always')
    note('answer_allow_always', always)
    if (always.code !== 1 || !always.stdout.includes('option allow-always is not allow once or reject once')) throw new Error(`cloudfield answer ... allow-always was not refused as an always option: ${JSON.stringify(always)}`)
    note('request_id', requestID)
  })
  await shot('cli-permission-card')

  await step('permission-cli: cloudfield answer allow', async () => {
    const answered = cli('answer', id, requestID, 'allow')
    if (answered.code !== 0 || !answered.stdout.includes(`permission ${requestID}: answered allow (Allow)`)) throw new Error(JSON.stringify(answered))
    await expect(newest).toContainText('permission: allow', { timeout: 30_000 })
    await expect(card).toHaveCount(0)
  })
  await shot('cli-answered')

  await step('message-cli: cloudfield interrupt', async () => {
    await send('wait')
    await expect(interrupt).toBeVisible({ timeout: 30_000 })
    const sent = cli('interrupt', id)
    if (sent.code !== 0 || !sent.stdout.includes(`sent an interrupt to session ${id}`)) throw new Error(JSON.stringify(sent))
    await expect(newest).toContainText(/^Cancelled in/, { timeout: 30_000 })
  })
  await shot('cli-interrupted')
}
