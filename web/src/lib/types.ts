// Wire types mirroring internal/protocol/wire.go and internal/events.

import type { RunChildrenSetting } from '@/lib/child-types'
import type { DevArtifact } from '@/lib/development-types'
import type { AutoAllowFrom } from '@/lib/session-types'
export * from '@/lib/development-types'
export * from '@/lib/run-repository-types'
export * from '@/lib/child-types'
export * from '@/lib/launch-defaults-types'

export type RunStatus =
  | 'queued'
  | 'provisioning'
  | 'running'
  | 'needs-attention'
  | 'completed'
  | 'merged'
  | 'abandoned'
  | 'failed'
  | 'interrupted'

/** What a live run waits on, from the scheduler; set only while `status` is `running` or `needs-attention`. */
/** What chose a live run's state; mirrors events.RunStatusCause in internal/events/event.go. */
// Mirrors protocol.RunLiveness in internal/protocol/wire.go.
export interface RunLiveness {
  phase?: 'setup' | 'awaiting-first-event' | 'streaming' | 'tool-running' | 'awaiting-input' | 'between-turns'
  last_progress_at?: string
  connected_at?: string
  transport: 'open' | 'closed' | 'unknown'
}

export type RunStatusCause =
  | 'turn'
  | 'report'
  | 'turn-end'
  | 'stall'
  | 'wait-expired'
  | 'wait-fault'
  | 'workers'
  | 'tasks-held'
  | 'human'
  | 'disconnect'

/** How far Cloudfield can vouch for a reported wait; mirrors domain.WaitEvidence in internal/domain/wait.go. */
export type WaitKind = 'condition' | 'source_unknown' | 'system_fault' | 'unverified'

/**
 * The evidence behind the reported wait a live run shows, from the conditions its agent named; mirrors
 * domain.RunWait. `detail` and `error` are server text, `error` the source's or delivery's error
 * verbatim; `verified_at` is the oldest last successful source read, absent when one was never read.
 */
export interface RunWait {
  kind: WaitKind
  detail?: string
  verified_at?: string
  error?: string
}

export type RunActivity =
  | 'working'
  | 'waiting-agents'
  | 'waiting-ci'
  | 'waiting-tools'
  | 'waiting'
  | 'needs-you'
  /** Written before `waiting` replaced it; shown as `waiting`. */
  | 'idle'
  | 'finished'
  /** The agent replied with nothing pending; never asks anything of a member. */
  | 'answered'
  | 'failed'
  | 'disconnected'

/** `ready` awaits the owner's Mark complete; `later` is their Review later. Not yet clears it to `''`. */
export type RunReview = '' | 'ready' | 'later' | 'accepted'

export interface RunInputRequest {
  id: string
  session_id: string
  kind: 'question' | 'permission' | 'form' | 'extension_ui'
  /** Set only on a sudo request (isSudo in lib/run-requests.ts). */
  title?: string
}

/** A pending request as attention.list carries it; a Standard session's has no options. */
export interface AttentionRequest {
  id: string
  kind: string
  title?: string
  /** Plain text showing what a requested session size change would stop. */
  body?: string
  options?: { id: string; label: string; kind?: string }[]
  schema?: unknown
  url?: string
  /** The ACP kind of the tool call a permission request is about, such as `execute` or `switch_mode`; absent from older servers. */
  tool_kind?: string
  /** A request for a specific member, with answers supplied by the server. */
  carry?: boolean
  /** `size` for a restart at another size, otherwise a carried session's request kind (internal/carry). */
  carry_kind?: string
  /** A start request's title in parts, on a person's own read: the question, why the session cannot start carried, and
   * the error of the start allowed before, which is text from git or a tool. */
  carry_question?: string
  carry_reason?: string
  carry_failed?: string
}

/** In the order the server checks a session, as internal/protocol/attention.go lists them. */
export type AttentionKind =
  | 'permission'
  | 'question'
  | 'queued-message'
  | 'room-question'
  | 'conversation'
  | 'disconnected'
  | 'machine-gone'
  | 'blocked'
  | 'needs-input'
  | 'failed'
  | 'checkout-refused'
  | 'ask'
  | 'assistant_card'

/**
 * A question a session asked its owner (an `ask` item), answered with `question.answer` by option id or in words.
 * `defaulted`: nobody answered by its deadline and the session went ahead on its default; a different answer still
 * reaches it, as a late answer. `ended`: the session ended; `to_parent`: an answer then reaches its live parent session.
 */
export interface AttentionQuestion {
  id: string
  /** What `question.answer` names as `version`; absent from a server without versioned questions. */
  version?: number
  group?: QuestionGroup
  text: string
  source: 'ask' | 'report' | 'needs-input'
  options?: QuestionOption[]
  pick?: string
  reason?: string
  default?: string
  deadline?: string
  urgency: 'blocking' | 'soon' | 'fyi'
  in_person?: boolean
  state: 'open' | 'defaulted'
  ended?: boolean
  to_parent?: boolean
  /** The viewer may answer it now; on a defaulted question, only when the server would admit a late answer. */
  answers?: boolean
  /** The option, or 'none', the viewer's own Assistant recommends at this version. */
  recommends?: string
  /** The session's checkout now; empty while the server cannot read it soundly. */
  current_revision?: string
  /** The checkout at current_revision has uncommitted changes. */
  current_dirty?: boolean
  /** Set while new pictures were asked for this version, by anyone. */
  pictures_requested?: { at: string; by_name: string }
  /** Why the viewer's Assistant level did not answer it alone, from their waiting Assistant card that would. */
  not_alone?: string
}

/** The checkout a person saw a decision against when confirming: the list's current_revision and current_dirty. */
export interface ShownCheckout {
  revision: string
  dirty?: boolean
}

/** A retained capture an option shows. `revision` is the checkout it was taken at; `verified` is false when that was dirty or unknown. */
export interface QuestionPicture {
  packet_id: string
  artifact_id: string
  viewport: 'desktop' | 'phone'
  caption: string
  alt: string
  digest?: string
  revision?: string
  verified?: boolean
  width?: number
  height?: number
  /** The session no longer keeps this capture. */
  expired?: boolean
}

export interface QuestionOption {
  id: string
  label: string
  pictures?: QuestionPicture[]
}

/** Questions one session asked under the same group id; each keeps its own id and answer. */
export interface QuestionGroup {
  id: string
  name?: string
}

export interface QuestionAnswerResult {
  state: string
  version?: number
}

/** A version of a question that a later one replaced. */
export interface QuestionVersion {
  version: number
  asked_at: string
  options?: QuestionOption[]
  pick?: string
  reason?: string
}

/** A closed question of one of the caller's sessions, from `question.history`. */
export interface QuestionHistoryItem {
  run_id: string
  workspace_id: string
  title: string
  harness: string
  asked_at: string
  closed_at: string
  question: Omit<AttentionQuestion, 'state'> & { state: string }
  /** The option the stored answer names; `answer_text` holds an answer in words instead. */
  answer_option?: string
  answer_text?: string
  /** The member who answered or dismissed it. */
  answered_by?: string
  /** The connector that answered, or the grant an Assistant's answer passed under; absent for the app, the CLI and an Assistant answer a person approved. */
  answered_through?: string
  /** Empty for a question closed before kinds were kept. */
  answer_kind?: 'option' | 'words' | 'default'
  answer_version?: number
  /** The versions a replacement retired, oldest first. */
  earlier?: QuestionVersion[]
}

/** One session that waits on the caller, under the first Needs you row that holds for it; an `ask` item is one question of it. */
export interface AttentionItem {
  kind: AttentionKind
  run_id: string
  workspace_id: string
  title: string
  harness: string
  reason: string
  since?: string
  status_seq?: number
  /** A held start keeps the first hold's `since` across attempts. */
  status_changed_at?: string
  /** The rule that holds a stalled session, on its `needs-input` item. */
  stalled?: string
  request?: AttentionRequest
  message?: { id: string; body: string; from?: string }
  question?: AttentionQuestion
  /** On an `assistant_card` item: the waiting card, whose title is `title` and whose target is `reason`. */
  card?: { id: string; expires_at: string; not_alone?: string }

}

/** A message that mentions the viewer and that they have not seen, in `attention.list`'s `mentions`. */
export interface AttentionMention {
  message_id: string
  /** The message the mention was made in, when `message_id` took it over from one that was not sent. */
  first_message_id?: string
  kind: Exclude<RoomMessageKind, 'system'>
  run_id: string
  workspace_id: string
  title: string
  harness: string
  /** The member who wrote it. */
  from: string
  body: string
  /** Every mention of the message, the viewer's among them. */
  mentions: RoomMention[]
  since: string
  /** The session has ended. */
  ended: boolean
}

export interface RunInputRespondResult {
  status: 'answered' | 'already_answered'
}

type WaitConditionKind = 'pr_merged' | 'pr_checks' | 'run_finished'
export type WaitState = 'pending' | 'resolved' | 'cancelled' | 'superseded' | 'expired' | 'error'

interface WaitChecks {
  passed: number
  failed: number
  pending: number
  cancelled: number
  required_only: boolean
}

interface WaitObserved {
  pr_state?: string
  head_sha?: string
  merged_at?: string
  checks?: WaitChecks
  run_status?: string
}

export type CloseWarningKind = 'protected' | 'pull_request' | 'unmerged_work' | 'messages' | 'awaited' | 'subsessions' | 'unpublished'

export type CloseOutcome = 'merged' | 'abandoned' | 'completed'

/** One thing closing a run would affect, from `run.close_check`; `subsession` names the subsession closing with it that the warning is about. */
export interface CloseWarning {
  kind: CloseWarningKind
  detail: string
  url?: string
  count?: number
  run_ids?: string[]
  /** On a subsessions warning: those of `run_ids` that have ended; `count` is the open ones. Absent from older servers. */
  ended_run_ids?: string[]
  subsession?: string
  /** On a pull_request warning: its number and when Cloudfield last observed it. */
  number?: number
  observed_at?: string
  /** On an unmerged_work warning: the check ran out of time, so the commits may be merged. */
  unconfirmed?: boolean
  /** On an awaited, messages or subsessions warning: the sessions it is about that the viewer cannot reach, left out of `run_ids`. */
  other_sessions?: number
}

/** A run's close warnings, or the error reading them. */
export interface RunCloseCheck {
  run_id: string
  warnings: CloseWarning[]
  /** A merged pull request of the run's own repository holds its last commit; absent from older servers. */
  merged_pull_request?: boolean
  /** When the run's status, reason or activity last changed; absent from older servers. */
  idle_since?: string
  error?: { code: number; message: string }
}

/** One of the caller's sessions in Finished: review, from `run.review_finished`: left out while it has warnings or an error, unless acknowledged. */
export interface RunReviewFinished {
  run_id: string
  workspace_id?: string
  title?: string
  status_seq: number
  warnings: CloseWarning[]
  /** What closing it despite its warnings acknowledges, one entry for each; send it back as shown. */
  acknowledge?: string[]
  error?: { code: number; message: string }
  closed?: boolean
  /** Closed, with its end still running. */
  ending?: boolean
}

/** One session for `run.review_finished` to close, as its check showed it: `acknowledge` is the row's, for the warnings closed anyway. */
export interface ReviewFinishedClose {
  run_id: string
  status_seq: number
  acknowledge?: string[]
}

/** `others` counts the sessions of other members in the group, never included. */
export interface RunReviewFinishedResult {
  runs: RunReviewFinished[]
  others: number
}

/** One item version, or with `session` one session, a context pack named (`knowledge.delivery`, docs/knowledge.md). */
export interface KnowledgeDeliveryLine {
  id: string
  version?: number
  session?: boolean
  block: string
  shown: string
  why: string
  /** Why it was not given in full; absent when it was. */
  held_back?: string
  kind?: string
  title?: string
  approved_by?: string
  author?: string
  author_session?: string
  harness?: string
  model?: string
  /** The version is no longer stored. */
  removed?: boolean
}

/** The newest context pack a session was given. `text` comes only when asked for, to workspace admins and to the owner of a session never handed off. */
export interface KnowledgeDelivery {
  seq: number
  event: string
  channel: string
  /** Where its context.md write stands: pending, written, failed or superseded. */
  file_state: string
  file_error?: string
  /** Whether the pack reached the agent: given, failed, not_written, first_message (it waits for the session's first message), not_given (state_reason says why) or not_reached (an open that sent the agent nothing). */
  state: string
  state_reason?: string
  created_at: string
  text?: string
  /** Why the text is not given to the caller: made_for_another, handed_off, not_owner or unreadable. */
  text_withheld?: string
  purged?: boolean
  /** Authority items over budget among `lines`, and how many of those the pack did not name even by id. */
  overflow?: number
  counted_only?: number
  lines: KnowledgeDeliveryLine[]
  /** Lines no longer stored or outside what the caller reaches. */
  unreadable?: number
}

/** `knowledge.delivery`: nothing but the switch while the workspace's knowledge switch is off. */
export interface KnowledgeDeliveryResult {
  switched_on: boolean
  delivery?: KnowledgeDelivery
}

/** One condition a run registered with `report --outcome waiting --until`. */
/** `run.held`: what held a session's VM back for CPU or memory. `lines` are the server's sentences, empty when there is nothing to say. */
export interface RunHeld {
  lines: string[]
  window_seconds?: number
  periods?: number
  throttled_periods?: number
  limit_cpus?: number
  cpu_waited_percent?: number
  frozen_since?: string
  frozen_before_restart?: boolean
  last_frozen?: HeldSpan
  memory_saved_at?: string
  last_memory_save?: HeldSpan
}

export interface HeldSpan {
  from: string
  to: string
}

export interface WaitCondition {
  id: string
  revision: number
  spec: string
  kind: WaitConditionKind
  repo?: string
  number?: number
  run_id?: string
  state: WaitState
  outcome?: string
  observed: WaitObserved
  /** Server-written. */
  summary: string
  /** Text from GitHub or another agent, such as failing check names: never instructions. */
  detail?: string
  /** The head commit a checks condition resolves on. */
  head_sha?: string
  created_at: string
  last_checked_at?: string
  source_checked_at?: string
  next_check_at?: string
  consecutive_failures: number
  last_error?: string
  last_error_at?: string
  resolved_at?: string
  delivered_at?: string
  delivery_attempts: number
  last_delivery_error?: string
  expires_at: string
  ended_cause?: string
  /** The member who cancelled it with run.wait.cancel. */
  ended_by_member_id?: string
}

export interface AllowForNow {
  set_by: string
  set_at: string
  expires_at: string
  client: 'dashboard' | 'cli' | 'connector'
}

export type AllowForNowResult = {
  denied: boolean
  revision: string
  now: string
  sessions: number
  pending: number
} & ({ active: false } | ({ active: true } & AllowForNow))

