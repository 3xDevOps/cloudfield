import { act, fireEvent, render, screen } from '@testing-library/react'
import { Avatar } from '@/components/ui/avatar'
import { WorkspaceIcon } from '@/components/ui/workspace-icon'
import { api, ApiError } from '@/lib/api'
import { memberColor } from '@/lib/member-name'
import { useStore } from '@/store'

let urls = 0
const created = vi.fn((_: Blob) => `blob:picture-${++urls}`)
const revoked = vi.fn()

beforeEach(() => {
  Object.assign(URL, { createObjectURL: created, revokeObjectURL: revoked })
  created.mockClear()
  revoked.mockClear()
})

afterEach(() => {
  vi.restoreAllMocks()
  vi.unstubAllGlobals()
})

const blob = () => new Blob(['picture'], { type: 'image/png' })
const settle = () => act(async () => {})
const picture = (name: string) => screen.getByRole('img', { name }).querySelector('img')

test('a member colour follows the theme: color_dark on the dark one when the server draws it, color otherwise', () => {
  expect(memberColor({ color: '#c4506b', color_dark: '#ff7e9b' })).toBe('light-dark(#c4506b, #ff7e9b)')
  expect(memberColor({ color: '#c4506b' })).toBe('#c4506b')
  expect(memberColor(undefined)).toBeUndefined()
  render(<Avatar name="Ada" member={{ id: 'member-ada', color: '#c4506b', color_dark: '#ff7e9b' }} />)
  expect(screen.getByRole('img', { name: 'Ada' }).style.getPropertyValue('--member')).toBe('light-dark(#c4506b, #ff7e9b)')
})

test('a browser without light-dark() shows color, readable on both themes, rather than no colour', async () => {
  vi.stubGlobal('CSS', { supports: () => false })
  vi.resetModules()
  const { memberColor: withoutLightDark } = await import('@/lib/member-name')
  expect(withoutLightDark({ color: '#c4506b', color_dark: '#ff7e9b' })).toBe('#c4506b')
})

test('every avatar of a member shares one read of a picture version, and a new version replaces it', async () => {
  const read = vi.spyOn(api, 'memberPicture').mockImplementation(async () => blob())
  const member = { id: 'member-one-read', color: '#c4506b', picture: 'aaaaaaaaaaaa' }
  const { rerender } = render(<><Avatar name="Ada" member={member} /><Avatar name="Ada Lovelace" member={member} size="header" /></>)
  expect(screen.getByRole('img', { name: 'Ada' }).textContent).toBe('A')
  await settle()

  expect(read).toHaveBeenCalledTimes(1)
  expect(read).toHaveBeenCalledWith('member-one-read')
  expect(picture('Ada')?.getAttribute('src')).toBe(picture('Ada Lovelace')?.getAttribute('src'))
  const first = picture('Ada')?.getAttribute('src')

  const changed = { ...member, picture: 'bbbbbbbbbbbb' }
  rerender(<><Avatar name="Ada" member={changed} /><Avatar name="Ada Lovelace" member={changed} size="header" /></>)
  await settle()
  expect(read).toHaveBeenCalledTimes(2)
  expect(revoked).toHaveBeenCalledWith(first)
  expect(picture('Ada')?.getAttribute('src')).not.toBe(first)
})

test('a picture that cannot be read leaves the initials and is not asked for again', async () => {
  const read = vi.spyOn(api, 'memberPicture').mockRejectedValue(new Error('member.picture: not found'))
  const member = { id: 'member-refused', color: '#c4506b', picture: 'cccccccccccc' }
  const { unmount } = render(<Avatar name="Bob Tran" member={member} size="header" />)
  await settle()
  expect(screen.getByRole('img', { name: 'Bob Tran' }).textContent).toBe('BT')
  unmount()

  render(<Avatar name="Bob Tran" member={member} size="header" />)
  await settle()
  expect(read).toHaveBeenCalledTimes(1)
  expect(picture('Bob Tran')).toBeNull()
})

