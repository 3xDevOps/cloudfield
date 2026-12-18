/** The member's own memory, `assistant.memory.*`, as in internal/protocol/assistant_memory.go. Times are RFC 3339. */

export type MemoryKind = 'rule' | 'decision' | 'lesson' | 'procedure' | 'context' | 'promise' | 'private'
export type MemoryShare = 'private' | 'mine' | 'shareable'
export type MemoryState = 'active' | 'superseded' | 'retired' | 'quarantined'
export type MemoryWriter = 'person' | 'assistant' | 'server'
export type MemoryTrust = 'person' | 'server' | 'own' | 'team' | 'outside'
export type MemorySourceKind = 'message' | 'question' | 'card' | 'grant' | 'session' | 'lookup' | 'setup' | 'import' | 'settings' | 'wake'

export interface MemoryEntry {
  id: string
  /** `<folder>/<slug>.md`. */
  path: string
  kind: MemoryKind
  /** Rules only. */
  effect?: 'enforced' | 'judged'
  rule_id?: string
  /** Absent: all the member's workspaces. */
  workspace_id?: string
  /** Scoped to a workspace the member no longer reaches; not loaded. */
  unreached?: boolean
  share: MemoryShare
  state: MemoryState
  written_by: MemoryWriter
  /** `<kind>:<ref>`, or the kind alone, such as `settings`. */
  source: string
  trust: MemoryTrust
  confirmed: boolean
  touched_private?: boolean
  person_only?: boolean
  reason?: string
  reason_by?: 'person' | 'assistant'
  /** A date, YYYY-MM-DD, or `session_ended:<run id>` or `session_merged:<run id>`. */
  until?: string
  supersedes?: string
  superseded_by?: string
  version: number
  /** The whole body on `read`; at most 2 KiB on `list`. */
  body: string
  use_count?: number
  said_at?: string
  kept_at?: string
  last_used_at?: string
  created_at: string
  updated_at: string
  // The page fills these from the successor's read and the newest version; a retire by the Assistant or the server leaves retired_why unset.
  superseded_by_path?: string
  retired_why?: 'expired' | 'removed'
}

export interface MemoryFolder {
  /** A folder name such as `lessons`, without the slash. */
  folder: string
  active: number
  quarantined: number
  retired: number
  superseded: number
}

export interface MemoryLimits {
  active: number
  active_limit: number
  bytes: number
  bytes_limit: number
  quarantined: number
  quarantined_limit: number
}

export interface MemoryListParams {
  /** A folder name such as `lessons`, without the slash. */
  folder?: string
  state?: MemoryState
  workspace_id?: string
  page?: string
}

/** With no `folder`: `folders`, `limits` and `review`. With one: `entries` and `next_page`. */
export interface MemoryListResult {
  folders?: MemoryFolder[]
  limits?: MemoryLimits
  /** Active entries unused for 60 days. */
  review?: number
  entries?: MemoryEntry[]
  next_page?: string
}

export type MemoryAddress = { path: string; id?: never } | { id: string; path?: never }

export interface MemoryReadResult {
  entry: MemoryEntry
  /** The entry rendered with its header. */
  markdown: string
}

export interface MemoryVersion {
  version: number
  change: string
  body: string
  reason?: string
  reason_by?: 'person' | 'assistant'
  state: MemoryState
  share: MemoryShare
  written_by: MemoryWriter
  source: string
  trust: MemoryTrust
  touched_private?: boolean
  workspace_id?: string
  until?: string
  changed_by: string
  created_at: string
}

/** Every version, newest first; with `from` and `to`, `patch` is a unified diff between them. */
export interface MemoryHistoryResult {
  id: string
  path: string
  versions: MemoryVersion[]
  patch?: string
}

export type MemoryEditParams =
  | { id: string; body: string; expected_version: number }
  | { path: string; body: string; expected_version: 0 }

export interface MemoryEntryResult {
  entry: MemoryEntry
}

export interface MemoryChangeParams {
  id: string
  expected_version: number
}

export interface MemoryForgetParams extends MemoryChangeParams {
  /** False returns what goes and changes nothing. */
  confirm: boolean
}

export interface MemoryForgetPreview {
  /** The entry and those it superseded or was superseded by. */
  entries: number
  versions: number
  search_rows: number
  /** A rule's wordings from before each Edit. */
  earlier_wordings?: number
  effect?: 'enforced' | 'judged'
  /** An enforced narrowing keeps its restriction as a hold. */
  keeps_restriction?: boolean
  shareable?: boolean
}

export interface MemoryForgetResult {
  preview?: MemoryForgetPreview
  /** The ids purged. */
  forgotten?: string[]
}

export interface MemoryShareParams extends MemoryChangeParams {
  share: Exclude<MemoryShare, 'private'>
}

export interface MemoryReviewParams extends MemoryChangeParams {
  action: 'keep' | 'retire'
}

export interface MemorySearchParams {
  query: string
  folder?: string
  state?: MemoryState
  /** At most 20. */
  limit?: number
  cursor?: string
}

export interface MemorySearchResult {
  entries: MemoryEntry[]
  cursor?: string
}

/** One Markdown file of the member's memory folder, at `<folder>/<slug>.md`. */
export interface MemoryFile {
  path: string
  content: string
}

export interface MemoryExportResult {
  files: MemoryFile[]
  private: boolean
  at: string
}

export interface MemoryPushParams {
  files: MemoryFile[]
  dry_run?: boolean
  /** The preview's plan; required to write. */
  plan?: string
  /** Refuses the push when another member is signed in. */
  expected_member_id?: string
}

export type MemoryPushOutcome = 'unchanged' | 'edit' | 'new' | 'refused'

export interface MemoryPushItem {
  path: string
  outcome: MemoryPushOutcome
  id?: string
  from_version?: number
  /** The unified diff of an edit. */
  patch?: string
  reason?: string
}

export interface MemoryPushResult {
  items: MemoryPushItem[]
  plan: string
  written: boolean
}
