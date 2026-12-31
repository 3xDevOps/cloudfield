import { createContext, useContext, useMemo, useSyncExternalStore } from 'react'
import { useShallow } from 'zustand/react/shallow'
import { capability, type Capability } from '@/lib/capability'
import { useClock } from '@/lib/clock'
import { needsYou, sessionContext, type StateContext } from '@/lib/needs-you'
import { allowed, isAdminRole } from '@/lib/permissions'
import { resolveMember } from '@/lib/member-name'
import { isSudo } from '@/lib/run-requests'
import { presentRun, type PresentationState, type RunPresentation, type StateCause, type StateSurface } from '@/lib/status'
import { sandboxFeature, sessionCleanupFeature, sessionCleanupPreviewFeature, type Member, type Run, type RunWait, type ServerInfo } from '@/lib/types'
import { unansweredQuestions } from '@/store/collaboration'
import { commandName } from '@/store/updates'
import { runPeople, runWatchers } from '@/store/presence'
import type { RunRecord } from '@/store/runs'
import type { Route } from '@/store/ui'
import { useStore, type RootState } from '@/store'
import { runLabel } from '@/lib/status'
import { runFacts, type ChildRunFacts } from '@/store/workflow'
import {
  descendantRuns,
  listedRuns,
  needsYouByWorkspace,
  sidebarGroups,
  stateContextOf,
  type RunRow,
  type SidebarGroup,
} from '@/store/selectors'

/** The child runs below `rootIDs` as workflow rows. */
export function useChildRunFacts(rootIDs: string[]): ChildRunFacts[] {
  const now = useClock()
  const key = useStore((s) => {
    const ctx = stateContextOf(s, now)
    return JSON.stringify(descendantRuns(s.runs, rootIDs).map((run): ChildRunFacts => {
      const shown = presentRun(run, ctx)
      return { ...runFacts(run, shown, runLabel(run), shown.needsYou !== undefined), runId: run.id, parentRunId: run.parent_run_id! }
    }))
  })
  return useMemo(() => JSON.parse(key) as ChildRunFacts[], [key])
}

export function useStateContext(): StateContext {
  const now = useClock()
  const fields = useStore(useShallow((s) => stateContextOf(s, 0)))
  return useMemo(() => ({ ...fields, now }), [fields, now])
}

/** The owner filter's member, after merges; empty once hydrated members name no such member, so a removed one cannot leave the lists empty. */
export function ownerFilterOf(s: RootState): string {
  const { member } = resolveMember(s, s.ownerFilter)
  return member ? member.id : s.hydrated ? '' : s.ownerFilter
}

export function useOwnerFilter(): string {
  return useStore(ownerFilterOf)
}

export function useAccountNeeds() {
  const proposals = useStore((s) => s.mergeProposals)
  const viewer = useStore((s) => s.info?.member.id)
  const ignored = useStore((s) => s.ignoredKeys)
  return useMemo(() => {
    const mine = proposals.filter((proposal) => proposal.minted_id === viewer)
    return {
      merges: mine.filter((p) => !ignored.has(`merge:${p.id}`)),
      ignoredMerges: mine.filter((p) => ignored.has(`merge:${p.id}`)),
    }
  }, [proposals, viewer, ignored])
}

export function useSidebarGroups(): SidebarGroup[] {
  const ctx = useStateContext()
  const workspace = useStore((s) => s.activeWorkspace)
  const owner = useOwnerFilter()
  const besides = useAccountNeeds().merges.length + useStore((s) => s.mentionCount)
  return useMemo(() => sidebarGroups({ workspace, owner, ctx }, besides), [workspace, owner, ctx, besides])
}

export function useNeedsYouByWorkspace(): Record<string, number> {
  const ctx = useStateContext()
  return useMemo(() => needsYouByWorkspace(ctx), [ctx])
}

export function useRunPresentation(run: RunRecord, surface?: StateSurface): RunPresentation {
  const now = useClock()
  const key = useStore((s) => {
    const shown = presentRun(run, stateContextOf(s, now), surface)
    return JSON.stringify([shown.state, shown.reason, shown.next, shown.cause, shown.wait])
  })
  return useMemo(() => {
    const [state, reason, next, cause, wait] = JSON.parse(key) as [PresentationState, string, string | undefined, StateCause | undefined, RunWait | undefined]
    return { state, reason, ...(next !== undefined && { next }), ...(cause !== undefined && { cause }), ...(wait && { wait }) }
  }, [key])
}

/** The session itself still offers actions for ignored notifications. */
export function useSessionNeed(run: RunRecord) {
  const now = useClock()
  return useStore((s) => needsYou(run, sessionContext(run, stateContextOf(s, now))))
}