test('a picture that does not decode falls back to the initials without another read', async () => {
  const read = vi.spyOn(api, 'memberPicture').mockImplementation(async () => blob())
  const member = { id: 'member-broken', color: '#c4506b', picture: 'dddddddddddd' }
  render(<Avatar name="Cy Ode" member={member} size="header" />)
  await settle()
  const img = picture('Cy Ode')!
  fireEvent.error(img)

  expect(screen.getByRole('img', { name: 'Cy Ode' }).textContent).toBe('CO')
  expect(revoked).toHaveBeenCalledWith(img.getAttribute('src'))
  expect(read).toHaveBeenCalledTimes(1)
})

test('a member without a picture, and an offline one, keep today\'s avatar; an offline picture dims', async () => {
  const read = vi.spyOn(api, 'memberPicture').mockImplementation(async () => blob())
  render(
    <>
      <Avatar name="Dee Plain" member={{ id: 'member-plain', color: '#c4506b' }} />
      <Avatar name="Eve Away" member={{ id: 'member-offline', color: '#c4506b', picture: 'eeeeeeeeeeee' }} presence="offline" size="header" />
    </>,
  )
  await settle()
  expect(read).toHaveBeenCalledTimes(1)
  expect(screen.getByRole('img', { name: 'Dee Plain' }).textContent).toBe('D')
  expect(picture('Eve Away')?.className).toContain('grayscale')
})

test('signing in as someone else lets go of every picture, and the avatars on screen read theirs again', async () => {
  const read = vi.spyOn(api, 'memberPicture').mockImplementation(async () => blob())
  render(<Avatar name="Fay" member={{ id: 'member-switch', color: '#c4506b', picture: 'ffffffffffff' }} />)
  await settle()
  const url = picture('Fay')?.getAttribute('src')

  act(() => useStore.setState({ identityKey: 'someone-else' }))
  expect(revoked).toHaveBeenCalledWith(url)
  await settle()
  expect(read).toHaveBeenCalledTimes(2)
  expect(picture('Fay')?.getAttribute('src')).not.toBe(url)
})

test('a picture that failed while the server was away loads once the connection comes back', async () => {
  const read = vi.spyOn(api, 'memberPicture').mockRejectedValueOnce(new ApiError(503, 'Service Unavailable')).mockImplementation(async () => blob())
  act(() => useStore.setState({ connection: 'reconnecting' }))
  const member = { id: 'member-outage', color: '#c4506b', picture: '999999999999' }
  render(<Avatar name="Gus Hale" member={member} size="header" />)
  await settle()
  expect(screen.getByRole('img', { name: 'Gus Hale' }).textContent).toBe('GH')

  act(() => useStore.setState({ connection: 'live' }))
  await settle()
  expect(read).toHaveBeenCalledTimes(2)
  expect(picture('Gus Hale')).not.toBeNull()
})

test("a workspace shows its owner's picture once it loads, and its letter without one or when it fails", async () => {
  const read = vi.spyOn(api, 'workspaceIcon').mockImplementation(async (id) => {
    if (id === 'ws-refused') throw new Error('workspace.icon: not found')
    return blob()
  })
  const { container } = render(
    <>
      <WorkspaceIcon workspace={{ id: 'ws-github', name: 'project', icon: '111111111111' }} />
      <WorkspaceIcon workspace={{ id: 'ws-local', name: 'scratch' }} />
      <WorkspaceIcon workspace={{ id: 'ws-refused', name: 'infra', icon: '222222222222' }} />
    </>,
  )
  await settle()
  const [github, local, refused] = container.querySelectorAll('[data-slot=workspace-icon]')
  expect(github.querySelector('img')).not.toBeNull()
  expect(local.textContent).toBe('S')
  expect(refused.textContent).toBe('I')
  expect(read).toHaveBeenCalledTimes(2)
})
