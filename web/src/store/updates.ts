import { toast } from 'sonner'
import { ApiError, codeConflict, codeMethodNotFound, type Api, type UpgradeRequired } from '@/lib/api'
import { capability } from '@/lib/capability'
import { message } from '@/lib/format'
import type {
  AutoUpdate,
  ServerUpdatePayload,
  UpdateApplyResult,
  UpdateBuildStatus,
  UpdateStatus,
} from '@/lib/types'
import { compareVersions } from '@/lib/version'
import type { RootState } from '@/store'
import type { SliceCreator } from '@/store/slice'

/** One target's place in docs/dashboard-frontend.md#update-prompts. */
export type UpdateTarget =
  | { state: 'unknown' }
  | { state: 'up_to_date'; version: string; checkedAt?: string }
  | { state: 'checking'; version?: string }
  // `unread`: the status read itself failed, not the release check behind it.
  | { state: 'check_failed'; error: string; checkedAt?: string; version?: string; unread?: boolean }
  | { state: 'available'; version: string; latest: string; notesUrl?: string }
  | ({ state: 'required' } & UpgradeRequired)
  // `detail`: why the server took an attempt back and waits again.
  | { state: 'scheduled'; latest: string; by: string; byServer?: boolean; rule?: AutoUpdate; detail?: string }
  // The server runs a build above its channel's newest and stays on it
  // until the channel reaches it.
  | { state: 'channel_wait'; version: string; build?: number; hotfix?: number; channel: string; latest: string; latestBuild?: number; latestHotfix?: number }
  | { state: 'applying'; latest: string; step?: string }
  | { state: 'restarting'; latest: string }
  | { state: 'ready_to_restart'; latest: string }
  | { state: 'failed'; latest: string; error: string }
  | { state: 'rolled_back'; latest: string; error: string }

export type ClientApply =
  | { name: 'idle' }
  | { name: 'applying' }
  | { name: 'done'; result: UpdateApplyResult }
  // `version` is the release the click was for; a check naming another
  // one starts over.
  | { name: 'failed'; detail: string; version: string }
  // The member closed the administrator dialog, or macOS refused the
  // password: nothing was downloaded into place.
  | { name: 'cancelled'; detail: string; version: string }
  // The click's fresh check found this machine already on the newest
  // release; the version it was made about.
  | { name: 'current'; version: string }

/** A server whose update phases stop arriving for this long has failed. */
export const SERVER_UPDATE_TIMEOUT_MS = 10 * 60 * 1000

export interface UpdatesSlice {
  /** The last -32005 / 426 from any call; the dashboard is gated while set. */
  updateRequired: UpgradeRequired | null
  setUpdateRequired: (required: UpgradeRequired | null) => void
  clientChecking: boolean
  /** The last update.check failure, verbatim; the last good answer stays. */
  clientCheckError: string | null
  serverChecking: boolean
  clientApply: ClientApply
  clientBuild: UpdateBuildStatus | null
  /** The update is installed and its restart waits for unsent work. */
  restartHeld: boolean
  /** The gateway just refused a restart, because another page would lose something. */
  othersUnsent: boolean
  /** The update under way was started by nobody's click. */
  autoUpdating: boolean
  /** An automatic update runs with the shell still up, because it holds unsent work. */
  updateBehindShell: boolean
}

export const createUpdatesSlice: SliceCreator<UpdatesSlice> = (set) => ({
  updateRequired: null,
  setUpdateRequired: (updateRequired) => set({ updateRequired }),
  clientChecking: false,
  clientCheckError: null,
  serverChecking: false,
  clientApply: { name: 'idle' },
  clientBuild: null,
  restartHeld: false,
  othersUnsent: false,
  autoUpdating: false,
  updateBehindShell: false,
})

export function gatedBy(s: Pick<RootState, 'updateRequired'>, update: UpdateStatus | null): boolean {
  return s.updateRequired !== null || update?.client_update_required === true
}

/** The release update.apply would install: a gated gateway names the server's. */
export function installTarget(update: UpdateStatus | null, gated: boolean): string {
  return (gated && update?.target_version) || update?.cli.latest || ''
}

type Store = {
  getState: () => RootState
  setState: (partial: Partial<RootState>) => void
}

// Only the newest read of each kind writes, so a click supersedes reads in
// flight; `pending` counts because reads overlap, and `settled` is the
// newest read that answered.
type Reads = WeakMap<Store, { issued: number; pending: number; settled: number }>
const clientReads: Reads = new WeakMap()
const statusReads: Reads = new WeakMap()

