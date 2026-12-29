import { useState } from 'react'
import { Copy } from '@/components/icons'
import { Button } from '@/components/ui/button'
import { Code } from '@/components/ui/code'
import { RelativeTime } from '@/components/ui/relative-time'
import { StatusMark } from '@/components/ui/status-dot'
import { Tooltip } from '@/components/ui/tooltip'
import { copyText } from '@/lib/clipboard'
import { timeAgo } from '@/lib/format'
import { coarsePointer, useMediaQuery } from '@/lib/hooks'
import { targetLink } from '@/lib/watches'
import { cn } from '@/lib/utils'
import { FoldSection, Row } from '@/routes/run/details'
import { SavedBranches, SavedBranchErrors, useSavedBranches } from '@/routes/run/saved-branches'
import type { RunNavigation } from '@/routes/run/header'
import type { RepoPullRequests, RunPullRequest } from '@/routes/run/pull-request'
import type { SessionPullRequest } from '@/routes/run/session-pull-requests'
import { useStore } from '@/store'
import type { RunRecord } from '@/store/runs'

export function RunBranches({ run, pullRequest, nav, inset }: { run: RunRecord; pullRequest: RunPullRequest; nav: RunNavigation; inset: boolean }) {
  const { repos, openChecks } = pullRequest
  const saved = useSavedBranches(run, repos.map((group) => group.run.repo))
  const folded = useStore((s) => s.detailsFolded['details-branches'] === true)
  return (
    <FoldSection id="details-branches" title={repos.length > 1 ? 'Branches and pull requests' : 'Branch and pull requests'} inset={inset}
      action={repos.length === 1 && <Button variant="link" size="sm" className="coarse:min-h-11" aria-label="Open changes" onClick={() => nav.go('changes')}>Changes</Button>}
      pinned={folded && repos.map((group) => <SavedBranchErrors key={group.key} saved={saved} repo={group.run.repo} name={group.repo?.name} />)}>
      {repos.map((group, index) => (
        <div key={group.key} className={cn('flex flex-col gap-2', index > 0 && 'border-t border-seam pt-2')}>
          {group.repo && (
            <div className="flex items-center justify-between gap-2">
              <h3 className="min-w-0 truncate text-ui font-medium">{group.repo.name}</h3>
              <Button variant="quiet" size="sm" aria-label={`Open changes in ${group.repo.name}`} onClick={() => nav.go('changes', undefined, { repo: group.key })}>
                Changes
              </Button>
            </div>
          )}
          <RepoBranch run={run} group={group} openChecks={() => openChecks(group.key)} />
          <SavedBranches saved={saved} repo={group.run.repo} />
        </div>
      ))}
    </FoldSection>
  )
}

/** A branch name in a code well that copies it; the whole well is the button, its icon at the trailing top. */
function CopyBranch({ branch, backup }: { branch: string; backup?: boolean }) {
  return (
    <Button
      variant="ghost"
      size="sm"
      hint="Copy branch name"
      aria-label={`Copy ${backup ? 'Cloudfield backup' : 'branch'} ${branch}`}
      className="h-auto min-h-7 w-full coarse:h-auto coarse:min-h-11 min-w-0 items-start justify-between gap-2 bg-soft py-1 pr-1.5 pl-2.5 text-left font-normal whitespace-normal text-text ring-1 ring-seam ring-inset"
      onClick={(event) => void copyText(branch, event.currentTarget)}
    >
      <span className="min-w-0 font-code text-ui-sm leading-5 [overflow-wrap:anywhere]">{branch}</span>
      <Copy aria-hidden className="mt-0.75 text-icon-faint" />
    </Button>
  )
}