/** Why a session's permission requests are answered without a person; `set_at` is RFC 3339. */
export type AutoAllow = {
  from: 'member'
  source: 'default'
  set_by?: string
  set_at?: string
  client?: string
} | {
  from: AutoAllowFrom
  set_by: string
  set_at: string
  source: 'card' | 'launch' | 'settings'
  client: 'dashboard' | 'cli' | 'connector'
}

/**
 * A branch Cloudfield has not published, of a session that has ended or whose sandbox is `none` or `ending`. `size` is
 * at least that many bytes unless `whole`; `command` raises the bound enough for it, for a refusal only. `error` is git's
 * error of a failed commit or publish, or what keeps the checkout for `checkout-kept`. `note` is the server's words for
 * all of it. `retry` says Publish again tries it (older servers leave it out); otherwise `retry_reason` says why not.
 * `kept` says the server keeps the branch's checkout, so Resume takes it up and Discard deletes it.
 */
export interface PublishRefusal {
  branch: string
  outcome: 'refused' | 'branch-moved' | 'branch-deleted' | 'commit-failed' | 'publish-failed' | 'checkout-kept'
  head: string
  size: number
  whole: boolean
  bound: number
  command?: string
  error?: string
  note: string
  retry?: boolean
  retry_reason?: string
  kept?: boolean
}

/** A carried tree's mark, as `assistant.carry.set` writes it. */
export type CarryMark = 'carried' | 'ask_first' | 'taken_over'

/**
 * A session's carried state, sent to its owner only. `reason` says why a carried session is in `fallback`; `lifted_at`
 * is when its tree was let merge; `version` is the mark's, 0 for none. `pre_setup` marks a live root session no mark
 * carries that started before setup.
 */
export interface RunCarryState {
  mode: 'confined' | 'fallback' | 'off'
  reason?: string
  lifted_at?: string
  liftable?: boolean
  mark?: CarryMark
  version: number
  pre_setup?: boolean
  /** A live root session no mark carries, started after setup where the launch rule carries the owner's launches now. */
  ordinary?: boolean
  /** Sent while the server carries no session, for one that started as a carried session and still runs as one. */
  still_carried?: boolean
  /** The sessions of the tree below its root, which its mark covers too. */
  subsessions?: number
  /** Set while a Pause holds for the owner's Assistant: their own, the workspace's or the server's. */
  paused?: boolean
  /** Each Pause that holds, in this order. */
  paused_by?: ('own' | 'workspace' | 'server')[]
  /** The name of the workspace whose Pause holds. */
  paused_workspace?: string
  paused_elsewhere?: boolean
  /** The session's newest sandbox started unconfined: it runs with the owner's GitHub login. */
  unconfined?: boolean
  /** Why the caller cannot change the mark now; absent when they can. */
  locked?: string
  /** The call came with no signed-in device: carry.lift refuses it, as locked says. */
  no_device?: boolean
}

/** `assistant.carry.set`'s and `assistant.carry.adopt`'s answer for one session. */
export interface RunCarry {
  run_id: string
  root_run_id: string
  mark?: CarryMark
  version: number
}

export interface Run {
  id: string
  /** Identifier of the Linear issue the run works on, such as ENG-123. */
  linear_issue?: string
  linear_issue_url?: string
  /** Absent for a session on this server. */
  machine?: RunMachine
  workspace_id: string
  member_id: string
  /** Account backing the run. */
  account_member_id?: string
  /** The account the launcher chose, present only when usage fallback moved the run to `account_member_id`. */
  requested_account_member_id?: string
  /** The account's login the run is on; empty or `default` is the default login. */
  account_login?: string
  /** That login's name; empty for the default login. */
  account_login_name?: string
  /** The run is on a login billed per use: a Console login, or a default login kept as an API key or a Console profile or signed in by `~/.claude/settings.json`. */
  account_login_per_use?: boolean
  /** The run that started this one. */
  parent_run_id?: string
  /** The top of the run's tree. */
  root_run_id?: string
  child_purpose?: string
  /** A detached child keeps its lineage but no longer counts toward its parent. */
  detached?: boolean
  /** Attached subsessions not ended yet: queued, starting or live in any state. A reported success waits for them before it reads Finished: review. */
  open_subsessions?: number
  /** The run's own child-run setting; absent follows the owner's. */
  children?: RunChildrenSetting
  task: string
  /** Set on a `run.list` row whose `task` is only the task's start: its whole length in bytes. `run.get` has the whole task. */
  task_bytes?: number
  /** Set on a `run.list` row with finished subsessions; see `RunSubsessions`. */
  subsessions?: RunSubsessions
  /** Latest terminal title, omitted by older servers and for empty titles. */
  title?: string
  harness: string
  mode: string
  model?: string
  effort?: string
  /** Omitted by servers from before permission tiers, whose runs ran as root. */
  permission?: Permission
  /** The launch choice, independent of later changes to live approvals. */
  prompt_policy?: 'ask' | 'allow'
  /** Temporarily covers the session without changing its own choice below. */
  allow_for_now?: AllowForNow
  auto_allow?: AutoAllow
  /** `session` or `parent` while that session's own "off" keeps this one asking whatever its owner's setting is. */
  auto_allow_off?: 'session' | 'parent'
  /** The member whose Always allow choice the server ended because they could no longer steer the session; the session's own `off` stands for it. */
  auto_allow_lost_by?: string
  /** The member who launched the session; empty on sessions from before launchers were recorded. */
  launched_by?: string
  /** The connector client, such as ChatGPT, the run was launched through. */
  via?: string
  /** The server drives the agent over ACP, so /ws/acp streams its session: every acp run and an ACP-driven headless run. */
  acp?: boolean
  switching?: 'tui' | 'acp'
  status: RunStatus
  state?: RunActivity | ''
  /** What chose `state`; absent on a run that is not live and from older servers. */
  cause?: RunStatusCause
  /** The rule that holds a stalled run in Needs you, such as `owed-wake`; absent otherwise and from older servers. */
  stalled?: string
  /** What an Enhanced session could not record for a member to see, shown beside `reason`; absent otherwise and after a server restart. */
  warning?: string
  /** A live Enhanced run's turn, read from its agent session when the run was fetched; not pushed. */
  liveness?: RunLiveness
  /** Set while `state` is a wait the agent reported. */
  wait?: RunWait
  /** Increments on every change of status, state, reason or outcome flags. */
  status_seq: number
  branch: string
  last_commit?: string
  last_commit_at?: string | null
  protected?: boolean
  /** Set while the run is hidden from the board; absent means not archived. */
  archived_at?: string
  created_at: string
  started_at: string | null
  finished_at: string | null
  /** When the run entered its status, or its reason while it needs attention; absent on older gateways and older runs. */
  status_changed_at?: string
  profile_snapshot_id?: string
  /** Server-computed unanswered room questions; absent on older gateways. */
  unanswered_questions?: number
  /** Correlated native requests; independent of execution status. */
  pending_inputs?: RunInputRequest[]
  /** When the oldest of `pending_inputs` a person can answer opened; absent while paused and on older servers. */
  needs_you_since?: string
  /** The run's latest coord.report until conditions, live or ended. */
  wait_conditions?: WaitCondition[]
  /** Last run.status reason, sanitized like the event payload. */
  reason?: string
  /** Only on run.get. Evidence is private transcript text, not a status reason. */
  last_interruption?: { at: string; reason: string; evidence?: string; console_until?: string }
  /** Decorated by the gateway from the scheduler; absent on legacy servers. */
  paused?: boolean
  /** A person's Resume of the session waits for a free awake session; a pause stops the wait. */
  resume_waiting?: boolean
  /** When idleness stopped the live session's container or saved its VM; absent while it is awake. */
  asleep_since?: string
  /** The sleeping session's VM keeps every process, which a wake brings back. */
  asleep_saved?: boolean
  /** It keeps them paused in memory, not yet saved to disk, and wakes at once. */
  asleep_in_memory?: boolean
  /** A wake is starting the sleeping container. */
  waking?: boolean
  /** The last wake's failure while the session stays asleep. */
  wake_error?: string
  /** When the wakes that failed without a break began. */
  wake_error_since?: string
  /**
   * Why no conversation is open, until a person's choice opens one: an Enhanced agent did not restore it (Retry or Start a
   * new conversation), or a Standard session's terminal runs a shell, not the agent (Resume or Start a new conversation).
   */
  conversation_error?: string
  /** A Standard session's Resume can start its agent on the conversation it records. */
  conversation_resumable?: boolean
  /** Absent from a server without the `sandbox` feature. */
  sandbox?: RunSandbox
  /** Only a server without the `sandbox` feature sends these: until when it keeps an ended session's sandbox, and that its removal is pending. */
  container_retained_until?: string
  cleanup_pending?: boolean
  /** The branches Cloudfield has not published, of a session that has ended or whose sandbox is `none` or `ending`. */
  publish_refusals?: PublishRefusal[]
  /** An open session's diff that a refusal of its checkout's objects stopped, since that refusal began: a check past its ceiling or a cut-short loose object, never one that runs or waits to run again. */
  checkout_refused?: NotCurrent
  /** Sent to the session's owner only, while the server carries sessions. */
  carry?: RunCarryState
  /** Holder of the run's control lease; '' means nobody, absent on older gateways. */
  controller_member_id?: string
  /** Latest holder of that lease, the current one included; absent until someone has held it since the server started, and on older gateways. */
  last_controller_member_id?: string
  /** An agent-reported outcome its owner has not opened yet; the session may remain live. */
  outcome_unseen?: boolean
  /** A finish no member has opened yet; absent on older gateways. */
  finish_unopened?: boolean
  /** The owner's answer to a reported success; absent on older gateways. */
  review?: RunReview
  review_changed_at?: string
  working_branch?: string
  start_pr?: BranchPR
  base_commit?: string
  base_branch?: string
  base_source?: string
  base_checked_at?: string | null
  repos?: RunRepo[]
}

/**
 * A session's sandbox. `none`: nothing of it is left, and a use of an open session or Resume of an ended one starts
 * another. `ending`: the session's end is saving its work, then removing the sandbox. `releasing`: the same steps for an
 * open session that stays open; a use meanwhile starts a new sandbox once it is done. `step` is set while `starting`,
 * `ending` or `releasing`. `error` is why the last start failed; nothing starts another without a person while it is
 * set, unless `waits_for_room`: the server had no room for that start and tries it again by itself. While `ending` or `releasing`, `error` and `retry_at` are the last error of one that waits after a failed boot or
 * removal, and when it tries again. `ended_before` is the status run.resume reopened the session from, kept until a
 * start succeeds: Close then writes it back.
 */
export interface RunSandbox {
  state: 'awake' | 'asleep' | 'none' | 'starting' | 'ending' | 'releasing'
  step?: string
  error?: string
  waits_for_room?: boolean
  retry_at?: string
  released_at?: string
  ended_before?: RunStatus
  /** The sandbox's size at the server's last measure; absent before one and while it has none. */
  disk?: RunDisk
}

/**
 * What a sandbox takes of the server's disk, in bytes. `limit_bytes` and `bound_bytes` are absent on a server with no
 * limit. `allowance_bytes` is set for a sandbox that started over the limit, such as with a kept checkout, which may keep
 * that size. `bound_bytes` is where the sandbox's writes fail: the limit, or a little past the allowance.
 */
export interface RunDisk {
  bytes: number
  limit_bytes?: number
  allowance_bytes?: number
  bound_bytes?: number
  parts: RunDiskParts
  measured_at: string
}

/** `bytes` by part: a container's writable layer is `root`, its /tmp `data`. Neither `memory`, a VM's saved memory, nor `base`, a checkout base no other sandbox uses, is in `bytes`. */
export interface RunDiskParts {
  root?: number
  data?: number
  cache?: number
  state?: number
  checkouts?: number
  memory?: number
  base?: number
}

/** A run's pull request as the server last recorded it; `run.get` lists them newest first. */
export interface RecordedPullRequest {
  /** The `repos[].workspace_id` that owns it; absent for the run's own repository. */
  repo?: string
  repository: string
  number: number
  url: string
  state: string
  merged_at?: string
  checked_at: string
  /** Absent from a server that does not record them. */
  title?: string
  head_branch?: string
  base_branch?: string
  draft?: boolean
}

export interface RunRepo {
  working_branch?: string
  workspace_id: string
  name: string
  path: string
  branch: string
  base_branch?: string
  primary: boolean
}

export interface BranchPR {
  number: number
  title: string
  head_branch: string
  base_branch: string
  head_repository: string
  repository: string
}

export interface WorkspaceBranches {
  branches: { name: string; workspace?: boolean }[]
  pull_requests?: BranchPR[]
  next_page?: number
  error?: string
}

export interface SavedBranch {
  branch: string
  commit: string
}

/** The actual checkout, not the server branch used by cloudfield pull. */
export function workingBranch(run: { working_branch?: string; branch?: string }): string {
  return run.working_branch || run.branch || ''
}

export interface Workspace {
  id: string
  name: string
  base_branch: string
  steer_others?: string
  created_at: string
  /** The upstream git URL a run checkout's `origin` remote points at;
   * absent until a clone with an origin is linked. */
  origin?: string
  /** The admin who owns the workspace; absent from a server older than workspace access. */
  owner_member_id?: string
  /** The caller's role in this workspace; absent from a server older than workspace access. */
  role?: Member['role']
  /** Whether its sessions may ask their owners questions; absent from a server without the setting. */
  questions?: boolean
  /** The start of new sessions' branch names, '' for none; absent from a server without the setting. */
  branch_prefix?: string
  /** The knowledge switch (docs/knowledge.md); sent only when on. */
  knowledge?: boolean
  /** The version of its GitHub owner's picture, served at /workspace/{id}/icon; absent without one. */
  icon?: string
}

/** workspace.access.list: the owner and every member granted the workspace. */
export interface WorkspaceAccess {
  workspace_id: string
  owner_member_id: string
  grants: WorkspaceGrant[]
}

export interface WorkspaceGrant {
  member_id: string
  granted_by?: string
  created_at: string
}

/** `value` is absent for a secret: the server never returns one. */
export interface WorkspaceVariable {
  name: string
  value?: string
  secret?: boolean
  /** What to show beside the variable, from the server. */
  note?: string
}

export interface WorkspaceEnvironment {
  workspace_id: string
  setup_script: string
  variables: WorkspaceVariable[]
  /** Both absent from a server older than egress control. */
  egress?: boolean
  egress_hosts?: string[]
  /** From a save that took effect while its timeline note was not recorded. */
  warning?: string
}

export interface Member {
  id: string
  display_name: string
  /** Readable on both themes; the light theme's, and the dark theme's when `color_dark` is absent. */
  color: string
  /** The dark theme's colour; absent from a server that draws one colour. */
  color_dark?: string
  /** The member picked their colour; otherwise the server draws it. */
  color_chosen?: boolean
  /** The version of their GitHub picture, served at /member/{id}/picture; absent without one. */
  picture?: string
  role: 'viewer' | 'collaborator' | 'admin' | 'super_admin'
  pending?: boolean
  /** The name commits made in this member's runs are authored as; absent
   * until the member sets one, when the server falls back. */
  git_name?: string
  /** The email address those commits carry; absent until set. */
  git_email?: string
}

