import { dequal } from 'dequal'
import { toast } from 'sonner'
import { api, ApiError, type Api, type ApiErrorData, type TypingSignalParams } from '@/lib/api'
import { edgeHost, errorSentence, message } from '@/lib/format'
import { watchForwards } from '@/lib/ports'
import { watchPush } from '@/lib/push'
import { backoff, connectEvents, onWake, type ConnectionState } from '@/lib/stream'
import { allowSnapshot, clearSnapshot, forgetTerminalHistory, keptInBrowser, paintSnapshot, refuseSnapshot, saveSnapshot } from '@/lib/snapshot-cache'
import { redirectRoute } from '@/lib/url-state'
import { clearLaunchDraft } from '@/components/launch/draft'
import { autoAllowFeature, autoAllowLive, permissionPromptDefaultsFeature } from '@/routes/run/auto-allow'
import type {
  CoordMessageAckedPayload,
  CoordMessagePayload,
  EdgePath,
  EdgeRefusal,
  Event,
  GatewayCapabilities,
  ServerInfo,
  GitBranchPayload,
  LinkStatus,
  OverlapPayload,
  RunAccountPayload,
  RunArchivedPayload,
  RunControllerPayload,
  RunDiffPayload,
  RunEffortPayload,
  RunSleepPayload,
  RunInputPayload,
  RunPRPayload,
  RunModelPayload,
  RunProtectedPayload,
  RunResumeWaitingPayload,
  RunRetentionPayload,
  RunReviewPayload,
  RunStatusPayload,
  RunTitlePayload,
  ServerUpdatePayload,
  SideQuestion,
} from '@/lib/types'
import type { RootStore } from '@/store'
import type { AgentPayload } from '@/store/activity'
import { applyAssistantNotice, noteServerTime } from '@/store/assistant-notice'
import { batchNotifications } from '@/store/batch'
import { anchorOf, diffSnapshot } from '@/store/diff'
import { coalesce } from '@/store/coalesce'
import { tileList, viewContext, withMain } from '@/store/tiles'
import { keepsLaunches, launchUnsettled, loadWaitingLaunches, refreshWaitingLaunches } from '@/store/waiting-launches'
import { isProvisional } from '@/store/collaboration'
import { loadDevices } from '@/store/devices'
import { applyWatchChanged } from '@/store/watch-notice'
import { loadWatches } from '@/store/watches'
import { readServerStatus, serverStatusPending } from '@/store/updates'
import { loadMergeProposals } from '@/store/members'
import { loadEdge } from '@/store/edge'
import { loadLinear } from '@/store/linear'
import { loadMachines } from '@/store/machines'
import { pausedFromTimeline } from '@/store/board'
import { interruptionPrefix } from '@/store/sessions'
import { isReread } from '@/lib/events'
import { laneEventTypes } from '@/store/lanes'
import { scheduleBudgetRead, type BudgetPayload } from '@/store/cost'
import { touchChildren } from '@/store/child-touches'
import { readRunList, readRunsByID, rereadRuns, watchActiveHistory } from '@/store/run-history'
import { autoAllowFields, sameRequests } from '@/store/runs'
import { inMessageScope, loadMessagePage, unreadMessageScopes } from '@/store/messages'
import { watchOutcomeSeen } from '@/store/outcome-seen'
import { serverUpdateApplying, type UnreachableKind } from '@/store/server'
import { historyBudget } from '@/store/lanes'
import { readCarryTree } from '@/store/carry-tree'

/**
 * The local gateway reports a dead transport as 503 with the failing hop in the
 * message ("network unreachable: ..." or "server unreachable: ..."), and a
 * refusal on the edge path in `data.refusal`. A fetch TypeError means the
 * origin serving this page is gone.
 */
function classifyUnreachable(err: unknown, store: RootStore): UnreachableKind | null {
  if (err instanceof ApiError && err.status === 503) {
    if (err.message.includes('network unreachable')) return 'network'
    if (err.message.includes('server unreachable')) return edgeHop(err.message, err.data?.refusal, store) ?? 'server'
  }
  if (err instanceof TypeError) {
    // An unknown gateway is the desktop one: it is the only surface that can
    // fail before the descriptor is read, since the probe seeds it.
    return store.getState().capabilities?.gateway === 'server' ? 'tailnet' : 'gateway'
  }
  return null
}

/** The hop each refusal on the edge path names. */
const refusalHop: Record<EdgeRefusal['kind'], UnreachableKind> = {
  'device-pending': 'device-pending',
  'device-revoked': 'device-revoked',
  'claim-device-revoked': 'device-revoked',
  'not-member': 'not-member',
  'not-signed-in': 'signed-out',
  'token-revoked': 'signed-out',
  'server-not-connected': 'edge-server',
  'server-not-claimed': 'edge-not-claimed',
  'unknown-server': 'edge-refused',
  'too-many-attempts': 'edge-refused',
  'connection-limit': 'edge-refused',
  'server-blocked': 'edge-refused',
  'account-blocked': 'edge-refused',
  'identity-stale': 'edge-refused',
  'edge-refused': 'edge-refused',
  'too-many-waiting': 'server-refused',
  'key-of-another-account': 'server-refused',
  'account-mismatch': 'server-refused',
  'grant-key-mismatch': 'server-refused',
  'claim-user-missing': 'server-refused',
  'claim-account-mismatch': 'server-refused',
  'claim-wrong': 'server-refused',
  'claim-expired': 'server-refused',
  'claim-exhausted': 'server-refused',
  claimed: 'server-refused',
  'claim-member-gone': 'server-refused',
  'claim-member-not-admin': 'server-refused',
  'claim-account-of-another-member': 'server-refused',
  'claim-failed': 'server-refused',
  'join-wrong': 'server-refused',
  'invitation-needs-link': 'server-refused',
  'admit-failed': 'admit-failed',
}

/** Null when nothing on the edge path refused and the edge was reachable. */
function edgeHop(detail: string, refusal: EdgeRefusal | undefined, store: RootStore): UnreachableKind | null {
  if (refusal) return refusalHop[refusal.kind] ?? null
  // An edge that never answered refused nothing; the client's error names
  // its host.
  const edge = store.getState().linkStatus?.edge_url
  if (edge && detail.includes(`${edgeHost(edge)}: `)) return 'edge'
  return null
}

/** Records a failed request, unless it belongs to a connection already
 * torn down: a server switch must not inherit the old server's failure. */
function noteUnreachable(store: RootStore, client: Api, err: unknown, signal: AbortSignal | undefined): void {
  if (signal?.aborted) return
  const data = err instanceof ApiError ? err.data : undefined
  recordUnreachable(store, client, classifyUnreachable(err, store), measuredAt(store, data), retiredText(data))
}

/** The edge's own text when the address dialed refused as retired. */
function retiredText(data: ApiErrorData | undefined): string | undefined {
  return data?.retired ? data.refusal?.refusal : undefined
}

/** The kinds that refuse this member or device access, not just a route to it. */
const accessRefusals: ReadonlySet<UnreachableKind> = new Set(['refused', 'signed-out', 'not-member', 'device-revoked', 'device-pending'])

/** A failure measured on another server than the linked one means the
 * gateway followed a re-link (`cloudfield link --from-edge`) without telling
 * the page. The link is re-read, and a moved link resets the connection
 * like any server switch, keeping the failure: it is the new server's. */
function recordUnreachable(
  store: RootStore,
  client: Api,
  kind: UnreachableKind | null,
  at: Partial<EdgePath> | undefined,
  retiredText?: string,
): void {
  if (kind && accessRefusals.has(kind)) {
    refuseSnapshot(store)
    store.setState({ typing: {}, presence: [] })
  }
  store.getState().setUnreachable(kind, at, retiredText)
  const linked = store.getState().linkStatus?.server_id
  if (!at?.server_id || !linked || at.server_id === linked) return
  if (!store.getState().capabilities?.local?.includes('link.status')) return
  void client
    .localLinkStatus()
    .then((status) => {
      const s = store.getState()
      if (status.server_id === s.linkStatus?.server_id) return
      s.setLinkStatus(status)
      s.reconnect()
      if (status.server_id === at.server_id) s.setUnreachable(kind, at, retiredText)
    })
    .catch(ignore)
}

/** The gateway's own account of where the failure happened, or the server
 * the link pointed at when it gives none. */
