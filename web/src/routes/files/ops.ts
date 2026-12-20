import { androidShell } from '@/lib/android-push'
import { type Api, ApiError } from '@/lib/api'
import { allowed } from '@/lib/permissions'
import { branchLabel } from '@/lib/repos'
import type { FileDownload, FileRead, FilesFindResult, FilesSearchResult, FileTreeEntry } from '@/lib/types'
import { type FileSource, isLiveRun, sourceKey, tildePath, type WorkspaceSource } from '@/routes/files/sources'
import { useStore } from '@/store'
import { useCapability, useSelf } from '@/store/hooks'

export interface FileOps {
  source: FileSource
  rootLabel: string
  key: (path: string) => string
  shown: (path: string) => string
  can: {
    create: boolean
    /** 'pending': a session folder exists only once a file is written into it. */
    mkdir: 'server' | 'pending' | false
    upload: boolean
    overwrite: boolean
    rename: boolean
    remove: boolean
    download: boolean
  }
  list(path: string): Promise<FileTreeEntry[]>
  /** An empty revision creates the file. */
  write(path: string, content: string, revision: string): Promise<FileRead>
  download(path: string): Promise<FileDownload>
  upload?(path: string, base64: string, overwrite: boolean, signal?: AbortSignal): Promise<unknown>
  mkdir?(path: string): Promise<unknown>
  /** Also moves: missing parents of `to` are made, and an existing `to` is refused. */
  rename?(from: string, to: string): Promise<unknown>
  remove?(path: string): Promise<unknown>
  /** Every file path of the location, for a quick open; with search, on a server that serves both. */
  find?(): Promise<FilesFindResult>
  search?(query: string, options: SearchOptions, signal?: AbortSignal): Promise<FilesSearchResult>
  refresh(): void
  changed(dirs: string[]): void
}

export interface SearchOptions {
  regex: boolean
  caseSensitive: boolean
}

type Shared = Pick<FileOps, 'source' | 'key' | 'changed'>

function homeOps(shared: Shared, client: Api, download: boolean): FileOps {
  return {
    ...shared,
    rootLabel: 'My files',
    shown: tildePath,
    can: { create: true, mkdir: 'server', upload: true, overwrite: true, rename: true, remove: true, download },
    list: (path) => client.homeTree(path).then((result) => result.entries),
    write: (path, content, revision) => client.homeWrite({ path, content, revision }),
    download: client.homeDownload,
    upload: client.homeUpload,
    mkdir: client.homeMkdir,
    // home.rename makes no folders: when `to` lacks some, they are made and the rename asked again.
    rename: (from, to) =>
      client.homeRename(from, to).catch(async (err) => {
        if (!(err instanceof ApiError && err.status === 404)) throw err
        const parts = to.split('/')
        for (let end = 1; end < parts.length; end++) {
          await client.homeMkdir(parts.slice(0, end).join('/')).catch((made) => {
            if (!(made instanceof ApiError && made.status === 409)) throw made
          })
        }
        return client.homeRename(from, to)
      }),
    remove: client.homeRemove,
    refresh: () => useStore.getState().refreshTrees(shared.key('')),
  }
}

function baseOps(shared: Shared, source: WorkspaceSource, client: Api, rootLabel: string, can: Pick<FileOps['can'], 'download'>, searches: boolean): FileOps {
  const at = { workspace_id: source.workspaceID, ...(source.runID ? { run_id: source.runID } : {}), ...(source.repo ? { repo: source.repo } : {}) }
  return {
    ...shared,
    ...(searches && {
      find: () => client.filesFind(at),
      search: (query, { regex, caseSensitive }, signal) => client.filesSearch({ ...at, query, ...(regex && { regex }), ...(caseSensitive && { case_sensitive: caseSensitive }) }, signal),
    }),
    rootLabel,
    shown: (path) => path,
    can: { create: false, mkdir: false, upload: false, overwrite: false, rename: false, remove: false, ...can },
    list: (path) => client.filesTree({ ...at, path }).then((result) => result.entries),
    write: (path, content, revision) => client.filesWrite({ ...at, path, content, revision }),
    download: (path) => client.filesDownload({ ...at, path }),
    refresh: () => useStore.getState().refreshTrees(shared.key('')),
  }
}

function runOps(shared: Shared, source: WorkspaceSource, client: Api, rootLabel: string, can: FileOps['can'], searches: boolean): FileOps {
  const at = { workspace_id: source.workspaceID, run_id: source.runID, ...(source.repo ? { repo: source.repo } : {}) }
  return {
    ...baseOps(shared, source, client, rootLabel, can, searches),
    upload: (path, base64, overwrite, signal) => client.filesUpload({ ...at, path, content_base64: base64, ...(overwrite ? { overwrite } : {}) }, signal),
    rename: (from, to) => client.filesRename({ ...at, from, to }),
    remove: (path) => client.filesRemove({ ...at, path }),
    refresh: () => useStore.getState().invalidateRun(source.runID),
  }
}

export function useFileOps(source: FileSource, client: Api): FileOps {
  const cap = useCapability()
  const workspaceID = source.kind === 'workspace' ? source.workspaceID : undefined
  const runID = source.kind === 'workspace' ? source.runID : ''
  const self = useSelf(workspaceID)
  const run = useStore((s) => (runID ? s.runs[runID] : undefined))
  const workspace = useStore((s) => (workspaceID ? s.workspaces[workspaceID] : undefined))
  // Every gateway lists "*", which hasMethod matches; only the server feature tells an older server apart.
  const fileOps = useStore((s) => s.info?.features?.includes('file-ops') ?? false) && cap.hasMethod('files.ops')
  const searches = useStore((s) => s.info?.features?.includes('file-search') ?? false) && cap.hasMethod('files.search')
  // The Android app saves no blob downloads.
  const saves = !androidShell()
  const download = fileOps && saves
  const key = (path: string) => sourceKey(source, path)
  const shared: Shared = { source, key, changed: (dirs) => dirs.forEach((dir) => useStore.getState().invalidateTree(key(dir))) }
  if (source.kind === 'home') return homeOps(shared, client, saves)
  if (!runID) {
    const branch = source.branch ?? workspace?.base_branch ?? source.label
    return baseOps(shared, source, client, `${branch} (base branch)`, { download }, searches)
  }
  const steer = run !== undefined && isLiveRun(run) &&
    allowed('steer', self, { owner: run.member_id, protected: run.protected, steerOthers: workspace?.steer_others })
  const write = steer && cap.hasMethod('files.write')
  const checkout = source.repo ? run?.repos?.find((repo) => repo.workspace_id === source.repo) : run
  return runOps(shared, source, client, checkout ? branchLabel(checkout) : source.branch ?? source.label, {
    create: write,
    mkdir: write && 'pending',
    upload: steer && cap.hasMethod('files.upload'),
    overwrite: steer && fileOps,
    rename: steer && fileOps,
    remove: steer && fileOps,
    download,
  }, searches)
}
