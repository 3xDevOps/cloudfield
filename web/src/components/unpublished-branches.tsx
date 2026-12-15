import { type ReactNode, useEffect, useRef, useState } from 'react'
import { TriangleAlert } from '@/components/icons'
import { Button } from '@/components/ui/button'
import { Callout } from '@/components/ui/callout'
import { Code, CodeBlock } from '@/components/ui/code'
import { CopyButton } from '@/components/ui/copy-button'
import { Spinner } from '@/components/ui/spinner'
import { api } from '@/lib/api'
import { message } from '@/lib/format'
import { allowed } from '@/lib/permissions'
import { discardFeature, type PublishRefusal } from '@/lib/types'
import { useResumeAction } from '@/routes/run/resume-action'
import { useStore } from '@/store'
import { useCapability, useSelf } from '@/store/hooks'
import type { RunRecord } from '@/store/runs'
import type { TimelinePayload } from '@/store/sessions'

const kib = 1024
const mib = kib * kib

/** Bytes in MiB, or in KiB under one MiB, to a tenth unless whole: the server's own rule. */
function readableSize(bytes: number): string {
  const [unit, name] = bytes < mib ? [kib, 'KiB'] : [mib, 'MiB']
  return bytes % unit === 0 ? `${bytes / unit} ${name}` : `${(bytes / unit).toFixed(1)} ${name}`
}

// The prefix gitengine starts a kept checkout's reason with, which the words around the reason already say.
const keptPrefix = /^gitengine: keep the checkout of session [^\s,:]+(?:, which holds work its branch lacks)?: /

/** A kept checkout's reason without that prefix; Copy keeps the server's whole text. */
export function keptReason(error: string): string {
  return error.replace(keptPrefix, '')
}

// Mirrors noBootNote in internal/scheduler/end_job.go.
const noBootNote = /^Cloudfield could not boot this session's VM before removing it, so it keeps the session's checkout: (.+)\. Resume starts/s

/** Why the VM of the session's last end did not boot, from the note that end left on its timeline; read once while `on`. */
function useNoBootCause(run: RunRecord, on: boolean): string | undefined {
  const [cause, setCause] = useState<string>()
  useEffect(() => {
    if (!on) return
    let live = true
    api
      .workspaceTimeline({ workspace_id: run.workspace_id, run_id: run.id, types: ['workspace.timeline'], newest: true })
      .then((page) => {
        // A note from before the session last started belongs to an earlier end.
        const since = run.started_at ? Date.parse(run.started_at) : 0
        const causes = page.events.filter((e) => Date.parse(e.time) >= since).map((e) => noBootNote.exec(((e.payload ?? {}) as TimelinePayload).message ?? '')?.[1])
        if (live) setCause(causes.filter(Boolean).at(-1))
      })
      .catch(() => {})
    return () => {
      live = false
    }
  }, [run.workspace_id, run.id, run.started_at, on])
  return cause
}

/** Whether the viewer may discard the checkout the server keeps for the session: whoever may close it, on a server that discards. */
export function useMayDiscard(run: RunRecord): boolean {
  const self = useSelf(run.workspace_id)
  const steerOthers = useStore((s) => s.workspaces[run.workspace_id]?.steer_others)
  const discardServer = useStore((s) => !!s.info?.features?.includes(discardFeature))
  const cap = useCapability()
  return Boolean(run.publish_refusals?.some((refusal) => refusal.kept)) && discardServer && cap.hasMethod('run.discard') &&
    allowed('kill', self, { owner: run.member_id, protected: run.protected, steerOthers })
}

type Republish = { branch: string; pending: boolean; error?: string }

/**
 * Each branch Cloudfield has not published, of a session that ended or has no sandbox or one ending, with what publishes
 * it, and Publish again, which asks the server to try now what it tries every hour. While the server keeps the session's
 * checkout for them, Resume starts a new sandbox with it and Discard deletes it. Whoever may close the session may
 * publish again or discard.
 */
export function UnpublishedBranches({ run, className = '' }: { run: RunRecord; className?: string }) {
  if (!run.publish_refusals?.length) return null
  return <Refusals run={run} refusals={run.publish_refusals} className={className} />
}

