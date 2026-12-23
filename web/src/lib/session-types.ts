// Wire types of /ws/acp/{run} and run.acp.* (internal/protocol/acp.go).
// Clients skip item kinds they do not know.

import type { AssistantActionRecord } from '@/lib/assistant-types'

export type SessionItemKind =
  | 'message'
  | 'thought'
  | 'tool_call'
  | 'plan'
  | 'request'
  | 'mode_change'
  | 'config_options'
  | 'commands'
  | 'usage'
  | 'auth_status'
  | 'session_info'
  | 'notice'
  | 'turn_start'
  | 'turn_end'
  | 'background'
  | 'reset'
  | 'unwind'
  | 'files'
  | 'screen'
  | 'unknown'

/** One segment of a user or assistant message or a thought; segments with
 * the same message_id append, and the last has complete set. */
export interface SessionMessage {
  role: 'user' | 'assistant' | 'thought'
  message_id: string
  /** The Agent or Task tool call that launched the subagent that wrote it. */
  parent_id?: string
  text: string
  attachments?: SessionContent[]
  complete?: boolean
}

export interface SessionContent {
  type: string
  text?: string
  mime_type?: string
  uri?: string
  terminal_id?: string
}

/** One agent a Claude Code workflow launched. It has no transcript: this row is all it reports. */
export interface WorkflowAgent {
  index: number
  label: string
  /** The index of its phase; absent for phase 0. */
  phase?: number
  type?: string
  model?: string
  state: 'queued' | 'running' | 'done' | 'failed' | 'skipped'
  tool?: string
  tool_summary?: string
  prompt?: string
  result?: string
  error?: string
  tokens?: number
  tool_calls?: number
  started_at?: string
  duration_ms?: number
  cached?: boolean
  /** Set from the second attempt on. */
  attempt?: number
}

/** A workflow's progress. A call cut for the wire carries rows without previews or the name only; one before its first progress frame carries the name only. */
export interface WorkflowProgress {
  name?: string
  phases?: { index: number; title: string }[]
  agents?: WorkflowAgent[]
  logs?: string[]
  /** Agents past the server's row limit, in neither agents nor any count. */
  omitted?: number
}

/** A tool call snapshot: it replaces the previous one with the same id,
 * except output, which appends. */
export interface SessionToolCall {
  id: string
  /** The Agent or Task tool call that launched the subagent that made it. */
  parent_id?: string
  title: string
  tool_kind?: string
  /** The agent's own tool name, such as Claude Code's `Bash` or `Agent`. */
  tool_name?: string
  /** Set on a call that launches a subagent. */
  subagent?: { description?: string; type?: string }
  /** The Claude Code background task the call started; a later snapshot of
   * the call settles it. */
  task?: { id: string; type?: string; status: 'running' | 'completed' | 'failed' | 'stopped'; workflow?: WorkflowProgress }
  status?: string
  locations?: { path: string; line?: number }[]
  content?: SessionContent[]
  diffs?: { path: string; patch: string }[]
  raw_input?: unknown
  raw_output?: unknown
  output?: string
  output_bytes?: number
  exit_code?: number
}

/** Whose choice covers a session: its own, a session above it, or its owner's setting. */
export type AutoAllowFrom = 'session' | 'parent' | 'member'

export interface SessionOption {
  id: string
  name: string
  /** allow_once | allow_always | reject_once | reject_always, or empty. */
  kind?: string
}

/** Something the agent waits on a person for; logged when opened and again
 * when answered or cancelled. */
export interface SessionRequest {
  id: string
  kind: 'permission' | 'question' | 'link'
  title: string
  tool_call_id?: string
  options?: SessionOption[]
  schema?: unknown
  url?: string
  status: 'pending' | 'answered' | 'cancelled'
  answer?: string
  /** The ACP kind of the tool call a permission request is about, such as execute or switch_mode. */
  tool_kind?: string
  /** Set on a permission request Always allow answered without a person. */
  auto?: { by: string; from: AutoAllowFrom }
}

/** Context window tokens the agent last reported. */
export interface SessionUsage {
  used: number
  size: number
  cost?: number
  currency?: string
}

export interface SessionItem {
  seq: number
  epoch: number
  time: string
  turn: number
  kind: SessionItemKind
  /** The log itself holds a cut-down item. */
  truncated?: boolean
  agent_change?: { previous: string; harness: string; carry_context: boolean }
  message?: SessionMessage
  tool_call?: SessionToolCall
  plan?: { content: string; priority?: string; status?: string }[]
  plan_parent_id?: string
  request?: SessionRequest
  mode?: string
  config_options?: ConfigOption[]
  commands?: SessionCommand[]
  usage?: SessionUsage
  auth?: AuthStatusUpdate
  title?: string
  notice?: { severity: string; title: string; description?: string; action?: AssistantActionRecord }
  screen?: SessionScreen
  stop_reason?: string
  autonomous?: boolean
  origin?: string
  /** Takes the items from seq `from` up to this one out of the agent's conversation; with `undo`, takes back the unwind at `from`. `files` when it restored them too. */
  unwind?: { from: number; messages?: number; undo?: boolean; files?: object }
  tasks?: BackgroundTask[]
  follow_up?: boolean
  raw?: unknown
}