function measuredAt(store: RootStore, data: ApiErrorData | undefined): Partial<EdgePath> | undefined {
  if (data?.edge_path) return data.edge_path
  const serverID = store.getState().linkStatus?.server_id
  return serverID ? { server_id: serverID } : undefined
}

function refusalKind(err: ApiError, store: RootStore): UnreachableKind | null {
  if (err.status === 403) return 'refused'
  if (err.message.includes('tailnet identity unavailable')) return 'identity'
  return classifyUnreachable(err, store)
}

/**
 * Reads the session an event names before the event is applied to it: one
 * the store does not hold, and with `held` one it holds too, for an event
 * whose payload does not carry the change. False means the read failed or
 * its connection is gone, so the event is left for the stream to recover.
 * `gone` passes a session the server no longer has: a delete in flight
 * publishes a session's last events before `run.deleted`.
 */
async function readRun(store: RootStore, client: Api, runID: string, signal: AbortSignal | undefined, { gone = false, held = false } = {}): Promise<boolean> {
  if (!held && store.getState().runs[runID]) return true
  try {
    await readRunsByID(store, [runID], client, signal)
  } catch (err) {
    if (gone && err instanceof ApiError && err.status === 404) return true
    noteUnreachable(store, client, err, signal)
    return false
  }
  return !signal?.aborted
}

/**
 * Reads a held session's Always allow state again where no event carries it: the session's record has it only while it runs,
 * and only while the member who chose it may steer. A failed read is retried like any other.
 */
async function readAutoAllow(store: RootStore, client: Api, runID: string, signal: AbortSignal | undefined): Promise<boolean> {
  if (!store.getState().info?.features?.includes(autoAllowFeature) || !store.getState().runs[runID]) return true
  try {
    const fresh = await client.runGet(runID)
    if (!signal?.aborted) store.getState().patchRun(runID, autoAllowFields(fresh))
  } catch (err) {
    if (err instanceof ApiError && err.status === 404) return true
    noteUnreachable(store, client, err, signal)
    return false
  }
  return !signal?.aborted
}

/**
 * Reads the Always allow state of the running Enhanced sessions that use workspace `ws` again: who may steer them
 * follows the workspace's steer-others rule and each member's access to it, and no event about either names a session.
 */
async function readAutoAllowIn(store: RootStore, client: Api, ws: string, signal: AbortSignal | undefined): Promise<boolean> {
  const ids = Object.values(store.getState().runs)
    .filter((r) => autoAllowLive(r)
      && (r.workspace_id === ws || r.repos?.some((repo) => repo.workspace_id === ws)))
    .map((r) => r.id)
  for (const id of ids) {
    if (!(await readAutoAllow(store, client, id, signal))) return false
  }
  return true
}

// Only a completed read of both endpoints can publish a hosted destination.
const snapshots = new WeakMap<RootStore, object>()
const dictationReads = new WeakMap<RootStore, { cancel?: () => void }>()

function dictationFeature(name: string) {
  return name === 'dictation' || name.startsWith('dictation.')
}

function sameDestination(a: ServerInfo | null, b: ServerInfo | null) {
  return a === b || (!!a && !!b && serverIdentity(a) === serverIdentity(b) &&
    a.member.role === b.member.role && a.dictation_server_id === b.dictation_server_id &&
    a.dictation_terms_version === b.dictation_terms_version &&
    dequal((a.features ?? []).filter(dictationFeature), (b.features ?? []).filter(dictationFeature)))
}

// Disk and display name have independent writers while the snapshot is pending.
function mergeInfo(before: ServerInfo | null, current: ServerInfo | null, incoming: ServerInfo) {
  if (!before || !current || current === before || serverIdentity(current) !== serverIdentity(incoming) ||
      current.dictation_server_id !== incoming.dictation_server_id) return incoming
  const info = { ...incoming }
  if (before.disk !== current.disk || before.diskError !== current.diskError) {
    info.disk = current.disk
    info.diskError = current.diskError
  }
  if (before.member.display_name !== current.member.display_name) {
    info.member = { ...incoming.member, display_name: current.member.display_name }
  }
  return info
}

function beginDictationRead(store: RootStore, connection?: ConnectionState) {
  dictationReads.get(store)?.cancel?.()
  const read: { cancel?: () => void } = {}
  dictationReads.set(store, read)
  // Subscribers need the new connection state when deciding whether to cancel a recording.
  store.setState(connection ? { dictationReady: null, connection } : { dictationReady: null })
  const epoch = store.getState().connectionEpoch
  return () => dictationReads.get(store) === read && store.getState().connectionEpoch === epoch
}

function serverIdentity(info: ServerInfo) {
  const origin = typeof window === 'undefined' ? '' : window.location.origin
  return `${origin}\u0000${info.tailnet_hostname ?? ''}\u0000${info.member.id}`
}

function publishDictation(store: RootStore, info: ServerInfo, caps: GatewayCapabilities | null) {
  const state = store.getState()
  if (state.connection === 'offline' || state.connection === 'reconnecting') return
  if (!caps || !sameDestination(state.info, info) || state.capabilities !== caps || !info.dictation_server_id ||
      !info.member.id || state.identityKey !== serverIdentity(info) ||
      !(caps.gateway === 'server' || (caps.gateway === 'local' && caps.dictation_binding === true))) return
  store.setState({ dictationReady: {
    identity: state.identityKey, server: info.dictation_server_id, member: info.member.id, caps,
  } })
}

function retryDictation(store: RootStore, client: Api, signal?: AbortSignal) {
  const read = dictationReads.get(store)
  const before = store.getState()
  if (!read || signal?.aborted || before.connection !== 'live' ||
      (!before.info?.dictation_server_id && !before.capabilities?.dictation_binding)) return
  const current = () => {
    const state = store.getState()
    return !signal?.aborted && dictationReads.get(store) === read && state.connection === 'live' &&
      state.connectionEpoch === before.connectionEpoch && state.identityKey === before.identityKey &&
      state.capabilities === before.capabilities && sameDestination(state.info, before.info)
  }
  const timer = setTimeout(() => {
    cancel()
    if (current()) void refreshDictation(store, client, signal, false)
  }, 500)
  const unsubscribe = store.subscribe(() => {
    if (!current()) cancel()
  })
  function cancel() {
    clearTimeout(timer)
    unsubscribe()
    signal?.removeEventListener('abort', cancel)
    delete read?.cancel
  }
  read.cancel = cancel
  signal?.addEventListener('abort', cancel, { once: true })
}

async function refreshDictation(store: RootStore, client: Api, signal?: AbortSignal, retry = true) {
  const { info: previous, capabilities, identityKey } = store.getState()
  if (!previous?.dictation_server_id && !capabilities?.dictation_binding) return
  const readCurrent = beginDictationRead(store)
  const current = () => {
    const state = store.getState()
    return !signal?.aborted && readCurrent() && state.connection === 'live' &&
      sameDestination(state.info, previous) && state.capabilities === capabilities && state.identityKey === identityKey
  }
  try {
    const [info, caps] = await Promise.all([client.serverInfo(), client.capabilities()])
    if (!info?.member?.id || !caps || !current() || serverIdentity(info) !== identityKey ||
        (capabilities && caps.gateway !== capabilities.gateway)) return
    const state = store.getState()
    if (!state.info || serverIdentity(state.info) !== identityKey || info.member.role !== state.info.member.role) return
    // A replay refresh owns only the dictation fields. Preserve concurrent dashboard updates.
    const features = [
      ...(state.info.features ?? []).filter((name) => !dictationFeature(name)),
      ...(info.features ?? []).filter(dictationFeature),
    ]
    state.setInfo({ ...state.info, features, dictation_server_id: info.dictation_server_id, dictation_terms_version: info.dictation_terms_version })
    state.setCapabilities(caps)
    if (readCurrent() && !signal?.aborted) publishDictation(store, info, caps)
  } catch {
    if (retry && current()) retryDictation(store, client, signal)
  }
}

