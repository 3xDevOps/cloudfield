import type {
  MemoryAddress,
  MemoryEditParams,
  MemoryEntryResult,
  MemoryForgetParams,
  MemoryForgetResult,
  MemoryHistoryResult,
  MemoryListParams,
  MemoryListResult,
  MemoryReadResult,
  MemorySearchParams,
  MemorySearchResult,
  MemoryShare,
} from '@/lib/memory-types'

type Call = <T>(method: string, params?: unknown) => Promise<T>

/** Every change names the entry's id and the version shown; only adding names a path. */
export function memoryMethods(call: Call) {
  return {
    assistantMemoryList: (params: MemoryListParams = {}) => call<MemoryListResult>('assistant.memory.list', params),
    assistantMemoryRead: (params: MemoryAddress & { version?: number }) => call<MemoryReadResult>('assistant.memory.read', params),
    assistantMemoryHistory: (params: MemoryAddress & { from?: number; to?: number }) => call<MemoryHistoryResult>('assistant.memory.history', params),
    assistantMemoryEdit: (params: MemoryEditParams) => call<MemoryEntryResult>('assistant.memory.edit', params),
    assistantMemoryReview: (params: { id: string; action: 'keep' | 'retire'; expected_version: number }) => call<MemoryEntryResult>('assistant.memory.review', params),
    assistantMemoryForget: (params: MemoryForgetParams) => call<MemoryForgetResult>('assistant.memory.forget', params),
    assistantMemoryShare: (params: { id: string; share: Exclude<MemoryShare, 'private'>; expected_version: number }) => call<MemoryEntryResult>('assistant.memory.share', params),
    assistantMemoryQuarantineKeep: (params: { id: string; expected_version: number }) => call<MemoryEntryResult>('assistant.memory.quarantine_keep', params),
    assistantMemoryQuarantineDrop: (params: { id: string; expected_version: number }) => call<MemoryForgetResult>('assistant.memory.quarantine_drop', params),
    assistantMemorySearch: (params: MemorySearchParams) => call<MemorySearchResult>('assistant.memory.search', params),
  }
}
