// The contract is docs/local-gateway.md: POST /api/v1/<rpc.method> with the
// method's params as the body, bearer token from `cloudfield gui`.

import { ConnectionError, connectionMessage, type ConnectionOptions } from '@/lib/connection'
import { randomID } from '@/lib/random'
import type {
  AgentDefinition,
  AgentInstallOutput,
  AgentInstallResult,
  AgentModelsResult,
  AgentRemoveResult,
  AgentInfo,
  AgentLogin,
  AgentLoginListResult,
  LinearIssue,
  LinearStatus,
  LinearTeam,
  AttentionItem,
  AttentionMention,
  QuestionAnswerResult,
  QuestionHistoryItem,
  BudgetReport,
  ChildLimits,
  ChildSettings,
  ChildSettingsParams,
  LaunchDefaultsResult,
  LaunchDefaultsSetParams,
  AllowForNowResult,
  PermissionPrompts,
  Connector,
  ConnectorCode,
  ConnectorList,
  CoordMessagesListResult,
  DaemonInstallResult,
  DaemonStatusResult,
  Device,
  DiskUsage,
  EdgeLinkResult,
  EdgeRefusal,
  EdgeLogin,
  EdgePath,
  EdgeServer,
  EdgeStatus,
  EnvSaveResult,
  EvidenceGetResult,
  EvidencePacketListResult,
  EvidencePatchResult,
  EvidenceTranscriptResult,
  GatewayCapabilities,
  GitHubConnectResult,
  GitHubOAuthResult,
  GitHubRepositoryListResult,
  GitHubProbeResult,
  GitIdentity,
  InsightsParams,
  InsightsResult,
  Invitation,
  InvitationResult,
  WorkspaceAccess,
  LinkApplyResult,
  LinkRepoResult,
  LinkStatus,
  Member,
  MemberIdentities,
  MemberList,
  MemberMerge,
  MemoryAddParams,
  MemoryAddResult,
  MemoryBriefResult,
  MemoryPinResult,
  MemoryRmResult,
  MemoryScope,
  MemorySearchParams,
  MemorySearchResult,
  MemoryShowResult,
  MergeCode,
  MergePlan,
  MergeProposal,
  Overlap,
  PresenceEntry,
  ParkedCheckout,
  PublishRefusal,
  PullResult,
  PullSwitchResult,
  RecordedPullRequest,
  RepoFastForwardResult,
  RepoPushResult,
  RoomDecideResult,
  RoomResolution,
  RoomResolveResult,
  RunChildrenResult,
  RunChildrenSetting,
  RoomMention,
  RoomMessage,
  RoomMessageListResult,
  RoomPostResult,
  RunInputRespondResult,
  RoomStatusResult,
  SideQuestion,
  SlackLinkResult,
  SlackStatusResult,
  SlackUnlinkResult,
  RoomMessageAnchor,
  RoomMessageKind,
  UsageResult,
  RunHeld,
  RunParks,
  KnowledgeDeliveryResult,
  WaitCondition,
  Watch,
  WatchCreateParams,
  WatchGetResult,
  WatchListParams,
  MemberExportResult,
  MemberImportParams,
  MemberImportResult,
  MemberExportParams,
  MemberDeviceResult,
  MemberSignInsExportParams,
  MemberSignInsExportResult,
  MemberSignInsImportParams,
  MemberSignInsImportResult,
  AuditListParams,
  AuditListResult,
  PreferenceAddParams,
  PreferenceDeleteResult,
  PreferenceExpect,
  PreferenceListParams,
  PreferenceListResult,
  PreferenceResult,
  PreferenceUpdateParams,
  WatchResult,
  WatchUpdateParams,
  NotifyPrefs,
  NotifyPrefsSetParams,
  WorkspaceMirrorAuth,
  WorkspaceMirrorResult,
  FileDiff,
  FileDownload,
  FileRead,
  FilesFindResult,
  FilesSearchResult,
  FilesTreeResult,
  Permission,
  Trigger,
  TriggerProvider,
  TriggerRequest,
  CloseOutcome,
  LaunchWaiting,
  Run,
  RunCarry,
  CarryMark,
  RunListParams,
  RunListResult,
  RunCloseCheck,
  RunCleanupEstimate,
  RunCleanupList,
  RunCleanupSelection,
  RunReviewFinishedResult,
  ReviewFinishedClose,
  RunPatch,
  Schedule,
  ServerEdge,
  ServerEdgeClaimCode,
  ServerInfo,
  AutoUpdate,
  AutoUpdateSetting,
  ReleaseChannel,
  ServerAutoUpdateSet,
  ServerReleaseChannelSet,
  ServerUpdateResult,
  ServerUpdateStatus,
  RunLimits,
  ServerCapacity,
  Host,
  HostJoinCode,
  HostList,
  HostMode,
  ServerLiveSessionLimit,
  AwakeSettings,
  ServerAwake,
  ServerAwakeSettings,
  ServerRunLimits,
  SysboxStatus,
  ServerUpdateWhen,
  SyncSessionState,
  SyncStatusResult,
  TerminalHistoryParams,
  TerminalHistoryResult,
  TerminalExecResult,
  TerminalStatusResult,
  Template,
  TemplateLaunch,
  TimelinePage,
  TimelineQuery,
  UpdateApplyResult,
  UpdateBuildStatus,
  UpdateStatus,
  Workspace,
  WorkspaceBranches,
  SavedBranch,
  WorkspaceEnvironment,
  WorkspaceVariable,
  SystemStatsParams,
  SystemStatsResult,
  ResourceMapResult,
  ShownCheckout,
} from '@/lib/types'
import type {
  DevArtifactDownloadRequest,
  DevArtifactListParams,
  DevArtifactListResult,
  DevArtifactRetainParams,
  DevArtifactRetainResult,
  DevBrowserActionParams,
  DevBrowserActionResult,
  DevBrowserCloseParams,
  DevBrowserCloseResult,
  DevBrowserConsoleParams,
  DevBrowserConsoleResult,
  DevBrowserInspectParams,
  DevBrowserInspectResult,
  DevBrowserNavigateParams,
  DevBrowserNavigateResult,
  DevBrowserNetworkParams,
  DevBrowserNetworkResult,
  DevBrowserOpenParams,
  DevBrowserOpenResult,
  DevBrowserPagesParams,
  DevBrowserPagesResult,
  DevBrowserResetParams,
  DevBrowserResetResult,
  DevBrowserScreenshotParams,
  DevBrowserScreenshotResult,
  DevBrowserStatusParams,
  DevBrowserStatusResult,
  DevBrowserStreamRequest,
  DevBrowserViewportParams,
  DevBrowserViewportResult,
  DevControlAcquireParams,
  DevControlAcquireResult,
  DevControlReleaseParams,
  DevControlReleaseResult,
  DevControlStatusParams,
  DevControlStatusResult,
  DevPortListParams,
  DevPortListResult,
  DevTerminalInputParams,
  DevTerminalInputResult,
  DevTerminalListParams,
  DevTerminalListResult,
  DevTerminalResizeParams,
  DevTerminalResizeResult,
  DevTerminalScreenshotParams,
  DevTerminalScreenshotResult,
  DevTerminalStartParams,
  DevTerminalStartResult,
  DevTerminalStopParams,
  DevTerminalStopResult,
} from '@/lib/development-types'
import type {
  RunGitCommitParams,
  RunGitCommitResult,
  RunGitDiffParams,
  RunGitDiffResult,
  RunGitLogParams,
  RunGitLogResult,
  RunGitPushParams,
  RunGitPushResult,
  RunGitStatusParams,
  RunGitStatusResult,
  RunPRCreateParams,
  RunPRCreateResult,
  RunPRFeedbackParams,
  RunPRFeedbackResult,
  RunPRMergeParams,
  RunPRMergeResult,
  RunPRStatusParams,
  RunPRStatusResult,
  WorkspaceImportParams,
  WorkspaceImportResult,
} from '@/lib/run-repository-types'
import type { AssistantAccount, AssistantRule, AssistantSettings, AssistantSettingsParams, AssistantStartParams, AssistantStatus, ViewContext } from '@/lib/assistant-types'
import { conversationUnreadable, newConversationUnfinished } from '@/lib/assistant-types'
import { memoryMethods } from '@/lib/api-memory'
import { drawKinds } from '@/lib/kinds'
import type { MemberRuleAddParams, MemberRuleEditParams, MemberRuleRead, MemberRuleReadParams, MemberRuleResult, MemberRulesList, MemberRulesListParams, MemberRuleStateParams, MemberRuleUndoResult, RuleRequest } from '@/lib/member-rule-types'
import type { KnowledgeItemResult, KnowledgeListResult, KnowledgeShowResult, KnowledgeState, KnowledgeSupersedeParams, KnowledgeWriteParams } from '@/lib/knowledge-types'
import type { SessionHistory, SessionItem, SessionLease } from '@/lib/session-types'

const API_BASE = '/api/v1'
export const MAX_TERMINAL_IMAGE_BYTES = 8 * 1024 * 1024
export const MAX_TERMINAL_FILE_BYTES = 64 * 1024 * 1024
export const TERMINAL_IMAGE_TYPES = ['image/png', 'image/jpeg', 'image/gif', 'image/webp'] as const

type TerminalImageType = (typeof TERMINAL_IMAGE_TYPES)[number]

export function isTerminalImageType(type: string): type is TerminalImageType {
  return (TERMINAL_IMAGE_TYPES as readonly string[]).includes(type)
}

export function readFileBase64(file: File): Promise<string> {
  const { promise, resolve, reject } = Promise.withResolvers<string>()
  const reader = new FileReader()
  reader.onload = () => {
    if (typeof reader.result !== 'string') {
      reject(new Error('Could not read file'))
      return
    }
    const comma = reader.result.indexOf(',')
    if (comma < 0) {
      reject(new Error('Could not encode file'))
      return
    }
    resolve(reader.result.slice(comma + 1))
  }
  reader.onerror = () => reject(reader.error ?? new Error('Could not read file'))
  reader.readAsDataURL(file)
  return promise
}

/** The gateway validates the decoded bytes again; this check only avoids
 * sending files the RPC cannot accept. */
async function uploadTerminalImage(file: File, runID?: string): Promise<{ path: string }> {
  if (!isTerminalImageType(file.type)) {
    throw new Error('Choose a PNG, JPEG, GIF, or WebP image.')
  }
  if (file.size > MAX_TERMINAL_IMAGE_BYTES) {
    throw new Error('Image must be 8 MiB or smaller.')
  }
  const content = await readFileBase64(file)
  const result = await call<{ path: string }>('terminal.image', {
    ...(runID ? { run_id: runID } : {}),
    content,
  })
  if (!result.path.startsWith('/')) {
    throw new Error('The server returned an unusable image path.')
  }
  return result
}

async function uploadTerminalFile(file: File, runID?: string): Promise<{ path: string }> {
  if (file.size > MAX_TERMINAL_FILE_BYTES) {
    throw new Error('File must be 64 MiB or smaller.')
  }
  const content = await readFileBase64(file)
  const result = await call<{ path: string }>('terminal.file', {
    ...(runID ? { run_id: runID } : {}),
    name: file.name,
    content,
  })
  if (!result.path.startsWith('/')) {
    throw new Error('The server returned an unusable file path.')
  }
  return result
}

