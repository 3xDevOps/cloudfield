import { call } from '@/lib/api'
import type { PeerPreviewQuote } from '@/lib/api-peer-preview'

export const listSuggestionsMethod = 'assistant.memory.peer_suggestions'
export const resolveSuggestionMethod = 'assistant.memory.peer_resolve_suggestion'

export type SuggestionAction = 'share' | 'dismiss'

export interface ShareSuggestion {
  workspace_id: string
  topic: string
  quote: PeerPreviewQuote
}

export function peerSuggestions(workspaceID: string, signal: AbortSignal) {
  return call<{ suggestions: ShareSuggestion[] }>(listSuggestionsMethod, { workspace_id: workspaceID }, signal)
}

export function resolvePeerSuggestion(item: ShareSuggestion, action: SuggestionAction, signal: AbortSignal) {
  return call<unknown>(resolveSuggestionMethod, {
    workspace_id: item.workspace_id, id: item.quote.id, expected_version: item.quote.version, action,
  }, signal)
}
