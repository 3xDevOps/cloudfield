import { useContext, useRef, useState } from 'react'
import { ChevronDown, ChevronsDownUp, ChevronsUpDown, Ellipsis, RefreshCw, WrapText } from '@/components/icons'
import { Button } from '@/components/ui/button'
import { Menu, MenuContent, MenuItem, MenuLabel, MenuTrigger } from '@/components/ui/menu'
import { PrimaryElsewhere, useCardPrimary } from '@/components/workflow/git-data'
import { clockTime } from '@/lib/format'
import { cn } from '@/lib/utils'
import { CompareMenu } from '@/routes/diff/compare-menu'
import { ConflictChips } from '@/routes/diff/conflict-chips'
import type { PatchFile } from '@/routes/diff/parse'
import { Counts } from '@/routes/diff/patch-view'
import { PublishDialog } from '@/routes/diff/publish-dialog'
import { useReviewing } from '@/routes/diff/review'
import { ReviewLocallyDialog, useCanReviewLocally } from '@/routes/diff/review-commands'
import { useCapability } from '@/store/hooks'
import type { Comparison } from '@/store/diff'
import type { RunRecord } from '@/store/runs'

const menuFiles = 100

export function SummaryStrip({
  run,
  files,
  comparison,
  onCompare,
  wrap,
  onWrap,
  loading,
  behind,
  onRefresh,
  onJump,
  onCollapseAll,
  publishable,
  asOf,
}: {
  run: RunRecord
  files: PatchFile[]
  comparison: Comparison
  onCompare: (comparison: Comparison) => void
  wrap: boolean
  onWrap: (wrap: boolean) => void
  loading: boolean
  /** The stored patch is large and a newer snapshot has arrived that it does not show. */
  behind: boolean
  onRefresh: () => void
  onJump: (path: string) => void
  onCollapseAll: (collapsed: boolean) => void
  publishable: boolean
  /** While the diff is not current: when the server recorded the list these files come from. */
  asOf?: string
}) {
  const caps = useCapability()
  const local = useCanReviewLocally(run)
  const commenting = useReviewing(run.id)
  const cardPrimary = useCardPrimary(run.id)
  const elsewhere = useContext(PrimaryElsewhere)
  const [reviewing, setReviewing] = useState(false)
  const more = useRef<HTMLButtonElement>(null)
  const additions = files.reduce((sum, file) => sum + file.additions, 0)
  const deletions = files.reduce((sum, file) => sum + file.deletions, 0)
  const counts = (
    <>
      <span className="text-text">
        {files.length} file{files.length === 1 ? '' : 's'}
      </span>
      <span className="@max-[640px]:sr-only">
        <Counts additions={additions} deletions={deletions} />
      </span>
      {asOf && <span className="text-state-failed">as of {clockTime(asOf)}</span>}
    </>
  )

  return (
    <div
      role="group"
      aria-label="Changes"
      // A phone's finger-sized tools cannot share a line with the files and the comparison: they take a line of their own.
      // Its folds measure the strip, which the file list narrows; the counts go inline where the pane shows that list.
      className="@container flex min-h-(--panel-head-height) min-w-0 shrink-0 items-center gap-x-1 gap-y-1 border-b border-seam bg-canvas py-1 pr-1.5 pl-2 text-ui-sm text-muted max-md:flex-col max-md:items-stretch"
    >
      <div className="flex min-w-0 items-center gap-x-1 md:contents">
      <span className="hidden items-center gap-2 px-1 tabular-nums @min-[780px]/pane:flex">{counts}</span>
      <Menu>
        <MenuTrigger asChild>
          <Button variant="ghost" size="header" disabled={files.length === 0} className="gap-2 font-normal tabular-nums @min-[780px]/pane:hidden">
            {counts}
            <ChevronDown className="@max-[26rem]:hidden" />
          </Button>
        </MenuTrigger>
        <MenuContent align="start" className="max-w-[min(32rem,calc(100vw-1rem))]">
          {files.slice(0, menuFiles).map((file) => (
            <MenuItem key={file.path} onSelect={() => onJump(file.path)}>
              <span className="min-w-0 flex-1 truncate font-code">{file.path}</span>
              <Counts additions={file.additions} deletions={file.deletions} />
            </MenuItem>
          ))}
          {files.length > menuFiles && (
            <MenuLabel className="text-ui-sm">{(files.length - menuFiles).toLocaleString('en-US')} more files are not listed.</MenuLabel>
          )}
        </MenuContent>
      </Menu>
      <CompareMenu run={run} comparison={comparison} onSelect={onCompare} />
      <ConflictChips run={run} toolbar />
      </div>
      <span className="ml-auto flex shrink-0 items-center justify-end gap-0.5">
        <Button variant="ghost" size="icon-sm" label="Wrap lines" aria-pressed={wrap} onClick={() => onWrap(!wrap)}>
          <WrapText />
        </Button>
        <Button variant="ghost" size="icon-sm" label="Expand all files" disabled={files.length === 0} onClick={() => onCollapseAll(false)}>
          <ChevronsUpDown />
        </Button>
        <Button variant="ghost" size="icon-sm" label="Collapse all files" disabled={files.length === 0} onClick={() => onCollapseAll(true)}>
          <ChevronsDownUp />
        </Button>
        {behind ? (
          <Button variant="secondary" size="header" className="mx-0.5" fold="@max-[30rem]:sr-only" onClick={onRefresh}>
            <RefreshCw className={cn(loading && 'animate-spin motion-reduce:animate-none')} />
            Load new changes
          </Button>
        ) : (
          <Button variant="ghost" size="icon-sm" label="Refresh" onClick={onRefresh}>
            <RefreshCw className={cn(loading && 'animate-spin motion-reduce:animate-none')} />
          </Button>
        )}
        {local && (
          <Menu>
            <MenuTrigger asChild>
              <Button ref={more} variant="ghost" size="icon-sm" label="More">
                <Ellipsis />
              </Button>
            </MenuTrigger>
            <MenuContent align="end">
              <MenuItem onSelect={() => setReviewing(true)}>Review locally…</MenuItem>
            </MenuContent>
          </Menu>
        )}
        {publishable && caps.hasMethod('run.git.status') && (
          <span className="ml-1 flex">
            <PublishDialog key={run.id} run={run} quiet={commenting || cardPrimary || elsewhere} />
          </span>
        )}
      </span>
      {local && <ReviewLocallyDialog run={run} open={reviewing} onOpenChange={setReviewing} returnFocus={more} />}
    </div>
  )
}
