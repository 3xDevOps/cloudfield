import { act, render, screen, within } from '@testing-library/react'
import { PhoneTabBar } from '@/components/shell/phone-tab-bar'
import type { Member } from '@/lib/types'
import { useStore } from '@/store'
import { serverInfo } from '@/test/fixtures'

const everything = { gateway: 'local' as const, methods: ['*'], ws: ['events', 'attach'], local: ['link.status'] }
const linked = { server_configured: true, linked: true, addr: 'server', user: 'alice', repo: '' }

function memberAs(role: Member['role']) {
  return { ...serverInfo, member: { ...serverInfo.member, role } }
}

/** Each tab is an equal share of the row, so its index and the slot count fix where it sits. */
function slots() {
  const row = within(screen.getByRole('navigation', { name: 'Main navigation' })).getByRole('list', { hidden: true })
  const children = Array.from(row.children)
  return {
    count: children.length,
    tabs: children.map((slot) => slot.textContent),
  }
}

beforeEach(() => {
  useStore.setState({ info: null, identityKey: null, capabilities: null, linkStatus: null, hydrated: false, hydrationError: null })
})

describe('phone tab bar', () => {
  it('keeps every tab where a tap began while a launcher loads', () => {
    render(<PhoneTabBar />)
    const loading = slots()
    act(() => useStore.setState({ capabilities: everything, linkStatus: linked }))
    const capable = slots()
    act(() => {
      useStore.getState().setIdentityKey('origin\u0000\u0000alice')
      useStore.getState().setInfo(memberAs('collaborator'))
    })
    const known = slots()
    expect([loading, capable, known].map((bar) => [bar.count, bar.tabs.indexOf('New')])).toEqual([[5, 2], [5, 2], [5, 2]])
    expect(loading).toEqual({ count: 5, tabs: ['', 'Sessions', 'New', '', 'More'] })
    expect(capable).toEqual({ count: 5, tabs: ['Needs you', 'Sessions', 'New', '', 'More'] })
    expect(known).toEqual({ count: 5, tabs: ['Needs you', 'Sessions', 'New', 'Assistant', 'More'] })
    expect(screen.getAllByRole('button').map((tab) => tab.textContent)).toEqual(['Needs you', 'Sessions', 'New', 'Assistant', 'More'])
  })

  it('leaves the slots not known yet empty, hidden and out of the tab order', () => {
    render(<PhoneTabBar />)
    const row = screen.getByRole('list', { hidden: true })
    const empty = Array.from(row.children).filter((slot) => slot.getAttribute('aria-hidden') === 'true')
    expect(empty).toHaveLength(2)
    for (const slot of empty) expect(slot.childNodes).toHaveLength(0)
  })

  it('shows a viewer only Needs you, Sessions and More once the role is read', () => {
    useStore.setState({ capabilities: everything, linkStatus: linked, hydrated: true, identityKey: 'id', info: memberAs('viewer') })
    render(<PhoneTabBar />)
    expect(slots()).toEqual({ count: 3, tabs: ['Needs you', 'Sessions', 'More'] })
  })

  it('shows a computer linked to no server New, refused, and no Assistant', () => {
    useStore.setState({ capabilities: everything, linkStatus: { ...linked, server_configured: false, linked: false }, hydrated: true })
    render(<PhoneTabBar />)
    expect(slots()).toEqual({ count: 4, tabs: ['Needs you', 'Sessions', 'New', 'More'] })
    expect(screen.getByRole('button', { name: 'New session' }).getAttribute('aria-disabled')).toBe('true')
  })

  it('collapses to the tabs it knows once the load fails', () => {
    useStore.setState({ hydrationError: 'not approved yet' })
    render(<PhoneTabBar />)
    expect(slots()).toEqual({ count: 3, tabs: ['Sessions', 'New', 'More'] })
  })
})
