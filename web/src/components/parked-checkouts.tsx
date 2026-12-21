import { type ReactNode, useEffect, useId, useRef, useState } from 'react'
import { Confirm } from '@/components/confirm'
import { TriangleAlert } from '@/components/icons'
import { Button } from '@/components/ui/button'
import { Callout } from '@/components/ui/callout'
import { Code } from '@/components/ui/code'
import { CopyButton } from '@/components/ui/copy-button'
import { Spinner } from '@/components/ui/spinner'
import { StateBadge } from '@/components/ui/status-dot'
import { WorkGroup } from '@/components/ui/timeline'
import { api, exportPark } from '@/lib/api'
import { clockTime, formatBytes, message, timeAgo } from '@/lib/format'
import { useMoreBelow } from '@/lib/hooks'
import type { ParkedCheckout, RunParks } from '@/lib/types'
import { cn } from '@/lib/utils'
import { fromReadable, parkedStart } from '@/routes/run/composer-state'
import { useResumeAction } from '@/routes/run/resume-action'
import { useParks, useParksReader } from '@/store/parks'
import type { RunRecord } from '@/store/runs'

const bytes = new Intl.NumberFormat('en-US')

/**
 * The checkout the server parked for a session, or the park that did not finish, with what its member can do about it:
 * Resume, Export and Discard for a parked one, Retry alone while any park is unfinished. Shown to the session's own
 * member only.
 */
export function ParkedCheckouts({ run, controls = true, className = '' }: { run: RunRecord; controls?: boolean; className?: string }) {
  const reload = useParksReader(run)
  const parks = useParks(run)
  if (!parks || (!parks.parked.length && !parks.incomplete)) return null
  return (
    <div className={`min-w-0 shrink-0 ${className}`}>
      <Callout tone={parks.incomplete ? 'warning' : 'neutral'} role="status" aria-label="Parked checkout" icon={false} className="@container min-h-0 rounded-control px-2 py-0.5">
        {parks.incomplete
          ? <Incomplete run={run} incomplete={parks.incomplete} controls={controls} reload={reload} />
          : <Parked run={run} parked={parks.parked} controls={controls} reload={reload} />}
      </Callout>
    </div>
  )
}

/**
 * The folded row: its name and one fact, then the buttons, beside it where there is room and under everything where there
 * is not. `list` scrolls in a box of its own, so that any number of images leaves the rest of the banner on screen.
 */
function Row({ title, summary, actions, controls, failure, list, children }: {
  title: string; summary: string; actions: ReactNode; controls: boolean; failure: string; list?: ReactNode; children: ReactNode
}) {
  const [open, setOpen] = useState(false)
  const panel = useId()
  const scroller = useRef<HTMLDivElement>(null)
  const more = useMoreBelow(scroller, open)
  useEffect(() => {
    if (failure) setOpen(true)
  }, [failure])
  return (
    <div className="flex flex-wrap items-center gap-x-3">
      <div className="min-w-48 flex-1">
        <WorkGroup
          className="text-text"
          wrap
          summary={
            <span className="flex items-start gap-1.5">
              <span className="flex h-lh shrink-0 items-center"><TriangleAlert aria-hidden className="size-3.5 text-state-warning" /></span>
              <span className="min-w-0"><span className="font-medium">{title}</span> / {summary}</span>
            </span>
          }
          expanded={open}
          controls={panel}
          onToggle={() => setOpen(!open)}
        />
      </div>
      {/* Reserve the same space across tile focus changes, as the unpublished-branch row does. */}
      <div
        className={cn('flex flex-wrap items-center gap-2 @max-xl:order-last @max-xl:w-full @max-xl:pb-2 @max-xl:pl-5.5', !controls && 'invisible')}
        aria-hidden={!controls || undefined}
        inert={!controls}
      >
        {actions}
      </div>
      {/* The panel has the bound and the list gives way inside it, so shorter lines under the list leave it more room. */}
      <div id={panel} hidden={!open} className={cn('w-full space-y-2 pb-2 pl-5.5 text-ui-sm', open && list && 'flex max-h-[min(53dvh,28rem)] flex-col')}>
        {open && (
          <>
            {failure && <p role="alert" className="break-words text-state-failed">{failure}</p>}
            {list && (
              // The bottom padding holds the copy button's hit area, which reaches past its row and would count as more to scroll.
              <div ref={scroller} data-more={more || undefined} className="min-h-0 space-y-2 overflow-y-auto overscroll-contain pr-1 pb-1 data-more:[mask-image:linear-gradient(to_bottom,black_calc(100%-1.5rem),transparent)]">
                {list}
              </div>
            )}
            {more && <p className="text-muted">Scroll for more</p>}
            {children}
          </>
        )}
      </div>
    </div>
  )
}