/** When the state began, including ignored requests on the session itself. */
export function useRunSince(run: RunRecord, state: PresentationState, surface?: StateSurface): string {
  const now = useClock()
  const since = useStore((s) => {
    const context = stateContextOf(s, now)
    const ctx = surface ? sessionContext(run, context) : context
    return needsYou(run, ctx)?.since(run, ctx)
  })
  return since ?? (state === 'ready' && run.review_changed_at ? run.review_changed_at : run.stateChangedAt)
}

/** Which of these runs need the viewer; stable while that set is. */
export function useNeedsYouRuns(ids: string[]): ReadonlySet<string> {
  const now = useClock()
  const needy = useStore(
    useShallow((s) => {
      const ctx = stateContextOf(s, now)
      return ids.filter((id) => s.runs[id] && presentRun(s.runs[id], ctx).needsYou !== undefined)
    }),
  )
  return useMemo(() => new Set(needy), [needy])
}

/** One run's record; re-renders only when that run changes. */
export function useRun(runID: string): RunRecord | undefined {
  return useStore((s) => s.runs[runID])
}

/** Who is on a run, in the order `runPeople` gives; stable while that list is. */
export function useRunPeople(run: RunRecord): string[] {
  return useStore(useShallow((s) => runPeople(run, runWatchers(s.presence, run.id), s)))
}

/** The IDs of a workspace's runs, every run when it is empty; stable while that set is. */
export function useRunIDs(workspace: string): string[] {
  return useStore(
    useShallow((s) =>
      Object.values(s.runs)
        .filter((run) => !workspace || run.workspace_id === workspace)
        .map((run) => run.id),
    ),
  )
}

export function useRunInput(run: Run) {
  const questions = useStore((s) => run.unanswered_questions ??
    unansweredQuestions(s.roomMessages[run.id] ?? []).filter((m) => m.actor_id !== run.member_id).length)
  const requests = run.pending_inputs ?? []
  const native = requests.length
  const parts: string[] = []
  const sudo = requests.filter(isSudo).length
  if (sudo > 0) parts.push(`${sudo} sudo command${sudo === 1 ? '' : 's'} to allow`)
  for (const [kind, label] of [
    ['question', 'question'],
    ['permission', 'permission request'],
    ['form', 'form'],
    ['extension_ui', 'extension dialog'],
  ] as const) {
    const count = requests.filter((request) => !isSudo(request) && request.kind === kind).length
    if (count > 0) parts.push(`${count} ${label}${count === 1 ? '' : 's'} in Terminal`)
  }
  if (questions > 0) parts.push(`${questions} unanswered question${questions === 1 ? '' : 's'} in the session's notes`)
  return {
    count: native + questions,
    questions,
    summary: parts.join('; '),
  }
}

export function useListedRuns(workspace: string): RunRow[] {
  const ctx = useStateContext()
  return useMemo(() => listedRuns(workspace, ctx), [workspace, ctx])
}

const workspaceAccessFeature = 'workspace-access'

export function useCapability(): Capability {
  const caps = useStore((s) => s.capabilities)
  const linearConnected = useStore((s) => s.linear?.connected === true)
  // A painted snapshot may be out of date about the switch; only live state offers the page.
  const knowledgeOn = useStore((s) => s.hydrated && s.staleSince === null && Object.values(s.workspaces).some((w) => w.knowledge === true))
  return useMemo(() => ({ ...capability(caps), linearConnected, knowledgeOn }), [caps, linearConnected, knowledgeOn])
}

/** Both gateways may advertise "*". Only the live server can offer cleanup to this member. */
export function cleanupAccess(s: RootState) {
  const { info, identityKey } = s
  if (!s.hydrated || s.staleSince !== null || s.streamDead || !identityKey || !info?.features) return null
  const cap = capability(s.capabilities)
  const canDelete = info.features.includes(sessionCleanupFeature) && cap.hasMethod('run.cleanup.delete')
  if (!canDelete && !info.features.includes(sessionCleanupPreviewFeature)) return null
  const { member } = info
  if (!member.id || !member.role || !allowed('kill', member, { owner: member.id })) return null
  if (!['run.delete', 'run.cleanup.list', 'run.cleanup.estimate'].every(cap.hasMethod)) return null
  return { identity: JSON.stringify([identityKey, member.id, member.role, s.accessChanges, canDelete]), canDelete }
}

/** The client command for text a person runs on this machine; see commandName. */
export function useCommandName(): ReturnType<typeof commandName> {
  return useStore((s) => commandName(s.update))
}

/** Null before hydration. An admin affordance needs this as well as the
 * gateway capability: the local gateway advertises every method to anyone. */
export function useSelfRole(): Member['role'] | null {
  return useStore((s) => s.info?.member.role ?? null)
}

/** Both null before hydration. With a workspace, the role is the caller's there, which is what allowed() must be asked. */
export function useSelf(workspaceID?: string | null): { id: string | null; role: Member['role'] | null } {
  const id = useStore((s) => s.info?.member.id ?? null)
  const role = useWorkspaceRole(workspaceID)
  return useMemo(() => ({ id, role }), [id, role])
}