/** A JSON-RPC error's data. The local gateway sets `refusal` on every
 * failure on the edge path; other fields belong to the method. */
/** `retired` is set when the edge address dialed refused as retired; its
 * text is `refusal.refusal`. */
export type ApiErrorData = { refusal?: EdgeRefusal; edge_path?: EdgePath; retired?: { replacement: string } } & Record<string, unknown>

// internal/protocol's error codes.
export const codeNotFound = -32000
export const codeDenied = -32001
export const codeInvalidState = -32002
export const codeConflict = -32003
export const codeUnavailable = -32004
export const codeUpgradeRequired = -32005
export const codeMethodNotFound = -32601

/** The data of a -32005: this client is older than the server's release.
 * Its `command` is dropped: a server must not choose what the dashboard
 * offers to paste into a terminal. */
export interface UpgradeRequired {
  message: string
  client_version: string
  server_version: string
  min_client_version: string
}

/** Gateways answer a -32005 with HTTP 426; either one marks the refusal. */
export function upgradeRequired(err: unknown): UpgradeRequired | null {
  if (!(err instanceof ApiError)) return null
  if (err.code !== codeUpgradeRequired && err.status !== 426) return null
  // The client prefixes its own request path; the server's words follow.
  return upgradeFrom(err.message.replace(/^[^\s:]+: /, ''), err.data)
}

/** The refusal as the stream ack and the RPC error both carry it. */
export function upgradeFrom(message: string, data: ApiErrorData = {}): UpgradeRequired {
  const text = (key: string) => (typeof data[key] === 'string' ? (data[key] as string) : '')
  return {
    message,
    client_version: text('client_version'),
    server_version: text('server_version'),
    min_client_version: text('min_client_version'),
  }
}

let upgradeListener: (required: UpgradeRequired) => void = () => {}

/** Hears every upgrade-required refusal, from any call. */
export function onUpgradeRequired(listener: (required: UpgradeRequired) => void): void {
  upgradeListener = listener
}

/** The data.reason names of an error whose message is a sentence written for a person, shown with no label. */
const personReasons = new Set<unknown>([conversationUnreadable, newConversationUnfinished])

async function refusal(res: Response, label: string): Promise<ApiError> {
  const err = await failure(res)
  // Server errors mostly open with their method already; a second label would misquote them. The Rules tab shows a
  // knowledge refusal as the wire words it.
  const bare = err.message.startsWith(`${label}: `) || label.startsWith('knowledge.') || personReasons.has(err.data?.reason)
  const text = bare ? err.message : `${label}: ${err.message}`
  const refused = new ApiError(res.status, text, err.code, err.data)
  // Keep credential responses in the page that requested them.
  const required = label === 'agent.login.api_key' || label.startsWith('connection.') ? null : upgradeRequired(refused)
  if (required) upgradeListener(required)
  return refused
}

export class ApiError extends Error {
  constructor(
    readonly status: number,
    message: string,
    readonly code?: number,
    readonly data?: ApiErrorData,
  ) {
    super(message)
    this.name = 'ApiError'
  }
}

// Every request carries a token, loopback included. Keep it out of the
// address bar once read.
const tokenKey = 'cloudfield.token'

function bearer(): string | null {
  if (typeof window === 'undefined') return null
  const fromURL = new URLSearchParams(window.location.search).get('token')
  if (fromURL) {
    window.sessionStorage.setItem(tokenKey, fromURL)
    const clean = new URL(window.location.href)
    clean.searchParams.delete('token')
    window.history.replaceState({}, '', clean.toString())
    return fromURL
  }
  return window.sessionStorage.getItem(tokenKey)
}

export async function call<T>(method: string, params: unknown = {}, signal?: AbortSignal, keepalive = false): Promise<T> {
  const token = bearer()
  const res = await fetch(`${API_BASE}/${method}`, {
    method: 'POST',
    headers: {
      'content-type': 'application/json',
      ...(token ? { authorization: `Bearer ${token}` } : {}),
    },
    body: JSON.stringify(params),
    signal,
    ...(keepalive ? { keepalive } : {}),
    ...(method === 'agent.login.api_key' && { redirect: 'error' }),
    ...(method.startsWith('connection.') && { redirect: 'error', cache: 'no-store' }),
  })
  if (!res.ok) throw await refusal(res, method)
  return (await res.json()) as T
}

const exportFrame = 'park-export'

/**
 * Starts the browser's own download of one parked checkout: a form POST into a hidden frame, the bearer in its body and
 * never the URL. A download leaves the frame alone; a refusal loads there as JSON, and `refused` gets its message.
 */
export function exportPark(runID: string, park: Pick<ParkedCheckout, 'checkout' | 'manifest'>, refused: (message: string) => void): void {
  const frame = document.querySelector<HTMLIFrameElement>(`iframe[name="${exportFrame}"]`) ?? document.body.appendChild(
    Object.assign(document.createElement('iframe'), { name: exportFrame, hidden: true }))
  frame.onload = () => {
    const text = frame.contentDocument?.body?.textContent
    if (!text || frame.contentWindow?.location.href === 'about:blank') return
    let said = text
    try {
      said = (JSON.parse(text) as { error?: { message?: string } }).error?.message ?? text
    } catch {
      // Not the gateway's JSON, such as a proxy's own page: show it as it came.
    }
    refused(said)
  }
  const form = document.createElement('form')
  form.method = 'post'
  form.target = exportFrame
  form.action = `/api/runs/${encodeURIComponent(runID)}/parks/${encodeURIComponent(park.checkout)}/${encodeURIComponent(park.manifest)}`
  form.hidden = true
  const token = bearer()
  if (token) form.append(Object.assign(document.createElement('input'), { type: 'hidden', name: 'token', value: token }))
  document.body.append(form)
  form.submit()
  form.remove()
}

async function getResponse(path: string, signal?: AbortSignal): Promise<Response> {
  const token = bearer()
  const res = await fetch(`${API_BASE}${path}`, {
    headers: token ? { authorization: `Bearer ${token}` } : {},
    signal,
  })
  if (!res.ok) throw await refusal(res, path)
  return res
}

async function get<T>(path: string, signal?: AbortSignal): Promise<T> {
  return (await (await getResponse(path, signal)).json()) as T
}

async function downloadArtifact(params: DevArtifactDownloadRequest, signal?: AbortSignal): Promise<Blob> {
  const path = `/dev/${encodeURIComponent(params.run_id)}/artifacts/${encodeURIComponent(params.artifact_id)}`
  const query = params.evidence_packet_id
    ? `?${new URLSearchParams({ evidence_packet_id: params.evidence_packet_id }).toString()}`
    : ''
  return (await getResponse(path + query, signal)).blob()
}


/** POST /local/v1/<verb>, served only by the local gateway. Failures carry
 * the same JSON-RPC error envelope as the proxied API. */
async function local<T>(
  verb: string,
  params: unknown = {},
  signal?: AbortSignal,
  keepalive = false,
): Promise<T> {
  const token = bearer()
  const res = await fetch(`/local/v1/${verb}`, {
    method: 'POST',
    headers: {
      'content-type': 'application/json',
      ...(token ? { authorization: `Bearer ${token}` } : {}),
    },
    body: JSON.stringify(params),
    // Aborting cancels the gateway's request context, so leaving a step
    // stops a profile-wide walk instead of just no longer waiting for it.
    signal,
    keepalive,
    ...(verb.startsWith('connection.') && { redirect: 'error', cache: 'no-store' }),
  })
  if (!res.ok) throw await refusal(res, verb)
  return (await res.json()) as T
}

export async function connectionRequest<T>(method: string, params: object, options: ConnectionOptions): Promise<T> {
  try {
    const send = options.local ? local : call
    return await send<T>(method, params, options.signal, options.keepalive)
  } catch (error) {
    if (!(error instanceof ApiError)) throw connectionMessage(error)
    const code = error.code ?? error.status
    const detail = typeof error.data?.detail === 'string' ? error.data.detail : 'Request refused.'
    const action = typeof error.data?.action === 'string' ? error.data.action : undefined
    const diagnostic = typeof error.data?.diagnostic === 'string' ? error.data.diagnostic : undefined
    throw new ConnectionError(`Request failed. ${detail}`, code, action, diagnostic)
  }
}

export interface LocalForward {
  target: string
  port: number
  local_port: number
  scheme?: 'http' | 'https'
}

export interface LocalForwardStartResult extends LocalForward {
  state: 'active'
}

interface LocalForwardStopResult {
  target: string
  port: number
  state: 'stopped'
}

export interface LocalForwardStatusResult {
  forwards: Array<LocalForward & { conns: number }>
}

// Failures carry the JSON-RPC error object: {"error":{"code":-32001,...}}.
async function failure(
  res: Response,
): Promise<{ message: string; code?: number; data?: ApiErrorData }> {
  try {
    const body = (await res.json()) as {
      error?: { code?: unknown; message?: unknown; data?: ApiErrorData }
    }
    if (body.error) {
      return {
        message:
          typeof body.error.message === 'string'
            ? body.error.message
            : statusLine(res),
        ...(typeof body.error.code === 'number' ? { code: body.error.code } : {}),
        ...(body.error.data !== undefined ? { data: body.error.data } : {}),
      }
    }
  } catch {
    // Not every failure has a JSON body (a proxy 502, for instance).
  }
  return { message: statusLine(res) }
}

// HTTP/2 has no reason phrase, so statusText is empty there.
function statusLine(res: Response): string {
  return res.statusText ? `${res.status} ${res.statusText}` : String(res.status)
}

/** WebSocket URL for a gateway path, carrying the bearer token when set. */
function socketURL(path: string): string {
  const url = new URL(path, window.location.href)
  url.protocol = url.protocol === 'https:' ? 'wss:' : 'ws:'
  const token = bearer()
  if (token) url.searchParams.set('token', token)
  return url.toString()
}

/** Send params as the first JSON message; subsequent browser frames are binary. */
export function browserStreamURL(params: DevBrowserStreamRequest): string {
  return socketURL(`/ws/dev/browser/${encodeURIComponent(params.run_id)}`)
}

export function previewStreamURL(): string {
  return socketURL('/ws/dev/preview')
}


/** Cloudfield's Always allow, given with an answer: for this session and those under it, or for every session the caller launched and launches. */
export type Always = 'session' | 'member'

