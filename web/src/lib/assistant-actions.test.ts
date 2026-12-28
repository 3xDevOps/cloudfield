import { actionSummary, cloudfieldTool, assistantView, isKnownAction, launchLine, readNoun, readSummary, target, toolMethod, type ActionNames, type AssistantAction } from '@/lib/assistant-actions'
import { todaysToolRows } from '@/lib/assistant-tools/today.test-fixture'
import type { AssistantActionRecord } from '@/lib/assistant-types'
import type { SessionToolCall } from '@/lib/session-types'
import { stateLine } from '@/components/assistant/action-card'
import type { SessionRow } from '@/store/session-rows'
import { stepsBlock, type WorkItem } from '@/store/session-steps'

const at = '2026-10-26T10:00:00Z'

function block(...entries: Partial<WorkItem>[]): SessionRow {
  return blockOf('b1', ...entries)
}

function blockOf(id: string, ...entries: Partial<WorkItem>[]): SessionRow {
  return stepsBlock(id, entries.map((entry, i) => {
    const full: WorkItem = { id: `1:t${i}`, tool: 'other', label: '', status: 'done', at, ...entry }
    return { kind: 'tool' as const, id: full.id, at, entry: full }
  }), at)
}

describe('cloudfieldTool', () => {
  it.each([
    ['mcp__cloudfield__cloudfield_launch_session', 'cloudfield_launch_session'],
    ['cloudfield.cloudfield_pr_merge', 'cloudfield_pr_merge'],
    ['cloudfield_get_session', 'cloudfield_get_session'],
    ['mcp__cloudfield__cloudfield_message_run', 'cloudfield_message_session'],
    ['cloudfield_list_runs', 'cloudfield_list_sessions'],
    ['cloudfield_child_start', 'cloudfield_subsession_start'],
    ['mcp__tracker__get', undefined],
    ['Bash', undefined],
  ])('reads %s as %s', (name, tool) => expect(cloudfieldTool(name)).toBe(tool))
})

