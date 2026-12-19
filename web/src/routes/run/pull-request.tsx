import { useState } from 'react'
import type * as React from 'react'
import { AskAssistantButton } from '@/components/assistant/ask'
import { Eye, GitPullRequest, Sparkles } from '@/components/icons'
import type { ExtraItem } from '@/components/run-actions'
import { Button } from '@/components/ui/button'
import { StatusMark } from '@/components/ui/status-dot'
import { workingBranch, type RunRepo } from '@/lib/types'
import { PRFeedback } from '@/routes/diff/publish-feedback'
import { repoWorkspaceID, summarizePR, usePullRequestList } from '@/routes/diff/publish-pr'
import { useRepoRuns, type ScopedRecord } from '@/routes/diff/repos'
import type { AgentTerminal } from '@/routes/run/agent-terminal'
import type { RunNavigation } from '@/routes/run/header'
import { byRank, joinPullRequests, leadPullRequest, useRecordedPullRequests, type SessionPullRequest } from '@/routes/run/session-pull-requests'
import { pullRequestTarget, isLive, watchRoute } from '@/lib/watches'
import { useStore } from '@/store'
import { useCapability } from '@/store/hooks'
import type { RunRecord } from '@/store/runs'

export interface RunPullRequest {
  status: React.ReactNode
  panel: React.ReactNode
  /** The same pull requests as More menu items, for a header too narrow for `status`. */
  more: ExtraItem[]
  /** The primary repo first; a single-repo session has one, without `repo`. */
  repos: RepoPullRequests[]
  openChecks: (key: string) => void
}

export interface RepoPullRequests {
  key: string
  repo?: RunRepo
  run: ScopedRecord
  checkout: string
  base: string
  pullRequests: SessionPullRequest[]
}

/**
 * `status` and `panel` are separate because the row `status` sits in leaves the header while the
 * composer has focus on a phone, and a send waiting for control in `panel` has to outlive it.
 * Checks are read through the run's sandbox, so a run that is no longer live or has no sandbox
 * shows only what the server recorded.
 */
