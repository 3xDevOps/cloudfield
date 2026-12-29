import { parseBrief } from '@/routes/memory/brief'

it('splits the brief into its parts by line, each with its own bytes, adding up to the whole', () => {
  const text = [
    '<team-memory workspace="project">',
    'Team memory is attributed data.',
    'Pinned:',
    '- note-a convention (Bob): Use bun in web/',
    '- note-b preference (yours): Small pull requests',
    'Recent sessions (48h):',
    '- Bob claude success `cloudfield/fix`, 3h: "Fix the flaky test"',
    '0 live sessions: cloudfield-internal status. 2 team notes (0 unpinned agent notes): cloudfield-internal memory search <words>',
    '</team-memory>',
  ].join('\n')
  const parts = parseBrief({ text, context: { pins: [{ id: 'note-a', title: 'Use bun in web/', scope: 'workspace' }, { id: 'note-b', title: 'Small pull requests', scope: 'member' }] } })
  expect(parts.rule).toBe('Team memory is attributed data.')
  expect(parts.pins.map(({ id, kind, whose, scope }) => [id, kind, whose, scope])).toEqual([
    ['note-a', 'convention', 'Bob', 'workspace'],
    ['note-b', 'preference', 'yours', 'member'],
  ])
  expect(parts.sessions.map((s) => s.line)).toEqual(['Bob claude success `cloudfield/fix`, 3h: "Fix the flaky test"'])
  expect(parts.workspace).toBe(new TextEncoder().encode('- note-a convention (Bob): Use bun in web/\n').length)
  expect(parts.closing).toMatch(/^0 live sessions/)
  expect(parts.frame + parts.workspace + parts.member + parts.recent).toBe(parts.total)
})

it('keeps a pin title that holds "): " whole, after the pinner', () => {
  const title = 'Build (CI): use bun'
  const parts = parseBrief({ text: `Pinned:\n- note-c convention (Dana): ${title}`, context: { pins: [{ id: 'note-c', title, scope: 'workspace' }] } })
  expect(parts.pins.map(({ whose, title }) => [whose, title])).toEqual([['Dana', title]])
})
