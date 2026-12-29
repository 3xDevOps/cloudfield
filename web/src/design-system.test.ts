import { readFileSync, readdirSync } from 'node:fs'
import path from 'node:path'
import { fileURLToPath } from 'node:url'
import { render } from '@testing-library/react'
import { createElement } from 'react'
import { describe, expect, it } from 'vitest'
import { Check } from '@/components/icons'

// A rule's `legacy` list names files that predate it. The test also fails when
// a listed file no longer breaks the rule, so the lists only shrink.

const src = path.dirname(fileURLToPath(import.meta.url))

const sources = readdirSync(src, { recursive: true, encoding: 'utf8' })
  .filter((file) => /\.tsx?$/.test(file) && !/\.test\.tsx?$/.test(file) && !file.startsWith('test/'))
  .map((file) => ({ file: file.split(path.sep).join('/'), text: readFileSync(path.join(src, file), 'utf8') }))

type Rule = {
  name: string
  why: string
  pattern: RegExp
  applies?: (file: string) => boolean
  legacy: string[]
}

const rules: Rule[] = [
  {
    name: 'type scale',
    why: 'Use the steps in index.css (text-ui-xs, text-ui-sm, text-ui, text-prose, text-title, text-page-title, text-eyebrow); no other sizes.',
    pattern: /\btext-(?:xs|sm|base|lg|xl|[2-9]xl)\b|\btext-\[\d+(?:\.\d+)?(?:px|rem|em)\]/,
    legacy: [],
  },
  {
    name: 'token colours',
    why: 'Colour comes from the tokens in index.css, never the Tailwind palette.',
    pattern:
      /\b(?:bg|text|border(?:-[trblxy])?|ring|outline|fill|stroke|from|via|to|divide|decoration|placeholder|caret|shadow)-(?:(?:slate|gray|zinc|neutral|stone|red|orange|amber|yellow|lime|green|emerald|teal|cyan|sky|blue|indigo|violet|purple|fuchsia|pink|rose)-\d{2,3}|black|white)\b|\b(?:bg|text|border|ring|fill|stroke|outline|decoration|from|via|to)-\[(?:#|rgb|hsl|oklch)/,
    legacy: [],
  },
  {
    name: 'sentence case',
    why: 'Labels are sentence case; use SectionLabel for a group heading, never uppercase.',
    pattern: /\buppercase\b/,
    legacy: [],
  },
  {
    name: 'no HeroUI',
    why: 'HeroUI is gone; use the components/ui primitives.',
    pattern: /from\s+['"]@heroui\//,
    legacy: [],
  },
  {
    name: 'icons through components/icons',
    why: 'Import icons from @/components/icons, which sets the stroke; add a name there if one is missing.',
    pattern: /from\s+['"]lucide-react['"]/,
    applies: (file) => file !== 'components/icons.ts',
    legacy: [],
  },
  {
    name: 'one name per icon',
    why: 'These are lucide aliases of icons components/icons exports under their current names.',
    pattern: /\b(?:XIcon|CheckIcon|SearchIcon|ChevronDownIcon|ChevronRightIcon|ChevronUpIcon|AlertTriangle|Loader2|MoreHorizontal|RefreshCwIcon|GitCommit)\b/,
    legacy: [],
  },
  {
    name: 'no bare buttons',
    why: 'Use Button from components/ui so every button shares one look and focus ring.',
    pattern: /<button\b/,
    applies: (file) => !file.startsWith('components/ui/'),
    legacy: [
      'components/dock.tsx',
      'components/run-input-indicator.tsx',
    ],
  },
  {
    name: 'no opacity on rows',
    why: 'A receding row switches its title to text-recede; opacity drops contrast below 4.5:1.',
    pattern: /\bopacity-\d/,
    applies: (file) => file.startsWith('components/shell/') || file.startsWith('routes/board/'),
    legacy: [],
  },
  {
    name: 'retired tokens',
    why: 'These tokens are gone and render nothing: secondary buttons keep their shadow on hover, titles are text-title, swaps blur by --blur-swap, thinking is the Working mark, and the Cursor logo draws in text-text.',
    pattern: /\bshadow-button-hover\b|--title-size\b|\bfont-title\b|--blur-fade\b|\bduration-270\b|\banimate-thinking\b|\bduration-1200\b|\bagent-cursor\b/,
    legacy: [],
  },
  {
    name: 'no group-has or peer-has',
    why: 'These compile to a :has() that is not the subject, which Chromium re-checks on DOM changes far from it; with one, a sidebar hover card restyled thousands of elements on every swap. Mark the target with a peer before it instead.',
    pattern: /\b(?:group|peer)-has-/,
    legacy: [],
  },
  {
    name: 'no glowing dots',
    why: 'A state is a status mark (StatusMark, StateBadge), presence is the avatar ring and unread is UnreadMark; nothing pulses.',
    pattern: /\bstate-pulse\b|\banimate-(?:pulse|ping)\b/,
    legacy: [],
  },
  {
    name: 'token names',
    why: 'These colour names are not tokens and render nothing; use the names in index.css (engineering/design-system/tokens.md).',
    pattern:
      /(?<![\w-])(?:bg|text|border(?:-[trblxy])?|ring|outline|divide|fill|stroke|placeholder)-(?:background|foreground|card|popover|sidebar|primary|secondary|muted-foreground|destructive|input|ring|border|toolbar-hover|field|state-(?:attention|success|warn|waiting|needs-attention|idle))\b/,
    legacy: [],
  },
]

describe('design system source scan', () => {
  for (const rule of rules) {
    it(rule.name, () => {
      const breaking = sources
        .filter(({ file, text }) => (rule.applies?.(file) ?? true) && rule.pattern.test(text))
        .map(({ file }) => file)
      const added = breaking.filter((file) => !rule.legacy.includes(file))
      const fixed = rule.legacy.filter((file) => !breaking.includes(file))
      expect(added, `${rule.why} Fix these files.`).toEqual([])
      expect(fixed, `These files no longer break "${rule.name}": delete them from its legacy list.`).toEqual([])
    })
  }
})

describe('icons', () => {
  it('draws at stroke 1.75 unless the caller asks otherwise', () => {
    const { container } = render(createElement('div', null, createElement(Check), createElement(Check, { strokeWidth: 2 })))
    const [standard, custom] = container.querySelectorAll('svg')
    expect(standard.getAttribute('stroke-width')).toBe('1.75')
    expect(custom.getAttribute('stroke-width')).toBe('2')
  })
})

// WCAG 2.x contrast, read from index.css.
const css = readFileSync(path.join(src, 'index.css'), 'utf8')

function themeBlock(selector: string): string {
  const block = css.match(new RegExp(`^${selector} \\{\\n([\\s\\S]*?)^\\}`, 'm'))?.[1]
  if (!block) throw new Error(`index.css has no "${selector} {" token block`)
  return block
}

function themeColours(selector: string): Record<string, string> {
  return Object.fromEntries([...themeBlock(selector).matchAll(/--([\w-]+):\s*(#[0-9a-f]{6});/gi)].map((m) => [m[1], m[2]]))
}

/** Fills written as a token over transparent, such as `--selection`, with that token and its share. */
function themeMixes(selector: string): Record<string, [token: string, share: number]> {
  return Object.fromEntries(
    [...themeBlock(selector).matchAll(/--([\w-]+):\s*color-mix\(in srgb, var\(--([\w-]+)\) ([\d.]+)%, transparent\);/g)].map((m) => [m[1], [m[2], Number(m[3]) / 100]]),
  )
}

/** `fg` at `alpha` composited over `bg`, as a `color-mix(..., transparent)` fill paints. */
function over(fg: string, bg: string, alpha: number): string {
  const channel = (hex: string, i: number) => parseInt(hex.slice(i, i + 2), 16)
  return `#${[1, 3, 5].map((i) => Math.round(channel(fg, i) * alpha + channel(bg, i) * (1 - alpha)).toString(16).padStart(2, '0')).join('')}`
}

function luminance(hex: string): number {
  const [r, g, b] = [1, 3, 5].map((i) => {
    const c = parseInt(hex.slice(i, i + 2), 16) / 255
    return c <= 0.03928 ? c / 12.92 : ((c + 0.055) / 1.055) ** 2.4
  })
  return 0.2126 * r + 0.7152 * g + 0.0722 * b
}

function contrast(a: string, b: string): number {
  const [hi, lo] = [luminance(a), luminance(b)].sort((x, y) => y - x)
  return (hi + 0.05) / (lo + 0.05)
}

const states = ['state-working', 'state-needs-you', 'state-failed', 'state-done', 'state-paused']
const tones = [...states, 'state-warning']
const agentHues = ['agent-claude', 'agent-pi', 'agent-omp']
const pairs: [fg: string, bg: string, min: number][] = [
  ...['text', 'text-muted'].flatMap((fg) =>
    ['canvas', 'chrome', 'raised', 'soft', 'hover', 'hover-chrome'].map((bg): [string, string, number] => [fg, bg, 4.5]),
  ),
  ['text', 'selection', 4.5],
  ...['chrome', 'hover-chrome'].flatMap((bg): [string, string, number][] => [['text-recede', bg, 4.5], ['text-unread', bg, 4.5]]),
  ['text-muted', 'selection', 4.5],
  ['accent-text', 'canvas', 4.5],
  ['accent-text', 'chrome', 4.5],
  ['on-accent', 'accent-fill', 4.5],
  ['on-accent', 'accent-mark', 4.5],
  ...['canvas', 'chrome', 'raised'].map((bg): [string, string, number] => ['accent-mark', bg, 3]),
  ['on-failed', 'state-failed', 4.5],
  ['on-done', 'state-done', 4.5],
  ...[...tones, 'diff-add', 'diff-del'].map((fg): [string, string, number] => [fg, 'canvas', 4.5]),
  ...['canvas', 'raised', 'soft', 'hover', 'hover-chrome', 'selection'].map((bg): [string, string, number] => ['control-border', bg, 3]),
  ...['canvas', 'chrome', 'raised', 'soft', 'hover', 'hover-chrome', 'selection'].map((bg): [string, string, number] => ['focus-ring', bg, 3]),
  ['icon-faint', 'canvas', 4.5],
  ['icon-faint', 'chrome', 4.5],
  ...agentHues.flatMap((agent) =>
    ['canvas', 'chrome', 'raised', 'soft', 'hover', 'hover-chrome', 'selection'].map((bg): [string, string, number] => [agent, bg, 3]),
  ),
  ...[1, 2, 3, 4, 5, 6, 7, 8].map((n): [string, string, number] => [`series-${n}`, 'canvas', 3]),
  ['series-other', 'canvas', 3],
  ...['syntax-string', 'syntax-constant', 'syntax-function', 'syntax-invalid'].map((fg): [string, string, number] => [fg, 'canvas', 4.5]),
]
const reserved = [...tones, 'accent-fill', 'accent-mark', 'accent-text']

describe.each([
  ['light', ':root'],
  ['dark', '\\.dark'],
])('%s theme contrast', (theme, selector) => {
  const colours = themeColours(selector)
  const mixes = themeMixes(selector)
  // A mixed fill is measured over the surfaces it lies on; a selected row also sits in dialogs, menus and wells.
  const painted = (token: string): string[] => {
    const mix = mixes[token]
    if (!mix) return [colours[token]]
    return (token === 'selection' ? ['chrome', 'canvas', 'soft', 'raised'] : ['chrome', 'canvas']).map((bg) => over(colours[mix[0]], colours[bg], mix[1]))
  }
  it.each(pairs)('%s on %s', (fg, bg, min) => {
    for (const token of [fg, bg]) {
      expect(colours[token] ?? mixes[token], `--${token} is neither a hex colour nor a mix over transparent in ${selector}`).toBeDefined()
    }
    for (const fill of painted(bg)) {
      for (const ink of painted(fg)) expect(contrast(ink, fill)).toBeGreaterThanOrEqual(min)
    }
  })
  it('acts in ink: the action colour is the text colour', () => {
    expect(colours['accent-fill']).toBe(colours.text)
  })
  it.each(agentHues)('%s is no state, warning, accent or primary colour', (agent) => {
    expect(reserved.map((token) => colours[token])).not.toContain(colours[agent])
  })
  it.each([1, 2, 3, 4, 5, 8])('series-%i is not the primary colour', (n) => {
    expect(colours[`series-${n}`]).not.toBe(colours['accent-fill'])
  })
  it.each(['canvas', 'chrome'])('a selected row stands apart from one under the pointer on %s', (bg) => {
    const [token, share] = mixes.selection
    const hover = bg === 'canvas' ? colours.hover : over(colours[mixes['hover-chrome'][0]], colours.chrome, mixes['hover-chrome'][1])
    expect(contrast(over(colours[token], colours[bg], share), hover)).toBeGreaterThanOrEqual(1.05)
  })
  it('text stands apart from muted text, as an on label from an off one', () => {
    expect(contrast(colours.text, colours['text-muted'])).toBeGreaterThanOrEqual(1.7)
  })
  // An on control: its fill against the bar or surface it sits on, a ring that marks it without colour (non-text
  // contrast, 3:1), and hover, which stays weaker than on.
  it.each(['chrome', 'canvas', 'soft', 'raised'])('an on control stands out on %s', (bg) => {
    const ring = Number(css.match(/--shadow-chosen:\s*inset 0 0 0 1px color-mix\(in srgb, var\(--text\) (\d+)%, transparent\);/)?.[1]) / 100
    expect(ring).toBeGreaterThan(0)
    const [token, share] = mixes.chosen
    const on = over(colours[token], colours[bg], share)
    const hover = bg === 'chrome' ? over(colours[mixes['hover-chrome'][0]], colours.chrome, mixes['hover-chrome'][1]) : colours.hover
    expect(contrast(on, colours[bg])).toBeGreaterThanOrEqual(1.5)
    expect(contrast(colours.text, on)).toBeGreaterThanOrEqual(4.5)
    // The muted mark of an agent or a shell inside an on head chip.
    expect(contrast(colours['text-muted'], on)).toBeGreaterThanOrEqual(3)
    expect(contrast(over(colours.text, on, ring), colours[bg])).toBeGreaterThanOrEqual(3)
    expect(contrast(on, hover)).toBeGreaterThanOrEqual(1.2)
  })
  // A chosen stop on a level track sits on the chosen fill over the track's soft well. Its icon is a mark; its name
  // takes its tone's ink only in the dark theme. The stops below it sit on its tone's soft fill.
  it.each(['state-done', 'state-warning'])('a chosen %s stop on its track', (tone) => {
    const [token, share] = mixes.chosen
    expect(contrast(colours[tone], over(colours[token], colours.soft, share))).toBeGreaterThanOrEqual(theme === 'dark' ? 4.5 : 3)
    const soft = Number(themeBlock(selector).match(/--tone-soft:\s*([\d.]+)%;/)?.[1]) / 100
    expect(soft).toBeGreaterThan(0)
    expect(contrast(colours['text-muted'], over(colours[tone], colours.soft, soft))).toBeGreaterThanOrEqual(4.5)
  })
  it('an unread sidebar title stands apart from a receding one', () => {
    expect(contrast(colours['text-unread'], colours['text-recede'])).toBeGreaterThanOrEqual(2)
  })
  it.each(
    [...tones.map((tone) => [tone, tone]), ['accent-text', 'accent-mark']].flatMap(([fg, fill]) =>
      ['canvas', 'chrome', 'soft'].map((bg) => [fg, fill, bg]),
    ),
  )('%s on the soft %s fill over %s', (fg, fill, bg) => {
    const soft = Number(themeBlock(selector).match(/--tone-soft:\s*(\d+)%;/)?.[1]) / 100
    expect(soft).toBeGreaterThan(0)
    expect(contrast(colours[fg], over(colours[fill], colours[bg], soft))).toBeGreaterThanOrEqual(4.5)
  })
  it('sticky note text and name on the note', () => {
    const fill = Number(css.match(/\.sticky-note \{[^}]*var\(--accent-mark\) (\d+)%, var\(--canvas\)/)?.[1]) / 100
    const name = Number(css.match(/\.sticky-note__header \{[^}]*var\(--accent-mark\) (\d+)%, var\(--text\)/)?.[1]) / 100
    expect(fill * name).toBeGreaterThan(0)
    const note = over(colours['accent-mark'], colours.canvas, fill)
    expect(contrast(colours.text, note)).toBeGreaterThanOrEqual(4.5)
    expect(contrast(over(colours['accent-mark'], colours.text, name), note)).toBeGreaterThanOrEqual(4.5)
  })
  const share = (token: string) => Number(themeBlock(selector).match(new RegExp(`--${token}:\\s*(\\d+)%;`))?.[1]) / 100
  // Of all the shades internal/attribution/assign.go can draw, the one whose name reads worst on each theme.
  it.each(['canvas', 'raised'])('a mention in the faintest member colour the server draws, on its own wash over %s', (bg) => {
    const ink = Number(sources.find((source) => source.file === 'lib/member-name.ts')?.text.match(/color-mix\(in srgb, \$\{color\} (\d+)%, var\(--text\)\)/)?.[1]) / 100
    const name = over(theme === 'dark' ? '#dc5463' : '#717fff', colours.text, ink)
    expect(contrast(name, over(name, colours[bg], share('tone-soft')))).toBeGreaterThanOrEqual(4.5)
  })
  it.each(['canvas', 'chrome', 'raised', 'soft'])('a focused field ring on %s', (bg) => {
    expect(css).toMatch(/--shadow-field-focus:[^;]*var\(--text\) var\(--field-focus-ring\)/)
    expect(contrast(over(colours.text, colours[bg], share('field-focus-ring')), colours[bg])).toBeGreaterThanOrEqual(3)
  })
  it.each(['canvas', 'chrome', 'raised', 'soft'])('the unfilled slider track on %s', (bg) => {
    expect(css).toMatch(/--track:[^;]*var\(--text\) var\(--slider-track\)/)
    expect(contrast(over(colours.text, colours[bg], share('slider-track')), colours[bg])).toBeGreaterThanOrEqual(3)
  })
  it.each(['canvas', 'chrome', 'raised', 'soft', 'hover', 'hover-chrome', 'selection', 'state-working-soft'])('the dimmest working tile, over its slot, on %s', (bg) => {
    const track = Number(readFileSync(path.join(src, 'motion.css'), 'utf8').match(/--opacity-track:\s*([\d.]+);/)?.[1])
    const tile = 1 - (1 - share('mark-tile-dim')) * (1 - track)
    const fills = bg === 'state-working-soft' ? ['canvas', 'chrome'].map((under) => over(colours['state-working'], colours[under], share('tone-soft'))) : painted(bg)
    for (const fill of fills) expect(contrast(over(colours['state-working'], fill, tile), fill)).toBeGreaterThanOrEqual(3)
  })
  it.each(['text-muted', 'state-failed'])('%s on a neutral Trace span over chrome', (fg) => {
    const trace = sources.find((source) => source.file === 'routes/run/trace-row.tsx')?.text ?? ''
    const fills = [...trace.matchAll(/\bbg-text\/(?:\(--([\w-]+)\)|(\d+))/g)].map(([, token, n]) => (token ? share(token) : Number(n) / 100))
    expect(fills.length).toBeGreaterThan(0)
    for (const fill of fills) expect(contrast(colours[fg], over(colours.text, colours.chrome, fill))).toBeGreaterThanOrEqual(4.5)
  })
  it.each([...states, 'accent-text', 'text-muted'])('text on a %s lane bar', (fill) => {
    const tint = Number(themeBlock(selector).match(/--lane-tint:\s*(\d+)%;/)?.[1]) / 100
    expect(tint).toBeGreaterThan(0)
    expect(contrast(colours.text, over(colours[fill], colours.canvas, tint))).toBeGreaterThanOrEqual(4.5)
  })
  it.each(['control-light', 'state-failed'])('text over the %s control light', (fill) => {
    expect(css).toMatch(/\.control-light-colour > div \{[^}]*currentColor var\(--tone-soft\)/)
    for (const bg of ['chrome', 'canvas']) expect(contrast(colours.text, over(colours[fill], colours[bg], share('tone-soft')))).toBeGreaterThanOrEqual(4.5)
  })
})

describe('style sheets', () => {
  it('anchor every :has() to an element, so no DOM change restyles the whole page', () => {
    const sheets = ['index.css', 'motion.css', 'stream-field.css'].map((file) => readFileSync(path.join(src, file), 'utf8')).join('\n')
    expect(sheets.match(/(?:^|[\s,{}>+~(*])\:has\(/gm) ?? []).toEqual([])
  })

  it.each(['selection', 'chosen'])('give the %s fill an edge in forced colors, which paint over every fill', (fill) => {
    const rule = css.match(new RegExp(`@utility bg-${fill} \\{([\\s\\S]*?)\\n\\}`))?.[1] ?? ''
    expect(rule).toContain('@media (forced-colors: active)')
    expect(rule).toContain('outline: 1px solid Highlight')
  })
  it('let the focus ring of a pressed toggle win over its forced-colors edge', () => {
    expect(css.match(/@utility bg-chosen \{([\s\S]*?)\n\}/)?.[1]).toMatch(/&:not\(:focus-visible:where\(\[data-tabbing\] \*\)\) \{\s*outline: 1px solid Highlight/)
  })
})

describe('primitive colour utilities', () => {
  const defined = new Set([...css.matchAll(/^\s*--((?:color|text-color|background-color|text)-[\w-]+):/gm)].map((m) => m[1]))
  const utilities = new Set([...css.matchAll(/^@utility ([\w-]+)/gm)].map((m) => m[1]))
  const builtIn = new Set(['transparent', 'current', 'inherit', 'white', 'black', 'left', 'center', 'right', 'ellipsis', 'linear-to-r'])
  const primitives = sources.filter(({ file }) => file.startsWith('components/ui/')).map(({ file, text }) => [file, text])
  it.each(primitives)('%s names only defined tokens', (_, text) => {
    const missing = [...text.matchAll(/(?<![\w/-])(text|bg)-([a-z][\w-]*)/g)]
      .filter(([match, prop, name]) => {
        if (utilities.has(match) || builtIn.has(name) || defined.has(`color-${name}`)) return false
        return prop === 'bg' ? !defined.has(`background-color-${name}`) : !defined.has(`text-color-${name}`) && !defined.has(`text-${name}`)
      })
      .map(([match]) => match)
    expect(missing, 'Tailwind generates no class for these; add the token to index.css').toEqual([])
  })
})

// An animation that never stops runs on every frame of every working session.
// Chromium runs transform and opacity on the compositor; anything else, such as
// a tweened custom property, a background position, or on an <svg> even the
// scale, translate and rotate properties, restyles and repaints on the main
// thread for as long as the agent works.
describe('endless animations', () => {
  const sheets = ['index.css', 'motion.css', 'stream-field.css'].map((file) => readFileSync(path.join(src, file), 'utf8')).join('\n')
  const keyframes = new Map(
    [...sheets.matchAll(/@keyframes ([\w-]+)\s*\{((?:[^{}]*\{[^{}]*\})*[^{}]*)\}/g)].map((m) => [m[1], m[2]]),
  )
  const endless = [...new Set([...sheets.matchAll(/(?:animation|--animate-[\w-]+):\s*([\w-]+)[^;]*\binfinite\b/g)].map((m) => m[1]))]
    .filter((name) => keyframes.has(name))

  it('clips the shimmer band, whose translated box would otherwise widen a scroller', () => {
    expect(sheets.match(/\.live-shimmer \{[^}]*\}/)?.[0]).toContain('overflow: clip')
  })

  it('finds the live shimmer and the status marks among them', () => {
    expect(endless).toEqual(expect.arrayContaining(['live-shimmer-band', 'live-shimmer-copy', 'trace-live', 'mark-slide', 'mark-nudge', 'mark-nod']))
  })

  it.each(endless)('%s animates only what the compositor runs', (name) => {
    const properties = new Set([...keyframes.get(name)!.matchAll(/([\w-]+)\s*:/g)].map((m) => m[1]))
    // A keyframe's own easing animates nothing.
    expect([...properties].filter((p) => p !== 'opacity' && p !== 'transform' && p !== 'animation-timing-function')).toEqual([])
  })
})
