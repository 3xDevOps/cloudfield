import { cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import type { DevArtifact } from '@/lib/types'
import { CapturesDialog } from '@/routes/run/captures'
import { useStore } from '@/store'
import { evidencePacket, fakeApi, serverInfo, workspace } from '@/test/fixtures'

const capture = { id: 'capture-1', run_id: 'run_1', source: 'terminal', content_type: 'image/png', width: 640, height: 480, bytes: 3, captured_at: '2026-12-16T09:30:00Z' } as DevArtifact

afterEach(cleanup)

async function openPacket(features: string[], over: Parameters<typeof fakeApi>[0] = {}) {
  useStore.setState({ info: { ...serverInfo, features }, evidencePackets: {}, evidenceLoading: {}, evidenceError: {}, selectedEvidence: {} })
  const packet = evidencePacket({ captures: [capture] })
  const client = fakeApi({ runEvidenceList: vi.fn(async () => ({ packets: [packet] })), runEvidenceGet: vi.fn(async () => ({ packet })), ...over })
  render(<CapturesDialog runID="run_1" workspaceID={workspace.id} client={client} open onOpenChange={() => {}} />)
  fireEvent.click(await screen.findByRole('button', { name: 'Open report capture' }))
  await screen.findByText('Retained captures')
}

test('the retain fold opens from its button', async () => {
  await openPacket([])
  const fold = screen.getByRole('button', { name: 'Select transient captures to retain' })
  expect(fold.getAttribute('aria-expanded')).toBe('false')
  fireEvent.click(fold)
  expect(fold.getAttribute('aria-expanded')).toBe('true')
  expect(screen.getByRole('button', { name: 'Refresh captures' })).toBeTruthy()
  expect(document.querySelector('[data-slot=collapsible-content]')!.className).not.toMatch(/\boverflow-hidden\b/)
})

test('a retained capture offers Annotate only while the server option assistant-actions is on', async () => {
  await openPacket([])
  expect(screen.getByRole('button', { name: 'Load image / download' })).toBeTruthy()
  expect(screen.queryByRole('button', { name: 'Annotate' })).toBeNull()
  cleanup()

  await openPacket(['assistant-actions'])
  expect(screen.getByRole('button', { name: 'Annotate' })).toBeTruthy()
})

test("Annotate sits in a retained capture's header row, beside its source and time, and the list no longer repeats the source", async () => {
  await openPacket(['assistant-actions'])
  const header = screen.getByRole('button', { name: 'Annotate' }).closest('[data-slot="capture-header"]') as HTMLElement
  expect(header).not.toBeNull()
  expect(header.textContent).toContain('terminal capture')
  expect(header.textContent).toContain('capture-1')
  expect(within(header).getByText(/^Captured /)).toBeTruthy()
  expect(screen.queryByText('Original source:')).toBeNull()
  expect(screen.getByRole('button', { name: 'Annotate' }).compareDocumentPosition(screen.getByRole('button', { name: 'Load image / download' })) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy()
  // The captures lead the packet's summary, so Annotate is in view as the packet opens.
  expect(header.compareDocumentPosition(screen.getByText('Changed files')) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy()
})

test('with assistant-actions off a retained capture keeps its plain metadata list, with no header row', async () => {
  await openPacket([])
  expect(document.querySelector('[data-slot="capture-header"]')).toBeNull()
  const list = screen.getByText('Original source:').closest('dl')!
  expect([...list.querySelectorAll('dt')].map((dt) => dt.textContent)).toEqual([
    'Original source: ', 'Captured: ', 'Conversation / incarnation: ', 'Original geometry: ', 'Capture Git HEAD: ', 'Capture checkout: ', 'Bytes: ',
  ])
  expect(list.querySelector('div')!.textContent).toBe('Original source: terminal / capture-1')
})

test('pressing the shown Patch tab again retries a patch that failed to load, and switching to it loads once', async () => {
  const runEvidencePatch = vi.fn(async () => {
    throw new Error('server unavailable')
  })
  await openPacket([], { runEvidencePatch })
  const tab = screen.getByRole('tab', { name: 'Patch' })
  fireEvent.mouseDown(tab, { button: 0 })
  await screen.findByText('Patch unavailable')
  expect(runEvidencePatch).toHaveBeenCalledTimes(1)
  fireEvent.mouseDown(tab, { button: 0 })
  await waitFor(() => expect(runEvidencePatch).toHaveBeenCalledTimes(2))
})
