import type { ComponentType } from 'react'
import { Bell, Bot, Brain, Cable, Eye, Gauge, Globe, Monitor, Network, Rocket, Server, ServerCog, Settings, Shield, Sparkles } from '@/components/icons'
import type { Capability } from '@/lib/capability'

export type CategoryID =
  | 'general'
  | 'launch'
  | 'agents'
  | 'connections'
  | 'notifications'
  | 'watches'
  | 'memory'
  | 'rules'
  | 'assistant'
  | 'children'
  | 'usage'
  | 'this-computer'
  | 'server'
  | 'machines'
  | 'remote-access'

export type Gates = {
  cap: Capability
  admin: boolean
  superAdmin: boolean
  assistant: boolean
  connections?: 'tools' | 'removal'
  onboarding: boolean
  member: boolean
  workspace: boolean
  autoUpdate: boolean
  branchPrefix: boolean
  carryAnswers?: boolean
  memory: boolean
  rules: boolean
  /** The server's awake-settings option; absent is off. */
  awakeSettings?: boolean
  timerPolicy?: boolean
  machineManagement?: boolean
}

export type Category = {
  id: CategoryID
  group: 'You' | 'This computer' | 'Server'
  title: string
  purpose: string
  Icon: ComponentType
}

export type SettingEntry = {
  id: string
  category: CategoryID
  label: string
  help: string
  keywords?: string
  link?: { name: string; params?: (active: string) => Record<string, string> }
  visible?: (g: Gates) => boolean
}

export const categories: Category[] = [
  { id: 'general', group: 'You', title: 'General', purpose: 'How this dashboard looks and responds, and your profile.', Icon: Settings },
  { id: 'launch', group: 'You', title: 'Launch', purpose: 'Defaults for New session, on every device.', Icon: Rocket },
  { id: 'agents', group: 'You', title: 'Agents', purpose: 'Set up coding agents and check your default logins.', Icon: Bot },
  { id: 'connections', group: 'You', title: 'Connections', purpose: 'Services Cloudfield works with on your behalf.', Icon: Cable },
  { id: 'notifications', group: 'You', title: 'Notifications', purpose: 'Where and how often Cloudfield pushes to you.', Icon: Bell },
  { id: 'watches', group: 'You', title: 'Watches', purpose: 'Sessions and pull requests the server checks for you.', Icon: Eye },
  { id: 'memory', group: 'You', title: 'Memory', purpose: 'What your Assistant remembers for you.', Icon: Brain },
  { id: 'rules', group: 'You', title: 'Rules', purpose: 'Your words that make your Assistant ask you first.', Icon: Shield },
  { id: 'assistant', group: 'You', title: 'Assistant', purpose: 'Turn the Assistant on or off, pick its model, and set what it does without asking.', Icon: Sparkles },
  { id: 'children', group: 'You', title: 'Subsessions', purpose: 'Whether agents in your sessions may start other agents, and on which accounts.', Icon: Network },
  { id: 'usage', group: 'You', title: 'Usage', purpose: 'Subscription usage of your Claude and Codex logins.', Icon: Gauge },
  { id: 'this-computer', group: 'This computer', title: 'This computer', purpose: 'The server this computer links to and the files it syncs.', Icon: Monitor },
  { id: 'server', group: 'Server', title: 'Server', purpose: 'The Cloudfield server every member shares.', Icon: ServerCog },
  { id: 'machines', group: 'Server', title: 'Machines', purpose: 'Room for sessions, and why a launch or wake was refused.', Icon: Server },
  { id: 'remote-access', group: 'Server', title: 'Remote access', purpose: 'How this server is reached from outside its network.', Icon: Globe },
]

export const groups = ['You', 'This computer', 'Server'] as const

