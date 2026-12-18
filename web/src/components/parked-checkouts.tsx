import { type ReactNode, useCallback, useEffect, useId, useRef, useState } from 'react'
import { Confirm } from '@/components/confirm'
import { TriangleAlert } from '@/components/icons'
import { Button } from '@/components/ui/button'
import { Callout } from '@/components/ui/callout'
import { Code } from '@/components/ui/code'
import { CopyButton } from '@/components/ui/copy-button'
import { Spinner } from '@/components/ui/spinner'
import { WorkGroup } from '@/components/ui/timeline'
import { api, exportPark } from '@/lib/api'
import { clockTime, formatBytes, message, timeAgo } from '@/lib/format'
import { parkedCheckoutsFeature, type ParkedCheckout, type RunParks } from '@/lib/types'
import { useResumeAction } from '@/routes/run/resume-action'
import { useStore } from '@/store'
import { useCapability, useSelf } from '@/store/hooks'
import { isTerminal, type RunRecord } from '@/store/runs'

/**
 * What the server keeps parked for a session, read while it has no sandbox or one being released. Asked only by the
 * session's own member, on a server that parks checkouts: the server answers nobody else. `reload` reads it again.
 */
function useRunParks(run: RunRecord): { parks: RunParks | undefined; reload: () => void } {
  const self = useSelf(run.workspace_id)
  const serves = useStore((s) => !!s.info?.features?.includes(parkedCheckoutsFeature))
  const cap = useCapability()
  const sandbox = run.sandbox
  const on = serves && cap.hasMethod('run.parks') && self.id === run.member_id &&
    (sandbox?.state === 'none' || sandbox?.state === 'releasing' || (!sandbox && isTerminal(run.status)))
  const [parks, setParks] = useState<RunParks>()
  const [turn, setTurn] = useState(0)
  useEffect(() => {
    if (!on) return
    const stop = new AbortController()
    api.runParks(run.id, stop.signal).then(setParks).catch(() => {
      if (!stop.signal.aborted) setParks(undefined)
    })
    return () => stop.abort()
  }, [on, run.id, sandbox?.state, sandbox?.error, sandbox?.retry_at, turn])
  return { parks: on ? parks : undefined, reload: useCallback(() => setTurn((n) => n + 1), []) }
}

/**
 * The checkout the server parked for a session, or the park that did not finish, with what its member can do about it:
 * Resume, Export and Discard for a parked one, Retry for an unfinished one. Shown to the session's own member only.
 */
export function ParkedCheckouts({ run, controls = true, className = '' }: { run: RunRecord; controls?: boolean; className?: string }) {
  const { parks, reload } = useRunParks(run)
  if (!parks || (!parks.parked.length && !parks.incomplete)) return null
  return (
    <div className={`min-w-0 shrink-0 ${className}`}>
      <Callout tone="needs-you" role="status" aria-label="Parked checkout" className="@container rounded-control px-2 py-1">
        {parks.parked.length > 0
          ? <Parked run={run} parked={parks.parked} controls={controls} reload={reload} />
          : <Incomplete run={run} incomplete={parks.incomplete!} controls={controls} reload={reload} />}
      </Callout>
    </div>
  )
}

function Row({ title, summary, actions, controls, failure, children }: {
  title: string; summary: string; actions: ReactNode; controls: boolean; failure: string; children: ReactNode
}) {
  const [open, setOpen] = useState(false)
  const panel = useId()
  useEffect(() => {
    if (failure) setOpen(true)
  }, [failure])
  return (
    <>
      <div className="flex flex-wrap items-center gap-2">
        <WorkGroup
          className="min-w-0 flex-1 text-text"
          wrap
          summary={
            <span className="flex min-w-0 flex-col @lg:flex-row @lg:items-center @lg:gap-1.5">
              <TriangleAlert aria-hidden className="hidden size-3.5 shrink-0 text-state-needs-you @lg:block" />
              <span className="truncate font-medium text-state-needs-you">{title}</span>
              <span aria-hidden className="hidden text-muted @lg:inline">·</span>
              <span className="truncate">{summary}</span>
            </span>
          }
          expanded={open}
          controls={panel}
          onToggle={() => setOpen(!open)}
        />
        {/* Reserve the same space across tile focus changes, as the unpublished-branch row does. */}
        <div className={controls ? 'contents' : 'invisible contents'} aria-hidden={!controls || undefined} inert={!controls}>{actions}</div>
      </div>
      <div id={panel} hidden={!open} className="max-h-[min(28dvh,16rem)] overflow-y-auto overscroll-contain">
        {open && (
          <div className="space-y-2 py-1 pr-1 pl-5.5 text-ui-sm">
            {failure && <p role="alert" className="break-words text-state-failed">{failure}</p>}
            {children}
          </div>
        )}
      </div>
    </>
  )
}

