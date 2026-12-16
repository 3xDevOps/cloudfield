// Scratch helper for #2810 proof pictures. Not committed to the PR.
import { mkdirSync, writeFileSync } from 'node:fs'
import type { Locator, Page } from '@playwright/test'
import { type Card, plantDaily, shop } from './daily-cards'
import { type Aether, expect, type Member } from './fixtures'
import { memberID, seedWorkspace } from './harness/setup'

export const task = 'Tidy the notes terminal'
export const out = '/tmp/proof2810'
mkdirSync(out, { recursive: true })

const narrow = 'printf "$ make check\\nchecking 12 files...\\nprompt> the long line that wraps too early in the notes terminal\\n"; sleep 600'
const wide = 'printf "$ make check --all-packages --verbose\\nchecking 312 files in 40 packages, this line runs across the whole width of a wide terminal ...\\n"; sleep 600'

export async function capture(alice: Member, aether: Aether, cols?: number) {
  const repo = await aether.seedRepo('project')
  await seedWorkspace(alice, aether.server, repo)
  aether.installAgent(await memberID(alice), 'claude', 'sleep 600')
  const { workspaces } = await alice.api.rpc<{ workspaces: { id: string }[] }>('workspace.list')
  const { run } = await alice.api.rpc<{ run: { id: string } }>('run.launch', { workspace_id: workspaces[0].id, harness: 'claude', task })
  const { terminal } = await alice.api.rpc<{ terminal: { terminal_id: string; incarnation: string } }>('dev.terminal.start', {
    run_id: run.id, name: 'notes', command: ['sh', '-c', cols ? wide : narrow], ...(cols ? { cols, rows: 24 } : {}),
  })
  await new Promise((r) => setTimeout(r, 1500))
  const { artifact } = await alice.api.rpc<{ artifact: { id: string; width: number; height: number } }>('dev.terminal.screenshot', {
    run_id: run.id, terminal_id: terminal.terminal_id, incarnation: terminal.incarnation,
  })
  const { packet_id } = await alice.api.rpc<{ packet_id: string }>('dev.artifact.retain', { run_id: run.id, artifact_ids: [artifact.id], idempotency_key: 'proof-retain' })
  return { runID: run.id, workspaceID: workspaces[0].id, artifactID: artifact.id, packetID: packet_id, width: artifact.width, height: artifact.height }
}

const shooter = (page: Page, prefix: string) => (name: string) => page.screenshot({ path: `${out}/${prefix}-${name}.png` })

export async function openCaptures(page: Page, alice: Member, runID: string, press: (l: Locator) => Promise<void>) {
  await page.goto(`${alice.url}&run=${runID}`)
  await expect(page.getByRole('heading', { name: task, exact: true })).toBeVisible()
  await press(page.getByRole('button', { name: 'More', exact: true }))
  await press(page.getByRole('menuitem', { name: 'Captures…' }))
  const captures = page.getByRole('dialog', { name: 'Captures', exact: true })
  await press(captures.getByRole('button', { name: 'Open report capture' }))
  await expect(captures.getByRole('button', { name: 'Back to packets' })).toBeVisible()
  await page.waitForTimeout(800)
  return captures
}

const ratio = (l: Locator) => l.evaluate((node) => new Promise<number>((resolve) => {
  const o = new IntersectionObserver(([e]) => { o.disconnect(); resolve(e!.intersectionRatio) })
  o.observe(node)
}))

const done = async (notes: Locator, press: (l: Locator) => Promise<void>) => {
  const d = notes.getByRole('button', { name: 'Done' }).first()
  if (await d.isVisible().catch(() => false)) await press(d).catch(() => undefined)
}

const markBoxes = async (notes: Locator, n: number[]) => Promise.all(n.map(async (i) => {
  const b = await notes.getByRole('button', { name: new RegExp(`^Pin ${i}`) }).boundingBox()
  return `Pin ${i} mark: ${b ? `x=${Math.round(b.x)} y=${Math.round(b.y)} w=${Math.round(b.width)}` : 'not drawn'}`
}))

