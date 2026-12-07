import { type ReactNode, useRef, useState } from 'react'
import { TriangleAlert } from '@/components/icons'
import { Button } from '@/components/ui/button'
import { Callout } from '@/components/ui/callout'
import { Code, CodeBlock } from '@/components/ui/code'
import { CopyButton } from '@/components/ui/copy-button'
import { Spinner } from '@/components/ui/spinner'
import { api } from '@/lib/api'
import { message } from '@/lib/format'
import { allowed } from '@/lib/permissions'
import type { PublishRefusal } from '@/lib/types'
import { useStore } from '@/store'
import { useSelf } from '@/store/hooks'
import type { RunRecord } from '@/store/runs'

const kib = 1024
const mib = kib * kib

/** Bytes in MiB, or in KiB under one MiB, to a tenth unless whole: the server's own rule. */
function readableSize(bytes: number): string {
  const [unit, name] = bytes < mib ? [kib, 'KiB'] : [mib, 'MiB']
  return bytes % unit === 0 ? `${bytes / unit} ${name}` : `${(bytes / unit).toFixed(1)} ${name}`
}

type Republish = { branch: string; pending: boolean; error?: string }

/**
 * Each branch of the ended session Cloudfield has not published, with what publishes it, and Publish again, which asks
 * the server to try now what it tries every hour. Whoever may close the session may ask.
 */
export function UnpublishedBranches({ run, className = '' }: { run: RunRecord; className?: string }) {
  const self = useSelf(run.workspace_id)
  const steerOthers = useStore((s) => s.workspaces[run.workspace_id]?.steer_others)
  const [republish, setRepublish] = useState<Republish | null>(null)
  const refusals = run.publish_refusals
  if (!refusals?.length) return null
  const mayRepublish = allowed('kill', self, { owner: run.member_id, protected: run.protected, steerOthers })
  const again = (branch: string) => {
    const identity = useStore.getState().identityKey
    setRepublish({ branch, pending: true })
    api.runRepublish(run.id).then((rows) => {
      setRepublish(null)
      const s = useStore.getState()
      if (s.identityKey === identity) s.patchRun(run.id, { publish_refusals: rows.length ? rows : undefined })
    }, (err: unknown) => setRepublish({ branch, pending: false, error: message(err) }))
  }
  return (
    <div className={`space-y-2 ${className}`}>
      {refusals.map((refusal) => {
        const mine = republish?.branch === refusal.branch ? republish : undefined
        const actions = mayRepublish && refusal.retry && (
          <>
            <Button type="button" size="sm" variant="secondary" aria-disabled={republish?.pending || undefined} aria-busy={mine?.pending || undefined}
              onClick={() => !republish?.pending && again(refusal.branch)}>
              {mine?.pending && <Spinner />}
              {mine?.pending ? 'Publishing…' : 'Publish again'}
            </Button>
            {mine?.error && <p role="alert" className="min-w-0 basis-full break-words text-state-failed">Publish again failed: {mine.error}</p>}
          </>
        )
        return <UnpublishedBranch key={refusal.branch} refusal={refusal} actions={actions || undefined} />
      })}
    </div>
  )
}

function UnpublishedBranch({ refusal, actions }: { refusal: PublishRefusal; actions?: ReactNode }) {
  const commandRef = useRef<HTMLPreElement>(null)
  const errorRef = useRef<HTMLPreElement>(null)
  const { branch, outcome, head, size, whole, bound, command, error, retry, retry_reason: reason } = refusal
  const title = <span className="flex items-center gap-1.5"><TriangleAlert className="size-3.5 shrink-0" aria-hidden />Branch not published</span>
  const gitError = error && (
    <div className="mt-1 flex min-w-0 items-start gap-1">
      <CodeBlock ref={errorRef} className="max-h-64 min-w-0 flex-1 overflow-y-auto px-2 py-1.5 break-words whitespace-pre-wrap">{error}</CodeBlock>
      <CopyButton text={error} label="Copy error" source={errorRef} />
    </div>
  )
  const untried = !retry && reason && <p className="mt-1">{reason}</p>
  if (outcome === 'commit-failed') {
    return (
      <Callout tone="needs-you" role="status" title={title} actions={actions}>
        <p>Cloudfield could not commit the session&apos;s changes to branch <Code>{branch}</Code>. Git said:</p>
        {gitError}
        {untried || (
          <p className="mt-1">
            The changes stay in the session&apos;s checkout; while it is on the server, the server commits and publishes them again within the hour,
            or when it next starts.
          </p>
        )}
      </Callout>
    )
  }
  if (outcome === 'publish-failed') {
    return (
      <Callout tone="needs-you" role="status" title={title} actions={actions}>
        <p>Cloudfield could not publish commit <Code>{head}</Code> to branch <Code>{branch}</Code>. Git said:</p>
        {gitError}
        {untried || <p className="mt-1">The commit stays with the session&apos;s checkout; the server publishes it again within the hour, or when it next starts.</p>}
      </Callout>
    )
  }
  if (outcome === 'checkout-kept') {
    return (
      <Callout tone="needs-you" role="status" title={title} actions={actions}>
        <p>Cloudfield did not publish the commits of branch <Code>{branch}</Code>. The server said:</p>
        {gitError}
        {untried}
      </Callout>
    )
  }
  if (outcome !== 'refused' || !command) {
    return (
      <Callout tone="needs-you" role="status" title={title} actions={actions}>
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
    <Callout tone="needs-you" role="status" title={title} actions={actions}>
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
