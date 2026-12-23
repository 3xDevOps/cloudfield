// /unwind against a real server: the agent goes on in a copy of its conversation that ends before the message, and Undo
// puts the original back.

import { expect, launchSideSession, test } from './fixtures'
import { dockerReachable } from './harness/server'

test.skip(!dockerReachable(), 'a session needs a reachable Docker daemon')

test('/unwind takes the conversation back to a message, and Undo returns it', async ({ page, aether }) => {
  await page.setViewportSize({ width: 1440, height: 900 })
  const session = await launchSideSession(aether, 'claude', 'acp')
  await page.goto(session.url)
  const log = page.getByRole('log', { name: 'Chat' })
  const box = page.getByRole('combobox', { name: 'Message the agent' })
  const finished = log.getByText(/^Finished/)
  await expect(finished.first()).toBeVisible({ timeout: 60_000 })
  for (const text of ['say pong', 'second message']) {
    await box.fill(text)
    await box.press('Enter')
    await expect(box).toHaveValue('')
    await expect(log.getByText(text, { exact: true })).toBeVisible()
    await expect(page.getByRole('button', { name: 'Interrupt the agent' })).toHaveCount(0, { timeout: 30_000 })
  }

  await box.pressSequentially('/unw')
  await page.getByRole('option', { name: /Stops running processes and subagents/ }).click()
  await page.getByRole('dialog', { name: 'Unwind to a message' }).getByRole('option', { name: /say pong/ }).click()
  await page.getByRole('alertdialog').getByRole('button', { name: 'Unwind', exact: true }).click()
  await expect(log.getByText('Unwound 2 messages')).toBeVisible({ timeout: 60_000 })
  await expect(box).toHaveValue('say pong')
  await expect(log.getByText('second message', { exact: true })).toHaveCount(0)

  await log.getByRole('button', { name: 'Undo the unwind' }).click()
  await expect(log.getByText('second message', { exact: true })).toBeVisible({ timeout: 60_000 })
  await expect(box).toHaveValue('')

  // After a reload the chat is read back from the server's log.
  await log.getByText('second message', { exact: true }).hover()
  await log.getByRole('button', { name: 'Unwind to here' }).last().click()
  await page.getByRole('alertdialog').getByRole('button', { name: 'Unwind', exact: true }).click()
  await expect(log.getByText('Unwound 1 message')).toBeVisible({ timeout: 60_000 })
  await box.fill('third message')
  await box.press('Enter')
  await expect(log.getByText('third message', { exact: true })).toBeVisible({ timeout: 30_000 })
  await page.reload()
  await expect(log.getByText('Unwound 1 message')).toBeVisible({ timeout: 30_000 })
  await expect(log.getByRole('button', { name: 'Undo the unwind' })).toHaveCount(0)
  await expect(log.getByText('second message', { exact: true })).toHaveCount(0)
})
