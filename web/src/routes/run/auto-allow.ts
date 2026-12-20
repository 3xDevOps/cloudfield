import type { AutoAllow, PermissionPrompts, Run } from '@/lib/types'

export const autoAllowFeature = 'auto-allow'
export const permissionPromptDefaultsFeature = 'permission-prompt-defaults'

export function implicitAllow(prompts: PermissionPrompts | undefined, defaults: boolean | undefined): boolean {
  return !!defaults && prompts?.state === 'allow' && !prompts.set_at
}

/**
 * Cloudfield's Always allow choices a permission card offers: the request's allow_once option, whether "all my sessions"
 * applies, and whether the session certainly gets a choice of its own from "all my sessions", which only its Details
 * turn off: when it follows someone else's choice, or the server ended its own. A plain `off` may be one the setting
 * removes, so it says nothing.
 */
export interface AlwaysOffer {
  optionID: string
  member: boolean
  ownChoice: boolean
}

type AutoAllowRun = Pick<Run, 'acp' | 'mode' | 'status' | 'member_id' | 'launched_by' | 'auto_allow' | 'auto_allow_off' | 'auto_allow_lost_by'>

/** A session's request as the session stream carries it. */
interface AlwaysRequest {
  id: string
  kind: string
  status?: string
  tool_kind?: string
  tool_call_id?: string
  options?: { id: string; kind?: string }[]
}

/** The ACP tool kinds the server answers for; it refuses `always` for `switch_mode`, an empty kind or one ACP does not name. */
const answerableKinds = new Set(['read', 'edit', 'delete', 'move', 'search', 'execute', 'think', 'fetch', 'other'])

export const pageAnswerableKinds = new Set(['execute'])

/** Only a running Enhanced session that is not Background can be turned on; the server refuses anything else with -32002. */
export function autoAllowLive(run: Pick<Run, 'acp' | 'mode' | 'status'>): boolean {
  return !!run.acp && run.mode !== 'headless' && (run.status === 'running' || run.status === 'needs-attention')
}

/**
 * The server takes `always` only with the allow_once option of an agent's
 * permission request to use a tool: never a sudo request, a question, a link
 * request or a change of mode (which includes approving a plan), and only
 * when one option has that id. "All my sessions" needs the viewer to have
 * launched the session and still own it; a session from before launchers
 * were recorded has no launcher.
 */
export function alwaysOffer(request: AlwaysRequest, run: AutoAllowRun, viewer: string | undefined, supported: boolean): AlwaysOffer | undefined {
  if (!supported || !autoAllowLive(run)) return undefined
  const optionID = toolRequest(request)
  if (!optionID) return undefined
  const decided = !!run.auto_allow_lost_by || (!!run.auto_allow && run.auto_allow.source !== 'default' && run.auto_allow.set_by !== viewer)
  return { optionID, member: !!viewer && run.member_id === viewer && run.launched_by === viewer, ownChoice: decided }
}

/** The allow_once option id of a pending agent request to use a tool, which Always allow can answer; undefined for anything else. */
export function toolRequest(request: AlwaysRequest): string | undefined {
  if (request.kind !== 'permission' || (request.status !== undefined && request.status !== 'pending') || request.id.startsWith('sudo-')) return undefined
  // Pi's adapter carries UI prompts as permission requests.
  if (request.tool_call_id?.startsWith('pi-ui-') || !answerableKinds.has(request.tool_kind ?? '')) return undefined
  const options = request.options ?? []
  const [option, other] = options.filter((o) => o.kind === 'allow_once')
  if (other) return undefined
  if (!option?.id.trim() || options.filter((o) => o.id === option.id).length !== 1) return undefined
  return option.id
}

export function autoAllowLabel(auto: AutoAllow): string {
  return auto.source === 'default' ? 'Auto-allow' : 'Always allow on'
}

export const stillAsked = 'Sudo requests, plan approvals, questions and link requests still ask you.'

export const sessionAlwaysNote = 'Allows this and every later tool request in this session and its subsessions, except any whose Always allow was ended, until you turn it off in the session\'s Details.'

export function memberAlwaysNote(sessions: number | undefined, ownChoice = false): string {
  const where = sessions === undefined ? 'all your running Enhanced sessions' : `your ${sessions} running Enhanced session${sessions === 1 ? '' : 's'}`
  const off = ownChoice ? ' This session gets its own, which you turn off in its Details.' : ''
  return `Allows this and every later tool request in ${where}, and in Enhanced sessions you launch from now on. Turn it off in Settings > Launch.${off}`
}

/** Where the choice that covers a session comes from, for "Always allow on · from …". */
export function autoAllowSource(auto: AutoAllow, viewer: string | undefined, name: (id: string) => string): string {
  if (auto.source === 'default') return 'Cloudfield default'
  switch (auto.from) {
    case 'session':
      return 'set on this session'
    case 'parent':
      return 'inherited from its parent session'
    case 'member':
      return auto.set_by === viewer ? 'from your setting' : `from ${name(auto.set_by)}'s setting`
  }
}

type ChoiceRun = Pick<Run, 'auto_allow' | 'auto_allow_off'>

/** The session's own choice, which `run.auto_allow.set` must be told it replaces: `inherit` when it has none. */
export function ownChoice(run: ChoiceRun): 'on' | 'off' | 'inherit' {
  if (run.auto_allow?.from === 'session') return 'on'
  return run.auto_allow_off === 'session' ? 'off' : 'inherit'
}

type FollowRun = AutoAllowRun & ChoiceRun & Pick<Run, 'parent_run_id' | 'detached' | 'auto_allow_lost_by'>

/** What removing a session's own `off` makes it follow: its parent session's choice, or the owner's setting. */
export type Follow = { to: 'parent'; auto: Exclude<AutoAllow, { source: 'default' }> } | { to: 'setting' }

/**
 * Only the session's owner may remove its own `off`, and it is offered only when that would make the session stop
 * asking. Without its own choice a session follows the nearest choice up its attached parents, else its owner's setting
 * when the owner launched it and owns every session above it. A running Enhanced parent's record resolves its own chain,
 * so it says which; any other parent's record carries no state, so what the session would follow is unknown and
 * nothing is offered.
 */
export function followTarget(run: FollowRun, parent: FollowRun | undefined, viewer: string | undefined, setting: 'ask' | 'allow' | undefined): Follow | undefined {
  if (run.auto_allow_off !== 'session' || !autoAllowLive(run) || !viewer || run.member_id !== viewer) return undefined
  // The server refuses `inherit` on a session whose choice it ended; only a fresh turn-on brings it back.
  if (run.auto_allow_lost_by) return undefined
  const covered = setting === 'allow' && run.launched_by === viewer
  if (!run.parent_run_id || run.detached) return covered ? { to: 'setting' } : undefined
  if (!parent || !autoAllowLive(parent)) return undefined
  if (parent.auto_allow && parent.auto_allow.from !== 'member') return { to: 'parent', auto: parent.auto_allow }
  return covered && parent.auto_allow?.from === 'member' && parent.member_id === viewer ? { to: 'setting' } : undefined
}
