import { act, fireEvent, render, screen } from '@testing-library/react'
import { AgentGlyph } from '@/components/ui/agent-glyph'
import { Avatar, initials } from '@/components/ui/avatar'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import { Callout, CalloutRow } from '@/components/ui/callout'
import { Code, CodeBlock } from '@/components/ui/code'
import { EmptyState } from '@/components/ui/empty-state'
import { Kbd } from '@/components/ui/kbd'
import { ListRow } from '@/components/ui/list-row'
import { PaneHeader } from '@/components/ui/pane-header'
import { Clamped } from '@/components/ui/request-card'
import { SectionLabel } from '@/components/ui/section-label'
import { ToolValue } from '@/components/ui/session-blocks'
import { Skeleton } from '@/components/ui/skeleton'
import { Spinner } from '@/components/ui/spinner'
import { type Mark, StateBadge, StateLine, StatusMark, toneClasses } from '@/components/ui/status-dot'

const marks: Mark[] = ['slide', 'start', 'ask', 'stall', 'wait', 'pause', 'sleep', 'reply', 'finish', 'check', 'merge', 'cross']

test('every mark draws a shape of its own', () => {
  const { container } = render(marks.map((mark) => <StatusMark key={mark} tone="paused" mark={mark} />))
  const shapes = [...container.querySelectorAll('[data-slot="status-mark"]')].map((mark) => mark.innerHTML)
  expect(new Set(shapes).size).toBe(marks.length)
})

test('a neutral tone draws nothing but keeps its box and its name, so a row\'s columns hold', () => {
  render(<StatusMark tone="neutral" label="Unknown" />)
  const empty = screen.getByRole('img', { name: 'Unknown' })
  expect(empty.className).toContain('size-3.5')
  expect(empty.querySelector('svg')).toBeNull()
})

test('a mark is an image only when it is the one copy of the state', () => {
  render(
    <>
      <StatusMark tone="failed" label="Failed" />
      <StatusMark tone="done" />
    </>,
  )
  expect(screen.getByRole('img', { name: 'Failed' })).toBeDefined()
  expect(screen.getAllByRole('img')).toHaveLength(1)
})

test('only a live mark moves, by its layers, and only when motion is allowed', () => {
  const { container } = render(
    <>
      <StatusMark tone="working" />
      <StatusMark tone="working" mark="start" />
      <StatusMark tone="needs-you" />
      <StatusMark tone="working" still />
      <StatusMark tone="neutral" mark="slide" />
      <StatusMark tone="done" />
    </>,
  )
  const moving = [...container.querySelectorAll('[data-slot="status-mark"]')].map((mark) =>
    [...mark.querySelectorAll('svg')].map((layer) => layer.getAttribute('class')!.match(/motion-safe:animate-[\w-]+/)?.[0] ?? '-').join(' '),
  )
  const tiles = '- motion-safe:animate-mark-slide motion-safe:animate-mark-slide motion-safe:animate-mark-slide'
  expect(moving).toEqual([tiles, '- motion-safe:animate-mark-nudge', 'motion-safe:animate-mark-nod', '- - - -', '- - - -', '-'])
})

test('a state badge holds the 12px mark and the word in the state colour', () => {
  render(<StateBadge tone="needs-you" label="Needs you">Permission</StateBadge>)
  const badge = screen.getByText('Permission').closest('[data-slot="state-badge"]')!
  expect(badge.className).toContain(toneClasses('needs-you').text)
  expect(badge.querySelector('[data-slot="status-mark"]')!.className).toContain('size-3')
  expect(screen.getByRole('img', { name: 'Needs you' })).toBeDefined()
})

test('a folded state badge is a circle round the mark and keeps its word for screen readers', () => {
  render(<StateBadge tone="working" folded>Generating…</StateBadge>)
  const word = screen.getByText('Generating…')
  expect(word.className).toBe('sr-only')
  expect(word.closest('[data-slot="state-badge"]')!.className).toContain('w-4.5')
})

test('a state line reads its reason in full text only when the run needs you', () => {
  render(
    <>
      <StateLine tone="needs-you" trailing="2m">
        Asks to run a command
      </StateLine>
      <StateLine tone="working">Editing files</StateLine>
    </>,
  )
  expect(screen.getByText('Asks to run a command').className).toContain('text-text')
  expect(screen.getByText('Editing files').className).toContain('text-muted')
  expect(screen.getByText('2m').className).toContain('tabular-nums')
})

