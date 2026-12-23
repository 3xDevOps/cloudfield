import { appendItems, turnRows, type SessionRow, type Turn } from '@/store/session-rows'
import { foldUnwound, rowsWithUnwinds, unwindsOf } from '@/store/session-unwind'
import { item, resetItems, say } from '@/test/acp-stream'

beforeEach(resetItems)

const turn = (n: number, text: string) => [item('turn_start', n), say(n, 'user', text), say(n, 'assistant', `re ${text}`), item('turn_end', n, { stop_reason: 'end_turn' })]
const rowsOf = (turns: Turn[], expanded?: Record<string, boolean>, extra: SessionRow[] = []) => {
  const unwinds = unwindsOf(turns)
  const rows = [...turns.flatMap((held) => rowsWithUnwinds(held, unwinds)), ...extra].sort((a, b) => Date.parse(a.at) - Date.parse(b.at))
  return foldUnwound(rows, expanded)
}
const words = (rows: SessionRow[]) => rows.map((row) => (row.kind === 'user' || row.kind === 'note' ? row.body : row.kind === 'assistant' ? row.text : row.kind === 'unwound' ? `unwound ${row.messages}${row.undoable ? ' undo' : ''}` : row.kind))

describe('an unwound conversation', () => {
  it('folds what the unwind took out behind its row, and shows it below while open', () => {
    const [one, two, three] = [turn(1, 'one'), turn(2, 'two'), turn(3, 'three')]
    const unwind = item('unwind', 3, { unwind: { from: two[0]!.seq, messages: 2 } })
    const turns = appendItems([], [...one, ...two, ...three, unwind])
    expect(words(rowsOf(turns))).toEqual(['one', 're one', 'unwound 2 undo'])
    const open = rowsOf(turns, { [`unwound:${unwind.seq}`]: true })
    expect(words(open)).toEqual(['one', 're one', 'unwound 2 undo', 'two', 're two', 'three', 're three'])
    expect(open.map((row) => row.unwound === true)).toEqual([false, false, false, true, true, true, true])

    const later = appendItems(turns, turn(4, 'four'))
    expect(words(rowsOf(later))).toEqual(['one', 're one', 'unwound 2', 'four', 're four'])
  })

  it('shows everything again after the undo, and the inner unwind of one taken back', () => {
    const [one, two] = [turn(1, 'one'), turn(2, 'two')]
    const inner = item('unwind', 2, { unwind: { from: two[0]!.seq, messages: 1 } })
    const three = turn(3, 'three')
    const outer = item('unwind', 3, { unwind: { from: one[0]!.seq, messages: 2 } })
    let turns = appendItems([], [...one, ...two, inner, ...three, outer])
    expect(words(rowsOf(turns))).toEqual(['unwound 2 undo'])
    turns = appendItems(turns, [item('unwind', 3, { unwind: { from: outer.seq, undo: true } }), ...turn(4, 'four')])
    expect(words(rowsOf(turns))).toEqual(['one', 're one', 'unwound 1', 'three', 're three', 'four', 're four'])
  })

  it('folds what is loaded when the start of what was taken out is not', () => {
    const [one, two] = [turn(1, 'one'), turn(2, 'two')]
    const turns = appendItems([], [...two, item('unwind', 2, { unwind: { from: one[0]!.seq, messages: 2 } })])
    expect(words(rowsOf(turns))).toEqual(['unwound 2 undo'])
  })

  it('keeps notes and undelivered messages of that time in view', () => {
    const [one, two] = [turn(1, 'one'), turn(2, 'two')]
    const unwind = item('unwind', 2, { unwind: { from: two[0]!.seq, messages: 1 } })
    const at = two[2]!.time
    const extra: SessionRow[] = [
      { kind: 'note', id: 'n', at, authorID: 'a', body: 'a note' },
      { kind: 'user', id: 'q', at, body: 'not sent', delivery: 'Not sent' },
      { kind: 'agent-message', id: 'mail', at, messageID: 'm' },
    ]
    expect(words(rowsOf(appendItems([], [...one, ...two, unwind]), undefined, extra))).toEqual(['one', 're one', 'a note', 'not sent', 'unwound 1 undo'])
  })

  it('goes back only to messages after the conversation last began', () => {
    const reset = item('reset', 1)
    expect(unwindsOf(appendItems([], [...turn(1, 'one'), reset, ...turn(2, 'two')])).start).toBeGreaterThanOrEqual(reset.seq)
    const cleared = appendItems([], [...turn(3, '/clear'), ...turn(4, 'four')])
    expect(unwindsOf(cleared).start).toBe(Infinity)
    const again = item('reset', 5)
    expect(unwindsOf(appendItems(cleared, [again])).start).toBe(again.seq)
  })
})

it('offers the undo of an unwind to the first message, and its messages again after it', () => {
  const one = turn(1, 'one')
  const unwind = item('unwind', 1, { unwind: { from: one[0]!.seq, messages: 1 } })
  const reset = item('reset', 1)
  let turns = appendItems([], [...one, unwind, reset])
  expect(unwindsOf(turns)).toMatchObject({ undoable: unwind.seq, start: reset.seq })
  turns = appendItems(turns, [item('unwind', 1, { unwind: { from: unwind.seq, undo: true } })])
  expect(unwindsOf(turns)).toMatchObject({ undoable: undefined, start: 0 })
  expect(words(rowsOf(turns))).toEqual(['one', 're one'])
})

it('stops offering undo when another agent takes over, even before its first message', () => {
  const one = turn(1, 'one')
  const unwind = item('unwind', 1, { unwind: { from: one[0]!.seq, messages: 1 } })
  const change = item('reset', 1, { agent_change: { previous: 'claude', harness: 'codex', carry_context: true } })
  const turns = appendItems([], [...one, unwind, change])
  expect(unwindsOf(turns)).toMatchObject({ undoable: undefined, start: change.seq })
  expect(words(rowsOf(turns))).toContain('unwound 1')
})

it('offers only the message that started a turn', () => {
  const items = [item('turn_start', 1), say(1, 'user', 'start'), say(1, 'user', 'steered')]
  const rows = turnRows({ turn: 1, items, closed: false })
  expect(rows.map((row) => (row.kind === 'user' ? row.seq : undefined))).toEqual([items[1]!.seq, undefined])
})
