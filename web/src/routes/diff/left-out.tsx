import { Callout } from '@/components/ui/callout'
import type { RunDiffPayload } from '@/lib/types'

export function LeftOutNotice({ files }: { files?: RunDiffPayload['left_out'] }) {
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
        to <span className="font-code">.gitignore</span> to remove this notice.
      </p>
    </Callout>
  )
}