test('callouts and badges share one tone palette', () => {
  render(
    <>
      <Callout tone="failed" title="Push refused" actions={<Button>Retry</Button>}>
        The remote rejected the branch.
      </Callout>
      <Badge tone="failed">Failed</Badge>
      <Badge>3 sessions</Badge>
    </>,
  )
  const { text, soft } = toneClasses('failed')
  // The tone shows in the icon tile, the wash and the ring; the sentence stays in the text colour.
  expect(screen.getByText('Push refused').className).not.toContain(text)
  const tile = screen.getByText('The remote rejected the branch.').closest('[data-slot="callout"]')!.querySelector('[data-slot="icon-tile"]')!
  expect(tile.className).toContain(soft)
  expect(tile.className).toContain(text)
  expect(screen.getByRole('button', { name: 'Retry' })).toBeDefined()
  expect(screen.getByText('Failed').className).toContain(soft)
  expect(screen.getByText('3 sessions').className).toContain('bg-soft')
})

test('a callout row shows its text folded, opens its panel from the arrow, titles a colourless tone in the text colour, sizes nothing on its container by its own width, and has no arrow without a panel', () => {
  const view = render(
    <CalloutRow tone="failed" title="Wake failed" inline="disk full" actions={<Button>Wake</Button>}>
      <p>disk full: 0 B left on /var/lib/cloudfield</p>
    </CalloutRow>,
  )
  const row = screen.getByRole('button', { name: 'Wake failed · disk full' })
  const panel = document.getElementById(row.getAttribute('aria-controls')!)!
  // A container query never matches the element that declares the container.
  expect(row.closest('[data-slot="callout"]')!.className.split(' ').filter((name) => name.includes('@'))).toEqual(['@container'])
  expect(screen.getByText('Wake failed').className).toContain(toneClasses('failed').text)
  expect(panel.hidden).toBe(true)
  fireEvent.click(row)
  expect(row.getAttribute('aria-expanded')).toBe('true')
  expect(panel.hidden).toBe(false)
  expect(row.textContent).toBe('Wake failed')
  view.unmount()

  render(<CalloutRow tone="waiting" title="Possibly stalled" actions={<Button>Stop turn</Button>} />)
  expect(screen.getByText('Possibly stalled').className).toContain('text-text')
  expect(screen.getAllByRole('button').map((button) => button.textContent)).toEqual(['Stop turn'])
})

test('a pane header holds the view heading, its toolbar and the sidebar button', () => {
  const onOpenSidebar = vi.fn()
  render(
    <PaneHeader
      title="Board"
      onOpenSidebar={onOpenSidebar}
      actions={<Button>New session</Button>}
      actionsLabel="Board actions"
    />,
  )
  const heading = screen.getByRole('heading', { level: 1, name: 'Board' })
  expect(heading.tabIndex).toBe(-1)
  expect(screen.getByRole('toolbar', { name: 'Board actions' })).toBeDefined()
  fireEvent.click(screen.getByRole('button', { name: 'Show sidebar' }))
  expect(onOpenSidebar).toHaveBeenCalled()
  expect(heading.closest('header')?.className).toContain('h-(--toolbar-height)')
})

test('a list row is a button whose hover action stays focusable, shows on focus and always on a coarse pointer', () => {
  render(
    <ListRow selected trailing="3m" hoverAction={<Button size="icon-sm" label="Archive">x</Button>}>
      Fix login
    </ListRow>,
  )
  const row = screen.getByRole('button', { name: /Fix login/ })
  expect(row.getAttribute('aria-current')).toBe('true')
  expect(row.closest('[data-slot="list-row"]')?.className).toContain('coarse:h-11')
  const action = screen.getByRole('button', { name: 'Archive' }).parentElement!.parentElement!
  for (const token of ['w-0', 'group-focus-within/row:w-auto', 'group-hover/row:w-auto', 'coarse:w-auto']) {
    expect(action.className).toContain(token)
  }
})

test('an avatar is its member, in initials ringed by their colour', () => {
  expect(initials('Ada Lovelace')).toBe('AL')
  expect(initials('  ')).toBe('?')
  render(
    <>
      <Avatar name="Ada Lovelace" member={{ id: 'member-ada', color: '#ff0000' }} />
      <Avatar name="Grace Hopper" size="header" />
    </>,
  )
  const row = screen.getByRole('img', { name: 'Ada Lovelace' })
  expect(row.textContent).toBe('A')
  expect(row.style.getPropertyValue('--member')).toBe('#ff0000')
  expect(screen.getByRole('img', { name: 'Grace Hopper' }).textContent).toBe('GH')
})

