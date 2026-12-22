import { act, fireEvent, render, screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { X } from '@/components/icons'
import { Button } from '@/components/ui/button'
import { Checkbox } from '@/components/ui/checkbox'
import { CountBadge } from '@/components/ui/count-badge'
import { FormField } from '@/components/ui/form-field'
import { Input } from '@/components/ui/input'
import { Kbd } from '@/components/ui/kbd'
import { ChoiceCard, Radio, RadioGroup } from '@/components/ui/radio'
import { RadioPills, RadioPillsItem } from '@/components/ui/radio-pills'
import { Switch } from '@/components/ui/switch'
import { Tabs, TabsContent, TabsList, TabsTrigger } from '@/components/ui/tabs'
import { Textarea } from '@/components/ui/textarea'
import { Tooltip } from '@/components/ui/tooltip'
import { hintOn } from '@/test/tooltip'
import { Profiler, useState } from 'react'

test('an icon-only button is named by its label and shows it as a tooltip', async () => {
  render(
    <Button variant="ghost" size="icon" label="Close panel">
      <X />
    </Button>,
  )
  const button = screen.getByRole('button', { name: 'Close panel' })
  expect(await hintOn(button)).toBe('Close panel')
})

test('a hint replaces the tooltip text but not the name', async () => {
  render(
    <Button size="icon" label="Collapse sidebar" hint="Collapse sidebar / Ctrl+B">
      <X />
    </Button>,
  )
  const button = screen.getByRole('button', { name: 'Collapse sidebar' })
  expect(await hintOn(button)).toBe('Collapse sidebar / Ctrl+B')
})

test('a text button has no tooltip unless it is given a hint', () => {
  render(<Button>Save</Button>)
  const button = screen.getByRole('button', { name: 'Save' })
  fireEvent.keyDown(document.body, { key: 'Tab' })
  button.focus()
  expect(screen.queryByRole('tooltip')).toBeNull()
  expect(button.getAttribute('aria-describedby')).toBeNull()
})

test.each([
  ['a click', () => fireEvent.click(document.body)],
  ['a shortcut', () => fireEvent.keyDown(document.body, { key: 'b', ctrlKey: true })],
])('focus that %s moves opens no tooltip', (_, move) => {
  render(
    <Button size="icon" label="Close">
      <X />
    </Button>,
  )
  const button = screen.getByRole('button', { name: 'Close' })
  fireEvent.keyDown(document.body, { key: 'Tab' })
  move()
  button.focus()
  expect(screen.queryByRole('tooltip')).toBeNull()
})

test('an aria-disabled button keeps its tab stop; a disabled one does not', async () => {
  render(
    <>
      <Button aria-disabled>
        Merge
      </Button>
      <Button disabled>Gone</Button>
    </>,
  )
  await userEvent.tab()
  expect(document.activeElement).toBe(screen.getByRole('button', { name: 'Merge' }))
  await userEvent.tab()
  expect(document.activeElement).toBe(document.body)
})

test('buttons size to 32px, 28px small, 24px in a panel header, and 44px on a coarse pointer', () => {
  render(
    <>
      <Button>Default</Button>
      <Button size="sm">Small</Button>
      <Button size="header">Header</Button>
      <Button size="icon-sm" label="Tiny">
        <X />
      </Button>
    </>,
  )
  const md = screen.getByRole('button', { name: 'Default' }).className
  expect(md).toContain('h-8')
  expect(md).toContain('coarse:h-11')
  expect(screen.getByRole('button', { name: 'Small' }).className).toContain('h-7')
  expect(screen.getByRole('button', { name: 'Header' }).className).toContain('rounded-control-sm')
  const tiny = screen.getByRole('button', { name: 'Tiny' }).className
  expect(tiny).toContain('size-6')
  expect(tiny).toContain('coarse:size-11')
})

test('the variants paint the tokens the design system names', () => {
  render(
    <>
      <Button variant="primary">Primary</Button>
      <Button variant="secondary">Secondary</Button>
      <Button variant="danger">Danger</Button>
    </>,
  )
  expect(screen.getByRole('button', { name: 'Primary' }).className).toContain('bg-action')
  const secondary = screen.getByRole('button', { name: 'Secondary' }).className
  expect(secondary).toContain('bg-soft')
  expect(secondary).toContain('shadow-button')
  expect(secondary).toContain('hover:not-aria-disabled:bg-hover')
  const danger = screen.getByRole('button', { name: 'Danger' }).className
  expect(danger).toContain('bg-state-failed-soft')
  expect(danger).toContain('text-state-failed')
})

test('a small link or text button matches the 12px line it sits in', () => {
  render(
    <>
      <Button variant="link" size="sm">Read again</Button>
      <Button variant="quiet" size="sm">Retry</Button>
      <Button variant="link">Keep or remove</Button>
    </>,
  )
  expect(screen.getByRole('button', { name: 'Read again' }).className).toContain('text-ui-sm')
  expect(screen.getByRole('button', { name: 'Retry' }).className).toContain('text-ui-sm')
  expect(screen.getByRole('button', { name: 'Keep or remove' }).className).not.toContain('text-ui-sm')
})

test('a busy button keeps its label, puts a spinner in its icon\'s place, reads as unavailable and ignores clicks', () => {
  const onClick = vi.fn()
  render(
    <>
      <Button busy onClick={onClick}><X />Merge</Button>
      <Button busy aria-disabled={undefined}>Save</Button>
    </>,
  )
  const merge = screen.getByRole('button', { name: 'Merge' })
  expect(merge.getAttribute('aria-busy')).toBe('true')
  expect(merge.getAttribute('aria-disabled')).toBe('true')
  expect(merge.querySelectorAll('svg')).toHaveLength(1)
  expect(merge.querySelector('[data-slot=spinner]')).not.toBeNull()
  fireEvent.click(merge)
  expect(onClick).not.toHaveBeenCalled()
  const save = screen.getByRole('button', { name: 'Save' })
  expect(save.firstElementChild?.getAttribute('data-slot')).toBe('spinner')
  expect(save.getAttribute('aria-disabled')).toBe('true')
})

test('a busy button with no icon puts the spinner over its trailing keycap, so its width holds', () => {
  render(<Button busy>Launch<Kbd aria-hidden>⌘↵</Kbd></Button>)
  const launch = screen.getByRole('button', { name: 'Launch' })
  expect(launch.firstChild?.textContent).toBe('Launch')
  const spot = launch.querySelector('[data-slot=spinner]')!.parentElement!
  expect(spot.querySelector('.invisible [data-slot=kbd]')).not.toBeNull()
})

test('the Needs you count reads 99+ past 99 and pops only as it rises', () => {
  const { rerender } = render(<CountBadge tone="needs-you">{3}</CountBadge>)
  const count = () => screen.getByText(/^\d+\+?$/)
  expect(count().className).not.toContain('animate-count-pop')
  rerender(<CountBadge tone="needs-you">{2}</CountBadge>)
  expect(count().className).not.toContain('animate-count-pop')
  rerender(<CountBadge tone="needs-you">{120}</CountBadge>)
  expect(count().textContent).toBe('99+')
  expect(count().className).toContain('animate-count-pop')
})

function ThreeTabs({ look }: { look?: 'underline' | 'segmented' }) {
  return (
    <Tabs defaultValue="one">
      <TabsList look={look} aria-label="Views">
        <TabsTrigger value="one">One</TabsTrigger>
        <TabsTrigger value="two">Two</TabsTrigger>
        <TabsTrigger value="three">Three</TabsTrigger>
      </TabsList>
      <TabsContent value="one">First panel</TabsContent>
      <TabsContent value="two">Second panel</TabsContent>
      <TabsContent value="three">Third panel</TabsContent>
    </Tabs>
  )
}

test('tabs move focus with arrows and open a tab only on Enter or Space', async () => {
  render(<ThreeTabs />)
  const [one, two, three] = screen.getAllByRole('tab')

  await userEvent.tab()
  expect(document.activeElement).toBe(one)
  await userEvent.keyboard('{ArrowRight}')
  expect(document.activeElement).toBe(two)
  expect([one.tabIndex, two.tabIndex]).toEqual([-1, 0])
  expect(screen.getByRole('tabpanel').textContent).toBe('First panel')

  await userEvent.keyboard('{Enter}')
  expect(two.getAttribute('aria-selected')).toBe('true')
  expect(screen.getByRole('tabpanel').textContent).toBe('Second panel')

  await userEvent.keyboard('{ArrowRight} ')
  expect(three.getAttribute('aria-selected')).toBe('true')
})

test('segmented tabs carry their look for the trigger styles', () => {
  render(<ThreeTabs look="segmented" />)
  expect(screen.getByRole('tablist').getAttribute('data-look')).toBe('segmented')
})

test('a form field describes its control with its help, and an error takes the help line', () => {
  const { rerender } = render(
    <FormField label="Branch" help="Created from main.">
      <Input />
    </FormField>,
  )
  const input = screen.getByRole('textbox', { name: 'Branch' })
  const described = () => (input.getAttribute('aria-describedby') ?? '').split(' ').map((id) => document.getElementById(id)?.textContent)
  expect(described()).toEqual(['Created from main.'])
  expect(screen.getByText('Created from main.').className.split(' ')).toContain('text-muted')
  rerender(
    <FormField label="Branch" help="Created from main." error="Already taken.">
      <Input />
    </FormField>,
  )
  expect(input.getAttribute('aria-invalid')).toBe('true')
  expect(described()).toEqual(['Already taken.'])
  expect(screen.queryByText('Created from main.')).toBeNull()
})

test('a form field without help or error describes nothing', () => {
  render(
    <FormField label="Notes">
      <Textarea />
    </FormField>,
  )
  const textarea = screen.getByRole('textbox', { name: 'Notes' })
  expect(textarea.getAttribute('aria-describedby')).toBeNull()
  expect(textarea.getAttribute('aria-invalid')).toBeNull()
})

test('fields are 32px on canvas, and 44px on a coarse pointer', () => {
  render(<Input aria-label="Name" />)
  const input = screen.getByRole('textbox', { name: 'Name' }).className
  for (const token of ['h-8', 'coarse:h-11', 'bg-canvas', 'shadow-field', 'rounded-control']) {
    expect(input).toContain(token)
  }
})

test('a long text box grows to its cap, and keeps a resize handle where the browser cannot grow it', () => {
  render(<Textarea aria-label="Task" className="max-h-80" />)
  const box = screen.getByRole('textbox', { name: 'Task' }).className
  for (const token of ['max-h-80', 'field-sizing-content', 'not-supports-[field-sizing:content]:max-h-none', 'not-supports-[field-sizing:content]:resize-y']) {
    expect(box).toContain(token)
  }
  expect(box).not.toContain('max-h-35')
})

test('a segment fills the 44px track on a coarse pointer and is at least 44px wide', () => {
  render(
    <RadioPills value="1h" aria-label="Time window">
      <RadioPillsItem value="1h">1h</RadioPillsItem>
    </RadioPills>,
  )
  const segment = screen.getByRole('radio', { name: '1h' }).className
  for (const token of ['coarse:min-w-11', 'coarse:after:absolute', 'coarse:after:-inset-y-0.75']) {
    expect(segment).toContain(token)
  }
})

test('a segmented control with a tooltip on each segment still enters on its chosen segment after a press', async () => {
  function Modes() {
    const [mode, setMode] = useState('acp')
    return (
      <RadioPills value={mode} onValueChange={setMode} aria-label="Mode">
        {['acp', 'tui'].map((value) => (
          <Tooltip key={value} content={`About ${value}`}>
            <RadioPillsItem value={value}>{value}</RadioPillsItem>
          </Tooltip>
        ))}
      </RadioPills>
    )
  }
  render(<><button type="button">Before</button><Modes /></>)
  await userEvent.click(screen.getByRole('radio', { name: 'tui' }))
  screen.getByRole('button', { name: 'Before' }).focus()
  // One Tab lands on the chosen segment, where the focus ring shows, not on the group around it.
  await userEvent.tab()
  expect(document.activeElement).toBe(screen.getByRole('radio', { name: 'tui' }))
})

test('a segmented control whose segments do not fit on one line shows as a select with the same name and choices', () => {
  // The track is narrower than its segments; nothing else in jsdom measures.
  const track = (el: HTMLElement, width: number) => (el.dataset.slot === 'radio-pills' ? width : 0)
  const scroll = vi.spyOn(HTMLElement.prototype, 'scrollWidth', 'get').mockImplementation(function (this: HTMLElement) { return track(this, 400) })
  const client = vi.spyOn(HTMLElement.prototype, 'clientWidth', 'get').mockImplementation(function (this: HTMLElement) { return track(this, 300) })
  try {
    render(
      <RadioPills value="session" aria-label="How long" onValueChange={() => {}}>
        <RadioPillsItem value="once">Just once</RadioPillsItem>
        <RadioPillsItem value="session">This session</RadioPillsItem>
      </RadioPills>,
    )
    expect(screen.queryByRole('radiogroup')).toBeNull()
    expect(screen.getByRole('combobox', { name: 'How long' }).textContent).toContain('This session')
  } finally {
    scroll.mockRestore()
    client.mockRestore()
  }
})

test('a segmented control at the edge of its room settles in one form, whether its box is its line or wraps it', () => {
  // Segments 200px wide, the select 120px. Folding never widens the box the fold reads, so a fold holds until the box
  // grows; then it unfolds to measure once more and, still too wide, folds back in the same pass.
  const observers: ResizeObserverCallback[] = []
  const realObserver = globalThis.ResizeObserver
  globalThis.ResizeObserver = class {
    constructor(callback: ResizeObserverCallback) { observers.push(callback) }
    observe() {}
    unobserve() {}
    disconnect() {}
  } as unknown as typeof ResizeObserver
  let room = 0
  let wraps = false
  let commits = 0
  const content = (el: Element) => (el.getAttribute('role') === 'combobox' ? 120 : el.getAttribute('data-slot') === 'radio-pills' ? 200 : 0)
  const shown = () => content(screen.queryByRole('combobox') ?? screen.getByRole('radiogroup'))
  const width = (el: HTMLElement) => (el.dataset.testid === 'box' ? (wraps ? Math.min(shown(), room) : room) : Math.min(content(el), room))
  const scroll = vi.spyOn(HTMLElement.prototype, 'scrollWidth', 'get').mockImplementation(function (this: HTMLElement) { return content(this) })
  const client = vi.spyOn(HTMLElement.prototype, 'clientWidth', 'get').mockImplementation(function (this: HTMLElement) { return width(this) })
  const deliver = () => {
    commits = 0
    act(() => observers.forEach((callback) => callback([], {} as ResizeObserver)))
    return [screen.queryByRole('combobox') ? 'select' : 'segments', commits]
  }
  try {
    for (wraps of [false, true]) {
      for (const start of [197, 198, 199, 200, 201]) {
        room = start
        const { unmount } = render(
          <Profiler id="fold" onRender={() => commits++}>
            <div data-testid="box">
              <RadioPills value="session" aria-label="How long" onValueChange={() => {}}>
                <RadioPillsItem value="once">Just once</RadioPillsItem>
                <RadioPillsItem value="session">This session</RadioPillsItem>
              </RadioPills>
            </div>
          </Profiler>,
        )
        const settled = start < 199 ? 'select' : 'segments'
        for (let i = 0; i < 3; i++) expect(deliver(), `${start}px`).toEqual([settled, 0])
        room = start + 1
        const [grown] = deliver()
        for (let i = 0; i < 3; i++) expect(deliver(), `${start}px, then a pixel more`).toEqual([grown, 0])
        unmount()
        observers.length = 0
      }
    }
  } finally {
    scroll.mockRestore()
    client.mockRestore()
    globalThis.ResizeObserver = realObserver
  }
})

test('a chosen segment draws its muted count in the full text colour, which holds 4.5:1 on the on fill', () => {
  render(
    <>
      <RadioPills value="1h" aria-label="Time window">
        <RadioPillsItem value="1h">1h <span className="text-muted">3</span></RadioPillsItem>
      </RadioPills>
      <ThreeTabs look="segmented" />
    </>,
  )
  expect(screen.getByRole('radio', { name: '1h 3' }).className).toContain('aria-checked:[&_.text-muted]:text-text')
  expect(screen.getByRole('tab', { name: 'One' }).className).toContain('aria-selected:[&_.text-muted]:text-text')
})

test('a switch keeps an edge and a thumb in forced colors', () => {
  render(<Switch aria-label="Notify" defaultChecked />)
  const track = screen.getByRole('switch', { name: 'Notify' })
  expect(track.className).toContain('border-transparent')
  expect(track.firstElementChild!.className).toContain('forced-colors:bg-[CanvasText]!')
})

test('a filled button keeps an edge in forced colors, which paint over its fill', () => {
  render(
    <>
      <Button>Launch</Button>
      <Button variant="danger">Delete</Button>
    </>,
  )
  for (const name of ['Launch', 'Delete']) expect(screen.getByRole('button', { name }).className).toContain('forced-colors:outline-solid')
})

test('a chosen choice card keeps its dot in forced colors', () => {
  render(
    <RadioGroup defaultValue="stable" aria-label="Release channel">
      <ChoiceCard value="stable" label="Stable" />
      <ChoiceCard value="beta" label="Beta" />
    </RadioGroup>,
  )
  const dot = screen.getByRole('radio', { name: 'Stable' }).firstElementChild!.firstElementChild!
  expect(dot.className).toContain('forced-colors:bg-[CanvasText]')
})

test('a checkbox toggles with Space and grows its hit area on a coarse pointer', async () => {
  render(<Checkbox aria-label="Protect" />)
  const box = screen.getByRole('checkbox', { name: 'Protect' })
  expect(box.className).toContain('coarse:after:-inset-4')
  box.focus()
  await userEvent.keyboard(' ')
  expect(box.getAttribute('aria-checked')).toBe('true')
})

test('a radio group is one tab stop and arrows move the choice', async () => {
  render(
    <RadioGroup defaultValue="a" aria-label="Mode">
      <Radio value="a" aria-label="Standard" />
      <Radio value="b" aria-label="Enhanced" />
    </RadioGroup>,
  )
  const [standard, enhanced] = screen.getAllByRole('radio')
  await userEvent.tab()
  expect(document.activeElement).toBe(standard)
  // Radix checks the radio it moves to only while the arrow is still down.
  await userEvent.keyboard('{ArrowDown>}')
  await waitFor(() => expect(enhanced.getAttribute('aria-checked')).toBe('true'))
  await userEvent.keyboard('{/ArrowDown}')
  expect(document.activeElement).toBe(enhanced)
  await userEvent.tab()
  expect(document.activeElement).toBe(document.body)
})
