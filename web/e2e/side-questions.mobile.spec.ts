// /btw on a phone: Ask opens the Side questions bottom sheet with the answer,
// and More opens it again with the question kept.

import { launchSideSession } from './fixtures'
import { dockerReachable } from './harness/server'
import { expect, test } from './mobile'

test.skip(!dockerReachable(), 'a session needs a reachable Docker daemon')

for (const [harness, mode] of [['claude', 'acp'], ['omp', 'acp'], ['pi', 'acp'], ['omp', 'tui']] as const) {
  test(`/btw opens the ${harness} ${mode} side answer in the bottom sheet, and More opens it again`, async ({ page, cloudfield }) => {
    const session = await launchSideSession(cloudfield, harness, mode)
    await page.goto(session.url)
    const chat = mode === 'acp' ? page.getByRole('log', { name: 'Chat' }) : page.locator('.xterm-rows:not([data-cloudfield-frozen-view] *)')
    await expect(chat).toContainText(mode === 'acp' ? 'Finished' : 'Ready', { timeout: 60_000 })
    if (mode === 'tui') await page.getByRole('tab', { name: 'Chat', exact: true }).tap()
    await page.getByRole(mode === 'acp' ? 'combobox' : 'textbox', { name: 'Message the agent' }).fill('/btw what is left?')
    await page.getByRole('button', { name: 'Ask', exact: true }).tap()

    const sheet = page.getByRole('dialog', { name: 'Side questions' })
    await expect(sheet.getByRole('listitem')).toContainText('Side answer: what is left?', { timeout: 30_000 })
    const viewport = page.viewportSize()!
    await expect.poll(async () => {
      const box = await sheet.boundingBox()
      return box && { x: box.x, width: box.width, bottom: Math.round(box.y + box.height) }
    }).toEqual({ x: 0, width: viewport.width, bottom: viewport.height })
    await sheet.getByRole('button', { name: 'Close side questions' }).tap()
    await expect(sheet).toBeHidden()
    await expect(chat).not.toContainText('what is left?')
    expect(await session.chat()).not.toContain('what is left?')

    await page.getByRole('button', { name: 'More', exact: true }).tap()
    await page.getByRole('menuitem', { name: 'Side questions' }).tap()
    await expect(sheet.getByRole('listitem')).toContainText('Side answer: what is left?')
  })
}

for (const [harness, mode] of [['codex', 'acp'], ['antigravity', 'tui']] as const) {
  test(`phone ${harness} /btw offers setup instead of sending without an Assistant login`, async ({ page, cloudfield }) => {
    const session = await launchSideSession(cloudfield, harness, mode)
    await page.goto(session.url)
    const chat = mode === 'acp' ? page.getByRole('log', { name: 'Chat' }) : page.locator('.xterm-rows:not([data-cloudfield-frozen-view] *)')
    await expect(chat).toContainText(mode === 'acp' ? 'Finished' : 'Ready', { timeout: 60_000 })
    if (mode === 'tui') await page.getByRole('tab', { name: 'Chat', exact: true }).tap()
    const box = page.getByRole(mode === 'acp' ? 'combobox' : 'textbox', { name: 'Message the agent' })
    const ask = page.getByRole('button', { name: 'Ask', exact: true })
    const consent = page.getByRole('alertdialog', { name: 'Ask your Claude Code Assistant?' })
    await box.fill('/btw private phone question')
    await ask.tap()
    await expect(consent).toContainText('private phone question')
    await expect(consent).toContainText('your own Claude Code sign-in')
    await consent.getByRole('button', { name: 'Cancel' }).tap()
    await expect(box).toHaveValue('/btw private phone question')
    expect(await session.questions()).toEqual([])

    await ask.tap()
    await expect(consent.getByRole('button', { name: 'Ask my Assistant' })).toHaveCount(0)
    await expect(consent.getByRole('button', { name: 'Open Assistant settings' })).toBeVisible()
    await consent.getByRole('button', { name: 'Cancel' }).tap()
    expect(await session.questions()).toEqual([])
    await expect(box).toHaveValue('/btw private phone question')
    await expect(chat).not.toContainText('private phone question')
    expect(await session.chat()).not.toContain('private phone question')

    if (mode === 'acp') {
      await chat.getByText('demo', { exact: true }).selectText()
      await page.getByRole('button', { name: 'Ask in /btw' }).tap()
      const field = page.getByRole('textbox', { name: 'Side question', exact: true })
      await field.fill('Which tests?')
      await page.getByRole('dialog', { name: 'Ask in /btw' }).getByRole('button', { name: 'Ask', exact: true }).tap()
      await consent.getByRole('button', { name: 'Open Assistant settings' }).tap()
      await expect(chat).toBeHidden()
      await page.goBack()
      await expect(field).toHaveValue('Which tests?')
      await expect(consent).toBeHidden()
      await page.getByRole('button', { name: 'Cancel side question' }).tap()
      await expect(box).toHaveValue('/btw private phone question')
      expect(await session.questions()).toEqual([])
    }
  })
}
