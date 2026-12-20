import { useEffect, useId, useMemo, useRef, useState, type CSSProperties } from 'react'
import { Virtualizer, type VirtualizerHandle } from 'virtua'
import { GitBranch, RefreshCw } from '@/components/icons'
import { Button } from '@/components/ui/button'
import { EmptyState } from '@/components/ui/empty-state'
import { Tabs, TabsList, TabsTrigger } from '@/components/ui/tabs'
import { coarsePointer, useElementSize, useMediaQuery } from '@/lib/hooks'
import { branchLabel } from '@/lib/repos'
import type { RunRepo } from '@/lib/types'
import { cn } from '@/lib/utils'
import type { PatchFile } from '@/routes/diff/parse'
import { DiffSkeleton } from '@/routes/diff/diff-skeleton'
import { ChangedFileRow, FileList } from '@/routes/diff/file-list'
import { isLargeDiff, scrollWithin, useOffsetTop } from '@/routes/diff/large-diff'
import { LeftOutNotice } from '@/routes/diff/left-out'
import { Notice, Notices } from '@/routes/diff/notices'
import { collapsedByDefault, Counts, FilePatch } from '@/routes/diff/patch-view'
import { PublishDialog } from '@/routes/diff/publish-dialog'
import { RepoPR } from '@/routes/diff/repo-pr'
import { useRepoPatch } from '@/routes/diff/repo-patches'
import { useRepoRuns, type ScopedRecord } from '@/routes/diff/repos'
import { repoReviewKey } from '@/routes/diff/review'
import { ReviewBar } from '@/routes/diff/review-bar'
import { Unplaced } from '@/routes/diff/unplaced'
import { useRunParams } from '@/routes/run/agent-context'
import type { AgentTerminal } from '@/routes/run/agent-terminal'
import { useStore } from '@/store'
import { useCapability } from '@/store/hooks'
import type { RunRecord } from '@/store/runs'

export const allRepos = 'all'

export function useSelectedRepo(): string | undefined {
  const params = useRunParams()
  return params.view === 'changes' ? params.repo : undefined
}

/** Shows Changes with these params where they are read: Review keeps the person on Review, anywhere else opens the session's. */
function showChanges(params: Record<string, string>) {
  const { route, navigate } = useStore.getState()
  navigate(route.name === 'review' ? 'review' : 'run', { ...params, view: 'changes' })
}

function select(runID: string, repo: RunRepo | typeof allRepos) {
  showChanges({ runId: runID, ...(repo === allRepos ? { repo: allRepos } : repo.primary ? {} : { repo: repo.workspace_id }) })
}

function plural(count: number): string {
  return `${count} file${count === 1 ? '' : 's'}`
}

export function RepoTabs({ run, selected }: { run: RunRecord; selected: string }) {
  const repos = useRepoRuns(run)
  const primaryCount = useStore((s) => {
    const latest = s.diffs[run.id]?.snapshots[0]
    return latest?.notCurrent ? undefined : latest?.files.length
  })
  return (
    <div className="flex min-h-(--panel-head-height) shrink-0 items-center border-b border-seam px-2 py-1 coarse:h-12">
      <Tabs value={selected} onValueChange={(value) => select(run.id, value === allRepos ? allRepos : repos.find((entry) => entry.repo.workspace_id === value)!.repo)}>
        <TabsList look="segmented" aria-label="Repos" className="flex-nowrap overflow-x-auto [scrollbar-width:none]">
          {repos.map(({ repo, run: scoped }) => (
            <RepoTab key={repo.workspace_id} repo={repo} run={scoped} knownCount={repo.primary ? primaryCount : undefined} />
          ))}
          <TabsTrigger value={allRepos}>All repos</TabsTrigger>
        </TabsList>
      </Tabs>
    </div>
  )
}

function RepoTab({ repo, run, knownCount }: { repo: RunRepo; run: ScopedRecord; knownCount: number | undefined }) {
  const patch = useRepoPatch(run.id, repo.primary ? '' : repo.workspace_id, knownCount === undefined)
  const count = knownCount ?? (patch.loading || patch.error ? undefined : patch.files.length)
  return (
    <TabsTrigger value={repo.workspace_id}>
      {repo.name}
      {count !== undefined && <span aria-label={plural(count)} className="tabular-nums text-muted">{count}</span>}
    </TabsTrigger>
  )
}