/** False means the fetch failed or its owner was disposed. */
export async function hydrate(
  store: RootStore,
  client: Api = api,
  signal?: AbortSignal,
): Promise<boolean> {
  if (signal?.aborted) return false
  const s = store.getState()
  const readCurrent = beginDictationRead(store)
  const snapshot = {}
  snapshots.set(store, snapshot)
  const snapshotCurrent = () => snapshots.get(store) === snapshot && store.getState().identityKey === s.identityKey &&
    store.getState().connectionEpoch === s.connectionEpoch && sameDestination(store.getState().info, s.info)
  let freshCapabilities = true
  // A painted snapshot is not a first load: selection and onboarding still apply.
  const first = !s.hydrated || s.staleSince !== null
  try {
    const memberRead = client.memberList()
    const [info, workspaces, members, keptMembers, { runs, history, archived }, overlaps, capabilities] =
      await Promise.all([
        client.serverInfo(),
        client.workspaceListFull(),
        memberRead,
        s.readMembers(memberRead),
        readRunList(store, client),
        // An unreachable conflict radar leaves the chips off and the Overlaps view says why; it must not fail hydration.
        client.runOverlaps().catch((err: unknown) => message(err)),
        // A legacy remote monitor does not serve the endpoint; null keeps the
        // client on its built-in assumptions. A fetch that got no answer
        // (fetch's TypeError) says nothing about the gateway, so the
        // connect probe's answer stands, or hydration fails and retries.
        client.capabilities().catch((err: unknown) => {
          freshCapabilities = false
          if (!(err instanceof TypeError)) return null
          const known = store.getState().capabilities
          if (known) return known
          throw err
        }),
      ])
    if (signal?.aborted) return false
    const incomingIdentity = serverIdentity(info)
    if (first && capabilities?.local?.includes('workspace.selection')) {
      try {
        const saved = await client.localWorkspaceSelection()
        if (signal?.aborted) return false
        // A choice made while startup was fetching outranks the saved one.
        if (store.getState().activeWorkspace === s.activeWorkspace && saved.workspace_id) {
          s.setActiveWorkspace(saved.workspace_id)
        }
      } catch (err) {
        if (signal?.aborted) return false
        // Preferences are optional; report the gateway's error without
        // turning a successful server snapshot into a connection failure.
        toast.error(errorSentence(err))
      }
    }
    if (!snapshotCurrent() || store.getState().capabilities !== s.capabilities) return false
    const previousIdentity = store.getState().identityKey
    const identityChanged = Boolean(previousIdentity) && previousIdentity !== incomingIdentity
    if (identityChanged) {
      clearSnapshot()
      // Reconnects retain drafts; a different authenticated owner must not.
      store.getState().resetFiles()
      store.getState().resetNotes()
      store.getState().resetAssistant()
      store.getState().setLinear(null)
      store.setState({ machines: [], mainServerName: '', machinesOff: '', retryMachines: false })
      store.setState({ invitations: null, revokingInvitations: [], agentModels: {}, mergedInto: {}, deletingRuns: {}, laneHistory: {}, laneBudget: historyBudget, watches: {}, watchNotices: {}, watchesFor: null, closeConfirmation: null, waitingLaunches: {}, ownLaunches: [] })
    }
    s.setCapabilities(capabilities)
    if (capabilities?.local?.includes('link.status')) {
      try {
        const linkStatus = await client.localLinkStatus()
        if (signal?.aborted) return false
        s.setLinkStatus(linkStatus)
        if (first && (linkStatus.linked === true || linkStatus.server_configured === true) && !store.getState().onboardingWorkspace) s.setOnboarded(true)
      } catch {
        ignore()
      }
    }
    if (signal?.aborted || !snapshotCurrent() || store.getState().capabilities !== capabilities) return false
    // A Lanes view may have started a read for the member before, while the link status was awaited:
    // its history goes with that identity, so the view reads for this one without waiting for it.
    if (identityChanged) store.setState({ laneHistory: {} })
    s.setIdentityKey(incomingIdentity)
    noteServerTime(store, info.time)
    s.setInfo(mergeInfo(s.info, store.getState().info, info))
    s.setWorkspaces(workspaces)
    s.setMemberList(identityChanged ? members : keptMembers)
    s.setRuns(runs.filter((run) => !store.getState().deletedWorkspaceIDs.has(run.workspace_id)), history, archived)
    // The snapshot is authoritative for the paused badge; runs without the
    // wire field (a legacy gateway) stay unknown.
    s.seedPaused(
      Object.fromEntries(
        runs
          .filter((r) => r.paused !== undefined)
          .map((r) => [r.id, r.paused === true]),
      ),
    )
    s.setOverlaps(typeof overlaps === 'string' ? [] : overlaps)
    if (typeof overlaps === 'string') s.setOverlapsError(overlaps)
    if (signal?.aborted) return false
    // These reads are extras; a failure must not fail hydration.
    await Promise.all([
      loadDevices(store, client).catch(ignore),
      loadWatches(store, client).catch(ignore),
      loadMergeProposals(store, client),
      loadEdge(store, client).catch(ignore),
    ])
    // Only the nav entry and the header link follow it, so a slow Linear must not hold hydration.
    void loadLinear(store, client).catch(ignore)
    void loadMachines(store, client).catch(ignore)
    if (signal?.aborted) return false
    // A tab or a link may name a launch waiting for room, which is no session
    // yet: read before the tabs of unknown sessions are closed.
    const shown = store.getState()
    const unknown = [...tileList(shown.tiles.root).flatMap((tile) => tile.tabs.map((tab) => tab.runId)), shown.route.params.runId]
      .filter((id) => id && !shown.runs[id])
    // A failed read leaves a link where it points: its page shows the error and asks again.
    const launchesRead = await loadWaitingLaunches(store, client, [...new Set(unknown)], signal).then(() => true, () => false)
    if (signal?.aborted) return false
    s.setHydrated(true)
    store.setState({ staleSince: null })
    // Without that read a waiting launch's tab cannot be told from a deleted session's.
    if (launchesRead) s.pruneTiles()
    const current = store.getState()
    const linked = current.route.params.runId
    const unknownLink = first && current.route === s.route && !!linked && !current.runs[linked] &&
      launchesRead && !current.waitingLaunches[linked]
    if (
      first &&
      (s.route.name === 'board' || s.route.name === 'needs-you' || unknownLink) &&
      current.route === s.route &&
      !current.onboarded &&
      (capabilities?.local?.includes('link.status') === true ||
        ((!current.onboardingWorkspace ||
          workspaces.length === 0 ||
          !!current.workspaces[current.onboardingWorkspace]) &&
          (capabilities?.methods.includes('*') ||
            (capabilities?.methods.includes('member.git') && capabilities.methods.includes('agent.list')))))
    ) {
      redirectRoute(store, { name: 'onboarding', params: {} })
    }
    else if (unknownLink) redirectRoute(store, { name: 'board', params: {} })
    else if (linked) {
      // A link learns the main view beside a panel it opened on, and the repo its Changes shows, so Back and a reload return there.
      const params = withMain(current.tiles, current.route.params, viewContext(current))
      if (params.main !== current.route.params.main || params.repo !== current.route.params.repo) redirectRoute(store, { ...current.route, params })
    }
    s.setUnreachable(null)
    allowSnapshot(store)
    saveSnapshot(store)
    if (!signal?.aborted && readCurrent() && sameDestination(store.getState().info, info) &&
        store.getState().identityKey === incomingIdentity && store.getState().capabilities === capabilities) {
      if (freshCapabilities) publishDictation(store, info, capabilities)
      else retryDictation(store, client, signal)
    }
    return true
  } catch (err) {
    if (signal?.aborted) return false
    const refusedAccess = err instanceof ApiError && (err.status === 401 || err.status === 403)
    if (refusedAccess) refuseSnapshot(store)
    if (refusedAccess && store.getState().staleSince !== null) {
      // Access was withdrawn since the snapshot was saved: show none of it.
      s.setHydrated(false, err.message)
      noteUnreachable(store, client, err, signal)
      return false
    }
    // A failed re-hydration keeps existing data. Once the token is known dead,
    // its recorded recovery hint beats this raw failure.
    if (!store.getState().streamDead) {
      noteUnreachable(store, client, err, signal)
      s.setHydrated(s.hydrated, err instanceof Error ? err.message : String(err))
    }
    return false
  }
}

/** A realtime event only names the mutation, so a missed burst larger than one
 * page needs every page back to the cache boundary. */