describe('assistantView', () => {
  it("prefers the server's action record, matched by method and run, over the tool call's status", () => {
    const stop = { id: '1:t0', name: 'mcp__cloudfield__cloudfield_stop_session', status: 'failed' as const, input: { run_id: 'r1' }, result: 'run.kill was not approved: the turn or session ended before the member answered' }
    const message = { id: '1:t1', name: 'mcp__cloudfield__cloudfield_message_session', status: 'running' as const, input: { run_id: 'r2' } }
    const waiting = [{ id: 'c', method: 'run.inject', summary: '', params: {}, created_at: at, expires_at: at }]
    expect(assistantView([block(stop, message)], waiting).actions.map((a) => [a.state, a.approval])).toEqual([['withdrawn', undefined], ['approval', undefined]])

    const notice = (seq: number, action: AssistantActionRecord): SessionRow => ({ kind: 'event', id: `ev:${seq}`, at, text: action.summary })
    const record = (over: Partial<AssistantActionRecord>): AssistantActionRecord => ({ id: 'a1', method: 'run.inject', summary: 'Message', target: {}, outcome: 'approved', created_at: at, ...over })
    const records = new Map([
      ['ev:7', record({ id: 'a0', method: 'run.kill', summary: 'Withdrawn: stop', outcome: 'withdrawn', error: 'the turn or session ended before the member answered', target: { run_id: 'r1' } })],
      ['ev:8', record({ id: 'a9', summary: 'Approved: message r9', approval: 'card', target: { run_id: 'r9' } })],
      ['ev:9', record({ summary: 'Auto-approved: message r2', outcome: 'auto_approved', approval: 'auto', target: { run_id: 'r2' } })],
      ['ev:10', record({ summary: 'Done: message r2', outcome: 'succeeded', approval: 'auto', target: { run_id: 'r2' } })],
    ])
    const view = assistantView([block(stop, message), ...[...records].map(([id, r]) => notice(Number(id.slice(3)), r))], waiting, { records, calls: new Map() })
    expect(view.actions.map((a) => [a.state, a.approval, a.error])).toEqual([
      ['withdrawn', undefined, 'the turn or session ended before the member answered'],
      ['done', 'auto-approved', undefined],
    ])
    expect(view.rows.map((row) => row.id)).toEqual(['ev:8'])
  })

  it('keeps the approval rule that passed a call once the call is done', () => {
    const message = { id: '1:t1', name: 'mcp__cloudfield__cloudfield_message_session', status: 'done' as const, input: { run_id: 'r2' } }
    const notice = (seq: number, action: AssistantActionRecord): SessionRow => ({ kind: 'event', id: `ev:${seq}`, at, text: action.summary })
    const record = (over: Partial<AssistantActionRecord>): AssistantActionRecord => ({ id: 'a1', method: 'run.inject', summary: 'Message', target: { run_id: 'r2' }, outcome: 'auto_approved', approval: 'rule', rule_id: 'rule-7k2m', created_at: at, ...over })
    const records = new Map([['ev:9', record({})], ['ev:10', record({ outcome: 'succeeded' })]])
    const view = assistantView([block(message), ...[...records].map(([id, r]) => notice(Number(id.slice(3)), r))], [], { records, calls: new Map() })
    expect(view.actions.map((a) => [a.state, a.approval])).toEqual([['done', 'rule rule-7k2m']])
    expect(stateLine(view.actions[0]!, false)).toBe('Done / approved by your rule rule-7k2m')
  })

  it('gives the record of an acknowledged kill to that call, not to the refused one before it', () => {
    const refused = { id: '1:t0', name: 'cloudfield_stop_session', status: 'failed' as const, input: { run_id: 'r1' }, result: 'killing session r1 ends it for good: a live session normally ends abandoned; tell the user, and retry with acknowledge true only if they want it killed, not parked' }
    const retry = { id: '1:t1', name: 'cloudfield_stop_session', status: 'done' as const, input: { run_id: 'r1', acknowledge: true } }
    const notice = (seq: number, action: AssistantActionRecord): SessionRow => ({ kind: 'event', id: `ev:${seq}`, at, text: action.summary })
    const record = (over: Partial<AssistantActionRecord>): AssistantActionRecord => ({ id: 'a1', method: 'run.kill', summary: 'Kill r1', target: { run_id: 'r1' }, outcome: 'approved', approval: 'card', created_at: at, ...over })
    const records = new Map([['ev:9', record({})], ['ev:10', record({ outcome: 'succeeded' })]])
    const view = assistantView([block(refused, retry), ...[...records].map(([id, r]) => notice(Number(id.slice(3)), r))], [], { records, calls: new Map() })
    expect(view.actions.map((a) => [a.state, a.approval])).toEqual([['failed', undefined], ['done', 'approved']])
    expect(view.actions[0]!.error).toContain('retry with acknowledge true')

    // With close warnings the result is the refusal, then the warnings as JSON.
    const warned = { ...refused, result: 'killing session r1 ends it for good: a live session normally ends abandoned; killing session r1 has warnings (pull_request), listed under untrusted.warnings; show them to the user, then retry with acknowledge true to kill it anyway\n{"untrusted":{"warnings":[{"kind":"pull_request","detail":"open"}]}}' }
    const withWarnings = assistantView([block(warned, retry), ...[...records].map(([id, r]) => notice(Number(id.slice(3)), r))], [], { records, calls: new Map() })
    expect(withWarnings.actions.map((a) => [a.state, a.approval])).toEqual([['failed', undefined], ['done', 'approved']])
    // The refused card keeps the refusal's own words, which come before the warnings.
    expect(withWarnings.actions[0]!.error).toBe(warned.result)
    // A refusal whose warnings were too many for its frame arrives with no result at all.
    const dropped = { id: '1:t0', name: 'cloudfield_stop_session', status: 'failed' as const, input: { run_id: 'r1' } }
    expect(assistantView([block(dropped, retry), ...[...records].map(([id, r]) => notice(Number(id.slice(3)), r))], [], { records, calls: new Map() }).actions.map((a) => [a.state, a.approval])).toEqual([['failed', undefined], ['done', 'approved']])
    // With the input dropped too, nothing says the call was unacknowledged: an acknowledged kill that failed keeps its record.
    const blank = { id: '1:t0', name: 'cloudfield_stop_session', status: 'failed' as const, input: {} }
    const failedKill = new Map([['ev:9', record({ outcome: 'failed', error: 'refused' })]])
    expect(assistantView([block(blank), notice(9, failedKill.get('ev:9')!)], [], { records: failedKill, calls: new Map() }).actions.map((a) => [a.state, a.approval])).toEqual([['failed', 'approved']])
    // Before an acknowledged retry in the same block, that call names no session and the retry does: the record is the retry's.
    expect(assistantView([block(blank, retry), ...[...records].map(([id, r]) => notice(Number(id.slice(3)), r))], [], { records, calls: new Map() }).actions.map((a) => [a.state, a.approval])).toEqual([['failed', undefined], ['done', 'approved']])
    // Any other tool keeps the old order: the oldest open call of the block takes the record, whatever its input names.
    const cutMessage = { id: '1:t0', name: 'cloudfield_message_session', status: 'failed' as const, input: {} }
    const namedMessage = { id: '1:t1', name: 'cloudfield_message_session', status: 'failed' as const, input: { run_id: 'r1' } }
    const firstDeclined = new Map([['ev:9', record({ method: 'run.inject', outcome: 'declined', approval: undefined })]])
    expect(assistantView([block(cutMessage, namedMessage), notice(9, firstDeclined.get('ev:9')!)], [], { records: firstDeclined, calls: new Map() }).actions.map((a) => a.state)).toEqual(['declined', 'failed'])
    // An acknowledged close refused over the session's boot error never ran: a later close that did owns the record.
    const bootRefused = { id: '1:t0', name: 'cloudfield_stop_session', status: 'failed' as const, input: { run_id: 'r1', outcome: 'abandoned', acknowledge: true },
      result: 'closing session r1 over its boot error gives up what that error says is lost, which only a person can choose, so nothing was closed, and acknowledge true is refused the same way. Show the user the boot error in full, the boot_error of its cleanup_pending warning under untrusted.warnings; a person who may close it, such as its owner or an admin, closes it over that error with Close session… on the session in the Cloudfield dashboard, or with cloudfield close r1 --outcome abandoned --force\n{"untrusted":{"warnings":[{"kind":"cleanup_pending","detail":"not captured","boot_error":"work in the VM was not captured: no boot"}]}}' }
    const closedLater = { id: '1:t1', name: 'cloudfield_stop_session', status: 'done' as const, input: { run_id: 'r1', outcome: 'abandoned', acknowledge: true } }
    const closeRecords = new Map([['ev:9', record({ method: 'run.close', summary: 'Close r1' })], ['ev:10', record({ method: 'run.close', summary: 'Close r1', outcome: 'succeeded' })]])
    expect(assistantView([block(bootRefused, closedLater), ...[...closeRecords].map(([id, r]) => notice(Number(id.slice(3)), r))], [], { records: closeRecords, calls: new Map() }).actions.map((a) => [a.state, a.approval])).toEqual([['failed', undefined], ['done', 'approved']])
    // A close whose capture boot failed after it closed the session ran: its card keeps the approval, also as Codex's error.
    const closedButBoot = { ...bootRefused, result: 'session r1 was closed as abandoned, but booting its stopped VM to commit its work failed. Show the user the boot error in full; closing over it gives that work up, which only a person can choose: a person who may close it, such as its owner or an admin, closes it over that error with Close session… on the session in the Cloudfield dashboard, or with cloudfield close r1 --outcome abandoned --force. The boot error: work in the VM was not captured: no boot' }
    const failedClose = new Map([['ev:9', record({ method: 'run.close', summary: 'Close r1' })], ['ev:10', record({ method: 'run.close', summary: 'Close r1', outcome: 'failed', error: 'scheduler: capture evidence: no boot' })]])
    const failedNotices = [...failedClose].map(([id, r]) => notice(Number(id.slice(3)), r))
    expect(assistantView([block(closedButBoot), ...failedNotices], [], { records: failedClose, calls: new Map() }).actions.map((a) => [a.state, a.approval])).toEqual([['failed', 'approved']])
    const closedButBootCodex: SessionToolCall = { id: '1:t0', title: 'mcp.cloudfield.cloudfield_stop_session', status: 'failed', raw_input: { server: 'cloudfield', tool: 'cloudfield_stop_session', arguments: closedButBoot.input }, raw_output: { result: null, error: { message: closedButBoot.result } } }
    expect(assistantView([block({ id: '1:t0', name: 'execute', status: 'failed' }), ...failedNotices], [], { records: failedClose, calls: new Map([['1:t0', closedButBootCodex]]) }).actions.map((a) => [a.state, a.approval])).toEqual([['failed', 'approved']])
    // A close with an outcome can run unacknowledged, so one declined with no result keeps its record.
    const closed = { ...dropped, input: { run_id: 'r1', outcome: 'merged' } }
    const declinedClose = new Map([['ev:9', record({ method: 'run.close', outcome: 'declined', approval: undefined })]])
    expect(assistantView([block(closed), notice(9, declinedClose.get('ev:9')!)], [], { records: declinedClose, calls: new Map() }).actions.map((a) => a.state)).toEqual(['declined'])
    // A refusal for warnings that could not be read is one too.
    const unread = { ...refused, result: 'killing session r1 ends it for good: a live session normally ends abandoned; its close warnings could not be read, so nothing was ended: store busy' }
    expect(assistantView([block(unread, retry), ...[...records].map(([id, r]) => notice(Number(id.slice(3)), r))], [], { records, calls: new Map() }).actions.map((a) => [a.state, a.approval])).toEqual([['failed', undefined], ['done', 'approved']])

    // Codex wraps the same text in its MCP result, and a failure of two lines that are not a line and JSON stays as it is.
    const codex: SessionToolCall = { id: '1:t0', title: 'mcp.cloudfield.cloudfield_stop_session', status: 'failed', raw_input: { server: 'cloudfield', tool: 'cloudfield_stop_session', arguments: { run_id: 'r1' } }, raw_output: { result: { content: [{ type: 'text', text: warned.result }] } } }
    const viaCodex = assistantView([block({ id: '1:t0', name: 'execute', status: 'failed' })], [], { records: new Map(), calls: new Map([['1:t0', codex]]) })
    expect(viaCodex.actions[0]!.error).toBe(warned.result)
    // Codex can also report the refusal as its error; the acknowledged retry still owns the record.
    const asError: SessionToolCall = { ...codex, raw_output: { result: null, error: { message: refused.result } } }
    const again: SessionToolCall = { ...codex, id: '1:t1', status: 'completed', raw_input: { server: 'cloudfield', tool: 'cloudfield_stop_session', arguments: { run_id: 'r1', acknowledge: true } }, raw_output: { result: { content: [{ type: 'text', text: '{}' }] }, error: null } }
    const both = assistantView([block({ id: '1:t0', name: 'execute', status: 'failed' }, { id: '1:t1', name: 'execute', status: 'done' }), ...[...records].map(([id, r]) => notice(Number(id.slice(3)), r))], [],
      { records, calls: new Map([['1:t0', asError], ['1:t1', again]]) })
    expect(both.actions.map((a) => [a.state, a.approval])).toEqual([['failed', undefined], ['done', 'approved']])
    // So is one Codex reports refused over the boot error as its error.
    const bootAsError: SessionToolCall = { ...codex, raw_input: { server: 'cloudfield', tool: 'cloudfield_stop_session', arguments: bootRefused.input }, raw_output: { result: null, error: { message: bootRefused.result } } }
    const closedAgain: SessionToolCall = { ...again, raw_input: { server: 'cloudfield', tool: 'cloudfield_stop_session', arguments: closedLater.input } }
    expect(assistantView([block({ id: '1:t0', name: 'execute', status: 'failed' }, { id: '1:t1', name: 'execute', status: 'done' }), ...[...closeRecords].map(([id, r]) => notice(Number(id.slice(3)), r))], [],
      { records: closeRecords, calls: new Map([['1:t0', bootAsError], ['1:t1', closedAgain]]) }).actions.map((a) => [a.state, a.approval])).toEqual([['failed', undefined], ['done', 'approved']])
    const twoLines = { ...refused, result: 'command failed\n[exit status 1]' }
    expect(assistantView([block(twoLines)], []).actions[0]!.error).toBe('command failed\n[exit status 1]')

    // A kill an older server ran with no refusal and the member declined keeps its record, and so does another tool's failure.
    const declined = { ...refused, result: 'run.kill was not approved: the member declined this action' }
    const old = new Map([['ev:9', record({ outcome: 'declined', approval: undefined })]])
    expect(assistantView([block(declined), notice(9, old.get('ev:9')!)], [], { records: old, calls: new Map() }).actions.map((a) => a.state)).toEqual(['declined'])
    const merge = { id: '1:t0', name: 'cloudfield_pr_merge', status: 'failed' as const, input: { run_id: 'r1' }, result: 'Required status check "retry with acknowledge true" is failing' }
    const merged = new Map([['ev:9', record({ method: 'run.pr.merge', outcome: 'failed', error: 'refused' })]])
    expect(assistantView([block(merge), notice(9, merged.get('ev:9')!)], [], { records: merged, calls: new Map() }).actions.map((a) => [a.state, a.approval])).toEqual([['failed', 'approved']])
  })

  it('keeps a block that holds no Cloudfield call as it was, and drops one that held only calls', () => {
    const plain = block({ name: 'Bash', tool: 'execute' })
    expect(assistantView([plain], []).rows).toEqual([plain])
    const view = assistantView([{ kind: 'user', id: 'u1', at, body: 'go' }, block({ name: 'cloudfield_get_session' })], [])
    expect(view.rows.map((row) => row.id)).toEqual(['u1'])
    expect([...view.groups.keys()]).toEqual(['u1'])
    expect(view.actions).toEqual([])
  })

  it('names a read tool added later from its own name', () => {
    const reads = [{ tool: 'cloudfield_list_tickets', state: 'done' }, { tool: 'cloudfield_list_tickets', state: 'running' }] as AssistantAction[]
    expect(readSummary(reads)).toBe('Reading 2 tickets')
  })

  it('keeps each card where its call ran in the block', () => {
    const read: WorkItem = { id: '1:r', tool: 'other', label: '', status: 'done', at, name: 'cloudfield_get_session' }
    const bash: WorkItem = { id: '1:x', tool: 'execute', label: 'Ran npm test', status: 'done', at, name: 'Bash' }
    const b = stepsBlock('b1', [
      { kind: 'tool', id: read.id, at, entry: read },
      { kind: 'thought', id: 't1', at, text: 'It is stuck on CI.', streaming: false },
      { kind: 'tool', id: bash.id, at, entry: bash },
    ], at)
    const view = assistantView([{ kind: 'user', id: 'u1', at, body: 'why?' }, b], [])
    expect(view.rows.map((row) => row.id)).toEqual(['u1', 'b1:1:r'])
    expect(view.groups.get('u1')?.map((g) => g.id)).toEqual(['reads:1:r'])
  })

  it("gives an older server's approval note only to the call its words name", () => {
    const message = (id: string, run: string): Partial<WorkItem> => ({ id, name: 'cloudfield_message_session', status: 'running', input: { run_id: run } })
    const note = (seq: number, title: string): SessionRow => ({ kind: 'event', id: `ev:${seq}`, at, text: title, detail: 'run.inject passed after you approved its card.' })
    const waiting = [{ id: 'c', method: 'run.inject', summary: '', params: {}, created_at: at, expires_at: at }]
    const view = assistantView([block(message('1:a', 'run-a'), message('1:b', 'run-b')), note(1, 'Approved: Message a session'), note(2, 'Approved: Message session run-a')], waiting)
    expect(view.actions.map((a) => [a.input.run_id, a.state, a.approval])).toEqual([['run-a', 'running', 'approved'], ['run-b', 'approval', undefined]])
    expect(view.rows.map((row) => row.id)).toEqual(['ev:1'])
  })

  describe('action records', () => {
    const record = (over: Partial<AssistantActionRecord>): AssistantActionRecord => ({ id: 'a1', method: 'run.inject', summary: 'Message', target: {}, outcome: 'approved', approval: 'card', created_at: at, ...over })
    const notices = (from: number, ...list: AssistantActionRecord[]) => {
      const records = new Map(list.map((r, i) => [`ev:${from + i}`, r]))
      const rows = [...records].map(([id, r]): SessionRow => ({ kind: 'event', id, at, text: r.summary }))
      return { records, rows }
    }

    it.each(['run.room.post', 'run.input.respond'])('folds an answer recorded as %s into its cloudfield_answer card', (method) => {
      const answer = { id: '1:t0', name: 'cloudfield_answer', status: 'running' as const, input: { run_id: 'r1', answer_id: 'q1', answer: 'use main' } }
      const waiting = [{ id: 'c', method, summary: '', params: {}, created_at: at, expires_at: at }]
      expect(assistantView([block(answer)], waiting).actions.map((a) => a.state)).toEqual(['approval'])
      const { records, rows } = notices(1, record({ method, summary: 'Answered', target: { run_id: 'r1' }, outcome: 'succeeded' }))
      const view = assistantView([block({ ...answer, status: 'done' }), ...rows], [], { records, calls: new Map() })
      expect(view.actions.map((a) => [a.state, a.approval, a.target?.id])).toEqual([['done', 'approved', 'r1']])
      expect(view.rows).toEqual([])
    })

    it("matches a watch call naming a search result's run: id to its record", () => {
      const watch = (id: string, run: string): Partial<WorkItem> => ({ id, name: 'cloudfield_watch', status: 'done', input: { run_id: run } })
      const { records, rows } = notices(1,
        record({ id: 'a1', method: 'watch.create', target: { watch: { kind: 'run', run_id: 'r2' } }, outcome: 'failed', approval: undefined, error: 'session r2 not found' }),
        record({ id: 'a2', method: 'watch.create', target: { watch: { kind: 'run', run_id: 'r1' } }, outcome: 'succeeded', approval: undefined }),
      )
      const view = assistantView([block(watch('1:t0', 'run:r1'), watch('1:t1', 'run:r2')), ...rows], [], { records, calls: new Map() })
      expect(view.actions.map((a) => [a.id, a.state, a.error])).toEqual([['1:t0', 'done', undefined], ['1:t1', 'failed', 'session r2 not found']])
      expect(view.rows).toEqual([])
    })

    it('gives parallel watch calls the records of their own targets', () => {
      const watch = (id: string, input: Record<string, unknown>, status: WorkItem['status'], result?: string): Partial<WorkItem> => ({ id, name: 'cloudfield_watch', status, input, result })
      const { records, rows } = notices(1,
        record({ id: 'a1', method: 'watch.create', target: { watch: { kind: 'pr', repo: 'Acme/API', number: 7 } }, outcome: 'failed', approval: undefined, error: 'pull request not found' }),
        record({ id: 'a2', method: 'watch.create', target: { watch: { kind: 'run', run_id: 'r1' } }, outcome: 'succeeded', approval: undefined }),
        record({ id: 'a3', method: 'watch.update', target: { watch_id: 'w-2' }, outcome: 'succeeded', approval: undefined }),
      )
      const view = assistantView([block(
        watch('1:t0', { run_id: 'r1' }, 'done'),
        watch('1:t1', { pr: 'https://github.com/acme/api/pull/7' }, 'failed', 'pull request not found'),
        watch('1:t2', { watch_id: 'w-1', paused: true }, 'done'),
        watch('1:t3', { watch_id: 'w-2', paused: true }, 'done'),
      ), ...rows], [], { records, calls: new Map() })
      expect(view.actions.map((a) => [a.id, a.state, a.error])).toEqual([
        ['1:t0', 'done', undefined],
        ['1:t1', 'failed', 'pull request not found'],
        ['1:t2', 'done', undefined],
        ['1:t3', 'done', undefined],
      ])
      expect(view.rows).toEqual([])
    })

    it('gives identical calls of one block their records in the order they ran', () => {
      const message = (id: string, status: WorkItem['status'], result?: string): Partial<WorkItem> => ({ id, name: 'cloudfield_message_session', status, input: { run_id: 'r1', message: 'go' }, result })
      const { records, rows } = notices(1,
        record({ id: 'a1', target: { run_id: 'r1' } }),
        record({ id: 'a2', target: { run_id: 'r1' } }),
        record({ id: 'a1', target: { run_id: 'r1' }, outcome: 'failed', error: 'run.inject: session r1 is not running' }),
        record({ id: 'a2', target: { run_id: 'r1' }, outcome: 'succeeded' }),
      )
      const view = assistantView([block(message('1:t0', 'failed', 'run.inject: session r1 is not running'), message('1:t1', 'done')), ...rows], [], { records, calls: new Map() })
      expect(view.actions.map((a) => [a.id, a.state, a.error])).toEqual([
        ['1:t0', 'failed', 'run.inject: session r1 is not running'],
        ['1:t1', 'done', undefined],
      ])
      expect(view.rows).toEqual([])
    })

    it('gives a decision to the call its idempotency key names, whatever the order', () => {
      const message = (id: string, key: string): Partial<WorkItem> => ({ id, name: 'cloudfield_message_session', status: 'running', input: { run_id: 'r1', message: key, idempotency_key: key } })
      const { records, rows } = notices(1, record({ id: 'a2', target: { run_id: 'r1' }, outcome: 'declined', idempotency_key: 'second' }))
      const waiting = [{ id: 'c', method: 'run.inject', summary: '', params: {}, created_at: at, expires_at: at }]
      const view = assistantView([block(message('1:t0', 'first'), message('1:t1', 'second')), ...rows], waiting, { records, calls: new Map() })
      expect(view.actions.map((a) => [a.id, a.state])).toEqual([['1:t0', 'approval'], ['1:t1', 'declined']])
    })

    it('shows a merge GitHub refused as failed, and one it queued as queued', () => {
      const merge = (status: WorkItem['status'], result: unknown): Partial<WorkItem> => ({ id: '1:t0', name: 'cloudfield_pr_merge', status, input: { run_id: 'r1', number: 42 }, result })
      const names = { run: () => undefined, workspace: () => undefined, agent: () => undefined, accountOwner: () => undefined }
      const { records, rows } = notices(1, record({ method: 'run.pr.merge', target: { run_id: 'r1' }, outcome: 'succeeded' }))
      const [refused] = assistantView([block(merge('failed', 'GitHub did not merge pull request #42: required checks failed')), ...rows], [], { records, calls: new Map() }).actions
      expect([refused!.state, refused!.error]).toEqual(['failed', 'GitHub did not merge pull request #42: required checks failed'])
      const [queued] = assistantView([block(merge('done', { merged: false, write: 'pending', run_id: 'r1' })), ...rows], [], { records, calls: new Map() }).actions
      expect([queued!.state, actionSummary(queued!, names)]).toEqual(['done', 'Queued to merge PR #42'])
    })

    it('links a relaunch to the new run the result names, not the old one', () => {
      const [relaunch] = assistantView([block({ id: '1:t0', name: 'cloudfield_session_lifecycle', input: { run_id: 'r1', action: 'relaunch' }, result: { run_id: 'r2', state: 'starting' } })], []).actions
      expect(relaunch!.target?.id).toBe('r2')
    })

    it('gives a launch record, which names no run, to the newest launch on its workspace past an unrecorded older one', () => {
      const launch = (id: string, workspace: string): Partial<WorkItem> => ({ id, name: 'cloudfield_launch_session', status: 'done', input: { workspace_id: workspace, task: 'x' } })
      const { records, rows } = notices(5,
        record({ method: 'run.launch', target: { workspace_id: 'ws1' } }),
        record({ method: 'run.launch', target: { workspace_id: 'ws1' }, outcome: 'succeeded', result: { workspace_id: 'ws1', run_id: 'run_new' } }),
      )
      const view = assistantView([blockOf('b1', launch('1:old', 'ws1')), blockOf('b2', launch('2:other', 'ws2'), launch('2:new', 'ws1')), ...rows], [], { records, calls: new Map() })
      expect(view.actions.map((a) => [a.id, a.approval, a.target?.id])).toEqual([
        ['1:old', undefined, 'ws1'],
        ['2:other', undefined, 'ws2'],
        ['2:new', 'approved', 'run_new'],
      ])
      expect(view.rows).toEqual([])
    })

    it('says an approved call the turn ended under did not finish, and keeps how it was approved', () => {
      const stop = { id: '1:t0', name: 'cloudfield_stop_session', status: 'done' as const, input: { run_id: 'r1' } }
      const save = { id: '1:t1', name: 'cloudfield_save_environment', status: 'done' as const }
      const call = (id: string) => ({ id, title: '', status: 'in_progress' })
      const { records, rows } = notices(1,
        record({ method: 'run.kill', target: { run_id: 'r1' } }),
        record({ id: 'a2', method: 'env.save', outcome: 'auto_approved', approval: 'auto' }),
      )
      const view = assistantView([block(stop, save), ...rows], [], { records, calls: new Map([['1:t0', call('t0')], ['1:t1', call('t1')]]) })
      expect(view.actions.map((a) => [a.state, a.approval])).toEqual([['unfinished', 'approved'], ['unfinished', 'auto-approved']])
    })
  })
})