export function useRunPullRequest(run: RunRecord, agent: AgentTerminal, agentName: string, nav: RunNavigation): RunPullRequest {
  const caps = useCapability()
  const sandbox = run.sandbox?.state
  const awake = (sandbox === undefined || sandbox === 'awake') && !run.asleep_since && !run.waking
  const watch = awake && (run.status === 'running' || run.status === 'needs-attention') && caps.hasMethod('run.git.status') && caps.hasMethod('run.pr.feedback')
  const extra = useRepoRuns(run)
  const entries: { repo?: RunRepo; run: ScopedRecord }[] = extra.length > 0 ? extra : [{ run }]
  const tracked = usePullRequestList(entries.map((entry) => entry.run), watch)
  const recorded = useRecordedPullRequests(run.id)
  const [checks, setChecks] = useState<string | null>(null)
  const trackedRows = watch
    ? entries.flatMap(({ run: scoped }, index) => {
      const feedback = tracked[index]!.feedback
      const pr = feedback?.pull_request
      return feedback && pr ? [{ ...pr, repo: scoped.repo, checks: summarizePR(pr, feedback) }] : []
    })
    : []
  const rows = joinPullRequests(recorded ?? [], trackedRows, run.start_pr)
  const lead = leadPullRequest(rows, run.start_pr)
  const watched = useStore((s) => {
    const target = lead ? pullRequestTarget(lead.url) : null
    return target && Object.values(s.watches).find((w) => w.target.kind === 'pr' && w.target.repo === target.repo && w.target.number === target.number && isLive(w))
  })
  const navigate = useStore((s) => s.navigate)
  const openWatchDialog = useStore((s) => s.openWatchDialog)
  const workspaces = useStore((s) => s.workspaces)
  const repos = entries.map(({ repo, run: scoped }, index) => {
    const branch = watch ? tracked[index]!.checkout : undefined
    return {
      key: repoWorkspaceID(scoped),
      repo,
      run: scoped,
      checkout: branch || workingBranch(scoped),
      base: scoped.base_branch || repo?.base_branch || workspaces[repoWorkspaceID(scoped)]?.base_branch || '',
      pullRequests: rows.filter((pr) => pr.repo === scoped.repo && pr.state !== 'at-launch').sort(byRank),
    }
  })
  const panel = watch && entries.map(({ run: scoped }, index) => tracked[index]!.feedback?.pull_request && (
    <PRFeedback
      key={repoWorkspaceID(scoped)}
      run={scoped}
      agent={agent}
      agentName={agentName}
      tracked={tracked[index]!}
      open={checks === repoWorkspaceID(scoped)}
      onOpenChange={(next) => setChecks(next ? repoWorkspaceID(scoped) : null)}
    />
  ))
  const shared = { panel, repos, openChecks: setChecks }
  if (!lead) return { status: null, more: [], ...shared }
  const label = `${entries.find((entry) => entry.run.repo === lead.repo)?.repo?.name ?? ''}#${lead.number}`
  const open = lead.state === 'open'
  const failing = lead.checks?.tone === 'failed'
  const state = lead.state === 'at-launch' ? 'At launch' : lead.state === 'merged' ? 'Merged' : lead.state === 'closed' ? 'Closed' : lead.draft ? 'Draft' : 'Open'
  const live = open ? lead.checks : undefined
  const openChecks = () => setChecks(lead.repo ?? run.workspace_id)
  const count = rows.length
  const all = `Show all ${count} pull requests`
  const reveal = () => nav.reveal('details-branches')
  return {
    ...shared,
    status: (
      <div role="group" aria-label="Pull request" className="ml-auto flex shrink-0 items-center gap-1 pl-2 text-ui-sm">
        <a
          className="flex items-center gap-1 rounded-control text-muted underline-offset-2 hover:text-text hover:underline coarse:h-11 coarse:px-1"
          href={lead.url}
          target="_blank"
          rel="noreferrer"
          aria-label={`Pull request ${label} on GitHub`}
        >
          <GitPullRequest aria-hidden className="size-3.5" />
          <span className="tabular-nums">{label}</span>
        </a>
        {open && (
          <AskAssistantButton
            variant="ghost"
            size="icon-sm"
            label={`Ask the assistant about pull request ${label}`}
            hint={failing ? 'Fix this pull request' : 'Review and merge when checks pass'}
            ask={{
              draft: failing ? 'Fix this pull request' : 'Review and merge when checks pass',
              attachments: [{ kind: 'pr', workspace_id: run.workspace_id, run_id: run.id, pr: lead.number, repository: lead.repository, label: `PR ${label}` }],
            }}
          >
            <Sparkles />
          </AskAssistantButton>
        )}
        {open && (watched
          ? (
            <Button variant="ghost" size="sm" hint="Open the watch on this pull request" onClick={() => navigate(watchRoute(watched.id).name, watchRoute(watched.id).params)}>
              <Eye aria-hidden />
              <span className="sr-only @min-[480px]/views:not-sr-only">Watching PR</span>
            </Button>
          )
          : caps.hasMethod('watch.create') && pullRequestTarget(lead.url) && (
            <Button variant="ghost" size="sm" hint="Get notified when checks finish, a review lands or it merges" aria-haspopup="dialog" onClick={() => openWatchDialog(pullRequestTarget(lead.url, run.id)!)}>
              <Eye aria-hidden />
              <span className="sr-only @min-[480px]/views:not-sr-only">Watch PR</span>
            </Button>
          ))}
        {live
          ? (
            <Button variant="ghost" size="sm" hint="Checks and review comments" aria-haspopup="dialog" onClick={openChecks}>
              {live.tone !== 'neutral' && <StatusMark tone={live.tone} />}
              {live.short && <span aria-hidden className="tabular-nums @min-[480px]/views:hidden">{live.short}</span>}
              <span className={live.tone === 'neutral' ? undefined : 'sr-only @min-[480px]/views:not-sr-only'}>{live.text}</span>
            </Button>
          )
          : <span className="flex items-center gap-1.5 px-1 text-muted">{(open || state === 'Merged') && <StatusMark tone={open ? 'working' : 'done'} mark={open ? undefined : 'merge'} still />}{state}</span>}
        {count > 1 && (
          <Button variant="ghost" size="sm" hint={all} aria-label={all} onClick={reveal}>
            {rows.some((pr) => pr !== lead && pr.checks?.tone === 'failed') && <StatusMark tone="failed" />}
            <span className="tabular-nums">+{count - 1} {count === 2 ? 'PR' : 'PRs'}</span>
          </Button>
        )}
      </div>
    ),
    more: [
      {
        id: 'pull-request',
        label: `Pull request ${label}`,
        description: live?.text ?? state,
        Icon: GitPullRequest,
        onSelect: () => (live ? openChecks() : window.open(lead.url, '_blank', 'noopener,noreferrer')),
      },
      ...(count > 1 ? [{ id: 'pull-requests', label: `All pull requests (${count})`, Icon: GitPullRequest, onSelect: reveal }] : []),
    ],
  }
}
