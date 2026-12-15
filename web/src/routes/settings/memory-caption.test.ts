import { memoryCaption, memoryDate } from '@/routes/settings/memory-caption'
import { memoryEntry } from '@/test/memory-fake'

const now = new Date('2026-12-14T15:10:00Z')
const said = '2026-12-04T10:00:00Z'

describe('memoryCaption', () => {
  it('writes the caption for each writer, source, reason, until and use count', () => {
    const caption = (over: Parameters<typeof memoryEntry>[0]) => memoryCaption(memoryEntry({ said_at: said, ...over }), now)
    expect(caption({ path: 'procedures/a.md', reason: 'CI is flaky', reason_by: 'person', until_at: '2026-12-21T00:00:00Z', use_count: 12 }))
      .toBe('You said this on 4 Dec in the Assistant · because CI is flaky · until 21 Dec · used 12 times')
    expect(caption({ path: 'procedures/a.md', source_kind: 'settings', use_count: 1 })).toBe('You wrote this on 4 Dec in Settings · used once')
    expect(caption({ path: 'context/a.md', written_by: 'assistant', reason: 'it came up twice', reason_by: 'assistant' }))
      .toBe("Your Assistant wrote this on 4 Dec in the Assistant, from your words · because it came up twice (the Assistant's summary) · not used")
    expect(caption({ path: 'context/a.md', written_by: 'assistant', source_kind: 'session', source_title: 'Map the repository' }))
      .toBe('Your Assistant wrote this on 4 Dec from the session Map the repository · not used')
    expect(caption({ path: 'context/a.md', written_by: 'assistant', confirmed: false, source_kind: 'session', source_title: 'Map the repository', use_count: 2 }))
      .toBe('Your Assistant noticed this on 4 Dec from the session Map the repository · inferred · used 2 times')
    expect(caption({ path: 'decisions/a.md', written_by: 'server', trust: 'server', source_kind: 'question' }))
      .toBe("Recorded by the server on 4 Dec from your answer to a session's question · not used")
    expect(caption({ path: 'decisions/a.md', written_by: 'server', trust: 'server', source_kind: 'card' })).toBe('Recorded by the server on 4 Dec from an approval card · not used')
    expect(caption({ path: 'decisions/a.md', written_by: 'server', trust: 'server', source_kind: 'grant' })).toBe('Recorded by the server on 4 Dec from a grant · not used')
    expect(caption({ path: 'rules/a.md', source_kind: 'setup' })).toBe('You answered this on 4 Dec on the setup screen · not used')
    expect(caption({ path: 'context/a.md', source_kind: 'import', trust: 'outside' })).toBe('Imported on 4 Dec · not used')
    expect(caption({ path: 'context/a.md', written_by: 'assistant', confirmed: false, state: 'quarantined', trust: 'outside', source_kind: 'session', source_title: 'a pull request comment on #421' }))
      .toBe('Your Assistant wrote this on 4 Dec after reading text from outside your team (a pull request comment on #421) · not used')
    expect(caption({ path: 'context/a.md', written_by: 'assistant', trust: 'team', source_kind: 'session', kept_at: '2026-12-14T10:00:00Z' }))
      .toBe('Your Assistant wrote this on 4 Dec after reading text from your team · not used · kept by you on 14 Dec')
    expect(caption({ path: 'promises/a.md', until_event: 'session_merged:run-1', until_title: 'the session Fix checkout merges' }))
      .toBe('You said this on 4 Dec in the Assistant · until the session Fix checkout merges · not used')
  })

  it('dates today with the time and another year with the year', () => {
    expect(memoryDate('2026-12-14T09:41:00', now)).toBe('today 09:41')
    expect(memoryDate('2025-12-14T09:41:00Z', now)).toBe('14 Dec 2025')
  })
})