function Parked({ run, parked, controls, reload }: { run: RunRecord; parked: ParkedCheckout[]; controls: boolean; reload: () => void }) {
  const { action: resume } = useResumeAction(run)
  const [failure, setFailure] = useState('')
  const [confirming, setConfirming] = useState(false)
  const one = parked.length === 1
  const unreadable = parked.some((p) => !p.readable)
  const save = (park: ParkedCheckout) => {
    setFailure('')
    exportPark(run.id, park, (said) => {
      setFailure(`Export failed: ${said}`)
      reload()
    })
  }
  const actions = (
    <>
      {resume && (
        <Button type="button" size="sm" variant="secondary" aria-disabled={resume.disabled || undefined} onClick={() => !resume.disabled && resume.act()}
          hint={unreadable ? 'Starts a new sandbox from the last recorded commit' : 'Starts a new sandbox from the parked checkout'}>
          {resume.label}
        </Button>
      )}
      {one && (
        <Button type="button" size="sm" variant="secondary" hint={`Downloads the raw disk image, ${formatBytes(parked[0]!.size)}`} onClick={() => save(parked[0]!)}>
          Export
        </Button>
      )}
      <Button type="button" size="sm" variant="secondary" hint="Asks first, then deletes the parked checkout and the work only it holds" onClick={() => setConfirming(true)}>
        Discard…
      </Button>
    </>
  )
  return (
    <>
      <Row title={one ? 'Checkout parked' : `${parked.length} checkouts parked`} summary={`${formatBytes(parked.reduce((sum, p) => sum + p.size, 0))} kept on the server`}
        actions={actions} controls={controls} failure={failure}>
        {parked.map((park) => <Image key={park.checkout} park={park} named={!one} onExport={one ? undefined : () => save(park)} />)}
        <p>
          {unreadable
            ? 'Resume starts a new sandbox from the last recorded commit, without an image the server could not read.'
            : 'Resume starts a new sandbox from the parked checkout.'}{' '}
          Export downloads the raw disk image as it is. Discard deletes {one ? 'it' : 'them all'} and any work saved only there.
        </p>
        <p className="text-muted">Only you can see or use this. The server keeps it until you discard it, a later sandbox saves its work, or the session is deleted.</p>
      </Row>
      {confirming && (
        <Confirm
          title={one ? 'Discard the parked checkout?' : `Discard ${parked.length} parked checkouts?`}
          description={`This deletes ${one ? 'the disk image' : 'the disk images'} the server parked for this session, and any work saved only there. The session's next sandbox starts from its last recorded commit. This cannot be undone.`}
          action="Discard"
          pending="Discarding…"
          onConfirm={() => api.runParksDiscard(run.id, parked).finally(reload)}
          onClose={() => setConfirming(false)}
        />
      )}
    </>
  )
}

function Image({ park, named, onExport }: { park: ParkedCheckout; named: boolean; onExport?: () => void }) {
  const digest = useRef<HTMLElement>(null)
  return (
    <div>
      <p>
        {named && <><Code className="max-w-full wrap-anywhere">{park.repo || 'session repository'}</Code>: </>}
        {park.reason} It parked the whole checkout as a disk image {timeAgo(park.at)}: {formatBytes(park.size)} ({park.size} bytes).
        {!park.readable && ' The server could not read this image.'}
      </p>
      <p className="mt-1 flex min-w-0 flex-wrap items-center gap-1">
        SHA-256: <Code ref={digest} className="max-w-full wrap-anywhere">{park.sha256}</Code>
        <CopyButton text={park.sha256} label="Copy SHA-256" source={digest} />
        {onExport && <Button type="button" size="sm" variant="secondary" onClick={onExport}>Export</Button>}
      </p>
    </div>
  )
}

function Incomplete({ run, incomplete, controls, reload }: {
  run: RunRecord; incomplete: NonNullable<RunParks['incomplete']>; controls: boolean; reload: () => void
}) {
  const [pending, setPending] = useState(false)
  const [failure, setFailure] = useState('')
  const busy = pending || !!incomplete.retrying
  const retry = async () => {
    if (busy) return
    setPending(true)
    setFailure('')
    try {
      await api.runParksRetry(run.id)
    } catch (err) {
      setFailure(`Retry failed: ${message(err)}`)
    } finally {
      setPending(false)
      reload()
    }
  }
  const next = incomplete.retrying ? 'trying again now' : incomplete.retry_at ? `next try ${clockTime(incomplete.retry_at)}` : 'waiting to try again'
  return (
    <Row title="Checkout not parked yet" summary={next} controls={controls} failure={failure}
      actions={
        <Button type="button" size="sm" variant="secondary" aria-disabled={busy || undefined} aria-busy={busy || undefined} onClick={retry}
          hint="Tries the park again now">
          {busy && <Spinner />}
          {busy ? 'Retrying…' : 'Retry'}
        </Button>
      }>
      <p>
        The server could not finish parking this session&apos;s checkout. It removed nothing: the sandbox&apos;s disks stay on the server until the park is
        complete and checked.
      </p>
      <p>Retry tries again now; the server also tries again by itself{incomplete.retry_at && !incomplete.retrying ? `, next ${clockTime(incomplete.retry_at)}` : ''}.</p>
      <p className="text-muted">Only you can see or use this.</p>
    </Row>
  )
}
