// Shared by assistant-hold.spec.ts and its phone form.

import { expect, type Page } from '@playwright/test'
import type { Member } from './fixtures'

export const holdServer = { args: ['--assistant-sandbox', '--assistant-wake'] }

export const settingsLine = /^Held since .+: your approval rules, grants and auto-approval ask on a card until you resume them\.$/
export const resumed = 'Resumed: a Pause or a revoked grant still stops what it covers.'

/** Auto-approval on, then the Assistant off and on: the hold keeps auto-approval. */
export async function holdAutoApproval(member: Member) {
  await member.api.rpc('assistant.settings', { auto_approve: true })
  await member.api.rpc('assistant.settings', { use_assistant: false })
  await member.api.rpc('assistant.settings', { use_assistant: true })
  const status = await member.api.rpc<{ resume?: { items: unknown[] } }>('assistant.status')
  expect(status.resume?.items.length).toBeGreaterThan(0)
}

export async function openAssistantSettings(page: Page, base: string) {
  const url = new URL(base)
  url.searchParams.set('page', 'settings')
  url.searchParams.set('id', 'assistant')
  await page.goto(url.toString())
  await expect(page.getByText(settingsLine)).toBeVisible()
}
