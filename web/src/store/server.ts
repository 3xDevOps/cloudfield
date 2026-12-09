import { clearLaunchDraft, launchDraftLinkStatusPending, readClosedLaunchDrafts, readLaunchDraft } from '@/components/launch/draft'
import { bareVersion } from '@/lib/format'
import { compareVersions } from '@/lib/version'
import type { ConnectionState } from '@/lib/stream'
import type {
  AgentInfo,
  EdgePath,
  GatewayCapabilities,
  ServerInfo,
  ServerUpdatePayload,
  ServerUpdatePhase,
  ServerUpdateStatus,
} from '@/lib/types'
import type { SliceCreator } from '@/store/slice'
import { emptyTiles, routeTiles, viewContext } from '@/store/tiles'
import { historyBudget } from '@/store/lanes'

/** Which hop is down when the app cannot reach its data.
 * `network`: this machine has no usable network at all - DNS is dead, or
 * there is no route to the host. Nothing on the server side is implicated.
 * `gateway`: the HTTP origin itself is gone - the `aether gui` process that
 * serves the page died - so nothing answers at all. Desktop only: it is the
 * only gateway the user can restart.
 * `tailnet`: the same silence on a phone, where the server itself serves the
 * page over the tailnet, so the hop that died is the tailnet or the host.
 * `server`: the gateway answers but its SSH backend cannot reach
 * aether-server (it reports 503 "server unreachable: ..."). The next nine
 * are that failure on the edge path, told apart by the refusal's kind:
 * `edge` could not be reached, `edge-server` holds no live registration
 * for the server, `edge-not-claimed` holds one for a server nobody has
 * claimed, `edge-refused` refused it for another reason,
 * `signed-out` has no valid sign-in for this machine, `not-member` means
 * the edge or the server no longer counts the account as a member, the
 * server refused this device as `device-revoked` or `device-pending`,
 * failed while admitting it as `admit-failed`, or refused it for another
 * reason as `server-refused`. */
export type UnreachableKind =
  | 'network'
  | 'gateway'
  | 'tailnet'
  | 'server'
  | 'edge'
  | 'edge-server'
  | 'edge-not-claimed'
  | 'edge-refused'
  | 'signed-out'
  | 'not-member'
  | 'device-revoked'
  | 'device-pending'
  | 'admit-failed'
  | 'server-refused'
  | 'refused'
  | 'identity'

/** The order the phases of one update run in. A terminal phase - failed
 * or cancelled - is not in it: those always win. */
const phaseOrder: Record<ServerUpdatePhase, number> = {
  scheduled: 1,
  preflight: 2,
  applying: 3,
  restarting: 4,
  verifying: 5,
  applied: 0,
  failed: 0,
  rolled_back: 0,
  cancelled: 0,
  available: 0,
}

/** The phases between the decision to update and the new process committing. */
export function serverInFlight(
  phase: string | undefined,
): phase is 'preflight' | 'applying' | 'restarting' | 'verifying' {
  return phase === 'preflight' || phase === 'applying' || phase === 'restarting' || phase === 'verifying'
}

/**
 * Whether the server is replacing its own binaries right now, which is
 * what makes a dropped connection a possible re-exec. A scheduled update
 * is deliberately not one: it can sit idle for days, and re-hydrating on
 * every network blip until then would cost far more than it saves. The
 * banner re-reads the status on any reconnect anyway, so a schedule that
 * applied while the tab was away is still picked up.
 */
export function serverUpdateApplying(progress: ServerUpdatePayload | null): boolean {
  return serverInFlight(progress?.phase)
}

/**
 * Whether a frame would move one update backwards. The server.update RPC
 * result and the event it publishes race, and the events arrive once per
 * workspace, so the same phase lands several times: without this a late
 * "applying" would overwrite the "restarting" already shown.
 */
function stalePhase(
  current: ServerUpdatePayload | null,
  next: ServerUpdatePayload,
): boolean {
  if (!current) return false
  // The server takes an attempt back with a scheduled frame that says why.
  if (next.phase === 'scheduled' && next.detail) return false
  if (phaseOrder[next.phase] === 0 || phaseOrder[current.phase] === 0) return false
  if (current.version !== next.version) return false
  return phaseOrder[next.phase] < phaseOrder[current.phase]
}

