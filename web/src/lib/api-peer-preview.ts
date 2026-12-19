import { call } from '@/lib/api'
import type { MemorySourceKind, MemoryWriter } from '@/lib/memory-types'

export const peerPreviewMethod = 'assistant.memory.peer_preview'

export interface PeerPreviewQuote {
  id: string
  version: number
  body: string
  source_kind: MemorySourceKind
  written_by: MemoryWriter
  updated_at: string
}

export function previewMemory(workspaceID: string, id: string, version: number, signal: AbortSignal) {
  return call<{ quote?: PeerPreviewQuote }>(peerPreviewMethod, {
    workspace_id: workspaceID, id, expected_version: version,
  }, signal)
}