describe('the lifecycle, pull request and memory tools', () => {
  const names = { run: () => undefined, workspace: () => undefined, agent: () => undefined, accountOwner: () => undefined }
  const confirm = (method: string) => ({ id: method, method, summary: '', params: {}, created_at: at, expires_at: at })

  it.each([
    ['cloudfield_session_lifecycle', { run_id: 'r1', action: 'relaunch' }, 'run.relaunch', 'Relaunch session r1', 'Relaunched session r1'],
    ['cloudfield_session_lifecycle', { run_id: 'r1', action: 'unprotect' }, 'run.protect', 'Unprotect session r1', 'Unprotected session r1'],
    ['cloudfield_session_lifecycle', { run_id: 'r1', action: 'restore' }, 'run.archive', 'Restore session r1', 'Restored session r1'],
    ['cloudfield_switch_session_mode', { run_id: 'r1', mode: 'enhanced' }, 'run.mode.switch', 'Switch session r1 to enhanced mode', 'Switched session r1 to enhanced mode'],
    ['cloudfield_handoff_session', { run_id: 'r1', to_member_id: 'Dana' }, 'run.handoff', 'Hand off session r1 to Dana', 'Handed off session r1 to Dana'],
    ['cloudfield_pr_create', { run_id: 'r1' }, 'run.pr.create', 'Open a pull request for session r1', 'Opened a pull request for session r1'],
    ['cloudfield_discard_checkout', { run_id: 'r1' }, 'run.discard', 'Discard the kept checkout of session r1', 'Discarded the kept checkout of session r1'],
    ['cloudfield_memory_add', { kind: 'gotcha', text: 'x' }, 'memory.add', 'Add a gotcha note', 'Added a gotcha note'],
    ['cloudfield_memory_pin', { id: 'mem-9', pin: false }, 'memory.unpin', 'Unpin note mem-9', 'Unpinned note mem-9'],
    ['cloudfield_stop_session', { run_id: 'r1', outcome: 'merged' }, 'run.close', 'Close session r1 as merged', 'Closed session r1 as merged'],
    ['cloudfield_decide_approval', { run_id: 'r1' }, 'run.input.respond', 'Decide an approval for session r1', 'Decided an approval for session r1'],
    ['cloudfield_watch', { run_id: 'r1' }, 'watch.create', 'Watch session r1', 'Started watching session r1'],
    ['cloudfield_watch', { watch_id: 'w-1', paused: true }, 'watch.update', 'Pause watch w-1', 'Paused watch w-1'],
    ['cloudfield_unwatch', { watch_id: 'w-1' }, 'watch.delete', 'Delete watch w-1', 'Deleted watch w-1'],
    ['cloudfield_mark_reviewed', { run_id: 'r1', action: 'complete' }, 'run.review', 'Mark "r1" complete', 'Marked "r1" complete'],
    ['cloudfield_mark_reviewed', { run_id: 'r1', action: 'later' }, 'run.review', 'Put off review of "r1"', 'Put off review of "r1"'],
    ['cloudfield_mark_reviewed', { run_id: 'r1', action: 'not-yet' }, 'run.review', 'Mark "r1" not finished', 'Marked "r1" not finished'],
  ])('%s %j waits on %s and reads "%s", then "%s"', (tool, input, method, pending, done) => {
    const call = (status: 'running' | 'done') => block({ id: '1:t0', name: tool, status, input })
    const [waiting] = assistantView([call('running')], [confirm(method)]).actions
    expect([waiting!.state, actionSummary({ ...waiting!, state: 'failed' }, names)]).toEqual(['approval', pending])
    const [finished] = assistantView([call('done')], []).actions
    expect(actionSummary(finished!, names)).toBe(done)
  })

  it.each([
    ['complete', 'Marking "r1" complete'],
    ['later', 'Putting off review of "r1"'],
    ['not-yet', 'Marking "r1" not finished'],
  ])('reads a mark-reviewed call for %s that waits as "%s"', (action, waiting) => {
    const [card] = assistantView([block({ id: '1:t0', name: 'cloudfield_mark_reviewed', status: 'running', input: { run_id: 'r1', action } })], [confirm('run.review')]).actions
    expect(actionSummary(card!, names)).toBe(waiting)
  })

  it("shows a watch that cannot check its target as failed, with the server's error", () => {
    const [created] = assistantView([block({ id: '1:t0', name: 'cloudfield_watch', input: { pr: 'acme/api#7' }, result: { watch_id: 'w-1', state: 'error', error: 'GitHub is not connected' } })], []).actions
    expect([created!.state, created!.error, actionSummary(created!, names)]).toEqual(['failed', 'GitHub is not connected', 'Watch PR acme/api#7'])
  })

  it('says a delete that found no watch deleted nothing', () => {
    const [deleted] = assistantView([block({ id: '1:t0', name: 'cloudfield_unwatch', input: { watch_id: 'w-1' }, result: { watch_id: 'w-1', state: 'not_found' } })], []).actions
    expect(actionSummary(deleted!, names)).toBe('Found no watch w-1 to delete')
  })

  it('counts cloudfield_watches as a read, not an action', () => {
    const view = assistantView([block({ id: '1:t0', name: 'cloudfield_watches', input: {}, result: { watches: [] } })], [])
    expect(view.actions).toEqual([])
  })

  it('says a pull request GitHub may not have opened is unconfirmed, never done', () => {
    const [created] = assistantView([block({ id: '1:t0', name: 'cloudfield_pr_create', input: { run_id: 'r1' }, result: { run_id: 'r1', write: 'pending', url: '?run=r1' } })], []).actions
    expect([created!.state, actionSummary(created!, names)]).toEqual(['unconfirmed', 'Open a pull request for session r1'])
  })

  it('says a write whose reply carries an error did not finish, never done', () => {
    const said = 'workspace_import did not finish: mirror: the source refused the fetch'
    const result = `${said}\n${JSON.stringify({ write: 'done', result: { created: true, error: 'mirror: the source refused the fetch' } })}`
    const [imported] = assistantView([block({ id: '1:t0', name: 'cloudfield_workspace_admin', input: { action: 'workspace_import', params: { source_url: 'https://example.com/web.git' } }, result })], []).actions
    expect([imported!.state, imported!.error]).toEqual(['failed', said])
  })

  it('links a created pull request to GitHub', () => {
    const view = assistantView([block(
      { id: '1:t0', name: 'cloudfield_pr_create', input: { run_id: 'r1' }, result: { pull_request: { number: 7, url: 'https://github.com/acme/api/pull/7' }, url: '?run=r1' } },
    )], [])
    expect(view.actions.map((a) => [a.target?.kind, a.target?.id])).toEqual([['pr', 'https://github.com/acme/api/pull/7']])
  })
})

