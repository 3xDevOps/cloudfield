/** Wire types of `assistant.memory.rules.*`: the member's own rules, in their words. */

export type MemberRuleState = 'active' | 'superseded' | 'retired' | 'off'
export type MemberRuleEndedReason = '' | 'edit' | 'off' | 'undo' | 'lapsed' | 'lifted' | 'forgotten'
export type MemberRuleSource = 'message' | 'setup' | 'settings' | 'import'

/** `null` on an edit sets every workspace and all work. */
export interface MemberRuleScope {
  workspace?: string | null
  session_tree?: string | null
}

/** `at` is a date (`2026-12-19`) or a time, at most a year ahead. */
export interface MemberRuleUntil {
  at?: string
  event?: { kind: 'session_ended' | 'session_merged'; session: string }
}

export interface MemberRule {
  id: string
  /** Empty on a held rule and after its words were forgotten. */
  words: string
  /** A restriction kept after its words were forgotten, until the member lifts it. */
  held: boolean
  direction: 'narrow' | 'widen'
  enforcement: 'enforced' | 'judged'
  /** The server's sentence for an enforced rule or a hold, written from its predicate. */
  sentence?: string
  workspace_id?: string
  workspace_name?: string
  /** Scoped to a workspace the member no longer reaches; `workspace_name` is then absent. */
  unreached?: boolean
  /** A root session: the rule covers that session tree only. */
  work_id?: string
  work_name?: string
  until_at?: string
  /** `session_ended:<id>` or `session_merged:<id>`. */
  until_event?: string
  said_at: string
  source: MemberRuleSource
  reason?: string
  reason_by?: '' | 'person' | 'assistant'
  /** Calls the server asked about because of an enforced rule. */
  applied_count: number
  last_applied_at?: string
  state: MemberRuleState
  ended_reason: MemberRuleEndedReason
  /** Its end passed: retired with `ended_reason` `lapsed`. */
  lapsed: boolean
  /** Set by Remove on a lapsed rule; such a rule leaves the page. */
  reviewed_at?: string
  /** When a held rule's words were forgotten. */
  held_at?: string
  from_preference: boolean
  keeps_history: boolean
  /** Rows in its supersede chain, itself included. */
  versions: number
  /** The rules/ entry holding its words, which Forget of the words names; none on a held rule. */
  entry_id?: string
  entry_version?: number
  entry_path?: string
  created_at: string
  changed_at: string
  /** Approval rules (`assistant.rules` ids) this enforced narrowing asks before, though they would pass the call. */
  overrides?: string[]
}

export interface MemberRuleBudget {
  bytes: number
  limit: number
  /** Judged rules, not from preferences, that did not fit in what the Assistant always reads. */
  left_ids: string[]
}

export interface MemberRulesListParams {
  view?: 'active' | 'ended' | 'all'
  workspace_id?: string
}

export interface MemberRulesList {
  rules: MemberRule[]
  budget: MemberRuleBudget
}

export interface MemberRuleEvent {
  kind: 'saved' | 'edited' | 'off' | 'on' | 'undone' | 'lapsed' | 'held' | 'lifted' | 'dismissed'
  at: string
  via: string
  device?: string
}

export interface MemberRuleReadParams {
  id: string
}

export interface MemberRuleRead {
  rule: MemberRule
  /** The supersede chain both ways, oldest first, the rule itself included. */
  chain: MemberRule[]
  events: MemberRuleEvent[]
}

/** Typed on the page: always a judged narrowing. `merges` lists active judged rules the new one replaces.
 * From a rule chip: `request_id` and the `payload_hash` the chip showed save the parked request's stored body. */
/** A rule request as its chip shows it (internal/protocol/member_rule.go
 * RulesRequestResult): only a waiting one has words. */
export interface RuleRequest {
  request_id: string
  state: string
  words?: string
  reason?: string
  sentence?: string
  enforcement?: string
  payload_hash?: string
}

export interface MemberRuleAddParams {
  words?: string
  request_id?: string
  payload_hash?: string
  reason?: string
  scope?: MemberRuleScope
  until?: MemberRuleUntil
  merges?: string[]
}

export interface MemberRuleEditParams {
  id: string
  expected_changed_at: string
  words?: string
  reason?: string
  until?: MemberRuleUntil | null
  scope?: MemberRuleScope | null
  /** A rule request whose validated nearest predicate makes the rule enforced. */
  nearest_of?: string
  /** Drops the predicate: the rule becomes judged. */
  judged?: boolean
}

export interface MemberRuleStateParams {
  id: string
  state: 'active' | 'off'
  expected_changed_at: string
}

export interface MemberRuleResult {
  rule: MemberRule
}

export interface MemberRuleUndoResult {
  rule: MemberRule
  /** The rule the undone edit superseded, active again. */
  restored?: MemberRule
}