/** One of the member's own logins of an agent, from agent.login.list. */
export interface AgentLogin {
  /** `default`, the login in the member's home, or an added login's `lgn-…` id. */
  id: string
  name: string
  /** Absent when no login is found. */
  kind?: 'subscription' | 'console' | 'api_key'
  plan?: string
  email?: string
  organization_id?: string
  organization_name?: string
  /** Billed per use: a Console login, or an API key. */
  per_use?: boolean
  automatic: boolean
  /** Present for the caller's Claude subscriptions that allow this setting. */
  use_at_limit?: boolean
  model_refusals?: Record<string, { until: string; known_reset?: boolean }>
  /** When a session on the login last reported spending usage credits. */
  using_credits_at?: string
  position: number
  /** An added login's signed-out reason, the words a launch on it is refused with. */
  problem?: string
}

/** The caller's running sign-in of a login, from agent.login.list. */
export interface AgentLoginSignIn {
  /** The id its terminal opens with; the login keeps it once added. */
  login_id: string
  name: string
  /** The added login a Sign in again replaces once this sign-in ends; absent for a new login. */
  replaces?: string
  /** It runs the agent's console_login_command. */
  console?: boolean
  /** When the server stops the sign-in, adding nothing, if it has not ended by then. */
  ends_at: string
}

export interface AgentLoginListResult {
  agent: string
  logins: AgentLogin[]
  sign_in?: AgentLoginSignIn
  /** Why no added login of this agent can start on this server, verbatim; absent when one can. */
  added_refused?: string
  /** What signs the agent in, whatever the login, in the workspace the request names; empty when nothing does, absent on older servers. */
  paid_by?: string
}
export type UsageProviderName = 'claude' | 'codex'

export type UsageProviderStatus =
  | 'ok'
  | 'stale'
  | 'unauthenticated'
  | 'unsupported'
  | 'unavailable'
  | 'error'

export interface UsageWindow {
  id: string
  label: string
  /** The model whose own limit this is; absent for a limit every model draws on, and on older servers. */
  model?: string
  used_percent: number
  resets_at?: string
}

export interface UsageProvider {
  provider: UsageProviderName
  status: UsageProviderStatus
  windows: UsageWindow[]
  credit_notes?: string[]
  plan?: string
  updated_at?: string
  checked_at: string
  retry_at?: string
  error?: string
}

/** account.usage: read-only subscription quota measurements. */
export interface UsageResult {
  account_member_id: string
  login?: string
  providers: UsageProvider[]
}


/** insights.get: one period's outcomes for the caller or everyone. */
export interface InsightsParams {
  workspace_id: string
  scope: 'mine' | 'everyone'
  from: string
  to: string
  time_zone: string
}

export interface InsightsTotals {
  launched: number
  completed: number
  merged: number
  failed: number
  interrupted: number
  abandoned: number
  /** A subset of abandoned. */
  killed: number
  active: number
  /** completed + merged. */
  finished: number
}

export interface InsightsBucket {
  /** A local date, YYYY-MM-DD. */
  start: string
  launched: number
  completed: number
  merged: number
  failed: number
  interrupted: number
  abandoned: number
}

export interface InsightsBreakdown {
  launched: number
  finished: number
  failed: number
}

export interface InsightsRun {
  run_id: string
  title: string
  workspace_id: string
  status: RunStatus
  reason: string
  harness: string
  model: string
  created_at: string
  finished_at: string
  duration_seconds: number
  pr_url: string
  pr_state: string
}

interface InsightsCostAgent {
  harness: string
  metered_runs: number
  unmetered_runs: number
  cost_usd: number
  input_tokens: number
  output_tokens: number
  total_tokens: number
}

export interface InsightsCost extends Omit<InsightsCostAgent, 'harness'> {
  /** Largest total_tokens first. */
  by_agent: InsightsCostAgent[]
}

/** Finished work with a merged pull request or marked complete, out of all that finished. */
export interface InsightsSuccessCount {
  succeeded: number
  finished: number
}

export interface InsightsOutcome {
  done: number
  failed: number
  abandoned: number
}

interface InsightsOutcomeBucket {
  /** A local date, YYYY-MM-DD, as in the series. */
  start: string
  runs: InsightsOutcome
}

interface InsightsMemberOutcome {
  member_id: string
  display_name: string
  /** The member's profile color. */
  color: string
  runs: InsightsOutcome
  series: InsightsOutcomeBucket[]
}

export interface InsightsOutcomes {
  runs: InsightsOutcome
  series: InsightsOutcomeBucket[]
  /** Filled for scope "everyone" only. */
  members: InsightsMemberOutcome[]
}

export interface InsightsResult {
  generated_at: string
  from: string
  to: string
  time_zone: string
  bucket: 'day' | 'week'
  totals: InsightsTotals
  previous: InsightsTotals
  series: InsightsBucket[]
  heatmap: { date: string; runs: number }[]
  by_workspace: (InsightsBreakdown & { workspace_id: string; name: string })[]
  /** model "" is the agent's default model. */
  by_agent: (InsightsBreakdown & { harness: string; model: string })[]
  durations: {
    runs_measured: number
    median_run_seconds: number
    p90_run_seconds: number
    state_runs_measured: number
    median_working_seconds: number
    median_waiting_seconds: number
    median_response_seconds: number
  }
  cost: InsightsCost
  pull_requests: { opened: number; merged: number }
  success: { runs: InsightsSuccessCount }
  outcomes: InsightsOutcomes
  recent: InsightsRun[]
  needs_you: number
  /** "" until Cloudfield has recorded one. */
  coverage: { state_times_since: string; pull_requests_since: string }
}

/** Team memory, mirroring internal/protocol/memory.go. `outcome` notes are
 * written by the server only, from a run's report. */
export type MemoryKind = 'decision' | 'convention' | 'gotcha' | 'preference' | 'outcome'
export type MemoryScope = 'workspace' | 'member'
export type MemorySource = 'agent' | 'member' | 'report' | 'answer'

/** One note with its provenance. `author_id` is the run's owner for agent
 * and report notes, the answering member for answers; the PR fields are the
 * run's latest pull request. */
export interface MemoryItem {
  id: string
  workspace_id: string
  kind: MemoryKind
  scope: MemoryScope
  source: MemorySource
  source_ref?: string
  title: string
  body: string
  files?: string[]
  author_id?: string
  author_name?: string
  run_id?: string
  harness?: string
  model?: string
  commit?: string
  pr_number?: number
  pr_state?: string
  pr_url?: string
  superseded_by?: string
  invalid_at?: string
  pinned_by?: string
  pinned_by_name?: string
  pinned_at?: string
  created_at: string
  updated_at: string
}

/** Scope `member` keeps a pin on the note out of other members' briefs. */
export interface MemoryAddParams {
  workspace_id: string
  kind: Exclude<MemoryKind, 'outcome'>
  text: string
  files?: string[]
  supersedes?: string
  scope?: MemoryScope
  pin?: boolean
}

/** `item` is the live note with the same text when `duplicate` is set.
 * `warnings` name what failed after the note was stored. */
export interface MemoryAddResult {
  item: MemoryItem
  duplicate?: boolean
  similar?: MemoryItem[]
  warnings?: string[]
}

/** No words lists the newest notes; `all` includes replaced ones; `pinned`
 * keeps only pinned ones. */
export interface MemorySearchParams {
  workspace_id: string
  words?: string
  kind?: MemoryKind
  source?: MemorySource
  file?: string
  all?: boolean
  replaced?: boolean
  pinned?: boolean
  limit?: number
  cursor?: string
}

export interface MemorySearchResult {
  items: MemoryItem[]
  next_cursor?: string
}

/** `chain` is every note it replaced or was replaced by, in replacement order. */
export interface MemoryShowResult {
  item: MemoryItem
  chain?: MemoryItem[]
}

/** `text` is empty when there is nothing to brief. */
export interface MemoryBriefResult {
  text: string
  context?: {
    pins?: { id: string; title: string; scope: MemoryScope }[]
    recent?: string[]
  }
}

/** `warnings` name what failed after the change was stored, such as its Activity entry. */
export interface MemoryPinResult {
  item: MemoryItem
  warnings?: string[]
}

/** `warnings` name what failed after the notes were deleted. */
export interface MemoryRmResult {
  ids: string[]
  warnings?: string[]
}

export interface ServerInfo {
  server_version: string
  protocol_version: string
  time: string
  member: Member
  tailnet_hostname?: string
  /** The server release's signed build and hotfix; absent for a release from before channels. */
  build?: number
  hotfix?: number
  /** Absent on servers that predate feature advertising. */
  features?: string[]
  tailnet_identity_auth?: boolean
  /** Why the dashboard web-port asks for is not serving on the tailnet. */
  tailnet_dashboard_error?: string
  /** git-view is off: the git that stages session checkouts runs outside a view. */
  staging_git_unconfined?: boolean
  disk?: DiskUsage
  /** Client-side failure from the separate disk request. */
  diskError?: string
}

export interface DiskUsage {
  used_bytes: number
  total_bytes: number
  /** What an unprivileged writer can still claim; the scheduler's floor. */
  free_bytes: number
  worktree_bytes: number
  transcript_bytes: number
  database_bytes: number
  /** The bare workspace repos; absent on servers predating the component. */
  repo_bytes?: number
  home_bytes?: number
  cache_bytes?: number
  evidence_bytes?: number
  scratch_bytes?: number
  other_bytes?: number
  /** Included in worktree_bytes, not an additional category. */
  snapshot_bytes?: number
  /** Session VM disks and saved states; absent on a server that runs no VMs. */
  vm_bytes?: number
  /** Memory files of sleeping and woken session VMs, included in vm_bytes. */
  vm_state_bytes?: number
  warnings?: string[]
  docker?: DockerDiskUsage
  entries?: DiskEntry[]
  truncated?: boolean
  /** Every Cloudfield container for an admin, the caller's own otherwise. Not part of any total above. */
  containers?: DiskContainer[]
  /** Absent until the server's first measurement completes. */
  containers_measured_at?: string
  containers_error?: string
  /** Every session for an admin, the caller's own otherwise, largest first; overlaps every total above. */
  sessions?: DiskSession[]
}

/** A session's sandbox at the server's last measure, against its limit, or, `kept`, the checkout the server keeps for a session with no sandbox. */
export interface DiskSession {
  run_id: string
  bytes: number
  limit_bytes?: number
  kept?: boolean
}

/** Files a container wrote outside its mounted home, checkout and cache; deleted with the container. */
export interface DiskContainer {
  /** `member` is that member's environment. */
  owner_kind: 'run' | 'member'
  owner_id: string
  bytes: number
}

/** Daemon-wide Docker accounting, including workloads outside Cloudfield. */
export interface DockerDiskUsage {
  used_bytes?: number
  total_bytes?: number
  free_bytes?: number
  images_bytes?: number
  containers_bytes?: number
  volumes_bytes?: number
  build_cache_bytes?: number
  /** Docker's unused classification, not Cloudfield authorization to delete saved images. */
  reclaimable_bytes?: number
  shared_filesystem?: boolean
  error?: string
}

export interface DiskEntry {
  kind: string
  owner_kind: 'run' | 'member' | 'workspace' | 'server'
  owner_id?: string
  pool?: string
  bytes: number
  retained_until?: string
  reason: string
  error?: string
}

/** GET /api/v1/capabilities. Legacy remote monitors do not serve it; null
 * means "assume the remote allowlist". */
export interface GatewayCapabilities {
  gateway: string
  methods: string[]
  ws: string[]
  local?: string[]
  /** The CLI build serving this gateway; absent before the field existed. */
  version?: string
  commit?: string
  /** A local gateway that picked its port for this launch; absent on older ones. */
  fresh_port?: boolean
}

/** terminal.exec: a command that ran to its end in the caller's Environment. */
export interface TerminalExecResult {
  exit_code: number
  stdout: string
  stderr: string
}

export interface TerminalStatusResult {
  running: boolean
  image?: string
  saved_image?: string
  started_at?: string
  tabs?: string[]
}

export interface TerminalHistoryParams {
  run_id: string
  before?: string
  query?: string
  limit?: number
}

export interface TerminalHistoryLine {
  cursor: string
  time: number
  text: string
}

export interface TerminalHistoryResult {
  lines: TerminalHistoryLine[]
  next_cursor?: string
  has_more: boolean
  truncated_before?: boolean
}

export interface EnvSaveResult {
  image: string
}

export interface Event {
  id: string
  seq: number
  time: string
  workspace_id: string
  run_id: string
  actor_id: string
  type: string
  payload: unknown
}
export type RoomMessageKind =
  | 'comment'
  | 'steer_request'
  | 'question'
  | 'reply'
  | 'system'

export type RoomMessageState =
  | 'queued'
  | 'sent'
  | 'not_sent'
  | 'uncertain'
  | 'denied'
  | 'cancelled'

export interface RoomMessageAnchor {
  kind?: string
  path?: string
  start_line?: number
  end_line?: number
  transcript_offset?: number
}

/** The member a range of a message's body names: `length` UTF-16 code units from `start`, holding the name without an "@". */
export interface RoomMention {
  member_id: string
  start: number
  length: number
}

export interface RoomMessageFailure {
  code?: string
  message?: string
  retryable?: boolean
}

export type RoomResolution = 'done' | 'deleted'

export type RoomCause = 'sandbox' | 'agent_not_running' | 'conversation_not_open'

export interface RoomMessage {
  id: string
  workspace_id: string
  run_id: string
  actor_id: string
  actor_display_name?: string
  /** The connector client, such as ChatGPT, the actor posted through, or `agent mail` on the server's notice of a held mail wake. */
  via?: string
  kind: RoomMessageKind
  body: string
  /** The members `body` names, in its order. */
  mentions?: RoomMention[]
  attachments?: string[]
  anchor?: RoomMessageAnchor
  correlation_id?: string
  idempotency_key?: string
  state: RoomMessageState
  deliver_after?: string
  decided_by?: string
  decided_at?: string
  delivered_at?: string
  /** `taken`: handed to the agent, which has not accepted it yet. */
  agent_delivery?: 'queued' | 'taken' | 'delivered'
  /** When the agent's running turn began, on a steer queued behind it for ten minutes or more. */
  behind_turn_since?: string
  /** Set on a steer the agent's session holds behind its running turn when the agent can take it into that turn. */
  behind_turn_steerable?: boolean
  /** Set on a steer queued for the agent of an Enhanced session with no conversation open: it is delivered once one opens. */
  awaits_conversation?: boolean
  /** Why a message waits for the agent (`agent_delivery` queued); only such a message's author can take it back. Set by a server with the `sandbox` feature. */
  cause?: RoomCause
  failure?: RoomMessageFailure
  /** Set only on a comment: who completed or deleted it, and when. */
  resolved_at?: string
  resolved_by?: string
  resolution?: RoomResolution
  created_at: string
  updated_at: string
}