const ownerOnly = 'Only you, the session owner, can see or use this.'

const totalSize = (parked: ParkedCheckout[]) => formatBytes(parked.reduce((sum, p) => sum + p.size, 0))

function Parked({ run, parked, controls, reload }: { run: RunRecord; parked: ParkedCheckout[]; controls: boolean; reload: () => void }) {
  const { action: resume } = useResumeAction(run)
  const [failure, setFailure] = useState('')
  // The images Discard… asked about: the confirmation names and sends these, whatever the server is read to keep later.
  const [asked, setAsked] = useState<ParkedCheckout[]>()
  const changed = !!asked && (asked.length !== parked.length || asked.some((a) => !parked.some((p) => p.checkout === a.checkout && p.manifest === a.manifest)))
  const askedCheckouts = new Set(asked?.map((a) => a.checkout)).size
  const one = parked.length === 1
  const unread = parked.filter((p) => !p.readable).length
  const others = parked.length - unread
  const from = parkedStart({ parked })
  // Two images of one checkout are one parked checkout.
  const checkouts = new Set(parked.map((p) => p.checkout)).size
  const size = totalSize(parked)
  // Beside an image the server could not read, each row says what Resume does with its own.
  const labelled = !one && unread > 0
  const shared = !one && parked.every((p) => p.reason === parked[0]!.reason)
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
          hint={`Starts a new sandbox ${from}`}>
          {resume.label}
        </Button>
      )}
      {one && (
        <Button type="button" size="sm" variant="secondary" hint={`Downloads the raw disk image, ${size}`} onClick={() => save(parked[0]!)}>
          Export
        </Button>
      )}
      {(resume || one) && <span aria-hidden className="h-4 w-px bg-seam" />}
      <Button type="button" size="sm" variant="danger"
        hint="Asks first, then deletes the parked checkout and the work only it holds" onClick={() => setAsked(parked)}>
        Discard…
      </Button>
    </>
  )
  return (
    <>
      <Row title={checkouts === 1 ? 'Checkout parked' : `${checkouts} checkouts parked`}
        summary={`${checkouts === parked.length ? '' : `${parked.length} images, `}${size} kept on the server`}
        actions={actions} controls={controls} failure={failure}
        list={
          <>
            {shared && <p className="break-words">{parked[0]!.reason}</p>}
            {parked.map((park) => (
              <Image key={`${park.checkout}:${park.manifest}`} park={park} named={checkouts > 1} labelled={labelled} reason={!shared}
                onExport={one ? undefined : () => save(park)} />
            ))}
          </>
        }>
        <p>
          Resume starts a new sandbox{' '}
          {!unread
            ? `${from}.`
            : from === fromReadable
              ? `${from}, and from the session's branch for a checkout it could not read.`
              : others
                ? `from the image${others === 1 ? '' : 's'} labelled for it.`
                : `${from}, without an image the server could not read.`}{' '}
          Export downloads the raw disk image as it is. Discard deletes {one ? 'it' : 'them all'} and any work saved only there.
        </p>
        <p className="text-muted">
          {ownerOnly}{' '}
          {unread
            ? `The server keeps an image it could not read until you discard it or delete the session.${others ? ` Saving the resumed sandbox's work removes the image${others === 1 ? '' : 's'} Resume uses.` : ''}`
            : `The server keeps ${one ? 'it' : 'them'} until you discard ${one ? 'it' : 'them'}, a resumed sandbox's work is saved, or the session is deleted.`}
        </p>
      </Row>
      {asked && (
        <Confirm
          title={askedCheckouts === 1 ? 'Discard the parked checkout?' : `Discard ${askedCheckouts} parked checkouts?`}
          description={changed
            ? 'What the server keeps parked for this session changed while this was open. Close this, then press Discard… to see what it would delete now.'
            : `This deletes ${asked.length === 1 ? `the ${totalSize(asked)} disk image` : `the ${asked.length} disk images, ${totalSize(asked)} in all,`} the server parked for this session. Work saved only there exists nowhere else and is deleted with it. The next sandbox starts from the tip of the session's branch. If a checkout is still on the server, nothing is discarded. This cannot be undone.`}
          tone="danger"
          action={changed ? undefined : 'Discard'}
          pending="Discarding…"
          onConfirm={() => api.runParksDiscard(run.id, asked).finally(reload)}
          onClose={() => setAsked(undefined)}
        />
      )}
    </>
  )
}

