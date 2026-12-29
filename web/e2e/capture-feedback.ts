// A session with one retained terminal capture, and the checks the desktop
// and phone notes specs share. A first capture launches the companion
// browser, so it needs Docker and up to 90 seconds.

import type { Locator, Page } from '@playwright/test'
import type { Cloudfield, Member } from './fixtures'
import { expect } from './fixtures'
import { memberID, seedWorkspace } from './harness/setup'

export const task = 'capture notes acceptance'

interface Capture {
  runID: string
  workspaceID: string
  width: number
  height: number
}

/** Launches a session that keeps running, screenshots a terminal in it and retains the capture. */
export async function retainedCapture(alice: Member, cloudfield: Cloudfield): Promise<Capture> {
  const repo = await cloudfield.seedRepo('project')
  await seedWorkspace(alice, cloudfield.server, repo)
  cloudfield.installAgent(await memberID(alice), 'claude', 'sleep 600')
  const { workspaces } = await alice.api.rpc<{ workspaces: { id: string }[] }>('workspace.list')
  const { run } = await alice.api.rpc<{ run: { id: string } }>('run.launch', { workspace_id: workspaces[0].id, harness: 'claude', task })
  const { terminal } = await alice.api.rpc<{ terminal: { terminal_id: string; incarnation: string } }>('dev.terminal.start', {
    run_id: run.id, name: 'notes', command: ['sh', '-c', 'echo capture notes; sleep 600'],
  })
  const { artifact } = await alice.api.rpc<{ artifact: { id: string; width: number; height: number } }>('dev.terminal.screenshot', {
    run_id: run.id, terminal_id: terminal.terminal_id, incarnation: terminal.incarnation,
  })
  await alice.api.rpc('dev.artifact.retain', { run_id: run.id, artifact_ids: [artifact.id], idempotency_key: 'capture-notes-retain' })
  return { runID: run.id, workspaceID: workspaces[0].id, width: artifact.width, height: artifact.height }
}

/** Opens Captures, the retained packet, and Annotate on its capture. */
export async function openAnnotate(page: Page, alice: Member, runID: string, press: (target: Locator) => Promise<void>): Promise<Locator> {
  await page.goto(`${alice.url}&run=${runID}`)
  await expect(page.getByRole('heading', { name: task, exact: true })).toBeVisible()
  await press(page.getByRole('button', { name: 'More', exact: true }))
  await press(page.getByRole('menuitem', { name: 'Captures…' }))
  const captures = page.getByRole('dialog', { name: 'Captures', exact: true })
  await press(captures.getByRole('button', { name: 'Open report capture' }))
  // A common action sits beside what it acts on: the capture's header row, in view without scrolling on a desktop.
  // A phone's sheet opens on the packet details; once the capture's header row is in view, Annotate shows whole in it.
  const annotate = captures.getByRole('button', { name: 'Annotate', exact: true })
  const header = annotate.locator('xpath=ancestor::*[@data-slot="capture-header"]')
  if (page.viewportSize()!.width < 768) await header.scrollIntoViewIfNeeded()
  await expect(annotate).toBeInViewport({ ratio: 1 })
  await expect(header).toContainText('capture')
  const [row, button] = [await header.boundingBox(), await annotate.boundingBox()]
  expect(button!.y + button!.height).toBeLessThanOrEqual(row!.y + row!.height)
  expect(button!.x + button!.width).toBeLessThanOrEqual(row!.x + row!.width + 1)
  await press(annotate)
  const notes = page.getByRole('dialog', { name: 'Notes on this capture', exact: true })
  await expect(notes.getByAltText('The capture')).toBeVisible()
  // The dialog scales in as it opens; a box measured before that ends is not where the picture settles.
  await notes.evaluate((dialog) => Promise.all(dialog.getAnimations({ subtree: true }).map((a) => a.finished)))
  return notes
}

/** Places a pin at a fraction of the drawn picture and returns the capture pixel it should land on. */
export async function placePin(notes: Locator, press: (target: Locator, position: { x: number; y: number }) => Promise<void>, at: { x: number; y: number }, capture: Capture): Promise<{ x: number; y: number }> {
  const picture = notes.getByTestId('annotate-picture')
  const box = await picture.boundingBox()
  expect(box).not.toBeNull()
  await press(picture, { x: box!.width * at.x, y: box!.height * at.y })
  return { x: Math.floor(capture.width * at.x), y: Math.floor(capture.height * at.y) }
}

/** The one message the session received: each pin within a pixel of where it was placed, then the note when given, then the capture it is about. */
export async function expectNotes(alice: Member, capture: Capture, pins: { x: number; y: number; note: string }[], note?: string): Promise<void> {
  const { messages } = await alice.api.rpc<{ messages: { body: string }[] }>('run.room.list', { workspace_id: capture.workspaceID, run_id: capture.runID, limit: 50 })
  const about = new RegExp(`^On capture \\S+ \\(evidence packet \\S+, ${capture.width}x${capture.height}, captured .+, terminal \\S+\\)\\.$`)
  const sent = messages.filter((m) => about.test(m.body.split('\n').at(-1)!))
  expect(sent).toHaveLength(1)
  const lines = sent[0]!.body.split('\n')
  pins.forEach((pin, i) => {
    const got = new RegExp(`^${i + 1}\\. At x=(\\d+), y=(\\d+): (.*)$`).exec(lines[i]!)
    expect(got, lines[i]).not.toBeNull()
    expect(Math.abs(Number(got![1]) - pin.x)).toBeLessThanOrEqual(1)
    expect(Math.abs(Number(got![2]) - pin.y)).toBeLessThanOrEqual(1)
    expect(got![3]).toBe(pin.note)
  })
  expect(lines.slice(pins.length, -1)).toEqual(note === undefined ? [] : [note])
}
