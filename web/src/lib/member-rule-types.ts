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

/** A call held now because of a rule: always an approval card in M. */
export interface MemberRuleWaitingItem {
  kind: 'card'
  id: string
  run_id?: string
  workspace_id?: string
  since: string
}

export interface MemberRuleWaiting {
  count: number
  oldest_at: string
  items: MemberRuleWaitingItem[]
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
  /** A judged rule's uses from the record of rules used; absent while that record names none. */
  used_count?: number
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
  /** Approval rule ids an enforced narrowing overrides. */
  overrides?: string[]
  waiting?: MemberRuleWaiting
  created_at: string
  changed_at: string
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
}

export interface MemberRuleReadParams {
  id: string
  from?: string
  to?: string
}

export interface MemberRuleRead {
  rule: MemberRule
  /** The supersede chain both ways, oldest first, the rule itself included. */
  chain: MemberRule[]
  events: MemberRuleEvent[]
  /** With `from` and `to`: a unified diff of the two versions' words. */
  patch?: string
}

/** Typed on the page: always a judged narrowing. `merges` lists active judged rules the new one replaces. */
export interface MemberRuleAddParams {
  words: string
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
