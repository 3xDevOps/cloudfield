import type { ActionTarget } from '@/lib/assistant-actions'
import { alreadyGone, launchObject, prName, record, runName, runVerb, text, words, type ToolRow } from './row'

function prTarget(_input: Record<string, unknown>, result: Record<string, unknown>): ActionTarget | undefined {
  const url = text(record(result.pull_request).url) ?? text(result.pr_url) ?? text(record(result.pr).url)
  return url ? { kind: 'pr', id: url, url } : undefined
}

export const core: Record<string, ToolRow> = {
  cloudfield_launch_session: { methods: 'run.launch', phrase: { verb: ['Launch', 'Launched', 'Launching'], object: launchObject('session') } },
  cloudfield_message_session: { methods: 'run.inject', phrase: runVerb(['Message', 'Messaged', 'Messaging']) },
  cloudfield_stop_session: {
    methods: (input) => (text(input.outcome) ? 'run.close' : 'run.kill'),
    phrase: {
      verb: (a) => (text(a.input.outcome) ? ['Close', 'Closed', 'Closing'] : ['Stop', 'Stopped', 'Stopping']),
      object: (a, n) => `session ${runName(a, n)}${text(a.input.outcome) ? ` as ${text(a.input.outcome)}` : ''}`,
    },
  },
  cloudfield_pause_session: { methods: 'run.pause', phrase: runVerb(['Pause', 'Paused', 'Pausing']) },
  cloudfield_resume_session: { methods: 'run.resume', phrase: runVerb(['Resume', 'Resumed', 'Resuming']) },
  cloudfield_save_environment: {
    methods: 'env.save',
    phrase: { verb: ['Save', 'Saved', 'Saving'], object: () => 'your environment' },
    unlinked: { kind: 'environment', id: 'environment', route: { name: 'environment', params: {} } },
  },
  cloudfield_pr_merge: {
    methods: 'run.pr.merge',
    phrase: {
      verb: (a) => (record(a.result).write === 'pending' && record(a.result).merged === false ? ['Queue to merge', 'Queued to merge', 'Queueing to merge'] : ['Merge', 'Merged', 'Merging']),
      object: prName,
    },
    target: prTarget,
  },
  cloudfield_pr_create: {
    methods: 'run.pr.create',
    phrase: { verb: ['Open', 'Opened', 'Opening'], object: (a, n) => `a pull request for session ${runName(a, n)}` },
    target: prTarget,
  },
  // The question the answer_id names decides: an agent's or a teammate's, or a session's question.
  cloudfield_answer: { methods: ['run.input.respond', 'run.room.post', 'question.answer'], phrase: runVerb(['Answer', 'Answered', 'Answering']) },
  cloudfield_decide_approval: {
    methods: 'run.input.respond',
    phrase: { verb: ['Decide', 'Decided', 'Deciding'], object: (a, n) => `an approval for session ${runName(a, n)}` },
  },
  cloudfield_session_lifecycle: {
    methods: (input) => ({ relaunch: 'run.relaunch', protect: 'run.protect', unprotect: 'run.protect', archive: 'run.archive', restore: 'run.archive' } as Record<string, string>)[text(input.action) ?? ''],
    phrase: { verb: (a) => words(text(a.input.action) ?? 'change'), object: (a, n) => `session ${runName(a, n)}` },
  },
  cloudfield_switch_session_mode: {
    methods: 'run.mode.switch',
    phrase: { verb: ['Switch', 'Switched', 'Switching'], object: (a, n) => `session ${runName(a, n)} to ${text(a.input.mode) ?? 'another'} mode` },
  },
  cloudfield_handoff_session: {
    methods: 'run.handoff',
    phrase: { verb: ['Hand off', 'Handed off', 'Handing off'], object: (a, n) => `session ${runName(a, n)} to ${text(a.input.to_member_id) ?? 'a teammate'}` },
  },
  cloudfield_discard_checkout: {
    methods: 'run.discard',
    phrase: { verb: ['Discard', 'Discarded', 'Discarding'], object: (a, n) => `the kept checkout of session ${runName(a, n)}` },
  },
  cloudfield_remember: {
    methods: 'assistant.remember',
    phrase: { verb: ['Remember', 'Remembered', 'Remembering'], object: () => 'a preference' },
    target: (_input, result) => {
      const id = text(record(result.preference).id)
      return id ? { kind: 'preference', id, route: { name: 'settings', params: { section: 'memory', entry: id } } } : null
    },
  },
  cloudfield_forget: { methods: 'assistant.forget', phrase: { verb: ['Forget', 'Forgotten', 'Forgetting'], object: () => 'a preference' }, target: () => null },
  cloudfield_my_memory_write: { methods: 'assistant.my_memory.write' },
  cloudfield_my_memory_retire: { methods: 'assistant.my_memory.retire' },
  cloudfield_memory_add: {
    methods: 'memory.add',
    phrase: { verb: ['Add', 'Added', 'Adding'], object: (a) => (text(a.input.kind) ? `a ${text(a.input.kind)} note` : 'a note') },
  },
  cloudfield_memory_pin: {
    methods: (input) => (input.pin === false ? 'memory.unpin' : 'memory.pin'),
    phrase: { verb: (a) => (a.input.pin === false ? ['Unpin', 'Unpinned', 'Unpinning'] : ['Pin', 'Pinned', 'Pinning']), object: (a) => `note ${text(a.input.id) ?? ''}`.trimEnd() },
  },
  cloudfield_watch: {
    methods: (input) => (text(input.watch_id) ? 'watch.update' : 'watch.create'),
    phrase: {
      verb: (a) => !text(a.input.watch_id) ? ['Watch', 'Started watching', 'Starting to watch']
        : a.input.paused === true ? ['Pause', 'Paused', 'Pausing'] : a.input.paused === false ? ['Resume', 'Resumed', 'Resuming'] : ['Change', 'Changed', 'Changing'],
      object: (a, n) => {
        const watch = text(a.input.watch_id)
        const pr = text(a.input.pr)
        if (watch) return `watch ${watch}`
        if (pr) return `PR ${pr}`
        return text(a.input.run_id) ? `session ${runName(a, n)}` : ''
      },
    },
  },
  cloudfield_unwatch: {
    methods: 'watch.delete',
    phrase: {
      verb: (a) => (alreadyGone(a) ? ['Delete', 'Found no', 'Deleting'] : ['Delete', 'Deleted', 'Deleting']),
      object: (a) => `watch ${text(a.input.watch_id) ?? ''}`.trimEnd() + (alreadyGone(a) ? ' to delete' : ''),
    },
  },
  cloudfield_close_session: { phrase: runVerb(['Close', 'Closed', 'Closing']) },
  cloudfield_mark_reviewed: {
    methods: 'run.review',
    phrase: {
      verb: (a) => (a.input.action === 'later' ? ['Put off review of', 'Put off review of', 'Putting off review of'] : ['Mark', 'Marked', 'Marking']),
      object: (a, n) => {
        const name = runName(a, n)
        const quoted = name ? `"${name}"` : 'the session'
        return a.input.action === 'complete' ? `${quoted} complete` : a.input.action === 'not-yet' ? `${quoted} not finished` : a.input.action === 'later' ? quoted : `${quoted} reviewed`
      },
    },
  },
  cloudfield_my_preferences: { phrase: { verb: ['Read', 'Read', 'Reading'], object: () => 'your preferences' }, target: () => null },

  cloudfield_list_sessions: { read: ['session list', 'session lists'] },
  cloudfield_get_session: { read: ['session', 'sessions'] },
  cloudfield_session_history: { read: ['session conversation', 'session conversations'] },
  cloudfield_session_changes: { read: ['session diff', 'session diffs'] },
  cloudfield_list_workspaces: { read: ['workspace list', 'workspace lists'] },
  cloudfield_get_workspace: { read: ['workspace', 'workspaces'] },
  cloudfield_list_agents: { read: ['agent list', 'agent lists'] },
  cloudfield_usage: { read: ['usage report', 'usage reports'] },
  cloudfield_environment_status: { read: ['environment status', 'environment statuses'] },
  cloudfield_docs: { read: ['guide', 'guides'] },
  cloudfield_view_context: { read: ['view context', 'view contexts'] },
  cloudfield_memory_search: { read: ['memory search', 'memory searches'] },
  cloudfield_needs_attention: { read: ['attention list', 'attention lists'] },
  cloudfield_pr_status: { read: ['pull request', 'pull requests'] },
  cloudfield_overlaps: { read: ['overlap report', 'overlap reports'] },
  cloudfield_activity_summary: { read: ['activity summary', 'activity summaries'] },
  cloudfield_changes: { read: ['change list', 'change lists'] },
  cloudfield_launch_options: { read: ['launch options', 'launch options'] },
  cloudfield_integration: { read: ['integration status', 'integration statuses'] },
  cloudfield_watches: { read: ['watch list', 'watch lists'] },
}