function counter(reads: Reads, store: Store) {
  let c = reads.get(store)
  if (!c) {
    c = { issued: 0, pending: 0, settled: 0 }
    reads.set(store, c)
  }
  return c
}

export function clientCheckPending(store: Store): boolean {
  return counter(clientReads, store).pending > 0
}

/** The newest status read is out: its answer will be written, so a later frame makes it ask again. */
export function serverStatusPending(store: Store): boolean {
  const c = counter(statusReads, store)
  return c.settled < c.issued
}

/** update.check; `refresh` skips the gateway's cached answer. */
export async function checkClient(store: Store, client: Api, refresh = false): Promise<UpdateStatus> {
  const c = counter(clientReads, store)
  const id = ++c.issued
  c.pending += 1
  if (refresh) store.setState({ clientChecking: true })
  const asked = store.getState().info
  try {
    const status = await client.localUpdateCheck(refresh)
    if (status.updated_to) toast.success(`Updated to ${status.updated_to}`)
    if (id === c.issued) {
      // A failed lookup keeps the last release it found; the server half is fresh.
      const previous = store.getState().update
      const next = status.cli_error && previous ? { ...status, cli: previous.cli } : status
      store.getState().setUpdate(next)
      // The gateway reads server.info live for this answer, while a reconnect
      // that replays events never re-reads it. A hydration that landed while
      // the check was out read later than the gateway did, so it stands.
      const info = store.getState().info
      const stale = info && (next.server_version !== info.server_version || next.server_build !== info.build || next.server_hotfix !== info.hotfix)
      if (info && info === asked && next.server_version && stale) {
        store.getState().setInfo({ ...info, server_version: next.server_version, build: next.server_build, hotfix: next.server_hotfix })
      }
      store.setState({ clientCheckError: status.cli_error || null })
      const s = store.getState()
      const apply = s.clientApply
      const target = installTarget(next, gatedBy(s, next))
      if ((apply.name === 'failed' || apply.name === 'cancelled') && target && target !== apply.version) {
        store.setState({ clientApply: { name: 'idle' } })
      }
    }
    return status
  } catch (err) {
    if (id === c.issued) store.setState({ clientCheckError: message(err) })
    throw err
  } finally {
    c.pending -= 1
    if (id === c.issued) store.setState({ clientChecking: false })
  }
}

/** Resolves to this read's own error, or null once it answered. */
export async function readServerStatus(store: Store, client: Api, refresh = false): Promise<string | null> {
  const c = counter(statusReads, store)
  const id = ++c.issued
  c.pending += 1
  if (refresh) store.setState({ serverChecking: true })
  const frames = store.getState().serverUpdateFrames
  try {
    const status = await client.serverUpdateStatus(refresh)
    if (id !== c.issued) return null
    // A server.update frame that landed meanwhile may be newer than this answer.
    if (store.getState().serverUpdateFrames !== frames) return await readServerStatus(store, client, refresh)
    store.getState().setServerUpdate(status)
    return null
  } catch (err) {
    if (id === c.issued) store.getState().setServerUpdateFailed(message(err), err instanceof ApiError && err.code === codeMethodNotFound)
    return message(err)
  } finally {
    c.pending -= 1
    c.settled = Math.max(c.settled, id)
    if (id === c.issued && store.getState().serverChecking) store.setState({ serverChecking: false })
  }
}

/** The member asked: both reads skip their caches, and failures are shown. */
export async function checkForUpdates(
  store: Store,
  client: Api,
  serves: { client: boolean; server: boolean },
): Promise<void> {
  await Promise.all([
    serves.client ? checkClient(store, client, true).catch(() => {}) : undefined,
    serves.server ? readServerStatus(store, client, true) : undefined,
  ])
}

/**
 * update.apply after a fresh check, then update.status polls while the
 * desktop-app rebuild it may start is running. With `hold`, the restart that
 * ends it waits for this tab; `auto` says no person asked, and the answer is
 * then whether another page's install was in the way.
 */