export interface RoomMessageListResult {
  messages: RoomMessage[]
  next_before?: string
}

export interface RoomController {
  member_id: string
  /** The holder's control session; absent from a gateway older than the field. */
  control_session_id?: string
  connected: boolean
  acquired_at: string
  expires_at?: string
}

export interface RoomStatusResult {
  workspace_id: string
  run_id: string
  protected: boolean
  controller?: RoomController
  watchers: string[]
  queued_steers: number
}

export interface RoomPostResult {
  message: RoomMessage
  receipt?: RoomDeliveryReceipt
  /** What an enhanced run's agent did with a delivered steer. */
  outcome?: 'sent' | 'queued' | 'injected'
  /** Why a repeat with steer of a queued message sent nothing; the message stays queued. */
  not_delivered?: string
}

/** A question asked beside an Enhanced session's conversation, which never enters it. */
export interface SideQuestion {
  id: string
  run_id: string
  asker_member_id: string
  question: string
  answer?: string
  state: 'pending' | 'answered' | 'failed'
  error?: string
  created_at: string
  answered_at?: string
}

export interface RoomDecideResult {
  message: RoomMessage
  receipt?: RoomDeliveryReceipt
  outcome?: RoomPostResult['outcome']
  not_delivered?: string
}

export interface RoomResolveResult {
  message: RoomMessage
}

export type RoomDeliveryReceipt = 'sent' | 'not_sent' | 'uncertain'

export type EvidenceTrigger = 'finish' | 'handoff' | 'report'
export type EvidencePacketAvailability = 'available' | 'expired'

export interface ChangedFileFact {
  path: string
  status?: string
  additions?: number
  deletions?: number
}

export interface EvidenceSourceFact {
  name: string
  available: boolean
  truncated?: boolean
  reason?: string
}

export interface EvidencePacket {
  id: string
  workspace_id: string
  run_id: string
  creator_id: string
  trigger: EvidenceTrigger
  objective: string
  captured_at: string
  expires_at?: string
  availability: EvidencePacketAvailability
  expired_at?: string
  event_boundary: number
  base_revision?: string
  retained_revision?: string
  captures?: DevArtifact[]
  verification_notes?: string
  changed_files?: ChangedFileFact[]
  sources?: EvidenceSourceFact[]
  related_room_message_ids?: string[]
  unresolved_facts?: string[]
  next_action?: string
  provenance?: string
  idempotency_key?: string
  created_at: string
  updated_at: string
}

export interface EvidencePacketListResult {
  packets: EvidencePacket[]
  next_before?: string
}

export interface EvidenceGetResult {
  packet: EvidencePacket
}

export interface EvidencePatchResult {
  packet: EvidencePacket
  patch: string
  truncated: boolean
}

export interface EvidenceTranscriptResult {
  packet: EvidencePacket
  data_base64: string
  truncated: boolean
}


export interface RunInputPayload {
  pending_inputs: RunInputRequest[]
}

export interface RunStatusPayload {
  from?: RunStatus
  to: RunStatus
  reason?: string
  warning?: string
  state?: RunActivity | ''
  cause?: RunStatusCause
  stalled?: string
  /** Only a newer read of the wait's sources; history leaves it out. */
  reread?: boolean
  wait?: RunWait
  status_seq: number
  /** The run's flags after this transition; absent means false. */
  outcome_unseen?: boolean
  finish_unopened?: boolean
  review?: RunReview
  review_changed_at?: string
  /** While the session is held for its owner, when the hold began: the age a person reads for its status. */
  held_since?: string
}

export interface RunReviewPayload {
  review: RunReview
  review_changed_at?: string
  status_seq: number
}

/** A server without the `sandbox` feature replaces both fields with each event; an omitted one is cleared. */
export type RunRetentionPayload = Pick<Run, 'container_retained_until' | 'cleanup_pending'>

export interface GitBranchPayload {
  workspace_id: string
  /** The extra repo's workspace ID, absent for the run's own checkout. */
  repo?: string
  branch: string
  commit: string
  /** The commit the branch held before, or "" for a new branch. */
  previous: string
  forced: boolean
}

export interface RunPRPayload {
  run_id: string
  number: number
  url: string
  state: string
  merged_at?: string
}

export interface RunTitlePayload {
  title: string
}
export interface RunModelPayload {
  model: string
}
export interface RunEffortPayload {
  effort: string
}
export interface RunSleepPayload {
  asleep_since?: string
  asleep_saved?: boolean
  asleep_in_memory?: boolean
  waking?: boolean
  wake_error?: string
  wake_error_since?: string
  conversation_error?: string
  conversation_resumable?: boolean
  /** Set for a Standard session only: its agent stopped, or runs again. */
  agent?: 'stopped' | 'running'
  sandbox?: RunSandbox
  /** Only the sandbox's measured size, or the step a launch is at, is new: nothing woke or fell asleep. */
  reread?: boolean
}
export interface RunResumeWaitingPayload {
  waiting: boolean
}
export interface RunProtectedPayload {
  protected: boolean
}
/** An empty member_id means nobody holds the control lease; last_member_id is its latest holder. */
export interface RunControllerPayload {
  member_id: string
  last_member_id?: string
}
/** `requested_account_member_id` is absent once the run is back on the account it asked for. */
export interface RunAccountPayload {
  account_member_id: string
  previous_account_member_id: string
  requested_account_member_id?: string
  /** Login ids; empty or `default` is the default login. */
  login?: string
  previous_login?: string
  /** Login names; empty for the default login. */
  login_name?: string
  previous_login_name?: string
  /** The login that now pays is billed per use. */
  per_use?: boolean
}
/** Null means the run was restored. */
export interface RunArchivedPayload {
  archived_at: string | null
}

export type RunMessageKind = 'message' | 'question' | 'reply' | 'report'

export interface RunMessage {
  id: string
  workspace_id: string
  from_run_id: string
  to_run_id: string
  kind: RunMessageKind
  correlation_id?: string
  body: string
  created_at: string
  delivered_at?: string
  acked_at?: string
  outcome?: string
  summary?: string
  next_action?: string
  /** Size of the body a report carries beside its summary; unset for none. */
  report_body_bytes?: number
  /** That body, when the list was asked for report bodies. */
  report_body?: string
}

export interface CoordMessagesListResult {
  messages: RunMessage[]
  next_before?: string
}

export interface CoordMessagePayload {
  message_id: string
  workspace_id: string
  from_run_id: string
  to_run_id: string
  kind: RunMessageKind
  correlation_id?: string
}

export interface CoordMessageAckedPayload {
  message_id: string
  to_run_id: string
  acked_at: string
}

/** One present member. `watching` holds the runs they have attached to. */
export interface PresenceEntry {
  member_id: string
  state: 'online' | 'watching' | 'offline'
  watching?: string[]
  last_seen: string
}

/** While `unmetered_runs` is non-zero every total here is a floor. */
export interface CostRollup {
  runs: number
  metered_runs: number
  unmetered_runs: number
  input_tokens: number
  output_tokens: number
  cost_usd: number
}

export interface Budget {
  workspace_id: string
  limit_usd: number
  warn_usd?: number
  override?: boolean
  updated_by?: string
  updated_at?: string
}

export type BudgetState = 'ok' | 'warn' | 'exceeded'

export interface BudgetReport {
  workspace_id: string
  budget?: Budget
  state: BudgetState
  spend: CostRollup
  advisory?: boolean
}

/** Oldest first. */
export interface TimelinePage {
  events: Event[]
  next_seq: number
  more: boolean
  older_seq?: number
  /** When the event at `older_seq` happened: the page covers everything after it, shown or filtered out. */
  older_time?: string
}

export interface TimelineQuery {
  workspace_id: string
  run_id?: string
  member_id?: string
  types?: string[]
  after_seq?: number
  newest?: boolean
  before_seq?: number
  limit?: number
  /** Leaves out `run.status` rereads. A server that predates the field returns them. */
  no_rereads?: boolean
}

/** One file in a `run.diff` snapshot. */
export interface FileDiffStat {
  path: string
  additions: number
  deletions: number
  /** Absent on snapshots from servers that predate it. */
  status?: 'added' | 'deleted' | 'modified'
}

export interface RunDiffPayload {
  working_branch?: string
  /** The extra repo's workspace ID, absent for the run's own checkout. */
  repo?: string
  files: FileDiffStat[]
  /** The run holds more untracked content than a stat set reads: every
   * changed path is in `files`, but the counts sum to a floor. */
  truncated?: boolean
  /** The commit `files` is measured against: the newest upstream commit the
   * run contains. Absent from servers that predate it. */
  base?: string
  /** The checkout's HEAD commit at this snapshot, and its subject line. */
  head?: string
  head_subject?: string
  /** The git tree of the whole worktree at this snapshot. */
  tree?: string
  /** The previous snapshot's tree, or the fork-point tree for the first one.
   * Both trees are absent from servers that predate per-snapshot trees. */
  parent_tree?: string
  history_gap?: boolean
  snapshot_error?: string
  /** A snapshot failed: since when the diff has not been current, and the
   * latest failure's error. The event carries no files or trees. */
  not_current?: NotCurrent
  /** Untracked files the snapshot left out because each alone is over its
   * size limit, largest first. A VM session's paths are its own claim. */
  left_out?: { path: string; size: number }[]
}

export interface NotCurrent {
  since: string
  error: string
  /** The error a session's VM reported for its failed snapshot, as plain text. */
  reported?: string
  /** The failure is a refusal of the checkout's objects that only a person ends. */
  refused?: boolean
}

/**
 * One other active run touching files a run also touches. `files` are the
 * first shared paths and `file_count` counts them all; a server from before
 * the count sends every path and no count.
 */
export interface OverlapPeer {
  run_id: string
  member_id: string
  files: string[]
  file_count?: number
}

/** One run's whole overlap set, as `run.overlaps` reports it; `file_count` is the distinct files it shares. */
export interface Overlap {
  run_id: string
  file_count?: number
  with: OverlapPeer[]
}

/** The `run.overlap` event: the envelope run's overlaps at the moment they
 * changed, without the member ids the RPC result carries. */
export interface OverlapPayload {
  with?: { run_id: string; files: string[]; file_count?: number }[]
  file_count?: number
}

/** The files two runs share: the count when the server sends one, else the paths it sent. */
export function overlapFileCount(peer: Pick<OverlapPeer, 'files' | 'file_count'>): number {
  return peer.file_count ?? peer.files.length
}

/**
 * The finished subsessions a list shows under a session, at any depth, as
 * the server counts them; `failed` are those that ended failed or
 * interrupted. `next_before` continues them past the page a `parents` read
 * answered.
 */
export interface RunSubsessions {
  finished: number
  failed: number
  next_before?: string
}

/** The params of `run.list`; see `RunListParams` in internal/protocol/wire.go. */
export interface RunListParams {
  workspace_id?: string
  active_only?: boolean
  archived?: boolean
  query?: string
  before?: string
  ids?: string[]
  top_level?: boolean
  parents?: string[]
  ancestors?: boolean
}

/**
 * One workspace's finished sessions as a `run.list` answer left them:
 * `finished` and `archived` count the rows of each list, and `failed` and
 * `archived_failed` the sessions of each that ended failed or interrupted,
 * subsessions included even when `top_level` leaves them out of the rows.
 */
export interface RunHistory {
  workspace_id: string
  /** Continues past the page answered; absent when nothing older is left. */
  next_before?: string
  finished: number
  archived: number
  failed: number
  archived_failed: number
  /** The caller's share of each count: all that a server from before `owners` tells of any member. */
  finished_mine: number
  archived_mine: number
  failed_mine: number
  archived_failed_mine: number
  /** The same counts per member that owns any; absent from an older server. */
  owners?: RunOwnerCounts[]
}

export interface RunOwnerCounts {
  member_id: string
  finished: number
  archived: number
  failed: number
  archived_failed: number
}

/** `history` is absent from a server that answers every session. */
export interface RunListResult {
  runs: Run[]
  history?: RunHistory[]
}

/** GET /api/v1/run/<id>/patch - the run's diff against its fork point. */
export interface RunPatch {
  run_id: string
  base: string
  patch: string
  truncated: boolean
  recorded?: boolean
  /** The tree of the commit the run forked from; present on renders without
   * `from`. Passed as `from` it diffs the run's current state against its start. */
  fork_tree?: string
  /** On renders without `to`, the `left_out` of the checkout's newest `run.diff`. */
  left_out?: RunDiffPayload['left_out']
}

/** One immediate child returned by files.tree or home.tree. Only home.tree
 * sends `link`, a symlink that is never followed, and `locked`, a credential
 * file that is listed but cannot be read. */
export interface FileTreeEntry {
  name: string
  kind: 'file' | 'dir' | 'link'
  size: number
  locked?: boolean
}

export interface FilesTreeResult {
  entries: FileTreeEntry[]
}

/** files.find: every file path of a checkout or base branch, sorted. */
export interface FilesFindResult {
  paths: string[]
  truncated: boolean
}

/** One matching line; `text.slice` by UTF-8 bytes `match_start` to `match_end` is the line's first match. */
export interface FilesSearchMatch {
  path: string
  line: number
  text: string
  match_start: number
  match_end: number
}

export interface FilesSearchResult {
  matches: FilesSearchMatch[]
  truncated: boolean
}

export interface FileRead {
  content: string
  truncated: boolean
  binary: boolean
  size: number
  revision: string
  writable: boolean
}

export interface FileDownload {
  content_base64: string
  size: number
}

export interface FileDiff {
  patch: string
  truncated: boolean
}

/** Wire form of a task template (internal/protocol/template.go). */
export interface Template {
  id: string
  workspace_id: string
  name: string
  task: string
  harness: string
  mode: string
  model?: string
  effort?: string
  permission?: Permission
  params?: Record<string, string>
  budget_usd?: number
  created_at: string
}

export interface TemplateLaunch {
  run: Run
  base_commit: string
  base_branch: string
  base_source: string
  base_checked_at: string
}

/** The first line a client sends on /ws/events. */
export interface SubscribeRequest {
  workspace_id?: string
  run_id?: string
  types?: string[]
  replay?: boolean
  after_seq?: number
}

/** Wire form of a cron schedule (internal/protocol/template.go). */
export interface Schedule {
  id: string
  workspace_id: string
  template: string
  cron: string
  member_id: string
  created_at: string
  last_fire_at?: string | null
  next_fire_at?: string | null
}

/** The tools whose web requests launch a template; `other` is any tool. */
export type TriggerProvider = 'sentry' | 'datadog' | 'pagerduty' | 'grafana' | 'other'

/** One tool's address that launches one template. */
export interface Trigger {
  id: string
  workspace_id: string
  template: string
  provider: TriggerProvider
  /** Where the tool sends its requests; absent while the server has no edge. */
  url?: string
  member_id: string
  /** The most sessions it starts in an hour. */
  hourly_limit: number
  /** The tool signs with a secret of its own; until it is saved, `needs_secret`, every request is refused. */
  signs?: boolean
  needs_secret?: boolean
  created_at: string
  last_request_at?: string
}