function RepoBranch({ run, group, openChecks }: { run: RunRecord; group: RepoPullRequests; openChecks: () => void }) {
  const [all, setAll] = useState(false)
  const open = group.pullRequests.filter((pr) => pr.state === 'open')
  const finished = group.pullRequests.filter((pr) => pr.state !== 'open')
  const shown = all || finished.length <= 4 ? finished : finished.slice(0, 3)
  const branch = group.checkout
  const backup = group.run.branch
  const start = group.run.repo ? undefined : run.start_pr
  const commit = group.run.base_commit
  return (
    <>
      {branch === 'HEAD' ? <p>Detached HEAD</p> : branch ? <CopyBranch branch={branch} /> : <p className="text-muted">No branch assigned</p>}
      <dl>
        {start && (
          <Row label="Started from">
            <a className="break-all text-accent hover:underline" href={targetLink({ kind: 'pr', repo: start.repository, number: start.number })} target="_blank" rel="noreferrer" title={start.title}>{start.repository}#{start.number}</a>
            <div className="break-all font-code">{start.head_repository}:{start.head_branch} → {start.base_branch}</div>
          </Row>
        )}
        {!start && group.base && <Row label="Base"><span className="break-all font-code">{group.base}</span></Row>}
        {commit && <Row label="Starting commit"><Code className="-ml-1" title={commit}>{commit.slice(0, 8)}</Code></Row>}
        {backup && backup !== branch && <Row label="Backup"><CopyBranch branch={backup} backup /></Row>}
        {!group.run.repo && run.last_commit && run.last_commit_at && (
          <Row label="Last commit"><Code className="-ml-1" title={run.last_commit}>{run.last_commit.slice(0, 8)}</Code> <span className="text-muted"><RelativeTime at={run.last_commit_at} /></span></Row>
        )}
      </dl>
      {group.pullRequests.length > 0 && (
        <ul aria-label={group.repo ? `Pull requests in ${group.repo.name}` : 'Pull requests'} className="flex flex-col gap-1 coarse:gap-3">
          {open.map((pr) => <OpenRow key={pr.url} pr={pr} branch={branch} base={group.base} openChecks={openChecks} />)}
          {shown.map((pr) => <FinishedRow key={pr.url} pr={pr} />)}
        </ul>
      )}
      {shown.length < finished.length && (
        <Button variant="quiet" size="sm" className="ml-4 self-start coarse:mt-3" onClick={() => setAll(true)}>Show {finished.length - shown.length} earlier</Button>
      )}
    </>
  )
}

function Title({ pr, tip, className }: { pr: SessionPullRequest; tip?: string; className: string }) {
  return (
    <>
      <Tooltip content={tip} disabled={!tip}>
        <a
          href={pr.url}
          target="_blank"
          rel="noreferrer"
          aria-label={`Pull request #${pr.number} on GitHub${pr.title ? `: ${pr.title}` : ''}`}
          className={cn('relative flex min-w-0 flex-1 underline-offset-2 hover:underline coarse:after:absolute coarse:after:inset-x-0 coarse:after:top-1/2 coarse:after:h-11 coarse:after:-translate-y-1/2', className)}
        >
          <span className="truncate">{pr.title || `#${pr.number}`}</span>
        </a>
      </Tooltip>
      {pr.title && <span className="shrink-0 whitespace-nowrap text-muted tabular-nums">#{pr.number}</span>}
    </>
  )
}

function OpenRow({ pr, branch, base, openChecks }: { pr: SessionPullRequest; branch: string; base: string; openChecks: () => void }) {
  const showBranch = pr.head_branch && pr.head_branch !== branch
  const into = pr.base_branch && pr.base_branch !== base ? pr.base_branch : undefined
  // On touch the title's tap area covers this line, so the checks are text there; the header and Changes open them.
  const coarse = useMediaQuery(coarsePointer)
  return (
    <li className="flex min-w-0 flex-col">
      <span className="flex min-w-0 items-center gap-1.5">
        <StatusMark tone={pr.checks?.tone ?? 'neutral'} />
        <Title pr={pr} className="text-text" />
      </span>
      <span className="flex min-w-0 items-center pl-5 text-ui-sm text-muted">
        {showBranch && <span className="min-w-0 truncate font-code">{pr.head_branch}</span>}
        <span className="shrink-0 whitespace-pre">
          {into && <> into <span className="font-code">{into}</span></>}
          {(showBranch || into) && ' / '}
        </span>
        {pr.checks && !coarse && <Button variant="quiet" size="sm" hint="Checks and review comments" aria-haspopup="dialog" onClick={openChecks}>{pr.checks.text}</Button>}
        {pr.checks && coarse && <span className="shrink-0 whitespace-nowrap">{pr.checks.text}</span>}
        {!pr.checks && <span className="shrink-0 whitespace-nowrap">{pr.draft ? 'Draft' : 'Open'}{pr.checked_at && <> / checked <RelativeTime at={pr.checked_at} /></>}</span>}
      </span>
    </li>
  )
}

function FinishedRow({ pr }: { pr: SessionPullRequest }) {
  const merged = pr.state === 'merged'
  const outcome = merged ? `Merged${pr.merged_at ? ` ${timeAgo(pr.merged_at)}` : ''}` : 'Closed without merging'
  const branches = pr.head_branch && pr.base_branch ? `${pr.head_branch} into ${pr.base_branch}` : pr.head_branch
  return (
    <li className="flex min-w-0 items-center gap-1.5">
      <StatusMark tone={merged ? 'done' : 'closed'} mark={merged ? 'merge' : undefined} label={merged ? 'Merged' : 'Closed'} />
      <Title pr={pr} tip={[outcome, branches].filter(Boolean).join(' / ')} className="text-muted" />
    </li>
  )
}