function Refusals({ run, refusals, className }: { run: RunRecord; refusals: PublishRefusal[]; className: string }) {
  const self = useSelf(run.workspace_id)
  const steerOthers = useStore((s) => s.workspaces[run.workspace_id]?.steer_others)
  const resume = useResumeAction(run)
  const [republish, setRepublish] = useState<Republish | null>(null)
  const mayKill = allowed('kill', self, { owner: run.member_id, protected: run.protected, steerOthers })
  const kept = refusals.some((refusal) => refusal.kept)
  const noBoot = useNoBootCause(run, refusals.some((refusal) => refusal.outcome === 'checkout-kept'))
  const mayDiscard = useMayDiscard(run)
  const again = (branch: string) => {
    const identity = useStore.getState().identityKey
    setRepublish({ branch, pending: true })
    api.runRepublish(run.id).then((rows) => {
      setRepublish(null)
      const s = useStore.getState()
      if (s.identityKey === identity) s.patchRun(run.id, { publish_refusals: rows.length ? rows : undefined })
    }, (err: unknown) => setRepublish({ branch, pending: false, error: message(err) }))
  }
  // Resume and Discard act on the session's whole checkout, so they come once, after its last branch.
  const keptActions = kept && (resume.action || mayDiscard) && (
    <>
      {resume.action && (
        <Button type="button" size="sm" variant="secondary" disabled={resume.action.disabled} hint="Starts a new sandbox with the session's checkout" onClick={resume.action.act}>
          {resume.action.label}
        </Button>
      )}
      {mayDiscard && (
        <Button type="button" size="sm" variant="secondary" hint="Asks first, then deletes the session's checkout and the work only it holds"
          onClick={() => useStore.getState().openPaletteDialog('discard', run.id)}>
          Discard…
        </Button>
      )}
    </>
  )
  return (
    <div className={`space-y-2 ${className}`}>
      {refusals.map((refusal, i) => {
        const mine = republish?.branch === refusal.branch ? republish : undefined
        // The session's end publishes it, and the server refuses a try of its own meanwhile.
        const publishAgain = mayKill && refusal.retry && run.sandbox?.state !== 'ending' && (
          <Button type="button" size="sm" variant="secondary" aria-disabled={republish?.pending || undefined} aria-busy={mine?.pending || undefined}
            onClick={() => !republish?.pending && again(refusal.branch)}>
            {mine?.pending && <Spinner />}
            {mine?.pending ? 'Publishing…' : 'Publish again'}
          </Button>
        )
        const last = i === refusals.length - 1 && keptActions
        const actions = (publishAgain || last) && (
          <>
            {publishAgain}
            {last}
            {mine?.error && <p role="alert" className="min-w-0 basis-full break-words text-state-failed">Publish again failed: {mine.error}</p>}
          </>
        )
        return <UnpublishedBranch key={refusal.branch} refusal={refusal} noBoot={noBoot} actions={actions || undefined} />
      })}
    </div>
  )
}

function UnpublishedBranch({ refusal, noBoot, actions }: { refusal: PublishRefusal; noBoot?: string; actions?: ReactNode }) {
  const commandRef = useRef<HTMLPreElement>(null)
  const errorRef = useRef<HTMLPreElement>(null)
  const { branch, outcome, head, size, whole, bound, command, error, retry, retry_reason: reason } = refusal
  const title = <span className="flex items-center gap-1.5"><TriangleAlert className="size-3.5 shrink-0" aria-hidden />{outcome === 'checkout-kept' ? 'Checkout kept' : 'Branch not published'}</span>
  const gitError = error && (
    <div className="mt-1 flex min-w-0 items-start gap-1">
      <CodeBlock ref={errorRef} className="max-h-64 min-w-0 flex-1 overflow-y-auto px-2 py-1.5 break-words whitespace-pre-wrap">{outcome === 'checkout-kept' ? keptReason(error) : error}</CodeBlock>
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
        <p>The session&apos;s checkout holds work that branch <Code>{branch}</Code> lacks, so Cloudfield keeps it:</p>
        {gitError}
        {noBoot && <p className="mt-1">The VM did not boot: <Code>{noBoot}</Code></p>}
        <p className="mt-1">Resume starts a new sandbox with this checkout. Discard deletes it and that work.</p>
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
