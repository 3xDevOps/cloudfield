import type { Fallback, ChildRunsChoice } from '@/components/launch/launch-options'
import type { LimitsDraft } from '@/components/launch/run-limits'
import type { LaunchMode, LinearLink, Permission } from '@/lib/types'
import { message } from '@/lib/format'
import type { LaunchFollowUp } from '@/store/palette'

export type BranchStart =
  | { name: string; workspace?: boolean; continue: boolean }
  | { number: number; title?: string; repository?: string; head_branch?: string; head_repository?: string; base_branch?: string }

export interface LaunchDraft {
  version: 1
  id: string
  workspace: string
  extras: string[]
  account: string
  fallback: Fallback
  permission: Permission
  childRuns: ChildRunsChoice
  limits: LimitsDraft
  harness: string
  mode: LaunchMode
  model: string
  effort: string
  task: string
  /** The branch name typed for the launch; absent for none. */
  branch?: string
  start?: BranchStart
  /** The machine picked for the launch; absent for Automatic. */
  machine?: string
  /** The Linear issue the launch will link; absent for none. */
  linear?: LinearLink
  /** The login picked for the launch, with its name to show while the list is read; absent for Automatic. */
  login?: { id: string; name: string }
  codexLogin?: { id: string; name: string; owner: string; kind: 'api_key' | 'subscription' }
  /** The question from Needs you a successful launch settles; absent for none. */
  followUp?: LaunchFollowUp
  /** The form was brought back: restored, read after a reload or collapsed with a task. Its Cancel reads Delete draft. */
  reopened?: true
  /** When X closed the form; set only on the closed drafts New session offers to restore. */
  closedAt?: string
}

export const launchDraftGatewayPending = 'This browser\'s gateway has not answered yet, so launch drafts are kept in memory only.'

const storageKey = (identity: string, closed: boolean) => `aether.launch-draft${closed ? 's.closed' : ''}.v1:${encodeURIComponent(identity)}`
const strings = (value: unknown): value is string[] => Array.isArray(value) && value.every((item) => typeof item === 'string')

export function readLaunchDraft(identity: string, persistent = true): { draft: LaunchDraft | null; error: string | null } {
  if (!persistent) return { draft: null, error: null }
  try {
    const draft: unknown = JSON.parse(localStorage.getItem(storageKey(identity, false)) ?? 'null')
    if (draft === null) return { draft: null, error: null }
    return validDraft(draft, false) ? { draft: { ...draft, reopened: true }, error: null } : { draft: null, error: 'Saved launch draft has an invalid format.' }
  } catch (error) {
    return { draft: null, error: `Could not read saved launch draft: ${message(error)}` }
  }
}

/** The drafts closed with X, newest first; unreadable entries are left out and reported. */
export function readClosedLaunchDrafts(identity: string, persistent = true): { drafts: LaunchDraft[]; error: string | null } {
  if (!persistent) return { drafts: [], error: null }
  try {
    const stored: unknown = JSON.parse(localStorage.getItem(storageKey(identity, true)) ?? '[]')
    const drafts = Array.isArray(stored) ? stored.filter((draft): draft is LaunchDraft => validDraft(draft, true)) : []
    return { drafts, error: Array.isArray(stored) && drafts.length === stored.length ? null : 'A saved closed launch draft has an invalid format.' }
  } catch (error) {
    return { drafts: [], error: `Could not read saved closed launch drafts: ${message(error)}` }
  }
}

function validStart(start: BranchStart | undefined) {
  if (start === undefined) return true
  if (!start || typeof start !== 'object') return false
  if ('number' in start) return Number.isSafeInteger(start.number) && start.number > 0 &&
    [start.title, start.repository, start.head_branch, start.head_repository, start.base_branch].every((part) => part === undefined || typeof part === 'string')
  return typeof start.name === 'string' && !!start.name && typeof start.continue === 'boolean' &&
    (start.workspace === undefined || typeof start.workspace === 'boolean')
}

function validDraft(value: unknown, closed: boolean): value is LaunchDraft {
  const draft = value as LaunchDraft | null
  return !(!draft || typeof draft !== 'object' || draft.version !== 1 || !draft.id || (closed ? typeof draft.closedAt !== 'string' : draft.closedAt !== undefined) ||
    !['id', 'workspace', 'account', 'harness', 'model', 'effort', 'task'].every((key) => typeof draft[key as keyof LaunchDraft] === 'string') ||
    !strings(draft.extras) || !draft.fallback || typeof draft.fallback.off !== 'boolean' ||
    !(draft.fallback.order === null || strings(draft.fallback.order)) || !strings(draft.fallback.excluded) ||
    !(draft.reopened === undefined || draft.reopened === true) ||
    !['root', 'default', 'isolated'].includes(draft.permission) || !['', 'on', 'off'].includes(draft.childRuns) ||
    !(draft.branch === undefined || typeof draft.branch === 'string') ||
    !(draft.machine === undefined || typeof draft.machine === 'string') ||
    !validStart(draft.start) ||
    !(draft.linear === undefined || (typeof draft.linear?.identifier === 'string' && typeof draft.linear.url === 'string')) ||
    !(draft.login === undefined || (typeof draft.login?.id === 'string' && typeof draft.login.name === 'string')) ||
    !(draft.codexLogin === undefined || (typeof draft.codexLogin?.id === 'string' && typeof draft.codexLogin.name === 'string' &&
      typeof draft.codexLogin.owner === 'string' && ['api_key', 'subscription'].includes(draft.codexLogin.kind))) ||
    !(draft.followUp === undefined || (typeof draft.followUp?.question === 'string' && typeof draft.followUp.workspace === 'string')) ||
    !['tui', 'acp', 'headless'].includes(draft.mode) || !draft.limits ||
    !['cpus', 'memory', 'pids'].every((key) => typeof draft.limits[key as keyof LimitsDraft] === 'string'))
}

export function saveLaunchDraft(identity: string | null, draft: LaunchDraft | null, persistent = true): string | null {
  if (!identity || (draft && !persistent)) return null
  try {
    if (draft) localStorage.setItem(storageKey(identity, false), JSON.stringify(draft))
    else localStorage.removeItem(storageKey(identity, false))
    return null
  } catch (error) { return message(error) }
}

export function saveClosedLaunchDrafts(identity: string | null, drafts: LaunchDraft[], persistent = true): string | null {
  if (!identity || !persistent) return null
  try {
    if (drafts.length) localStorage.setItem(storageKey(identity, true), JSON.stringify(drafts))
    else localStorage.removeItem(storageKey(identity, true))
    return null
  } catch (error) { return message(error) }
}

/** Removes the open form's draft and every closed draft. */
export function clearLaunchDraft(identity: string | null): string | null {
  if (!identity) return null
  try {
    localStorage.removeItem(storageKey(identity, false))
    localStorage.removeItem(storageKey(identity, true))
    return null
  } catch (error) { return message(error) }
}
