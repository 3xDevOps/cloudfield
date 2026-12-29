import type { ActionNames, AssistantAction } from '@/lib/assistant-actions'
import { shellName } from '@/lib/shell-name'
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
const captureCount = (a: AssistantAction) => {
  const n = Array.isArray(a.input.capture_ids) ? a.input.capture_ids.length : 0
  return `${n} ${n === 1 ? 'capture' : 'captures'}`
}
const params = (a: AssistantAction) => record(a.input.params)
const paths = (a: AssistantAction) => (Array.isArray(a.input.paths) ? a.input.paths.filter((p): p is string => typeof p === 'string') : [])
const inWorkspace = (what: (p: Record<string, unknown>) => string) => (a: AssistantAction, n: ActionNames) => {
  const workspace = text(params(a).workspace_id)
  return [what(params(a)), workspace && `in ${n.workspace(workspace) ?? workspace}`].filter(Boolean).join(' ')
}

const workspaceName = (a: AssistantAction, n: ActionNames) => {
  const id = text(params(a).workspace_id) ?? ''
  return n.workspace(id) ?? id
}

const agentName = (a: AssistantAction, n: ActionNames) => {
  const agent = text(a.input.agent)
  return agent ? n.agent(agent) ?? agent : 'an agent'
}

const teamIn =(what: string) => (a: AssistantAction, n: ActionNames) => {
  const workspace = text(a.input.workspace_id)
  return [what, workspace && `in ${n.workspace(workspace) ?? workspace}`].filter(Boolean).join(' ')
}

const subsessions: Record<string, Verb> = {
  on: ['Allow', 'Allowed', 'Allowing'],
  off: ['Stop', 'Stopped', 'Stopping'],
  default: ['Reset', 'Reset', 'Resetting'],
}