describe('the reads behind assistant-access', () => {
  it.each([
    ['cloudfield_session_files', { run_id: 'r1', action: 'read', path: 'src/app.ts' }, ['session file', 'session files']],
    ['cloudfield_session_evidence', { run_id: 'r1', action: 'list' }, ['evidence packet', 'evidence packets']],
    ['cloudfield_session_screens', { run_id: 'r1', action: 'screen' }, ['session screen', 'session screens']],
    ['cloudfield_server_state', { action: 'disk' }, ['server status', 'server statuses']],
    ['cloudfield_server_state', { action: 'log' }, ['server log', 'server logs']],
    ['cloudfield_pull_request', { action: 'details', repository: 'acme/shop', number: 42 }, ['pull request', 'pull requests']],
    ['cloudfield_team_state', { action: 'roster' }, ['team state read', 'team state reads']],
    ['cloudfield_my_settings', { action: 'notifications' }, ['setting', 'settings']],
    ['cloudfield_linear', { action: 'issue', id: 'ENG-12' }, ['Linear record', 'Linear records']],
    ['cloudfield_read_request', { attention_id: 'a1' }, ['pending request', 'pending requests']],
    ['cloudfield_view_capture', { run_id: 'r1', action: 'show', artifact_id: 'c1' }, ['session capture', 'session captures']],
  ])('counts %s as a read', (tool, input, noun) => {
    const view = assistantView([block({ id: '1:t0', name: `mcp__cloudfield__${tool}`, input, result: {} }, { id: '1:t1', name: tool, input, result: {} })], [])
    expect([view.actions, readNoun(tool, input), readSummary([...view.groups.values()].flat().flatMap((g) => (g.kind === 'reads' ? g.actions : [])))])
      .toEqual([[], noun, `Read 2 ${noun[1]}`])
  })
})

