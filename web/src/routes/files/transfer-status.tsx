import { Button } from '@/components/ui/button'
import { Callout } from '@/components/ui/callout'
import { ProgressBar } from '@/components/ui/progress-bar'
import { formatBytes } from '@/lib/format'
import { useExplorer } from '@/routes/files/explorer-provider'
import type { Progress } from '@/routes/files/transfers'

function progressText({ verb, at, of, name, done, total, to }: Progress): string {
  if (verb === 'Downloading') return `Downloading ${name}`
  if (of === 0) return verb === 'Uploading' ? 'Reading dropped files…' : 'Reading folders…'
  return `${verb} ${at} of ${of}${to ? ` to ${to}` : ''} · ${name} · ${formatBytes(done)} of ${formatBytes(total)}`
}

/** The transfer in progress and what did not make it, pinned to the bottom
 * of the tree column, or of a narrow pane, so it shows beside the editor too. */
export function TransferStatus() {
  const { transfers } = useExplorer()
  const { progress, failures, notice } = transfers.state
  if (!progress && failures.length === 0 && !notice) return null
  return (
    <div className="flex shrink-0 flex-col gap-2 border-t border-seam bg-chrome p-2">
      {failures.length > 0 && (
        <Callout
          tone="failed"
          role="alert"
          title={failures.length === 1 ? '1 file was not uploaded' : `${failures.length} files were not uploaded`}
          actions={<Button size="sm" variant="ghost" onClick={transfers.dismiss}>Dismiss</Button>}
        >
          <ul className="max-h-32 overflow-y-auto text-ui-sm">
            {failures.map((failure) => <li key={failure}>{failure}</li>)}
          </ul>
        </Callout>
      )}
      {notice && (
        <p className="flex min-w-0 items-center gap-2 text-ui-sm text-muted">
          <span className="min-w-0 flex-1">{notice}</span>
          {failures.length === 0 && <Button size="sm" variant="ghost" onClick={transfers.dismiss}>Dismiss</Button>}
        </p>
      )}
      {progress && (
        <div role="status" className="flex flex-col gap-1.5">
          <p className="flex min-w-0 items-center gap-2 text-ui-sm text-muted">
            <span className="min-w-0 [overflow-wrap:anywhere]">{progressText(progress)}</span>
            <Button size="sm" variant="ghost" onClick={transfers.cancel}>Cancel</Button>
          </p>
          <ProgressBar value={progress.total > 0 ? progress.done : undefined} max={progress.total} />
        </div>
      )}
    </div>
  )
}