export const daily: Record<string, ToolRow> = {
  cloudfield_session_control: actions({
    interrupt: ['run.interrupt', ['Stop', 'Stopped', 'Stopping'], ofSession('the turn')],
    set_model: ['run.option.set', ['Change', 'Changed', 'Changing'], ofSession('the model and effort')],
    wake: ['run.wake', ['Resume', 'Resumed', 'Resuming'], session],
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
  cloudfield_session_follow_up: actions({
    dismiss_question: ['question.dismiss', ['Dismiss', 'Dismissed', 'Dismissing'], () => 'a question'],
    side_ask: ['run.side.ask', ['Ask', 'Asked', 'Asking'], (a, n) => `session ${runName(a, n)} a side question`],
    resolve_message: ['run.room.resolve', ['Resolve', 'Resolved', 'Resolving'], () => 'a message'],
    take_back_message: ['run.room.take_back', ['Take back', 'Took back', 'Taking back'], () => 'a message'],
  }),
  cloudfield_checkout_change: actions({
    write: ['daily.checkout.change', ['Edit', 'Edited', 'Editing'], inSession((a) => text(a.input.path) ?? 'a file')],
    rename: ['daily.checkout.change', ['Rename', 'Renamed', 'Renaming'], inSession((a) => `${text(a.input.path) ?? 'a file'} to ${text(a.input.to) ?? 'a new name'}`)],
    remove: ['daily.checkout.change', ['Remove', 'Removed', 'Removing'], inSession((a) => paths(a).join(', ') || 'a file')],
    commit: ['daily.checkout.change', ['Commit', 'Committed', 'Committing'], inSession((a) => {
      const count = paths(a).length
      return `${count} ${count === 1 ? 'file' : 'files'}`
    })],
    push: ['daily.checkout.change', ['Push', 'Pushed', 'Pushing'], ofSession('the branch')],
  }),
  cloudfield_workspace_admin: actions({
    template_save: ['template.save', ['Save', 'Saved', 'Saving'], inWorkspace((p) => `template ${text(p.name) ?? ''}`.trimEnd())],
    template_delete: ['template.delete', ['Delete', 'Deleted', 'Deleting'], inWorkspace((p) => `template ${text(p.name) ?? ''}`.trimEnd())],
    schedule_save: ['schedule.save', ['Save', 'Saved', 'Saving'], inWorkspace((p) => `the schedule of template ${text(p.template) ?? ''}`.trimEnd())],
    schedule_delete: ['schedule.delete', ['Delete', 'Deleted', 'Deleting'], inWorkspace((p) => `the schedule of template ${text(p.template) ?? ''}`.trimEnd())],
    note_remove: ['memory.rm', ['Remove', 'Removed', 'Removing'], inWorkspace((p) => (text(p.run_id) ? 'the team notes of a session' : `team note ${text(p.id) ?? ''}`.trimEnd()))],
    workspace_add: ['workspace.add', ['Add', 'Added', 'Adding'], (a) => `workspace ${text(params(a).name) ?? ''}`.trimEnd()],
    workspace_import: ['workspace.import', ['Import', 'Imported', 'Importing'], (a) => text(params(a).source_url) ?? 'a repository'],
    workspace_delete: ['workspace.delete', ['Delete', 'Deleted', 'Deleting'], (a, n) => `workspace ${workspaceName(a, n)}`],
    settings: ['workspace.settings', ['Change', 'Changed', 'Changing'], (a, n) => `the settings of ${workspaceName(a, n)}`],
    origin: ['workspace.origin', ['Set', 'Set', 'Setting'], (a, n) => `the origin of ${workspaceName(a, n)}`],
    environment: ['workspace.environment.set', ['Change', 'Changed', 'Changing'], (a, n) => `the environment of ${workspaceName(a, n)}`],
    mirror_warm: ['workspace.mirror.warm', ['Warm', 'Warmed', 'Warming'], (a, n) => `the mirror of ${workspaceName(a, n)}`],
    mirror_refresh: ['workspace.mirror.refresh', ['Refresh', 'Refreshed', 'Refreshing'], (a, n) => `the mirror of ${workspaceName(a, n)}`],
    mirror_adopt: ['workspace.mirror.adopt', ['Adopt', 'Adopted', 'Adopting'], (a, n) => `a new base for ${workspaceName(a, n)}`],
    mirror_disable: ['workspace.mirror.disable', ['Turn off', 'Turned off', 'Turning off'], (a, n) => `the mirror of ${workspaceName(a, n)}`],
    mirror_configure: ['workspace.mirror.configure', ['Set up', 'Set up', 'Setting up'], (a, n) => `the mirror of ${workspaceName(a, n)}`],
    access_revoke: ['workspace.access.revoke', ['Remove', 'Removed', 'Removing'], (a, n) => `a member from ${workspaceName(a, n)}`],
    subsessions: ['child.settings', ['Change', 'Changed', 'Changing'], () => 'your subsession default'],
    notifications: ['notify.prefs.set', ['Change', 'Changed', 'Changing'], () => 'your notifications'],
    rename: ['member.rename', ['Rename', 'Renamed', 'Renaming'], (a) => `you to ${text(params(a).display_name) ?? 'a new name'}`],
    color: ['member.color', ['Change', 'Changed', 'Changing'], () => 'your color'],
    git_identity: ['member.git', ['Set', 'Set', 'Setting'], () => 'your git identity'],
    login_rename: ['agent.login.rename', ['Rename', 'Renamed', 'Renaming'], () => 'a Claude login'],
    linear_disconnect: ['linear.disconnect', ['Disconnect', 'Disconnected', 'Disconnecting'], () => 'Linear'],
    slack_unlink: ['slack.unlink', ['Unlink', 'Unlinked', 'Unlinking'], () => 'Slack'],
    connector_revoke: ['connector.revoke', ['Revoke', 'Revoked', 'Revoking'], () => 'a connector'],
    invitation_revoke: ['member.invitation.revoke', ['Revoke', 'Revoked', 'Revoking'], () => 'an invitation'],
    grant_revoke: ['grant.revoke', ['Revoke', 'Revoked', 'Revoking'], (a, n) => `my grant in ${workspaceName(a, n)}`],
    rules: ['assistant.rules', ['List', 'Listed', 'Listing'], () => 'your approval rules'],
    rule_revoke: ['assistant.rules.revoke', ['Remove', 'Removed', 'Removing'], () => 'an approval rule'],
  }),
  cloudfield_environment: actions({
    stop: ['daily.environment', ['Stop', 'Stopped', 'Stopping'], () => 'your environment'],
    reset: ['daily.environment', ['Reset', 'Reset', 'Resetting'], () => 'your environment'],
    draft_recipe: ['daily.environment', ['Draft', 'Drafted', 'Drafting'], () => 'a recipe of your environment'],
    agent_install: ['daily.environment', ['Install', 'Installed', 'Installing'], (a, n) => `${agentName(a, n)}${a.input.enhanced === true ? ' with Enhanced mode' : ''} in your environment`],
    agent_remove: ['daily.environment', ['Remove', 'Removed', 'Removing'], (a, n) => `${agentName(a, n)} from your environment`],
  }),
  cloudfield_session_drive: actions({
    terminal_start: ['daily.drive', ['Start', 'Started', 'Starting'], inSession(() => 'a terminal')],
    terminal_steps: ['daily.drive', ['Resize', 'Resized', 'Resizing'], inSession((a) => `terminal ${shellName(text(a.input.terminal_id) ?? '')}`.trimEnd())],
    terminal_stop: ['daily.drive', ['Stop', 'Stopped', 'Stopping'], inSession((a) => `terminal ${shellName(text(a.input.terminal_id) ?? '')}`.trimEnd())],
    browser_open: ['daily.drive', ['Open', 'Opened', 'Opening'], inSession(() => 'the browser')],
    browser_steps: ['daily.drive', ['Use', 'Used', 'Using'], inSession(() => 'the browser')],
    browser_close: ['daily.drive', ['Close', 'Closed', 'Closing'], inSession(() => 'the browser')],
    captures_keep: ['daily.drive', ['Keep', 'Kept', 'Keeping'], inSession(captureCount)],
    captures_delete: ['daily.drive', ['Delete', 'Deleted', 'Deleting'], inSession(captureCount)],
  }),
  cloudfield_team_knowledge: actions({
    list: ['daily.knowledge.read', ['List', 'Listed', 'Listing'], teamIn('team knowledge')],
    search: ['daily.knowledge.read', ['Search', 'Searched', 'Searching'], (a, n) => teamIn(text(a.input.words) ? `team knowledge for "${text(a.input.words)}"` : 'team knowledge')(a, n)],
    show: ['daily.knowledge.read', ['Read', 'Read', 'Reading'], (a, n) => teamIn(text(a.input.id) ? `team item ${text(a.input.id)}` : 'a team item')(a, n)],
    propose: ['daily.knowledge.propose', ['Propose', 'Proposed', 'Proposing'], teamIn('a team rule')],
  }),
}
