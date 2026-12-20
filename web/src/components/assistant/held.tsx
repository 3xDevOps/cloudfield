import { Fragment, useId, useLayoutEffect, useRef, useState } from 'react'
import { toast } from 'sonner'
import { ChevronRight } from '@/components/icons'
import { Button } from '@/components/ui/button'
import { Callout } from '@/components/ui/callout'
import { Code } from '@/components/ui/code'
import { ApiError, type Api } from '@/lib/api'
import { resumePaused, type AssistantResume, type AssistantResumeItem } from '@/lib/assistant-types'
import { clockTime, message } from '@/lib/format'
import { cn } from '@/lib/utils'
import { useStore } from '@/store'
import { refreshAssistant } from '@/store/assistant-stream'

const codeConflict = -32003
/** A tap this soon after the list on screen was replaced is not taken as resuming the new list. */
const replacedGuardMs = 600

const heldLine = 'Held since you turned the Assistant off: your approval rules, grants and auto-approval ask on a card until you resume them.'
const heldRest = ': your approval rules, grants and auto-approval ask on a card until you resume them.'
const resumedLine = 'Resumed: a Pause or a revoked grant still stops what it covers.'
const ownPause = <>paused until you run <Code className="whitespace-nowrap">cloudfield grant resume</Code></>
const pauseSuffix = ` · ${resumePaused}`

/**
 * A paused grant's wording ends in the server's Pause clause, which is split off to its own line; every other wording,
 * a workspace or rule name included, shows as sent.
 */
function wording(item: AssistantResumeItem): { text: string; paused: boolean } {
  if (item.kind !== 'grant' || !item.paused || !item.wording.endsWith(pauseSuffix)) return { text: item.wording, paused: false }
  return { text: item.wording.slice(0, -pauseSuffix.length), paused: true }
}

/** The server joins an item's fixed reasons with "; ". */
function inactive(reason: string) {
  return reason.split('; ').map((clause, i) => (
    <Fragment key={i}>{i > 0 && '; '}{clause === resumePaused ? ownPause : clause}</Fragment>
  ))
}

function HeldItem({ item }: { item: AssistantResumeItem }) {
  const { text, paused } = wording(item)
  return (
    <li className="break-words">
      {text}
      {paused && <p className="text-muted">{ownPause}</p>}
      {item.inactive && <p className="text-muted">Still stopped: {inactive(item.inactive)}</p>}
    </li>
  )
}

function isResume(data: unknown): data is AssistantResume {
  const list = data as Partial<AssistantResume> | undefined
  return typeof list?.digest === 'string' && Array.isArray(list.items)
}

/**
 * The hold turning the Assistant off wrote, while it stands: what it keeps and **Resume these**. The panel shows one
 * line with the list behind a disclosure; Settings shows the list open, with when the hold began.
 */
export function HeldResume({ client, where }: { client: Api; where: 'panel' | 'settings' }) {
  const identity = useStore((s) => s.identityKey)
  return <Held key={identity} client={client} where={where} />
}

function Held({ client, where }: { client: Api; where: 'panel' | 'settings' }) {
  const resume = useStore((s) => s.assistantStatus?.resume)
  // A conflict's list stands only over the status list it replaced.
  const [changed, setChanged] = useState<{ over: string; list: AssistantResume } | null>(null)
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState<string | null>(null)
  const [open, setOpen] = useState(where === 'settings')
  const listID = useId()
  if (changed && changed.over !== resume?.digest) setChanged(null)
  const list = resume && changed?.over === resume.digest ? changed.list : resume
  const drawn = useRef(list?.digest)
  const replacedAt = useRef(0)

  useLayoutEffect(() => {
    const was = drawn.current
    drawn.current = list?.digest
    if (was !== undefined && list && list.digest !== was) {
      replacedAt.current = Date.now()
      setOpen(true)
    }
  }, [list])

  if (!list) return error ? <Callout tone="failed" role="alert" className={where === 'panel' ? 'mx-3 mt-3 shrink-0' : undefined}>{error}</Callout> : null

  const resumeThese = () => {
    if (Date.now() - replacedAt.current < replacedGuardMs) return
    const over = resume?.digest
    setBusy(true)
    setError(null)
    client.assistantResume(list.digest).then(async ({ resumed }) => {
      if (resumed) toast.success(resumedLine)
      await refreshAssistant(useStore, client)
    }, (err: unknown) => {
      if (over && err instanceof ApiError && err.code === codeConflict && isResume(err.data)) setChanged({ over, list: err.data })
      setError(message(err))
    }).finally(() => setBusy(false))
  }

  const line = where === 'settings'
    ? <><span className="font-medium">Held since <time dateTime={list.held_since}>{clockTime(list.held_since)}</time></span>{heldRest}</>
    : heldLine
  const items = (
    <ul id={listID} hidden={!open} className="flex max-h-[min(12rem,30vh)] list-disc flex-col gap-1 overflow-y-auto pl-5 text-ui-sm">
      {list.items.map((item) => <HeldItem key={`${item.kind}:${item.id}`} item={item} />)}
    </ul>
  )
  return (
    <Callout tone="needs-you" role="status" className={where === 'panel' ? 'mx-3 mt-3 shrink-0' : undefined}>
      <p>{line}</p>
      {where === 'settings' && items}
      {/* On touch the link's 44 px tap area must not reach into the button above it. */}
      <div className={cn('flex flex-wrap items-center gap-x-3 gap-y-2 coarse:gap-y-4', where === 'settings' ? 'mt-2' : 'mt-1')}>
        <Button size="sm" variant="secondary" className="max-md:w-full" disabled={busy} onClick={resumeThese}>{busy ? 'Resuming…' : 'Resume these'}</Button>
        {where === 'panel' && (
          <Button variant="link" size="sm" aria-expanded={open} aria-controls={listID} onClick={() => setOpen(!open)}>
            {`What resumes (${list.items.length})`}
            <ChevronRight aria-hidden className={cn('size-3.5 transition-transform', open && 'rotate-90')} />
          </Button>
        )}
      </div>
      {where === 'panel' && items}
      {error && <p role="alert" className="text-ui-sm text-state-failed">{error}</p>}
    </Callout>
  )
}