/**
 * Whether a per-member read can be filed under the identity hydration sets;
 * one sent before it is repeated once it lands. An unlinked gateway hydrates
 * with no identity.
 */
export function useIdentityKnown(): boolean {
  return useStore((s) => s.identityKey !== null || s.hydrated)
}

/** Whether the caller is an admin or a super admin: may create workspaces and invite. False until hydrated. */
export function useIsAdmin(): boolean {
  return useStore((s) => isAdminRole(s.info?.member.role))
}

/**
 * Whether the caller administers the server itself: a super admin, or an admin
 * of a server that predates workspace-scoped access, which reports its
 * administrator as admin. False until hydrated.
 */
/** Whether the server scopes access by workspace; older servers do not. */
export function useWorkspaceAccessServer(): boolean {
  return useStore((s) => !!s.info?.features?.includes(workspaceAccessFeature))
}

export function useSandboxServer(): boolean {
  return useStore((s) => !!s.info?.features?.includes(sandboxFeature))
}

/** Whether the server keeps the Assistant's memory and rules (release switch `-assistant-memory`). */
export function useAssistantMemory(): boolean {
  return useStore((s) => !!s.info?.features?.includes('assistant-memory'))
}

/** Whether the server's awake-settings option is on: the Awake sessions settings and a waiting launch's list of awake sessions. */
export function useAwakeSettings(): boolean {
  return useStore((s) => !!s.info?.features?.includes('awake-settings'))
}

export function useMachineManagement(): boolean {
  return useStore((s) => !!s.info?.features?.includes('machine-management'))
}

/** Whether the server's assistant-actions option is on: the Assistant's daily actions and the person's own parts of them, such as Annotate. */
export function useAssistantActions(): boolean {
  return useStore((s) => !!s.info?.features?.includes('assistant-actions'))
}

/** Whether rules saved while memory was on still apply after it was switched off: the Rules page stays, read-mostly. */
export function useAssistantRules(): boolean {
  return useStore((s) => !!s.info?.features?.includes('assistant-rules'))
}

/** Whether the server keeps added logins: it serves agent.login.* and honours login on run.launch. */
export function useLoginsServer(): boolean {
  return useStore((s) => !!s.info?.features?.includes('logins'))
}

/** Whether the member reaches workspaces only through a grant, so an empty list waits on the workspace owner or a super admin. */
export function waitsForGrant(info: ServerInfo | null | undefined): boolean {
  return info?.member.role === 'collaborator' && !!info.features?.includes(workspaceAccessFeature)
}

/** Whether live, not saved, state shows no workspace for a member who waits for a grant. */
export function useWaitingForGrant(): boolean {
  return useStore((s) => s.hydrated && s.staleSince === null && Object.keys(s.workspaces).length === 0 && waitsForGrant(s.info))
}

export function useIsSuperAdmin(): boolean {
  return useStore((s) => administersServer(s.info))
}

/** useIsSuperAdmin outside a component. */
export function administersServer(info: ServerInfo | null | undefined): boolean {
  const role = info?.member.role
  return role === 'super_admin' || (role === 'admin' && !info?.features?.includes(workspaceAccessFeature))
}

/**
 * The caller's role in one workspace, as workspace.list reports it. A server
 * that does not report one leaves the server role, which is the old rule.
 */
export function useWorkspaceRole(workspaceID: string | null | undefined): Member['role'] | null {
  return useStore((s) => (workspaceID ? s.workspaces[workspaceID]?.role : undefined) ?? s.info?.member.role ?? null)
}

/** Whether the caller administers this workspace: its owner, or a super admin. */
export function useIsWorkspaceAdmin(workspaceID: string | null | undefined): boolean {
  return isAdminRole(useWorkspaceRole(workspaceID))
}

/** A saved snapshot is on screen: what it shows may be answered already, so nothing may act on it. */
export function useStale(): boolean {
  return useStore((s) => s.staleSince !== null)
}

function subscribeResize(notify: () => void) {
  window.addEventListener('resize', notify)
  return () => window.removeEventListener('resize', notify)
}

/** The width of `main` with nothing docked beside it. */
export function useMainWidth(): number {
  const sidebar = useStore((s) => (s.sidebarCollapsed ? 0 : s.sidebarWidth))
  const innerWidth = useSyncExternalStore(subscribeResize, () => window.innerWidth)
  return innerWidth - sidebar
}

/** While New session covers the page it was opened from, that page's route; null while the page shows. */
export const CoveredRoute = createContext<Route | null>(null)

/** Selects from the route of the page a component is on, which stays as it was left while New session covers it. */
export function usePageRoute<T>(select: (route: Route) => T): T {
  const covered = useContext(CoveredRoute)
  return useStore((s) => select(covered ?? s.route))
}