async function openNotes(page: Page, captures: Locator, press: (l: Locator) => Promise<void>, shot: (n: string) => Promise<unknown>, log: string[], tag: string) {
  const annotate = captures.getByRole('button', { name: 'Annotate', exact: true })
  await expect(annotate).toBeVisible()
  log.push(`${tag}: Annotate in viewport ratio as opened, no scroll: ${await ratio(annotate)}`)
  const header = captures.locator('[data-slot="capture-header"]')
  log.push(`${tag}: header row text: ${(await header.innerText()).replace(/\n/g, ' / ')}`)
  if (shot) await shot('01-captures-on-as-opened')
  if ((await ratio(annotate)) < 1) {
    await header.scrollIntoViewIfNeeded()
    await shot('01b-captures-on-scrolled-to-header')
  }
  await press(annotate)
  const notes = page.getByRole('dialog', { name: 'Notes on this capture', exact: true })
  await expect(notes.getByAltText('The capture')).toBeVisible()
  await page.waitForTimeout(500)
  return notes
}

/** The notes flow on a normal capture, one viewport. */
export async function notesFlow(page: Page, alice: Member, aether: Aether, prefix: string, phone: boolean) {
  const shot = shooter(page, prefix)
  const press = (l: Locator) => (phone ? l.tap() : l.click())
  const log: string[] = []
  const c = await capture(alice, aether)
  const captures = await openCaptures(page, alice, c.runID, press)
  const notes = await openNotes(page, captures, press, shot, log, prefix)
  const fit = notes.getByRole('button', { name: 'Fit' })
  log.push(`Fit aria-pressed at open: ${await fit.getAttribute('aria-pressed')}`)
  await shot('02-dialog-open-fit-selected')
  const picture = notes.getByTestId('annotate-picture')
  const area = picture.locator('..')
  const at = async (fx: number, fy: number) => {
    const b = (await picture.boundingBox())!
    if (phone) await picture.tap({ position: { x: b.width * fx, y: b.height * fy } })
    else await picture.click({ position: { x: b.width * fx, y: b.height * fy } })
  }
  await at(0.3, 0.25)
  const n1 = notes.getByLabel('Pin 1', { exact: true })
  await expect(n1).toBeVisible()
  log.push(`after placing pin 1 by ${phone ? 'tap' : 'click'}: note focused=${await n1.evaluate((n) => n === document.activeElement)}`)
  await page.keyboard.type('The prompt is cut off here.')
  log.push(`typed at once, no second ${phone ? 'tap' : 'click'}: Pin 1 note value=${JSON.stringify(await n1.inputValue())}`)
  await expect(n1).toHaveValue('The prompt is cut off here.')
  await shot('02b-placed-pin-typed-at-once')
  await done(notes, press)
  await at(0.65, 0.6)
  await notes.getByLabel('Pin 2', { exact: true }).fill('This line wraps too early.')
  await done(notes, press)
  await notes.getByLabel('Note for the session').fill('Both in the notes terminal.')
  await area.scrollIntoViewIfNeeded()
  await shot('03-two-pins-and-notes')

  const mark2 = notes.getByRole('button', { name: /^Pin 2/ })
  await mark2.focus()
  await page.keyboard.press('Shift+Tab')
  log.push(`focused after Shift+Tab: ${await page.evaluate(() => `${document.activeElement?.getAttribute('aria-label')} focus-visible=${document.activeElement?.matches(':focus-visible')}`)}`)
  log.push(`note rows marked (data-active): ${await notes.locator('li[data-active]').evaluateAll((ls) => ls.map((l) => l.querySelector('label')?.textContent).join(', '))}`)
  await area.scrollIntoViewIfNeeded()
  await shot('04-pin-focused-note-row-marked')

  if (phone) {
    await press(notes.getByRole('button', { name: 'Zoom in' }))
    await page.waitForTimeout(500)
    log.push(`Fit aria-pressed after Zoom in: ${await fit.getAttribute('aria-pressed')}`)
    await shot('05a-zoomed-in')
    const abox = (await area.boundingBox())!
    const cdp = await page.context().newCDPSession(page)
    const y = abox.y + abox.height / 2
    await cdp.send('Input.dispatchTouchEvent', { type: 'touchStart', touchPoints: [{ x: abox.x + abox.width - 20, y }] })
    for (let step = 1; step <= 10; step++) {
      await cdp.send('Input.dispatchTouchEvent', { type: 'touchMove', touchPoints: [{ x: abox.x + abox.width - 20 - step * 25, y }] })
    }
    await cdp.send('Input.dispatchTouchEvent', { type: 'touchEnd', touchPoints: [] })
    await expect.poll(() => area.evaluate((node) => node.scrollLeft)).toBeGreaterThan(0)
    log.push(`after swipe: scrollLeft=${await area.evaluate((n) => n.scrollLeft)}, Pin 3 fields=${await notes.getByLabel('Pin 3', { exact: true }).count()}`)
    await expect(notes.getByLabel('Pin 3', { exact: true })).toHaveCount(0)
    await shot('05b-zoomed-and-panned-no-pin')
  }

  await press(notes.getByRole('button', { name: 'Add pin' }))
  const p3 = notes.getByLabel('Pin 3', { exact: true })
  await expect(p3).toBeVisible()
  await page.waitForTimeout(600)
  log.push(`after Add pin: Pin 3 note focused=${await p3.evaluate((n) => n === document.activeElement)}, in viewport ratio=${await ratio(p3)}`)
  await shot('06-add-pin-new-note-in-view-focused')
  await p3.fill('Added with the button.')
  await done(notes, press)
  if (phone) await press(notes.getByRole('button', { name: 'Fit' }))

  const send = notes.getByRole('button', { name: 'Send to session' })
  await press(send)
  const footer = notes.locator('[data-slot="annotate-footer"]')
  await expect(footer.getByRole('status')).toContainText(new RegExp(`^(Sent to|Queued for) ${task}`))
  log.push(`footer: ${(await footer.innerText()).replace(/\n/g, ' | ')}`)
  log.push(`fields read-only: ${await notes.locator('textarea').evaluateAll((ts) => ts.map((t) => `${t.id}=${(t as HTMLTextAreaElement).readOnly}`).join(', '))}`)
  log.push(`Add pin disabled: ${await notes.getByRole('button', { name: 'Add pin' }).isDisabled()}`)
  await shot('07-after-send-footer')
  const m1 = notes.getByRole('button', { name: /^Pin 1/ })
  await m1.focus()
  log.push(`after send, Pin 1 mark focused: marked rows=${await notes.locator('li[data-active]').count()}`)
  await shot('07b-after-send-pin-focused-no-row-marked')
  await press(m1)
  await page.waitForTimeout(300)
  log.push(`after send, Pin 1 mark pressed: marked rows=${await notes.locator('li[data-active]').count()}, pins=${await notes.getByRole('button', { name: /^Pin \d/ }).count()}`)
  await expect(notes.locator('li[data-active]')).toHaveCount(0)
  await shot('07c-after-send-pin-pressed-no-row-marked')
  await press(footer.getByRole('button', { name: 'Open session' }))
  await expect(notes).toBeHidden()
  await press(page.getByRole('tab', { name: 'Chat', exact: true }))
  await expect(page.getByText(/At x=/).first()).toBeVisible()
  const more = page.getByRole('button', { name: 'Show more' })
  if (await more.count()) await press(more.first())
  await page.waitForTimeout(1500)
  await shot('08-message-in-chat')
  const { messages } = await alice.api.rpc<{ messages: { body: string }[] }>('run.room.list', { workspace_id: c.workspaceID, run_id: c.runID, limit: 50 })
  log.push('room message:', ...messages.filter((m) => /At x=/.test(m.body)).map((m) => m.body))
  writeFileSync(`${out}/${prefix}-notes-flow.txt`, log.join('\n') + '\n')
}