describe('launchLine', () => {
  it('names a launch\'s agent and model from the tool\'s own inputs', () => {
    const names = { run: () => undefined, workspace: () => 'api', agent: () => 'Claude Code', accountOwner: () => undefined }
    const [launched] = assistantView([block({ id: '1:t0', name: 'cloudfield_launch_session', input: { workspace_id: 'ws1', harness: 'claude', model: 'opus', task: 'x' }, result: { run_id: 'r1' } })], []).actions
    expect(launchLine(launched!, names)).toBe('session / api / Claude Code opus')
  })
})

describe('a call the server ran after its turn ended', () => {
  it('shows one row that its Done record replaces, toned done', () => {
    const when = '2026-11-03T12:00:00Z'
    const record = (outcome: 'approved' | 'succeeded') => ({ id: 'A1', method: 'memory.add', summary: 'Remember x', target: {}, outcome, approval: 'card' as const, confirmation_id: 'c1', created_at: when })
    const rows = [
      { kind: 'event' as const, id: 'ev:1', at: when, text: 'Approved: Remember x', detail: 'memory.add runs now' },
      { kind: 'event' as const, id: 'ev:2', at: when, text: 'Done: Remember x', detail: '' },
    ]
    const view = assistantView(rows, [], { records: new Map([['ev:1', record('approved')], ['ev:2', record('succeeded')]]), calls: new Map() })
    expect(view.rows).toEqual([{ kind: 'event', id: 'ev:1', at: when, text: 'Done: Remember x', detail: '', tone: 'done' }])
  })
})