/** What `run.launch` takes. */
export interface RunLaunchParams {
  /** A linear.app issue URL; the server links the run to it. */
  linear_issue_url?: string
  /** The session's branch, used as given; absent lets the agent name it. */
  branch?: string
  from_branch?: string
  from_workspace?: boolean
  continue_branch?: boolean
  pull_request?: number
  pull_request_repository?: string
  workspace_id: string
  task?: string
  harness: string
  mode?: string
  model?: string
  effort?: string
  permission?: Permission
  /** Omitted to follow the server default or member setting. Older auto-allow servers accept it only in Enhanced mode. */
  permission_prompts?: 'ask' | 'allow'
  remember_permission_prompts?: boolean
  expected_permission_prompts?: 'ask' | 'allow' | 'auto'
  client?: 'dashboard'
  /** One of the caller's own logins, `default` or `lgn-…`; absent lets the server choose. */
  login?: string
  extra_workspace_ids?: string[]
  /** The run's own child-run setting; absent follows the owner's. */
  children?: 'on' | 'off'
  /** A joined machine, or `server` for the main one; absent lets the server pick. */
  machine_id?: string
  /** Overrides the server's run limits for this run. */
  limits?: RunLimits
  /** The same launch sent again under the same key is that launch, not a second. */
  idempotency_key?: string
}

/** What `dictation.stream` takes: one step of one dictation, `seq` 0 opening it. */
export interface DictationStreamParams {
  session: string
  seq: number
  /** Raw PCM 16-bit little-endian mono at 16 kHz, no header: the samples after those already sent. */
  audio_base64?: string
  /** More audio follows at once: the server stores this without decoding. */
  more?: boolean
  final?: boolean
  cancel?: boolean
  /** Read only with `seq` 0. */
  hints?: string[]
}

/** `committed` is the whole text that will not change any more; `tentative`, the text after it, can. */
export interface DictationStreamResult {
  committed: string
  tentative: string
}

export interface RunSubscription {
  account_member_id: string
  login: string
  label: string
  refusal?: string
}

const typingSource = randomID('composer')

export interface TypingSignalParams {
  source_id?: string
  text?: string
  idle?: boolean
  stopped?: boolean
}