/**
 * Whether a frame arrives after its own update settled. The server.update
 * result can land after the failed or rolled_back that attempt already
 * published; a new attempt starts at scheduled or preflight, and a click
 * clears the settled progress before it asks.
 */
function settledAlready(current: ServerUpdatePayload | null, next: ServerUpdatePayload): boolean {
  if (!current || phaseOrder[current.phase] !== 0 || current.version !== next.version) return false
  return next.phase === 'applying' || next.phase === 'restarting' || next.phase === 'verifying'
}

/**
 * The status is re-read on every reconnect, which is how an update ends. A
 * server that records phases is the authority on its own update; an older
 * one has finished once it runs the version the phases were about.
 */
function progressAfterStatus(
  progress: ServerUpdatePayload | null,
  at: number,
  status: ServerUpdateStatus,
): Pick<ServerSlice, 'serverUpdateProgress' | 'serverUpdateProgressAt'> {
  if (status.phase && serverInFlight(status.phase)) {
    if (progress?.phase === status.phase) return { serverUpdateProgress: progress, serverUpdateProgressAt: at }
    const next: ServerUpdatePayload = { phase: status.phase, version: status.to_version || progress?.version }
    if (stalePhase(progress, next)) return { serverUpdateProgress: progress, serverUpdateProgressAt: at }
    return { serverUpdateProgress: next, serverUpdateProgressAt: Date.now() }
  }
  if (!progress) return { serverUpdateProgress: null, serverUpdateProgressAt: at }
  // A status is written only when it was read after the last frame, so it
  // outranks a cancel's answer, and a frame about another release than the pending one.
  const otherPending = progress.phase === 'scheduled' && status.pending && status.pending.version !== progress.version
  if (progress.phase === 'cancelled' || otherPending) return { serverUpdateProgress: null, serverUpdateProgressAt: 0 }
  // A take-back reason belongs to the rule the attempt was taken back under.
  if (progress.phase === 'scheduled' && progress.detail && status.pending && status.pending.rule !== progress.rule) {
    progress = { ...progress, detail: undefined }
  }
  const scheduledStill = progress.phase === 'scheduled' && status.pending !== undefined
  if (status.phase) {
    return scheduledStill
      ? { serverUpdateProgress: progress, serverUpdateProgressAt: at }
      : { serverUpdateProgress: null, serverUpdateProgressAt: 0 }
  }
  const version = progress.version ?? ''
  const order = compareVersions(status.server_version, version)
  const arrived = order === null ? bareVersion(version) === bareVersion(status.server_version) : order >= 0
  return arrived ? { serverUpdateProgress: null, serverUpdateProgressAt: 0 } : { serverUpdateProgress: progress, serverUpdateProgressAt: at }
}

