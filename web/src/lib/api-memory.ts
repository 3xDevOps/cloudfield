import type {
  MemoryAddress,
  MemoryChangeParams,
  MemoryEditParams,
  MemoryEntryResult,
  MemoryExportResult,
  MemoryForgetParams,
  MemoryForgetResult,
  MemoryHistoryResult,
  MemoryListParams,
  MemoryListResult,
  MemoryPushParams,
  MemoryPushResult,
  MemoryReadResult,
  MemoryReviewParams,
  MemorySearchParams,
  MemorySearchResult,
  MemoryShareParams,
} from '@/lib/memory-types'

type Call = <T>(method: string, params?: unknown) => Promise<T>

/** Every change names the entry's id and the version shown; only adding names a path. */
export function memoryMethods(call: Call) {
  return {
    assistantMemoryList: (params: MemoryListParams = {}) => call<MemoryListResult>('assistant.memory.list', params),
    assistantMemoryRead: (params: MemoryAddress) => call<MemoryReadResult>('assistant.memory.read', params),
    assistantMemoryHistory: (params: MemoryAddress & { from?: number; to?: number }) => call<MemoryHistoryResult>('assistant.memory.history', params),
    assistantMemoryEdit: (params: MemoryEditParams) => call<MemoryEntryResult>('assistant.memory.edit', params),
    assistantMemoryReview: (params: MemoryReviewParams) => call<MemoryEntryResult>('assistant.memory.review', params),
    assistantMemoryForget: (params: MemoryForgetParams) => call<MemoryForgetResult>('assistant.memory.forget', params),
    assistantMemoryShare: (params: MemoryShareParams) => call<MemoryEntryResult & { refresh?: boolean }>('assistant.memory.share', params),
    assistantMemoryQuarantineKeep: (params: MemoryChangeParams) => call<MemoryEntryResult>('assistant.memory.quarantine_keep', params),
    assistantMemoryQuarantineDrop: (params: MemoryChangeParams) => call<MemoryForgetResult>('assistant.memory.quarantine_drop', params),
    assistantMemorySearch: (params: MemorySearchParams) => call<MemorySearchResult>('assistant.memory.search', params),
    assistantMemoryUndo: (params: { id: string; version: number }) => call<MemoryEntryResult>('assistant.memory.undo', params),
    assistantMemoryExport: (params: { private?: boolean } = {}) => call<MemoryExportResult>('assistant.memory.export', params),
    assistantMemoryPush: (params: MemoryPushParams) => call<MemoryPushResult>('assistant.memory.push', params),
  }
}
