import { useEffect, useState } from 'react'
import { Button } from '@/components/ui/button'
import { Code } from '@/components/ui/code'
import { Input } from '@/components/ui/input'
import { api } from '@/lib/api'
import { message } from '@/lib/format'
import type { Run, SavedBranch } from '@/lib/types'
import { useStore } from '@/store'

interface Restore {
  name?: string
  busy?: boolean
  restored?: string
  error?: string
}

const tipKey = (tip: SavedBranch, repo = '') => `${repo}:${tip.commit}:${tip.branch}`

/**
 * The saved tips of a session's repos, each private until its owner chooses a workspace branch. Held above the
 * section's fold, so a folded section still reads them and loses neither an error nor a restore under way.
 */
export function useSavedBranches(run: Run, repos: (string | undefined)[]) {
  const owner = useStore((s) => s.info?.member.id === run.member_id && s.info.features?.includes('branch-start'))
  const [reads, setReads] = useState<Record<string, { tips: SavedBranch[]; error?: string }>>({})
  const [restores, setRestores] = useState<Record<string, Restore>>({})
  const [retries, setRetries] = useState(0)
  useEffect(() => {
    if (!owner) return
    let live = true
    for (const repo of repos) {
      const key = repo ?? ''
      void api.savedBranches(run.id, repo).then(
        (tips) => { if (live) setReads((all) => ({ ...all, [key]: { tips } })) },
        (cause) => { if (live) setReads((all) => ({ ...all, [key]: { tips: all[key]?.tips ?? [], error: message(cause) } })) },
      )
    }
    return () => { live = false }
  }, [owner, run.id, repos.join(), run.sandbox?.state, retries])
  const change = (tip: SavedBranch, repo: string | undefined, next: Restore) =>
    setRestores((all) => ({ ...all, [tipKey(tip, repo)]: { ...all[tipKey(tip, repo)], ...next } }))
  return {
    read: (repo = '') => (owner ? reads[repo] : undefined),
    retry: (repo = '') => {
      setReads((all) => ({ ...all, [repo]: { tips: all[repo]?.tips ?? [] } }))
      setRetries((n) => n + 1)
    },
    restoreOf: (tip: SavedBranch, repo?: string): Restore => restores[tipKey(tip, repo)] ?? {},
    change,
    restore: async (tip: SavedBranch, repo?: string) => {
      const { name, busy } = restores[tipKey(tip, repo)] ?? {}
      if (busy || !name?.trim()) return
      change(tip, repo, { busy: true, error: undefined })
      try {
        const result = await api.restoreBranch(run.id, tip, name.trim(), repo)
        change(tip, repo, { busy: false, name: undefined, restored: result.branch })
      } catch (cause) {
        change(tip, repo, { busy: false, error: message(cause) })
      }
    },
  }
}

type Saved = ReturnType<typeof useSavedBranches>

function ReadError({ saved, repo, name }: { saved: Saved; repo?: string; name?: string }) {
  return (
    <div role="alert" className="break-words text-ui-sm text-state-failed">
      Could not read saved branches{name && ` in ${name}`}: {saved.read(repo)?.error}{' '}
      <Button size="sm" variant="link" onClick={() => saved.retry(repo)}>Retry</Button>
    </div>
  )
}

/** What a folded section still shows of a repo's saved branches: the errors. */
export function SavedBranchErrors({ saved, repo, name }: { saved: Saved; repo?: string; name?: string }) {
  const read = saved.read(repo)
  return (
    <>
      {read?.error && <ReadError saved={saved} repo={repo} name={name} />}
      {read?.tips.map((tip) => {
        const { error } = saved.restoreOf(tip, repo)
        return error && <p key={tipKey(tip)} role="alert" className="break-words text-ui-sm text-state-failed">Could not restore {tip.branch}: {error}</p>
      })}
    </>
  )
}

export function SavedBranches({ saved, repo }: { saved: Saved; repo?: string }) {
  const read = saved.read(repo)
  // Unfolding the section shows a restore under way, not a closed list that hides its error.
  const [open] = useState(() => read?.tips.some((tip) => saved.restoreOf(tip, repo).name !== undefined))
  if (read?.error) return <ReadError saved={saved} repo={repo} />
  if (!read?.tips.length) return null
  return (
    <details className="text-ui-sm" open={open}>
      <summary className="cursor-pointer py-1 font-medium coarse:min-h-11">Saved branches ({read.tips.length})</summary>
      <ul className="max-h-64 divide-y divide-seam overflow-y-auto">
        {read.tips.map((tip) => <SavedTip key={tipKey(tip)} tip={tip} saved={saved} repo={repo} />)}
      </ul>
    </details>
  )
}

function SavedTip({ tip, saved, repo }: { tip: SavedBranch; saved: Saved; repo?: string }) {
  const { name, busy, restored, error } = saved.restoreOf(tip, repo)
  return (
    <li className="space-y-1 py-2">
      <div className="flex items-center gap-1.5">
        <span className="min-w-0 flex-1 break-all font-code">{tip.branch}</span>
        <Code title={tip.commit}>{tip.commit.slice(0, 8)}</Code>
        {name === undefined && !restored && <Button size="sm" variant="link" onClick={() => saved.change(tip, repo, { name: tip.branch })}>Restore…</Button>}
      </div>
      {restored && <p role="status" className="break-all text-muted">Created <Code>{restored}</Code> in this workspace.</p>}
      {name !== undefined && (
        <form className="space-y-2" onSubmit={(event) => { event.preventDefault(); void saved.restore(tip, repo) }}>
          <label className="block space-y-1.5">New workspace branch
            <Input value={name} disabled={busy} autoCapitalize="off" spellCheck={false} onChange={(event) => saved.change(tip, repo, { name: event.target.value })} />
          </label>
          <p className="text-muted">Workspace members will be able to read these commits. Nothing is pushed upstream.</p>
          {error && <p role="alert" className="break-words text-state-failed">{error}</p>}
          <div className="flex flex-wrap gap-2">
            <Button size="sm" type="submit" variant="secondary" disabled={busy || !name.trim()}>{busy ? 'Restoring…' : 'Create branch'}</Button>
            <Button type="button" variant="ghost" size="sm" disabled={busy} onClick={() => saved.change(tip, repo, { name: undefined, error: undefined })}>Cancel</Button>
          </div>
        </form>
      )}
    </li>
  )
}