test('only an away avatar is positioned, so a stacked avatar\'s ring still cuts the one behind', () => {
  render(
    <>
      <Avatar name="Ada Lovelace" />
      <Avatar name="Grace Hopper" presence="away" />
    </>,
  )
  expect(screen.getByRole('img', { name: 'Ada Lovelace' }).classList).not.toContain('relative')
  expect(screen.getByRole('img', { name: 'Grace Hopper' }).classList).toContain('relative')
})

test('an agent glyph is monochrome unless asked for its colour', () => {
  const { container } = render(
    <>
      <AgentGlyph agent="claude" />
      <AgentGlyph agent="claude" colored />
      <AgentGlyph agent="something-else" colored />
    </>,
  )
  const [plain, colored, unknown] = [...container.querySelectorAll('[data-slot="agent-glyph"]')].map((glyph) =>
    glyph.getAttribute('class'),
  )
  expect(plain).toContain('text-muted')
  expect(colored).toContain('text-agent-claude')
  expect(unknown).toContain('text-muted')
})

test('Gemini CLI and Antigravity CLI draw Google\'s icons: its full-colour file in colour, its one-colour path when muted', () => {
  const { container } = render(
    <>
      <AgentGlyph agent="gemini" colored />
      <AgentGlyph agent="antigravity" colored />
      <AgentGlyph agent="gemini" />
      <AgentGlyph agent="antigravity" />
    </>,
  )
  const [gemini, antigravity, ...muted] = [...container.querySelectorAll('[data-slot="agent-glyph"]')]
  expect(gemini.getAttribute('src')).toBe('/agents/gemini-cli-icon_full-color.svg')
  expect(antigravity.getAttribute('src')).toBe('/agents/antigravity-icon__full-color.svg')
  expect(muted).toHaveLength(2)
  for (const glyph of muted) {
    expect(glyph.getAttribute('class')).toContain('text-muted')
    expect(glyph.querySelectorAll('path')).toHaveLength(1)
    expect(glyph.querySelector('text')).toBeNull()
  }
})

test('a labelled spinner is a status and both loaders still under reduced motion', () => {
  const { container } = render(
    <>
      <Spinner label="Loading sessions" />
      <Skeleton />
    </>,
  )
  expect(screen.getByRole('status', { name: 'Loading sessions' }).querySelector('[class*=animate-]')!.getAttribute('class')).toContain('motion-safe:animate-mark-slide')
  expect(container.querySelector('[data-slot="skeleton"]')?.className).toContain('motion-reduce:after:hidden')
})

test('the small text primitives render their elements', () => {
  render(
    <>
      <EmptyState title="No sessions yet" action={<Button>New session</Button>}>
        Sessions you launch appear here.
      </EmptyState>
      <SectionLabel as="h2">Recent</SectionLabel>
      <Kbd>K</Kbd>
      <Code>main</Code>
      <CodeBlock>go test ./...</CodeBlock>
    </>,
  )
  expect(screen.getByRole('heading', { name: 'No sessions yet' })).toBeDefined()
  expect(screen.getByRole('heading', { level: 2, name: 'Recent' }).className).toContain('text-eyebrow')
  expect(screen.getByText('K').tagName).toBe('KBD')
  expect(screen.getByText('main').tagName).toBe('CODE')
  expect(screen.getByText('go test ./...').tagName).toBe('PRE')
})

test('a clipped tool value selects every line for a manual copy', async () => {
  const value = Array.from({ length: 12 }, (_, n) => `line ${n}`).join('\n')
  render(<ToolValue label="Result" value={value} />)
  expect(screen.queryByText(/line 11/)).toBeNull()
  await act(async () => fireEvent.click(screen.getByRole('button', { name: 'Copy the result' })))
  expect(window.getSelection()?.toString()).toBe(value)
})

test('clamped text offers Show more once a narrower parent makes it overflow', () => {
  let resized = () => {}
  vi.stubGlobal('ResizeObserver', class {
    constructor(callback: () => void) {
      resized = callback
    }
    observe() {}
    disconnect() {}
  })
  const { container } = render(<Clamped className="max-h-[6lh]">The whole plan</Clamped>)
  expect(screen.queryByRole('button', { name: 'Show more' })).toBeNull()
  Object.defineProperty(container.firstElementChild, 'scrollHeight', { configurable: true, value: 200 })
  act(() => resized())
  expect(screen.getByRole('button', { name: 'Show more' })).toBeDefined()
  vi.unstubAllGlobals()
})