/**
 * One image: when and why the server parked it, then the two facts that check an export, its exact size and its digest.
 * `labelled` leads with what Resume does with it, and `reason` is false where the list said one reason for every image.
 */
function Image({ park, named, labelled, reason, onExport }: { park: ParkedCheckout; named: boolean; labelled: boolean; reason: boolean; onExport?: () => void }) {
  const digest = useRef<HTMLElement>(null)
  const [whole, setWhole] = useState(false)
  return (
    <div>
      <p>
        {/* The name has no fill here, so its right padding would stand as a space before the colon. */}
        {named && <><Code className="max-w-full pr-0 wrap-anywhere">{park.repo || 'session repository'}</Code>: </>}
        {labelled && <><StateBadge tone={park.readable ? 'done' : 'failed'} mark={park.readable ? 'check' : 'cross'}>{park.readable ? 'Resume uses this image' : 'Unreadable, export only'}</StateBadge>{' '}</>}
        The server parked the whole checkout as a {formatBytes(park.size)} disk image {timeAgo(park.at)}.
        {!labelled && !park.readable && ' The server could not read this image.'}
      </p>
      {reason && <p className="mt-1 break-words">{park.reason}</p>}
      <p className="mt-1 flex min-w-0 flex-wrap items-center gap-x-1">
        <span>To check an export: {bytes.format(park.size)} bytes, SHA-256</span>
        {/* The whole digest is the element's text, clipped to its first characters, so a copy by selection takes all of it. */}
        <Code ref={digest} title={park.sha256} className={whole ? 'max-w-full wrap-anywhere' : 'inline-block max-w-[14ch] truncate'}>{park.sha256}</Code>
        <CopyButton text={park.sha256} label="Copy SHA-256" source={digest} reveal={() => setWhole(true)} />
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
      {incomplete.reason && <p className="font-code break-words">{incomplete.reason}</p>}
      <p>
        {incomplete.retrying
          ? 'The server is trying again now.'
          : `Retry tries now. The server retries by itself${incomplete.retry_at ? ` at ${clockTime(incomplete.retry_at)}` : ''}.`}{' '}
        {run.sandbox?.state === 'ending'
          ? 'Closing the session finishes once parking does, and these disks stay on the server until then.'
          : 'Resume does not skip the park: the new sandbox starts once parking finishes, and these disks stay on the server until then.'}
      </p>
      <p className="text-muted">{ownerOnly}</p>
    </Row>
  )
}