export interface ServerSlice {
  info: ServerInfo | null
  /**
   * Identity of the authenticated server/member that populated the caches.
   * It survives ordinary reconnects so transient outages do not discard
   * drafts, but changes trigger a file-cache reset during hydration.
   */
  identityKey: string | null
  /** What the gateway can do; null until fetched, and stays null on a
   * legacy server that does not serve the endpoint. */
  capabilities: GatewayCapabilities | null
  connection: ConnectionState
  /** Changes whenever a caller needs to restart the connection lifecycle. */
  connectionEpoch: number
  /** Event-log generation used to scope caches whose keys include run IDs. */
  terminalCacheEpoch: number
  /** Highest event sequence applied; the cursor a reconnect replays from. */
  lastSeq: number
  hydrated: boolean
  /** When the painted snapshot was saved (ms) while no live hydration has replaced it; null otherwise. */
  staleSince: number | null
  hydrationError: string | null
  /** The stream stopped for good - a dead token - and nothing retries. */
  streamDead: boolean
  /** Which hop failed on the latest request to the server, or null when
   * the latest one reached it. Reset with the connection, so a server
   * switched to never inherits another server's failure. */
  unreachable: UnreachableKind | null
  /** Where `unreachable` was measured: the gateway's edge path, or only
   * the server id of the link. A failure measured on another server than
   * the one now linked is not this server's. */
  unreachableAt: Partial<EdgePath> | null
  /** The approval code a device-pending refusal carried, which the server
   * sends only when nobody can approve the device in the app. */
  approvalCode: string | null
  /** The edge's own text when the address dialed refused as retired. */
  retiredText: string | null
  /** The last server.update_status answer; null until the update banner
   * host reads it, and on a server too old to serve the method. */
  serverUpdate: ServerUpdateStatus | null
  /**
   * Why the last status read failed, or null. It is what separates a
   * server that answered "I cannot update yourself" from one the dashboard
   * never reached, which are two different things to tell an admin.
   */
  serverUpdateError: string | null
  /** The last status read was refused as an unknown method: a server from before server.update_status. */
  serverUpdateUnsupported: boolean
  /** How far the running self-update has got, from the server.update feed
   * and the RPC results. Session-scoped: a reload re-reads the status. */
  serverUpdateProgress: ServerUpdatePayload | null
  /** When the progress last changed phase, in ms; what times out a server
   * that never comes back. */
  serverUpdateProgressAt: number
  /** Counts server.update frames applied; a status read asked before the last one is asked again. */
  serverUpdateFrames: number
  agentList: { identity: string | null; agents: AgentInfo[] } | null
  setAgentList: (identity: string | null, agents: AgentInfo[]) => void
  setInfo: (info: ServerInfo) => void
  setIdentityKey: (identityKey: string) => void
  setCapabilities: (capabilities: GatewayCapabilities | null) => void
  setConnection: (state: ConnectionState) => void
  noteSeq: (seq: number) => void
  /** Forgets the cursor after the server's event log restarted under us. */
  resetSeq: () => void
  setHydrated: (hydrated: boolean, error?: string | null) => void
  setStreamDead: () => void
  setUnreachable: (kind: UnreachableKind | null, approvalCode?: string, at?: Partial<EdgePath>, retiredText?: string) => void
  setServerUpdate: (status: ServerUpdateStatus) => void
  /** Records a failed status read, keeping the last good answer. */
  setServerUpdateFailed: (detail: string, unsupported?: boolean) => void
  /** Applies one update phase, from an event or from an RPC result. An "off" server's `available` prompt is no phase: only the status carries it. */
  applyServerUpdate: (payload: ServerUpdatePayload) => void
  /** Forgets a settled update before a new attempt is asked for. */
  clearSettledServerUpdate: () => void
  resetConnection: () => void
  reconnect: () => void
}

