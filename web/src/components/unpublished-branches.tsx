import { type ReactNode, useEffect, useId, useRef, useState } from 'react'
import { TriangleAlert } from '@/components/icons'
import { Button } from '@/components/ui/button'
import { Callout } from '@/components/ui/callout'
import { Code, CodeBlock } from '@/components/ui/code'
import { CopyButton } from '@/components/ui/copy-button'
import { Spinner } from '@/components/ui/spinner'
import { WorkGroup } from '@/components/ui/timeline'
import { api } from '@/lib/api'
import { message } from '@/lib/format'
import { useMoreBelow } from '@/lib/hooks'
import { allowed } from '@/lib/permissions'
import { discardFeature, type PublishRefusal } from '@/lib/types'
import type { ResumeAction } from '@/routes/run/resume-action'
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

type BranchProps = {
  run: RunRecord
  resume: ResumeAction | null
  controls?: boolean
  primary?: boolean
  className?: string
}

/**
 * Each branch Cloudfield has not published, of a session that ended or has no sandbox or one ending, with what publishes
 * it, and Publish again, which asks the server to try now what it tries every hour. While the server keeps the session's
 * checkout for them, Resume starts a new sandbox with it and Discard deletes it. Whoever may close the session may
 * publish again or discard.
 */
export function UnpublishedBranches(props: BranchProps) {
  const refusals = props.run.publish_refusals
  if (!refusals?.length) return null
  return <Refusals {...props} refusals={refusals} />
}

function Refusals({ run, refusals, resume, controls = true, primary, className = '' }: BranchProps & { refusals: PublishRefusal[] }) {
  const self = useSelf(run.workspace_id)
  const steerOthers = useStore((s) => s.workspaces[run.workspace_id]?.steer_others)
  const [republish, setRepublish] = useState<Republish | null>(null)
  const mayKill = allowed('kill', self, { owner: run.member_id, protected: run.protected, steerOthers })
  const kept = refusals.some((refusal) => refusal.kept)
  const checkouts = refusals.filter((refusal) => refusal.outcome === 'checkout-kept')
  const noBoot = useNoBootCause(run, checkouts.length > 0)
  const mayDiscard = useMayDiscard(run)
  const scroller = useRef<HTMLDivElement>(null)
  const more = useMoreBelow(scroller, refusals)
  const again = (branch: string) => {
    const identity = useStore.getState().identityKey
    setRepublish({ branch, pending: true })
    api.runRepublish(run.id).then((rows) => {
      setRepublish(null)
      const s = useStore.getState()
      if (s.identityKey === identity) s.patchRun(run.id, { publish_refusals: rows.length ? rows : undefined })
    }, (err: unknown) => setRepublish({ branch, pending: false, error: message(err) }))
  }
  // Reserve the same space across tile focus changes. Every visible disclosure stays clickable.
  const keptActions = kept && (resume || mayDiscard) && (
    <div className={controls ? 'contents' : 'invisible contents'} aria-hidden={!controls || undefined} inert={!controls}>
      {resume && (
        <Button type="button" size="sm" variant={primary ? 'primary' : 'secondary'} disabled={resume.disabled} hint="Starts a new sandbox with the session's checkout" onClick={resume.act}>
          {resume.label}
        </Button>
      )}
      {mayDiscard && (
        <Button type="button" size="sm" variant="secondary" hint="Asks first, then deletes the session's checkout and the work only it holds"
          onClick={() => useStore.getState().openPaletteDialog('discard', run.id)}>
          Discard…
        </Button>
      )}
    </div>
  )
  return (
    <div ref={scroller} data-more={more || undefined} className={`max-h-[50dvh] min-w-0 shrink-0 space-y-2 overflow-y-auto data-more:[mask-image:linear-gradient(to_bottom,black_calc(100%-1.5rem),transparent)] ${className}`}>
      {checkouts.length > 0 && (
        <Callout tone="needs-you" role="status" className="@container rounded-control px-2 py-1">
          <KeptCheckouts checkouts={checkouts} noBoot={noBoot} actions={keptActions} />
        </Callout>
      )}
      {refusals.map((refusal, i) => {
        if (refusal.outcome === 'checkout-kept') return null
        const mine = republish?.branch === refusal.branch ? republish : undefined
        // The session's end publishes it, and the server refuses a try of its own meanwhile.
        const publishAgain = mayKill && refusal.retry && run.sandbox?.state !== 'ending' && (
          <Button type="button" size="sm" variant="secondary" aria-disabled={republish?.pending || undefined} aria-busy={mine?.pending || undefined}
            onClick={() => !republish?.pending && again(refusal.branch)}>
            {mine?.pending && <Spinner />}
            {mine?.pending ? 'Publishing…' : 'Publish again'}
          </Button>
        )
        const last = !checkouts.length && i === refusals.length - 1 && keptActions
        const actions = (publishAgain || last) && (
          <>
            {publishAgain}
            {last}
            {mine?.error && <p role="alert" className="min-w-0 basis-full break-words text-state-failed">Publish again failed: {mine.error}</p>}
          </>
        )
        return <UnpublishedBranch key={`${refusal.branch}:${i}`} refusal={refusal} actions={actions || undefined} />
      })}
    </div>
  )
}