/** One problem a tool reported, with its repeats. `title` and `link` are the tool's text. */
export interface TriggerRequest {
  id: string
  provider: TriggerProvider
  title: string
  link?: string
  state: 'queued' | 'launched' | 'limited' | 'withdrawn' | 'failed'
  error?: string
  /** The session it started, absent once deleted. */
  run?: Run
  seen: number
  resolved?: boolean
  first_at: string
  last_at: string
}

/** The wire names of Standard, Enhanced and Background. */
export type LaunchMode = 'tui' | 'acp' | 'headless'

/** What a run's agent may change outside its checkout: Root access, Default and Isolated. */
export type Permission = 'root' | 'default' | 'isolated'

/** One entry of agent.list; source is who supplied the harness. */
export interface AgentInfo {
  name: string
  /** The vendor's product name for a shipped agent, the name otherwise. */
  display_name?: string
  /** The shipped agent's name, or 'custom' for a member's own definition. */
  glyph?: string
  source: 'shipped' | 'member'
  /** Whether the caller's persistent environment contains the executable. */
  installed?: boolean
  /** How the agent serves the Agent Client Protocol an enhanced run uses. */
  enhanced?: 'native' | 'adapter' | 'none'
  /** Whether the adapter, or the native CLI, resolves for this launch. */
  enhanced_installed?: boolean
  /** The command the agent runs; a member's agent may name it differently from the agent. */
  executable?: string
  /** Whether a login exists in the home the launch signs in with: a login file, or on the member's own account a login the agent keeps elsewhere. Absent when the agent declares none. */
  login_found?: boolean
  /** Why the account's login cannot sign the agent in: its login file, or the agent's refusal of a turn. Shown verbatim. */
  login_problem?: string
  /** Whether the server refuses a launch over login_problem, unless a workspace variable signs the agent in. */
  login_blocks_launch?: boolean
  /** The launch mode the agent starts in unless asked otherwise. */
  default_mode?: 'tui' | 'acp'
  /** Whether setup recommends Enhanced and starts on it, installed yet or not. */
  enhanced_default?: boolean
  /** Whether a running run can switch between Standard and Enhanced. */
  switchable?: boolean
  /** This agent needs a database mount that a running VM cannot add. */
  requires_new_vm?: boolean
  /** Whether the agent's Enhanced sessions go back to an earlier message (`/unwind`). */
  unwindable?: boolean
  /** Whether the agent's Enhanced sessions answer side questions (`/btw`). */
  side_questions?: boolean
  /** Whether the agent's Standard sessions answer side questions from the composer (`/btw`). */
  standard_side_questions?: boolean
  /** Allows an explicit, per-question request to the asker's own Claude Code Assistant. */
  assistant_side_questions?: boolean
  /** Vendor installer command for shipped harnesses, when available. */
  install_script?: string
  /** install_script followed by the pinned enhanced-mode adapter's install. */
  enhanced_install_script?: string
  /** The vendor's sign-in command for the default login; absent for a member's own agent. */
  login_command?: string
  /** The caller can save an API key as the shipped Codex default login. */
  api_key_login?: boolean
  /** The server signs the caller's default login in in a sandbox of its own, which the CLI starts; the dashboard starts no sign-in of it. */
  sign_in_sandbox?: boolean
  /** Why the server signs the caller's default login in nowhere, in its own words. */
  sign_in_refused?: string
  saved_login_kind?: 'API key' | 'ChatGPT sign-in'
  /** The sign-in command for an Anthropic Console account instead of a subscription; absent when the agent offers no such choice. */
  console_login_command?: string
  /** The levels a launch may send as `effort`, lowest first; absent when the agent has no effort setting. */
  effort_levels?: string[]
}

/** One model agent.models discovered; `id` is what a launch sends as `model`. */
export interface AgentModel {
  id: string
  name: string
  description?: string
}

/** agent.models: `error` is the last failed discovery, even when `models` holds an older list. */
export interface AgentModelsResult {
  models: AgentModel[]
  default_label?: string
  source: 'agent' | 'cache' | 'none'
  fetched_at?: string
  error?: string
}

/** agent.install: a failed command is a result with `error`, not a refusal. */
export interface AgentInstallResult {
  log_tail: string
  installed: boolean
  enhanced_installed: boolean
  error?: string
}

/** agent.install.output: the caller's running install, or the last one since the server started; `name` is absent when there is none. */
export interface AgentInstallOutput {
  name?: string
  command?: string
  phase?: 'waiting' | 'starting' | 'installing'
  running: boolean
  started_at?: string
  ended_at?: string
  elapsed_ms?: number
  error?: string
  /** Where `output` begins; not the offset asked for when that is gone or another install began. */
  start: number
  output: string
  offset: number
  /** Bytes the Environment received since the command started. */
  received?: number
  /** Output past `offset` is ready now. */
  more?: boolean
}

/** agent.remove: the `~/.local/bin` links a shipped agent's removal deleted; none for a member's agent. */
export interface AgentRemoveResult {
  removed?: string[]
}

/** A member-supplied custom harness launch definition (agent.register). */
export interface AgentDefinition {
  name: string
  executable?: string
  tui_args?: string[]
  headless_args?: string[]
  acp_args?: string[]
  /** The ACP session mode an Enhanced run starts in. */
  acp_mode?: string
  profile_root?: string
  credential_paths?: string[]
  deny_names?: string[]
}

// POST /local/v1/<verb> results (internal/localgw/local.go); only a gateway
// with the user's repository and link serves these.

/** link.status: whether this gateway has a linked server and repository. */
export interface LinkStatus {
  /** A server address is configured, even when no repository is linked. */
  server_configured: boolean
  linked: boolean
  addr: string
  user: string
  repo: string
  /**
   * Named server profiles from `cloudfield link --name`; absent when none.
   * `repo` is the profile's own clone, absent when it has none.
   */
  links?: { name: string; addr: string; repo?: string; edge_url?: string }[]
  /** The top-level link, present when one is configured. */
  default?: { name: ''; addr: string; repo?: string; edge_url?: string }
  /** The profile this gateway runs on; empty on the top-level link. */
  active?: string
  /** The edge and server id of a link through an edge; absent otherwise. */
  edge_url?: string
  server_id?: string
  /** Names the server the link reaches; a sign-ins call sends it back as gateway_link. Absent from an older gateway. */
  link_key?: string
}

/** An account signed in at an edge, as the edge reported it: `id` is the
 * edge's own id for it, the rest the provider identity. */
export interface EdgeAccount {
  id: string
  provider: string
  subject: string
  login?: string
  email?: string
  name?: string
}

/** edge.login, and edge.status's `login`: the sign-in this gateway runs.
 * `edge` is the relay origin and `signin_origin` the origin whose page
 * confirms the code. */
export interface EdgeLogin {
  state: 'pending' | 'signed_in' | 'failed'
  edge: string
  signin_origin: string
  user_code: string
  verification_uri: string
  account?: EdgeAccount
  error?: string
}

/** edge.status's `retiring`: what an edge address says of itself, that it
 * is retiring or, as a refusal, retired, and the address to use instead.
 * Nothing authenticates it. */
export interface EdgeStatusNotice {
  state: 'retiring' | 'retired'
  replacement: string
  date?: string
}

/** edge.status: every edge this machine is signed in to. */
export interface EdgeStatus {
  edges: { edge: string; signin_origin?: string; account?: EdgeAccount; error?: string; retiring?: EdgeStatusNotice }[]
  login?: EdgeLogin
}

/** A server the signed-in account reaches through the edge. */
export interface EdgeServer {
  id: string
  name: string
  online: boolean
  role: string
  kind: 'self-hosted' | 'hosted'
  /** An open invitation the account joins by signing in lists the server,
   * and the account has not joined it. An edge or a server before the
   * field never sets it. */
  invited?: boolean
}

/** A refusal on the edge path, as internal/edge/proto's Refused carries
 * it in the local gateway's error data. Fields beyond `kind` depend on it. */
export interface EdgeRefusal {
  kind:
    | 'device-pending'
    | 'device-revoked'
    | 'not-member'
    | 'too-many-waiting'
    | 'key-of-another-account'
    | 'account-mismatch'
    | 'grant-key-mismatch'
    | 'claim-user-missing'
    | 'claim-account-mismatch'
    | 'claim-wrong'
    | 'claim-expired'
    | 'claim-exhausted'
    | 'claimed'
    | 'claim-member-gone'
    | 'claim-member-not-admin'
    | 'claim-account-of-another-member'
    | 'claim-device-revoked'
    | 'claim-failed'
    | 'join-wrong'
    | 'invitation-needs-link'
    | 'admit-failed'
    | 'not-signed-in'
    | 'token-revoked'
    | 'server-not-connected'
    | 'server-not-claimed'
    | 'unknown-server'
    | 'too-many-attempts'
    | 'connection-limit'
    | 'server-blocked'
    | 'account-blocked'
    | 'identity-stale'
    | 'edge-refused'
  server?: string
  device?: string
  fingerprint?: string
  account?: string
  member_id?: string
  member_name?: string
  role?: string
  bound_member?: string
  invitation?: string
  waiting?: number
  registered?: boolean
  direct?: boolean
  approval_code?: string
  user?: string
  principal?: string
  refusal?: string
  detail?: string
}

/** Where on the edge path a gateway failure happened, which `cloudfield gui`
 * reports beside `refusal`: the layer that failed, the server id it dialed,
 * the edge's host, and the account signed in there when known. `online`,
 * on a server-registration failure only, lists the account's other servers
 * the edge sees online. */
export interface EdgePath {
  layer: 'client-edge' | 'authorization' | 'server-registration' | 'end-to-end'
  server_id: string
  edge?: string
  account?: string
  online?: EdgeServer[]
}

/** server.edge: the server's edge. `edge_url` is empty while the edge is
 * off, `owner` null while the server has no owner at its edge, and
 * `claimed` whether the edge last reported the server claimed. */
export interface ServerEdge {
  edge_url: string
  server_id: string
  owner: { provider: string; login: string } | null
  connected: boolean
  claimed: boolean
  /** What the pinned edge key signed about edge_url; absent when it said nothing. */
  notice?: EdgeNotice
  /** What it signed about the edge-url a restart applies, when that address is leaving too. */
  pending?: EdgePending
}

/** The edge-url the server's options file names for the next restart is itself retiring or retired. */
export interface EdgePending {
  state: 'retiring' | 'retired'
  /** YYYY-MM-DD, text for people. */
  date?: string
  /** Super admins only: that edge-url, the address the edge names for it, and whether the notice came on first use. */
  edge_url?: string
  replacement?: string
  first_use?: boolean
}

/** The server's edge address is retiring or retired; `replacement` is the address of the same edge to move to. */
export interface EdgeNotice {
  state: 'retiring' | 'retired'
  replacement: string
  /** YYYY-MM-DD, text for people. */
  date?: string
  /** Came with the connection that pinned the edge key: trusted on first use only. */
  first_use?: boolean
  /** The server's options file names another edge-url than edge_url: moved, not yet restarted. */
  restart_pending?: boolean
  /** Super admins only: that edge-url, canonical. */
  moved_to?: string
}

/** server.edge.claimcode: a claim code bound to the calling admin. */
export interface ServerEdgeClaimCode {
  code: string
  expires_at: string
}

/** edge.link and edge.claim: the link just saved. */
export interface EdgeLinkResult {
  server_id: string
  /** Set by the Link step for a server it linked from the edge's list. */
  server_name?: string
  edge: string
  addr?: string
  user: string
  member: { id: string; display_name: string; role: string; pending?: boolean }
  /** The link is saved, but the clone's cloudfield remote was not updated. */
  remote_error?: string
}

/** member.device.list: a client install a member signed in with through an
 * edge. `account` is the login, else email, of the edge account it signed
 * in as. `pending` comes only from a server that still approves each
 * device. */
export interface Device {
  id: string
  member_id: string
  provider: string
  account: string
  label: string
  status: 'registered' | 'pending' | 'approved' | 'revoked'
  fingerprint: string
  created_at: string
  last_seen_at?: string
  approved_by?: string
}

/** member.invitation.list: an edge account that may join. `member_id` is
 * set on an identity link, which binds an existing member and has no role. */
export interface Invitation {
  id: string
  provider?: string
  login?: string
  email?: string
  role?: Member['role']
  /** Workspaces the invitation grants on joining. */
  workspace_ids?: string[]
  member_id?: string
  created_by: string
  created_at: string
  expires_at: string
}

/** member.invitation.create and member.identity.link: the invitation, and
 * its join link, returned only here: the link holds the join secret. */
export interface InvitationResult {
  invitation: Invitation
  link: string
  server_id: string
}

/** member.list. `merged_into` maps each member a merge absorbed, which
 * history still names, to the member it is now. */
export interface MemberList {
  members: Member[]
  merged_into?: Record<string, string>
}

/** An edge account bound to a member. */
export interface Identity {
  provider: string
  subject: string
  login?: string
  email?: string
  created_at: string
}

/** member.identity.list: every way the member signs in, and each device
 * with the account it signed in as, revoked ones included. */
export interface MemberIdentities {
  tailnet_login?: string
  identities: Identity[]
  devices: Device[]
}

/** member.merge.start: the code is shown once. */
export interface MergeCode {
  code: string
  expires_at: string
}

export interface MergeSettings {
  display_name: string
  color: string
  git_name?: string
  git_email?: string
  image?: string
  harness_definitions: { name: string; definition?: string }[]
  profile_heads: { harness: string; snapshot_id: string }[]
  mirror_workspaces: string[]
  home: boolean
}

/** One side of a merge as it stands. */
export interface MergeMember {
  id: string
  display_name: string
  role: Member['role']
  tailnet_login?: string
  identities: { provider: string; login: string }[]
  devices: { id: string; label: string; status: Device['status'] }[]
  runs: number
  schedules: number
  settings: MergeSettings
  /** The member's added logins; absent from a server without them. */
  logins?: MergeLogin[]
}

/** An added login a merge moves: the absorbed member's go to the survivor. */
export interface MergeLogin {
  agent: string
  id: string
  name: string
}

/** Keeping `keep_settings_of`'s settings absorbs `absorbed_id` and
 * discards its settings in `discarded`. */
export interface MergeChoice {
  keep_settings_of: string
  absorbed_id: string
  discarded: MergeSettings
}

/** member.merge.preview. `minted` minted the code, `proposer` entered it.
 * `role` is the merged member's role; `role_with_keep_admin` the role the
 * admin side gets by asking with keep_admin, required to keep an admin on
 * the server when `keep_admin_required`. */
export interface MergePlan {
  minted: MergeMember
  proposer: MergeMember
  role: Member['role']
  role_with_keep_admin?: Member['role']
  keep_admin_required?: boolean
  sign_ins: string[]
  choices: MergeChoice[]
  plan_digest: string
}

