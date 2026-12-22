import { act, fireEvent, render, screen, within } from '@testing-library/react'
import { useState } from 'react'
import { ShieldCheck, TriangleAlert } from '@/components/icons'
import { LevelTrack, type LevelStop } from '@/components/ui/level-track'
import { openSelect } from '@/test/select'
import { hintOn } from '@/test/tooltip'

type Tier = 'isolated' | 'default' | 'root'

const stops: LevelStop<Tier>[] = [
  { value: 'isolated', label: 'Isolated', icon: ShieldCheck, hint: 'No sudo, a throwaway home', tone: 'safe' },
  { value: 'default', label: 'Default', hint: 'Each sudo waits for you', tone: 'plain' },
  { value: 'root', label: 'Root access', icon: TriangleAlert, hint: 'sudo runs without asking', tone: 'warning' },
]

function Track({ initial = 'default', onValueChange = () => {}, disabled }: { initial?: Tier; onValueChange?: (tier: Tier) => void; disabled?: boolean }) {
  const [tier, setTier] = useState<Tier>(initial)
  return (
    <LevelTrack
      label="Sandbox access"
      stops={stops}
      value={tier}
      onValueChange={(next) => {
        onValueChange(next)
        setTier(next)
      }}
      disabled={disabled}
    />
  )
}

const radio = (name: string) => within(screen.getByRole('radiogroup', { name: 'Sandbox access' })).getByRole('radio', { name })

test('shows each stop as a radio under the track name, in rising order, with the chosen one checked', () => {
  render(<Track />)
  const group = screen.getByRole('radiogroup', { name: 'Sandbox access' })
  expect(within(group).getAllByRole('radio').map((stop) => stop.textContent)).toEqual(['Isolated', 'Default', 'Root access'])
  expect(radio('Default').getAttribute('aria-checked')).toBe('true')
  expect(radio('Isolated').getAttribute('aria-checked')).toBe('false')
})

test('one press chooses a stop', () => {
  const onValueChange = vi.fn()
  render(<Track onValueChange={onValueChange} />)
  fireEvent.click(radio('Isolated'))
  expect(onValueChange).toHaveBeenCalledWith('isolated')
  expect(radio('Isolated').getAttribute('aria-checked')).toBe('true')
})

test('arrows move the choice and Home and End choose the first and last stop', async () => {
  const onValueChange = vi.fn()
  render(<Track onValueChange={onValueChange} />)
  // A browser delivers the keyup after the move, so the stop an arrow lands on is chosen.
  const press = async (key: string, from: string, to: string) => {
    fireEvent.keyDown(radio(from), { key })
    await vi.waitFor(() => expect(document.activeElement).toBe(radio(to)))
    fireEvent.keyUp(radio(to), { key })
    expect(radio(to).getAttribute('aria-checked')).toBe('true')
  }
  act(() => radio('Default').focus())
  await press('ArrowRight', 'Default', 'Root access')
  await press('Home', 'Root access', 'Isolated')
  await press('End', 'Isolated', 'Root access')
  await press('ArrowLeft', 'Root access', 'Default')
  expect(onValueChange.mock.calls.map(([tier]) => tier)).toEqual(['root', 'isolated', 'root', 'default'])
})

test('a disabled track takes no choice', () => {
  const onValueChange = vi.fn()
  render(<Track onValueChange={onValueChange} disabled />)
  for (const name of ['Isolated', 'Default', 'Root access']) expect((radio(name) as HTMLButtonElement).disabled).toBe(true)
  fireEvent.click(radio('Root access'))
  expect(onValueChange).not.toHaveBeenCalled()
  expect(radio('Default').getAttribute('aria-checked')).toBe('true')
})

test.each([['Isolated', 'safe', 'state-done'], ['Root access', 'warning', 'state-warning']])('%s is marked %s, and draws its icon, and in the dark theme its name, in its tone only while chosen', (name, tone, ink) => {
  render(<Track />)
  const stop = radio(name)
  const [face, icon] = [stop.firstElementChild!, stop.querySelector('svg')!]
  expect(stop.dataset.tone).toBe(tone)
  expect(icon.classList).not.toContain(`text-${ink}`)
  expect(face.classList).not.toContain(`dark:text-${ink}`)
  fireEvent.click(stop)
  expect(icon.classList).toContain(`text-${ink}`)
  expect(face.textContent).toBe(name)
  expect(face.classList).toContain(`dark:text-${ink}`)
  expect(face.classList).not.toContain(`text-${ink}`)
})

test('a plain stop keeps the chosen look', () => {
  render(<Track />)
  expect(radio('Default').dataset.tone).toBe('plain')
  expect(radio('Default').firstElementChild!.className).toBe('flex items-center gap-1.5')
})

test('fills the track in a soft fill of the chosen stop\'s tone from its start up to it, which it meets square', () => {
  render(<Track />)
  const group = screen.getByRole('radiogroup', { name: 'Sandbox access' })
  const fill = group.querySelector<HTMLElement>('[data-indicator-key="fill:default"]')!
  expect(fill.style.gridArea).toBe('1 / 1 / 2 / 2')
  const [band, thumb] = [...group.querySelectorAll('[data-slot=sliding-indicator]')]
  expect(band.classList).toContain('bg-chosen')
  expect(thumb.classList).toContain('rounded-l-none')
  fireEvent.click(radio('Root access'))
  expect(band.classList).toContain('bg-state-warning-soft')
  expect(band.classList).not.toContain('bg-chosen')
  expect(thumb.classList).toContain('bg-chosen')
  fireEvent.click(radio('Isolated'))
  expect(group.querySelector('[data-indicator-key="fill:isolated"]')!.classList).toContain('w-0')
  expect(thumb.classList).not.toContain('rounded-l-none')
})

test('each stop says what it means in its tooltip', async () => {
  render(<Track />)
  expect(await hintOn(radio('Root access'))).toBe('sudo runs without asking')
})

test('a track whose stops do not fit on one line shows as a select with the same name, value and hints', async () => {
  // The track is narrower than its stops; nothing else in jsdom measures.
  const track = (el: HTMLElement, width: number) => (el.getAttribute('role') === 'radiogroup' ? width : 0)
  const scroll = vi.spyOn(HTMLElement.prototype, 'scrollWidth', 'get').mockImplementation(function (this: HTMLElement) { return track(this, 400) })
  const client = vi.spyOn(HTMLElement.prototype, 'clientWidth', 'get').mockImplementation(function (this: HTMLElement) { return track(this, 300) })
  try {
    render(<Track initial="root" />)
    expect(screen.queryByRole('radiogroup')).toBeNull()
    const select = screen.getByRole('combobox', { name: 'Sandbox access' })
    expect(select.textContent).toContain('Root access')
    const list = await openSelect(select)
    expect(within(list).getByRole('option', { name: /^Isolated/ }).textContent).toContain('No sudo, a throwaway home')
  } finally {
    scroll.mockRestore()
    client.mockRestore()
  }
})
