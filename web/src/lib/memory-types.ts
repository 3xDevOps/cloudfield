/** The member's own memory, `assistant.memory.*`. Times are RFC 3339. */

export type MemoryKind = 'rule' | 'decision' | 'lesson' | 'procedure' | 'context' | 'promise' | 'private'
export type MemoryShare = 'private' | 'mine' | 'shareable'
export type MemoryState = 'active' | 'superseded' | 'retired' | 'quarantined'
export type MemoryWriter = 'person' | 'assistant' | 'server'
export type MemoryTrust = 'person' | 'server' | 'own' | 'team' | 'outside'
export type MemorySourceKind = 'message' | 'question' | 'card' | 'grant' | 'session' | 'lookup' | 'setup' | 'import' | 'settings' | 'wake'

export interface MemoryEntry {
  id: string
  /** `<folder>/<slug>.md`; `log/<date>.md` and `team/<workspace>/<note>` are shown, never stored. */
  path: string
  kind: MemoryKind
  /** Rules only. */
  effect?: 'enforced' | 'judged'
  /** Absent: all the member's workspaces. */
  workspace_id?: string
  share: MemoryShare
  state: MemoryState
  written_by: MemoryWriter
  source_kind: MemorySourceKind
  source_ref?: string
  /** The session's title for a `session` source, or what a quarantined entry read, such as "a pull request comment on #421". */
  source_title?: string
  trust: MemoryTrust
  confirmed: boolean
  touched_private?: boolean
  person_only?: boolean
  kept_at?: string
  said_at?: string
  reason?: string
  reason_by?: 'person' | 'assistant'
  until_at?: string
  /** `session_ended:<id>` or `session_merged:<id>`, with `until_title` the words the page shows. */
  until_event?: string
  until_title?: string
  supersedes?: string
  superseded_by?: string
  /** The path of the entry that superseded this one. */
  superseded_by_path?: string
  /** Why a retired entry is retired. */
  retired_why?: 'expired' | 'removed'
  version: number
  /** The whole body on `read`; at most 2 KiB on `list`. */
  body: string
  use_count: number
  last_used_at?: string
  created_at: string
  updated_at: string
  /** On the Keep or remove list only. */
  review_reason?: MemoryReviewReason
  /** Team notes only. */
  author?: string
}

export type MemoryReviewReason =
  | { kind: 'unused'; days: number }
  | { kind: 'overruled' }
  | { kind: 'duplicate'; path: string }

export interface MemoryFolderCount {
  /** `rules/`, `decisions/`, …, `log/`, or `team/<workspace>/`. */
  folder: string
  /** Active entries; days for `log/`. */
  count: number
  /** `team/` only. */
  workspace_id?: string
  workspace_name?: string
}

export interface MemoryLimits {
  entries: number
  entries_max: number
  bytes: number
  bytes_max: number
  quarantined: number
  quarantined_max: number
}

/** `folder` is a folder path, `:quarantined` or `:review`. */
export interface MemoryListParams {
  folder?: string
  state?: MemoryState
  workspace_id?: string
  page?: string
}

/** With no `folder`: `folders`, `quarantined`, `review` and `limits`. With one: `entries`, newest change first. */
export interface MemoryListResult {
  folders?: MemoryFolderCount[]
  quarantined?: number
  review?: number
  limits?: MemoryLimits
  entries?: MemoryEntry[]
  next_page?: string
}

export type MemoryAddress = { path: string; id?: never } | { id: string; path?: never }

export interface MemoryReadResult {
  entry: MemoryEntry
}

export interface MemoryVersion {
  version: number
  at: string
  /** Who made this change. */
  changed_by: MemoryWriter
  body: string
}

export interface MemoryHistoryResult {
  versions: MemoryVersion[]
  /** With `from` and `to`: a unified diff starting `diff --git a/<path> b/<path>`. */
  patch?: string
}

export type MemoryEditParams =
  | { id: string; body: string; expected_version: number }
  | { path: string; body: string; expected_version: 0 }

export interface MemoryEntryResult {
  entry: MemoryEntry
}

export interface MemoryForgetParams {
  id: string
  expected_version: number
  /** False returns what goes and changes nothing. */
  confirm: boolean
}

export interface MemoryForgetResult {
  /** Versions of every entry the forget removes. */
  versions: number
  /** A narrowing rule's restriction stays as a hold. */
  hold?: boolean
  /** A rule's earlier wordings, from before each Edit. */
  earlier_wordings?: number
  shareable?: boolean
  forgotten?: boolean
}

export interface MemorySearchParams {
  query: string
  folder?: string
  state?: MemoryState
  limit: number
  cursor?: string
}

export interface MemorySearchHit {
  kind: 'entry' | 'conversation' | 'question'
  /** The entry id, the conversation message id or the question id. */
  id: string
  path?: string
  /** For a question: its session's title. */
  session_title?: string
  at: string
  excerpt: string
  /** Ranges of `excerpt`, in UTF-16 code units, that matched, as [start, end). */
  matches?: [number, number][]
  state: MemoryState | 'answered'
  trust: MemoryTrust
  share?: MemoryShare
}

export interface MemorySearchResult {
  hits: MemorySearchHit[]
  next_cursor?: string
}
