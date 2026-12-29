import { agentLabels } from '../src/routes/agents/labels'
// What the sign-in dialog specs share: a member whose Claude Code is the
// stand-in `claude` (.agents/skills/verify-cloudfield/stand-ins/claude),
// which prints a claude.ai link, waits for a pasted code and writes a
// made-up login whose kind the code's prefix picks: `sub-`, `console-`,
// `apikey-` or `none-`. It takes `sub-` only as `claude auth login`, and
// `console-` and `apikey-` only as `claude auth login --console`, so a
// spec chooses the dialog's account kind to match. No real account is used.

import { copyFileSync, mkdirSync } from 'node:fs'
import path from 'node:path'
import { expect, type Locator, type Page } from '@playwright/test'

import type { Cloudfield, Member } from './fixtures'
import { repoRoot } from './harness/paths'
import { memberID, seedWorkspace, signInAdmin } from './harness/setup'

const standIn = path.join(repoRoot, '.agents', 'skills', 'verify-cloudfield', 'stand-ins', 'claude')

/**
 * Signs `name` in as the admin, with `repo` pushed into a workspace when
 * given, and puts the stand-in `claude` in their environment home.
 */
export async function memberWithStandIn(cloudfield: Cloudfield, name: string, repo?: string): Promise<Member> {
  const member = await cloudfield.member(name)
  if (repo) await seedWorkspace(member, cloudfield.server, repo)
  else await signInAdmin(member, cloudfield.server)
  const bin = path.join(cloudfield.server.memberHome(await memberID(member)), '.local', 'bin')
  mkdirSync(bin, { recursive: true })
  copyFileSync(standIn, path.join(bin, 'claude'))
  return member
}

export async function openAgents(page: Page, member: Member) {
  const url = new URL(member.url)
  url.searchParams.set('page', 'agents')
  await page.goto(url.toString())
  await expect(claudeRow(page)).toBeVisible({ timeout: 90_000 })
}

export function claudeRow(page: Page): Locator {
  return page.getByRole('list', { name: 'Agents' }).getByRole('listitem').filter({ hasText: 'Claude Code' }).first()
}

export function signInDialog(page: Page): Locator {
  return page.getByRole('dialog')
}

/** The dialog's Sign in with choices: 'Claude subscription' runs claude auth login, 'Anthropic Console' adds --console. */
export type SignInKind = 'Claude subscription' | 'Anthropic Console'

export async function chooseKind(dialog: Locator, kind: SignInKind) {
  const radio = dialog.getByRole('radiogroup', { name: 'Sign in with' }).getByRole('radio', { name: kind })
  await radio.click()
  await expect(radio).toBeChecked()
}

/** Names a new login and starts its sign-in as `kind`, waiting for the sign-in page it printed. */
export async function startAdd(page: Page, name: string, kind: SignInKind = 'Claude subscription') {
  await claudeRow(page).getByRole('button', { name: agentLabels.addLogin }).click()
  const dialog = signInDialog(page)
  await dialog.getByRole('textbox', { name: 'Name' }).fill(name)
  await chooseKind(dialog, kind)
  await dialog.getByRole('button', { name: 'Start sign-in' }).click()
  await expect(dialog.getByRole('heading', { name: `Sign in to ${name}` })).toBeVisible()
  await expectLink(dialog)
}

/** Waits for the stand-in's prompt and the sign-in page it printed, offered whether it arrived live or in a replay. */
export async function expectLink(dialog: Locator) {
  await expect(dialog.locator('.xterm-rows')).toContainText('Paste code here if prompted', { timeout: 120_000 })
  await expect(dialog.getByRole('link', { name: 'Open sign-in page' })).toHaveAttribute('href', /^https:\/\/claude\.ai\/oauth\/authorize\?/)
  await expect(dialog.getByRole('button', { name: 'Copy link' })).toBeVisible()
}

export async function pasteCode(dialog: Locator, code: string) {
  const field = dialog.getByRole('textbox', { name: 'Paste code' })
  await field.fill(code)
  await dialog.getByRole('button', { name: 'Send' }).click()
  // The field clears on sending, or goes with the panel once the sign-in ends.
  await expect.poll(async () => await field.count() === 0 || await field.inputValue({ timeout: 1000 }).catch(() => '') === '').toBe(true)
}

/** Everything the page keeps in localStorage, sessionStorage and IndexedDB, as text. */
export async function storedText(page: Page): Promise<string> {
  return page.evaluate(async () => {
    const parts: string[] = []
    for (const storage of [localStorage, sessionStorage]) {
      for (let i = 0; i < storage.length; i++) {
        const key = storage.key(i)!
        parts.push(key, storage.getItem(key) ?? '')
      }
    }
    for (const info of await indexedDB.databases()) {
      if (!info.name) continue
      const db = await new Promise<IDBDatabase>((resolve, reject) => {
        const open = indexedDB.open(info.name!)
        open.onsuccess = () => resolve(open.result)
        open.onerror = () => reject(open.error)
      })
      for (const store of Array.from(db.objectStoreNames)) {
        const rows = await new Promise<unknown[]>((resolve, reject) => {
          const all = db.transaction(store, 'readonly').objectStore(store).getAll()
          all.onsuccess = () => resolve(all.result)
          all.onerror = () => reject(all.error)
        })
        parts.push(store, JSON.stringify(rows, (_, value: unknown) => value instanceof ArrayBuffer || ArrayBuffer.isView(value)
          ? new TextDecoder().decode(value as ArrayBuffer)
          : value))
      }
      db.close()
    }
    return parts.join('\n')
  })
}
