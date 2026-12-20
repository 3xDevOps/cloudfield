import { expect, it } from 'vitest'
import { tabRoomWhileUp } from '@/lib/hooks'

const at = (top: number, left: number) => () => new DOMRect(left, top, 300, 32)

it('gives a bar room for the main view tab only while it sits beside the tab', () => {
  const pane = document.body.appendChild(document.createElement('div'))
  pane.dataset.mainPane = ''
  pane.style.setProperty('--main-tab-w', '69px')
  pane.style.setProperty('--main-tab-h', '33px')
  pane.getBoundingClientRect = at(100, 200)
  const scroller = pane.appendChild(document.createElement('div'))
  const bar = scroller.appendChild(document.createElement('div'))
  const room = () => bar.style.getPropertyValue('--tab-room')

  bar.getBoundingClientRect = at(400, 200)
  const cleanup = tabRoomWhileUp(bar)
  expect(room()).toBe('0')

  bar.getBoundingClientRect = at(100, 200)
  scroller.dispatchEvent(new Event('scroll'))
  expect(room()).toBe('1')

  // Right of a file list, the tab is not over it.
  bar.getBoundingClientRect = at(100, 424)
  scroller.dispatchEvent(new Event('scroll'))
  expect(room()).toBe('0')

  // Laid right under the tab at 110% zoom.
  bar.getBoundingClientRect = at(132.994, 200)
  scroller.dispatchEvent(new Event('scroll'))
  expect(room()).toBe('0')

  cleanup?.()
  pane.remove()
})

it('gives the room back when a row above the bar goes', async () => {
  const pane = document.body.appendChild(document.createElement('div'))
  pane.dataset.mainPane = ''
  pane.style.setProperty('--main-tab-w', '69px')
  pane.style.setProperty('--main-tab-h', '33px')
  pane.getBoundingClientRect = at(100, 200)
  const scroller = pane.appendChild(document.createElement('div'))
  const above = scroller.appendChild(document.createElement('div'))
  const bar = scroller.appendChild(document.createElement('div'))
  bar.getBoundingClientRect = at(152, 200)
  const cleanup = tabRoomWhileUp(bar)
  expect(bar.style.getPropertyValue('--tab-room')).toBe('0')

  bar.getBoundingClientRect = at(100, 200)
  above.remove()
  await Promise.resolve()
  expect(bar.style.getPropertyValue('--tab-room')).toBe('1')

  cleanup?.()
  pane.remove()
})
