import { actionSummary, toolMethod, type ActionNames, type AssistantAction } from '@/lib/assistant-actions'
import { core } from '@/lib/assistant-tools/core'
import { daily } from '@/lib/assistant-tools/daily'
import dailyMethods from '@/lib/assistant-tools/daily-methods.json'
import { toolRows } from '@/lib/assistant-tools/index'

/** The daily tools, each action with the method it calls, as the parts' designs name them. */
const designed: Record<string, Record<string, string>> = {
  cloudfield_session_control: {
    interrupt: 'run.interrupt',
    set_model: 'run.option.set',
    wake: 'run.wake',
    release: 'run.release',
    cancel_wait: 'run.wait.cancel',
    cancel_launch: 'launch.waiting.cancel',
    conversation: 'run.conversation',
    subsessions: 'run.children.allow',
    republish: 'run.republish',
  },
  cloudfield_session_follow_up: {
    dismiss_question: 'question.dismiss',
    side_ask: 'run.side.ask',
    resolve_message: 'run.room.resolve',
    take_back_message: 'run.room.take_back',
  },
  cloudfield_checkout_change: {
    write: 'daily.checkout.change',
    rename: 'daily.checkout.change',
    remove: 'daily.checkout.change',
    commit: 'daily.checkout.change',
    push: 'daily.checkout.change',
  },
  cloudfield_workspace_admin: {
    template_save: 'template.save',
    template_delete: 'template.delete',
    schedule_save: 'schedule.save',
    schedule_delete: 'schedule.delete',
    note_remove: 'memory.rm',
    workspace_add: 'workspace.add',
    workspace_import: 'workspace.import',
    workspace_delete: 'workspace.delete',
    settings: 'workspace.settings',
    origin: 'workspace.origin',
    environment: 'workspace.environment.set',
    mirror_warm: 'workspace.mirror.warm',
    mirror_refresh: 'workspace.mirror.refresh',
    mirror_adopt: 'workspace.mirror.adopt',
    mirror_disable: 'workspace.mirror.disable',
    mirror_configure: 'workspace.mirror.configure',
    access_revoke: 'workspace.access.revoke',
    subsessions: 'child.settings',
    notifications: 'notify.prefs.set',
    rename: 'member.rename',
    color: 'member.color',
    git_identity: 'member.git',
    login_rename: 'agent.login.rename',
    linear_disconnect: 'linear.disconnect',
    slack_unlink: 'slack.unlink',
    connector_revoke: 'connector.revoke',
    invitation_revoke: 'member.invitation.revoke',
    grant_revoke: 'grant.revoke',
    rules: 'assistant.rules',
    rule_revoke: 'assistant.rules.revoke',
  },
  cloudfield_environment: {
    stop: 'daily.environment',
    reset: 'daily.environment',
    draft_recipe: 'daily.environment',
    agent_install: 'daily.environment',
    agent_remove: 'daily.environment',
  },
  cloudfield_session_drive: {
    terminal_start: 'daily.drive',
    terminal_steps: 'daily.drive',
    terminal_stop: 'daily.drive',
    browser_open: 'daily.drive',
    browser_steps: 'daily.drive',
    browser_close: 'daily.drive',
    captures_keep: 'daily.drive',
    captures_delete: 'daily.drive',
  },
  cloudfield_team_knowledge: {
    list: 'daily.knowledge.read',
    search: 'daily.knowledge.read',
    show: 'daily.knowledge.read',
    propose: 'daily.knowledge.propose',
  },
}

const names: ActionNames = {
  agent: () => undefined,
  workspace: (id) => (id === 'ws1' ? 'Shop' : undefined),
  run: (id) => (id === 'r1' ? 'Fix login' : undefined),
  accountOwner: () => undefined,
}

