import { fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { MemorySection } from '@/routes/settings/memory'
import { useStore } from '@/store'
import { fakeApi, serverInfo } from '@/test/fixtures'
import { memoryServer } from '@/test/memory-fake'

function show(entry: string) {
  useStore.setState({
    ...useStore.getInitialState(),
    info: { ...serverInfo, features: ['assistant-memory'] },
    hydrated: true,
    identityKey: 'member-a',
    capabilities: { gateway: 'remote', methods: ['*'], ws: [] },
    route: { name: 'settings', params: { section: 'memory', entry } },
  }, true)
  const server = memoryServer()
  render(<MemorySection client={fakeApi({ ...server.api })} />)
  return server
}

describe('Quarantined and Keep or remove', () => {
  it('a quarantined entry opens in the reader as plain text with its source and one Keep and Drop', async () => {
    show(':quarantined')
    expect(await screen.findByRole('heading', { name: 'Quarantined · 1 of 50' })).toBeDefined()
    const list = screen.getByRole('list', { name: 'Quarantined' })
    expect(within(list).queryByRole('button', { name: 'Keep' })).toBeNull()
    fireEvent.click(within(list).getByRole('button', { name: /context\/payment-api-upgrade\.md/ }))
    const reader = await screen.findByRole('article', { name: 'context/payment-api-upgrade.md' })
    expect(within(reader).getByText('Read in: a pull request comment on #421')).toBeDefined()
    const text = reader.querySelector('pre')!
    expect(text.textContent).toContain('**migration**')
    expect(reader.querySelector('a, img, strong')).toBeNull()
    expect(within(reader).getAllByRole('button', { name: 'Keep' })).toHaveLength(1)
    expect(within(reader).getAllByRole('button', { name: 'Drop' })).toHaveLength(1)
    expect(within(reader).queryByRole('radiogroup')).toBeNull()
    expect(within(reader).queryByRole('button', { name: 'Edit' })).toBeNull()
  })

  it('a quarantined entry says it is not used and that nothing waits on it', async () => {
    show(':quarantined')
    fireEvent.click(await screen.findByRole('button', { name: /context\/payment-api-upgrade\.md/ }))
    expect(await screen.findByText('Not used and not shared until you keep it. No work waits on it.')).toBeDefined()
  })

  it('Keep moves a quarantined entry into its folder', async () => {
    const server = show(':quarantined')
    fireEvent.click(await screen.findByRole('button', { name: /context\/payment-api-upgrade\.md/ }))
    fireEvent.click(await screen.findByRole('button', { name: 'Keep' }))
    await waitFor(() => expect(server.api.assistantMemoryQuarantineKeep).toHaveBeenCalledWith({ id: 'mem-quar', expected_version: 1 }))
    await waitFor(() => expect(server.entries().find((e) => e.id === 'mem-quar')?.state).toBe('active'))
  })

  it('lists each entry to review with its reason, Keep and Remove', async () => {
    const server = show(':review')
    const list = await screen.findByRole('list', { name: 'Keep or remove' })
    expect(screen.getByText('Unused for 60 days, overruled twice, or saying the same as another entry.')).toBeDefined()
    expect(list.textContent).toContain('Says the same as context/shop-stack.md')
    fireEvent.click(within(list).getByRole('button', { name: 'Remove' }))
    await waitFor(() => expect(server.api.assistantMemoryReview).toHaveBeenCalledWith({ id: 'mem-tech', action: 'retire', expected_version: 1 }))
  })
})
