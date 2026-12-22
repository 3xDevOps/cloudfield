import { useEffect, useMemo, useState } from 'react'
import { ChevronDown, GitBranch, GitPullRequest, Users } from '@/components/icons'
import type { BranchStart } from '@/components/launch/draft'
import { Button } from '@/components/ui/button'
import { Dialog, DialogContent, DialogTitle, DialogTrigger } from '@/components/ui/dialog'
import { Command, CommandGroup, CommandInput, CommandItem, CommandList } from '@/components/ui/command'
import { Popover, PopoverContent, PopoverTrigger } from '@/components/ui/popover'
import { RadioPills, RadioPillsItem } from '@/components/ui/radio-pills'
import { api } from '@/lib/api'
import { message } from '@/lib/format'
import { workingBranch, type WorkspaceBranches } from '@/lib/types'
import { cn, pill } from '@/lib/utils'
import { useStore } from '@/store'
import { isTerminal } from '@/store/runs'

type Branch = WorkspaceBranches['branches'][number]

function parts(start: BranchStart | undefined, defaultBranch: string | undefined) {
  const pr = start && 'number' in start ? start : undefined
  const source = start && 'name' in start ? start : undefined
  return { pr, source, name: source?.name ?? defaultBranch, continuing: Boolean(pr || source?.continue) }
}

/** New branch or Continue, then the starting point, which opens the server's search for branches and pull requests. */
export function BranchPicker({ workspaceID, defaultBranch, start, disabled, phone, onChange }: {
  phone: boolean
  workspaceID: string
  defaultBranch?: string
  start?: BranchStart
  disabled: boolean
  onChange: (start?: BranchStart) => void
}) {
  const [open, setOpen] = useState(false)
  const { pr, source, name, continuing } = parts(start, defaultBranch)
  const choose = (item: Branch, keep: boolean) => {
    onChange({ name: item.name, workspace: item.workspace, continue: keep })
  }
  const label = startLabel(start, defaultBranch)
  const preview = pr ? `${label}${pr.head_branch ? ` ${prRoute(pr)}` : ''}` : `${label}${source?.workspace ? ' (workspace)' : ''}`
  const [word, branch] = [label.slice(0, label.indexOf(' ')), label.slice(label.indexOf(' ') + 1)]
  const trigger = (
    <Button type="button" variant="ghost" disabled={disabled} aria-label={`Starting point: ${preview}`} hint={preview} className={cn(pill, 'shrink font-normal')}>
      {pr && <GitPullRequest aria-hidden />}
      {pr ? <span className="min-w-0 truncate">{`#${pr.number} ${pr.title ?? ''}`}</span> : (
        // Where both do not fit, the word wraps onto a hidden second line, then the branch name shortens at its end.
        <span className="flex h-lh min-w-0 flex-row-reverse flex-wrap justify-end gap-x-1 overflow-hidden">
          <span className="min-w-0 truncate">{branch}</span>
          <span>{word}</span>
        </span>
      )}
      <ChevronDown aria-hidden className="size-3" />
    </Button>
  )
  const search = (
    <BranchSearch workspaceID={workspaceID} defaultBranch={defaultBranch} onBranch={(item) => { choose(item, continuing); setOpen(false) }}
      onPR={(item) => { onChange(item); setOpen(false) }} />
  )
  return (
    <>
      {/* The starting point keeps a fixed share whatever its name, so a long name never folds the switch to its select. */}
      <RadioPills aria-label="Session branch" disabled={disabled} value={continuing ? 'continue' : 'new'} className="min-w-0"
        onValueChange={(mode) => {
          if (pr) onChange(undefined)
          else if (name) choose(source ?? { name }, mode === 'continue')
        }}>
        <RadioPillsItem value="new">New</RadioPillsItem>
        <RadioPillsItem disabled={!name && !pr} value="continue">Continue</RadioPillsItem>
      </RadioPills>
      <span className="flex min-w-[7.5em] flex-1">{phone ? (
        <Dialog open={open && !disabled} onOpenChange={setOpen}>
          <DialogTrigger asChild>{trigger}</DialogTrigger>
          <DialogContent data-launch-option="" variant="bottom" aria-describedby={undefined} className="grid-rows-[auto_minmax(0,1fr)] overflow-hidden">
            <DialogTitle>Branches and pull requests</DialogTitle>
            {search}
          </DialogContent>
        </Dialog>
      ) : (
        <Popover modal open={open && !disabled} onOpenChange={setOpen}>
          <PopoverTrigger asChild>{trigger}</PopoverTrigger>
          <PopoverContent data-launch-option="" aria-label="Branches and pull requests" className="flex w-[min(360px,calc(100vw-16px))] flex-col overflow-hidden p-1">
            {search}
          </PopoverContent>
        </Popover>
      )}</span>
    </>
  )
}

