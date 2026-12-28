// Set up at phone width: the note on what Standard leaves out gives its list
// the full width, with Use Enhanced under it.

import { expect } from '@playwright/test'

import { dockerReachable } from './harness/server'
import { test } from './mobile'
import { memberWithStandIn, openAgents } from './sign-in'

test.skip(!dockerReachable(), 'the server needs a reachable Docker daemon')

test.use({ colorScheme: 'dark' })

test('Use Enhanced sits under the list of what Standard leaves out', async ({ page, cloudfield }) => {
  const alice = await memberWithStandIn(cloudfield, 'alice', await cloudfield.seedRepo('project'))
  await openAgents(page, alice)
  await page.getByRole('button', { name: 'Set up Codex', exact: true }).tap()
  await page.getByRole('radio', { name: 'Standard', exact: true }).tap()

  const note = page.locator('[data-slot="callout"]').filter({ hasText: 'Standard leaves out parts of Cloudfield' })
  const button = note.getByRole('button', { name: 'Use Enhanced' })
  await expect(button).toBeVisible()
  const list = (await note.getByRole('list').boundingBox())!
  expect((await button.boundingBox())!.y).toBeGreaterThanOrEqual(list.y + list.height)

  await button.tap()
  await expect(page.getByRole('radio', { name: 'Enhanced', exact: true })).toHaveAttribute('aria-checked', 'true')
  await expect(note).toHaveCount(0)
})
