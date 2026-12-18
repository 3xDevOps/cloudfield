import { CircleAlert, CircleCheck, FolderGit2, GitBranch, GitCommitHorizontal, GitHub } from '@/components/icons'
import { Badge } from '@/components/ui/badge'
import type { WorkspaceMirrorResult } from '@/lib/types'
import { githubRepository } from '@/routes/diff/publish-target'

export function sourceState(source: WorkspaceMirrorResult) {
  if (source.status === 'ready' && source.accepted_commit) return 'ready'
  if (source.status === 'disabling' || source.status === 'refreshing') return source.status
  if (source.status === 'pending' || source.status === 'rewritten' || source.status === 'diverged') {
    if (source.observed_commit && source.generation) return 'review'
    return source.auth === 'deploy-key' ? 'install' : 'fetch'
  }
  return 'failed'
}

const labels = {
  ready: 'Ready for sessions', disabling: 'Disconnecting', refreshing: 'Fetching',
  review: 'Review required', install: 'Install deploy key', fetch: 'Fetch required', failed: 'Fetch failed',
}

export function RepositorySource({ source }: { source: WorkspaceMirrorResult }) {
  const name = githubRepository(source.source_url)
  const Icon = name ? GitHub : FolderGit2
  const state = sourceState(source)
  return <div className="flex min-w-0 flex-col gap-1.5">
    <div className="flex flex-wrap items-center gap-x-2 gap-y-1">
      <span className="flex min-w-0 items-center gap-2 text-ui font-medium" title={source.source_url}>
        <Icon aria-hidden className="size-4 shrink-0" />
        <span className="break-all">{name || source.source_url}</span>
      </span>
      <Badge tone={state === 'ready' ? 'done' : state === 'failed' ? 'failed' : 'needs-you'}>
        {state === 'ready' ? <CircleCheck aria-hidden /> : <CircleAlert aria-hidden />}{labels[state]}
      </Badge>
    </div>
    <div className="flex flex-wrap items-center gap-x-3 gap-y-1 text-ui-sm text-muted">
      <span className="flex min-w-0 items-center gap-1"><GitBranch aria-hidden className="size-3.5 shrink-0" /><span className="break-all font-code">{source.branch}</span></span>
      {source.accepted_commit && <span className="flex items-center gap-1 font-code" title={source.accepted_commit}><GitCommitHorizontal aria-hidden className="size-3.5" />{source.accepted_commit.slice(0, 8)}</span>}
      <span>{source.auth === 'github' ? 'GitHub account' : source.auth === 'deploy-key' ? 'Deploy key' : 'Public HTTPS'}</span>
    </div>
  </div>
}