describe('daily tool rows', () => {
  it('lists exactly the designed tools', () => {
    expect(Object.keys(daily).sort()).toEqual(Object.keys(designed).sort())
  })

  it('maps each action to its method, and each method from exactly one tool', () => {
    const tools = new Map<string, Set<string>>()
    for (const [tool, table] of Object.entries(designed)) {
      for (const [action, method] of Object.entries(table)) {
        expect([tool, action, toolMethod(tool, { action })]).toEqual([tool, action, [method]])
        tools.set(method, (tools.get(method) ?? new Set()).add(tool))
      }
      expect(toolMethod(tool, { action: 'unknown' })).toEqual([])
    }
    for (const [method, from] of tools) expect([method, [...from]]).toEqual([method, [...from].slice(0, 1)])
    // Each method but the checkout's, the environment's, the knowledge read's and the terminal's comes from one action; those take their action as a param.
    const actions = Object.values(designed).flatMap((table) => Object.values(table)).filter((method) => !['daily.checkout.change', 'daily.environment', 'daily.knowledge.read', 'daily.drive'].includes(method))
    expect(new Set(actions).size).toBe(actions.length)
  })

  it('ties each method a daily record can name to a tool, so the record reaches its call', () => {
    const inputs = [{}, ...Object.values(designed).flatMap((table) => Object.keys(table).map((action) => ({ action })))]
    const owned = new Set(Object.keys(toolRows).flatMap((tool) => inputs.flatMap((input) => toolMethod(tool, input))))
    expect(dailyMethods.filter((method) => !owned.has(method))).toEqual([])
  })

  it('keeps every core row as it was', () => {
    for (const tool of Object.keys(daily)) expect(core[tool]).toBeUndefined()
    for (const [tool, row] of Object.entries(core)) expect(toolRows[tool]).toBe(row)
  })

  it.each([
    ['cloudfield_session_control', { action: 'interrupt', run_id: 'r1' }, 'Stopped the turn of session Fix login'],
    ['cloudfield_session_control', { action: 'wake', run_id: 'r1' }, 'Resumed session Fix login'],
    ['cloudfield_session_control', { action: 'conversation', run_id: 'r1', conversation: 'new' }, 'Replaced the lost conversation of session Fix login'],
    ['cloudfield_session_control', { action: 'subsessions', run_id: 'r1', subsessions: 'off' }, 'Stopped subsessions for session Fix login'],
    ['cloudfield_session_follow_up', { action: 'side_ask', run_id: 'r1', question: 'Why?' }, 'Asked session Fix login a side question'],
    ['cloudfield_checkout_change', { action: 'commit', run_id: 'r1', paths: ['a.go', 'b.go', 'c.go'] }, 'Committed 3 files in session Fix login'],
    ['cloudfield_checkout_change', { action: 'remove', run_id: 'r1', paths: ['a.go', 'docs/b.md'] }, 'Removed a.go, docs/b.md in session Fix login'],
    ['cloudfield_checkout_change', { action: 'rename',run_id: 'r1', path: 'a.go', to: 'b.go' }, 'Renamed a.go to b.go in session Fix login'],
    ['cloudfield_team_knowledge', { action: 'propose', workspace_id: 'ws1', text: 'Run the tests.' }, 'Proposed a team rule in Shop'],
    ['cloudfield_workspace_admin', { action: 'schedule_save', params: { workspace_id: 'ws1', template: 'nightly-deps', cron: '0 3 * * 1-5' } }, 'Saved the schedule of template nightly-deps in Shop'],
    ['cloudfield_workspace_admin', { action: 'workspace_delete', params: { workspace_id: 'ws1' } }, 'Deleted workspace Shop'],
    ['cloudfield_workspace_admin', { action: 'grant_revoke', params: { workspace_id: 'ws1' } }, 'Revoked my grant in Shop'],
    ['cloudfield_workspace_admin', { action: 'rules', params: {} }, 'Listed your approval rules'],
    ['cloudfield_workspace_admin', { action: 'rule_revoke', params: { id: 'rule1' } }, 'Removed an approval rule'],
    ['cloudfield_environment', { action: 'stop' }, 'Stopped your environment'],
    ['cloudfield_environment', { action: 'reset' }, 'Reset your environment'],
    ['cloudfield_environment', { action: 'draft_recipe' }, 'Drafted a recipe of your environment'],
    ['cloudfield_environment', { action: 'agent_install', agent: 'codex', enhanced: true }, 'Installed codex with Enhanced mode in your environment'],
    ['cloudfield_environment', { action: 'agent_remove', agent: 'codex' }, 'Removed codex from your environment'],
    ['cloudfield_session_drive', { action: 'terminal_start', run_id: 'r1' }, 'Started a terminal in session Fix login'],
    ['cloudfield_session_drive', { action: 'terminal_steps', run_id: 'r1', terminal_id: 'tab-1', steps: [{ kind: 'resize', cols: 120, rows: 40 }] }, 'Resized terminal Shell 1 in session Fix login'],
    ['cloudfield_session_drive', { action: 'terminal_stop', run_id: 'r1', terminal_id: 'tab-1' }, 'Stopped terminal Shell 1 in session Fix login'],
    ['cloudfield_session_drive', { action: 'browser_open', run_id: 'r1', url: 'http://localhost:3000/' }, 'Opened the browser in session Fix login'],
    ['cloudfield_session_drive', { action: 'browser_steps', run_id: 'r1', steps: [{ kind: 'click', role: 'button', name: 'Sign in' }] }, 'Used the browser in session Fix login'],
    ['cloudfield_session_drive', { action: 'browser_close', run_id: 'r1' }, 'Closed the browser in session Fix login'],
    ['cloudfield_session_drive', { action: 'captures_keep', run_id: 'r1', capture_ids: ['c1', 'c2'] }, 'Kept 2 captures in session Fix login'],
    ['cloudfield_session_drive', { action: 'captures_delete', run_id: 'r1', capture_ids: ['c1'] }, 'Deleted 1 capture in session Fix login'],
    ['cloudfield_team_knowledge', { action: 'search', workspace_id: 'ws1', words: 'retry' }, 'Searched team knowledge for "retry" in Shop'],
    ['cloudfield_team_knowledge', { action: 'show', workspace_id: 'ws1', id: 'k7' }, 'Read team item k7 in Shop'],
  ])('says what %s did', (tool, input, done) => {
    const action: AssistantAction = { id: 'a1', tool, read: false, at: '2026-12-15T10:00:00Z', state: 'done', input, result: {} }
    expect(actionSummary(action, names)).toBe(done)
  })
})