async function reconcileRoomHistory(
  store: RootStore,
  client: Api,
  workspaceID: string,
  runID: string,
  targetMessageID?: string,
): Promise<void> {
  const cached = (store.getState().roomMessages[runID] ?? []).filter((message) => !isProvisional(message))
  const cachedIDs = new Set(cached.map((message) => message.id))
  const oldestCachedID = cached[0]?.id
  let before: string | undefined
  let append = cached.length === 0
  const visited = new Set<string>()

  while (true) {
    const page = await client.runRoomList({
      workspace_id: workspaceID,
      run_id: runID,
      ...(before === undefined ? {} : { before }),
      limit: 100,
    })
    store.getState().setRoomPage(runID, page.messages, page.next_before, append)
    const containsTarget = targetMessageID
      ? page.messages.some((message) => message.id === targetMessageID)
      : false
    const overlapsBoundary = oldestCachedID
      ? page.messages.some((message) => message.id === oldestCachedID)
      : page.messages.some((message) => cachedIDs.has(message.id))
    if (
      containsTarget ||
      overlapsBoundary ||
      !page.next_before ||
      visited.has(page.next_before)
    ) return
    visited.add(page.next_before)
    before = page.next_before
    append = true
  }
}

/** Evidence events are summaries, so walk every missed page to the cache boundary. */
async function reconcileEvidenceHistory(
  store: RootStore,
  client: Api,
  workspaceID: string,
  runID: string,
): Promise<void> {
  const cached = store.getState().evidencePackets[runID] ?? []
  const cachedIDs = new Set(cached.map((packet) => packet.id))
  const oldestCachedID = cached[0]?.id
  let before: string | undefined
  let append = cached.length === 0
  const visited = new Set<string>()

  while (true) {
    const page = await client.runEvidenceList({
      workspace_id: workspaceID,
      run_id: runID,
      ...(before === undefined ? {} : { before }),
      limit: 100,
    })
    store.getState().setEvidencePage(runID, page.packets, page.next_before, append)
    const overlapsBoundary = oldestCachedID
      ? page.packets.some((packet) => packet.id === oldestCachedID)
      : page.packets.some((packet) => cachedIDs.has(packet.id))
    if (overlapsBoundary || !page.next_before || visited.has(page.next_before)) return
    visited.add(page.next_before)
    before = page.next_before
    append = true
  }
}

/**
 * Await in sequence order: the cursor must never move past an event still
 * waiting on a fetch. False means only a fresh snapshot repairs the store.
 * Every state read happens after the awaits, never before them.
 */
