import { fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import * as React from 'react'
import { type Level, LevelBars } from '@/components/ui/level-bars'
import { openSelect, pickOption } from '@/test/select'
import { hintOn } from '@/test/tooltip'

const levels: Level[] = ['low', 'medium', 'high', 'xhigh', 'max'].map((value) => ({ value, label: value }))

function Effort({ initial = '', offScale, disabled }: { initial?: string; offScale?: Level[]; disabled?: boolean }) {
  const [value, setValue] = React.useState(initial)
  return <LevelBars label="Effort" levels={levels} value={value} onValueChange={setValue} emptyLabel="Default" offScale={offScale} disabled={disabled} />
}

const group = () => screen.getByRole('radiogroup', { name: 'Effort' })
const radio = (name: string) => within(group()).getByRole('radio', { name })
const checked = () => within(group()).queryAllByRole('radio', { checked: true }).map((choice) => choice.textContent || choice.getAttribute('aria-label'))
const printed = () => group().querySelector('[data-slot=swap]')?.textContent
const filled = () => levels.map(({ value }) => !radio(value).firstElementChild?.classList.contains('opacity-track'))

test('draws each level as a named radio under the label, filled up to the chosen one, with its name after the bars', async () => {
  render(<Effort initial="high" />)
  expect(within(group()).getAllByRole('radio').map((choice) => choice.getAttribute('aria-label'))).toEqual(['low', 'medium', 'high', 'xhigh', 'max'])
  expect(checked()).toEqual(['high'])
  expect(filled()).toEqual([true, true, true, false, false])
  expect(printed()).toBe('high')
  expect(await hintOn(radio('xhigh'))).toBe('xhigh')
})

test('prints the empty-state word with every bar empty when nothing is chosen', () => {
  render(<Effort />)
  expect(checked()).toEqual([])
  expect(filled()).toEqual([false, false, false, false, false])
  expect(printed()).toBe('Default')
})

test('a press chooses a level, and a press on the chosen level clears it', async () => {
  render(<Effort initial="low" />)
  await userEvent.click(radio('xhigh'))
  expect(checked()).toEqual(['xhigh'])
  expect(printed()).toBe('xhigh')
  await userEvent.click(radio('xhigh'))
  expect(checked()).toEqual([])
  expect(printed()).toBe('Default')
})

test('is one tab stop whose arrows move the choice', async () => {
  render(<><button type="button">Before</button><Effort initial="medium" /><button type="button">After</button></>)
  screen.getByRole('button', { name: 'Before' }).focus()
  await userEvent.tab()
  expect(document.activeElement).toBe(radio('medium'))
  // A browser delivers keyup after the move, so the arrow selects what it lands on.
  const arrow = async (key: string, to: string) => {
    fireEvent.keyDown(document.activeElement!, { key })
    await waitFor(() => expect(document.activeElement).toBe(radio(to)))
    fireEvent.keyUp(radio(to), { key })
  }
  await arrow('ArrowRight', 'high')
  expect(checked()).toEqual(['high'])
  await arrow('ArrowLeft', 'medium')
  await arrow('ArrowLeft', 'low')
  expect(checked()).toEqual(['low'])
  expect(printed()).toBe('low')
  await userEvent.tab()
  expect(document.activeElement).toBe(screen.getByRole('button', { name: 'After' }))
})

test('a disabled scale takes no choice', async () => {
  render(<Effort initial="medium" disabled />)
  for (const choice of within(group()).getAllByRole('radio')) expect((choice as HTMLButtonElement).disabled).toBe(true)
  await userEvent.click(radio('max'))
  expect(checked()).toEqual(['medium'])
})

test('an off-scale level is a chip after the bars that empties them when chosen', async () => {
  render(<Effort initial="high" offScale={[{ value: 'auto', label: 'auto' }]} />)
  const radios = within(group()).getAllByRole('radio')
  expect(radios.at(-1)).toBe(radio('auto'))
  await userEvent.click(radio('auto'))
  expect(checked()).toEqual(['auto'])
  expect(filled()).toEqual([false, false, false, false, false])
  expect(printed()).toBe('')
  await userEvent.click(radio('auto'))
  expect(printed()).toBe('Default')
})

test('bars that do not fit on their line show as a select with the same name, value and levels', async () => {
  // The bars are wider than their box; nothing else in jsdom measures.
  const bars = (el: HTMLElement, width: number) => (el.dataset.slot === 'level-bars' ? width : 0)
  const scroll = vi.spyOn(HTMLElement.prototype, 'scrollWidth', 'get').mockImplementation(function (this: HTMLElement) { return bars(this, 200) })
  const client = vi.spyOn(HTMLElement.prototype, 'clientWidth', 'get').mockImplementation(function (this: HTMLElement) { return bars(this, 120) })
  try {
    render(<Effort initial="high" />)
    expect(screen.queryByRole('radiogroup')).toBeNull()
    const select = screen.getByRole('combobox', { name: 'Effort' })
    expect(select.textContent).toBe('high')
    const list = await openSelect(select)
    expect(within(list).getAllByRole('option').map((option) => option.textContent)).toEqual(['Default', 'low', 'medium', 'high', 'xhigh', 'max'])
    fireEvent.keyDown(list, { key: 'Escape' })
    await pickOption(select, 'Default')
    await waitFor(() => expect(select.textContent).toBe('Default'))
  } finally {
    scroll.mockRestore()
    client.mockRestore()
  }
})
