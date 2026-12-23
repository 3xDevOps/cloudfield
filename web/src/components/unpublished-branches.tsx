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

type BranchProps = {
  run: RunRecord
  controls?: boolean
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

function Refusals({ run, refusals, controls = true, className = '' }: BranchProps & { refusals: PublishRefusal[] }) {
  const self = useSelf(run.workspace_id)
  const steerOthers = useStore((s) => s.workspaces[run.workspace_id]?.steer_others)
  const [pending, setPending] = useState(false)
  const [failure, setFailure] = useState('')
  const mayKill = allowed('kill', self, { owner: run.member_id, protected: run.protected, steerOthers })
  const checkouts = refusals.filter((refusal) => refusal.outcome === 'checkout-kept').map((refusal) => ({ ...refusal, bytes: measured(refusal) }))
  const noBoot = useNoBootCause(run, checkouts.length > 0)
  const mayDiscard = useMayDiscard(run)
  const failed = refusals.filter((refusal) => refusal.outcome !== 'checkout-kept')
  const retry = mayKill && run.sandbox?.state !== 'ending' && failed.some((refusal) => refusal.retry)
  const again = async () => {
    if (pending) return
    const identity = useStore.getState().identityKey
    setPending(true)
    setFailure('')
    try {
      const rows = await api.runRepublish(run.id)
      const s = useStore.getState()
      if (s.identityKey === identity) s.patchRun(run.id, { publish_refusals: rows.length ? rows : undefined })
    } catch (err) {
      setFailure(message(err))
    } finally {
      setPending(false)
    }
  }
  // Reserve the same space across tile focus changes. Every visible disclosure stays clickable.
  const actions = (retry || mayDiscard) && (
    <div className={controls ? 'contents' : 'invisible contents'} aria-hidden={!controls || undefined} inert={!controls}>
      {retry && (
        <Button type="button" size="sm" variant="secondary" aria-disabled={pending || undefined} aria-busy={pending || undefined} onClick={again}
          hint={failed.some((f) => f.outcome === 'refused') ? 'Raise the workspace size limit before retrying' : undefined}>
          {pending && <Spinner />}
          {pending ? 'Publishing…' : 'Publish again'}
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
  const title = failed.length > 1 ? `${failed.length} unpublished branches` : failed.length ? 'Branch not published' : 'Checkout kept'
  const summary = !failed.length ? checkoutSummary(checkouts)
    : checkouts.length ? `${checkouts.length} ${checkouts.length === 1 ? 'checkout' : 'checkouts'} kept`
    : failed.length === 1 ? refusalSummary(failed[0]!) : undefined
  return (
    <div className={`min-w-0 shrink-0 ${className}`}>
      <Callout tone="warning" role="status" icon={false} className="@container min-h-0 rounded-control px-2 py-1">
        <BranchWarning title={title} summary={summary} actions={actions} failure={failure}>
          {failed.map((refusal, i) => <UnpublishedBranch key={`${refusal.branch}:${i}`} refusal={refusal} />)}
          {checkouts.length > 0 && <CheckoutDetails checkouts={checkouts} noBoot={noBoot} />}
        </BranchWarning>
      </Callout>
    </div>
  )
}

function refusalSummary(refusal: PublishRefusal) {
  switch (refusal.outcome) {
    case 'commit-failed': return 'commit failed'
    case 'publish-failed': return 'publish failed'
    case 'branch-deleted': return 'branch deleted'
    case 'branch-moved': return 'branch moved'
    case 'refused': return `over ${readableSize(refusal.bound)} limit`
  }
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

type Checkout = Pick<PublishRefusal, 'branch' | 'error' | 'note'> & { bytes?: number }

/** What a kept checkout takes of the server's disk, as the server measured it when it kept it. */
export const checkoutSize = (bytes: number | undefined) => (bytes === undefined ? 'size not measured' : `${readableSize(bytes)} on the server`)

export const measured = (refusal: PublishRefusal) => (refusal.whole ? refusal.size : undefined)

// Mirrors KeptIgnored in internal/domain/child_return.go.
const ignoredPrefix = 'it holds files git ignores, which are on no branch: '

// Only for the short label. The server's outcome and kept flag decide the actions, never the text of a git error.
function checkoutSummary(checkouts: Checkout[]) {
  if (checkouts.length > 1) return `${checkouts.length} repositories`
  const reason = keptReason(checkouts[0]!.error ?? '')
  if (reason.startsWith(ignoredPrefix)) return 'ignored files'
  if (reason.includes('; ')) return 'check local work'
  const local = /^it holds work a commit cannot carry: local branch "[^"\\]+" at ([0-9a-f]{40}|[0-9a-f]{64}), which no branch or tag of the workspace holds/.exec(reason)
  if (local) return `local commit ${local[1]!.slice(0, 8)}`
  if (reason.startsWith('it holds work a commit cannot carry: a stash (')) return 'local stash'
  return 'check local work'
}

function BranchWarning({ title, summary, actions, failure, children }: {
  title: string; summary?: string; actions?: ReactNode; failure?: string; children: ReactNode
}) {
  const [open, setOpen] = useState(false)
  const panel = useId()
  const scroller = useRef<HTMLDivElement>(null)
  const more = useMoreBelow(scroller, open)
  useEffect(() => {
    if (failure) {
      setOpen(true)
      if (scroller.current) scroller.current.scrollTop = 0
    }
  }, [failure])
  return (
    <>
      <div className="flex items-center gap-2">
        <WorkGroup
          className="min-w-0 flex-1 text-text"
          wrap
          summary={
            <span className="flex min-w-0 flex-col @lg:flex-row @lg:items-center @lg:gap-1.5">
              <TriangleAlert aria-hidden className="hidden size-3.5 shrink-0 text-state-warning @lg:block" />
              <span className="truncate font-medium text-text">{title}</span>
              {summary && <span aria-hidden className="hidden text-muted @lg:inline">/</span>}
              {summary && <span className="truncate">{summary}</span>}
            </span>
          }
          expanded={open}
          controls={panel}
          onToggle={() => setOpen(!open)}
        />
        {actions}
      </div>
      <div ref={scroller} id={panel} hidden={!open} data-more={more || undefined} className="max-h-[min(28dvh,16rem)] overflow-y-auto overscroll-contain data-more:[mask-image:linear-gradient(to_bottom,black_calc(100%-1.5rem),transparent)]">
        {open && (
          <div className="space-y-2 py-1 pr-1 pl-5.5 text-ui-sm">
            {failure && <p role="alert" className="break-words text-state-failed">Publish again failed: {failure}</p>}
            {children}
          </div>
        )}
      </div>
      {open && more && <p className="pl-5.5 text-ui-sm text-muted">Scroll for more</p>}
    </>
  )
}

/** Why one checkout is kept: the short summary over what names the checkout, and the whole reason in a fold under them. */
export function KeptReason({ reason, children }: { reason: string; children: ReactNode }) {
  const [open, setOpen] = useState(false)
  const panel = useId()
  const summary = checkoutSummary([{ branch: '', error: reason, note: '' }])
  return (
    <div className="min-w-0">
      <WorkGroup wrap className="text-text" summary={summary[0]!.toUpperCase() + summary.slice(1)} expanded={open} controls={panel} onToggle={() => setOpen(!open)} />
      <div className="pl-5.5">{children}</div>
      <div id={panel} hidden={!open} className="pl-5.5">{open && <GitError error={reason} />}</div>
    </div>
  )
}

export function KeptCheckouts({ checkouts }: { checkouts: Checkout[] }) {
  return (
    <BranchWarning title="Checkout kept" summary={checkoutSummary(checkouts)}>
      <CheckoutDetails checkouts={checkouts} />
    </BranchWarning>
  )
}

function CheckoutDetails({ checkouts, noBoot }: { checkouts: Checkout[]; noBoot?: string }) {
  const groups = new Map<string, Checkout[]>()
  for (const checkout of checkouts) {
    const { error, note } = checkout
    const reason = error || note
    const branches = groups.get(reason)
    if (branches) branches.push(checkout)
    else groups.set(reason, [checkout])
  }
  const ignoredOnly = checkouts.every(({ error }) => keptReason(error ?? '').startsWith(ignoredPrefix))
  return (
    <>
      {noBoot && <p>The VM did not boot: <Code>{noBoot}</Code></p>}
      {Array.from(groups, ([reason, branches]) => (
        <div key={reason}>
          {branches[0]!.branch && (
            <p className="flex flex-wrap items-baseline gap-1">
              {branches.length === 1 ? 'Backup:' : 'Backups:'}{' '}
              {branches.map(({ branch, bytes }, i) => (
                <span key={i} className="max-w-full">
                  <Code className="wrap-anywhere">{branch}</Code> <span className="text-muted">({checkoutSize(bytes)})</span>
                </span>
              ))}
            </p>
          )}
          {reason && <GitError error={reason} />}
        </div>
      ))}
      {checkouts.some(({ error }) => keptReason(error ?? '').startsWith('it holds work a commit cannot carry: local branch ')) && (
        <p className="text-muted">Local and workspace branches with the same name can point to different commits.</p>
      )}
      <p>{ignoredOnly ? 'Resume opens a new sandbox with these files.' : 'Resume opens a new sandbox.'} Discard deletes all kept checkouts and any work saved only there.</p>
    </>
  )
}

function UnpublishedBranch({ refusal }: { refusal: PublishRefusal }) {
  const commandRef = useRef<HTMLPreElement>(null)
  const { branch, outcome, head, size, whole, bound, command, error, retry, retry_reason: reason } = refusal
  const gitError = error && <GitError error={error} />
  const untried = !retry && reason && <p className="mt-1">{reason}</p>
  if (outcome === 'commit-failed') {
    return (
      <div>
        <p>Cloudfield could not commit the session&apos;s changes to branch <Code>{branch}</Code>. Git said:</p>
        {gitError}
        {untried || (
          <p className="mt-1">
            The changes stay in the session&apos;s checkout; while it is on the server, the server commits and publishes them again within the hour,
            or when it next starts.
          </p>
        )}
      </div>
    )
  }
  if (outcome === 'publish-failed') {
    return (
      <div>
        <p>Cloudfield could not publish commit <Code>{head}</Code> to branch <Code>{branch}</Code>. Git said:</p>
        {gitError}
        {untried || <p className="mt-1">The commit stays with the session&apos;s checkout; the server publishes it again within the hour, or when it next starts.</p>}
      </div>
    )
  }
  if (outcome !== 'refused' || !command) {
    return (
      <div>
        <p>
          Cloudfield did not publish branch <Code>{branch}</Code>:{' '}
          {outcome === 'branch-deleted'
            ? 'a member deleted it, and no ref of the workspace holds the session\'s HEAD'
            : 'a member moved it to a commit that does not hold the session\'s HEAD'}{' '}
          <Code>{head}</Code>. The commits stay with the session&apos;s checkout until a ref of the workspace holds that HEAD or the session is deleted.
        </p>
      </div>
    )
  }
  return (
    <div>
      <p>
        Cloudfield did not publish branch <Code>{branch}</Code>: its new commits are {whole ? '' : 'at least '}{readableSize(size)} ({size} bytes),
        over this workspace&apos;s {readableSize(bound)} bound.
      </p>
      <p className="mt-1">
        To publish them, an operator raises the bound on the server, setting it {whole ? `to at least ${size}` : `above ${size}`} bytes:
      </p>
      <div className="mt-1 flex min-w-0 items-start gap-1">
        <CodeBlock ref={commandRef} className="min-w-0 flex-1 px-2 py-1.5 wrap-anywhere whitespace-pre-wrap">{command}</CodeBlock>
        <CopyButton text={command} label="Copy command" source={commandRef} />
      </div>
      <p className="mt-1">The commits are kept; the server publishes them within the hour after that, or when it next starts.</p>
    </div>
  )
}