/** A wide capture at Fit: Add pin twice keeps the pins apart; then the session is killed and Send shows what it can. */
export async function wideFlow(page: Page, alice: Member, aether: Aether, prefix: string, phone: boolean) {
  const shot = shooter(page, prefix)
  const press = (l: Locator) => (phone ? l.tap() : l.click())
  const log: string[] = []
  const c = await capture(alice, aether, 200)
  log.push(`capture ${c.width}x${c.height}`)
  const captures = await openCaptures(page, alice, c.runID, press)
  const notes = await openNotes(page, captures, press, async () => undefined, log, prefix)
  log.push(`Fit aria-pressed: ${await notes.getByRole('button', { name: 'Fit' }).getAttribute('aria-pressed')}`)
  const add = notes.getByRole('button', { name: 'Add pin' })
  await press(add)
  await notes.getByLabel('Pin 1', { exact: true }).fill('First added at Fit.')
  await done(notes, press)
  await press(add)
  await notes.getByLabel('Pin 2', { exact: true }).fill('Second added at Fit.')
  await done(notes, press)
  log.push(...(await markBoxes(notes, [1, 2])))
  await notes.getByTestId('annotate-picture').locator('..').scrollIntoViewIfNeeded()
  await shot('09-wide-capture-add-pin-twice-at-fit')

  const killed = await alice.api.rpc('run.kill', { run_id: c.runID }).then(() => 'ok', (e: Error) => e.message)
  log.push(`run.kill: ${killed}`)
  await expect.poll(async () => (await alice.api.rpc<{ run: { status: string } }>('run.get', { run_id: c.runID })).run.status, { timeout: 30_000 }).not.toMatch(/running|working|starting/)
  log.push(`run status after kill: ${(await alice.api.rpc<{ run: { status: string } }>('run.get', { run_id: c.runID })).run.status}`)
  await press(notes.getByRole('button', { name: 'Send to session' }))
  await page.waitForTimeout(3000)
  log.push(`after Send to a killed session: alert=${await notes.getByRole('alert').allInnerTexts()} footer=${(await notes.locator('[data-slot="annotate-footer"]').innerText()).replace(/\n/g, ' | ')}`)
  const alert = notes.getByRole('alert')
  if (await alert.count()) await alert.first().scrollIntoViewIfNeeded()
  await shot('10-send-after-session-killed')
  writeFileSync(`${out}/${prefix}-wide-and-killed.txt`, log.join('\n') + '\n')
}