export async function applyClientUpdate(store: Store, client: Api, hold?: RestartHold & { auto?: boolean }): Promise<boolean> {
  store.setState({ clientApply: { name: 'applying' }, clientBuild: null, autoUpdating: hold?.auto === true })
  let result: UpdateApplyResult
  let version = ''
  try {
    const fresh = await checkClient(store, client, true)
    if (hold?.auto && !fresh.auto_apply) {
      // A server that stopped answering is why; any other reason leaves the update to a click.
      const version = installTarget(fresh, true)
      store.setState({ clientApply: fresh.server_error ? { name: 'failed', detail: fresh.server_error, version } : { name: 'idle' } })
      return false
    }
    const required = store.getState().updateRequired
    const gated = gatedBy(store.getState(), fresh)
    version = installTarget(fresh, gated)
    // A gated gateway found the server's release despite a failed latest lookup.
    if (fresh.cli_error && !(gated && fresh.target_version)) {
      store.setState({ clientApply: { name: 'failed', detail: fresh.cli_error, version } })
      return false
    }
    // A gated gateway installs the server's release, not the latest, and
    // says which in target_version; an older gateway omits the field.
    if (gated) {
      if (fresh.target_version === '') {
        const serverVersion = fresh.server_version || required?.server_version || ''
        const minimum = fresh.min_client_version || required?.min_client_version || serverVersion
        store.setState({
          clientApply: {
            name: 'failed',
            version,
            detail: `update.check: no published release matches the server: it runs ${serverVersion} and accepts clients from ${minimum}, and target_version is empty`,
          },
        })
        return false
      }
    } else if (!fresh.cli.update_available) {
      store.setState({ clientApply: { name: 'current', version: fresh.cli.version } })
      return false
    }
    store.getState().setInstallingUpdate(true)
    result = await client.localUpdateApply(hold && { auto: hold.auto, hold: hold.tab })
    // Only `restarting` says the gateway is going away on purpose; an
    // unsupervised gateway stays, and the flag is never cleared.
    if (result.restarting && !hold) store.getState().setGatewayRestarting(true)
    store.setState({ clientApply: { name: 'done', result } })
  } catch (err) {
    // 403 is the gateway's "administrator access was not granted"; a
    // bearer-token refusal is 401.
    if (hold?.auto && err instanceof ApiError && err.code === codeConflict) {
      store.setState({ clientApply: { name: 'idle' } })
      return true
    }
    const detail = message(err)
    store.setState({
      clientApply:
        err instanceof ApiError && err.status === 403
          ? { name: 'cancelled', detail, version }
          : { name: 'failed', detail, version },
    })
    return false
  } finally {
    store.getState().setInstallingUpdate(false)
  }
  await finishUpdate(store, client, result, hold)
  return false
}

/** Picks up an update the gateway holds: this page was reloaded, or another tab started it. */
export async function followHeldUpdate(store: Store, client: Api, held: NonNullable<UpdateStatus['held_update']>, hold: RestartHold): Promise<void> {
  const result = { updated: [], version: held.version, restarting: true, rebuilding: held.rebuilding, held_by: held.tab }
  store.setState({ clientApply: { name: 'done', result }, autoUpdating: true })
  await finishUpdate(store, client, result, hold)
}

/** The tab a restart waits for, and whether that tab may restart now. */
export interface RestartHold {
  tab: string
  safe: () => boolean
}

async function finishUpdate(store: Store, client: Api, result: UpdateApplyResult, hold?: RestartHold): Promise<void> {
  while (result.rebuilding) {
    await new Promise((resolve) => setTimeout(resolve, 1000))
    try {
      const build = await client.localUpdateStatus()
      store.setState({ clientBuild: build })
      if (build.phase === 'error') return
      if (build.phase === 'done') break
    } catch {
      // A failed poll is transient; the next tick retries.
    }
  }
  if (!hold || !result.restarting) return
  store.setState({ restartHeld: true })
  // Restart now ends the wait, whether or not its call worked. Another page's restart shows as a gateway that is gone.
  for (let missed = 0; store.getState().restartHeld;) {
    store.setState({ othersUnsent: false })
    if (hold.safe() && (await restartClient(store, client, hold.tab))) return
    await new Promise((resolve) => setTimeout(resolve, 1000))
    missed = await client.localUpdateStatus().then(() => 0, (err: unknown) => (err instanceof ApiError ? 0 : missed + 1))
    if (missed > 1) gatewayGone(store)
  }
}

/** The gateway is gone or going: whatever this page last heard, it has not failed. */
export function gatewayGone(store: Store): void {
  const s = store.getState()
  s.setGatewayRestarting(true)
  const result = { updated: [], version: installTarget(s.update, true), restarting: true, rebuilding: false }
  store.setState({ restartHeld: false, clientApply: s.clientApply.name === 'done' ? s.clientApply : { name: 'done', result } })
}

/** Lets the gateway go through with the restart it holds. With `tab` no person asked, and the gateway can refuse. */
export async function restartClient(store: Store, client: Api, tab?: string): Promise<boolean> {
  try {
    if ((await client.localUpdateRestart(tab)).restarting === false) {
      store.setState({ othersUnsent: true })
      return false
    }
    gatewayGone(store)
  } catch (err) {
    if (err instanceof ApiError) store.setState({ restartHeld: false, clientApply: { name: 'failed', detail: message(err), version: installTarget(store.getState().update, true) } })
    else gatewayGone(store)
  }
  return true
}

