import type { Api } from '@/lib/api'
import { message } from '@/lib/format'
import type { Run, RunGitPushTarget, RunGitStatusResult, RunPRTarget } from '@/lib/types'

export function githubRepository(url: string | undefined): string {
  return url?.match(/^(?:https:\/\/(?:[^@/]+@)?github\.com\/|(?:ssh:\/\/)?git@github\.com[:/])([^/]+\/[^/]+?)(?:\.git)?\/?$/)?.[1] ?? ''
}

export function checkoutPR(run: Run, status: RunGitStatusResult | null) {
  return run.start_pr && status?.branch === run.start_pr.head_branch ? run.start_pr : undefined
}

export function pushMatches(push: RunGitPushTarget, target: RunPRTarget): boolean {
  return githubRepository(push.repository).toLowerCase() === target.head_repository.toLowerCase() && push.head_branch === target.head_branch
}

/**
 * Where the checkout itself pushes: the branch's upstream, else `origin` when
 * the workspace set one. Without a workspace Origin a checkout's `origin` is
 * the server's own repository, which is not a place to publish.
 */
export function defaultPushTarget(status: RunGitStatusResult, workspaceOrigin: string | undefined, start?: RunPRTarget): RunGitPushTarget {
  const remotes = status.remotes ?? []
  const tracked = remotes.find((remote) => remote.name === status.upstream?.remote)
  const preferred = tracked ?? (workspaceOrigin ? remotes.find((entry) => entry.name === 'origin') : undefined)
  // A PR's head may be on neither origin nor the tracked remote. Never
  // substitute a branch of the same name on a different fork.
  if (start) {
    const head = start.head_repository.toLowerCase()
    const matches = (entry: typeof remotes[number]) => entry.push_urls.length === 1 && githubRepository(entry.push_urls[0]).toLowerCase() === head
    const remote = preferred && matches(preferred) ? preferred : remotes.find(matches)
    return { remote: remote?.name ?? '', repository: remote?.push_urls[0] ?? '', head_branch: start.head_branch }
  }
  return {
    remote: preferred?.name ?? '',
    repository: preferred?.push_urls.length === 1 ? preferred.push_urls[0]! : '',
    head_branch: tracked ? status.upstream!.branch : status.branch,
  }
}

export interface PublishSource {
  url?: string
  error?: string
}

export async function publishSource(client: Api, workspaceID: string): Promise<PublishSource> {
  try {
    const mirror = await client.workspaceMirrorStatus(workspaceID)
    return { url: mirror.source_url }
  } catch (cause) {
    return { error: message(cause) }
  }
}

/** A missing mirror defaults to the push repository. A failed lookup must not silently retarget a PR to a fork. */
export function defaultPRTarget(push: RunGitPushTarget, base: string, source: PublishSource, start?: RunPRTarget): RunPRTarget {
  if (start && (!push.repository || pushMatches(push, start))) {
    const { repository, base_branch, head_repository, head_branch } = start
    return { repository, base_branch, head_repository, head_branch }
  }
  const head = githubRepository(push.repository)
  if (!head) return { repository: '', base_branch: '', head_repository: '', head_branch: '' }
  const repository = source.error ? '' : githubRepository(source.url) || head
  return { repository, base_branch: base, head_repository: head, head_branch: push.head_branch }
}

export function sameBranch(target: RunPRTarget): boolean {
  return !!target.repository && target.repository.toLowerCase() === target.head_repository.toLowerCase() && target.head_branch === target.base_branch
}

export function completeTarget(target: RunPRTarget): boolean {
  return !sameBranch(target) && Object.values(target).every((value) => value.trim() !== '')
}
