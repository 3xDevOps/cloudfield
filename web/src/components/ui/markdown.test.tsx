import { cleanup, fireEvent, render, waitFor } from '@testing-library/react'
import { highlightCode } from '@lezer/highlight'
import { afterEach, expect, test, vi } from 'vitest'
import { Markdown } from './markdown'

vi.mock('@lezer/highlight', async (original) => {
  const actual = await original<typeof import('@lezer/highlight')>()
  return { ...actual, highlightCode: vi.fn(actual.highlightCode) }
})

afterEach(() => {
  cleanup()
  vi.mocked(highlightCode).mockClear()
})

test('a streaming code block is highlighted once, when another block follows', () => {
  const open = 'Here:\n\n```ts\nconst a = 1\n'
  const view = render(<Markdown text={open} live />)
  view.rerender(<Markdown text={`${open}const b = 2\n`} live />)
  const closed = `${open}const b = 2\nconst c = 3\n\`\`\`\n`
  view.rerender(<Markdown text={closed} live />)
  const pre = view.container.querySelector('pre')!
  const code = pre.querySelector('code')!
  expect(code.textContent).toBe('const a = 1\nconst b = 2\nconst c = 3')
  expect(code.children).toHaveLength(0)
  expect(highlightCode).not.toHaveBeenCalled()

  view.rerender(<Markdown text={`${closed}\nDone.`} live />)
  expect(highlightCode).toHaveBeenCalledTimes(1)
  expect(view.container.querySelector('pre')).toBe(pre)
  expect(pre.querySelector('.tok-keyword')?.textContent).toBe('const')

  view.rerender(<Markdown text={`${closed}\nDone. More.`} live />)
  view.rerender(<Markdown text={`${closed}\nDone. More.`} />)
  expect(highlightCode).toHaveBeenCalledTimes(1)
})

test('inline code in the last paragraph keeps its element when a new block arrives', () => {
  const text = 'Run `make` first.'
  const view = render(<Markdown text={text} live />)
  const code = view.container.querySelector('code')!
  view.rerender(<Markdown text={`${text}\n\nThen wait.`} live />)
  expect(view.container.querySelector('code')).toBe(code)
})

test('an open code block is highlighted when the reply ends or is not live', () => {
  const open = '```ts\nconst a = 1\n'
  const view = render(<Markdown text={open} live />)
  const pre = view.container.querySelector('pre')!
  expect(highlightCode).not.toHaveBeenCalled()
  view.rerender(<Markdown text={open} />)
  expect(highlightCode).toHaveBeenCalledTimes(1)
  expect(view.container.querySelector('pre')).toBe(pre)
  cleanup()
  render(<Markdown text={open} />)
  expect(highlightCode).toHaveBeenCalledTimes(2)
})

test('a completed Mermaid fence becomes an isolated image with its source, not live SVG', async () => {
  const chart = 'flowchart LR\n  A[Producer] --> B[Consumer]'
  const open = '```mermaid\n' + chart
  const view = render(<Markdown text={open} live />)
  expect(view.container.querySelector('pre')?.textContent).toBe(chart)
  view.rerender(<Markdown text={open + '\n```'} live />)
  const image = await view.findByRole('img', { name: 'Mermaid diagram' })
  const uri = image.getAttribute('src')!
  expect(uri).toMatch(/^data:image\/svg\+xml;/)
  const svg = decodeURIComponent(uri)
  expect(svg).toContain('Producer')
  expect(svg).toContain('Consumer')
  expect(view.container.querySelector('svg text, svg foreignObject')).toBeNull()
  fireEvent.click(view.getByRole('button', { name: 'Expand' }))
  const dialog = view.getByRole('dialog', { name: 'Mermaid diagram' })
  expect(dialog.querySelector('img')?.getAttribute('src')).toBe(uri)
  fireEvent.keyDown(dialog, { key: 'Escape' })
  fireEvent.click(view.getByText('Show source'))
  expect(view.container.querySelector('details[open] code')?.textContent).toBe(chart)
  fireEvent.error(image)
  expect(view.container.querySelector('details, img')).toBeNull()
  expect(view.container.querySelector('pre')?.textContent).toBe(chart)
})

