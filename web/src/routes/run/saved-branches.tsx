import { useEffect, useState } from 'react'
import { Button } from '@/components/ui/button'
import { Code } from '@/components/ui/code'
import { Input } from '@/components/ui/input'
import { api } from '@/lib/api'
import { message } from '@/lib/format'
import type { Run, SavedBranch } from '@/lib/types'
import { useStore } from '@/store'

/** A saved tip is private until its owner chooses a workspace branch. */
export function SavedBranches({ run, repo }: { run: Run; repo?: string }) {
  const owner = useStore((s) => s.info?.member.id === run.member_id && s.info.features?.includes('branch-start'))
  const [branches, setBranches] = useState<SavedBranch[]>([])
  const [error, setError] = useState('')
  const [retry, setRetry] = useState(0)
  useEffect(() => {
    if (!owner) return
    let live = true
    void api.savedBranches(run.id, repo).then(
      (saved) => { if (live) setBranches(saved) },
      (cause) => { if (live) setError(message(cause)) },
    )
    return () => { live = false }
  }, [owner, run.id, repo, run.sandbox?.state, retry])
  if (!owner) return null
  if (error) return (
    <div role="alert" className="break-words text-ui-sm text-state-failed">
      Could not read saved branches: {error}{' '}
      <Button size="sm" variant="link" onClick={() => { setError(''); setRetry(retry + 1) }}>Retry</Button>
    </div>
  )
  if (!branches.length) return null
  return (
    <details className="text-ui-sm">
      <summary className="cursor-pointer py-1 font-medium coarse:min-h-11">Saved branches ({branches.length})</summary>
      <ul className="max-h-64 divide-y divide-seam overflow-y-auto">
        {branches.map((saved) => <SavedTip key={`${saved.commit}:${saved.branch}`} saved={saved} runID={run.id} repo={repo} />)}
      </ul>
    </details>
  )
}

function SavedTip({ saved, runID, repo }: { saved: SavedBranch; runID: string; repo?: string }) {
  const [name, setName] = useState<string>()
  const [busy, setBusy] = useState(false)
  const [restored, setRestored] = useState('')
  const [error, setError] = useState('')
  const restore = async () => {
    if (busy || !name?.trim()) return
    setBusy(true)
    setError('')
    try {
      const result = await api.restoreBranch(runID, saved, name.trim(), repo)
      setRestored(result.branch)
      setName(undefined)
    } catch (cause) {
      setError(message(cause))
    } finally {
      setBusy(false)
    }
  }
  return (
    <li className="space-y-1 py-2">
      <div className="flex items-center gap-1.5">
        <span className="min-w-0 flex-1 break-all font-code">{saved.branch}</span>
        <Code title={saved.commit}>{saved.commit.slice(0, 8)}</Code>
        {name === undefined && !restored && <Button size="sm" variant="link" onClick={() => setName(saved.branch)}>Restore…</Button>}
      </div>
      {restored && <p role="status" className="break-all text-muted">Created <Code>{restored}</Code> in this workspace.</p>}
      {name !== undefined && (
        <form className="space-y-2" onSubmit={(event) => { event.preventDefault(); void restore() }}>
          <label className="block space-y-1.5">New workspace branch
            <Input value={name} disabled={busy} autoCapitalize="off" spellCheck={false} onChange={(event) => setName(event.target.value)} />
          </label>
          <p className="text-muted">Workspace members will be able to read these commits. Nothing is pushed upstream.</p>
          {error && <p role="alert" className="break-words text-state-failed">{error}</p>}
          <div className="flex flex-wrap gap-2">
            <Button size="sm" type="submit" variant="secondary" disabled={busy || !name.trim()}>{busy ? 'Restoring…' : 'Create branch'}</Button>
            <Button type="button" variant="ghost" size="sm" disabled={busy} onClick={() => { setName(undefined); setError('') }}>Cancel</Button>
          </div>
        </form>
      )}
    </li>
  )
}
