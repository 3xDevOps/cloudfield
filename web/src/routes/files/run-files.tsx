import { useEffect, useMemo, useState } from 'react'
import { api, type Api } from '@/lib/api'
import { Tabs, TabsList, TabsTrigger } from '@/components/ui/tabs'
import { branchLabel } from '@/lib/repos'
import { registerCarrier } from '@/lib/pop-out'
import { runLabel } from '@/lib/status'
import type { Run } from '@/lib/types'
import { useRepoPatch } from '@/routes/diff/repo-patches'
import { useRepoRuns } from '@/routes/diff/repos'
import type { ViewerMode } from '@/routes/files/editor'
import { Explorer } from '@/routes/files/explorer'
import { ExplorerProvider } from '@/routes/files/explorer-provider'
import { touchedBy, TreeExpansion, useTouched } from '@/routes/files/explorer-state'
import { FileEditor } from '@/routes/files/lazy-editor'
import { useFileOps } from '@/routes/files/ops'
import { closeTab, FilesPane } from '@/routes/files/pane'
import type { FileTarget } from '@/routes/files/paths'
import { fileTabFromSource, fileTabToSelection, sourceKey, type FileSource, type WorkspaceSource } from '@/routes/files/sources'
import { useRunParams } from '@/routes/run/agent-context'
import { OpenInEditorButton } from '@/routes/run/open-in-editor'
import { useStore } from '@/store'
import type { FileDraftState, FileTab } from '@/store/files'

// Edits not saved yet, with the tabs they are in.
registerCarrier<{ drafts: Record<string, FileDraftState>; tabs: FileTab[] }>('files', {
  take: (runID) => {
    const { drafts, fileTabs } = useStore.getState()
    const tabs = fileTabs.filter((tab) => tab.kind === 'workspace' && tab.runID === runID && tab.key in drafts)
    if (tabs.length === 0) return undefined
    const keys = new Set(tabs.map((tab) => tab.key))
    useStore.setState({ drafts: Object.fromEntries(Object.entries(drafts).filter(([key]) => !keys.has(key))) })
    return { tabs, drafts: Object.fromEntries(tabs.map(({ key }) => [key, { ...drafts[key]!, saving: false }])) }
  },
  put: (_, { drafts, tabs }) => {
    for (const tab of tabs) useStore.getState().openFileTab(tab, false)
    useStore.setState((s) => ({ drafts: { ...s.drafts, ...drafts } }))
  },
})

/** Each run's open file, since activeFileKey is shared by every run's tabs. */
const lastSelected = new Map<string, string>()

export function RunFiles({ run, shown, client = api }: { run: Run; shown: boolean; client?: Api }) {
  const params = useRunParams()
  const filesEpoch = useStore((s) => s.filesEpoch)
  const fileTabs = useStore((s) => s.fileTabs)
  const activeFileKey = useStore((s) => s.activeFileKey)
  const openFileTab = useStore((s) => s.openFileTab)
  const setActiveFileKey = useStore((s) => s.setActiveFileKey)
  const [mode, setMode] = useState<ViewerMode>('file')
  const [browsing, setBrowsing] = useState(false)
  const [reveal, setReveal] = useState<{ key: string; target: FileTarget } | null>(null)

  const repos = useRepoRuns(run)
  const [repoID, setRepoID] = useState(params.file ? '' : params.repo ?? '')
  // Closed panels stay mounted. Only borrow the Changes selection on open.
  useEffect(() => {
    if (shown && !params.file) setRepoID(params.repo ?? '')
  }, [shown])
  const chosen = repos.find((entry) => entry.repo.workspace_id === repoID && !entry.repo.primary)?.repo
  const repoPatch = useRepoPatch(run.id, chosen?.workspace_id ?? '', Boolean(chosen))
  const repoTouched = useMemo(() => touchedBy(repoPatch.files), [repoPatch.files])
  const touched = useTouched(run.id)
  const label = chosen ? `${chosen.name} / ${runLabel(run)}` : runLabel(run)
  const branch = branchLabel(chosen ?? run)
  const source = useMemo<WorkspaceSource>(
    () => ({ kind: 'workspace', workspaceID: run.workspace_id, runID: run.id, ...(chosen ? { repo: chosen.workspace_id } : {}), label, branch }),
    [run.workspace_id, run.id, chosen?.workspace_id, label, branch],
  )
  const ops = useFileOps(source, client)
  const tabs = fileTabs.filter((tab) => tab.kind === 'workspace' && tab.runID === run.id).map(fileTabToSelection)
  const holds = (key: string | null | undefined) => tabs.find((tab) => sourceKey(tab, tab.path) === key)
  const selection = holds(activeFileKey) ?? holds(lastSelected.get(run.id)) ?? tabs.at(-1) ?? null

  const open = (path: string, target?: FileTarget | null, preview?: boolean, from: FileSource = source) => {
    const key = sourceKey(from, path)
    openFileTab(fileTabFromSource(from, path, key), preview)
    setMode('file')
    setBrowsing(false)
    setReveal(target ? { key, target } : null)
  }

  // A link names its file, and its line, in the route. Opening the same link
  // again is a new route, so it shows the line again.
  useEffect(() => {
    const { view, file, line, column } = params
    if (view !== 'files' || !file) return
    open(file, line ? { path: file, line: Number(line), ...(column ? { column: Number(column) } : {}) } : null)
  }, [params])

  const selectTab = (tab: FileSource, path: string) => {
    if (tab.kind !== 'workspace') return
    setRepoID(tab.repo ?? '')
    open(path, null, undefined, tab)
  }

  const key = selection && sourceKey(selection, selection.path)
  useEffect(() => {
    if (!key) return
    lastSelected.set(run.id, key)
    const { activeFileKey: current, fileTabs: open } = useStore.getState()
    if (!open.some((tab) => tab.kind === 'workspace' && tab.runID === run.id && tab.key === current)) setActiveFileKey(key)
  }, [key, run.id, setActiveFileKey])
  return (
    <TreeExpansion reveal={selection}>
      <ExplorerProvider ops={ops} onOpen={open}>
        <div className="flex h-full min-h-0 min-w-0 flex-col bg-canvas">
          <FilesPane
            location={repos.length > 0 && (
              <Tabs value={chosen?.workspace_id ?? ''} onValueChange={setRepoID} className="shrink-0 pt-2 pr-2 pl-2">
                <TabsList look="segmented" aria-label="Repos" className="flex-nowrap overflow-x-auto [scrollbar-width:none]">
                  {repos.map(({ repo }) => (
                    <TabsTrigger key={repo.workspace_id} value={repo.primary ? '' : repo.workspace_id}>{repo.name}</TabsTrigger>
                  ))}
                </TabsList>
              </Tabs>
            )}
            tree={
              <Explorer
                openPath={selection && sourceKey(selection, selection.path) === ops.key(selection.path) ? selection.path : null}
                touched={chosen ? repoTouched : touched}
                actions={<OpenInEditorButton run={run} />}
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
                onSelect={selectTab}
                onClose={(tab) => {
                  if (closeTab(tab, tabs)) setMode('file')
                }}
                onBrowse={browse}
                reveal={reveal?.key === key ? reveal.target : null}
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
