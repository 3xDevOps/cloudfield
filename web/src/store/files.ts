import type { FileRead, FilesFindResult, FileTreeEntry } from '@/lib/types'
import type { SliceCreator } from '@/store/slice'

export interface FileTreeState {
  entries: FileTreeEntry[]
  loading?: boolean
  error?: string
}

export interface FileDocumentState extends FileRead {
  loading?: boolean
  error?: string
}

/**
 * A draft is deliberately kept outside persistedUi. It is the user's in-memory
 * working copy, together with the server revision it was based on. Keeping the
 * original content lets a save response that races with new typing preserve
 * the newer edits instead of marking them clean.
 */
export interface FileDraftState {
  content: string
  baseContent: string
  baseRevision: string
  saving?: boolean
  conflict?: boolean
  error?: string
}

export interface FileDiffState {
  patch: string
  truncated: boolean
  loading?: boolean
  error?: string
}

export interface WorkspaceFileTab {
  key: string
  kind: 'workspace'
  workspaceID: string
  runID: string
  repo?: string
  path: string
  label: string
  branch?: string
}

export interface HomeFileTab {
  key: string
  kind: 'home'
  path: string
  label: string
}

/** `preview`: a single click in the tree opened it, and the next one takes its place until it is pinned. */
export type FileTab = (WorkspaceFileTab | HomeFileTab) & { preview?: boolean }

/** The open tabs a member left on this browser; drafts are never kept. */
export interface SavedFileTabs {
  tabs: FileTab[]
  active: string | null
}

export interface FilesSlice {
  trees: Record<string, FileTreeState>
  documents: Record<string, FileDocumentState>
  drafts: Record<string, FileDraftState>
  fileDiffs: Record<string, FileDiffState>
  /** files.find answers, by the cache key of their location's root. */
  pathLists: Record<string, FilesFindResult>
  fileTabs: FileTab[]
  /** Each member's tabs on this browser, by identity key. */
  savedFileTabs: Record<string, SavedFileTabs>
  activeFileKey: string | null
  /** Every move and delete of a path since the last identity change. */
  pathMoves: PathMove[]
  /** Incremented whenever cached viewer data is invalidated. */
  filesEpoch: number
  /** Incremented only when the authenticated server/member changes. */
  identityEpoch: number
  /** What the Files page last browsed: `home`, `base:<workspace>` or `run:<run>`. */
  filesScope: string | null
  setFilesScope: (scope: string) => void
  /** Drops every file cache at an authenticated identity boundary. */
  resetFiles: () => void
  setTree: (key: string, patch: FileTreeState) => void
  invalidateTree: (key: string) => void
  /** Drops every listing whose key starts with `prefix`, so open folders are reread. */
  refreshTrees: (prefix: string) => void
  /** Carries the tabs, documents, drafts and listings of the path the key
   * `from` names, and of everything under it, to the path `to` names in the
   * same source. */
  movePath: (from: string, to: string) => void
  /** Closes the tabs of a deleted path and of everything under it, and drops
   * their documents, drafts and listings. */
  dropPath: (key: string) => void
  setDocument: (key: string, patch: FileDocumentState) => void
  /** Drops one cached document, so its editor reads it again. */
  invalidateDocument: (key: string) => void
  setPathList: (key: string, list: FilesFindResult) => void
  setDraft: (key: string, patch: Partial<FileDraftState> & { content: string }) => void
  updateDraft: (key: string, content: string) => void
  clearDraft: (key: string) => void
  /** A new `preview` tab takes the place of its location's previous preview;
   * `preview` false pins the tab, and left out keeps an open tab as it is. */
  openFileTab: (tab: FileTab, preview?: boolean) => void
  pinFileTab: (key: string) => void
  closeFileTab: (key: string) => void
  setActiveFileKey: (key: string | null) => void
  markDraftSaved: (
    key: string,
    capturedContent: string,
    result: FileRead,
  ) => void
  markDraftError: (key: string, error: string, conflict?: boolean) => void
  setFileDiff: (key: string, patch: FileDiffState) => void
  invalidateRun: (runID: string) => void
}