/** "head → target" for a pull request, each side with its repository when known. */
function prRoute(pr: Extract<BranchStart, { number: number }>): string {
  return `${pr.head_repository ? `${pr.head_repository}:` : ''}${pr.head_branch} → ${pr.repository ? `${pr.repository}:${pr.base_branch}` : pr.base_branch}`
}

/** What the starting point means for the session: the pull request's branches, a branch another live session works on,
 * a fork's risk, or a separate checkout. */
export function BranchNotes({ workspaceID, defaultBranch, start, branch }: {
  workspaceID: string
  defaultBranch?: string
  start?: BranchStart
  branch: string
}) {
  const { pr, source, name, continuing } = parts(start, defaultBranch)
  const working = pr ? pr.head_branch : continuing ? name : branch
  const shared = useStore((s) => {
    if (!working) return false
    for (const id in s.runs) {
      const run = s.runs[id]!
      if (run.workspace_id === workspaceID && !isTerminal(run.status) && workingBranch(run) === working) return true
    }
    return false
  })
  return (
    <>
      {pr?.head_branch && <p className="font-code text-ui-sm text-muted [overflow-wrap:anywhere]">{prRoute(pr)}</p>}
      {(shared || continuing || source?.workspace) && (
        <p className="flex items-start gap-1 text-ui-sm text-muted">
          {shared && <span className="flex h-lh shrink-0 items-center"><Users className="size-3.5 text-accent" aria-hidden /></span>}
          <span className="min-w-0">
            {shared && 'Another live session uses this branch. '}
            {source?.workspace && 'Uses the copy saved in this workspace. '}
            {pr && pr.head_repository !== pr.repository ? 'From a fork. Only launch code you trust: setup scripts can run.' : continuing && 'Separate checkout. No automatic push.'}
          </span>
        </p>
      )}
    </>
  )
}

/** The starting point in words: "from main", "on orders" or "Continue #12". */
export function startLabel(start: BranchStart | undefined, defaultBranch?: string): string {
  if (start && 'number' in start) return `Continue #${start.number}`
  return `${start?.continue ? 'on' : 'from'} ${start?.name ?? defaultBranch ?? 'workspace default'}`
}

