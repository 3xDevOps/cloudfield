import { useEffect, useState } from 'react'
import { useShallow } from 'zustand/react/shallow'
import { ViewHeader } from '@/components/view-header'
import { api, type Api } from '@/lib/api'
import { branchLabel } from '@/lib/repos'
import { runLabel } from '@/lib/status'
import type { ViewerMode } from '@/routes/files/editor'
import { Explorer } from '@/routes/files/explorer'
import { ExplorerProvider } from '@/routes/files/explorer-provider'
import { type Scope, scopeID, ScopePicker } from '@/routes/files/explorer-scope'
import type { FileTarget } from '@/routes/files/paths'
import { touchedPaths, TreeExpansion } from '@/routes/files/explorer-state'
import { FileEditor } from '@/routes/files/lazy-editor'
import { useFileOps } from '@/routes/files/ops'
import { closeTab, FilesPane } from '@/routes/files/pane'
import { type FileSource, fileTabFromSource, fileTabToSelection, homeSource, isLiveRun, sourceKey } from '@/routes/files/sources'
import { registerRoute, type RouteProps } from '@/routes/registry'
import { OpenInEditorButton } from '@/routes/run/open-in-editor'
import { useStore } from '@/store'
import { useCapability } from '@/store/hooks'

const homeScope: Scope = { id: 'home', source: homeSource, label: 'My files', detail: 'Private to you, shared by all your sessions', group: 'Personal' }

export function FilesRoute({ params, client = api }: RouteProps & { client?: Api }) {
  const workspaces = useStore(useShallow((s) => Object.values(s.workspaces)))
  const liveRuns = useStore(useShallow((s) => Object.values(s.runs).filter(isLiveRun)))
  const filesEpoch = useStore((s) => s.filesEpoch)
  const identityKey = useStore((s) => s.identityKey)
  const fileTabs = useStore((s) => s.fileTabs)
  const activeFileKey = useStore((s) => s.activeFileKey)
  const openFileTab = useStore((s) => s.openFileTab)
  const setActiveFileKey = useStore((s) => s.setActiveFileKey)
  const filesScope = useStore((s) => s.filesScope)
  const setFilesScope = useStore((s) => s.setFilesScope)
  const activeWorkspace = useStore((s) => s.activeWorkspace)
  const capabilities = useCapability()
  const [mode, setMode] = useState<ViewerMode>('file')
  const [browsing, setBrowsing] = useState(false)
  const [reveal, setReveal] = useState<{ key: string; target: FileTarget } | null>(null)

  useEffect(() => {
    setBrowsing(false)
  }, [identityKey])

  useEffect(() => {
    if (params.home) setFilesScope('home')
  }, [params, setFilesScope])

  const tabs = fileTabs.map(fileTabToSelection)
  const selection = tabs.find((tab) => sourceKey(tab, tab.path) === activeFileKey) ?? null

  useEffect(() => {
    if (activeFileKey && tabs.some((tab) => sourceKey(tab, tab.path) === activeFileKey)) return
    const last = tabs.at(-1)
    const nextKey = last ? sourceKey(last, last.path) : null
    if (nextKey !== activeFileKey) setActiveFileKey(nextKey)
  }, [activeFileKey, setActiveFileKey, tabs])

  const canBrowseWorkspaces = capabilities.hasMethod('files.tree')
  const canBrowseHome = capabilities.hasMethod('home.tree')
  const scopes: Scope[] = [
    ...(canBrowseHome ? [homeScope] : []),
    ...(canBrowseWorkspaces
      ? workspaces.flatMap((workspace): Scope[] => [
          {
            id: `base:${workspace.id}`,
            source: { kind: 'workspace', workspaceID: workspace.id, runID: '', label: `base: ${workspace.base_branch}`, branch: workspace.base_branch },
            label: `${workspace.base_branch} (base branch)`,
            detail: `Saving makes a commit on ${workspace.base_branch}`,
            group: workspace.name,
          },
          ...liveRuns
            .filter((run) => run.workspace_id === workspace.id)
            .map((run): Scope => {
              const branch = branchLabel(run)
              const label = runLabel(run)
              return {
                id: `run:${run.id}`,
                source: { kind: 'workspace', workspaceID: workspace.id, runID: run.id, label, branch },
                label,
                detail: branch,
                run,
                group: workspace.name,
              }
            }),
        ])
      : []),
  ]
  const wanted = params.home ? 'home' : filesScope
  const scope = scopes.find((item) => item.id === wanted) ?? scopes.find((item) => item.id === `base:${activeWorkspace}`) ?? scopes.find((item) => item.id !== 'home') ?? scopes[0]
  const ops = useFileOps(scope?.source ?? homeSource, client)

  const pick = (id: string) => {
    setFilesScope(id)
    if (params.home) useStore.getState().navigate('files')
  }

  const select = (source: FileSource, path: string, target?: FileTarget | null, preview?: boolean) => {
    const key = sourceKey(source, path)
    pick(scopeID(source))
    openFileTab(fileTabFromSource(source, path, key), preview)
    setMode('file')
    setBrowsing(false)
    setReveal(target ? { key, target } : null)
  }

  if (!scope) return null

  return (
    <TreeExpansion reveal={selection}>
      <ExplorerProvider key={identityKey} ops={ops} onOpen={(path, target, preview) => select(scope.source, path, target, preview)}>
        <div className="flex h-full min-h-0 min-w-0 flex-col">
          <ViewHeader title="Files" />
          <FilesPane
            page
            location={scopes.length > 1 && <ScopePicker scopes={scopes} value={scope} onChange={pick} />}
            tree={
              <Explorer
                openPath={selection && sourceKey(selection, selection.path) === ops.key(selection.path) ? selection.path : null}
                touched={scope.source.kind === 'workspace' && scope.source.runID ? touchedPaths(scope.source.runID) : undefined}
                actions={scope.run && <OpenInEditorButton run={scope.run} />}
              />
            }
            open={selection}
            browsing={browsing}
            onBrowsing={setBrowsing}
            editor={(browse) => selection && (
              <FileEditor
                selection={selection}
                tabs={tabs}
                mode={mode}
                onMode={setMode}
                onSelect={select}
                onClose={(tab) => {
                  if (closeTab(tab, tabs)) setMode('file')
                }}
                onBrowse={browse}
                reveal={reveal?.key === sourceKey(selection, selection.path) ? reveal.target : null}
                client={client}
                epoch={filesEpoch}
              />
            )}
          />
        </div>
      </ExplorerProvider>
    </TreeExpansion>
  )
}

registerRoute('files', FilesRoute)