it('shows a failed record whole, which the reason needs', () => {
  const when = '2026-11-03T12:00:00Z'
  const failed = { id: 'F1', method: 'run.kill', summary: 'Stop r1', target: {}, outcome: 'failed' as const, confirmation_id: 'c1', created_at: when }
  const rows = [{ kind: 'event' as const, id: 'ev:1', at: when, text: 'Failed: Stop r1', detail: 'You approved: a\nIt now reads: b' }]
  const view = assistantView(rows, [], { records: new Map([['ev:1', failed]]), calls: new Map() })
  expect(view.rows).toEqual([{ ...rows[0], tone: 'failed', full: true }])
})

it('shows a call that stopped waiting, then ran on the server, as done', () => {
  const stop = { id: '1:t0', name: 'mcp__cloudfield__cloudfield_stop_session', status: 'failed' as const, input: { run_id: 'r1' },
    result: 'run.kill was not approved: the turn ended before the member answered; the card stays open, and approving it runs the call on the server' }
  const done: AssistantActionRecord = { id: 'a1', method: 'run.kill', summary: 'Done: stop', target: { run_id: 'r1' }, outcome: 'succeeded', approval: 'card', confirmation_id: 'c1', created_at: at }
  const records = new Map([['ev:9', done]])
  const view = assistantView([block(stop), { kind: 'event', id: 'ev:9', at, text: 'Done: stop' }], [], { records, calls: new Map() })
  expect(view.actions.map((a) => [a.state, a.error])).toEqual([['done', undefined]])
})

it("keeps today's tool rows", () => {
  const names: ActionNames = {
    workspace: (id) => (id === 'ws1' ? 'Shop' : undefined),
    agent: (name) => (name === 'claude' ? 'Claude Code' : undefined),
    run: (id) => (id === 'r1' ? 'Fix login' : undefined),
    accountOwner: () => undefined,
  }
  for (const row of todaysToolRows) {
    const found = target(row.tool, row.input, row.result) ?? null
    const summaries = Object.fromEntries((['done', 'running', 'approval', 'failed'] as const).map((state) => {
      const action: AssistantAction = { id: 'a1', tool: row.tool, read: false, at, state, input: row.input, result: row.result, target: found ?? undefined }
      return [state, actionSummary(action, names)]
    }))
    expect({ tool: row.tool, input: row.input, result: row.result, methods: toolMethod(row.tool, row.input), noun: readNoun(row.tool), known: isKnownAction(row.tool), target: found, summaries })
      .toEqual({ ...row, noun: row.noun ?? [row.tool.replaceAll('_', ' '), row.tool.replaceAll('_', ' ')] })
  }
})