export function AllRepos({ run, agent, agentName }: { run: RunRecord; agent: AgentTerminal; agentName: string }) {
  const repos = useRepoRuns(run)
  return (
    <div className="h-full min-h-0 overflow-y-auto bg-canvas pb-2">
      {repos.map(({ repo, run: scoped }) => (
        <RepoSummary key={repo.workspace_id} repo={repo} run={scoped} agent={agent} agentName={agentName} />
      ))}
    </div>
  )
}

const listed = 100

function RepoSummary({ repo, run, agent, agentName }: { repo: RunRepo; run: ScopedRecord; agent: AgentTerminal; agentName: string }) {
  const patch = useRepoPatch(run.id, repo.primary ? '' : repo.workspace_id)
  const open = (path: string) => {
    showChanges({ runId: run.id, file: path, ...(repo.primary ? {} : { repo: repo.workspace_id }) })
  }
  const additions = patch.files.reduce((sum, file) => sum + file.additions, 0)
  const deletions = patch.files.reduce((sum, file) => sum + file.deletions, 0)
  return (
    <section aria-label={repo.name} className="mx-2 mt-2 overflow-clip rounded-card bg-canvas pb-1 shadow-card">
      <div className="flex min-h-10.5 flex-wrap items-center gap-x-3 gap-y-0.5 border-b border-seam px-3 py-1 text-ui-sm">
        <h3 className="text-ui font-medium text-text">{repo.name}</h3>
        <span className="min-w-0 truncate font-code text-muted">{branchLabel(run)}</span>
        {!patch.loading && !patch.error && (
          <span className="flex items-center gap-2 tabular-nums text-muted">
            {plural(patch.files.length)}
            <Counts additions={additions} deletions={deletions} />
          </span>
        )}
        <span className="ml-auto"><RepoPR run={run} agent={agent} agentName={agentName} /></span>
      </div>
      <div className="divide-y divide-seam border-b border-seam empty:hidden">
        {patch.error && <Notice tone="failed" role="alert">{patch.error}</Notice>}
        <LeftOutNotice files={patch.leftOut} />
      </div>
      {patch.loading && !patch.error && <DiffSkeleton />}
      {!patch.loading && !patch.error && patch.files.length === 0 && <p className="p-3 text-ui text-muted">No changes yet.</p>}
      <div className="px-1.5 pt-1">
        {patch.files.slice(0, listed).map((file) => (
          <ChangedFileRow key={file.path} file={file} onOpen={open} />
        ))}
      </div>
      {patch.files.length > listed && <p className="px-3 py-1.5 text-ui-sm text-muted">{patch.files.length - listed} more files are not listed.</p>}
    </section>
  )
}