export const createServerSlice: SliceCreator<ServerSlice> = (set, get) => {
  const resetConnection = () =>
    set({
      connection: 'connecting',
      lastSeq: 0,
      hydrated: false,
      staleSince: null,
      hydrationError: null,
      streamDead: false,
      unreachable: null,
      unreachableAt: null,
      approvalCode: null,
      retiredText: null,
    })
  return {
    info: null,
    identityKey: null,
    capabilities: null,
    connection: 'connecting',
    connectionEpoch: 0,
    terminalCacheEpoch: 0,
    lastSeq: 0,
    hydrated: false,
    staleSince: null,
    hydrationError: null,
    streamDead: false,
    unreachable: null,
    unreachableAt: null,
    approvalCode: null,
    retiredText: null,
    serverUpdate: null,
    serverUpdateError: null,
    serverUpdateUnsupported: false,
    serverUpdateProgress: null,
    serverUpdateProgressAt: 0,
    serverUpdateFrames: 0,
    agentList: null,
    setAgentList: (identity, agents) => set({ agentList: { identity, agents } }),
    setInfo: (info) => set({ info }),
    // Text shared to the last member's launch form is not the next member's.
    setIdentityKey: (identityKey) => {
      set((s) => {
        if (s.identityKey === identityKey) return { identityKey }
        const edgeLinked = Boolean(s.linkStatus?.edge_url)
        const linkStatusPending = s.capabilities === null || (s.capabilities.local?.includes('link.status') && !s.linkStatus)
        const restored = readLaunchDraft(identityKey, !edgeLinked && !linkStatusPending)
        const closed = readClosedLaunchDrafts(identityKey, !edgeLinked && !linkStatusPending)
        const storageError = edgeLinked ? clearLaunchDraft(identityKey) : null
        const inMemoryDraft = s.identityKey === null ? s.launchDraft : null
        const inMemoryClosed = s.identityKey === null ? s.closedLaunchDrafts : []
        const runViewMemory = s.savedRunViews[identityKey] ?? {}
        const runPanelMemory = s.savedRunPanels[identityKey] ?? {}
        const saved = s.savedTiles[identityKey] ?? emptyTiles()
        const files = s.fileTabs.length === 0 ? s.savedFileTabs[identityKey] : undefined
        const tiles = s.route.name === 'run' && s.route.params.runId
          ? routeTiles(saved, s.route.params, { ...viewContext(s), memory: runViewMemory }, runPanelMemory[s.route.params.runId])
          : saved
        return {
          identityKey,
          ...(files && { fileTabs: files.tabs, activeFileKey: files.active }),
          launchDefaults: s.savedLaunchDefaults[identityKey] ?? {},
          runViewMemory,
          runPanelMemory,
          tiles,
          savedTiles: { ...s.savedTiles, [identityKey]: tiles },
          paletteLaunchTask: '',
          paletteLaunchLinear: null,
          paletteLaunchFollowUp: null,
          launchDraft: inMemoryDraft ?? restored.draft,
          closedLaunchDrafts: [...inMemoryClosed, ...closed.drafts],
          launchDraftError: inMemoryDraft ? null : storageError
            ? `Could not remove launch draft from this browser: ${storageError}`
            : linkStatusPending ? launchDraftLinkStatusPending : restored.error ?? closed.error,
        }
      })
      get().syncClosedLaunchDrafts()
    },
    setCapabilities: (capabilities) => {
      set((s) => {
        if (s.launchDraftError !== launchDraftLinkStatusPending || !s.identityKey || capabilities === null) return { capabilities }
        if (capabilities.local?.includes('link.status') && !s.linkStatus) return { capabilities }
        if (s.paletteDialog === 'launch' || s.launchDraft) return { capabilities }
        if (s.linkStatus?.edge_url) {
          const error = clearLaunchDraft(s.identityKey)
          return {
            capabilities,
            launchDraftError: error ? `Could not remove launch draft from this browser: ${error}` : null,
          }
        }
        const restored = readLaunchDraft(s.identityKey)
        return { capabilities, launchDraft: restored.draft, launchDraftError: restored.error }
      })
      get().syncClosedLaunchDrafts()
    },
    setConnection: (connection) => set({ connection }),
    noteSeq: (seq) =>
      set((s) => (seq > s.lastSeq ? { lastSeq: seq } : {})),
    resetSeq: () =>
      set((s) => ({
        lastSeq: 0,
        terminalCacheEpoch: s.terminalCacheEpoch + 1,
        sessionLogs: {},
        laneHistory: {},
        laneBudget: historyBudget,
        traceLogs: {},
      })),
    setHydrated: (hydrated, error = null) =>
      set({ hydrated, hydrationError: error, ...(hydrated ? {} : { staleSince: null }) }),
    setStreamDead: () => set({ streamDead: true }),
    setUnreachable: (unreachable, approvalCode, at, retiredText) =>
      set({
        unreachable,
        unreachableAt: unreachable ? at ?? null : null,
        approvalCode: approvalCode ?? null,
        retiredText: (unreachable && retiredText) || null,
      }),
    setServerUpdate: (serverUpdate) =>
      set((s) => ({
        serverUpdate,
        serverUpdateError: null,
        serverUpdateUnsupported: false,
        ...progressAfterStatus(s.serverUpdateProgress, s.serverUpdateProgressAt, serverUpdate),
      })),
    setServerUpdateFailed: (serverUpdateError, unsupported = false) => set({ serverUpdateError, serverUpdateUnsupported: unsupported }),
    applyServerUpdate: (payload) =>
      set((s) =>
        payload.phase === 'available' || stalePhase(s.serverUpdateProgress, payload) || settledAlready(s.serverUpdateProgress, payload)
          ? { serverUpdateFrames: s.serverUpdateFrames + 1 }
          : {
              serverUpdateFrames: s.serverUpdateFrames + 1,
              serverUpdateProgress: payload,
              serverUpdateProgressAt:
                s.serverUpdateProgress?.phase === payload.phase ? s.serverUpdateProgressAt : Date.now(),
            },
      ),
    clearSettledServerUpdate: () =>
      set((s) =>
        s.serverUpdateProgress && phaseOrder[s.serverUpdateProgress.phase] === 0
          ? { serverUpdateProgress: null, serverUpdateProgressAt: 0 }
          : {},
      ),
    resetConnection,
    reconnect: () => {
      resetConnection()
      set((s) => ({ connectionEpoch: s.connectionEpoch + 1, sysboxState: null }))
    },
  }
}