/** A collision-free cache key for one workspace/run/path request. */
export function filesKey(workspaceID: string, runID: string, path: string, repo = ''): string {
  return [workspaceID, runID, path, ...(repo ? [repo] : [])].join('\u0000')
}

const homePrefix = 'home\u0000'

/** A cache key for a path in the member's persistent home. */
export function homeKey(path: string): string {
  return homePrefix + path
}

/** The source a cache key belongs to, and the path it names there. */
function locate(key: string): { source: string; path: string } {
  if (key.startsWith(homePrefix)) return { source: homePrefix, path: key.slice(homePrefix.length) }
  const [workspaceID = '', runID = '', path = '', repo = ''] = key.split('\u0000')
  return { source: [workspaceID, runID, repo].join('\u0000'), path }
}

function keyAt(source: string, path: string): string {
  if (source === homePrefix) return homeKey(path)
  const [workspaceID = '', runID = '', repo] = source.split('\u0000')
  return filesKey(workspaceID, runID, path, repo)
}

/** Tabs the store can show: an entry of `value` with no usable tab list is dropped. */
export function normalizeSavedFileTabs(value: unknown): Record<string, SavedFileTabs> {
  if (!value || typeof value !== 'object') return {}
  const text = (field: unknown) => typeof field === 'string'
  const usable = (tab: Partial<WorkspaceFileTab> | Partial<HomeFileTab> | null) =>
    !!tab && text(tab.key) && text(tab.path) && text(tab.label) && (tab.kind === 'home' || (tab.kind === 'workspace' && text(tab.workspaceID) && text(tab.runID)))
  return Object.fromEntries(Object.entries(value).flatMap(([who, saved]: [string, Partial<SavedFileTabs> | null]) => {
    if (!Array.isArray(saved?.tabs)) return []
    const tabs = saved.tabs.filter(usable)
    return [[who, { tabs, active: tabs.some((tab) => tab.key === saved.active) ? saved.active! : null }]]
  }))
}

const unpinned = (tabs: FileTab[], key: string) =>
  tabs.some((tab) => tab.key === key && tab.preview) ? tabs.map((tab) => (tab.key === key ? { ...tab, preview: undefined } : tab)) : tabs

function belongsToRun(key: string, runID: string): boolean {
  return !key.startsWith(homePrefix) && key.split('\u0000', 3)[1] === runID
}

const within = (path: string, dir: string) => path === dir || path.startsWith(`${dir}/`)

/** Where a path lands when `from` becomes `to`: null when it is dropped,
 * because `from` was deleted or the path was a stale leftover under `to`. */
function relocate(path: string, from: string, to?: string): string | null {
  if (within(path, from)) return to === undefined ? null : to + path.slice(from.length)
  return to !== undefined && within(path, to) ? null : path
}

/** Where the path a key names lands when the path the key `from` names
 * becomes the one `to` names. Keys of other sources stay. */
function relocateKey(key: string, from: string, to?: string): string | null {
  const at = locate(key)
  const moved = locate(from)
  if (at.source !== moved.source) return key
  const path = relocate(at.path, moved.path, to === undefined ? undefined : locate(to).path)
  return path === null ? null : path === at.path ? key : keyAt(at.source, path)
}

/** Moves the entries under `from`. A moved entry that fails `carry` is left
 * behind instead. */
function relocateKeys<T>(values: Record<string, T>, from: string, to?: string, carry: (value: T) => boolean = () => true): Record<string, T> {
  const out: Record<string, T> = {}
  for (const [key, value] of Object.entries(values)) {
    const next = relocateKey(key, from, to)
    if (next === key) out[key] = value
    else if (next !== null && carry(value)) out[next] = value
  }
  return out
}

/** A listing or read in flight answers for the old path, so it is not moved
 * and its reader asks again at the new one. */
const settled = (value: { loading?: boolean }) => !value.loading

/** One rename, move, or (without `to`) delete, as cache keys of one source. */
export interface PathMove {
  from: string
  to?: string
}