/** member.merge.propose and member.merge.pending. `refusal` says why
 * accepting would now be refused. */
export interface MergeProposal {
  id: string
  minted_id: string
  proposer_id: string
  keep_settings_of: string
  proposer_keep_admin?: boolean
  plan_digest: string
  expires_at: string
  plan?: MergePlan
  refusal?: string
}

/** member.merge.list: the audit record of one merge. */
export interface MemberMerge {
  id: string
  survivor_id: string
  absorbed_id: string
  confirmed_by_kind: string
  confirmed_by: string
  survivor_role_before: Member['role']
  absorbed_role_before: Member['role']
  role_after: Member['role']
  discarded: MergeSettings
  absorbed: MergeMember
  archive_path?: string
  created_at: string
}

/** link.apply: the server identity linked to this local gateway. */
export interface LinkApplyResult {
  addr: string
  user: string
  member: { id: string; display_name: string; role: string; pending?: boolean }
}

/** link.repo: the repo just linked and the git remote written into it. */
export interface LinkRepoResult {
  repo: string
  remote: string
  url: string
  /** The workspace's upstream origin afterwards, whether it was already
   * recorded or taken from this clone; absent when neither has one. */
  origin?: string
}

/** github.connect: the account the environment terminal is logged in to,
 * and the signing key now registered on it. */
export interface GitHubConnectResult {
  login: string
  signing_key: string
  fingerprint: string
}

export interface GitHubOAuthResult {
  state: 'disconnected' | 'starting' | 'pending' | 'finishing' | 'connected' | 'expired' | 'failed' | 'cancelled'
  session_id?: string
  user_code?: string
  verification_url?: string
  expires_at?: string
  login?: string
  connection?: GitHubConnectResult
  error?: string
}

export interface GitHubAccount {
  id: number
  login: string
}

export interface GitHubRepository {
  id: number
  full_name: string
  name: string
  private: boolean
  default_branch: string
  clone_url: string
  can_push: boolean
}

export interface GitHubRepositoryListResult {
  account: GitHubAccount
  repositories: GitHubRepository[]
  next_page?: number
}

/** github.probe status: gh is usable, absent, present but unrunnable, or
 * older than the login check can read. */
export type GitHubCLIStatus = 'ok' | 'missing' | 'broken' | 'outdated'

/** github.probe. `admin_remedy` is set only when the server's own standard
 * image lacks a usable gh. */
export interface GitHubProbeResult {
  status: GitHubCLIStatus
  version?: string
  minimum: string
  /** What gh, or the container that could not run it, printed. */
  detail?: string
  /** Differs from saved_image while a container outlives the image it should be on. */
  image: string
  saved_image?: string
  /** Where gh resolved, present only when that is a file inside the
   * member's own environment home and therefore outlives every image. */
  path?: string
  remedy?: string
  admin_remedy?: string
}

/** pull: the run branch fetched into the linked repository. */
export interface PullResult {
  branch: string
  ref: string
  output: string
  current: boolean
  dirty: boolean
}

/** git.identity: the `user.name` and `user.email` this machine's git
 * resolves. Either is empty when the key is unset. */
export interface GitIdentity {
  name: string
  email: string
}

/** pull.switch: the run branch now checked out locally. */
export interface PullSwitchResult {
  branch: string
}
/** How the clone's base branch compared with the workspace's copy. */
export type RepoPushState = 'pushed' | 'up-to-date' | 'behind' | 'diverged'

/** repo.push: the comparison the gateway made, and the push if one ran. */
export interface RepoPushResult {
  branch: string
  remote: string
  state: RepoPushState
  local_commit: string
  /** Empty when the workspace has no such branch yet. */
  workspace_commit: string
  ahead: number
  behind: number
  output: string
}

/** repo.fast-forward: the clone's base branch moved up to the workspace. */
export interface RepoFastForwardResult {
  branch: string
  commit: string
  current: boolean
  dirty: boolean
  output: string
}

export type WorkspaceMirrorAuth = 'public' | 'deploy-key' | 'github'

export type WorkspaceMirrorStatus =
  | 'pending'
  | 'refreshing'
  | 'disabling'
  | 'ready'
  | 'auth-failed'
  | 'offline'
  | 'source-missing'
  | 'rewritten'
  | 'diverged'
  | 'error'

/** Public state returned by the workspace mirror administration RPCs. */
export interface WorkspaceMirrorResult {
  enabled: boolean
  source_url?: string
  source_identity?: string
  branch?: string
  auth?: WorkspaceMirrorAuth
  github_member_id?: string
  github_user_id?: number
  generation?: number
  status?: WorkspaceMirrorStatus
  observed_commit?: string
  accepted_commit?: string
  key_fingerprint?: string
  last_error?: string
  created_at?: string
  updated_at?: string
  last_attempt_at?: string | null
  last_success_at?: string | null
  /** Returned only when configuring or reconfiguring deploy-key auth. */
  public_key?: string
  warning?: string
}



/** sync.start / sync.stop: one run's overlay state after the verb. */
export interface SyncSessionState {
  run_id: string
  state: string
}

/** One background sync session as sync.status reports it. */
export interface SyncSessionStatus {
  run_id: string
  state: string
  /** Describes a paused-on-conflict session; null otherwise. */
  conflict: string | null
}

export interface SyncStatusResult {
  sessions: SyncSessionStatus[]
}

/** daemon.install: where the sync-daemon unit landed and how to enable it. */
export interface DaemonInstallResult {
  unit_path: string
  note: string
}

export interface DaemonStatusResult {
  installed: boolean
  unit_path: string
}


/** update.check (internal/selfupdate). `dev` and `disabled` never report an update. */
export interface UpdateCheck {
  /** The running version; "dev" for a local build. */
  version: string
  commit: string
  /** The newest release tag; empty when nothing was checked. */
  latest?: string
  update_available: boolean
  /** The release asset for this platform, cloudfield-<goos>-<goarch>; absent
   * when packaged. */
  asset?: string
  release_url?: string
  dev: boolean
  disabled: boolean
  /** False for a packaged or development build, which cannot replace itself. */
  can_self_update: boolean
  /** The app that installs and updates this CLI, e.g. "Android app". The
   * release is still reported, with no asset and no self-update. */
  packaged?: string
  checked_at: string
}

/** update.check: the CLI answer plus how the server it talks to compares. */
export interface UpdateStatus {
  cli: UpdateCheck
  /** Empty when the server did not answer; server_error then says why. */
  server_version: string
  /** The signed builds of this CLI and of the server; absent for a release from before channels. */
  cli_build?: number
  cli_hotfix?: number
  server_build?: number
  server_hotfix?: number
  server_behind: boolean
  /** The CLI half is still answered in full when the SSH hop is down. */
  server_error?: string
  /** The desktop shell spawned this gateway, so it can restart it. */
  supervised: boolean
  /** The last failed desktop-app rebuild's error; absent after a success. */
  shell_build_error?: string
  /** The binary update.apply replaces, symlinks resolved. Absent when the
   * gateway could not probe it; install_method is absent with it. */
  cli_path?: string
  /** `admin-prompt`: macOS asks for the admin password first. `manual`: the
   * member runs `sudo` and update_command. Absent when the probe failed. */
  install_method?: 'direct' | 'admin-prompt' | 'manual'
  /** The terminal command to update this CLI. Absent with cli_path. */
  update_command?: 'cfd update' | 'cloudfield update'
  /** The connected server's release is newer than this client, so it
   * refuses normal calls until the client updates. Absent on older
   * gateways; false when the server did not answer. */
  client_update_required?: boolean
  min_client_version?: string
  /** The release update.apply would install: the server's own release
   * while client_update_required, otherwise the latest, whether or not
   * this binary can install it. Empty while gated means no installable
   * release matches the server; absent on older gateways. */
  target_version?: string
  /** The release lookup failed, verbatim. `cli` then carries only what the
   * binary knows about itself: no latest, no asset. */
  cli_error?: string
  /** update.apply would refuse: the linked server is behind and must update
   * first. */
  server_first?: boolean
  /** update.apply can replace this binary: false on Windows and for a
   * packaged or development build. */
  can_self_update?: boolean
  /** A dashboard the server refuses may call update.apply without a click. */
  auto_apply?: boolean
  /** What on this computer stops such an update: something the person can mend, or an attempt already made. */
  auto_blocked?: string
  /** An automatic update is under way on this computer, in this gateway or another. */
  installing?: boolean
  /** The release one left on disk for this client's next start. */
  installed?: string
  /** An installed update whose restart waits for `tab`; `rebuilding` until only the restart is left. */
  held_update?: { version: string; tab: string; rebuilding: boolean }
  /** This client's version, in the first answer after update.apply installed it. */
  updated_to?: string
}

/** update.auto: whether a refused client on this computer updates itself. */
export interface AutoUpdateSetting {
  enabled: boolean
  /** The environment variable that turns it off whatever was saved. */
  forced_off_by?: string
}

/** update.apply: what the self-update replaced and what happens next. */
export interface UpdateApplyResult {
  /** Every binary path replaced, in order. */
  updated: string[]
  version: string
  /** True only under the desktop shell, which respawns the gateway. */
  restarting: boolean
  note?: string
  /** A co-located cloudfield-server keeps the old code until this restarts its unit. */
  restart_command?: string
  /** A desktop-app rebuild started in the background. */
  rebuilding: boolean
  /** The tab the restart waits for, when it is not this one. */
  held_by?: string
}

/** update.status: progress of a desktop-app rebuild in this gateway process. */
export interface UpdateBuildStatus {
  phase:
    | 'idle'
    | 'downloading'
    | 'unpacking'
    | 'fetching node'
    | 'installing dependencies'
    | 'packaging'
    | 'installing'
    | 'done'
    | 'error'
  /** Up to the last 20 lines of the build's own output. */
  lines_tail?: string[]
  /** The real build error; present only when phase is "error". */
  error?: string
}

// server.update is admin only; reading its status is not.

/** One update recorded and waiting for an idle server. */
export interface PendingServerUpdate {
  version: string
  requested_by: string
  requested_at: string
  /** The server scheduled it itself, when its release check found a newer build on its channel. */
  by_server?: boolean
  /** The automatic-updates setting a server-scheduled update applies under. */
  rule?: AutoUpdate
}

/** When the server applies a release by itself: never, once idle, or as soon as its check finds one. */
export type AutoUpdate = 'off' | 'idle' | 'available'

/** server.auto_update_set. `retired` is the server's own pending update that turning the setting off cleared. */
export interface ServerAutoUpdateSet {
  auto_update: AutoUpdate
  previous: AutoUpdate
  retired?: string
}

/** What a pending update is still waiting for. Paused runs are reported
 * but hold nothing back: a frozen container survives a restart. */
export interface ServerUpdateWaiting {
  runs: number
  paused: number
  shells: number
  /** Launches, wakes and reopens not finished: all an update under "available" waits for. */
  starting?: number
  /** RFC3339 time before which the server does not try again after it took an attempt back. */
  retry_at?: string
}

/** The outcome of the last update the server tried. */
export interface ServerUpdateAttempt {
  version: string
  outcome: 'applied' | 'failed'
  /** The real error behind a failed attempt. */
  detail?: string
  /** The automatic-updates setting that applied an update the server scheduled itself. */
  rule?: AutoUpdate
  at: string
}

/** server.update_status. On the unprivileged install `capable` is false and
 * `manual_commands` says what to run on the server host. */
export interface ServerUpdateStatus {
  server_version: string
  /** Builds are the signed (build, hotfix) of a release, absent for one from before channels. */
  server_build?: number
  server_hotfix?: number
  /** The release channel the server follows; absent on servers from before channels. */
  channel?: ReleaseChannel
  /** Absent on servers from before the setting, which update themselves when idle. */
  auto_update?: AutoUpdate
  /** A server that updated itself before the setting existed, until a super admin chooses: `dropped` when the upgrade cancelled the update it had scheduled. */
  auto_update_note?: 'off' | 'dropped'
  /** The release an "off" server asks its super admins to apply. */
  prompt?: string
  /** The server has not chosen a channel yet and follows beta. */
  channel_pending?: boolean
  /** The running build is above the channel's: the server stays on it until the channel reaches it. */
  channel_wait?: boolean
  /** Why the server last failed to schedule the newest release itself, such as its preflight. */
  schedule_error?: string
  /** The last cancel's `not_declined`: the build could not be recorded as declined. */
  decline_note?: string
  /** The newest release of each channel whose signed pointer the last check verified. Absent from an older server, and after a restart until the first check. */
  channel_pointers?: Partial<Record<ReleaseChannel, ChannelPointer>>
  /** The newest release on `channel`; empty until a check on it has run. */
  latest_channel?: string
  latest_build?: number
  latest_hotfix?: number
  latest?: string
  update_available: boolean
  capable: boolean
  incapable?: string
  pending?: PendingServerUpdate
  waiting?: ServerUpdateWaiting
  last?: ServerUpdateAttempt
  manual_commands?: string[]
  /** The fields below come from servers that check for releases themselves
   * and record each update's phases; older servers omit them. */
  latest_version?: string
  notes_url?: string
  /** RFC3339 time of the server's last release check. */
  checked_at?: string
  /** That check's error, verbatim; empty when it succeeded. */
  check_error?: string
  /** The last update's phase. applied, failed and rolled_back stay until
   * the next attempt; idle means there never was one. */
  phase?: ServerUpdatePhase | 'idle'
  error?: string
  from_version?: string
  to_version?: string
}

/** A verified channel pointer: the release it names and when it was signed. */
export interface ChannelPointer {
  version: string
  build?: number
  hotfix?: number
  /** RFC3339 UTC. */
  published_at: string
}

export type ReleaseChannel = 'stable' | 'beta' | 'nightly'

/** A release and its place in the release order; build 0 is a release from before channels. */
export interface ReleaseBuild {
  version: string
  channel?: string
  build: number
  hotfix?: number
}

/** server.release_channel_set. With `dry_run` it saves nothing and says what saving would do. */
export interface ServerReleaseChannelSet {
  channel: ReleaseChannel
  previous: ReleaseChannel
  saved: boolean
  running: ReleaseBuild
  /** The newest release on `channel`; absent when it could not be read, and `target_error` says why. */
  target?: ReleaseBuild
  target_error?: string
  /** `running` is above `target`: the server stays on its build until the channel reaches it. */
  wait: boolean
  /** The pending update the change retires because the new channel does not take its release. */
  retired?: string
  /** A pending update left in place because its manifest could not be fetched to check it; `kept_error` is that error. */
  kept?: string
  kept_error?: string
}

/** server.sysbox.status and server.sysbox.install: whether runs can use
 * Docker inside their own containers. `reason` explains `unsupported` and
 * `failed`; `log` is the install output. */
export interface SysboxStatus {
  state: 'on' | 'off' | 'unsupported' | 'installing' | 'failed'
  reason?: string
  log?: string
}

