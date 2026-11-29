import type { AutoAllow, Run } from '@/lib/types'
import type { SessionOption, SessionRequest } from '@/lib/session-types'

export const autoAllowFeature = 'auto-allow'

/** Cloudfield's Always allow choices a permission card offers: the request's allow_once option, and whether "all my sessions" applies. */
export interface AlwaysOffer {
  option: SessionOption
  member: boolean
}

type AutoAllowRun = Pick<Run, 'acp' | 'status' | 'member_id' | 'launched_by'>

/** Only a running Enhanced session can be turned on; the server refuses anything else with -32002. */
export function autoAllowLive(run: Pick<Run, 'acp' | 'status'>): boolean {
  return !!run.acp && (run.status === 'running' || run.status === 'needs-attention')
}

/**
 * The server takes `always` only with the allow_once option of an agent's
 * permission request to use a tool: never a sudo request, a question, a link
 * request or a change of mode (`switch_mode`, which includes approving a
 * plan). "All my sessions" needs the viewer to have launched the session
 * and still own it; a session from before launchers were recorded has no
 * launcher.
 */
export function alwaysOffer(request: SessionRequest, toolKind: string | undefined, run: AutoAllowRun, viewer: string | undefined, supported: boolean): AlwaysOffer | undefined {
  if (!supported || !autoAllowLive(run)) return undefined
  if (request.kind !== 'permission' || request.status !== 'pending' || request.id.startsWith('sudo-')) return undefined
  if ((request.tool_kind ?? toolKind) === 'switch_mode') return undefined
  const option = request.options?.find((o) => o.kind === 'allow_once')
  if (!option) return undefined
  return { option, member: !!viewer && run.member_id === viewer && run.launched_by === viewer }
}

export function memberAlwaysNote(sessions: number | undefined): string {
  const where = sessions === undefined ? 'all your running sessions' : `your ${sessions} running session${sessions === 1 ? '' : 's'}`
  return `Answers this and every later tool request in ${where}, and in sessions you launch from now on. Sudo requests, plan approvals, questions and link requests still ask. Turn it off in Settings.`
}

/** Where the choice that covers a session comes from, for "Always allow on · from …". */
export function autoAllowSource(auto: AutoAllow, viewer: string | undefined, name: (id: string) => string): string {
  switch (auto.from) {
    case 'session':
      return 'this session'
    case 'parent':
      return 'its parent session'
    case 'member':
      return auto.set_by === viewer ? 'your setting' : `${name(auto.set_by)}'s setting`
  }
}

/** The run's own `off` hides a member setting that would cover it: only its owner, who launched it, can make it follow that setting again. */
export function offersFollow(run: AutoAllowRun & { auto_allow?: AutoAllow }, viewer: string | undefined, setting: 'ask' | 'allow' | undefined): boolean {
  return !run.auto_allow && autoAllowLive(run) && setting === 'allow' && !!viewer && run.member_id === viewer && run.launched_by === viewer
}
