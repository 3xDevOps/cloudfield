import { act, fireEvent, render, screen } from '@testing-library/react'
import { PhoneTabBar } from '@/components/shell/phone-tab-bar'
import type { Member } from '@/lib/types'
import { useStore } from '@/store'
import { serverInfo } from '@/test/fixtures'

const everything = { gateway: 'local' as const, methods: ['*'], ws: ['events', 'attach'], local: ['link.status'] }
const linked = { server_configured: true, linked: true, addr: 'server', user: 'alice', repo: '' }

function setRole(role: Member['role']) {
  act(() => {
    useStore.getState().setIdentityKey('origin\u0000\u0000alice')
    useStore.getState().setInfo({ ...serverInfo, member: { ...serverInfo.member, role } })
  })
}

/** Tabs share the row equally, so the tab under a point a fraction of the way across is fixed by the count. */
function tabAt(fraction: number) {
  const tabs = screen.getAllByRole('button')
  return tabs[Math.floor(fraction * tabs.length)]
}

function tap(tab: HTMLElement) {
  fireEvent.pointerDown(tab)
  fireEvent.click(tab, { detail: 1 })
}

function done() {
  const s = useStore.getState()
  return { route: s.route.name, dialog: s.paletteDialog, assistant: s.assistantOpen, more: s.sidebarDrawerOpen }
}

const nothing = { route: 'board', dialog: null, assistant: false, more: false }

beforeEach(() => {
  useStore.setState({ info: null, identityKey: null, capabilities: null, linkStatus: null, hydrated: false, hydrationError: null })
  useStore.setState({ paletteDialog: null, assistantOpen: false, sidebarDrawerOpen: false })
  useStore.getState().navigate('board')
})

describe('phone tab bar', () => {
  it('opens New when a tab arriving with the gateway moves Sessions under the finger', () => {
    render(<PhoneTabBar />)
    const point = 0.37
    const pressed = tabAt(point)
    expect(pressed.textContent).toBe('New')
    fireEvent.pointerDown(pressed)
    act(() => useStore.setState({ capabilities: everything, linkStatus: linked }))
    const lifted = tabAt(point)
    expect(lifted.textContent).toBe('Sessions')
    fireEvent.click(lifted, { detail: 1 })
    expect(done()).toEqual({ ...nothing, dialog: 'launch' })
  })

  it('opens New when the Assistant tab arriving with the role moves under the finger', () => {
    useStore.setState({ capabilities: everything, linkStatus: linked })
    render(<PhoneTabBar />)
    const point = 0.7
    const pressed = tabAt(point)
    expect(pressed.textContent).toBe('New')
    fireEvent.pointerDown(pressed)
    setRole('collaborator')
    const lifted = tabAt(point)
    expect(lifted.textContent).toBe('Assistant')
    fireEvent.click(lifted, { detail: 1 })
    expect(done()).toEqual({ ...nothing, dialog: 'launch' })
  })

  it('does nothing when the tab a tap began on goes away under the finger', () => {
    useStore.setState({ capabilities: everything, linkStatus: linked })
    render(<PhoneTabBar />)
    const point = 0.62
    fireEvent.pointerDown(tabAt(point))
    setRole('viewer')
    const lifted = tabAt(point)
    expect(lifted.textContent).toBe('Sessions')
    fireEvent.click(lifted, { detail: 1 })
    expect(done()).toEqual(nothing)
  })

  it('runs each tab’s own action for a plain tap', () => {
    useStore.setState({ capabilities: everything, linkStatus: linked })
    setRole('collaborator')
    render(<PhoneTabBar />)
    tap(screen.getByRole('button', { name: 'Needs you' }))
    expect(done()).toEqual({ ...nothing, route: 'needs-you' })
    tap(screen.getByRole('button', { name: 'Sessions' }))
    expect(done()).toEqual({ ...nothing, route: 'sessions' })
    tap(screen.getByRole('button', { name: 'New session' }))
    expect(done()).toEqual({ ...nothing, route: 'sessions', dialog: 'launch' })
    tap(screen.getByRole('button', { name: 'Assistant' }))
    expect(done()).toEqual({ ...nothing, route: 'sessions', dialog: 'launch', assistant: true })
    tap(screen.getByRole('button', { name: 'More pages' }))
    expect(done()).toEqual({ ...nothing, route: 'sessions', dialog: 'launch', assistant: true, more: true })
  })

  it('runs the keyboard’s tab after a tap that never lifted', () => {
    useStore.setState({ capabilities: everything, linkStatus: linked })
    render(<PhoneTabBar />)
    fireEvent.pointerDown(screen.getByRole('button', { name: 'New session' }))
    fireEvent.click(screen.getByRole('button', { name: 'Sessions' }), { detail: 0 })
    expect(done()).toEqual({ ...nothing, route: 'sessions' })
  })
})