const proven = { 'cfd update': 'cfd', 'cloudfield update': 'cloudfield', 'cloudfield update': 'cloudfield' } as const

/** The client command a person types on this machine: the name the local
 * gateway's update_command proves runs its binary. A page the server serves
 * has no update.check, and an older or failed probe sends none: `cloudfield`.
 * A packaged gateway (the Android app) has no shell, so its commands are
 * typed on another computer: `cloudfield`. */
export function commandName(update: UpdateStatus | null): 'cfd' | 'cloudfield' | 'cloudfield' {
  if (update?.cli.packaged) return 'cloudfield'
  const command = update?.update_command
  return (command && Object.hasOwn(proven, command) && proven[command]) || 'cloudfield'
}

/** What the gate offers in place of a button that could not work. */
export function manualCommand(update: UpdateStatus | null): string {
  const command = update?.update_command ?? 'cloudfield update'
  return update?.install_method === 'manual' ? `sudo ${command}` : command
}

export function clientTarget(s: RootState): UpdateTarget {
  const update = s.update
  const apply = s.clientApply
  const latest = (apply.name === 'done' && apply.result.version) || installTarget(update, gatedBy(s, update))
  if (apply.name === 'applying') return { state: 'applying', latest }
  if (apply.name === 'failed') return { state: 'failed', latest, error: apply.detail }
  if (apply.name === 'done') {
    if (apply.result.rebuilding && s.clientBuild?.phase === 'error') {
      return { state: 'failed', latest, error: s.clientBuild.error ?? 'the rebuild failed' }
    }
    if (apply.result.rebuilding && s.clientBuild?.phase !== 'done') {
      return { state: 'applying', latest, step: s.clientBuild?.phase }
    }
    return apply.result.restarting ? { state: 'restarting', latest } : { state: 'ready_to_restart', latest }
  }
  if (s.updateRequired) return { state: 'required', ...s.updateRequired }
  if (update?.client_update_required) {
    const serverVersion = update.server_version
    return {
      state: 'required',
      message: `this cloudfield is ${update.cli.version} and the server runs ${serverVersion}; update this client first, then retry`,
      client_version: update.cli.version,
      server_version: serverVersion,
      min_client_version: update.min_client_version ?? '',
    }
  }
  if (s.clientChecking) return { state: 'checking', version: update?.cli.version }
  if (update?.cli.update_available && update.cli.latest) {
    return { state: 'available', version: update.cli.version, latest: update.cli.latest, notesUrl: update.cli.release_url }
  }
  if (s.clientCheckError) {
    return { state: 'check_failed', error: s.clientCheckError, checkedAt: update?.cli.checked_at, version: update?.cli.version }
  }
  if (update) return { state: 'up_to_date', version: update.cli.version, checkedAt: update.cli.checked_at }
  return { state: 'unknown' }
}

/**
 * Who the sidebar and the desktop prompt for the server's newest release:
 * nobody while its status is unread; on a server from before the
 * automatic-updates setting, or one too old to serve the status, everyone
 * while it is behind; on one with it, super admins for the release in
 * `prompt` only, until a cancel declines it. A cancel that says why, such
 * as turning the setting off, declines nothing.
 */
export function serverPrompt(s: RootState, server: UpdateTarget): 'everyone' | 'super_admins' | null {
  if (server.state !== 'available') return null
  const status = s.serverUpdate
  if (!status) return s.serverUpdateUnsupported || !capability(s.capabilities).hasMethod('server.update_status') ? 'everyone' : null
  if (!status.auto_update) return 'everyone'
  const progress = s.serverUpdateProgress
  const declined = progress?.phase === 'cancelled' && !progress.detail && progress.version === status.prompt
  return status.prompt === server.latest && !declined ? 'super_admins' : null
}

/** The actor of an update the server scheduled itself (internal/serverupdate). */
const serverActor = 'server'

function lastError(s: RootState): string {
  return s.serverUpdate?.error || s.serverUpdate?.last?.detail || s.serverUpdateError || ''
}