export async function applyEvent(
  store: RootStore,
  ev: Event,
  client: Api = api,
  signal?: AbortSignal,
): Promise<boolean> {
  if (ev.type === 'run.typing') {
    const state = store.getState()
    if (signal?.aborted || !ev.run_id || !ev.actor_id || ev.actor_id === state.info?.member.id) return true
    const payload = ev.payload as TypingSignalParams | null
    if (payload?.stopped) state.clearTyping(ev.run_id, ev.actor_id, payload.source_id ?? '')
    else state.noteTyping(ev.run_id, ev.actor_id, Date.now(), payload?.text, payload?.idle, payload?.source_id)
    return true
  }
  if (ev.seq > 0 && ev.seq <= store.getState().lastSeq) {
    // Replay resumes strictly after the cursor, so equal is a duplicate. Below
    // it means the server's event log restarted (fresh or restored data dir):
    // forget the cursor and take a fresh snapshot.
    if (ev.seq === store.getState().lastSeq) return true
    store.getState().resetSeq()
    return false
  }
  if (ev.type === 'workspace.deleted') {
    // Record deletion before any fetch: every list writer must reject older
    // snapshots, even while this event's own reconciliation is pending.
    store.getState().removeWorkspace(ev.workspace_id)
  }

  // No workspace.created event exists; without this a new workspace's runs
  // would be stored but rendered nowhere. Device events carry the server
  // scope, which names no workspace.
  if (ev.type !== 'workspace.deleted' && ev.type !== 'member.device' && ev.type !== 'member.merged' && ev.type !== 'member.access' && ev.type !== 'room.mention' && ev.workspace_id && !store.getState().workspaces[ev.workspace_id]) {
    await client
      .workspaceListFull()
      .then(store.getState().setWorkspaces)
      .catch(ignore)
  }

  // A new teammate has no event of their own; without this they render as a raw ID.
  if (ev.actor_id && !store.getState().members[ev.actor_id] && !store.getState().mergedInto[ev.actor_id]) {
    await store.getState().readMembers(client.memberList()).then(store.getState().setMemberList).catch(ignore)
  }

  switch (ev.type) {
    case 'workspace.deleted':
    case 'workspace.access':
    case 'member.access': {
      let destination: { info: ServerInfo; caps: GatewayCapabilities | null } | undefined
      const readCurrent = ev.type === 'member.access' ? beginDictationRead(store) : null
      store.getState().noteAccessChange()
      const before = store.getState()
      const { identityKey } = before
      if (readCurrent) snapshots.set(store, readCurrent)
      const stale = () => signal?.aborted || store.getState().identityKey !== identityKey ||
        (readCurrent && (!readCurrent() || store.getState().connection !== before.connection || store.getState().capabilities !== before.capabilities ||
          !sameDestination(store.getState().info, destination?.info ?? before.info)))
      try {
        const list = await client.workspaceListFull()
        if (stale()) return false
        store.getState().setWorkspaces(list)
        // Losing a workspace drops its runs; regaining one must bring them back.
        if (ev.type === 'member.access') {
          const [{ runs, history, archived }, info, caps] = await Promise.all([
            readRunList(store, client), client.serverInfo(), client.capabilities().catch(() => null),
          ])
          if (stale()) return false
          if (identityKey && serverIdentity(info) !== identityKey) return false
          store.getState().setInfo(mergeInfo(before.info, store.getState().info, info))
          destination = { info, caps }
          store.getState().setRuns(runs, history, archived)
        }
        // Who a member sees follows workspace access.
        const members = await store.getState().readMembers(client.memberList())
        if (stale()) return false
        store.getState().setMemberList(members)
        if (destination?.info.dictation_server_id && readCurrent?.() && !stale() && serverIdentity(destination.info) === identityKey) {
          if (!destination.caps) retryDictation(store, client, signal)
          else store.getState().setCapabilities(destination.caps)
          if (readCurrent() && !signal?.aborted) publishDictation(store, destination.info, destination.caps)
        }
      } catch (err) {
        noteUnreachable(store, client, err, signal)
        return false
      }
      // A grant, a revocation or a new owner can give or take a teammate's right to steer the sessions there,
      // and with it whether the Always allow they chose answers.
      if (ev.type === 'workspace.access' && !(await readAutoAllowIn(store, client, ev.workspace_id, signal))) return false
      break
    }
    case 'assistant.notice':
      applyAssistantNotice(store, ev)
      break
    case 'watch.changed':
      void applyWatchChanged(store, client, ev)
      break
    case 'run.deleted': {
      const held = store.getState().runs[ev.run_id] ?? store.getState().deletingRuns[ev.run_id]
      store.getState().removeRun(ev.run_id)
      // Deleting a session deletes every pack that names it.
      store.getState().noteReachChange()
      // Its mentions leave Needs you with it, and no room.mention says so.
      if (store.getState().mentionCount > 0) store.getState().noteMentionEvent()
      if (store.getState().runsPaged && (!held || held.subsessionsLeft)) store.setState({ runsStale: true })
      break
    }
    case 'member.changed': {
      const p = ev.payload as { member_id: string; display_name: string }
      await store.getState().readMembers(client.memberList()).then(store.getState().setMemberList).catch(ignore)
      const info = store.getState().info
      if (info && info.member.id === p.member_id) {
        store.getState().setInfo({ ...info, member: { ...info.member, display_name: p.display_name } })
      }
      break
    }
    case 'member.device':
      coalesce(store, 'devices', () => loadDevices(store, client).catch(ignore))
      break
    case 'member.merged':
      // A merge moves runs and roles without publishing their events, and may change the viewer.
      if (!(await hydrate(store, client, signal))) return false
      break
    case 'run.status': {
      const p = ev.payload as RunStatusPayload
      if (!(await readRun(store, client, ev.run_id, signal, { gone: true }))) return false
      const was = store.getState().runs[ev.run_id]?.status
      store.getState().applyRunStatus(ev.run_id, p, ev.time)
      // A session's record carries its Always allow state only while it runs, and this event does not:
      // read it again when the session starts or stops running, or the page would say "Asks you" while requests are answered.
      const live = (status?: string) => status === 'running' || status === 'needs-attention'
      if (live(was) !== live(p.to) && !(await readAutoAllow(store, client, ev.run_id, signal))) return false
      break
    }
    case 'run.retention': {
      if (!(await readRun(store, client, ev.run_id, signal, { gone: true }))) return false
      const current = store.getState().runs[ev.run_id]
      const p = ev.payload as RunRetentionPayload
      if (current) store.getState().upsertRun({ ...current, container_retained_until: p.container_retained_until, cleanup_pending: p.cleanup_pending })
      break
    }
    case 'run.review':
      store.getState().applyRunReview(ev.run_id, ev.payload as RunReviewPayload, ev.time)
      break
    case 'run.outcome_seen':
      store.getState().applyOutcomeSeen(ev.run_id)
      store.getState().applyFinishOpened(ev.run_id)
      store.getState().bumpWorkflowSignal('openedSeq', ev.run_id)
      break
    case 'run.finish_opened':
      store.getState().applyFinishOpened(ev.run_id)
      store.getState().bumpWorkflowSignal('openedSeq', ev.run_id)
      break
    case 'run.input': {
      if (!(await readRun(store, client, ev.run_id, signal, { gone: true }))) return false
      const p = ev.payload as RunInputPayload
      const held = store.getState().runs[ev.run_id]
      let since = held?.pending_inputs && sameRequests(held.pending_inputs, p.pending_inputs) ? held.needs_you_since : undefined
      // No event carries when a request opened; the session's record does. Read before applying, so the
      // requests never show without their time, and take it only from a read of these same requests.
      if (held && p.pending_inputs.length > 0 && !since) {
        try {
          const fresh = await client.runGet(ev.run_id)
          if (sameRequests(p.pending_inputs, fresh.pending_inputs)) since = fresh.needs_you_since
        } catch (err) {
          if (!(err instanceof ApiError && err.status === 404)) {
            noteUnreachable(store, client, err, signal)
            return false
          }
        }
        if (signal?.aborted) return false
      }
      store.getState().applyRunInput(ev.run_id, p.pending_inputs, since)
      break
    }
    case 'run.title': {
      const p = ev.payload as RunTitlePayload
      if (!(await readRun(store, client, ev.run_id, signal))) return false
      store.getState().applyRunTitle(ev.run_id, p.title)
      break
    }
    case 'run.model': {
      const p = ev.payload as RunModelPayload
      if (!(await readRun(store, client, ev.run_id, signal))) return false
      store.getState().applyRunModel(ev.run_id, p.model)
      break
    }
    case 'run.effort': {
      const p = ev.payload as RunEffortPayload
      if (!(await readRun(store, client, ev.run_id, signal))) return false
      store.getState().applyRunEffort(ev.run_id, p.effort)
      break
    }
    case 'run.sleep': {
      // A run this client has not loaded arrives with its sleep in its snapshot.
      const p = ev.payload as RunSleepPayload
      const held = store.getState().runs[ev.run_id]
      store.getState().patchRun(ev.run_id, { asleep_since: p.asleep_since, asleep_saved: p.asleep_saved, asleep_in_memory: p.asleep_in_memory, waking: p.waking, wake_error: p.wake_error, wake_error_since: p.wake_error_since, conversation_error: p.conversation_error, conversation_resumable: p.conversation_resumable, sandbox: p.sandbox })
      // Which unpublished branches the server shows, and whether it keeps their checkout, follow the sandbox's state, and no event says so.
      const refusalsMove = held && held.sandbox?.state !== p.sandbox?.state && (held.publish_refusals?.length || p.sandbox?.state === 'none')
      if (refusalsMove && !(await readRun(store, client, ev.run_id, signal, { gone: true, held: true }))) return false
      break
    }
    case 'run.resume.waiting':
      store.getState().patchRun(ev.run_id, { resume_waiting: (ev.payload as RunResumeWaitingPayload).waiting })
      break
    case 'run.protected': {
      const p = ev.payload as RunProtectedPayload
      if (!(await readRun(store, client, ev.run_id, signal))) return false
      store.getState().applyRunProtected(ev.run_id, p.protected)
      // Protecting a session takes the right to steer from the teammate whose Always allow choice covered it, and unprotecting gives it back.
      if (!(await readAutoAllow(store, client, ev.run_id, signal))) return false
      break
    }
    case 'run.mode':
    case 'run.wait.changed':
    case 'run.children': {
      if (ev.type === 'run.children') touchChildren(ev.run_id)
      if (!(await readRun(store, client, ev.run_id, signal, { gone: true, held: true }))) return false
      break
    }
    case 'run.controller': {
      // A run this client has not loaded arrives with the holder in its snapshot.
      const p = ev.payload as RunControllerPayload
      store.getState().applyRunController(ev.run_id, p.member_id, p.last_member_id)
      break
    }
    case 'run.account': {
      const p = ev.payload as RunAccountPayload
      store.getState().applyRunAccount(ev.run_id, p)
      break
    }
    case 'run.archived': {
      const p = ev.payload as RunArchivedPayload
      const held = store.getState().runs[ev.run_id]
      if (store.getState().runsPaged && (!held || held.subsessionsLeft)) store.setState({ runsStale: true })
      else if (!(await readRun(store, client, ev.run_id, signal))) return false
      store.getState().applyRunArchived(ev.run_id, p.archived_at)
      // Back from the archive, a session brings its mentions along.
      if (store.getState().mentionCount > 0 || !p.archived_at) store.getState().noteMentionEvent()
      break
    }
    case 'run.diff': {
      // Also signals that the run's cumulative patch text is behind.
      const p = ev.payload as RunDiffPayload
      if (p.working_branch) {
        // Re-read rather than apply a replayed checkout name over a newer snapshot.
        if (!(await readRun(store, client, ev.run_id, signal, { gone: true, held: true }))) return false
        store.getState().bumpWorkflowSignal('gitSeq', ev.run_id)
      }
      if (p.repo) store.getState().noteRepoDiff(ev.run_id)
      else store.getState().noteDiffSnapshot(ev.run_id, diffSnapshot(ev.time, p))
      // The record says whether a refusal stopped any of the session's diffs.
      const held = store.getState().runs[ev.run_id]
      const refused = p.not_current?.refused ? p.not_current : undefined
      const moved =
        Boolean(refused) !== Boolean(held?.checkout_refused) ||
        (refused &&
          (refused.since !== held?.checkout_refused?.since ||
            refused.error !== held?.checkout_refused?.error ||
            (refused.reported ?? '') !== (held?.checkout_refused?.reported ?? '')))
      if (held && moved && !(await readRun(store, client, ev.run_id, signal, { gone: true, held: true }))) return false
      break
    }
    case 'workspace.icon.changed': {
      const held = store.getState().workspaces[ev.workspace_id]
      if (held) store.getState().upsertWorkspace({ ...held, icon: (ev.payload as { icon?: string } | undefined)?.icon })
      break
    }
    case 'workspace.budget':
      if (ev.workspace_id) store.getState().applyBudgetEvent(ev.workspace_id, ev.payload as BudgetPayload)
      break
    case 'run.cost': {
      // Budget events fire only on thresholds and edits; spend moves with every
      // result. The read does not hold up the events behind it.
      if (ev.workspace_id) scheduleBudgetRead(store, client, ev.workspace_id)
      touchChildren(store.getState().runs[ev.run_id]?.parent_run_id)
      break
    }
    case 'workspace.presence':
      // The payload names one transition, not the roster it changes.
      coalesce(store, 'presence', () =>
        client.presenceRoster().then(store.getState().setPresence).catch(ignore),
      )
      break
    case 'run.agent':
      // Activity is a hint for the state line: an event about a run this
      // client has not loaded is not worth a fetch.
      store.getState().applyAgentEvent(ev.run_id, (ev.payload ?? {}) as AgentPayload, ev.time)
      break
    case 'server.update': {
      const p = ev.payload as ServerUpdatePayload
      store.getState().applyServerUpdate(p)
      // A prompt, and the retry time of an attempt taken back, are in the
      // status only. A read already out asks again, since this frame came
      // after it; the frame arrives once per workspace.
      if ((p.phase === 'available' || (p.phase === 'scheduled' && p.detail)) && !serverStatusPending(store)) {
        void readServerStatus(store, client)
      }
      break
    }
    case 'git.branch': {
      const p = ev.payload as GitBranchPayload
      if (!(await readRun(store, client, ev.run_id, signal))) return false
      if (p.commit && !p.repo) store.getState().applyLastCommit(ev.run_id, p.commit, ev.time)
      noteAnchor(store, ev)
      store.getState().bumpWorkflowSignal('gitSeq', ev.run_id)
      break
    }
    case 'git.branch.renamed': {
      // Every view reads the name from the session's record.
      if (!(await readRun(store, client, ev.run_id, signal, { gone: true, held: true }))) return false
      store.getState().bumpWorkflowSignal('gitSeq', ev.run_id)
      break
    }
    case 'run.pr': {
      const p = ev.payload as RunPRPayload
      if (p.run_id) store.getState().bumpWorkflowSignal('prSeq', p.run_id)
      break
    }
    case 'run.overlap': {
      // The radar names the peer runs, not who owns them; the member comes
      // from the run the client already holds.
      const p = ev.payload as OverlapPayload
      const s = store.getState()
      s.applyOverlap(
        ev.run_id,
        (p.with ?? []).map((peer) => ({
          ...peer,
          member_id: s.runs[peer.run_id]?.member_id ?? '',
        })),
        p.file_count,
      )
      break
    }
    case 'workspace.timeline': {
      noteAnchor(store, ev)
      // A paused run still reads `running`, so the board's paused badge comes
      // from the pause and resume steering entries.
      const paused = pausedFromTimeline(ev.payload)
      if (paused !== null && ev.run_id) store.getState().setPaused(ev.run_id, paused)
      // A paused session's record has no needs_you_since, and a resume brings no run.input.
      const resumed = paused === false && ev.run_id ? store.getState().runs[ev.run_id] : undefined
      if (resumed?.pending_inputs?.length && !resumed.needs_you_since && !(await readRun(store, client, resumed.id, signal, { gone: true, held: true }))) return false
      // A handoff publishes no run.status event, so the new owner arrives
      // with nothing else to carry it: re-read the run.
      const { kind, message } = (ev.payload as { kind?: string; message?: string } | null) ?? {}
      // An agent may already be running again, with no change of status. A handoff changes who may read the console.
      if (ev.run_id && (kind === 'handoff' || (kind === 'note' && message?.startsWith(interruptionPrefix)))) {
        store.getState().bumpWorkflowSignal('interruptionSeq', ev.run_id)
      }
      // Nor does an Always allow change: its note is the only signal. An automatic answer's note changes nothing on the run.
      // The sessions under it follow either change and get no entry of their own.
      if (kind === 'handoff' && ev.run_id && !(await readRun(store, client, ev.run_id, signal, { held: true }))) return false
      // Nor does a change to which of a session's branches are unpublished, which the record's publish_refusals say.
      const publishNote = kind === 'note' && [
        'Cloudfield did not publish branch ', 'Cloudfield published branch ', 'Cloudfield no longer tries to publish branch ',
        'Cloudfield could not commit the session\'s changes ', 'Cloudfield could not publish commit ', 'Cloudfield keeps this session\'s checkout ',
        'Cloudfield removed the checkout it kept ', 'Discarded the checkout Cloudfield kept ',
      ].some((start) => message?.startsWith(start))
      if (publishNote && ev.run_id && store.getState().runs[ev.run_id] && !(await readRun(store, client, ev.run_id, signal, { held: true }))) return false
      // A lift or its undo, from any device, changes whether every session of the tree may merge: internal/carry tellTree.
      const liftNote = kind === 'note' && (message?.endsWith(' let this session tree merge with their GitHub login.') || message?.endsWith(' stopped letting this session tree merge.'))
      if (liftNote && ev.run_id && store.getState().runs[ev.run_id]) await readCarryTree(store, client, ev.run_id).catch(() => {})
      const automatic = kind === 'note' && !!message?.startsWith('allowed automatically')
      // An automatic answer on a session this page shows as asking means the page is behind: the right to steer of whoever
      // chose it came back, which no event says.
      if (automatic && ev.run_id && store.getState().runs[ev.run_id] && !store.getState().runs[ev.run_id].auto_allow
        && !(await readAutoAllow(store, client, ev.run_id, signal))) return false
      // The workspace's steer-others rule decides who may steer, and so whether a teammate's Always allow answers; its change
      // is only this note. The workspace is read again too, for the controls that follow the rule.
      // A questions, knowledge or branch prefix change, from the CLI too, is likewise only its note.
      // The Context section reads again on a knowledge note.
      if (kind === 'note' && !ev.run_id && ev.workspace_id && message?.startsWith('workspace settings: knowledge set to')) {
        store.getState().noteKnowledgeChange(ev.workspace_id)
      }
      // So does a session's note that an open recorded its pack or gave none.
      if (kind === 'note' && ev.run_id && ev.workspace_id && message?.startsWith('context pack ')) {
        store.getState().noteKnowledgeChange(ev.workspace_id)
      }
      const steering = !!message?.startsWith('workspace settings: steer_others set to')
      const knowledge = !!message?.startsWith('workspace settings: knowledge set to')
      const switched = knowledge || !!message?.startsWith('workspace settings: questions set to')
        || !!message?.startsWith('workspace settings: branch_prefix set to')
      if (kind === 'note' && !ev.run_id && ev.workspace_id && (steering || switched)) {
        const { identityKey } = store.getState()
        const list = await client.workspaceListFull().catch(() => undefined)
        if (signal?.aborted || store.getState().identityKey !== identityKey) return false
        if (list) store.getState().setWorkspaces(list)
        // An unconfirmed knowledge switch hides the Knowledge page until the repair reads it.
        if (!list && knowledge) {
          const shown = store.getState().workspaces[ev.workspace_id]
          if (shown) store.getState().upsertWorkspace({ ...shown, knowledge: false })
          return false
        }
        if (steering && !(await readAutoAllowIn(store, client, ev.workspace_id, signal))) return false
      }
      const changed = kind === 'handoff' || (kind === 'note' && !!message?.includes('Always allow') && !automatic)
      if (changed && ev.run_id && store.getState().runs[ev.run_id]) {
        const all = Object.values(store.getState().runs)
        const ids = [ev.run_id]
        // Every level under it: the ids list grows as it is walked.
        for (const id of ids) ids.push(...all.filter((r) => r.parent_run_id === id && !ids.includes(r.id)).map((r) => r.id))
        // A finished session's record never carries the state: only the running ones are read again.
        const running = new Set(all.filter((r) => r.status === 'running' || r.status === 'needs-attention').map((r) => r.id))
        // The handoff's own session was read above.
        for (const id of ids.filter((id) => (id === ev.run_id ? kind !== 'handoff' : running.has(id)))) {
          if (!(await readRun(store, client, id, signal, { gone: true, held: true }))) return false
        }
      }
      break
    }
    case 'run.question':
      // Needs you reads questions on the server; the event carries no text.
      store.getState().noteQuestionEvent()
      break
    case 'assistant.cards':
      // Needs you reads the viewer's Assistant cards on the server too.
      store.getState().noteCardEvent()
      break
    case 'room.mention':
      // And the messages that mention them.
      store.getState().noteMentionEvent()
      break
    case 'run.side_question':
      // Nor does a side question's: an open panel reads its list again.
      if (ev.run_id) store.getState().noteSideQuestionEvent(ev.run_id, (ev.payload as { state?: SideQuestion['state'] } | null)?.state)
      break
    case 'workspace.room_message': {
      // Payloads carry no message body, yet a question or reply changes the
      // server-computed attention count even for a room never opened.
      const runID = ev.run_id
      const workspaceID = ev.workspace_id
      const payload = (ev.payload ?? {}) as { kind?: string; message_id?: string; state?: string; resolution?: string }
      store.getState().noteRoomEvent()
      // A failed read leaves the event for the stream to recover; else the attention badge stays stale.
      if (runID && (payload.kind === 'question' || payload.kind === 'reply') && !(await readRun(store, client, runID, signal, { held: true }))) return false
      // A deleted comment is excluded from the server's list, so a page
      // reconcile would never remove the cached row; drop it directly.
      if (runID && payload.resolution === 'deleted' && payload.message_id) {
        store.getState().dropRoomMessage(runID, payload.message_id)
        break
      }
      const held = runID
        ? store.getState().roomMessages[runID]?.find((message) => message.id === payload.message_id)
        : undefined
      // A steer request's agent delivery changes without its state, and the
      // payload does not carry it.
      const current = held !== undefined && held.kind !== 'steer_request' && held.state === payload.state && (held.resolution ?? '') === (payload.resolution ?? '')
      if (runID && workspaceID && store.getState().roomMessages[runID] && !current) {
        await reconcileRoomHistory(store, client, workspaceID, runID, payload.message_id)
          .then(() => store.getState().setRoomError(runID))
          .catch((err) => {
            store.getState().setRoomError(
              runID,
              err instanceof Error ? err.message : String(err),
            )
          })
      }
      break
    }
    case 'coord.message': {
      // The event carries no body: every list the message belongs to, loaded
      // or still on its first read, re-reads its newest page.
      const p = ev.payload as CoordMessagePayload
      const state = store.getState()
      const scopes = [...Object.values(state.messageLists).map((list) => list.scope), ...unreadMessageScopes(state)]
        .filter((scope) => inMessageScope(scope, p))
      await Promise.all(scopes.map((scope) => loadMessagePage(store, client, scope)))
      break
    }
    case 'coord.message.acked': {
      const p = ev.payload as CoordMessageAckedPayload
      store.getState().applyMessageAcked(p.message_id, p.acked_at)
      break
    }
    case 'memory.change':
      if (ev.workspace_id) store.getState().noteMemoryChange(ev.workspace_id)
      break
    case 'workspace.evidence_packet': {
      // Only lists already loaded; a run whose Captures were never opened stays lazy.
      const runID = ev.run_id
      const workspaceID = ev.workspace_id
      if (runID && workspaceID && store.getState().evidencePackets[runID]) {
        await reconcileEvidenceHistory(store, client, workspaceID, runID)
          .then(() => store.getState().setEvidenceError(runID))
          .catch((err) => {
            store.getState().setEvidenceError(
              runID,
              err instanceof Error ? err.message : String(err),
            )
          })
      }
      break
    }
  }
  store.getState().appendLiveEvent(ev)
  store.getState().appendLaneEvent(ev)
  store.getState().appendSessionEvent(ev)
  store.getState().appendTraceEvent(ev)
  store.getState().noteSeq(ev.seq)
  return true
}