export async function offFlow(page: Page, alice: Member, aether: Aether, prefix: string, phone: boolean) {
  const press = (l: Locator) => (phone ? l.tap() : l.click())
  const c = await capture(alice, aether)
  const captures = await openCaptures(page, alice, c.runID, press)
  const load = captures.getByRole('button', { name: 'Load image / download' })
  await expect(captures.getByRole('button', { name: 'Annotate', exact: true })).toHaveCount(0)
  const log = [`header rows: ${await captures.locator('[data-slot="capture-header"]').count()}`]
  const retained = captures.getByText('Original source:').first()
  await retained.scrollIntoViewIfNeeded()
  await page.screenshot({ path: `${out}/${prefix}-11-option-off-list.png` })
  await load.scrollIntoViewIfNeeded()
  await page.screenshot({ path: `${out}/${prefix}-11b-option-off-list-end.png` })
  let refusal: string
  try {
    await alice.api.rpc('run.capture.feedback', {
      run_id: c.runID, evidence_packet_id: c.packetID, artifact_id: c.artifactID,
      pins: [{ x: 10, y: 10, note: 'Cut off.' }], idempotency_key: 'proof-off',
    })
    refusal = 'NO REFUSAL: call succeeded'
  } catch (err) {
    refusal = String((err as Error).message)
  }
  log.push(`run.capture.feedback with assistant-actions off (gateway POST /api/v1/run.capture.feedback):\n${refusal}`)
  writeFileSync(`${out}/${prefix}-11-option-off.txt`, log.join('\n') + '\n')
}

export const answerCard = (runID: string): Card => ({
  id: 'card-answer',
  method: 'question.answer',
  tool: 'aether_answer',
  input: { question_id: 'q-demo-1', option_id: 'b', version: 1 },
  summary: 'Answer Tidy the notes terminal\'s question: b',
  daily: {
    title: 'Answer Tidy the notes terminal\'s question',
    target: { kind: 'question', id: 'q-demo-1', label: 'Tidy the notes terminal' },
    lines: [
      { label: 'Question', value: 'Which wrap width should the notes terminal use?' },
      { label: 'Session\'s pick', value: 'a · 80 columns' },
      { label: 'Session\'s reason', value: 'The other terminals in the project use 80.' },
      { label: 'Answer', value: 'b · 100 columns' },
      { label: 'Goes to', value: `Tidy the notes terminal's inbox (session ${runID})` },
      { label: 'Sent as', value: 'your answer' },
    ],
    confirm: 'Send answer',
    facts: [
      { name: 'question_state', label: 'Question', value: 'open' },
      { name: 'recipient', label: 'Answered by', value: 'alice' },
      { name: 'answer_goes', label: 'Goes to', value: 'mail' },
      { name: 'answer_reader', label: 'Read by', value: runID },
      { name: 'question_version', label: 'Version', value: '1' },
    ],
  },
})