export function serverTarget(s: RootState, now: number): UpdateTarget {
  const status = s.serverUpdate
  const progress: ServerUpdatePayload | null = s.serverUpdateProgress
  const running = status?.server_version || s.info?.server_version || s.update?.server_version || ''
  const latest = status?.latest_version || status?.latest || s.update?.cli.latest || ''
  const target = progress?.version || status?.to_version || latest
  // The server compares with selfupdate.Behind itself; its answer stands.
  const isBehind = status ? status.update_available : (s.update?.server_behind ?? false)
  switch (progress?.phase) {
    case 'scheduled': {
      // The status's pending record is the newer word on who scheduled it and under which setting.
      const pending = status?.pending?.version === target ? status.pending : undefined
      return {
        state: 'scheduled',
        latest: target,
        by: pending ? pending.requested_by : (progress.actor_id ?? ''),
        byServer: pending ? pending.by_server : progress.actor_id === serverActor,
        rule: pending ? pending.rule : progress.rule,
        detail: progress.detail,
      }
    }
    case 'preflight':
    case 'applying':
    case 'restarting':
    case 'verifying': {
      if (now - s.serverUpdateProgressAt > SERVER_UPDATE_TIMEOUT_MS) {
        const known = lastError(s)
        return {
          state: 'failed',
          latest: target,
          error: `The server did not finish updating to ${target} within 10 minutes.${known ? ` Last error: ${known}` : ''}`,
        }
      }
      if (progress.phase === 'restarting' || progress.phase === 'verifying') return { state: 'restarting', latest: target }
      return { state: 'applying', latest: target, step: progress.phase }
    }
    case 'failed':
      return { state: 'failed', latest: target, error: progress.detail || lastError(s) }
    case 'rolled_back':
      return { state: 'rolled_back', latest: target, error: progress.detail || lastError(s) }
  }
  // A cancel's own answer outranks the snapshot read before it.
  if (status?.pending && progress?.phase !== 'cancelled') {
    return { state: 'scheduled', latest: status.pending.version, by: status.pending.requested_by, byServer: status.pending.by_server, rule: status.pending.rule }
  }
  // A prompt for another release outranks the outcome of the last attempt.
  const settled = isBehind && !(status?.prompt && status.prompt !== status.to_version)
  if (settled && status?.phase === 'failed') return { state: 'failed', latest: target, error: lastError(s) }
  if (settled && status?.phase === 'rolled_back') return { state: 'rolled_back', latest: target, error: lastError(s) }
  if (s.serverChecking) return { state: 'checking', version: running }
  if (status?.channel_wait && latest) {
    return {
      state: 'channel_wait',
      version: running,
      build: status.server_build,
      hotfix: status.server_hotfix,
      channel: status.channel ?? '',
      latest,
      latestBuild: status.latest_build,
      latestHotfix: status.latest_hotfix,
    }
  }
  if (isBehind && latest) return { state: 'available', version: running, latest, notesUrl: status?.notes_url }
  if (s.serverUpdateError) {
    return { state: 'check_failed', error: s.serverUpdateError, checkedAt: status?.checked_at, version: running, unread: true }
  }
  if (status?.check_error) {
    return { state: 'check_failed', error: status.check_error, checkedAt: status.checked_at, version: running }
  }
  // Only a release check that answered can say there is nothing newer.
  if (status && (status.latest_version || status.latest)) return { state: 'up_to_date', version: running, checkedAt: status.checked_at }
  return { state: 'unknown' }
}

/** The release core of a version, so a prerelease or source build of a release is not "newer" than it. */
function core(version: string): string {
  return /^v?[0-9]+\.[0-9]+\.[0-9]+/.exec(version)?.[0] ?? ''
}

/**
 * The server runs an older release than this client. The server refuses
 * only clients older than itself, so this is not a refusal: it is the
 * reverse direction, where new client features have no server to serve them.
 * Both sides' signed builds decide when both report one, as the server's
 * gate does; otherwise the release version does.
 */
export function serverTooOld(
  update: UpdateStatus | null,
  serverVersion = '',
  serverBuild?: { build?: number; hotfix?: number },
): { client: string; server: string } | null {
  // `server.info` is re-read on every reconnect; `update.check` only on its own poll.
  const running = serverVersion || update?.server_version
  if (!update || !running) return null
  const clientBuild = update.cli_build ?? 0
  const build = (serverBuild ? serverBuild.build : update.server_build) ?? 0
  if (clientBuild > 0 && build > 0) {
    const hotfix = (serverBuild ? serverBuild.hotfix : update.server_hotfix) ?? 0
    const ahead = clientBuild !== build ? clientBuild > build : (update.cli_hotfix ?? 0) > hotfix
    return ahead ? { client: update.cli.version, server: running } : null
  }
  const client = core(update.cli.version)
  const server = core(running)
  if (!client || !server) return null
  return (compareVersions(client, server) ?? 0) > 0 ? { client: update.cli.version, server: running } : null
}