/** Null means "nothing special: open the stream". */
type Probe =
  | { unlinked: { capabilities: GatewayCapabilities; status: LinkStatus } }
  | { rejected: string }
  | { refused: ApiError }

/**
 * Runs before the stream: a rejected WebSocket upgrade carries no body, so a
 * 401 would retry forever blaming an unreachable server, and a 403/503's
 * reason would be lost.
 */
async function probeGateway(
  store: RootStore,
  client: Api,
  signal: AbortSignal,
): Promise<Probe | null> {
  let capabilities: GatewayCapabilities
  try {
    capabilities = await client.capabilities()
  } catch (err) {
    if (err instanceof ApiError && err.status === 401) return { rejected: err.message }
    if (err instanceof ApiError && (err.status === 403 || err.status === 503)) return { refused: err }
    return null
  }
  if (signal.aborted) return null
  // Classifying a hydration failure needs to know which gateway serves the page.
  store.getState().setCapabilities(capabilities)
  // A snapshot painted at this origin can carry capabilities that kept what
  // this gateway's answer does not.
  if (keptInBrowser(store.getState()) === false) {
    clearSnapshot()
    clearLaunchDraft(store.getState().identityKey)
    forgetTerminalHistory()
  }
  try {
    if (!capabilities.local?.includes('link.status')) return null
    const status = await client.localLinkStatus()
    if (signal.aborted) return null
    // Classifying a failure needs to know whether the link runs through an edge.
    store.getState().setLinkStatus(status)
    return status.server_configured ? null : { unlinked: { capabilities, status } }
  } catch {
    return null
  }
}