export const entries: SettingEntry[] = [
  { id: 'theme', category: 'general', label: 'Theme', help: 'System, light or dark.', keywords: 'dark light mode colour color appearance' },
  { id: 'text-size', category: 'general', label: 'Text size', help: 'Interface text. Terminals keep their own zoom.', keywords: 'font zoom larger accessibility appearance' },
  { id: 'keyboard', category: 'general', label: 'Single-key shortcuts', help: 'Keys such as n, ? and g b.', keywords: 'keyboard keys speech hotkeys' },
  { id: 'profile', category: 'general', label: 'Profile', help: 'Name, colour and git identity.', keywords: 'display name git email avatar account', visible: (g) => g.member },
  { id: 'setup-guide', category: 'general', label: 'Setup guide', help: 'Add a repository, set up an agent and start a first session.', keywords: 'onboarding wizard', visible: (g) => g.onboarding },
  { id: 'saved-launch-defaults', category: 'launch', label: 'Saved defaults', help: 'The agent, mode and model a launch starts from.', keywords: 'launch defaults agent mode model remember preselect', visible: (g) => g.member && g.cap.hasMethod('launch.defaults.get') },
  { id: 'agents-list', category: 'agents', label: 'Agent sign-in', help: 'Set up an agent or sign in to its default login.', keywords: 'agents claude code codex opencode github copilot gemini cursor antigravity pi oh-my-pi omp login log in sign in again signin signed out auth setup install cli account', visible: (g) => g.cap.hasMethod('agent.list') },
  { id: 'connectors', category: 'connections', label: 'MCP connectors', help: 'Connect a supported MCP client to Cloudfield or revoke its access.', keywords: 'remote chatgpt claude code plugin oauth pairing' },
  { id: 'assistant-connections', category: 'connections', label: 'Tools for your Assistant', help: 'Sign in to a tool server and review its tools.', keywords: 'mcp sign out oauth', visible: (g) => g.connections === 'tools' },
  { id: 'linear', category: 'connections', label: 'Linear', help: 'Connect Linear with a personal API key to list your issues and start sessions from them.', keywords: 'linear issues tickets api key', visible: (g) => g.cap.hasMethod('linear.status') },
  { id: 'github', category: 'connections', label: 'GitHub', help: 'Connect GitHub to choose repositories and let sessions publish changes.', keywords: 'github oauth repository import', visible: (g) => g.admin && g.cap.hasMethod('github.oauth.status') },
  { id: 'push', category: 'notifications', label: 'Notify this device when a session needs me', help: 'Push notifications on this device.', keywords: 'notification alert phone browser push' },
  { id: 'level', category: 'notifications', label: 'How often', help: 'Push what blocks you at once and batch the rest, daily or every 30 minutes, or push everything.', keywords: 'notification level digest batch daily summary often frequency', visible: (g) => g.cap.hasMethod('notify.prefs.get') },
  { id: 'watch-push', category: 'notifications', label: 'Watch notifications on push devices', help: 'Send watch notices to your push devices, outside quiet hours.', keywords: 'watch notify push phone quiet hours do not disturb', visible: (g) => g.cap.hasMethod('notify.prefs.get') },
  { id: 'quiet-hours', category: 'notifications', label: 'Quiet hours', help: 'Hold pushes overnight and send one digest when they end.', keywords: 'quiet hours night sleep do not disturb mute time zone', visible: (g) => g.cap.hasMethod('notify.prefs.get') },
  { id: 'slack', category: 'notifications', label: 'Slack', help: 'Get a direct message in Slack when a session needs you.', keywords: 'slack dm message' },
  { id: 'watch-list', category: 'watches', label: 'Watches', help: 'What the server watches for you, its state and every notice it sent.', keywords: 'watch follow notify subscribe session pull request ci merged review', visible: (g) => g.member && g.cap.hasMethod('watch.list') },
  { id: 'preferences-enabled', category: 'memory', label: 'Use my preferences in the assistant', help: 'Turn off to stop the Assistant reading or saving preferences.', keywords: 'memory remember preferences assistant private', visible: (g) => g.member && g.assistant && g.cap.hasMethod('preference.list') && !g.memory },
  { id: 'preference-list', category: 'memory', label: 'What the assistant remembers about me', help: 'Add, edit, turn off or forget your private preferences.', keywords: 'memory remember preferences forget private assistant', visible: (g) => g.member && g.cap.hasMethod('preference.list') && !g.memory },
  { id: 'memory-enabled', category: 'memory', label: 'Use my memory in the Assistant', help: 'Turn off to stop your Assistant reading or writing memory. Rules still apply.', keywords: 'memory remember assistant private', visible: (g) => g.member && g.memory && g.assistant },
  { id: 'memory-browser', category: 'memory', label: 'What your Assistant remembers', help: 'Read, edit, share and forget what your Assistant remembers.', keywords: 'memory remember forget share private history entries folders quarantined', visible: (g) => g.member && g.memory },
  { id: 'memory-search', category: 'memory', label: 'Search memory', help: 'Search memory.', keywords: 'memory search find', visible: (g) => g.member && g.memory },
  { id: 'export-import', category: 'memory', label: 'Export and import', help: 'One file with your preferences, the team-memory notes you typed and your environment recipe.', keywords: 'export import download backup move file portable json recipe environment', visible: (g) => g.member && g.cap.hasMethod('member.export') },
  { id: 'rule-list', category: 'rules', label: 'Rules', help: 'Your rules, with Off, Edit and History.', keywords: 'rules ask me before never without me enforced judged lapsed restriction lift', visible: (g) => g.member && (g.memory || g.rules) },
  { id: 'rule-add', category: 'rules', label: 'Add a rule', help: 'Type a rule your Assistant applies from your words.', keywords: 'rules add ask me before', visible: (g) => g.member && g.memory },
  { id: 'assistant-use', category: 'assistant', label: 'Use the Assistant', help: 'Off hides the Assistant everywhere but here and starts nothing for it.', keywords: 'assistant turn on turn off enable disable show assistant hide panel button shortcut', visible: (g) => g.assistant },
  { id: 'saved-connection-signins', category: 'assistant', label: 'Saved sign-ins', help: 'Sign out of a tool server.', keywords: 'mcp connections', visible: (g) => g.connections === 'removal' },
  { id: 'assistant-model', category: 'assistant', label: 'Model', help: 'The model the Assistant answers with, or its agent’s default.', keywords: 'model claude codex opus sonnet llm', visible: (g) => g.assistant },
  { id: 'how-i-work', category: 'assistant', label: 'How I work', help: 'How much your Assistant does without asking, and what it always asks you first.', keywords: 'level carry setup ask first rules', visible: (g) => g.assistant && g.carryAnswers === true },
  { id: 'auto-approve', category: 'assistant', label: 'Let the assistant act without asking', help: 'Launch, message and stop your sessions without an approval card.', keywords: 'auto approve approval card', visible: (g) => g.assistant },
  { id: 'approval-rules', category: 'assistant', label: 'Approval rules', help: 'The kinds of action the Assistant does without asking, and Revoke for each.', keywords: 'always approve rule revoke approval card', visible: (g) => g.assistant && g.cap.hasMethod('assistant.rules') },
  { id: 'child-runs', category: 'children', label: 'Let my sessions start subsessions', help: 'Agents in your sessions start other agents, such as a reviewer on another model.', keywords: 'subsessions delegate subagent review agent', visible: (g) => g.member && g.cap.hasMethod('child.settings') },
  { id: 'child-limits', category: 'children', label: 'Subsession limits', help: 'How many subsessions each of your sessions may keep busy at once; more wait in a queue.', keywords: 'subsessions limits queue', visible: (g) => g.member && g.workspace && g.cap.hasMethod('child.settings') && g.cap.hasMethod('workspace.child_limits') },
  { id: 'subscription-usage', category: 'usage', label: 'Subscription usage', help: 'Subscription usage the server reads for Claude and Codex logins.', keywords: 'quota limit subscription claude codex', visible: (g) => g.member },
  { id: 'link', category: 'this-computer', label: 'Linked server', help: 'The server and repository this computer links to, and saved servers.', keywords: 'link switch server repository', visible: (g) => g.cap.hasLocal('link.status') },
  { id: 'sync-daemon', category: 'this-computer', label: 'Sync daemon', help: "Fetches each session's branch into your clone as the agent commits.", keywords: 'daemon fetch branch clone', visible: (g) => g.cap.hasLocal('daemon.status') },
  { id: 'mirror', category: 'this-computer', label: 'Mirror session files', help: "Copies a session's files into your linked repository.", keywords: 'sync overlay files editor', visible: (g) => g.cap.hasLocal('sync.status') },
  { id: 'client-auto-update', category: 'this-computer', label: 'Update automatically', help: 'When the server needs a newer version, Cloudfield updates and restarts.', keywords: 'update upgrade automatic auto restart client app cli', visible: (g) => g.cap.hasLocal('update.auto') },
  { id: 'danger-zone', category: 'this-computer', label: 'Clear local state', help: 'Forget every server, edge sign-in and device key on this computer.', keywords: 'reset logout disconnect clear forget danger', visible: (g) => g.cap.hasLocal('link.reset') },
  { id: 'version', category: 'server', label: 'Version', help: 'Server version and updates.', keywords: 'update upgrade release tailnet' },
  { id: 'release-channel', category: 'server', label: 'Release channel', help: 'Stable, Beta or Nightly: the releases the server and its apps follow.', keywords: 'update upgrade nightly beta stable channel promote', visible: (g) => g.cap.hasMethod('server.release_channel_set') },
  { id: 'auto-update', category: 'server', label: 'Automatic updates', help: 'Whether the server installs a release by itself: off, when idle, or as soon as it is out.', keywords: 'update upgrade automatic auto idle restart nightly', visible: (g) => g.autoUpdate && g.cap.hasMethod('server.auto_update_set') },
  { id: 'disk', category: 'server', label: 'Disk and performance', help: 'CPU, memory, disk and Docker storage.', keywords: 'disk storage cpu memory insights system' },
  { id: 'run-limits', category: 'server', label: 'Session limits', help: 'Memory, CPU and process ceiling for every session.', keywords: 'memory cpu pids processes limit ceiling resources oom', visible: (g) => g.superAdmin && g.cap.hasMethod('server.run_limits') },
  { id: 'live-session-limit', category: 'server', label: 'Live sessions per member', help: 'How many live sessions and subsessions a member may have when they start or reopen one.', keywords: 'limit cap sessions subsessions member saturate', visible: (g) => g.superAdmin && g.cap.hasMethod('server.live_session_limit') },
  { id: 'awake-sessions', category: 'server', label: 'Awake sessions', help: 'How many sessions run at once, the CPU kept for each, and how starts past that wait.', keywords: 'awake limit cap cpu floor reserve weight waiting wait spares starts queue sleep', visible: (g) => g.superAdmin && !!g.awakeSettings && g.cap.hasMethod('server.awake_settings') },
  { id: 'allow-for-now', category: 'server', label: 'Always allow for now', help: 'Permit or block temporary tool approvals for members.', keywords: 'timer approval permission', visible: (g) => !!g.timerPolicy },
  { id: 'docker', category: 'server', label: 'Docker inside sessions', help: 'Lets agents build and run containers inside their sessions.', keywords: 'sysbox docker compose buildx container', visible: (g) => g.superAdmin && g.cap.hasMethod('server.sysbox.status') },
  { id: 'workspace-settings', category: 'server', label: 'Workspace settings and budget', help: "The active workspace's settings, on its page.", keywords: 'budget limit workspace repository', link: { name: 'workspace', params: (active) => ({ workspaceId: active }) }, visible: (g) => g.workspace && g.cap.hasMethod('workspace.settings') },
  { id: 'branch-prefix', category: 'server', label: 'Session branch prefix', help: "The start of new sessions' branch names, in the active workspace's settings.", keywords: 'branch name prefix git cloudfield', link: { name: 'workspace', params: (active) => ({ workspaceId: active }) }, visible: (g) => g.branchPrefix && g.cap.hasMethod('workspace.settings') },
  { id: 'members', category: 'server', label: 'Members', help: 'Invite a teammate and sign out their devices, on the Members page.', keywords: 'invite member device revoke', link: { name: 'members' }, visible: (g) => g.admin && g.cap.hasMethod('member.list') },
  { id: 'machine', category: 'machines', label: 'Machine capacity', help: 'Free memory and disk against what a launch needs, session VMs, and why the last launch and wake were refused.', keywords: 'capacity machine host memory ram disk storage stall pressure floor reserve vm frozen asleep saved room refused refusal launch wake waiting subsession queued counters idle', visible: (g) => g.cap.hasMethod('server.capacity') },
  { id: 'add-machine', category: 'machines', label: 'Add a machine', help: 'Runs sessions on another Linux machine with KVM.', keywords: 'join code host worker second machine drain remove capacity more', visible: (g) => g.superAdmin && !!g.machineManagement && g.cap.hasMethod('host.join_code') },
  { id: 'edge', category: 'remote-access', label: 'Remote access', help: 'Edge, server id and owner.', keywords: 'edge owner claim server id tunnel', visible: (g) => g.cap.hasMethod('server.edge') },
]

export function visibleEntries(g: Gates): SettingEntry[] {
  return entries.filter((entry) => !entry.visible || entry.visible(g))
}

export function visibleCategories(shown: SettingEntry[]): Category[] {
  return categories.filter((category) => shown.some((entry) => entry.category === category.id && !entry.link))
}

export function categoryOf(id: string, shown: SettingEntry[]): Category | undefined {
  const categoryID = categories.some((category) => category.id === id) ? id : shown.find((entry) => entry.id === id && !entry.link)?.category
  return visibleCategories(shown).find((category) => category.id === categoryID)
}

export function search(query: string, shown: SettingEntry[]): SettingEntry[] {
  const tokens = query.toLowerCase().split(/\s+/).filter(Boolean)
  const titles = new Map(categories.map((category) => [category.id, category.title]))
  const hits = shown.filter((entry) => {
    const text = [entry.label, entry.help, entry.keywords, titles.get(entry.category)].join(' ').toLowerCase()
    return tokens.every((token) => text.includes(token))
  })
  const inLabel = (entry: SettingEntry) => tokens.every((token) => entry.label.toLowerCase().includes(token))
  return [...hits.filter(inLabel), ...hits.filter((entry) => !inLabel(entry))]
}
