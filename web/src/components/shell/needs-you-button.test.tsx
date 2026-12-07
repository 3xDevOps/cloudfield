import { fireEvent, render, screen, within } from '@testing-library/react'
import { AppShell } from '@/components/shell/app-shell'
import { useStore } from '@/store'
import { toRecord } from '@/store/runs'
import { hydrate } from '@/store/sync'
import { fakeApi, otherWorkspace, run, serverInfo, vera, workspace } from '@/test/fixtures'

Element.prototype.scrollIntoView = vi.fn()

const asking = [
  run({ id: 'run_2', task: 'answer the schema question', status: 'needs-attention', state: 'needs-you', reason: 'needs input: Which schema?' }),
  run({ id: 'run_3', task: 'ship the invoice export', status: 'needs-attention', state: 'failed', outcome_unseen: true, workspace_id: otherWorkspace.id }),
]

async function shell(runs = asking) {
  useStore.setState({ sidebarCollapsed: false, activeWorkspace: '', mineOnly: false, route: { name: 'board', params: {} } })
  useStore.getState().setOnboarded(true)
  await hydrate(useStore, fakeApi({ workspaceListFull: vi.fn(async () => [workspace, otherWorkspace]) }))
  useStore.setState({
    activeWorkspace: workspace.id,
    runs: Object.fromEntries([run(), ...runs].map((r) => [r.id, toRecord(r)])),
    capabilities: { gateway: 'local', methods: ['*'], ws: ['events'], local: [] },
  })
}

const sidebar = () => within(screen.getByRole('navigation', { name: 'Cloudfield' }))

describe('Needs you button', () => {
  it('shows the count the sidebar\'s Needs you group shows, and opens Needs you', async () => {
    await shell()
    render(<AppShell />)
    expect(sidebar().getByRole('button', { name: /^Needs you\s*\d+$/ }).textContent).toBe('Needs you2')
    const button = sidebar().getByRole('button', { name: 'Needs you, 2 waiting' })
    expect(button.parentElement!.textContent).toBe('2')
    expect(button.getAttribute('aria-current')).toBeNull()

    fireEvent.click(button)
    expect(useStore.getState().route).toEqual({ name: 'needs-you', params: {} })
    expect(button.getAttribute('aria-current')).toBe('page')

    useStore.getState().navigate('needs-you', { tab: 'history' })
    fireEvent.click(button)
    expect(useStore.getState().route).toEqual({ name: 'needs-you', params: { tab: 'history' } })
  })

  it('shows no count when nothing waits', async () => {
    await shell([])
    render(<AppShell />)
    expect(sidebar().getByRole('button', { name: 'Needs you' }).parentElement!.textContent).toBe('')
  })

  it('shows for a member who cannot launch, and not on a gateway without attention.list', async () => {
    await shell()
    useStore.setState({ info: { ...serverInfo, member: vera } })
    const { unmount } = render(<AppShell />)
    expect(sidebar().queryByRole('button', { name: /New session/ })).toBeNull()
    // Nothing of Alice's waits on Vera.
    expect(sidebar().getByRole('button', { name: 'Needs you' })).toBeDefined()
    unmount()

    useStore.setState({ capabilities: { gateway: 'local', methods: ['run.list', 'run.launch'], ws: ['events'], local: [] } })
    render(<AppShell />)
    expect(screen.queryByRole('button', { name: /^Needs you(, \d+ waiting)?$/ })).toBeNull()
  })

  it('moves to the top bar while the sidebar is hidden', async () => {
    await shell()
    useStore.setState({ sidebarCollapsed: true })
    render(<AppShell />)
    const banner = screen.getAllByRole('banner').find((header) => !header.closest('main'))!
    fireEvent.click(within(banner).getByRole('button', { name: 'Needs you, 2 waiting' }))
    expect(useStore.getState().route.name).toBe('needs-you')
  })
})