/** Where the file a key named is after `moves`, or null once it is deleted.
 * A save that outlasts a rename settles there. */
export function followKey(moves: PathMove[], key: string): string | null {
  let at: string | null = key
  for (const move of moves) {
    at = relocateKey(at, move.from, move.to)
    if (at === null) return null
  }
  return at
}

function relocatePath(s: FilesSlice, from: string, to?: string): Partial<FilesSlice> {
  const fileTabs = s.fileTabs.flatMap((tab): FileTab[] => {
    const key = relocateKey(tab.key, from, to)
    return key === null ? [] : key === tab.key ? [tab] : [{ ...tab, key, path: locate(key).path }]
  })
  const active = s.activeFileKey === null ? null : relocateKey(s.activeFileKey, from, to)
  return {
    fileTabs,
    activeFileKey: s.activeFileKey === null ? null : active ?? fileTabs.at(-1)?.key ?? null,
    trees: relocateKeys(s.trees, from, to, settled),
    documents: relocateKeys(s.documents, from, to, settled),
    drafts: relocateKeys(s.drafts, from, to),
    pathMoves: [...s.pathMoves, { from, to }],
  }
}

/** Whether any file has an edit that is not saved yet. */
export function unsavedFiles(s: Pick<FilesSlice, 'drafts'>): boolean {
  return Object.values(s.drafts).some((draft) => draft.content !== draft.baseContent || draft.saving)
}

