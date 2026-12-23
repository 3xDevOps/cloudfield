import { fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { AppShell } from '@/components/shell/app-shell'
import { api } from '@/lib/api'
import { useAttention } from '@/routes/needs-you/attention'
import { useStore } from '@/store'
import { hydrate } from '@/store/sync'
import { attentionMention, fakeApi, workspace } from '@/test/fixtures'
import { atViewport } from '@/test/viewport'

async function show(...mentions: ReturnType<typeof attentionMention>[]) {
  atViewport(390, { pointer: 'coarse' })
  useStore.getState().setOnboarded(true)
  await hydrate(useStore, fakeApi({ workspaceListFull: vi.fn(async () => [workspace]) }))
  useStore.setState({
    runs: {},
    edgeError: null,
    route: { name: 'needs-you', params: {} },
    capabilities: { gateway: 'local', methods: ['*'], ws: ['events'], local: [] },
  })
  const list = vi.spyOn(api, 'attentionList').mockResolvedValue({ items: [], mentions })
  const seen = vi.spyOn(api, 'runRoomMentionSeen').mockResolvedValue({})
  const edge = vi.spyOn(api, 'serverEdge').mockReturnValue(new Promise(() => {}))
  onTestFinished(() => {
    list.mockRestore()
    edge.mockRestore()
    seen.mockRestore()
    useAttention.setState({ items: null, mentions: [], seen: new Set(), mentionErrors: {} })
  })
  render(<AppShell />)
  return { seen, cards: within(await screen.findByRole('list', { name: 'Mentions' })) }
}

const tab = () => screen.getByRole('button', { name: /^Needs you/ })

it('shows a mention alone under its own head, counted on the tab, and never reads as empty', async () => {
  const { cards } = await show(attentionMention())
  expect(screen.getByRole('heading', { name: /^Mentions\s*1$/ })).toBeDefined()
  const card = within(cards.getByRole('group', { name: 'Bob mentioned you' }))
  expect(card.getByText('rewrite the checkout flow')).toBeDefined()
  expect(card.getByText('@Alice').closest('p')!.textContent).toBe('@Alice can you check the totals?')
  expect(screen.queryByText('Nothing needs you')).toBeNull()
  expect(tab().textContent).toContain('1')
})

it.each(['Open', 'Bob mentioned you'])('opens at the message from %s', async (name) => {
  const { cards } = await show(attentionMention({ message_id: 'm1', kind: 'question' }))
  fireEvent.click(cards.getByRole('button', { name }))
  expect(useStore.getState().route).toMatchObject({ name: 'run', params: { runId: 'run_1', message: 'm1', kind: 'question' } })
})

it('marks one as read at once and hands the keyboard to the next, then shows the empty page after the last', async () => {
  const { seen, cards } = await show(attentionMention({ message_id: 'm1' }), attentionMention({ message_id: 'm2', body: 'Alice second', title: 'other' }))
  fireEvent.click(cards.getAllByRole('button', { name: 'Mark as read' })[0]!)
  expect(seen).toHaveBeenCalledWith({ message_ids: ['m1'] })
  expect(cards.getAllByRole('listitem').map((item) => item.textContent)).toEqual([expect.stringContaining('@Alice second')])
  expect(document.activeElement).toBe(cards.getByRole('listitem'))
  fireEvent.click(cards.getByRole('button', { name: 'Mark as read' }))
  expect(await screen.findByText('Nothing needs you')).toBeDefined()
})

it('brings a refused one back with the server error on its card', async () => {
  const { seen, cards } = await show(attentionMention({ message_id: 'm1' }), attentionMention({ message_id: 'm2' }))
  seen.mockRejectedValueOnce(new Error('run.room.mention_seen: server unreachable'))
  fireEvent.click(cards.getAllByRole('button', { name: 'Mark as read' })[0]!)
  await waitFor(() => expect(cards.getAllByRole('listitem')).toHaveLength(2))
  expect(within(cards.getAllByRole('listitem')[0]!).getByRole('alert').textContent).toBe('run.room.mention_seen: server unreachable')
})