/**
 * Ordering invariants: hydration starts only after the subscription is acked,
 * and events queued meanwhile apply after the snapshot. Events apply one at a
 * time in sequence order. A reconnect with no cursor re-fetches.
 */
const mergePollMs = 5000
const waitingLaunchPollMs = 5000
const waitingLaunchListMs = 60_000
const saveDebounceMs = 10_000

export function connect(store: RootStore, client: Api = api): () => void {
  const lifecycle = new AbortController()
  const { signal } = lifecycle
  let hydrating = false
  let attempts = 0
  let retryTimer: ReturnType<typeof setTimeout> | null = null
  let subscribed = false
  let refreshAfterLoad = false
  const queue: Event[] = []
  const modeReads = new Set<string>()
  let chain: Promise<void> = Promise.resolve()
  let stopStream: () => void = () => {}
  let selectionWrite = Promise.resolve()
  const stopSelection = store.subscribe((state, previous) => {
    // The gateway keys the selection by the server's answer, so an unlinked
    // gateway, hydrated only for onboarding, has nowhere to save it.
    // Painting fills the store without the member having chosen anything.
    if (!state.hydrated || (state.staleSince !== null && !previous.hydrated) || !state.info || !state.capabilities?.local?.includes('workspace.selection')) return
    if (state.activeWorkspace === previous.activeWorkspace && previous.hydrated) return
    const workspace = state.activeWorkspace
    selectionWrite = selectionWrite
      .then(() => client.localWorkspaceSelection(workspace))
      .then(() => {})
      .catch((err: unknown) => {
        // A toast, not the banner's error: no retry of the connection clears this.
        if (!signal.aborted) toast.error(errorSentence(err))
      })
  })

  const stopHistory = watchActiveHistory(store, client, signal)

  paintSnapshot(store)
  const stopOutcomeSeen = watchOutcomeSeen(store, client)
  const stopPush = watchPush(store, client)
  const stopForwards = watchForwards(store, client)

  // Listeners hear one change per drained burst rather than one per write.
  const drain = () => batchNotifications(store, async () => {
    while (!signal.aborted && !hydrating && queue.length > 0) {
      const ev = queue.shift() as Event
      if (await applyEvent(store, ev, client, signal)) continue
      // The event named something we could not fetch. A fresh snapshot is the
      // repair; the rest of the queue waits for it. The snapshot does not
      // carry lane history, which now lacks this event if it is one Lanes
      // holds: its workspace's goes, and a mounted Lanes view reads it again.
      if (signal.aborted) return
      if (laneEventTypes.includes(ev.type) && !isReread(ev) && store.getState().laneHistory[ev.workspace_id]) {
        store.setState((s) => {
          const { [ev.workspace_id]: _incomplete, ...laneHistory } = s.laneHistory
          return { laneHistory }
        })
      }
      void load()
      return
    }
    for (const id of modeReads) {
      if (signal.aborted || hydrating) return
      modeReads.delete(id)
      if (!(await readAutoAllow(store, client, id, signal))) {
        void load()
        return
      }
    }
    // Once per burst, and inside it: the events that arrive meanwhile queue behind this drain.
    if (signal.aborted || hydrating || !store.getState().runsStale) return
    await rereadRuns(store, client, signal).catch((err: unknown) => {
      noteUnreachable(store, client, err, signal)
      void load()
    })
  })

  const pump = () => {
    chain = chain.then(drain).catch(ignore)
    chain = chain.then(scheduleSave)
  }

  // Only the ACP stream reports the agent's opening mode and later changes.
  // Order these reads with Always allow notes on the event stream.
  const stopModes = store.subscribe((state, previous) => {
    if (state.acpSessions === previous.acpSessions || !state.info?.features?.includes(permissionPromptDefaultsFeature)) return
    for (const id in state.acpSessions) {
      const session = state.acpSessions[id]
      const before = previous.acpSessions[id]
      if (session === before || !session.live || session.stream !== 'live') continue
      if (before?.live && before.stream === 'live' && before.state?.mode === session.state?.mode) continue
      const run = state.runs[id]
      if (run && autoAllowLive(run)) {
        modeReads.add(id)
        pump()
      }
    }
  })

  // A long live session would otherwise save once, at its first load.
  let saveTimer: ReturnType<typeof setTimeout> | null = null
  const saveNow = () => {
    if (!signal.aborted && store.getState().staleSince === null) saveSnapshot(store)
  }
  const scheduleSave = () => {
    if (saveTimer) clearTimeout(saveTimer)
    saveTimer = setTimeout(saveNow, saveDebounceMs)
  }
  const onHide = () => {
    if (document.visibilityState === 'hidden') saveNow()
  }
  document.addEventListener('visibilitychange', onHide)
  window.addEventListener('pagehide', saveNow)

  const load = async () => {
    if (signal.aborted || hydrating || store.getState().streamDead) return
    hydrating = true
    beginDictationRead(store)
    // Full hydration supersedes pending relationship snapshots, not vice versa.
    await chain // let an event that is mid-flight finish first
    const ok = await hydrate(store, client, signal)
    hydrating = false
    if (refreshAfterLoad && ok && !signal.aborted) void refreshDictation(store, client, signal)
    refreshAfterLoad = false
    if (signal.aborted) return
    if (!ok && store.getState().updateRequired) {
      // Every retry would be refused the same way until this client updates.
      stopStream()
      return
    }
    if (!ok) {
      retryTimer = setTimeout(() => {
        retryTimer = null
        void load()
      }, backoff(attempts++))
      return
    }
    attempts = 0
    pump()
  }

  const startStream = () => {
    stopStream = connectEvents({
      onEvent: (ev) => {
        queue.push(ev)
        pump()
      },
      onState: (state) => {
        if (signal.aborted) return
        refreshAfterLoad = state === 'live' && hydrating
        beginDictationRead(store, state)
        if (
          state === 'offline' &&
          !store.getState().hydrated &&
          !store.getState().hydrationError
        ) {
          // Say so rather than animate skeletons forever; an error already
          // recorded is more precise, so it stays.
          store.getState().setHydrated(false, 'the server is unreachable')
        }
        if (state !== 'live') return
        // Re-hydrate when there is no cursor, when the server may have just
        // re-executed on a new version (only a fresh server.info says so), or
        // on a tailnet reconnect, which can change member even with replay.
        // A pending retry means reads failed, which the acknowledged
        // subscription does not disprove, so it runs now and its result is
        // the verdict. Otherwise the acknowledgement came from the server
        // itself and is the latest request to reach it.
        const s = store.getState()
        const stale = !subscribed || s.lastSeq === 0 || serverUpdateApplying(s.serverUpdateProgress) || s.capabilities?.gateway !== 'local'
        subscribed = true
        if (hydrating) return
        if (retryTimer) {
          clearTimeout(retryTimer)
          retryTimer = null
          attempts = 0
          void load()
        } else if (stale) {
          void load()
        } else {
          s.setUnreachable(null)
          void refreshDictation(store, client, signal)
        }
      },
      onUnreachable: (kind, detail, data) => {
        if (signal.aborted) return
        const s = store.getState()
        const refusal = data?.refusal
        const hop = kind === 'server' ? edgeHop(detail, refusal, store) ?? kind : kind
        recordUnreachable(store, client, hop, measuredAt(store, data), retiredText(data))
        // A refused subscribe never goes live, so nothing else records this.
        // A dead token already recorded is more precise than a dead hop.
        beginDictationRead(store)
        // A painted snapshot stays on screen with the error written beside
        // it, unless access itself was refused.
        if (!s.streamDead && (!s.hydrated || s.staleSince !== null)) s.setHydrated(s.hydrated && !accessRefusals.has(hop), detail)
      },
      onUpgradeRequired: (required) => store.getState().setUpdateRequired(required),
      afterSeq: () => store.getState().lastSeq,
    })
  }

  // A frozen tab stops the hydration retry timer, and reopened sockets cannot
  // restart it: with a cursor to replay from they go live without re-fetching.
  // Revocations made with `cloudfield-server device review` publish nothing, and
  // a read failed on an event is not retried.
  const stopWake = onWake(() => {
    if (signal.aborted) return
    if (!retryTimer) {
      coalesce(store, 'devices', () => loadDevices(store, client).catch(ignore))
      coalesce(store, 'watches', () => loadWatches(store, client).catch(ignore))
      coalesce(store, 'merges', () => loadMergeProposals(store, client))
      coalesce(store, 'edge', () => loadEdge(store, client).catch(ignore))
      return
    }
    clearTimeout(retryTimer)
    retryTimer = null
    attempts = 0
    void load()
  })

  // A waiting launch publishes no event either: while the store holds one whose
  // ending it has not seen it is asked after, and once a minute the list is
  // read for one made from another device or the command line.
  let launchTicks = 0
  const launchTimer = setInterval(() => {
    const s = store.getState()
    launchTicks = (launchTicks + 1) % (waitingLaunchListMs / waitingLaunchPollMs)
    if (keepsLaunches(s) && (launchTicks === 0 || Object.values(s.waitingLaunches).some(launchUnsettled))) {
      refreshWaitingLaunches(store, client, signal)
    }
  }, waitingLaunchPollMs)

  // server.edge answers a super admin with more than a member; watchEdge drops the answer when the role changes.
  const stopRole = store.subscribe((state, previous) => {
    if (!signal.aborted && state.info?.member.role !== previous.info?.member.role) coalesce(store, 'edge', () => loadEdge(store, client).catch(ignore))
  })

  // Proposing and cancelling a merge publish no event, so while a code or proposal is open it is polled.
  const mergeTimer = setInterval(() => {
    const s = store.getState()
    if (s.mergeCodeUntil > Date.now() || s.mergeProposals.length > 0) {
      coalesce(store, 'merges', () => loadMergeProposals(store, client))
    }
  }, mergePollMs)

  beginDictationRead(store)
  void probeGateway(store, client, signal).then((probe) => {
    if (signal.aborted) return
    if (probe && 'rejected' in probe) {
      // Every reconnect would carry the same rejected credential, so the
      // stream is never opened.
      refuseSnapshot(store)
      store.getState().setStreamDead()
      store.getState().setConnection('offline')
      store.getState().setHydrated(false, probe.rejected)
      return
    }
    if (probe && 'refused' in probe) {
      // The handshake status never reaches the stream code, so this stays the
      // reason while the stream keeps retrying.
      const { refused } = probe
      const kind = refusalKind(refused, store)
      recordUnreachable(store, client, kind, measuredAt(store, refused.data), retiredText(refused.data))
      // The client prefixes its own request path; the gateway's words are
      // what the page shows.
      // An unreachable server keeps a painted snapshot on screen; an access
      // refusal must not show data the member may no longer read.
      const keep = refused.status === 503 && store.getState().staleSince !== null && !(kind && accessRefusals.has(kind))
      store.getState().setHydrated(keep, refused.message.replace(/^[^\s:]+: /, ''))
      if (!keep) clearSnapshot()
    } else if (probe) {
      store.getState().setCapabilities(probe.unlinked.capabilities)
      store.getState().setLinkStatus(probe.unlinked.status)
      store.getState().setConnection('offline')
      clearSnapshot()
      store.getState().setHydrated(true)
      // The painted records belong to a server this gateway no longer links.
      store.setState({ staleSince: null, info: null, identityKey: null, runs: {}, workspaces: {} })
      store.getState().setUnreachable(null)
      redirectRoute(store, { name: 'onboarding', params: {} })
      return
    }
    startStream()
  })

  return () => {
    lifecycle.abort()
    beginDictationRead(store)
    stopModes()
    stopWake()
    stopRole()
    document.removeEventListener('visibilitychange', onHide)
    window.removeEventListener('pagehide', saveNow)
    if (saveTimer) clearTimeout(saveTimer)
    clearInterval(mergeTimer)
    clearInterval(launchTimer)
    stopSelection()
    stopHistory()
    stopOutcomeSeen()
    stopPush()
    stopForwards()
    if (retryTimer) clearTimeout(retryTimer)
    stopStream()
  }
}

// A workspace list we could not refresh leaves the store as it was; the next
// event for that workspace tries again.
function ignore(): void {}

/** A message or commit joins the Compare menu of a run's Changes view as it happens. */
function noteAnchor(store: RootStore, ev: Event): void {
  const anchor = anchorOf(ev)
  if (anchor && ev.run_id) store.getState().applyAnchors(ev.run_id, [anchor])
}
