import { useRef } from 'react'
import { TriangleAlert } from '@/components/icons'
import { Callout } from '@/components/ui/callout'
import { Code, CodeBlock } from '@/components/ui/code'
import { CopyButton } from '@/components/ui/copy-button'
import type { PublishRefusal } from '@/lib/types'

const kib = 1024
const mib = kib * kib

/** Bytes in MiB, or in KiB under one MiB, to a tenth unless whole: the server's own rule. */
function readableSize(bytes: number): string {
  const [unit, name] = bytes < mib ? [kib, 'KiB'] : [mib, 'MiB']
  return bytes % unit === 0 ? `${bytes / unit} ${name}` : `${(bytes / unit).toFixed(1)} ${name}`
}

/** Each branch of the ended session Cloudfield has not published, with what publishes it. */
export function UnpublishedBranches({ refusals, className = '' }: { refusals?: PublishRefusal[]; className?: string }) {
  if (!refusals?.length) return null
  return (
    <div className={`space-y-2 ${className}`}>
      {refusals.map((refusal) => <UnpublishedBranch key={refusal.branch} refusal={refusal} />)}
    </div>
  )
}

function UnpublishedBranch({ refusal }: { refusal: PublishRefusal }) {
  const commandRef = useRef<HTMLPreElement>(null)
  const { branch, outcome, head, size, whole, bound, command } = refusal
  const title = <span className="flex items-center gap-1.5"><TriangleAlert className="size-3.5 shrink-0" aria-hidden />Branch not published</span>
  if (outcome !== 'refused' || !command) {
    return (
      <Callout tone="needs-you" role="status" title={title}>
        <p>
          Cloudfield did not publish branch <Code>{branch}</Code>:{' '}
          {outcome === 'branch-deleted'
            ? 'a member deleted it, and no ref of the workspace holds the session\'s HEAD'
            : 'a member moved it to a commit that does not hold the session\'s HEAD'}{' '}
          <Code>{head}</Code>. The commits stay with the session&apos;s checkout until a ref of the workspace holds that HEAD or the session is deleted.
        </p>
      </Callout>
    )
  }
  return (
    <Callout tone="needs-you" role="status" title={title}>
      <p>
        Cloudfield did not publish branch <Code>{branch}</Code>: its new commits are {whole ? '' : 'at least '}{readableSize(size)} ({size} bytes),
        over this workspace&apos;s {readableSize(bound)} bound.
      </p>
      <p className="mt-1">
        To publish them, an operator raises the bound on the server, setting it {whole ? `to at least ${size}` : `above ${size}`} bytes:
      </p>
      <div className="mt-1 flex min-w-0 items-start gap-1">
        <CodeBlock ref={commandRef} className="min-w-0 flex-1 px-2 py-1.5">{command}</CodeBlock>
        <CopyButton text={command} label="Copy command" source={commandRef} />
      </div>
      <p className="mt-1">The commits are kept; the server publishes them within the hour after that, or when it next starts.</p>
    </Callout>
  )
}
