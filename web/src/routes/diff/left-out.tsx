import { Notice } from '@/routes/diff/notices'
import type { RunDiffPayload } from '@/lib/types'

export function LeftOutNotice({ files }: { files?: RunDiffPayload['left_out'] }) {
  if (!files?.length) return null
  return (
    <Notice tone="neutral" role="status" title="Left out of the diff">
      <ul className="mt-1 mb-1.5 space-y-0.5 text-text">
        {files.map((file) => (
          <li key={file.path} className="pl-4 -indent-4">
            <span className="font-code">{file.path}</span>
            {/* Whole MiB rounded up, so a file just over the limit never reads as at it. */}
            <span className="whitespace-nowrap text-muted tabular-nums">, {Math.ceil(file.size / 2 ** 20)} MiB</span>
          </li>
        ))}
      </ul>
      Untracked files over 128 MiB stay in the checkout but not in the diff. Delete them, move them, or add them to{' '}
      <span className="font-code">.gitignore</span>.
    </Notice>
  )
}
