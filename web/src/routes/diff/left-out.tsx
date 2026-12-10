import { useEffect } from 'react'
import { Callout } from '@/components/ui/callout'
import { Code } from '@/components/ui/code'
import { api } from '@/lib/api'
import type { Run, RunDiffPayload } from '@/lib/types'
import { useStore } from '@/store'
import { readPersistedDiff, readRepoLeftOut } from '@/store/diff'

/** What the newest `run.diff` of the run's checkout, or of its extra repo `run.repo`, left out; read from history while this page has seen none. */
export function useLeftOut({ id, workspace_id, repo }: Pick<Run, 'id' | 'workspace_id'> & { repo?: string }) {
  const live = useStore((s) => s.connection === 'live')
  const files = useStore((s) => (repo ? s.diffs[id]?.repoLeftOut[repo]?.files : (s.diffs[id]?.snapshots[0] ?? s.diffs[id]?.persisted)?.leftOut))
  const error = useStore((s) => (repo ? s.diffs[id]?.repoLeftOut[repo]?.error : undefined))
  const unread = useStore((s) => {
    const diff = s.diffs[id]
    return repo ? !diff?.repoLeftOut[repo] : !diff?.snapshots[0] && diff?.persisted === undefined && diff?.persistedError === undefined
  })
  useEffect(() => {
    if (!live || !unread) return
    if (repo) void readRepoLeftOut(useStore, api, { id, workspace_id, repo })
    else void readPersistedDiff(useStore, api, { id, workspace_id })
  }, [live, unread, id, workspace_id, repo])
  return { files, error }
}

export function LeftOutNotice({ files, error }: { files?: RunDiffPayload['left_out']; error?: string }) {
  if (error) return <Callout tone="failed" role="alert" className="m-2">Untracked files left out of the diff could not be read: {error}</Callout>
  if (!files?.length) return null
  return (
    <Callout tone="neutral" role="status" className="m-2" title={<span className="text-text">Left out of the diff</span>}>
      <ul className="mb-2 space-y-1">
        {files.map((file) => (
          <li key={file.path} className="pl-4 -indent-4">
            <span className="font-code">{file.path}</span>
            {/* Whole MiB rounded up, so a file just over the limit never reads as at it. */}
            {' '}<span className="whitespace-nowrap tabular-nums text-muted">· {Math.ceil(file.size / 2 ** 20)} MiB</span>
          </li>
        ))}
      </ul>
      <p className="text-muted">
        Untracked files over 128 MiB stay in the checkout but are not in the diff. Delete them, move them out of the checkout, or add them
        to <Code>.gitignore</Code> to remove this notice.
      </p>
    </Callout>
  )
}