export const api = {
  serverInfo: () => call<ServerInfo>('server.info'),
  serverEdge: () => call<ServerEdge>('server.edge'),
  serverEdgeClaimCode: () => call<ServerEdgeClaimCode>('server.edge.claimcode'),
  dictationTranscribe: (audioBase64: string, hints: string[], signal?: AbortSignal) =>
    call<{ text: string }>('dictation.transcribe', { audio_base64: audioBase64, hints }, signal),
  dictationStream: (params: DictationStreamParams) => call<DictationStreamResult>('dictation.stream', params),
  memberList: () => call<MemberList>('member.list'),
  /** `login` reads one of the caller's own logins; empty is the default login. */
  accountUsage: (params: { login?: string; refresh?: boolean } = {}) =>
    call<UsageResult>('account.usage', params),
  insightsGet: (params: InsightsParams) => call<InsightsResult>('insights.get', params),
  systemStats: (params: SystemStatsParams, signal?: AbortSignal) => call<SystemStatsResult>('system.stats', params, signal),
  resourceMap: (signal?: AbortSignal) => call<ResourceMapResult>('system.resource_map', {}, signal),
  memorySearch: (params: MemorySearchParams) => call<MemorySearchResult>('memory.search', params),
  memoryShow: (workspaceID: string, id: string) =>
    call<MemoryShowResult>('memory.show', { workspace_id: workspaceID, id }),
  /** The caller's brief, byte for byte as a new run of theirs gets it. */
  memoryBrief: (workspaceID: string) => call<MemoryBriefResult>('memory.brief', { workspace_id: workspaceID }),
  memoryAdd: (params: MemoryAddParams) => call<MemoryAddResult>('memory.add', params),
  /** Without a scope the note keeps its own, as `cloudfield memory pin` does. */
  memoryPin: (workspaceID: string, id: string, scope?: MemoryScope) =>
    call<MemoryPinResult>('memory.pin', { workspace_id: workspaceID, id, scope }),
  memoryUnpin: (workspaceID: string, id: string) =>
    call<MemoryPinResult>('memory.unpin', { workspace_id: workspaceID, id }),
  memoryRm: (workspaceID: string, id: string) => call<MemoryRmResult>('memory.rm', { workspace_id: workspaceID, id }),
  knowledgeRules: (workspaceID: string, state: KnowledgeState) =>
    call<KnowledgeListResult>('knowledge.list', { workspace_id: workspaceID, type: 'rule', state }),
  knowledgeWrite: (params: KnowledgeWriteParams) => call<KnowledgeItemResult>('knowledge.write', params),
  knowledgePropose: (params: KnowledgeWriteParams) => call<KnowledgeItemResult>('knowledge.propose', params),
  knowledgeShow: (workspaceID: string, id: string) => call<KnowledgeShowResult>('knowledge.show', { workspace_id: workspaceID, id }),
  knowledgeActivate: (workspaceID: string, id: string, version: number) =>
    call<KnowledgeItemResult>('knowledge.activate', { workspace_id: workspaceID, id, version }),
  knowledgeSupersede: (params: KnowledgeSupersedeParams) =>
    call<{ item: KnowledgeItemResult['item']; superseded: KnowledgeItemResult['item'] }>('knowledge.supersede', params),
  knowledgeInvalidate: (workspaceID: string, id: string, reason: string) =>
    call<KnowledgeItemResult>('knowledge.invalidate', { workspace_id: workspaceID, id, reason }),
  runList: (params: RunListParams = {}) => call<RunListResult>('run.list', params),
  runGet: (runID: string) =>
    call<{ run: Run }>('run.get', { run_id: runID }).then((r) => r.run),
  runWithPullRequests: (runID: string) =>
    call<{ run: Run; pull_requests?: RecordedPullRequest[] }>('run.get', { run_id: runID }),
  runLaunch: (params: RunLaunchParams) => call<{ run: Run }>('run.launch', params).then((r) => r.run),
  /** `runLaunch` on a server with the `launch-wait` feature: a launch it has
   * no room for is kept, and the answer is `waiting` instead of `run`.
   * `limits_asked` is set when the server lowered `limits` to its own. */
  runLaunchOrWait: (params: RunLaunchParams) =>
    call<{ run?: Run; waiting?: LaunchWaiting; limits?: RunLimits; limits_asked?: RunLimits }>('run.launch', { ...params, wait: true }),
  launchWaitingList: (id?: string, signal?: AbortSignal) =>
    call<{ waiting: LaunchWaiting[] }>('launch.waiting.list', id ? { id } : {}, signal).then((r) => r.waiting),
  launchWaitingCancel: (id: string) => call<LaunchWaiting>('launch.waiting.cancel', { id }),
  linearStatus: () => call<LinearStatus>('linear.status'),
  linearConnect: (apiKey: string) => call<LinearStatus>('linear.connect', { api_key: apiKey }),
  linearDisconnect: () => call<unknown>('linear.disconnect'),
  linearTeams: () => call<{ teams: LinearTeam[] }>('linear.teams').then((r) => r.teams),
  linearIssues: (params: { team?: string; query?: string } = {}) =>
    call<{ issues: LinearIssue[] }>('linear.issues', params).then((r) => r.issues),
  linearIssue: (identifier: string) => call<LinearIssue>('linear.issue', { identifier }),
  runKill: (runID: string) => call<unknown>('run.kill', { run_id: runID }),
  childSettings: (params: ChildSettingsParams = {}) => call<ChildSettings>('child.settings', params),
  launchDefaultsGet: () => call<LaunchDefaultsResult>('launch.defaults.get'),
  launchDefaultsSet: (params: LaunchDefaultsSetParams) => call<LaunchDefaultsResult>('launch.defaults.set', params),
  runChildren: (runID: string) => call<RunChildrenResult>('run.children', { run_id: runID }),
  runChildrenAllow: (runID: string, children: RunChildrenSetting) =>
    call<{ children: RunChildrenSetting }>('run.children.allow', { run_id: runID, children }),
  runCloseCheck: (runIDs: string[], outcome?: CloseOutcome) =>
    call<{ runs: RunCloseCheck[] }>('run.close_check', { run_ids: runIDs, ...(outcome ? { outcome } : {}) }).then((r) => r.runs),
  runHeld: (runID: string, signal?: AbortSignal) => call<RunHeld>('run.held', { run_id: runID }, signal),
  knowledgeDelivery: (runID: string, text = false) => call<KnowledgeDeliveryResult>('knowledge.delivery', { run_id: runID, ...(text ? { text } : {}) }),
  runWaitCancel: (runID: string, waitID: string) => call<{ wait: WaitCondition }>('run.wait.cancel', { run_id: runID, wait_id: waitID }),
  /** Without limits it reads them; an admin's limits change them. */
  workspaceChildLimits: (workspaceID: string, limits: Partial<ChildLimits> = {}) =>
    call<ChildLimits>('workspace.child_limits', { workspace_id: workspaceID, ...limits }),
  savedBranches: (runID: string, repo?: string) =>
    call<{ branches: SavedBranch[] }>('run.saved_branches', { run_id: runID, repo }).then((r) => r.branches),
  restoreBranch: (runID: string, saved: SavedBranch, name: string, repo?: string) =>
    call<SavedBranch>('run.restore_branch', { run_id: runID, repo, ...saved, name }),
  runGitStatus: (params: RunGitStatusParams) =>
    call<RunGitStatusResult>('run.git.status', params),
  runGitDiff: (params: RunGitDiffParams) =>
    call<RunGitDiffResult>('run.git.diff', params),
  runGitLog: (params: RunGitLogParams) =>
    call<RunGitLogResult>('run.git.log', params),
  runGitCommit: (params: RunGitCommitParams) =>
    call<RunGitCommitResult>('run.git.commit', params),
  runGitPush: (params: RunGitPushParams) =>
    call<RunGitPushResult>('run.git.push', params),
  runPRStatus: (params: RunPRStatusParams) =>
    call<RunPRStatusResult>('run.pr.status', params),
  runPRCreate: (params: RunPRCreateParams) =>
    call<RunPRCreateResult>('run.pr.create', params),
  runPRFeedback: (params: RunPRFeedbackParams) =>
    call<RunPRFeedbackResult>('run.pr.feedback', params),
  runPRMerge: (params: RunPRMergeParams) =>
    call<RunPRMergeResult>('run.pr.merge', params),
  workspaceImport: (params: WorkspaceImportParams) =>
    call<WorkspaceImportResult>('workspace.import', params),
  devTerminalList: (params: DevTerminalListParams) =>
    call<DevTerminalListResult>('dev.terminal.list', params),
  devTerminalStart: (params: DevTerminalStartParams) =>
    call<DevTerminalStartResult>('dev.terminal.start', params),
  devTerminalScreenshot: (params: DevTerminalScreenshotParams) =>
    call<DevTerminalScreenshotResult>('dev.terminal.screenshot', params),
  devTerminalInput: (params: DevTerminalInputParams) =>
    call<DevTerminalInputResult>('dev.terminal.input', params),
  devTerminalResize: (params: DevTerminalResizeParams) =>
    call<DevTerminalResizeResult>('dev.terminal.resize', params),
  devTerminalStop: (params: DevTerminalStopParams) =>
    call<DevTerminalStopResult>('dev.terminal.stop', params),
  devBrowserStatus: (params: DevBrowserStatusParams) =>
    call<DevBrowserStatusResult>('dev.browser.status', params),
  devBrowserOpen: (params: DevBrowserOpenParams) =>
    call<DevBrowserOpenResult>('dev.browser.open', params),
  devBrowserPages: (params: DevBrowserPagesParams) =>
    call<DevBrowserPagesResult>('dev.browser.pages', params),
  devBrowserNavigate: (params: DevBrowserNavigateParams) =>
    call<DevBrowserNavigateResult>('dev.browser.navigate', params),
  /** Reads the element under a point. It needs no control of the Browser.
   * A companion older than the server answers -32601 with the reason. */
  devBrowserInspect: (params: DevBrowserInspectParams) =>
    call<DevBrowserInspectResult>('dev.browser.inspect', params),
  devBrowserAction: (params: DevBrowserActionParams) =>
    call<DevBrowserActionResult>('dev.browser.action', params),
  devBrowserScreenshot: (params: DevBrowserScreenshotParams) =>
    call<DevBrowserScreenshotResult>('dev.browser.screenshot', params),
  devBrowserViewport: (params: DevBrowserViewportParams) =>
    call<DevBrowserViewportResult>('dev.browser.viewport', params),
  devBrowserConsole: (params: DevBrowserConsoleParams) =>
    call<DevBrowserConsoleResult>('dev.browser.console', params),
  devBrowserNetwork: (params: DevBrowserNetworkParams) =>
    call<DevBrowserNetworkResult>('dev.browser.network', params),
  devBrowserReset: (params: DevBrowserResetParams) =>
    call<DevBrowserResetResult>('dev.browser.reset', params),
  devBrowserClose: (params: DevBrowserCloseParams) =>
    call<DevBrowserCloseResult>('dev.browser.close', params),
  devControlStatus: (params: DevControlStatusParams) =>
    call<DevControlStatusResult>('dev.control.status', params),
  devControlAcquire: (params: DevControlAcquireParams) =>
    call<DevControlAcquireResult>('dev.control.acquire', params),
  // Sent as a tab closes too: a lease whose release is cancelled with the
  // page is held by nobody and keeps the agent out until someone takes over.
  devControlRelease: (params: DevControlReleaseParams) =>
    call<DevControlReleaseResult>('dev.control.release', params, undefined, true),
  devArtifactList: (params: DevArtifactListParams) =>
    call<DevArtifactListResult>('dev.artifact.list', params),
  devArtifactRetain: (params: DevArtifactRetainParams) =>
    call<DevArtifactRetainResult>('dev.artifact.retain', params),
  devPortList: (params: DevPortListParams) =>
    call<DevPortListResult>('dev.port.list', params),
  devArtifactDownload: (params: DevArtifactDownloadRequest, signal?: AbortSignal) =>
    downloadArtifact(params, signal),
  runDelete: (runID: string) => call<unknown>('run.delete', { run_id: runID }),
  runCleanupList: (signal?: AbortSignal) => call<RunCleanupList>('run.cleanup.list', {}, signal),
  runCleanupEstimate: (revision: string, selection: RunCleanupSelection) =>
    call<RunCleanupEstimate>('run.cleanup.estimate', { revision, ...selection }),
  runCleanupDelete: (review: string, ids: string[]) => call<Record<string, never>>('run.cleanup.delete', { review, ids }),
  runPause: (runID: string) => call<unknown>('run.pause', { run_id: runID }),
  /** Ends the wait of the session's Resume for a free awake session, and pauses nothing. */
  runStopWaiting: (runID: string) => call<unknown>('run.pause', { run_id: runID, stop_waiting: true }),
  /** On an ended session, a server with the `sandbox` feature reopens it in a new sandbox; `detach` resumes a subsession whose parent ended on its own, reporting to no parent. */
  runResume: (runID: string, params: { login?: string; detach?: boolean } = {}) =>
    call<unknown>('run.resume', { run_id: runID, ...params }),
  runWake: (runID: string) => call<unknown>('run.wake', { run_id: runID }),
  /** Opens the conversation of a session whose agent did not restore it: `retry` restores it again, `new` starts another in its place. */
  runConversation: (runID: string, action: 'retry' | 'new') => call<unknown>('run.conversation', { run_id: runID, action }),
  /** steer asks an enhanced run's agent to add the message to its running
   * turn; the lease makes delivery immediate instead of moderated. */
  runInject: (
    runID: string,
    message: string,
    idempotencyKey: string,
    opts?: { steer?: boolean; lease?: SessionLease; attachments?: string[]; mentions?: RoomMention[] },
  ) =>
    call<RoomPostResult>('run.inject', {
      run_id: runID,
      message,
      idempotency_key: idempotencyKey,
      ...(opts?.mentions?.length ? { mentions: opts.mentions } : {}),
      ...(opts?.attachments?.length ? { attachments: opts.attachments } : {}),
      ...(opts?.steer ? { steer: true } : {}),
      ...opts?.lease,
    }),
  /** Sends a person's pin notes on a retained capture to its session, as one message from them. */
  runCaptureFeedback: (params: { run_id: string; evidence_packet_id: string; artifact_id: string; pins: { x: number; y: number; note: string }[]; note?: string; idempotency_key: string }) =>
    call<RoomPostResult>('run.capture.feedback', params),
  /** Answers at once with the question pending; a `run.side_question` event says when the answer lands. */
  runSideAsk: (runID: string, question: string | { question: string; selection: string }, idempotencyKey: string, assistantContext?: 'acp' | 'tui') =>
    call<{ side_question: SideQuestion }>('run.side.ask', {
      run_id: runID, idempotency_key: idempotencyKey,
      ...(typeof question === 'string' ? { question } : question),
      use_assistant: assistantContext ? true : undefined,
      include_activity: assistantContext === 'acp' ? true : undefined,
    }).then((r) => r.side_question),
  /** The session's newest 100 side questions, oldest first. */
  runSideList: (runID: string) =>
    call<{ side_questions: SideQuestion[] }>('run.side.list', { run_id: runID }).then((r) => r.side_questions),
  roomImage: async (runID: string, messageID: string, index: number, signal?: AbortSignal): Promise<Blob> =>
    (await getResponse(`/run/${encodeURIComponent(runID)}/messages/${encodeURIComponent(messageID)}/attachments/${index}`, signal)).blob(),
  /** `always` goes only with a permission request's allow_once option, on a server with the auto-allow feature. */
  runInputAnswer: (runID: string, requestID: string, optionID: string, lease: SessionLease, values?: Record<string, unknown>, always?: Always) =>
    call<unknown>('run.input.answer', {
      run_id: runID,
      request_id: requestID,
      option_id: optionID,
      ...(values ? { values } : {}),
      ...(always ? { always, client: 'dashboard' } : {}),
      ...lease,
    }),
  /** `was` is the session's own choice as this client last read it; the server refuses a call that would replace anything else. */
  runAutoAllowSet: (runID: string, state: 'on' | 'off' | 'inherit', was: 'on' | 'off' | 'inherit') =>
    call<{ run: Run }>('run.auto_allow.set', { run_id: runID, state, was, client: 'dashboard' }).then((r) => r.run),
  /** `was` is the setting as this client last read it, refused like `runAutoAllowSet`'s. */
  permissionPromptsSet: (state: PermissionPrompts['state'], was: PermissionPrompts['state']) =>
    call<PermissionPrompts>('member.permission_prompts.set', { state, was, client: 'dashboard' }),
  allowForNow: (change?: { state: 'on'; was: string; hours: 1 | 8 | 24 } | { state: 'off'; was: string }) =>
    call<AllowForNowResult>('member.allow_for_now', change ? { ...change, client: 'dashboard', ...(change.state === 'on' && { confirm: true }) } : {}),
  serverAllowForNow: (denied: boolean, was: string) =>
    call<AllowForNowResult>('server.allow_for_now', { denied, was, confirm: true, client: 'dashboard' }),
  runInputRespond: (runID: string, requestID: string, optionID: string, values?: Record<string, unknown>, always?: Always) =>
    call<RunInputRespondResult>('run.input.respond', {
      run_id: runID,
      request_id: requestID,
      option_id: optionID,
      ...(values ? { values } : {}),
      ...(always ? { always, client: 'dashboard' } : {}),
    }),
  attentionList: (params: { defaulted_since?: string } = {}) => call<{ items: AttentionItem[]; optional?: AttentionItem[]; defaulted?: AttentionItem[]; mentions?: AttentionMention[]; read_at?: string }>('attention.list', params),
  /** `seen` binds the answer to the version on screen; a retry with the same key returns the first answer's result. */
  questionAnswer: (questionID: string, answer: { option_id: string; shown_checkout?: ShownCheckout } | { text: string }, seen?: { version: number; idempotency_key: string }) =>
    call<QuestionAnswerResult>('question.answer', { question_id: questionID, ...answer, ...seen }),
  questionDismiss: (questionID: string) => call<QuestionAnswerResult>('question.dismiss', { question_id: questionID }),
  /** Asks the session for new pictures of the version on screen; a retry under the same key returns the first result. */
  questionPicturesRequest: (questionID: string, version: number, idempotencyKey: string) =>
    call<{ state: 'requested' | 'already_requested' }>('question.pictures.request', { question_id: questionID, version, idempotency_key: idempotencyKey }),
  /** `before` is the `next` of the page before. */
  questionHistory: (params: { before?: string } = {}) => call<{ items: QuestionHistoryItem[]; next?: string }>('question.history', params),
  assistantStatus: () => call<AssistantStatus>('assistant.status', {}),
  assistantStart: (params: AssistantStartParams = {}) => call<AssistantStatus>('assistant.start', params),
  /** With askAgain, the prompt asks again for that ended daily card, which the server then marks once. */
  assistantPrompt: (text: string, idempotencyKey: string, viewContext?: ViewContext, door?: 'phone' | 'desktop', signal?: AbortSignal, askAgain?: string) =>
    call<unknown>('assistant.prompt', {
      text, idempotency_key: idempotencyKey, ...(viewContext ? { view_context: viewContext } : {}), ...(door ? { door } : {}), ...(askAgain ? { ask_again: askAgain } : {}),
    }, signal),
  assistantQueueRemove: (entryID: string) => call<unknown>('assistant.queue.remove', { entry_id: entryID }),
  /** Replaces the member's latest view context. */
  assistantView: (viewContext: ViewContext) => call<unknown>('assistant.view', { view_context: viewContext }),
  assistantCancel: (signal?: AbortSignal) => call<unknown>('assistant.cancel', {}, signal),
  assistantAnswer: (requestID: string, optionID: string, values?: Record<string, unknown>) =>
    call<unknown>('assistant.answer', { request_id: requestID, option_id: optionID, ...(values ? { values } : {}) }),
  assistantConfirm: (confirmationID: string, approve: boolean, dailyDigest?: string) =>
    call<unknown>('assistant.confirm', { confirmation_id: confirmationID, approve, ...(dailyDigest ? { daily_digest: dailyDigest } : {}) }),
  dailyDriveStop: (cardID: string) => call<{ stopped: boolean }>('daily.drive.stop', { card_id: cardID }),
  assistantApproveAlways: (confirmationID: string) =>
    call<{ rule?: AssistantRule }>('assistant.confirm', { confirmation_id: confirmationID, approve: true, always: true }),
  assistantRules: () => call<{ rules: AssistantRule[] }>('assistant.rules', {}).then((r) => r.rules),
  assistantRuleRevoke: (id: string) => call<unknown>('assistant.rules.revoke', { id }),

  assistantMemoryRules: (params: MemberRulesListParams = {}) => call<MemberRulesList>('assistant.memory.rules.list', params),
  assistantMemoryRule: (params: MemberRuleReadParams) => call<MemberRuleRead>('assistant.memory.rules.read', params),
  assistantMemoryRuleAdd: (params: MemberRuleAddParams) => call<MemberRuleResult>('assistant.memory.rules.add', params),
  assistantMemoryRuleEdit: (params: MemberRuleEditParams) => call<MemberRuleResult>('assistant.memory.rules.edit', params),
  assistantMemoryRuleState: (params: MemberRuleStateParams) => call<MemberRuleResult>('assistant.memory.rules.set_state', params),
  assistantMemoryRuleUndo: (id: string) => call<MemberRuleUndoResult>('assistant.memory.rules.undo', { id }),
  assistantMemoryRuleRemove: (id: string) => call<MemberRuleResult>('assistant.memory.rules.remove', { id }),
  assistantMemoryRuleLiftHold: (id: string) => call<MemberRuleResult>('assistant.memory.rules.lift_hold', { id }),
  assistantMemoryRuleDismiss: (requestID: string) => call<unknown>('assistant.memory.rules.dismiss', { request_id: requestID }),
  assistantMemoryRuleRequest: (requestID: string) => call<RuleRequest>('assistant.memory.rules.request', { request_id: requestID }),

  assistantItem: (seq: number) => call<{ item: SessionItem }>('assistant.item', { seq, kinds: drawKinds }).then((r) => r.item),
  /** With `unreadableOnly`, resets only a conversation the server cannot read; `kept` says it reset nothing. */
  assistantReset: (unreadableOnly = false) =>
    call<AssistantStatus & { kept?: boolean }>('assistant.reset', unreadableOnly ? { unreadable_only: true } : {}),
  /** Lifts the hold when `digest` is the list's; `resumed` is false when nothing was held. */
  assistantResume: (digest: string) => call<{ resumed: boolean }>('assistant.resume', { digest }),
  assistantSettings: (params: AssistantSettingsParams = {}) => call<AssistantSettings>('assistant.settings', params),
  assistantAccount: (agent: string) => call<AssistantAccount>('assistant.account', { agent }),
  assistantHistory: (beforeSeq?: number, limit?: number) =>
    call<SessionHistory>('assistant.history', { before_seq: beforeSeq, limit, kinds: drawKinds }),
  /** The turn's interrupt for a caller with no session stream, refused while another member holds control. */
  runInterrupt: (runID: string) => call<unknown>('run.interrupt', { run_id: runID }),
  runACPCancel: (runID: string, lease: SessionLease) =>
    call<unknown>('run.acp.cancel', { run_id: runID, ...lease }),
  runACPSetOption: (runID: string, optionID: string, value: string | boolean, lease: SessionLease) =>
    call<unknown>('run.acp.set_option', { run_id: runID, option_id: optionID, value, ...lease }),
  runACPHistory: (runID: string, beforeSeq?: number, limit?: number) =>
    call<SessionHistory>('run.acp.history', {
      run_id: runID,
      before_seq: beforeSeq,
      limit,
    }),
  runACPItem: (runID: string, seq: number) =>
    call<{ item: SessionItem }>('run.acp.item', { run_id: runID, seq }).then((r) => r.item),
  runSubscriptionList: (runID: string) =>
    call<{ subscriptions: RunSubscription[] }>('run.subscription.list', { run_id: runID }).then((r) => r.subscriptions),
  runSubscriptionSwitch: (runID: string, { account_member_id, login }: RunSubscription, lease?: SessionLease) =>
    call<{ run: Run }>('run.subscription.switch', { run_id: runID, account_member_id, login, ...lease }).then((r) => r.run),
  runModeSwitch: (runID: string, mode: 'tui' | 'acp', lease?: SessionLease) =>
    call<{ run: Run }>('run.mode.switch', { run_id: runID, mode, ...lease }).then((r) => r.run),
  runHarnessSwitch: (runID: string, harness: string, carryContext: boolean, lease?: SessionLease) =>
    call<{ run: Run }>('run.harness.switch', { run_id: runID, harness, carry_context: carryContext, ...lease }).then((r) => r.run),
  /** Takes the agent's conversation back to before the message of item `seq`, or with `undo` takes back the unwind of that item. */
  runUnwind: (runID: string, seq: number, how: { undo?: true; restore_files?: true }, lease?: SessionLease) =>
    call<{ run: Run }>('run.unwind', { run_id: runID, seq, ...how, ...lease }).then((r) => r.run),
  runClose: (runID: string, outcome: 'merged' | 'abandoned') =>
    call<{ run: Run }>('run.close', { run_id: runID, outcome }).then((r) => r.run),
  runReview: (runID: string, action: 'complete' | 'later' | 'not-yet') =>
    call<{ run: Run }>('run.review', { run_id: runID, action }).then((r) => r.run),
  /** Without `close` it checks the caller's sessions in Finished: review; with it, closes those, each checked again first. */
  runReviewFinished: (params: { workspace_id?: string; close?: ReviewFinishedClose[] }) =>
    call<RunReviewFinishedResult>('run.review_finished', params),
  runHandoff: (runID: string, toMemberID: string) =>
    call<unknown>('run.handoff', { run_id: runID, to_member_id: toMemberID }),
  runRoomList: (params: {
    workspace_id: string
    run_id: string
    before?: string
    limit?: number
  }) => call<RoomMessageListResult>('run.room.list', params),
  coordMessagesList: (params: {
    workspace_id: string
    run_id?: string
    correlation_id?: string
    before?: string
    limit?: number
    report_bodies?: boolean
  }) => call<CoordMessagesListResult>('coord.messages.list', params),
  runRoomStatus: (params: { workspace_id: string; run_id: string }, signal?: AbortSignal) =>
    call<RoomStatusResult>('run.room.status', params, signal),
  runRoomPost: (params: {
    workspace_id: string
    run_id: string
    kind: RoomMessageKind
    body: string
    mentions?: RoomMention[]
    attachments?: string[]
    anchor?: RoomMessageAnchor
    correlation_id?: string
    idempotency_key: string
    control_session_id?: string
    control_generation?: number
  }) => call<RoomPostResult>('run.room.post', params),
  runRoomDecide: (params: {
    message_id: string
    /** `deliver` sends a message queued behind the running turn into it. */
    decision: 'approve' | 'deny' | 'deliver'
    control_session_id: string
    control_generation: number
  }) => call<RoomDecideResult>('run.room.decide', params),
  runRoomResolve: (params: { message_id: string; outcome: RoomResolution }) =>
    call<RoomResolveResult>('run.room.resolve', params),
  /** Withdraws the caller's own message while it waits for the agent with a cause, so it can be changed and sent again. */
  runRoomTakeBack: (messageID: string) =>
    call<{ message: RoomMessage }>('run.room.take_back', { message_id: messageID }).then((r) => r.message),
  /** The members a message of the caller's in this session may mention. */
  runRoomMentionable: (params: { workspace_id: string; run_id: string }) =>
    call<{ member_ids: string[] }>('run.room.mentionable', params),
  /** Marks the caller's own mentions in these messages seen, at most 100 messages a call. */
  runRoomMentionSeen: (params: { message_ids: string[] }) => call<unknown>('run.room.mention_seen', params),
  runEvidenceList: (params: {
    workspace_id: string
    run_id: string
    before?: string
    limit?: number
  }) => call<EvidencePacketListResult>('run.evidence.list', params),
  runEvidenceGet: (params: { workspace_id: string; packet_id: string }) =>
    call<EvidenceGetResult>('run.evidence.get', params),
  runEvidencePatch: (params: {
    workspace_id: string
    packet_id: string
    max_bytes?: number
  }) => call<EvidencePatchResult>('run.evidence.patch', params),
  runEvidenceTranscript: (params: {
    workspace_id: string
    packet_id: string
    max_bytes?: number
  }) => call<EvidenceTranscriptResult>('run.evidence.transcript', params),
  presenceRoster: () =>
    call<{ members: PresenceEntry[] }>('presence.roster').then((r) => r.members),
  presenceHeartbeat: (workspaceID: string) =>
    call<{ ttl_seconds: number }>('presence.heartbeat', {
      workspace_id: workspaceID,
    }).then((r) => r.ttl_seconds),
  presenceTyping: (runID: string, signal: TypingSignalParams) =>
    call<Record<string, never>>('presence.typing', { run_id: runID, source_id: typingSource, ...signal }).then(() => undefined),
  budgetGet: (workspaceID: string) =>
    call<BudgetReport>('budget.get', { workspace_id: workspaceID }),
  templateList: (workspaceID: string) =>
    call<{ templates: Template[] }>('template.list', {
      workspace_id: workspaceID,
    }).then((r) => r.templates),
  templateLaunch: (workspaceID: string, name: string, params?: Record<string, string>) =>
    call<TemplateLaunch>('template.launch', { workspace_id: workspaceID, name, ...(params ? { params } : {}) }),
  workspaceTimeline: (query: TimelineQuery) =>
    call<TimelinePage>('workspace.timeline', query),
  runOverlaps: () =>
    call<{ overlaps: Overlap[] }>('run.overlaps').then((r) => r.overlaps),
  /** Every file two sessions share; `run.overlaps` names only the first few. */
  runOverlapFiles: (runID: string, peerRunID: string) =>
    call<{ overlaps: Overlap[] }>('run.overlaps', { run_id: runID, peer_run_id: peerRunID }).then((r) => r.overlaps[0]?.with[0]?.files ?? []),
  /** Whether the server can replace its own binaries, and what update is
   * in flight. Any member may read it; only an admin may call server.update. */
  serverUpdateStatus: (refresh?: boolean) =>
    call<ServerUpdateStatus>('server.update_status', refresh ? { refresh } : {}),
  /** Super admin: with `dryRun`, what moving to `channel` would do, saving nothing. */
  serverReleaseChannelSet: (channel: ReleaseChannel, dryRun = false) =>
    call<ServerReleaseChannelSet>('server.release_channel_set', { channel, ...(dryRun ? { dry_run: true } : {}) }),
  /** Super admin: when the server applies a release by itself. */
  serverAutoUpdateSet: (autoUpdate: AutoUpdate) =>
    call<ServerAutoUpdateSet>('server.auto_update_set', { auto_update: autoUpdate }),
  /** Asks the server to update itself to the latest release now, at the
   * next idle moment, or to cancel the pending one. */
  serverUpdate: (when: ServerUpdateWhen) =>
    call<ServerUpdateResult>('server.update', { when }),
  /** What the server measures before it starts or wakes a session, its
   * session VMs and what it did for want of memory or disk. */
  serverCapacity: (signal?: AbortSignal) => call<ServerCapacity>('server.capacity', undefined, signal),
  /** Every host not removed. A super admin also gets each host's allowed workspaces. */
  hostList: (signal?: AbortSignal) => call<HostList>('host.list', undefined, signal),
  /** Super admin: a host's name, mode or session cap. */
  hostSet: (hostID: string, change: { name?: string; mode?: Exclude<HostMode, 'joined'>; session_cap?: number }) =>
    call<Host>('host.set', { host_id: hostID, ...change }),
  /** Super admin: a code a new machine joins with, replacing any earlier one. */
  hostJoinCode: (address?: string) => call<HostJoinCode>('host.join_code', address ? { address } : {}),
  /** Super admin: saves the host's sessions, revokes its key and closes its connections. `force` also drops what could not be saved. */
  hostRemove: (hostID: string, force = false, poweredOff = false) =>
    call<unknown>('host.remove', { host_id: hostID, ...(force && { force }), ...(poweredOff && { powered_off: true }) }),
  /** Starts a session whose machine was removed again on the main machine, from its last save. */
  runStartElsewhere: (runID: string) => call<{ run: Run }>('run.start_elsewhere', { run_id: runID }).then((r) => r.run),
  /** Super admin: lets a host run one workspace's sessions, or stops that. */
  hostWorkspaceSet: (hostID: string, workspaceID: string, allowed: boolean) =>
    call<unknown>('host.workspace.set', { host_id: hostID, workspace_id: workspaceID, allowed }),
  /** Lets a host serve the caller's own home, or stops that. */
  hostMemberSet: (hostID: string, allowed: boolean) =>
    call<unknown>('host.member.set', { host_id: hostID, allowed }),
  /** Reads the server-wide run limits; with a field set, an admin changes
   * them. Zero clears a field. */
  serverRunLimits: (params: { cpus?: number; memory_bytes?: number; pids?: number } = {}) =>
    call<ServerRunLimits>('server.run_limits', params),
  /** Super admin only. Reads max_live_sessions_per_member, or sets it; 0 is no limit. */
  serverLiveSessionLimit: (params: { max_live_sessions_per_member?: number } = {}) =>
    call<ServerLiveSessionLimit>('server.live_session_limit', params),
  /** Super admin only. Reads the settings for sessions awake at once, or replaces them. */
  serverAwakeSettings: (settings?: AwakeSettings) =>
    call<ServerAwakeSettings>('server.awake_settings', settings ? { settings } : {}),
  /** The sessions awake now, for a member whose start waits for one. */
  serverAwake: (signal?: AbortSignal) => call<ServerAwake>('server.awake', {}, signal),
  /** Admin only. Whether runs can run Docker inside their containers. */
  sysboxStatus: () => call<SysboxStatus>('server.sysbox.status'),
  /** Admin only. Starts the install in the background; poll sysboxStatus. */
  sysboxInstall: () =>
    call<SysboxStatus>('server.sysbox.install'),
  memberRemove: (memberID: string) =>
    call<unknown>('member.remove', { member_id: memberID }),
  memberColor: (color: string) =>
    call<{ member: Member }>('member.color', { color }).then((r) => r.member),
  /** A server with `automatic-color` draws the caller's colour again. */
  memberColorAutomatic: () =>
    call<{ member: Member }>('member.color', { automatic: true }).then((r) => r.member),
  /** A server with `member-pictures` asks GitHub for the caller's picture now; GitHub's failure is the error. */
  memberPictureRefresh: () =>
    call<{ member: Member }>('member.picture.refresh', {}).then((r) => r.member),
  memberPicture: (memberID: string) =>
    getResponse(`/member/${encodeURIComponent(memberID)}/picture`).then((r) => r.blob()),
  workspaceIcon: (workspaceID: string) =>
    getResponse(`/workspace/${encodeURIComponent(workspaceID)}/icon`).then((r) => r.blob()),
  memberRename: (displayName: string) =>
    call<{ member: Member }>('member.rename', { display_name: displayName }).then((r) => r.member),
  /** An empty name or email clears that half back to the fallback. */
  memberGit: (name: string, email: string) =>
    call<{ member: Member }>('member.git', { name, email }).then((r) => r.member),
  /** Sets another member's role; admin only, and never the last admin. */
  memberRole: (memberID: string, role: Member['role']) =>
    call<{ member: Member }>('member.role', { member_id: memberID, role }).then(
      (r) => r.member,
    ),
  memberDeviceList: () =>
    call<{ devices: Device[] }>('member.device.list').then((r) => r.devices),
  memberDeviceRevoke: (deviceID: string) => call<MemberDeviceResult>('member.device.revoke', { device_id: deviceID }),
  memberIdentityList: (memberID: string) => call<MemberIdentities>('member.identity.list', { member_id: memberID }),
  /** Names an account the caller links to their own member; the link is shown only here. */
  memberIdentityLink: (params: { login?: string; email?: string }) =>
    call<InvitationResult>('member.identity.link', params),
  memberMergeStart: () => call<MergeCode>('member.merge.start'),
  memberMergePreview: (code: string) => call<MergePlan>('member.merge.preview', { code }),
  memberMergePropose: (params: { code: string; keep_settings_of: string; plan_digest: string; discard_ack: true; keep_admin?: boolean }) =>
    call<MergeProposal>('member.merge.propose', params),
  memberMergePending: () =>
    call<{ proposals: MergeProposal[] }>('member.merge.pending').then((r) => r.proposals),
  memberMergeAccept: (params: { proposal_id: string; plan_digest: string; keep_admin?: boolean }) =>
    call<{ merge: MemberMerge; member: Member }>('member.merge.accept', params),
  /** Without a proposal, drops every open code and proposal of the caller. */
  memberMergeCancel: (proposalID?: string) =>
    call<{ cancelled: number }>('member.merge.cancel', { proposal_id: proposalID }),
  memberMergeList: () =>
    call<{ merges: MemberMerge[] }>('member.merge.list').then((r) => r.merges),
  memberInvitationList: () =>
    call<{ invitations: Invitation[] }>('member.invitation.list').then((r) => r.invitations),
  memberInvitationCreate: (params: {
    login?: string
    email?: string
    role: Member['role']
    workspace_ids?: string[]
  }) =>
    call<InvitationResult>('member.invitation.create', params),
  memberInvitationRevoke: (invitationID: string) =>
    call<unknown>('member.invitation.revoke', { invitation_id: invitationID }),
  workspaceAdd: (params: {
    name: string
    base_branch?: string
    environment?: unknown
  }) =>
    call<{ workspace: Workspace }>('workspace.add', params).then(
      (r) => r.workspace,
    ),
  workspaceOrigin: (workspaceID: string, origin: string) =>
    call<{ workspace: Workspace }>('workspace.origin', { workspace_id: workspaceID, origin }).then((r) => r.workspace),
  workspaceBranches: (workspaceID: string, query?: string, page?: number) =>
    call<WorkspaceBranches>('workspace.branches', { workspace_id: workspaceID, query, page }),
  workspaceListFull: () =>
    call<{ workspaces: Workspace[] }>('workspace.list').then(
      (r) => r.workspaces,
    ),
  workspaceAccessList: (workspaceID: string) =>
    call<WorkspaceAccess>('workspace.access.list', { workspace_id: workspaceID }),
  workspaceAccessGrant: (workspaceID: string, memberIDs: string[]) =>
    call<unknown>('workspace.access.grant', { workspace_id: workspaceID, member_ids: memberIDs }),
  workspaceAccessRevoke: (workspaceID: string, memberID: string) =>
    call<unknown>('workspace.access.revoke', { workspace_id: workspaceID, member_id: memberID }),
  workspaceOwnerSet: (workspaceID: string, memberID: string) =>
    call<unknown>('workspace.owner.set', { workspace_id: workspaceID, member_id: memberID }),
  workspaceDelete: (workspaceID: string) =>
    call<{ ok: true }>('workspace.delete', { workspace_id: workspaceID }),
  workspaceSettings: (params: { workspace_id: string; steer_others?: string; questions?: boolean; branch_prefix?: string }) =>
    call<{ workspace: Workspace }>('workspace.settings', {
      workspace_id: params.workspace_id,
      ...(params.steer_others === undefined ? {} : { steer_others: params.steer_others }),
      ...(params.questions === undefined ? {} : { questions: params.questions }),
      ...(params.branch_prefix === undefined ? {} : { branch_prefix: params.branch_prefix }),
    }).then((r) => r.workspace),
  workspaceEnvironment: (workspaceID: string) =>
    call<WorkspaceEnvironment>('workspace.environment.get', { workspace_id: workspaceID }),
  // Everything not named is kept; `setup_script` absent leaves the script alone.
  workspaceEnvironmentSet: (params: {
    workspace_id: string
    setup_script?: string
    set?: WorkspaceVariable[]
    unset?: string[]
    egress?: boolean
    egress_allow?: string[]
    egress_deny?: string[]
  }) => call<WorkspaceEnvironment>('workspace.environment.set', params),
  workspaceMirrorStatus: (workspaceID: string) =>
    call<WorkspaceMirrorResult>('workspace.mirror.status', {
      workspace_id: workspaceID,
    }),
  workspaceMirrorConfigure: (params: {
    workspace_id: string
    source_url: string
    branch: string
    auth: WorkspaceMirrorAuth
    known_hosts?: string
    github_account_id?: number
  }) => call<WorkspaceMirrorResult>('workspace.mirror.configure', params),
  workspaceMirrorRefresh: (workspaceID: string) =>
    call<WorkspaceMirrorResult>('workspace.mirror.refresh', {
      workspace_id: workspaceID,
    }),
  workspaceMirrorWarm: (workspaceID: string) =>
    call<Record<string, never>>('workspace.mirror.warm', {
      workspace_id: workspaceID,
    }),
  workspaceMirrorAdopt: (workspaceID: string, generation: number, expectedCommit: string) =>
    call<WorkspaceMirrorResult>('workspace.mirror.adopt', {
      workspace_id: workspaceID,
      generation,
      expected_commit: expectedCommit,
    }),
  workspaceMirrorDisable: (workspaceID: string) =>
    call<WorkspaceMirrorResult>('workspace.mirror.disable', {
      workspace_id: workspaceID,
    }),
  // Budgets: the server clears a budget on a limit of zero or less, so
  // `clear` is spelled here rather than by every caller.
  budgetSet: (params: {
    workspace_id: string
    limit_usd?: number
    warn_usd?: number
    clear?: boolean
  }) =>
    call<BudgetReport>('budget.set', {
      workspace_id: params.workspace_id,
      limit_usd: params.clear ? 0 : (params.limit_usd ?? 0),
      warn_usd: params.warn_usd,
    }),
  templateSave: (params: {
    workspace_id: string
    name: string
    task: string
    harness: string
    mode?: string
    model?: string
    effort?: string
    permission?: Permission
    params?: Record<string, string>
    budget_usd?: number
  }) =>
    call<{ template: Template }>('template.save', params).then(
      (r) => r.template,
    ),
  templateDelete: (workspaceID: string, name: string) =>
    call<unknown>('template.delete', { workspace_id: workspaceID, name }),
  scheduleList: (workspaceID: string) =>
    call<{ schedules: Schedule[] }>('schedule.list', {
      workspace_id: workspaceID,
    }).then((r) => r.schedules),
  scheduleSave: (params: {
    workspace_id: string
    template: string
    cron: string
  }) =>
    call<{ schedule: Schedule }>('schedule.save', params).then(
      (r) => r.schedule,
    ),
  triggerList: (workspaceID: string) =>
    call<{ triggers: Trigger[]; unavailable?: string }>('trigger.list', { workspace_id: workspaceID }),
  triggerSave: (params: { workspace_id: string; template: string; provider: TriggerProvider; hourly_limit?: number; secret?: string; new_key?: boolean; take_over?: boolean }) =>
    call<{ trigger: Trigger; key?: string }>('trigger.save', params),
  triggerDelete: (workspaceID: string, id: string) =>
    call<unknown>('trigger.delete', { workspace_id: workspaceID, id }),
  triggerRequests: (workspaceID: string, template: string) =>
    call<{ requests: TriggerRequest[] }>('trigger.requests', { workspace_id: workspaceID, template }).then((r) => r.requests),
  scheduleDelete: (workspaceID: string, template: string) =>
    call<unknown>('schedule.delete', { workspace_id: workspaceID, template }),
  agentList: () => call<{ agents: AgentInfo[] }>('agent.list', {}).then((r) => r.agents),
  agentLoginList: (agent: string) =>
    call<AgentLoginListResult>('agent.login.list', { agent }).then((r) => r.logins),
  /** The logins with the running sign-in, and with `workspaceID` what pays there instead of them. */
  agentLoginState: (agent: string, workspaceID?: string) => call<AgentLoginListResult>('agent.login.list', { agent, ...(workspaceID && { workspace_id: workspaceID }) }),
  /**
   * Reserves the sign-in that agentLoginSocket then runs.
   * `replace` signs an added login in again, swapped in under its id once the sign-in ends.
   */
  agentLoginAdd: (agent: string, name: string, options: { replace?: string; console?: boolean } = {}) =>
    call<{ login_id: string }>('agent.login.add', { agent, ...(name && { name }), ...options }),
  /** Waits for the sign-in to end: the new login, or the reason it was not added. */
  agentLoginResult: (agent: string, loginID: string, signal?: AbortSignal) => call<AgentLogin>('agent.login.result', { agent, login_id: loginID }, signal),
  /** Ends the sign-in and waits until what it made is removed. */
  agentLoginCancel: (agent: string, loginID: string) => call<unknown>('agent.login.cancel', { agent, login_id: loginID }),
  /** Refuses, in the server's words, while sessions use the default login; an older server answers method not found. */
  agentLoginCheck: (agent: string) => call<unknown>('agent.login.check', { agent }),
  agentLoginApiKey: (apiKey: string, replace: boolean, gatewayLink?: string) =>
    call<unknown>('agent.login.api_key', { agent: 'codex', api_key: apiKey, gateway_link: gatewayLink, ...(replace ? { replace: true } : {}) }),
  codexNamedKey: (apiKey: string, target: { name: string } | { login_id: string }, gatewayLink?: string) => {
    const adding = 'name' in target
    if (adding ? !target.name || target.name === 'default' : !target.login_id?.startsWith('lgn-')) {
      throw new Error('Choose a named Codex login.')
    }
    return call<AgentLogin>('agent.login.api_key', {
      agent: 'codex', api_key: apiKey, gateway_link: gatewayLink,
      ...(adding ? { name: target.name } : { login_id: target.login_id, replace: true }),
    })
  },
  agentLoginRename: (agent: string, loginID: string, name: string) => call<unknown>('agent.login.rename', { agent, login_id: loginID, name }),
  agentLoginRemove: (agent: string, loginID: string) => call<unknown>('agent.login.remove', { agent, login_id: loginID }),
  /** Names every login once, `default` included, first to last. */
  agentLoginOrder: (agent: string, loginIDs: string[]) => call<unknown>('agent.login.order', { agent, login_ids: loginIDs }),
  agentLoginAutomatic: (agent: string, loginID: string, automatic: boolean) =>
    call<unknown>('agent.login.automatic', { agent, login_id: loginID, automatic }),
  agentLoginUseAtLimit: (loginID: string, useAtLimit: boolean) =>
    call<unknown>('agent.login.use_at_limit', { agent: 'claude', login_id: loginID, use_at_limit: useAtLimit }),
  agentModels: (name: string, refresh?: boolean) =>
    call<AgentModelsResult>('agent.models', {
      name,
      ...(refresh ? { refresh } : {}),
    }),
  agentRegister: (definition: AgentDefinition) =>
    call<unknown>('agent.register', { definition }),
  agentInstall: (name: string, enhanced: boolean) =>
    call<AgentInstallResult>('agent.install', { name, ...(enhanced ? { enhanced } : {}) }),
  agentInstallOutput: (offset: number, startedAt?: string) => call<AgentInstallOutput>('agent.install.output', { offset, ...(startedAt ? { started_at: startedAt } : {}) }),
  agentRemove: (name: string) => call<AgentRemoveResult>('agent.remove', { name }),
  /** Changes the mark of the session's tree; `expectedVersion` is the version shown, 0 for none. */
  carrySet: (runID: string, state: CarryMark, expectedVersion: number) =>
    call<RunCarry>('assistant.carry.set', { run_id: runID, state, expected_version: expectedVersion }),
  carryAdopt: (runIDs: string[]) => call<RunCarry[]>('assistant.carry.adopt', { run_ids: runIDs }),
  /** Lets a carried session's tree merge its own pull requests. */
  /** `version` is the version of the tree's mark the page shows: another one is refused as a conflict. */
  carryLift: (runID: string, version: number) => call<Record<string, never>>('carry.lift', { run_id: runID, expected_version: version }),
  carryLiftUndo: (runID: string, version: number) => call<Record<string, never>>('carry.lift.undo', { run_id: runID, expected_version: version }),
  runProtect: (runID: string, protect: boolean) =>
    call<unknown>('run.protect', { run_id: runID, protected: protect }),
  runArchive: (runID: string, archived: boolean) =>
    call<{ run: Run }>('run.archive', { run_id: runID, archived }).then((r) => r.run),
  /** A server without the `sandbox` feature reopens an ended session in the sandbox it keeps. */
  runRelaunch: (runID: string) =>
    call<{ run: Run }>('run.relaunch', { run_id: runID }).then((r) => r.run),
  /** Publishes an ended session's unpublished branches again now; answers those still unpublished. */
  runRepublish: (runID: string) =>
    call<{ publish_refusals: PublishRefusal[] }>('run.republish', { run_id: runID }).then((r) => r.publish_refusals),
  /** Deletes the checkouts the server keeps for a session with no sandbox, and the unpublished work in them. */
  runDiscard: (runID: string) => call<Record<string, never>>('run.discard', { run_id: runID }),
  /** What the server keeps parked for a session; it answers the session's own member only. */
  runParks: (runID: string, signal?: AbortSignal) => call<RunParks>('run.parks', { run_id: runID }, signal),
  /** Deletes a session's parked checkouts when `parked` is exactly what the server holds for it now. */
  runParksDiscard: (runID: string, parked: Pick<ParkedCheckout, 'checkout' | 'manifest'>[]) =>
    call<Record<string, never>>('run.parks.discard', { run_id: runID, parked: parked.map(({ checkout, manifest }) => ({ checkout, manifest })) }),
  /** Runs again now a release whose park did not finish. */
  runParksRetry: (runID: string) => call<Record<string, never>>('run.parks.retry', { run_id: runID }),
  /** Saves an open session's work to its branch and removes its sandbox; the session stays open. */
  runRelease: (runID: string) => call<Record<string, never>>('run.release', { run_id: runID }),
  runSeen: (runID: string) =>
    call<{ run: Run }>('run.seen', { run_id: runID }).then((r) => r.run),
  /** The server's push key, and whether the browser behind `endpoint` is subscribed. */
  pushStatus: (endpoint?: string) =>
    call<{ public_key: string; subscribed: boolean }>('push.status', endpoint ? { endpoint } : {}),
  pushSubscribe: (subscription: PushSubscriptionJSON) => call<unknown>('push.subscribe', subscription),
  pushUnsubscribe: (endpoint: string) => call<unknown>('push.unsubscribe', { endpoint }),
  pushTest: (endpoint: string) => call<unknown>('push.test', { endpoint }),
  pushActive: () => call<unknown>('push.active'),
  connectorCode: () => call<ConnectorCode>('connector.code'),
  connectorList: () => call<ConnectorList>('connector.list'),
  connectorRevoke: (connectorID: string) => call<{ connector: Connector }>('connector.revoke', { connector_id: connectorID }),
  connectorDismiss: (id: string) => call<Record<string, never>>('connector.revoke', { connector_id: id, dismiss: true }),
  slackStatus: () => call<SlackStatusResult>('slack.status'),
  slackLink: () => call<SlackLinkResult>('slack.link'),
  slackUnlink: () => call<SlackUnlinkResult>('slack.unlink'),
  watchCreate: (params: WatchCreateParams) => call<WatchResult>('watch.create', params),
  preferenceList: (params: PreferenceListParams = {}) => call<PreferenceListResult>('preference.list', params),
  preferenceAdd: (params: PreferenceAddParams) => call<PreferenceResult>('preference.add', params),
  preferenceUpdate: (params: PreferenceUpdateParams) => call<PreferenceResult>('preference.update', params),
  preferenceDelete: (id: string, expect: PreferenceExpect = {}) => call<PreferenceDeleteResult>('preference.delete', { id, ...expect }),
  ...memoryMethods(call),
  memberExport: (params: MemberExportParams) => call<MemberExportResult>('member.export', params),
  memberImport: (params: MemberImportParams) => call<MemberImportResult>('member.import', params),
  memberSignInsExport: (params: MemberSignInsExportParams) => call<MemberSignInsExportResult>('member.signins.export', params),
  memberSignInsImport: (params: MemberSignInsImportParams, signal?: AbortSignal) => call<MemberSignInsImportResult>('member.signins.import', params, signal),
  auditList: (params: AuditListParams) => call<AuditListResult>('audit.list', params),
  watchList: (params: WatchListParams = {}) => call<{ watches: Watch[] }>('watch.list', params).then((r) => r.watches),
  watchGet: (watchID: string) => call<WatchGetResult>('watch.get', { watch_id: watchID }),
  watchUpdate: (params: WatchUpdateParams) => call<WatchResult>('watch.update', params),
  watchDelete: (watchID: string) => call<unknown>('watch.delete', { watch_id: watchID }),
  notifyPrefsGet: () => call<NotifyPrefs>('notify.prefs.get'),
  notifyPrefsSet: (prefs: NotifyPrefsSetParams) => call<NotifyPrefs>('notify.prefs.set', prefs),
  // Not RPC methods; see docs/local-gateway.md. Without a range this is the
  // diff against the run's effective base; with `from`, everything since that
  // snapshot tree, and `base` is the `from` tree.
  runPatch: (runID: string, range?: { from: string }, repo?: string) =>
    get<RunPatch>(
      `/run/${encodeURIComponent(runID)}/patch` +
        (range || repo ? `?${new URLSearchParams({ ...range, ...(repo ? { repo } : {}) }).toString()}` : ''),
    ),
  filesTree: (params: { workspace_id: string; run_id?: string; repo?: string; path: string }) =>
    call<FilesTreeResult>('files.tree', params),
  filesFind: (params: { workspace_id: string; run_id?: string; repo?: string }) =>
    call<FilesFindResult>('files.find', params),
  filesSearch: (params: { workspace_id: string; run_id?: string; repo?: string; query: string; regex?: boolean; case_sensitive?: boolean }, signal?: AbortSignal) =>
    call<FilesSearchResult>('files.search', params, signal),
  filesRead: (params: { workspace_id: string; run_id?: string; repo?: string; path: string }) =>
    call<FileRead>('files.read', params),
  filesWrite: (params: { workspace_id: string; run_id?: string; repo?: string; path: string; content: string; revision: string }) =>
    call<FileRead>('files.write', params),
  filesUpload: (params: { workspace_id: string; run_id: string; repo?: string; path: string; content_base64: string; overwrite?: boolean }, signal?: AbortSignal) =>
    call<unknown>('files.upload', params, signal),
  filesDownload: (params: { workspace_id: string; run_id?: string; repo?: string; path: string }, signal?: AbortSignal) =>
    call<FileDownload>('files.download', params, signal),
  filesRename: (params: { workspace_id: string; run_id: string; repo?: string; from: string; to: string }) =>
    call<unknown>('files.rename', params),
  filesRemove: (params: { workspace_id: string; run_id: string; repo?: string; path: string }) =>
    call<unknown>('files.remove', params),
  homeTree: (path: string) => call<FilesTreeResult>('home.tree', { path }),
  homeRead: (path: string) => call<FileRead>('home.read', { path }),
  homeWrite: (params: { path: string; content: string; revision: string }) =>
    call<FileRead>('home.write', params),
  homeMkdir: (path: string) => call<unknown>('home.mkdir', { path }),
  homeRename: (from: string, to: string) => call<unknown>('home.rename', { from, to }),
  homeRemove: (path: string) => call<unknown>('home.remove', { path }),
  homeUpload: (path: string, contentBase64: string, overwrite: boolean, signal?: AbortSignal) =>
    call<unknown>('home.upload', { path, content_base64: contentBase64, overwrite }, signal),
  homeDownload: (path: string) => call<FileDownload>('home.download', { path }),
  filesDiff: (runID: string, path: string, repo?: string) =>
    call<FileDiff>('files.diff', { run_id: runID, path, ...(repo ? { repo } : {}) }),
  disk: (signal?: AbortSignal) => get<DiskUsage>('/disk', signal),
  capabilities: () => get<GatewayCapabilities>('/capabilities'),
  localLinkStatus: () => local<LinkStatus>('link.status'),
  localWorkspaceSelection: (workspaceID?: string) =>
    local<{ workspace_id: string }>(
      'workspace.selection',
      { workspace_id: workspaceID },
      undefined,
      workspaceID !== undefined,
    ),
  localLinkApply: (params: { addr: string }) =>
    local<LinkApplyResult>('link.apply', params),
  localLinkRepo: (repo: string, workspaceID?: string) =>
    local<LinkRepoResult>('link.repo', { repo, workspace_id: workspaceID }),
  /** An empty name is the top-level default link. */
  localLinkSwitch: (name: string) => local<{ active: string }>('link.switch', { name }),
  /** Deletes every saved link, edge sign-in and device key on this computer. */
  localLinkReset: () => local<{ deleted: string }>('link.reset'),
  /** Starts a sign-in at the edge; edge.status reports how it ends. */
  localEdgeLogin: (edge?: string) => local<EdgeLogin>('edge.login', edge ? { edge } : {}),
  /** Stops the sign-in edge.login started at `edge`, so its code signs nothing in. */
  localEdgeLoginCancel: (edge: string) => local<{ edge: string }>('edge.login.cancel', { edge }),
  /** Revokes this computer's sign-in at `edge` and forgets its token. */
  localEdgeLogout: (edge: string) => local<{ edge: string }>('edge.logout', { edge }),
  /** With `notices`, the gateway asks each signed-in edge for its retiring
   * notice: only for a screen that shows it, never in a polling loop. */
  localEdgeStatus: (notices = false) => local<EdgeStatus>('edge.status', notices ? { notices } : {}),
  localEdgeServers: (edge: string) =>
    local<{ edge: string; servers: EdgeServer[]; identity_stale?: boolean }>('edge.servers', { edge }),
  localEdgeLink: (serverID: string, edge: string) =>
    local<EdgeLinkResult>('edge.link', { server_id: serverID, edge }),
  localEdgeClaim: (code: string, edge: string) =>
    local<EdgeLinkResult>('edge.claim', { code, edge }),
  /** Joins with a join link's secret. A `device-pending` refusal means the
   * device is recorded and waits for an admin. */
  localEdgeJoin: (link: string) => local<EdgeLinkResult>('edge.join', { link }),
  localGitIdentity: () => local<GitIdentity>('git.identity'),
  localPull: (runID: string) => local<PullResult>('pull', { run_id: runID }),
  localPullSwitch: (runID: string) =>
    local<PullSwitchResult>('pull.switch', { run_id: runID }),
  /** Fast-forwards the clone's base branch to the workspace's copy, the way
   * out for a member joining a workspace that already has history. */
  localRepoFastForward: (workspaceID?: string) =>
    local<RepoFastForwardResult>('repo.fast-forward', {
      workspace_id: workspaceID,
    }),
  /** Pushes the workspace's base branch to the `cloudfield` remote. */
  localRepoPush: (workspaceID?: string) =>
    local<RepoPushResult>('repo.push', { workspace_id: workspaceID }),
  localSyncStart: (runID: string, force?: boolean) =>
    local<SyncSessionState>('sync.start', { run_id: runID, force }),
  localSyncStop: (runID: string) =>
    local<SyncSessionState>('sync.stop', { run_id: runID }),
  localForwardWatch: (runID: string) => local<Record<string, never>>('forward.watch', { run_id: runID }),
  /** `keepStopped` refuses a site the member turned off in Ports instead of turning it on again. */
  localForwardSite: (target: string, port: number, keepStopped = false) =>
    local<LocalForwardStartResult>('forward.site', { target, port, ...(keepStopped && { keep_stopped: true }) }),
  localForwardStart: (target: string, port: number) =>
    local<LocalForwardStartResult>('forward.start', { target, port }),
  localForwardStop: (target: string, port: number) =>
    local<LocalForwardStopResult>('forward.stop', { target, port }),
  localForwardStatus: () => local<LocalForwardStatusResult>('forward.status'),
  localSyncStatus: () => local<SyncStatusResult>('sync.status'),
  localDaemonInstall: (server: string, repo: string) =>
    local<DaemonInstallResult>('daemon.install', { server, repo }),
  localDaemonStatus: () => local<DaemonStatusResult>('daemon.status'),
  /** `refresh` skips the gateway's cached answer, for the read that names
   * the release about to be installed. */
  localUpdateCheck: (refresh?: boolean) =>
    local<UpdateStatus>('update.check', { refresh }),
  /** Replaces the cloudfield binary on this machine with the newest release. */
  localUpdateApply: (params: { auto?: boolean; hold?: string } = {}) => local<UpdateApplyResult>('update.apply', params),
  /** Ends the hold `update.apply` was given, so the gateway restarts. With `tab` no person asked, and it can answer no. */
  localUpdateRestart: (tab?: string) => local<{ restarting?: boolean }>('update.restart', tab ? { auto: true, tab } : {}),
  /** Keeps an automatic restart waiting for this tab; it lapses unless said again. */
  localUpdateUnsent: (tab: string, unsent: boolean, seq: number) => local<{ renew_ms?: number }>('update.unsent', { tab, unsent, seq }, undefined, true),
  /** Reads the setting, and saves it first when `enabled` is given. */
  localUpdateAuto: (enabled?: boolean) => local<AutoUpdateSetting>('update.auto', { enabled }),
  /** Progress of a desktop-app rebuild started by update.apply. */
  localUpdateStatus: () => local<UpdateBuildStatus>('update.status'),
  terminalStatus: () => call<TerminalStatusResult>('terminal.status', {}),
  terminalHistory: (params: TerminalHistoryParams, signal?: AbortSignal) =>
    call<TerminalHistoryResult>('terminal.history', params, signal),
  uploadTerminalImage: (file: File, runID?: string) => uploadTerminalImage(file, runID),
  /** Stores any file under its sanitised name in a fresh generated directory. */
  uploadTerminalFile: (file: File, runID?: string) => uploadTerminalFile(file, runID),
  terminalExec: (command: string) => call<TerminalExecResult>('terminal.exec', { command }),
  envSave: () => call<EnvSaveResult>('env.save', {}),
  envReset: () => call<unknown>('env.reset', {}),
  /** Finishes the GitHub connection the member started with `gh auth login`
   * in their environment terminal: git credentials there, a signing key the
   * server keeps, and that key registered on the account. */
  githubConnect: () => call<GitHubConnectResult>('github.connect', {}),
  /** Answers only for an environment terminal that is already running. */
  githubProbe: () => call<GitHubProbeResult>('github.probe', {}),
  githubOAuthStart: (gatewayLink?: string) => call<GitHubOAuthResult>('github.oauth.start', { gateway_link: gatewayLink }),
  githubOAuthStatus: (sessionID?: string, gatewayLink?: string) =>
    call<GitHubOAuthResult>('github.oauth.status', { session_id: sessionID, gateway_link: gatewayLink }),
  githubOAuthCancel: (sessionID: string, gatewayLink?: string) =>
    call<GitHubOAuthResult>('github.oauth.cancel', { session_id: sessionID, gateway_link: gatewayLink }),
  githubRepositories: (page?: number) =>
    call<GitHubRepositoryListResult>('github.repositories.list', page ? { page } : {}),
  terminalStop: () => call<unknown>('terminal.stop', {}),
  terminalSocket: (tab: string) =>
    socketURL(`/ws/terminal?tab=${encodeURIComponent(tab)}`),
  assistantLoginSocket: (agent: string) =>
    socketURL(`/ws/terminal?assistant_login=${encodeURIComponent(agent)}`),
  agentLoginSocket: (loginID: string) =>
    socketURL(`/ws/terminal?agent_login=${encodeURIComponent(loginID)}`),
  eventsSocket: () => socketURL('/ws/events'),
  attachSocket: (runID: string) =>
    socketURL(`/ws/attach/${encodeURIComponent(runID)}`),
  acpSocket: (runID: string) =>
    socketURL(`/ws/acp/${encodeURIComponent(runID)}`),
  assistantSocket: () => socketURL('/ws/assistant'),
  attachShellSocket: (runID: string, tab: string) =>
    socketURL(
      `/ws/attach/${encodeURIComponent(runID)}?shell=${encodeURIComponent(tab)}`,
    ),
}

export type Api = typeof api