export const replaced = 'Nothing was run: the session replaced this question; it is at version 2 now.'

export async function answerFlow(page: Page, aether: Aether, prefix: string, phone: boolean) {
  const { alice } = await shop(aether)
  const planted = await plantDaily(page)
  const card = answerCard('run-demo-notes')
  const sheet = page.locator('#assistant')
  const waiting = sheet.getByRole('group', { name: `Approve this action? ${card.summary}` })
  if (phone) {
    await page.goto(alice.url)
    await planted.eventsOpen()
    planted.raise(card)
    await page.getByRole('button', { name: 'Needs you, 1' }).tap()
    const row = page.getByRole('list', { name: 'Needs you' }).getByRole('group', { name: card.daily.title })
    await row.getByRole('button', { name: 'Open card' }).tap()
  } else {
    await page.goto(`${alice.url}&assistant=1`)
    await planted.connected()
    planted.raise(card)
  }
  await expect(waiting).toBeVisible()
  await expect(waiting).toContainText('Session\'s pick')
  await expect(waiting).toContainText('Session\'s reason')
  await page.waitForTimeout(2000)
  await page.screenshot({ path: `${out}/${prefix}-12-PLANTED-answer-card-waiting.png` })
  const log: string[] = [`viewport ${JSON.stringify(page.viewportSize())}`]
  const edges = async (label: string, l: Locator) => {
    const b = await l.boundingBox()
    const w = page.viewportSize()!.width
    log.push(`${label}: ${b ? `x=${b.x.toFixed(1)} right=${(b.x + b.width).toFixed(1)} cut=${b.x < 0 || b.x + b.width > w}` : 'not drawn'}`)
  }
  await edges('sheet', sheet)
  await edges('waiting card', waiting)
  for (const name of ['Decline', 'Send answer', 'Stop', 'Queue']) {
    const btn = sheet.getByRole('button', { name, exact: true })
    if (await btn.count()) await edges(`button ${name}`, btn.first())
  }
  await (phone ? waiting.getByRole('button', { name: 'Send answer', exact: true }).tap() : waiting.getByRole('button', { name: 'Send answer', exact: true }).click())
  planted.end(card, 'failed', replaced)
  const ended = sheet.getByRole('group', { name: card.daily.title, exact: true })
  await expect(ended).toContainText('Can no longer run.')
  await expect(ended).toContainText(replaced)
  await expect(ended).toContainText('When it was made')
  const ask = ended.getByRole('button', { name: 'Ask again' })
  await expect(ask).toBeVisible()
  await expect(ended.getByRole('button', { name: 'Dismiss' })).toBeVisible()
  await ended.getByText('When it was made').scrollIntoViewIfNeeded()
  await page.waitForTimeout(2000)
  await page.screenshot({ path: `${out}/${prefix}-13a-PLANTED-answer-card-replaced-facts.png` })
  await ask.scrollIntoViewIfNeeded()
  await page.waitForTimeout(500)
  await page.screenshot({ path: `${out}/${prefix}-13b-PLANTED-answer-card-replaced-end.png` })
  await edges('ended card', ended)
  for (const name of ['Dismiss', 'Ask again', 'Send']) {
    const btn = sheet.getByRole('button', { name, exact: true })
    if (await btn.count()) await edges(`button ${name}`, btn.last())
  }
  writeFileSync(`${out}/${prefix}-answer-card.txt`, log.join('\n') + '\n')
  writeFileSync(`${out}/${prefix}-13-answer-card.aria.txt`, await sheet.ariaSnapshot())
}