function BranchSearch({ workspaceID, defaultBranch, onBranch, onPR }: {
  workspaceID: string
  defaultBranch?: string
  onBranch: (item: Branch) => void
  onPR: (item: Extract<BranchStart, { number: number }>) => void
}) {
  const [search, setSearch] = useState('')
  const [request, setRequest] = useState({ page: 1 })
  const [result, setResult] = useState<WorkspaceBranches>()
  const [loading, setLoading] = useState(true)
  const query = search.trim()
  const number = /^#?\d+$/.test(query) ? Number(query.replace(/^#/, '')) : 0
  const exactPR = Number.isSafeInteger(number) && number > 0
  useEffect(() => {
    let stale = false
    const { page } = request
    const timer = setTimeout(async () => {
      try {
        const next = await api.workspaceBranches(workspaceID, exactPR ? `#${number}` : query, page)
        if (!stale) setResult((previous) => page === 1 || !previous ? next : {
          ...next,
          branches: [...previous.branches, ...next.branches],
          pull_requests: [...(previous.pull_requests ?? []), ...(next.pull_requests ?? [])],
        })
      } catch (error) {
        if (!stale) setResult((previous) => ({ branches: [], ...previous, error: message(error) }))
      } finally {
        if (!stale) setLoading(false)
      }
    }, query && page === 1 ? 200 : 0)
    return () => { stale = true; clearTimeout(timer) }
  }, [workspaceID, query, request, exactPR, number])

  const branches = result?.branches ?? []
  const workspaceNames = useMemo(() => new Set(result?.branches.filter((item) => item.workspace).map((item) => item.name)), [result?.branches])
  const prs = result?.pull_requests ?? []
  const typedBranch = query && !/\s/.test(query) && !branches.some((item) => item.name === query) && !(exactPR && query.startsWith('#'))
  const showDefault = !query && defaultBranch
  const others = useMemo(() => showDefault ? branches.filter((item) => item.workspace || item.name !== showDefault) : branches, [showDefault, branches])
  const branchItem = (item: Branch) => {
    const key = `${item.workspace ? 'workspace' : 'branch'}:${item.name}`
    const badge = item.workspace ? 'Workspace' : item.name === defaultBranch ? 'Default' : workspaceNames.has(item.name) ? 'Source' : ''
    return (
      <CommandItem key={key} value={key} aria-label={badge ? `${item.name} ${badge}` : item.name} onSelect={() => onBranch(item)}>
        <GitBranch aria-hidden />
        <span className="min-w-0 flex-1 py-1 [overflow-wrap:anywhere]">{item.name}</span>
        {badge && <span className="text-ui-sm text-muted">{badge}</span>}
      </CommandItem>
    )
  }
  return (
    <Command label="Starting point" shouldFilter={false} className="[&_[cmdk-input-wrapper]]:shrink-0">
      <CommandInput aria-label="Search branches and pull requests" placeholder="Branch name, PR title or #123…" value={search}
        autoCapitalize="off" spellCheck={false} onValueChange={(value) => {
          setSearch(value)
          if (value.trim() === query) return
          setResult(undefined)
          setLoading(true)
          setRequest({ page: 1 })
        }} />
      <CommandList className="min-h-0 max-h-80 overscroll-contain">
        {result?.error && <p role="alert" className="p-2 text-ui-sm text-state-failed [overflow-wrap:anywhere]">{result.error}</p>}
        {exactPR && !loading && !prs.length && !result?.error && <p role="status" className="p-2 text-ui-sm text-muted">No open pull request #{number}.</p>}
        {showDefault && branchItem({ name: showDefault })}
        {prs.length > 0 && (
          <CommandGroup heading="Open pull requests">
            {prs.map((pr) => (
              <CommandItem key={`${pr.repository}#${pr.number}`} value={`pr:${pr.repository}#${pr.number}`} onSelect={() => onPR(pr)}>
                <GitPullRequest aria-hidden />
                <span className="flex min-w-0 flex-col py-1 [overflow-wrap:anywhere]">
                  <span>#{pr.number} {pr.title}</span>
                  <span className="text-ui-sm text-muted">{pr.head_repository}:{pr.head_branch} → {pr.repository}:{pr.base_branch}</span>
                </span>
              </CommandItem>
            ))}
          </CommandGroup>
        )}
        {typedBranch && (
          <CommandItem value={`typed:${query}`} onSelect={() => onBranch({ name: query })}>
            <GitBranch aria-hidden /><span className="min-w-0 py-1 [overflow-wrap:anywhere]">Use branch “{query}”</span>
          </CommandItem>
        )}
        {others.length > 0 && <CommandGroup heading="Branches">{others.map(branchItem)}</CommandGroup>}
        {loading ? <p role="status" className="p-2 text-ui-sm text-muted">Loading…</p> : result?.next_page ? (
          <CommandItem value="more" onSelect={() => { setLoading(true); setRequest({ page: result.next_page! }) }}>Load more</CommandItem>
        ) : !prs.length && !branches.length && !exactPR && !typedBranch && !showDefault && !result?.error && (
          <p role="status" className="p-2 text-ui-sm text-muted">No matching branches or pull requests.</p>
        )}
      </CommandList>
    </Command>
  )
}