export function RepoChanges({ run, repo, agent, agentName }: { run: ScopedRecord; repo: RunRepo; agent: AgentTerminal; agentName: string }) {
  const caps = useCapability()
  const asked = useRunParams().file
  const data = useRepoPatch(run.id, repo.workspace_id)
  const { files } = data
  const ids = useId()
  const wrapping = useStore((s) => s.diffWrap)
  const coarse = useMediaQuery(coarsePointer)
  const wrap = wrapping ?? coarse
  const [collapsed, setCollapsed] = useState<Record<string, boolean>>({})
  const [current, setCurrent] = useState<string | null>(null)
  const key = repoReviewKey(run.id, repo.workspace_id)
  const review = useMemo(() => ({ runID: key, scope: '' }), [key])
  const handled = useRef<string>(undefined)
  const virtual = useMemo(() => isLargeDiff(files), [files])
  const list = useRef<VirtualizerHandle>(null)
  const scroller = useRef<HTMLDivElement>(null)
  const [content, setContent] = useState<HTMLDivElement | null>(null)
  const [start, setStart] = useState<HTMLDivElement | null>(null)
  const startMargin = useOffsetTop(content, start)
  const [setToolbar, toolbar] = useElementSize<HTMLDivElement>()
  const toolbarHeight = useRef(0)
  toolbarHeight.current = toolbar.height
  const [focusedFile, setFocusedFile] = useState<number | null>(null)

  const jump = (path: string) => {
    setCurrent(path)
    setCollapsed((all) => ({ ...all, [path]: false }))
    const index = files.findIndex((file) => file.path === path)
    requestAnimationFrame(() => {
      if (virtual) list.current?.scrollToIndex(index, { align: 'start', offset: -toolbarHeight.current })
      else scrollWithin(scroller.current, document.getElementById(`${ids}-${index}`), toolbarHeight.current)
    })
  }
  useEffect(() => {
    if (!asked || handled.current === asked || !files.some((file) => file.path === asked)) return
    handled.current = asked
    jump(asked)
  }, [asked, files])

  const publishable = caps.hasMethod('run.git.status')
  const patchAt = (file: PatchFile, index: number) => (
    <FilePatch
      key={file.path}
      id={`${ids}-${index}`}
      file={file}
      wrap={wrap}
      lineNumbers
      card
      collapsed={collapsed[file.path] ?? collapsedByDefault(file)}
      onCollapsedChange={(path, next) => setCollapsed((all) => ({ ...all, [path]: next }))}
      review={review}
    />
  )
  return (
    <div className="@container flex h-full min-h-0 min-w-0 bg-canvas">
      {files.length > 0 && <FileList files={files} current={current} onJump={jump} />}
      <div
        ref={scroller}
        style={{ '--diff-top': `${toolbar.height}px` } as CSSProperties}
        className="min-w-0 flex-1 scroll-pb-14 overflow-x-hidden overflow-y-auto coarse:scroll-pb-16"
      >
        <div ref={setContent} className="relative flex flex-col pb-2">
        <div ref={setToolbar} className="sticky top-0 z-20">
          <div role="group" aria-label={`${repo.name} changes`} className="flex min-h-(--panel-head-height) min-w-0 flex-wrap items-center gap-x-3 gap-y-0.5 border-b border-seam bg-canvas py-1 pr-1.5 pl-3 text-ui-sm text-muted">
            <span className="text-text tabular-nums">{plural(files.length)}</span>
            <span className="min-w-0 truncate font-code">{branchLabel(run)}</span>
            <RepoPR run={run} agent={agent} agentName={agentName} />
            <span className="ml-auto flex items-center gap-1">
              <Button variant="ghost" size="icon-sm" label="Refresh" onClick={data.refresh}>
                <RefreshCw className={cn(data.loading && 'animate-spin motion-reduce:animate-none')} />
              </Button>
              {publishable && <PublishDialog key={repo.workspace_id} run={run} repoName={repo.name} quiet />}
            </span>
          </div>
        </div>
        <ReviewBar run={run} agent={agent} agentName={agentName} files={files} scope="" repo={{ key, name: repo.name }} />
        <Notices>
          {data.error && <Notice tone="failed" role="alert">{data.error}</Notice>}
          <LeftOutNotice files={data.leftOut} />
          {data.truncated && (
            <Notice tone="warning" role="status">The server returned an incomplete diff. Refresh it or fetch the session branch to read the complete change.</Notice>
          )}
        </Notices>
        <Unplaced runID={key} files={files} scope="" />
        {virtual ? (
          <div ref={setStart} onFocus={(event) => {
            const id = (event.target as HTMLElement).closest('section')?.id ?? ''
            if (id.startsWith(`${ids}-`)) setFocusedFile(Number(id.slice(ids.length + 1)))
          }}>
            <Virtualizer
              ref={list}
              scrollRef={scroller}
              startMargin={startMargin}
              data={files}
              keepMounted={focusedFile !== null && focusedFile < files.length ? [focusedFile] : undefined}
            >
              {patchAt}
            </Virtualizer>
          </div>
        ) : (
          files.map(patchAt)
        )}
        {files.length === 0 && !data.error && (data.loading
          ? <DiffSkeleton />
          : <EmptyState icon={<GitBranch />} title="No changes yet">{`Nothing differs from ${run.base_branch || 'the base branch'} in ${repo.name}. Files the agent changes show up here.`}</EmptyState>)}
        </div>
      </div>
    </div>
  )
}
