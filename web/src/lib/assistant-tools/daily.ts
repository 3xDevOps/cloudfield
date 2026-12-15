import type { ActionNames, AssistantAction } from '@/lib/assistant-actions'
import { record, runName, text, type Phrase, type ToolRow } from './row'

type Verb = [imperative: string, past: string, present: string]

/** A tool whose `action` input names what it does: each action's method and its verb and object. */
function actions(table: Record<string, [method: string, verb: Verb | ((action: AssistantAction) => Verb), object: (action: AssistantAction, names: ActionNames) => string]>): ToolRow {
  const row = (action: AssistantAction) => table[text(action.input.action) ?? '']
  return {
    methods: (input) => table[text(input.action) ?? '']?.[0],
    phrase: {
      verb: (a) => {
        const verb = row(a)?.[1] ?? ['Change', 'Changed', 'Changing']
        return typeof verb === 'function' ? verb(a) : verb
      },
      object: (a, n) => row(a)?.[2](a, n) ?? '',
    } satisfies Phrase,
  }
}

const session = (a: AssistantAction, n: ActionNames) => `session ${runName(a, n)}`
const ofSession = (what: string) => (a: AssistantAction, n: ActionNames) => `${what} of session ${runName(a, n)}`
const inSession = (what: (a: AssistantAction) => string) => (a: AssistantAction, n: ActionNames) => `${what(a)} in session ${runName(a, n)}`
const params = (a: AssistantAction) => record(a.input.params)
const paths = (a: AssistantAction) => (Array.isArray(a.input.paths) ? a.input.paths.filter((p): p is string => typeof p === 'string') : [])
const inWorkspace = (what: (p: Record<string, unknown>) => string) => (a: AssistantAction, n: ActionNames) => {
  const workspace = text(params(a).workspace_id)
  return [what(params(a)), workspace && `in ${n.workspace(workspace) ?? workspace}`].filter(Boolean).join(' ')
}

const teamIn = (what: string) => (a: AssistantAction, n: ActionNames) => {
  const workspace = text(a.input.workspace_id)
  return [what, workspace && `in ${n.workspace(workspace) ?? workspace}`].filter(Boolean).join(' ')
}

const subsessions: Record<string, Verb> = {
  on: ['Allow', 'Allowed', 'Allowing'],
  off: ['Stop', 'Stopped', 'Stopping'],
  default: ['Reset', 'Reset', 'Resetting'],
}

export const daily: Record<string, ToolRow> = {
  aether_session_control: actions({
    interrupt: ['run.interrupt', ['Stop', 'Stopped', 'Stopping'], ofSession('the turn')],
    set_model: ['run.option.set', ['Change', 'Changed', 'Changing'], ofSession('the model and effort')],
    wake: ['run.wake', ['Wake', 'Woke', 'Waking'], session],
    release: ['run.release', ['Free', 'Freed', 'Freeing'], ofSession('the sandbox')],
    cancel_wait: ['run.wait.cancel', ['End', 'Ended', 'Ending'], ofSession('a wait')],
    cancel_launch: ['launch.waiting.cancel', ['Cancel', 'Cancelled', 'Cancelling'], (a, n) => `the queued launch ${runName(a, n)}`],
    conversation: [
      'run.conversation',
      (a) => (text(a.input.conversation) === 'new' ? ['Replace', 'Replaced', 'Replacing'] : ['Retry', 'Retried', 'Retrying']),
      ofSession('the lost conversation'),
    ],
    subsessions: ['run.children.allow', (a) => subsessions[text(a.input.subsessions) ?? ''] ?? subsessions.default!, (a, n) => `subsessions for session ${runName(a, n)}`],
    republish: ['run.republish', ['Publish', 'Published', 'Publishing'], (a, n) => `the branches of session ${runName(a, n)} again`],
  }),
  aether_session_follow_up: actions({
    dismiss_question: ['question.dismiss', ['Dismiss', 'Dismissed', 'Dismissing'], () => 'a question'],
    side_ask: ['run.side.ask', ['Ask', 'Asked', 'Asking'], (a, n) => `session ${runName(a, n)} a side question`],
    resolve_message: ['run.room.resolve', ['Resolve', 'Resolved', 'Resolving'], () => 'a message'],
    take_back_message: ['run.room.take_back', ['Take back', 'Took back', 'Taking back'], () => 'a message'],
  }),
  aether_checkout_change: actions({
    write: ['daily.checkout.change', ['Edit', 'Edited', 'Editing'], inSession((a) => text(a.input.path) ?? 'a file')],
    rename: ['daily.checkout.change', ['Rename', 'Renamed', 'Renaming'], inSession((a) => `${text(a.input.path) ?? 'a file'} to ${text(a.input.to) ?? 'a new name'}`)],
    remove: ['daily.checkout.change', ['Remove', 'Removed', 'Removing'], inSession((a) => paths(a).join(', ') || 'a file')],
    commit: ['daily.checkout.change', ['Commit', 'Committed', 'Committing'], inSession((a) => {
      const count = paths(a).length
      return `${count} ${count === 1 ? 'file' : 'files'}`
    })],
    push: ['daily.checkout.change', ['Push', 'Pushed', 'Pushing'], ofSession('the branch')],
  }),
  aether_workspace_admin: actions({
    template_save: ['template.save', ['Save', 'Saved', 'Saving'], inWorkspace((p) => `template ${text(p.name) ?? ''}`.trimEnd())],
    template_delete: ['template.delete', ['Delete', 'Deleted', 'Deleting'], inWorkspace((p) => `template ${text(p.name) ?? ''}`.trimEnd())],
    schedule_save: ['schedule.save', ['Save', 'Saved', 'Saving'], inWorkspace((p) => `the schedule of template ${text(p.template) ?? ''}`.trimEnd())],
    schedule_delete: ['schedule.delete', ['Delete', 'Deleted', 'Deleting'], inWorkspace((p) => `the schedule of template ${text(p.template) ?? ''}`.trimEnd())],
    note_remove: ['memory.rm', ['Remove', 'Removed', 'Removing'], inWorkspace((p) => (text(p.run_id) ? 'the team notes of a session' : `team note ${text(p.id) ?? ''}`.trimEnd()))],
  }),
  aether_team_knowledge: actions({
    list: ['daily.knowledge.read', ['List', 'Listed', 'Listing'], teamIn('team knowledge')],
    search: ['daily.knowledge.read', ['Search', 'Searched', 'Searching'], teamIn('team knowledge')],
    show: ['daily.knowledge.read', ['Read', 'Read', 'Reading'], teamIn('a team item')],
    propose: ['daily.knowledge.propose', ['Propose', 'Proposed', 'Proposing'], teamIn('a team rule')],
  }),
}