/** A screen the app draws from server records (internal/protocol/present.go
 * Screen). A later item with the same request_id replaces the state shown. */
export interface SessionScreen {
  request_id?: string
  kind: string
  state: string
  workspace_id: string
  /** The Assistant's words. */
  reason?: string
  /** The server's refusal. */
  refusal?: string
  rule_id?: string
  rule?: SessionScreenRule
  memory?: SessionScreenMemory
  /** recommend: its one question; order: its questions in order, each with its line in lines. */
  question_ids?: string[]
  lines?: string[]
  /** recommend: the option id, or 'none', and the question's version it was recommended at. */
  option?: string
  version?: number
  /** open: what the button opens, its label (empty: the target's own), and a pr target's link as the server read it. */
  target?: SessionScreenTarget
  label?: string
  url?: string
}

export interface SessionScreenTarget {
  kind: 'session' | 'pr' | 'page' | 'question'
  run?: string
  view?: string
  page?: string
  workspace?: string
  question?: string
}

/** What the rule chip shows: a saved rule's words and the server's
 * sentence. A parked request's chip carries only the context level that
 * parked it and why; its words are read with assistant.memory.rules.request.
 * On a judged chip the sentence is the nearest enforced rule's, offered as
 * Enforce this. */
export interface SessionScreenRule {
  words?: string
  sentence?: string
  enforcement?: string
  level?: string
  /** Why a parked request waits: 'level' (see level), 'temporary' or 'memory_off'. */
  parked_by?: string
}

export interface SessionScreenMemory {
  entry_id: string
  path: string
  version: number
  state: string
}

/** A live Claude Code background task; `holds` marks one the run waits for. */
export interface BackgroundTask {
  id: string
  type?: string
  description?: string
  holds?: boolean
}

/** After a reset the client drops what it holds. A truncated item was cut to
 * fit the wire; run.acp.item returns it whole. */
export interface SessionFrame {
  seq?: number
  item?: SessionItem
  truncated?: boolean
  reset?: boolean
  epoch?: number
}

export interface SessionHistory {
  frames: SessionFrame[]
  oldest_seq?: number
  truncated_before?: boolean
}

/** Snapshot of a live session sent in the /ws/acp ack. */
export interface SessionState {
  turn_in_flight: boolean
  background?: boolean
  tasks?: BackgroundTask[]
  queued: number
  pending: SessionRequest[]
  last_activity: string
  mode?: string
  config_options?: ConfigOption[]
  commands?: SessionCommand[]
  auth?: AuthStatusUpdate
  steering?: boolean
  prompt_images: boolean
  auth_methods?: AuthMethod[]
  agent_command?: string
  usage?: SessionUsage
  /** The main agent's latest to-do list. */
  plan?: SessionItem['plan']
}

export interface ConfigOption {
  id: string
  name: string
  description?: string
  category?: string
  type: 'select' | 'boolean' | string
  currentValue?: string | boolean
  options?: (ConfigValue | { group: string; name: string; options: ConfigValue[] })[]
}

export interface ConfigValue {
  value: string
  name: string
  description?: string
}

export interface SessionCommand {
  name: string
  description?: string
  input?: { hint?: string } | null
}

export interface AuthMethod {
  id: string
  name: string
  description?: string
  type?: string
  args?: string[]
}

export interface AuthStatusUpdate {
  authStatus?: { kind?: string; label?: string; detail?: string }
}

/** The /ws/acp header; write asks for the run's control lease. */
export interface SessionStreamRequest {
  after_seq: number
  write?: boolean
  control_session_id?: string
  control_generation?: number
  takeover?: boolean
  release_control?: boolean
}

export interface SessionStreamAck {
  ok: boolean
  seq: number
  replay: number
  oldest_seq?: number
  truncated_before?: boolean
  epoch: number
  live: boolean
  /** The launched session's agent has not started yet; the server holds a prompt sent now and delivers it once it has. */
  starting?: boolean
  state?: SessionState
  has_control: boolean
  control_session_id?: string
  control_generation?: number
  code?: number
  error?: string
  /** Names a refusal whose `error` is a sentence written for a person. */
  reason?: string
}

/** Carried by run.input.answer, run.acp.cancel and run.acp.set_option. */
export interface SessionLease {
  control_session_id: string
  control_generation: number
}
