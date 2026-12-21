import { act, fireEvent, render, screen } from '@testing-library/react'
import { PhoneTabBar } from '@/components/shell/phone-tab-bar'
import type { Member } from '@/lib/types'
import { useStore } from '@/store'
import { assistantOn, serverInfo } from '@/test/fixtures'

const everything = { gateway: 'local' as const, methods: ['*'], ws: ['events', 'attach'], local: ['link.status'] }
const linked = { server_configured: true, linked: true, addr: 'server', user: 'alice', repo: '' }

function setRole(role: Member['role']) {
  act(() => {
    useStore.getState().setIdentityKey('origin\u0000\u0000alice')
    useStore.getState().setInfo({ ...serverInfo, member: { ...serverInfo.member, role } })
    useStore.getState().setAssistantStatus(assistantOn)
  })
}

/** Tabs share the row equally, so the tab under a point a fraction of the way across is fixed by the count. */
function tabAt(fraction: number) {
  const tabs = screen.getAllByRole('button')
  return tabs[Math.floor(fraction * tabs.length)]
}

function press(tab: Element) {
  fireEvent.pointerDown(tab, { pointerType: 'touch' })
}

function tap(tab: HTMLElement) {
  press(tab)
  fireEvent.click(tab, { detail: 1 })
}

function done() {
  const s = useStore.getState()
  return { route: s.route.name, assistant: s.assistantOpen, more: s.sidebarDrawerOpen }
}

const nothing = { route: 'board', assistant: false, more: false }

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
    expect(pressed.textContent).toBe('New session')
    press(pressed)
    act(() => useStore.setState({ capabilities: everything, linkStatus: linked }))
    const lifted = tabAt(point)
    expect(lifted.textContent).toBe('Sessions')
    fireEvent.click(lifted, { detail: 1 })
    expect(done()).toEqual({ ...nothing, route: 'launch' })
  })

  it('opens New when the Assistant tab arriving with the role moves under the finger', () => {
    useStore.setState({ capabilities: everything, linkStatus: linked })
    render(<PhoneTabBar />)
    const point = 0.7
    const pressed = tabAt(point)
    expect(pressed.textContent).toBe('New session')
    press(pressed)
    setRole('collaborator')
    const lifted = tabAt(point)
    expect(lifted.textContent).toBe('Assistant')
    fireEvent.click(lifted, { detail: 1 })
    expect(done()).toEqual({ ...nothing, route: 'launch' })
  })

  it('does nothing when the tab a tap began on goes away under the finger', () => {
    useStore.setState({ capabilities: everything, linkStatus: linked })
    render(<PhoneTabBar />)
    const point = 0.62
    press(tabAt(point))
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
    expect(done()).toEqual({ ...nothing, route: 'launch' })
    expect(screen.getByRole('button', { name: 'New session' }).getAttribute('aria-current')).toBe('page')
    tap(screen.getByRole('button', { name: 'Assistant' }))
    expect(done()).toEqual({ ...nothing, route: 'launch', assistant: true })
    tap(screen.getByRole('button', { name: 'More pages' }))
    expect(done()).toEqual({ ...nothing, route: 'launch', assistant: true, more: true })
  })

  it('runs the keyboard’s tab after a tap that never lifted', () => {
    useStore.setState({ capabilities: everything, linkStatus: linked })
    render(<PhoneTabBar />)
    press(screen.getByRole('button', { name: 'New session' }))
    fireEvent.click(screen.getByRole('button', { name: 'Sessions' }), { detail: 0 })
    expect(done()).toEqual({ ...nothing, route: 'sessions' })
  })

  it('runs nothing when a press slides off its tab and the click lands on the row', () => {
    useStore.setState({ capabilities: everything, linkStatus: linked })
    render(<PhoneTabBar />)
    const row = screen.getByRole('list')
    press(screen.getByRole('button', { name: 'New session' }))
    fireEvent.click(row, { detail: 1 })
    expect(done()).toEqual(nothing)
    fireEvent.pointerDown(screen.getByRole('button', { name: 'New session' }), { pointerType: 'mouse' })
    fireEvent.click(row, { detail: 1 })
    expect(done()).toEqual(nothing)
  })

  it('leaves a mouse click to the tab it lands on', () => {
    useStore.setState({ capabilities: everything, linkStatus: linked })
    render(<PhoneTabBar />)
    fireEvent.pointerDown(screen.getByRole('button', { name: 'New session' }), { pointerType: 'mouse' })
    fireEvent.click(screen.getByRole('button', { name: 'Sessions' }), { detail: 1 })
    expect(done()).toEqual({ ...nothing, route: 'sessions' })
  })

  it('forgets a press once its tap is done or cancelled', () => {
    useStore.setState({ capabilities: everything, linkStatus: linked })
    render(<PhoneTabBar />)
    const fresh = screen.getByRole('button', { name: 'New session' })
    press(fresh)
    fireEvent.pointerCancel(fresh, { pointerType: 'touch' })
    fireEvent.click(screen.getByRole('button', { name: 'More pages' }), { detail: 1 })
    expect(done()).toEqual({ ...nothing, more: true })
    tap(fresh)
    expect(done()).toEqual({ ...nothing, route: 'launch', more: true })
    fireEvent.click(screen.getByRole('button', { name: 'Sessions' }), { detail: 1 })
    expect(done()).toEqual({ ...nothing, route: 'sessions', more: true })
  })

  it('keeps New on the centre line when the assistant is off, with an empty cell where its tab was', () => {
    useStore.setState({ capabilities: everything, linkStatus: linked })
    setRole('collaborator')
    act(() => useStore.getState().setAssistantStatus({ ...assistantOn, use_assistant: false }))
    render(<PhoneTabBar />)
    expect(screen.queryByRole('button', { name: 'Assistant' })).toBeNull()
    const cells = [...screen.getByRole('list').children]
    expect(cells.map((li) => li.textContent)).toEqual(['Needs you', 'Sessions', 'New session', '', 'More'])
    expect(cells[3]!.getAttribute('aria-hidden')).toBe('true')
  })
})