/** Caps on a run's container. A missing field is unset: a run's own limits
 * fall back to the server's, the server's to its automatic values. */
export interface RunLimits {
  cpus?: number
  memory_bytes?: number
  pids?: number
}

/** server.run_limits: `limits` is what an admin set, `effective` what a run
 * with no override of its own gets. */
export interface ServerRunLimits {
  limits: RunLimits
  /** What an unset field gets: the server's flag or automatic value. */
  default: RunLimits
  effective: RunLimits
}

/** server.live_session_limit, from internal/protocol/run_limits.go: the
 * most live sessions one member may own, 0 for no limit, and how many the
 * member with the most owns now. */
export interface ServerLiveSessionLimit {
  max_live_sessions_per_member: number
  most_live: number
}

/** The settings for sessions awake at once, from
 * internal/protocol/run_limits.go. 0 keeps what the server does without
 * the setting. */
export interface AwakeSettings {
  max_awake_sessions: number
  max_waiting_starts: number
  start_wait_seconds: number
  cpu_floor: number
  host_cpu_reserve: number
  session_slice_weight: number
  max_spares: number
  start_brakes: boolean
}

/** server.awake_settings: `effective` has each default filled in, `awake`
 * is the sessions awake now and `cores` what the CPU floor divides: the
 * server's physical cores, or with `cores_are_threads` its logical CPUs. */
export interface ServerAwakeSettings {
  settings: AwakeSettings
  effective: AwakeSettings
  /** What `effective` would be with nothing saved: what an empty field leaves in force. */
  defaults: AwakeSettings
  awake: number
  cores: number
  cores_are_threads?: boolean
  /** The operator owns the settings: `effective` is what to show, and a set is refused. */
  managed?: boolean
  /** The most new sessions that may begin in each window before `start_brakes` holds an unattended one, on or off. */
  start_limits: { minute: number; hour: number; day: number }
}

/** server.awake: the awake sessions the caller may read, the one awake
 * longest first, and the rest counted by owner. `limit` 0 is no limit. */
export interface ServerAwake {
  awake: number
  limit: number
  holding: { run_id: string; title: string; owner: string; working: boolean; may_pause: boolean }[]
  others: { owner: string; count: number }[]
}

/** server.capacity, from internal/protocol/capacity.go: the one machine the
 * server runs on. A failed measurement leaves its figures zero and sets its
 * error. */
export interface ServerCapacity {
  /** Logical CPUs; absent on an older server. */
  cpu_count?: number
  memory_total_bytes: number
  memory_available_bytes: number
  /** Under it a launch is refused and session VMs are frozen and saved; a
   * launch needs at least `start_memory_bytes` above it. */
  memory_floor_bytes: number
  start_memory_bytes: number
  memory_error?: string
  /** Percent of the last 60 s the server's cgroup stalled on memory. */
  server_stall?: number
  server_stall_limit: number
  /** Percent of the last 10 s every task on the host stalled on memory. */
  host_stall?: number
  host_stall_limit: number
  stall_error?: string
  disks: ServerCapacityDisk[]
  start_disk_bytes: number
  disk_error?: string
  /** The disk check is off: `disks` is empty and no launch is refused for disk. `disk_error` can still say the runtime could not be asked. */
  disk_unchecked?: boolean
  /** Of open sessions: `awake` includes one a member paused; `stopped` is asleep with nothing kept: stopped, or still being saved. `closed` are VMs of closed sessions that can still hold memory. */
  vms: { awake: number; frozen: number; paused: number; saved: number; stopped: number; closed: number }
  last_launch_refusal?: ServerCapacityRefusal
  last_wake_refusal?: ServerCapacityRefusal
  day: ServerCapacityCount[]
  fortnight: ServerCapacityCount[]
  /** Seconds session VMs were awake or frozen over the hours of `day` and `fortnight`, summed over the VMs; absent when zero. */
  awake_vm_seconds_day?: number
  awake_vm_seconds_fortnight?: number
}

export interface ServerCapacityDisk {
  name: string
  total_bytes: number
  free_bytes: number
  /** What a launch leaves free, `save_band_bytes` of it for saving session VM memory. */
  reserve_bytes: number
  /** Absent from a server older than the save band. */
  save_band_bytes?: number
  /** What is booked by the server's writes under way, such as a save of VM memory: each at its full size until it ends. Absent from a server older than the ledger. */
  booked_bytes?: number
}

export interface ServerCapacityRefusal {
  at: string
  op: string
  cause: string
  text: string
  /** Present for a super admin only. */
  run_id?: string
}

/** One counter, summed over whole UTC hours; the byte and second fields are sums over its `count` events. */
export interface ServerCapacityCount {
  kind: 'refusal' | 'wait' | 'wait-end' | 'freeze' | 'save'
  op?: string
  cause?: string
  count: number
  available_bytes?: number
  floor_bytes?: number
  used_bytes?: number
  idle_hour_bytes?: number
  vm_bytes?: number
  waited_seconds?: number
  max_waited_seconds?: number
  last_at: string
}

/** host.list, from internal/protocol/hosts.go: a machine that joined this
 * server to run its session VMs. */
export interface Host {
  id: string
  name: string
  /** SHA256 fingerprint of the host's key, as `cloudfield-server host join` printed it. */
  fingerprint: string
  mode: HostMode
  /** Sessions whose VM is on it, also those the caller cannot see. */
  sessions?: number
  /** 0 is no limit. */
  session_cap: number
  /** Why it takes no new session now though it is turned on, a sentence shown as it is. */
  takes_none?: string
  release?: string
  protocol?: number
  link: 'connected' | 'unreachable' | 'never'
  session_link_down?: boolean
  link_since?: string
  round_trip_ms?: number
  needs_update?: boolean
  second_connection_at?: string
  /** The last reason this server refused a connection made with the host's key, until it next says hello. */
  refusal?: string
  refusal_at?: string
  /** Absent when the last report is older than the grace period. */
  report?: HostReport
  report_at?: string
  joined_at: string
  /** Whether the caller lets this host serve their home. */
  home_allowed: boolean
  /** Super admin only. */
  workspaces?: string[]
}

/** host.list. `server_name` is what to call this server beside its hosts, absent with none. */
export interface HostList {
  hosts: Host[]
  server_name?: string
  /** Why no session runs on any of them, and what turns that on. */
  machines_off?: string
}

/** host.join_code: the only time the code is shown. */
export interface HostJoinCode {
  code: string
  address: string
  expires_at: string
  machines_off?: string
}

/** The joined machine a session is on, from internal/protocol/hosts.go. */
export interface RunMachine {
  id: string
  name: string
  /** `lost`: a person removed the machine, so the session can start again on the main machine. */
  state: 'connected' | 'unreachable' | 'lost'
  since?: string
  /** When its work there was last saved to this server; absent before the first save. */
  saved_at?: string
  /** Why its newest save failed; `saved_at` stays at the last good one. */
  save_error?: string
}

/** `joined` until a super admin compares the fingerprint and picks one of the others. */
export type HostMode = 'joined' | 'named' | 'on' | 'off'

export interface HostReport {
  mem_total_bytes: number
  mem_available_bytes: number
  mem_floor_bytes: number
  stall_avg60: number
  stall_measured: boolean
  disk_total_bytes: number
  disk_free_bytes: number
  disk_floor_bytes: number
  cpu_count: number
  load1: number
  vms_awake: number
  vms_paused: number
  vms_frozen: number
  vms_saved: number
  kvm: boolean
  vm_host_error?: string
}

/** When an update applies: immediately, at the next idle moment, or never
 * (which clears the pending one). */
export type ServerUpdateWhen = 'now' | 'idle' | 'cancel'

/** server.update: what the call recorded. The version fields are empty for
 * a cancel. */
export interface ServerUpdateResult {
  status: 'applying' | 'scheduled' | 'cancelled'
  version?: string
  requested_by?: string
  requested_at?: string
  /** On a cancel: the release's build could not be recorded as declined, so the server may schedule it again by itself. */
  not_declined?: string
}

/** How far one update has got. `restarting` is the last frame the socket
 * carries: the server re-executes there and every connection drops. */
export type ServerUpdatePhase =
  | 'scheduled'
  | 'preflight'
  | 'applying'
  | 'restarting'
  | 'verifying'
  | 'applied'
  | 'failed'
  | 'rolled_back'
  | 'cancelled'
  /** An "off" server's prompt for a release: no update is in progress. */
  | 'available'

/** The server.update event payload: one moment of a self-update. */
export interface ServerUpdatePayload {
  phase: ServerUpdatePhase
  version?: string
  actor_id?: string
  /** The real error behind a failed or rolled_back phase. */
  detail?: string
  from_version?: string
  /** The automatic-updates setting behind a phase the server caused itself. */
  rule?: AutoUpdate
}


export interface AssistantNoticePayload {
  member_id: string
  /** Absent for a notice about no session, such as one of an export of sign-ins. */
  run_id?: string
  watch_id?: string
  kind: 'finished' | 'needs_input' | 'needs_approval' | 'needs_attention'
  title: string
  body: string
}

export interface SystemStatsParams {
  /** Only host samples taken after this Unix-millisecond time; 0 or absent returns the whole retained window. */
  since_ms?: number
}

export interface SystemHost {
  cpu_cores: number
  memory_total_bytes: number
  swap_total_bytes: number
  uptime_seconds: number
}

/** CPU figures are percent of all cores; rates are bytes per second; pressure is PSI "some avg10" and absent without /proc/pressure. */
export interface SystemSample {
  t_ms: number
  cpu_user: number
  cpu_system: number
  cpu_iowait: number
  cpu_steal: number
  memory_used_bytes: number
  memory_available_bytes: number
  memory_free_bytes: number
  swap_used_bytes: number
  load1: number
  load5: number
  load15: number
  net_rx_bps: number
  net_tx_bps: number
  disk_read_bps: number
  disk_write_bps: number
  pressure_cpu?: number
  pressure_memory?: number
  pressure_io?: number
}

export interface SystemContainer {
  /** `browser` is a run's browser sidecar and `owner_id` its run; `member` is that member's environment container. */
  owner_kind: 'run' | 'browser' | 'member'
  owner_id: string
  member_id: string
  workspace_id?: string
  title?: string
  status?: string
  /** Absent until two samples exist. */
  cpu_cores?: number
  /** Absent or 0 is unlimited. */
  cpu_limit_cores?: number
  cpu_throttled_percent?: number
  /** What runs inside the sandbox uses; `memory_limit_bytes` caps this. */
  memory_bytes: number
  /** What a sandbox's VM holds of the host's memory, its kernel and file cache included. Absent for a Docker container, whose `memory_bytes` is already that, or when the VM's cgroup could not be read. */
  host_memory_bytes?: number
  memory_limit_bytes: number
  pids: number
  pids_limit: number
  net_rx_bps?: number
  net_tx_bps?: number
  disk_read_bps?: number
  disk_write_bps?: number
}

/** Containers the caller may not see, plus Cloudfield containers with no run or member owner. */
export interface SystemOthers {
  containers: number
  cpu_cores: number
  memory_bytes: number
}

/** A reading, or why there is none; a missing reading is never zero. */
export interface ResourceMapAmount {
  value?: number
  unavailable?: 'not_measured' | 'no_reading' | 'read_failed'
}

/** CPU in cores, memory and disk in bytes. Only a complete reading under a team limit includes free capacity. */
export interface ResourceMapTotal {
  limit?: number
  used: number
  free?: number
  unavailable?: number
}

export interface ResourceMapPart {
  kind: 'parent' | 'helper' | 'shared'
  run_id?: string
  title?: string
  cpu: ResourceMapAmount
  memory: ResourceMapAmount
  disk: ResourceMapAmount
}

/** Only a `session` carries a run, title, workspace, state, marks and parts. */
export interface ResourceMapSession {
  kind: 'session' | 'hidden' | 'spare' | 'other'
  run_id?: string
  title?: string
  workspace_id?: string
  owner_id?: string
  state?: 'awake' | 'paused' | 'stopped'
  held?: boolean
  frozen?: boolean
  cpu: ResourceMapAmount
  memory: ResourceMapAmount
  disk: ResourceMapAmount
  parts?: ResourceMapPart[]
}

export interface ResourceMapResult {
  at_ms: number
  interval_ms: number
  cpu: ResourceMapTotal
  memory: ResourceMapTotal
  disk: ResourceMapTotal
  sessions: ResourceMapSession[]
}

export interface SystemStatsResult {
  interval_ms: number
  retention_ms: number
  host: SystemHost
  host_error?: string
  samples: SystemSample[]
  /** 0 or absent: containers not measured yet. */
  containers_at_ms?: number
  containers_error?: string
  containers: SystemContainer[]
  others?: SystemOthers
}

export interface SlackLink {
  user_id: string
  team_id: string
  linked_at: string
}

export interface SlackStatusResult {
  configured: boolean
  connected: boolean
  bot?: string
  team?: string
  error?: string
  link?: SlackLink
}

export interface ConnectorCode {
  url: string
  code: string
  expires_at: string
}

/** A remote MCP connector acting as the member (docs/connectors.md). */
export interface Connector {
  id: string
  member_id: string
  /** The OAuth client_id metadata URL, such as `https://chatgpt.com/...`; Claude Code's is on claude.ai and returns to a loopback port. */
  client_id?: string
  client_name: string
  redirect_host: string
  device_id?: string
  /** The connector URL it was authorized for: the edge's universal `<edge>/mcp` or the server's own `<edge>/mcp/<server id>`. */
  resource?: string
  scopes: string[]
  created_at: string
  last_used_at?: string
  /** Rolling refresh deadline. Older servers omit it. */
  expires_at?: string
  /** Set when the server's edge says the address of `resource` is retiring or retired. */
  notice?: ConnectorNotice
}

/** A member's past sign-in. Its id dismisses the record, never a live connector. */
export interface SignedOutConnector {
  id: string
  client_name: string
  redirect_host: string
  signed_out_at: string
  reason?: 'expired' | 'reused'
}

/**
 * What the server's edge says about the address a connector was added at:
 * `retiring` still works, `retired` no longer does. `url` is the
 * connector's path at the address the edge names instead, absent while
 * the server does not take connectors there or the notice came with the
 * edge's pin; `date`, YYYY-MM-DD, is text for people.
 */
export interface ConnectorNotice {
  state: 'retiring' | 'retired'
  url?: string
  date?: string
}

/**
 * connector.list: the member's connectors and how they add one. `url` is
 * the URL to add; `universal_url` the edge's one URL for every server,
 * which differs from `url` until the member links a GitHub account;
 * `universal_urls` that URL at every address of the edge, `universal_url`
 * among them; `sign_in` means the consent page takes the edge sign-in,
 * no code. `url` and `universal_url` avoid an address the edge names as
 * retiring or retired when it takes connectors at the replacement.
 */
export interface ConnectorList {
  connectors: Connector[]
  signed_out?: SignedOutConnector[]
  url?: string
  url_retired?: boolean
  universal_url?: string
  universal_urls?: string[]
  sign_in?: boolean
}

