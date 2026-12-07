// The wire shapes of the knowledge methods (internal/protocol/knowledge.go).

export type KnowledgeScope = 'workspace' | 'repository' | 'path' | 'member' | 'run'

export type KnowledgeState = 'proposed' | 'active' | 'superseded' | 'invalidated' | 'expired'

export interface KnowledgeItem {
  id: string
  type: string
  directive?: boolean
  workspace_id: string
  scope: KnowledgeScope
  scope_ref?: string
  state: KnowledgeState
  version: number
  /** The proposal's author, or the member who answers for an active item. */
  owner_id?: string
  expires_at?: string
  title: string
  body: string
  source: string
  author_id?: string
  run_id?: string
  approved_by?: string
  approved_at?: string
  created_at: string
  updated_at: string
}

export interface KnowledgeListResult {
  items: KnowledgeItem[]
}

export interface KnowledgeShowResult {
  item: KnowledgeItem
}

export interface KnowledgeItemResult {
  item: KnowledgeItem
}

/** knowledge.write and knowledge.propose; with `id`, the next version of that rule. */
export interface KnowledgeWriteParams {
  workspace_id: string
  type: 'rule'
  text: string
  id?: string
  expected_version?: number
  scope?: KnowledgeScope
  scope_ref?: string
  directive?: boolean
  expires_at?: string
}

export interface KnowledgeSupersedeParams {
  workspace_id: string
  id: string
  text: string
  directive?: boolean
  expires_at?: string
}