function GitError({ error }: { error: string }) {
  const source = useRef<HTMLPreElement>(null)
  return (
    <div className="mt-1 flex min-w-0 items-start gap-1">
      <CodeBlock ref={source} className="max-h-64 min-w-0 flex-1 overflow-y-auto px-2 py-1.5 break-words whitespace-pre-wrap">{error}</CodeBlock>
      <CopyButton text={error} label="Copy error" source={source} />
    </div>
  )
}

type Checkout = Pick<PublishRefusal, 'branch' | 'error' | 'note'>

// Only for the short label. The server's outcome and kept flag decide the actions, never the text of a git error.
function checkoutSummary(checkouts: Checkout[]) {
  if (checkouts.length > 1) return `${checkouts.length} repositories may have work saved only in their checkouts.`
  const reason = keptReason(checkouts[0]!.error ?? '')
  if (reason.includes('; ')) return 'The checkout may contain work missing from the workspace.'
  const local = /^it holds work a commit cannot carry: local branch "[^"\\]+" at ([0-9a-f]{40}|[0-9a-f]{64}), which no branch or tag of the workspace holds/.exec(reason)
  if (local) return <>A local branch points to <Code>{local[1]!.slice(0, 8)}</Code>. No workspace branch or tag contains that commit.</>
  if (reason.startsWith('it holds work a commit cannot carry: a stash (')) return 'The checkout contains a local stash.'
  return 'The checkout may contain work missing from the workspace.'
}

export function KeptCheckouts({ checkouts, noBoot, actions }: { checkouts: Checkout[]; noBoot?: string; actions?: ReactNode }) {
  const [open, setOpen] = useState(false)
  const panel = useId()
  return (
    <>
      <div className="flex flex-wrap items-center gap-x-3 gap-y-1">
        <WorkGroup
          className="min-w-0 flex-1 basis-64 text-text"
          summary={<><span className="block font-medium text-state-needs-you">Checkout kept</span>{checkoutSummary(checkouts)}</>}
          expanded={open}
          controls={panel}
          wrap
          onToggle={() => setOpen(!open)}
        />
        {actions && <div className="flex flex-wrap items-center gap-2 @max-md:pb-1 @max-md:pl-5.5">{actions}</div>}
      </div>
      <div id={panel} hidden={!open} className="space-y-2 pt-1 pb-1 pl-5.5 text-ui-sm">
        {noBoot && <p>The VM did not boot: <Code>{noBoot}</Code></p>}
        {checkouts.map(({ branch, error, note }, index) => (
          <div key={index}>
            {branch && <p>Session branch: <Code>{branch}</Code></p>}
            {(error || note) && <GitError error={error || note} />}
          </div>
        ))}
        {checkouts.some(({ error }) => keptReason(error ?? '').startsWith('it holds work a commit cannot carry: local branch ')) && (
          <p className="text-muted">Local and workspace branches with the same name can point to different commits.</p>
        )}
        <p>Resume opens a new sandbox. Discard deletes all kept checkouts and any work saved only there.</p>
      </div>
    </>
  )
}

function UnpublishedBranch({ refusal, actions }: { refusal: PublishRefusal; actions?: ReactNode }) {
  const commandRef = useRef<HTMLPreElement>(null)
  const { branch, outcome, head, size, whole, bound, command, error, retry, retry_reason: reason } = refusal
  const title = <span className="flex items-center gap-1.5"><TriangleAlert className="size-3.5 shrink-0" aria-hidden />Branch not published</span>
  const gitError = error && <GitError error={error} />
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