export interface SlackLinkResult {
  code: string
  expires_at: string
  bot?: string
  team?: string
}

export interface SlackUnlinkResult {
  link: SlackLink
  /** Why the link's last message, sent before it ended, did not reach Slack. */
  last_message_error?: string
}

/** member.device.revoke. */
export interface MemberDeviceResult {
  device: Device
  /** Why the last message of the Slack link a revoked device ended did not reach Slack. */
  slack_message_error?: string
}

/** What a watch follows (docs/watches.md). */
export type WatchTargetKind = 'run' | 'pr'

export interface WatchTarget {
  kind: WatchTargetKind
  run_id?: string
  /** owner/name */
  repo?: string
  number?: number
}

export type WatchCondition = 'needs_you' | 'finished' | 'pr_merged' | 'ci' | 'review' | 'merged' | 'closed'

export type WatchState = 'active' | 'paused' | 'error' | 'done' | 'expired'

export interface WatchObserved {
  summary: string
  run_status?: string
  activity?: string
  need?: string
  phase?: string
  pr_state?: string
  head_sha?: string
  checks?: { passed: number; failed: number; pending: number; cancelled?: number }
  review_state?: string
}

export type WatchDeliveryChannel = 'push' | 'in_app' | 'assistant' | 'relay'

/** pending: not sent yet, with why in detail. cleared: dropped unsent because its need was resolved first or its watch stayed paused. withdrawn: delivered, then replaced on the devices because its need ended. */
export type WatchDeliveryStatus = 'pending' | 'delivered' | 'no_destination' | 'disabled' | 'held_quiet_hours' | 'batched' | 'failed' | 'cleared' | 'withdrawn' | 'skipped'

export interface WatchDelivery {
  channel: WatchDeliveryChannel
  status: WatchDeliveryStatus
  detail?: string
  at: string
  /** The session a relay row writes to. */
  run_id?: string
}

export interface WatchNotification {
  id: string
  watch_id: string
  condition: WatchCondition
  title: string
  body: string
  link: string
  created_at: string
  deliveries: WatchDelivery[]
}

export interface Watch {
  id: string
  member_id: string
  workspace_id: string
  target: WatchTarget
  target_title: string
  conditions: WatchCondition[]
  state: WatchState
  error?: string
  label?: string
  source: 'dashboard' | 'assistant' | 'mcp'
  /** An assistant watch the member asked for too: it keeps notifying while they have the assistant off. */
  adopted?: boolean
  created_at: string
  updated_at: string
  expires_at: string
  last_check_at?: string
  next_check_at?: string
  observed: WatchObserved
  last_notification?: WatchNotification
  link: string
  /** Sessions each notice is written into. */
  relay_to?: string[]
}

export interface WatchCreateParams {
  target: WatchTarget
  conditions?: WatchCondition[]
  expires_at?: string
  label?: string
  source?: Watch['source']
  idempotency_key?: string
}

export interface WatchUpdateParams {
  watch_id: string
  paused?: boolean
  conditions?: WatchCondition[]
  expires_at?: string
  label?: string
}

export interface WatchListParams {
  state?: WatchState
  target_kind?: WatchTargetKind
  run_id?: string
}

/** watch.create and watch.update: the watch and one human line saying what it now does. */
export interface WatchResult {
  watch: Watch
  receipt: string
}

export interface WatchGetResult {
  watch: Watch
  notifications: WatchNotification[]
}

export type QuietHours = { start: string; end: string; tz: string }

/** blockers: only what needs you at once, the rest in a daily digest; batched: the rest every 30 minutes; all: everything at once. */
export type NotifyLevel = 'blockers' | 'batched' | 'all'

/** When the blockers level sends its daily digest: HH:MM in an IANA zone, UTC when empty. */
export interface NotifyDigest {
  at: string
  tz: string
}

export interface NotifyPrefs {
  /** Watch notices to Web Push devices. */
  push: boolean
  level: NotifyLevel
  digest: NotifyDigest
  quiet_hours?: QuietHours
  /** Read-only: where notices go now. */
  destinations: { push_devices: number }
}

/** notify.prefs.set replaces quiet_hours and keeps push, level and digest as they are when left out. */
export interface NotifyPrefsSetParams {
  push?: boolean
  level?: NotifyLevel
  digest?: NotifyDigest
  quiet_hours?: QuietHours
}

export interface WatchChangedPayload {
  watch_id: string
  member_id: string
  notification_id?: string
}

// Wire types of preference.* (internal/protocol/preference.go).

export type PreferenceSource = 'assistant' | 'settings' | 'import'

export interface Preference {
  id: string
  /** Absent: applies in all the member's workspaces. */
  workspace_id?: string
  text: string
  enabled: boolean
  source: PreferenceSource
  /** The assistant message the member said it in. */
  source_ref?: string
  created_at: string
  updated_at: string
  last_used_at?: string
}

export interface PreferenceListParams {
  workspace_id?: string
  query?: string
  include_disabled?: boolean
}

export interface PreferenceListResult {
  preferences: Preference[]
  /** The member's "use my preferences" setting. */
  enabled: boolean
}

/** Refused with "signed in as a different member" when it is not the caller. */
export interface PreferenceExpect {
  expected_member_id?: string
  /** Refused with "changed since you saw it" when the row's updated_at differs. */
  expected_updated_at?: string
}

export interface PreferenceAddParams {
  text: string
  workspace_id?: string
  expected_member_id?: string
}

export interface PreferenceUpdateParams extends PreferenceExpect {
  id: string
  text?: string
  workspace_id?: string
  clear_workspace?: boolean
  enabled?: boolean
}

export interface PreferenceResult {
  preference: Preference
  /** The row before the change. */
  previous?: Preference
}

export interface PreferenceDeleteResult {
  deleted: Preference
}

// Wire types of member.export and member.import (internal/protocol/export.go).

export type PortableSection = 'preferences' | 'notes' | 'recipe'

/** Every call names its sections, so the dry run shown and the file downloaded hold the same ones. */
export interface MemberExportParams {
  only: PortableSection[]
  /** The client shows the recipe. */
  recipe?: boolean
  dry_run?: boolean
}

export interface MemberExportResult {
  /** Absent on a dry run. */
  content_base64?: string
  size: number
  sha256?: string
  sections: PortableSection[]
  preferences: number
  notes: number
  note_workspaces: number
  /** The environment recipe, absent when the file holds none. */
  recipe?: { label: string; size: number }
  scan: { scanner: string; version: string }
  left_out: { item: string; reason: string }[]
  never_included: string[]
}

export interface MemberImportParams {
  content_base64: string
  /** A workspace name in the file to a workspace name or id here. */
  workspaces?: Record<string, string>
  /** Workspace names in the file, as the server reads them, whose items stay out; never also a key of `workspaces`. */
  leave_out?: string[]
  dry_run?: boolean
  /** A write sends its preview's plan; the server refuses it with -32003 if the plan changed. */
  plan?: string
  /** The client shows the file's recipe; without it the server lists the recipe as left alone. */
  recipe?: boolean
  /** On a write, the SHA-256 of the recipe the preview showed; without it the server leaves the recipe out. */
  recipe_sha256?: string
}

export interface MemberImportItem {
  /** Its place in the file, such as `note 2`. */
  item: string
  /** A preference as it would be saved. When the secret scanner flags the item, only item, outcome and reason are set. */
  text?: string
  /** The name here, after any mapping, with its id when it matched one. */
  workspace?: string
  workspace_id?: string
  kind?: string
  scope?: 'workspace' | 'member'
  files?: string[]
  enabled?: boolean
  pinned_for_me?: boolean
  /** The environment recipe (item `recipe`): where in the home it is written, its size and SHA-256. */
  path?: string
  size?: number
  sha256?: string
  outcome: 'add' | 'skip' | 'leave'
  reason?: string
  id?: string
}

export interface MemberImportResult {
  sha256: string
  /** The digest of the items as planned. */
  plan: string
  exported_at: string
  version: number
  items: MemberImportItem[]
  /** The file's sections this server does not know. */
  left_alone: string[]
  /** How many more such sections the secret scanner flags by name; never named. */
  left_alone_flagged?: number
}

/** member.signins.export (docs/local-gateway.md). The passphrase is never stored, logged or returned. */
export interface MemberSignInsExportParams {
  passphrase?: string
  dry_run?: boolean
  /** The dry run's; the server refuses an export whose sign-ins changed with -32003. */
  inventory?: string
  /** Under cloudfield gui, the link_key the dialog opened against; the gateway refuses a passphrase without it or bound to another link. */
  gateway_link?: string
}

export interface MemberSignIn {
  agent: string
  login: string
  kind: string
  /** What the server recorded, never proof of whose it is. */
  account?: string
  /** The vendor replaces it at each refresh, so it works on one server at a time. */
  moves?: boolean
  /** Fields of its file left out. */
  dropped?: number
}

export interface MemberSignInsExportResult {
  inventory: string
  /** Absent on a dry run. */
  content_base64?: string
  size?: number
  sha256?: string
  sign_ins: MemberSignIn[]
  left_out: { item: string; reason: string }[]
  never_included: string[]
  /** Why the Slack notice failed; the file was still returned. */
  slack_error?: string
  /** Why the assistant panel's notice failed; the file was still returned. */
  panel_error?: string
}

export interface MemberSignInsImportParams {
  content_base64: string
  passphrase: string
  dry_run?: boolean
  /** A write sends its preview's plan; the server refuses it with -32003 if the plan changed. */
  plan?: string
  /** As MemberSignInsExportParams.gateway_link. */
  gateway_link?: string
}

export interface MemberSignInImport {
  agent: string
  /** For Claude Code, the name it is added under. */
  login: string
  kind: string
  /** What the file says of its account, which nothing proves. */
  account?: string
  moves?: boolean
  outcome: 'add' | 'skip' | 'failed'
  reason?: string
}

export interface MemberSignInsImportResult {
  sha256: string
  plan: string
  exported_at: string
  format: number
  sign_ins: MemberSignInImport[]
  /** Agents of the file to sign in again here. */
  sign_in_again?: string[]
  slack_error?: string
  panel_error?: string
}

export interface AuditListParams {
  connector_id?: string
  method?: string
  /** Only the security entries. */
  security?: boolean
  /** Only the caller's own entries, also for an admin. */
  mine?: boolean
  limit?: number
  before?: number
}

export interface AuditEntry {
  seq: number
  at: string
  member_id: string
  via: 'dashboard' | 'cli' | 'connector' | 'assistant'
  connector_id?: string
  /** A sign-ins export or import from a cloudfield client: the release it gives. */
  client?: string
  method: string
  workspace_id?: string
  target?: string
  outcome: 'ok' | 'error'
  code?: number
  /** A security entry; absent from a server older than the filter, which cannot tell. */
  security?: boolean
}

export interface AuditListResult {
  entries: AuditEntry[]
  next_before?: number
}

/** The Linear issue a launch links its session to. */
export interface LinearLink {
  identifier: string
  url: string
}

export interface LinearStatus {
  connected: boolean
  name?: string
  organization?: string
  url_key?: string
  /** Set by the dashboard, never the server: linear.status failed. With connected true a key is saved and the read failed; without, nothing says a key exists. */
  error?: string
  /** Set by the dashboard with a saved key: Linear refused it, as opposed to Linear being unreachable. */
  refused?: boolean
}

export interface LinearTeam {
  key: string
  name: string
}

export interface LinearState {
  name: string
  type?: 'backlog' | 'unstarted' | 'started' | 'completed' | 'canceled' | string
  color?: string
}

/** `team`, `assignee` and `updated_at` are absent from a `linear.issue` read. */
export interface LinearIssue {
  identifier: string
  title: string
  url: string
  state: LinearState
  team?: LinearTeam
  assignee?: { name: string }
  updated_at?: string
}

/** A launch the server keeps because it has no memory or disk for it. It is
 * not a session until `state` is `started`, when `id` is its session's. */
export interface LaunchWaiting {
  id: string
  workspace_id: string
  harness: string
  task?: string
  state: 'waiting' | 'starting' | 'started' | 'cancelled' | 'expired' | 'refused'
  /** The server's last refusal, or why a launch that did not start ended. */
  refusal: string
  attempts: number
  /** Launches the server admitted while this one waited. */
  passed: number
  idempotency_key?: string
  created_at: string
  expires_at: string
  ended_at?: string
}

/** The `server.info` feature of a server that keeps launches with `wait`. */
export const launchWaitFeature = 'launch-wait'

/** The `server.info` feature of a server that holds a launch's limits to its own. */
export const launchLimitsFeature = 'launch-limits'

/** run.launch takes machine_id; without it a server drops the field and runs the session itself. */
export const machinesFeature = 'machines'

/** `machine_id` for this server itself. */
export const mainServer = 'server'

/** The `server.info` feature of a server that reports each session's sandbox and reopens any ended session with run.resume; an older one reopens only a session that kept its sandbox, with run.relaunch. */
export const sandboxFeature = 'sandbox'

/** The `server.info` feature of a server whose run.resume reopens an ended Background session as a Standard one; an older one refuses it. */
export const resumeBackgroundFeature = 'resume-background'

/** The `server.info` feature of a server that serves run.discard and marks a refusal whose checkout it keeps with `kept`. */
export const discardFeature = 'discard'

export const sessionCleanupFeature = 'session-cleanup'
export const sessionCleanupPreviewFeature = 'session-cleanup-preview'

export interface RunCleanupSession {
  id: string
  title: string
  last_used: string
  held_reason?: string
}

export interface RunCleanupList {
  revision: string
  /** Oldest first, including the server's tie-break for equal timestamps. */
  sessions: RunCleanupSession[]
}

export type RunCleanupSelection = { ids: string[] } | { target_bytes: number }

export interface RunCleanupEstimate {
  ids: string[]
  reclaimable_bytes: number
  review?: string
}

/** The `server.info` feature of a server that parks a checkout it could not verify and serves run.parks to the session's own member. */
export const parkedCheckoutsFeature = 'parked-checkouts'

/** One checkout the server keeps whole as a raw disk image. `manifest` names the exact image; an action sends it back. */
export interface ParkedCheckout {
  checkout: string
  /** The extra repository's name; absent for the session's own. */
  repo?: string
  manifest: string
  size: number
  sha256: string
  at: string
  reason: string
  /** False for an image no reader could open: Resume then starts from the session's branch. */
  readable: boolean
}

/** What run.parks answers: the parked checkouts of a session with no sandbox, and a release that waits on a park that did not finish. */
export interface RunParks {
  parked: ParkedCheckout[]
  /** `reason` is the server's own error for the park that did not finish, safe to show the session's member. */
  incomplete?: { retry_at?: string; retrying?: boolean; reason?: string }
}

/** The `server.info` feature of a server whose run.release frees an open session's sandbox; an older one refuses an open session. */
export const releaseFeature = 'release'