export const createFilesSlice: SliceCreator<FilesSlice> = (set) => ({
  trees: {},
  documents: {},
  drafts: {},
  fileDiffs: {},
  pathLists: {},
  fileTabs: [],
  savedFileTabs: {},
  activeFileKey: null,
  pathMoves: [],
  filesEpoch: 0,
  identityEpoch: 0,
  filesScope: null,
  setFilesScope: (filesScope) => set({ filesScope }),
  setTree: (key, patch) =>
    set((s) => ({ trees: { ...s.trees, [key]: { ...(s.trees[key] ?? { entries: [] }), ...patch } } })),
  invalidateTree: (key) =>
    set((s) => {
      if (!s.trees[key]) return s
      const trees = { ...s.trees }
      delete trees[key]
      return { trees }
    }),
  refreshTrees: (prefix) =>
    set((s) => ({
      trees: Object.fromEntries(Object.entries(s.trees).filter(([key]) => !key.startsWith(prefix))),
      pathLists: Object.fromEntries(Object.entries(s.pathLists).filter(([key]) => !key.startsWith(prefix))),
    })),
  movePath: (from, to) => set((s) => relocatePath(s, from, to)),
  dropPath: (key) => set((s) => relocatePath(s, key)),
  setDocument: (key, patch) =>
    set((s) => ({
      documents: {
        ...s.documents,
        [key]: {
          ...(s.documents[key] ?? {
            content: '',
            truncated: false,
            binary: false,
            size: 0,
            revision: '',
            writable: false,
          }),
          ...patch,
        },
      },
    })),
  invalidateDocument: (key) =>
    set((s) => {
      if (!s.documents[key]) return s
      const documents = { ...s.documents }
      delete documents[key]
      return { documents }
    }),
  setPathList: (key, list) => set((s) => ({ pathLists: { ...s.pathLists, [key]: list } })),
  setDraft: (key, patch) =>
    set((s) => {
      const document = s.documents[key]
      const previous = s.drafts[key]
      const baseContent = patch.baseContent ?? previous?.baseContent ?? document?.content ?? ''
      const baseRevision = patch.baseRevision ?? previous?.baseRevision ?? document?.revision ?? ''
      return {
        drafts: {
          ...s.drafts,
          [key]: {
            content: patch.content,
            baseContent,
            baseRevision,
            saving: patch.saving ?? previous?.saving,
            conflict: patch.conflict ?? previous?.conflict,
            error: 'error' in patch ? patch.error : previous?.error,
          },
        },
      }
    }),
  updateDraft: (key, content) =>
    set((s) => {
      const document = s.documents[key]
      const previous = s.drafts[key]
      const baseContent = previous?.baseContent ?? document?.content ?? ''
      const baseRevision = previous?.baseRevision ?? document?.revision ?? ''
      if (content === baseContent) {
        if (!previous) return s
        if (previous.saving) {
          return {
            drafts: {
              ...s.drafts,
              [key]: { ...previous, content },
            },
          }
        }
        const drafts = { ...s.drafts }
        delete drafts[key]
        return { drafts }
      }
      return {
        // Editing pins a preview tab.
        fileTabs: unpinned(s.fileTabs, key),
        drafts: {
          ...s.drafts,
          [key]: {
            content,
            baseContent,
            baseRevision,
            saving: previous?.saving,
            conflict: false,
            error: undefined,
          },
        },
      }
    }),
  clearDraft: (key) =>
    set((s) => {
      if (!s.drafts[key]) return s
      const drafts = { ...s.drafts }
      delete drafts[key]
      return { drafts }
    }),
  openFileTab: (tab, preview) =>
    set((s) => {
      const open = s.fileTabs.find((current) => current.key === tab.key)
      const replaced = !open && preview ? s.fileTabs.find((current) => current.preview && locate(current.key).source === locate(tab.key).source) : undefined
      const next: FileTab = { ...tab, preview: (open && preview !== false ? open.preview : preview) || undefined }
      const at = open ?? replaced
      return { fileTabs: at ? s.fileTabs.map((current) => (current === at ? next : current)) : [...s.fileTabs, next], activeFileKey: tab.key }
    }),
  pinFileTab: (key) => set((s) => ({ fileTabs: unpinned(s.fileTabs, key) })),
  closeFileTab: (key) =>
    set((s) => {
      const fileTabs = s.fileTabs.filter((tab) => tab.key !== key)
      return {
        fileTabs,
        activeFileKey:
          s.activeFileKey === key
            ? fileTabs.at(-1)?.key ?? null
            : s.activeFileKey,
      }
    }),
  setActiveFileKey: (key) => set({ activeFileKey: key }),
  markDraftSaved: (key, capturedContent, result) =>
    set((s) => {
      const draft = s.drafts[key]
      const documents = { ...s.documents, [key]: { ...result, loading: false, error: undefined } }
      if (!draft || draft.content === capturedContent) {
        if (!draft) return { documents }
        const drafts = { ...s.drafts }
        delete drafts[key]
        return { documents, drafts }
      }
      return {
        documents,
        drafts: {
          ...s.drafts,
          [key]: {
            ...draft,
            baseContent: capturedContent,
            baseRevision: result.revision,
            saving: false,
            conflict: false,
            error: undefined,
          },
        },
      }
    }),
  markDraftError: (key, error, conflict = false) =>
    set((s) => {
      const draft = s.drafts[key]
      if (!draft) return s
      return {
        drafts: {
          ...s.drafts,
          [key]: { ...draft, saving: false, conflict, error },
        },
      }
    }),
  setFileDiff: (key, patch) =>
    set((s) => ({
      fileDiffs: { ...s.fileDiffs, [key]: { ...(s.fileDiffs[key] ?? { patch: '', truncated: false }), ...patch } },
    })),
  invalidateRun: (runID) =>
    set((s) => ({
      trees: withoutRun(s.trees, runID),
      documents: withoutRun(s.documents, runID),
      fileDiffs: withoutRun(s.fileDiffs, runID),
      pathLists: withoutRun(s.pathLists, runID),
      filesEpoch: s.filesEpoch + 1,
    })),
  resetFiles: () =>
    set((s) => ({
      trees: {},
      documents: {},
      drafts: {},
      fileDiffs: {},
      pathLists: {},
      fileTabs: [],
      activeFileKey: null,
      pathMoves: [],
      filesEpoch: s.filesEpoch + 1,
      identityEpoch: s.identityEpoch + 1,
    })),
})

function withoutRun<T>(values: Record<string, T>, runID: string): Record<string, T> {
  return Object.fromEntries(Object.entries(values).filter(([key]) => !belongsToRun(key, runID)))
}