test('diagram configuration, invalid graphs and oversized input remain text alongside a sequence diagram', async () => {
  const blocked = [
    '%%{init: {"securityLevel":"loose"}}%%\nflowchart LR\nA --> B',
    '---\nconfig:\n  imageLabels: true\n---\nflowchart LR\nA["<img src=https://invalid.test/pixel>"]',
    'not a diagram',
    `flowchart LR\nA[${'x'.repeat(12000)}]`,
  ]
  const sequence = 'sequenceDiagram\n  Client->>Server: Ping\n  Server-->>Client: Pong'
  const text = [...blocked, sequence].map((source) => `~~~mermaid\n${source}\n~~~`).join('\n\n')
  const view = render(<Markdown text={text} />)
  const image = await view.findByRole('img')
  expect(decodeURIComponent(image.getAttribute('src')!)).toContain('Pong')
  expect([...view.container.querySelectorAll('pre:not(details pre)')].map((pre) => pre.textContent)).toEqual(blocked)
})

test('TeX and dollar math render locally without eating prices, inline code or file-like math text', async () => {
  const text = 'Costs $5 to $10. `$a$` and $x^2$ then \\(\\text{src/app.ts}\\).\n\n$$y^3$$\n\n\\[z^4\\]'
  const { container } = render(<Markdown text={text} />)
  await waitFor(() => expect(container.querySelectorAll('math')).toHaveLength(4))
  expect(container.querySelector('p')?.textContent).toContain('Costs $5 to $10.')
  expect(container.querySelector('code')?.textContent).toBe('$a$')
  expect(container.querySelectorAll('.katex-display')).toHaveLength(2)
  expect([...container.querySelectorAll('annotation')].map((item) => item.textContent)).toEqual(['x^2', '\\text{src/app.ts}', 'y^3', 'z^4'])
})

test('bold prices and shell variables do not absorb adjacent Markdown', () => {
  const view = render(<Markdown text={'Total: **$1.23** (input **$0.80**, output **$0.43**).\n\nMake sure $HOME is set, then run `cd $HOME/project` and `make`.'} />)
  expect([...view.container.querySelectorAll('strong')].map((el) => el.textContent)).toEqual(['$1.23', '$0.80', '$0.43'])
  expect([...view.container.querySelectorAll('code')].map((el) => el.textContent)).toEqual(['cd $HOME/project', 'make'])
})

test.each(['', '\n'])('display math closes after %j without consuming the rest of the reply', async (gap) => {
  const tex = '\\begin{aligned}\na &= b\n\\end{aligned}'
  const view = render(<Markdown text={`See:\n\n$$${tex}${gap}$$\n\nThen **bold** and \`code\`.\n\n- a`} />)
  await waitFor(() => expect(view.container.querySelector('annotation')?.textContent).toBe(tex))
  expect(view.container.querySelector('strong')?.textContent).toBe('bold')
  expect(view.getByRole('listitem').textContent).toBe('a')
})

test('a shell PID does not swallow the following Markdown paragraphs', () => {
  const view = render(<Markdown text={'$$ expands to the shell PID.\n\nThen run `make`.\n\n- done'} />)
  expect(view.getByText('make').tagName).toBe('CODE')
  expect(view.getByRole('listitem').textContent).toBe('done')
})

test('prices preserve Markdown and quoted equations contain only the math', async () => {
  const view = render(<Markdown text={'Plans cost $5 [monthly](https://example.org) or $10 annually.\n\n> $$\n> x = 1\n> $$\n\n$$x^2$$'} />)
  expect(view.getByRole('link', { name: 'monthly' }).getAttribute('href')).toBe('https://example.org')
  await waitFor(() => expect([...view.container.querySelectorAll('annotation')].map((n) => n.textContent)).toEqual(['x = 1', 'x^2']))
  fireEvent.click(view.getByRole('button', { name: 'Show source' }))
  expect(view.getByText('$$x^2$$').tagName).toBe('CODE')
})

test('display math survives Markdown-looking lines and incomplete streams; unsafe commands cannot insert content', async () => {
  const display = '$$\nx^2\n+ y^2\n= z^2'
  const view = render(<Markdown text={display} live />)
  expect(view.container.textContent).toBe(display)
  const text = [
    display + '\n$$',
    '```math\n\\frac{1}{2}\n```',
    '$\\frac{1}{$',
    '$\\includegraphics{https://invalid.test/pixel}$',
    '$\\href{javascript:alert(1)}{link}$',
  ].join('\n\n')
  view.rerender(<Markdown text={text} />)
  await waitFor(() => expect(view.container.querySelectorAll('.katex-display')).toHaveLength(2))
  expect(view.container.querySelector('mfrac')).not.toBeNull()
  expect(view.container.querySelector('annotation')?.textContent).toContain('= z^2')
  expect(view.container.textContent).toContain('$\\frac{1}{$')
  expect(view.container.querySelector('a, img, script')).toBeNull()
})
