import { useRef, useState, type ReactNode } from 'react'
import { create } from 'zustand'
import { ArrowLeft, ArrowUp, Check, CircleAlert, Clock, Columns2, GitCommitHorizontal, MessageSquare, Monitor, RefreshCw, Smartphone, ZoomIn } from '@/components/icons'
import { choices, choiceOf, proofOf, refusalOf, type Choice, type Viewport } from '@/components/focus/decisions'
import { Picture } from '@/components/focus/picture'
import { Zoom } from '@/components/focus/zoom'
import { Button } from '@/components/ui/button'
import { Callout } from '@/components/ui/callout'
import { RadioGroup } from '@/components/ui/radio'
import { RadioPills, RadioPillsItem } from '@/components/ui/radio-pills'
import { Textarea } from '@/components/ui/textarea'
import { api, ApiError } from '@/lib/api'
import { clockTime, message } from '@/lib/format'
import { memberName } from '@/lib/member-name'
import type { AttentionItem, AttentionQuestion, QuestionPicture } from '@/lib/types'
import { cn, focusRingInset, randomID } from '@/lib/utils'
import { deliveryLabel } from '@/components/palette/inject-dialog'
import { answeredHere, followUpTask, refused, useAnswerRefusals } from '@/routes/needs-you/ask-card'
import { refreshAttention, useAttention } from '@/routes/needs-you/attention'
import { sameIdentity, useStore } from '@/store'
import { usePastDeadline } from '@/store/optimistic'

type Size = Viewport | 'compare'

/** Words a person started for a question, kept while they look elsewhere. */
export const useWordDrafts = create<Record<string, Draft>>(() => ({}))

/** Words a person started, and the version and pictures they were looking at. */
interface Draft {
  text: string
  version: number
  pictures: string
}

const picturesOf = (q: AttentionQuestion) =>
  (q.options ?? []).flatMap((option) => (option.pictures ?? []).map((picture) => picture.digest || `${picture.packet_id}/${picture.artifact_id}`)).join(',')

/** What a person sends about a decision: an option, words, or a dismissal. */
type Operation = { kind: 'option'; option: string } | { kind: 'words'; text: string } | { kind: 'dismiss' }

/**
 * The last send of a question with the version it was chosen under. Retry resends exactly this record under its key,
 * and only while its version is shown and its payload is still what the person has chosen; a newer send replaces it,
 * and an outcome that arrives for a replaced record is dropped. A server refusal settles it; only an unknown fate
 * (`uncertain`) keeps it for Retry.
 */
interface Attempt {
  version: number
  op: Operation
  key: string
  seq: number
  uncertain: boolean
}

/** Attempts by question id, kept while the person looks elsewhere. */
const useAttempts = create<Record<string, Attempt>>(() => ({}))
let sends = 0

const setAttempt = (id: string, attempt: Attempt | undefined) =>
  useAttempts.setState((all) => {
    const { [id]: _, ...rest } = all
    return attempt === undefined ? rest : { ...rest, [id]: attempt }
  }, true)

/**
 * The key of each answer whose fate is unknown, by question, version and payload, apart from the Retry record: the
 * same answer sent again reuses its key until it settles, by success or by a refusal the server itself gave.
 */
const pending = new Map<string, string>()
const pendingOf = (question: string, version: number, op: Operation) => `${question}\n${version}\n${JSON.stringify(op)}`

/** Only a refusal with an RPC code came from the server; a gateway failure without one leaves the answer's fate unknown. */
const definite = (err: unknown) => err instanceof ApiError && err.code !== undefined

/** Each request for new pictures, by question and version, kept while the person looks elsewhere. */
export const useAsks = create<Record<string, { state: 'asking' | 'requested' | 'failed'; error?: string; refusals: number }>>(() => ({}))
const askOf = (q: AttentionQuestion) => `${q.id}\n${q.version ?? 1}`

/**
 * Asks the session for new pictures of a question as the person's own message, once per question version: the key is
 * the question and version, so a repeat or a retry after an unknown fate cannot ask twice. A refusal the server gave
 * sent nothing and is replayed under its key, so the next try takes the next key. It never answers the question.
 */
async function requestPictures(runID: string, q: AttentionQuestion) {
  const ask = askOf(q)
  const was = useAsks.getState()[ask]
  if (was?.state === 'asking' || was?.state === 'requested') return
  const refusals = was?.refusals ?? 0
  useAsks.setState({ [ask]: { state: 'asking', refusals } })
  const same = sameIdentity()
  const settle = (state: 'requested' | 'failed', error?: string, refused = false) => {
    if (same()) useAsks.setState({ [ask]: { state, error, refusals: refused ? refusals + 1 : refusals } })
  }
  try {
    const result = await api.runInject(
      runID,
      `Your owner asks for new pictures for your question ${q.id}. Take them again and replace that question's pictures; the question stays open.`,
      `pictures-${q.id}-${q.version ?? 1}${refusals ? `-${refusals}` : ''}`,
    )
    const reason = result.message.failure?.message ?? deliveryLabel(result)
    if (result.receipt === 'uncertain' || result.message.state === 'uncertain') settle('failed', reason)
    else if (result.receipt === 'not_sent' || result.message.state === 'not_sent' || result.message.state === 'denied') settle('failed', reason, true)
    else settle('requested')
  } catch (err) {
    settle('failed', message(err), definite(err))
  }
}

/** Options the server refused for out-of-date pictures, with its words, by question, version and option: a new version leaves them behind. */
export const useOutdated = create<Record<string, string>>(() => ({}))
const markOf = (question: string, version: number, option: string) => `${question}\n${version}\n${option}`

useStore.subscribe((state, previous) => {
  if (state.identityKey === previous.identityKey) return
  useWordDrafts.setState({}, true)
  useAttempts.setState({}, true)
  useAsks.setState({}, true)
  useOutdated.setState({}, true)
  pending.clear()
})

const setDraft = (id: string, draft: Draft | undefined) =>
  useWordDrafts.setState((all) => {
    const { [id]: _, ...rest } = all
    return draft === undefined ? rest : { ...rest, [id]: draft }
  }, true)

export type Sent = ({ kind: 'option'; choice: Choice } | { kind: 'words'; text: string }) & { to: 'session' | 'parent' | 'late' }

const sizeIcon = { desktop: Monitor, phone: Smartphone, compare: Columns2 }
const sizeLabel = { desktop: 'Desktop', phone: 'Phone', compare: 'Compare' }

/** A refusal takes focus when it appears, as the control that was pressed may have gone. */
const focusOnShow = (node: HTMLElement | null) => node?.focus()

/** Focus's controls are 44 px tall at every width. */
const tall = 'h-11 px-3'

function OptionTile({ runID, choice, picked }: { runID: string; choice: Choice; picked: boolean }) {
  const thumb = [...choice.pictures.desktop, ...choice.pictures.phone].find((picture) => !picture.expired)
  return (
    <RadioPillsItem
      value={choice.id}
      aria-label={`${choice.letter}, ${choice.label}`}
      onKeyDown={(event) => {
        if (event.key !== 'Home' && event.key !== 'End') return
        event.preventDefault()
        const items = [...(event.currentTarget.closest('[role=radiogroup]')?.querySelectorAll<HTMLButtonElement>('[role=radio]:not([disabled])') ?? [])]
        const target = event.key === 'Home' ? items[0] : items[items.length - 1]
        target?.focus()
        target?.click()
      }}
      className="h-auto min-h-11 w-full justify-start gap-3 rounded-panel bg-raised px-2 py-2 text-left whitespace-normal data-[state=checked]:border-accent data-[state=checked]:bg-accent-soft coarse:h-auto"
    >
      {choice.pictures.desktop.length + choice.pictures.phone.length > 0 && (
        <span className="hidden h-16 w-28 shrink-0 overflow-hidden rounded-control border border-seam bg-canvas @3xl:block">
          {thumb && <Picture runID={runID} picture={thumb} thumbnail />}
        </span>
      )}
      <span className="flex min-w-0 flex-col items-start gap-1">
        <span className="break-words"><span className="text-muted">{choice.letter}</span> <span className="text-text">{choice.label}</span></span>
        {picked && <span className="hidden h-5 items-center rounded-chip bg-accent-soft px-1.5 text-ui-sm text-accent @3xl:inline-flex">Agent’s pick</span>}
      </span>
    </RadioPillsItem>
  )
}

function Frame({ runID, choice, viewport, label, shown }: {
  runID: string
  choice: Choice
  viewport: Viewport
  label?: boolean
  shown?: [number, (index: number) => void]
}) {
  const pictures = choice.pictures[viewport]
  const own = useState(0)
  const [index, setIndex] = shown ?? own
  const at = Math.min(index, Math.max(pictures.length - 1, 0))
  const picture: QuestionPicture | undefined = pictures[at]
  const Icon = sizeIcon[viewport]
  // A tall phone picture alone is held lower so the actions stay on screen; beside the desktop one it keeps its shape.
  const cap = viewport === 'phone' && !label ? 'min(28rem,38dvh)' : 'min(24rem,55dvh)'
  // A frame of known shape fits its picture, centred; one of unknown shape takes the width at the cap's height.
  const shape = picture?.width && picture.height
    ? { aspectRatio: `${picture.width} / ${picture.height}`, width: `min(100%, calc(${cap} * ${picture.width} / ${picture.height}))` }
    : undefined
  return (
    <figure className="flex min-w-0 flex-col gap-2">
      {label && <figcaption className="flex items-center gap-1.5 text-ui-sm text-muted"><Icon aria-hidden className="size-3.5" />{sizeLabel[viewport]}</figcaption>}
      <div
        className={cn('relative mx-auto overflow-hidden rounded-panel border border-seam bg-canvas', !shape && (viewport === 'phone' && !label ? 'h-[min(28rem,38dvh)] w-full' : 'h-[min(24rem,55dvh)] w-full'))}
        style={shape}
      >
        {picture ? (
          <>
            <Picture
              key={`${picture.packet_id}/${picture.artifact_id}`}
              runID={runID}
              picture={picture}
              name={`${choice.letter}, ${choice.label}, ${sizeLabel[viewport]}, picture ${at + 1} of ${pictures.length}`}
            />
          </>
        ) : (
          <p className="grid size-full place-items-center p-4 text-center text-ui-sm text-muted">
            {choice.pictures.desktop.length + choice.pictures.phone.length === 0 ? 'No picture for this option.' : viewport === 'desktop' ? 'No desktop picture.' : 'No phone picture.'}
          </p>
        )}
      </div>
      {pictures.length > 1 && (
        <div className="flex flex-wrap items-center gap-2 text-ui-sm text-muted">
          <Button size="sm" variant="secondary" className={tall} disabled={at === 0} onClick={() => setIndex(at - 1)}>Previous picture</Button>
          <span>{`${at + 1} of ${pictures.length}`}</span>
          <Button size="sm" variant="secondary" className={tall} disabled={at === pictures.length - 1} onClick={() => setIndex(at + 1)}>Next picture</Button>
        </div>
      )}
      {picture && <p className="sr-only" aria-live="polite">{`Showing ${sizeLabel[viewport]}, picture ${at + 1} of ${pictures.length}.`}</p>}
      {picture && !label && (
        <Caption choice={choice} caption={picture.caption}>
          <Revision picture={picture} />
          <ZoomButton runID={runID} choice={choice} viewport={viewport} picture={picture} />
        </Caption>
      )}
    </figure>
  )
}

function Caption({ choice, caption, children }: { choice: Choice; caption: string; children: ReactNode }) {
  return (
    <div className="flex flex-wrap items-center justify-between gap-x-3 gap-y-1 text-ui-sm">
      <span className="min-w-0"><span className="text-text">{choice.letter} · {choice.label} </span><span className="text-muted">{caption}</span></span>
      <span className="ml-auto flex items-center gap-2">{children}</span>
    </div>
  )
}

function ZoomButton({ runID, choice, viewport, picture }: { runID: string; choice: Choice; viewport: Viewport; picture: QuestionPicture }) {
  const [zoomed, setZoomed] = useState(false)
  const [opens, setOpens] = useState(0)
  const opener = useRef<HTMLButtonElement>(null)
  if (picture.expired) return null
  return (
    <>
      <Button
        variant="secondary"
        size="icon"
        label={`Zoom ${choice.label}`}
        ref={opener}
        className="size-11"
        onClick={() => {
          setOpens(opens + 1)
          setZoomed(true)
        }}
      >
        <ZoomIn />
      </Button>
      <Zoom key={opens} runID={runID} choice={choice} start={{ viewport, picture }} open={zoomed} onOpenChange={setZoomed} opener={opener} />
    </>
  )
}

function CompareView({ runID, choice }: { runID: string; choice: Choice }) {
  const desktopAt = useState(0)
  const phoneAt = useState(0)
  const desktop = choice.pictures.desktop[Math.min(desktopAt[0], choice.pictures.desktop.length - 1)]
  const phone = choice.pictures.phone[Math.min(phoneAt[0], choice.pictures.phone.length - 1)]
  const sameRevision = desktop.verified === phone.verified && desktop.revision === phone.revision
  return (
    <div className="flex flex-col gap-2">
      <div className="grid grid-cols-[minmax(0,3fr)_minmax(0,1fr)] items-start gap-3 rounded-panel border border-seam bg-chrome p-3">
        <Frame runID={runID} choice={choice} viewport="desktop" label shown={desktopAt} />
        <Frame runID={runID} choice={choice} viewport="phone" label shown={phoneAt} />
      </div>
      <Caption choice={choice} caption={desktop.caption === phone.caption ? desktop.caption : `Desktop: ${desktop.caption} · Phone: ${phone.caption}`}>
        {sameRevision ? <Revision picture={desktop} /> : (
          <span className="flex flex-wrap gap-x-3 text-muted">
            <span className="flex items-center gap-1">Desktop <Revision picture={desktop} /></span>
            <span className="flex items-center gap-1">Phone <Revision picture={phone} /></span>
          </span>
        )}
        <ZoomButton runID={runID} choice={choice} viewport="desktop" picture={desktop} />
      </Caption>
    </div>
  )
}

function Revision({ picture }: { picture: QuestionPicture }) {
  if (!picture.verified || !picture.revision) {
    return (
      <span className="flex items-center gap-1 text-muted" title="The session couldn’t verify which code produced this picture.">
        <GitCommitHorizontal aria-hidden className="size-3.5" />
        Revision unknown
        <span className="sr-only">. The session couldn’t verify which code produced this picture.</span>
      </span>
    )
  }
  return <span className="flex items-center gap-1 font-mono text-muted"><GitCommitHorizontal aria-hidden className="size-3.5" />{picture.revision.slice(0, 7)}</span>
}

/**
 * Words for a decision. A draft keeps the version it was written against, through edits, until the person takes the
 * notice beside it back to the decision (`onReview`), which shows the new pictures; until then it cannot be sent, so
 * words never go with a version whose pictures the person has not seen.
 */
function Words({ question: q, title, busy, followUp, onSend, onCancel, onReview }: {
  question: AttentionQuestion
  title: string
  busy: boolean
  followUp: boolean
  onSend: (text: string) => void
  onCancel: () => void
  onReview: () => void
}) {
  const version = q.version ?? 1
  const pictures = picturesOf(q)
  const saved = useWordDrafts((s) => s[q.id])
  const draft = saved?.text ?? ''
  const behind = saved !== undefined && saved.version !== version
  const [empty, setEmpty] = useState(false)
  const send = () => {
    if (busy || behind) return
    if (!draft.trim()) setEmpty(true)
    else onSend(draft.trim())
  }
  return (
    <form
      className="flex flex-col gap-3"
      onSubmit={(event) => {
        event.preventDefault()
        send()
      }}
    >
      <label htmlFor={`words-${q.id}`} className="flex items-center gap-1.5 text-ui-sm text-text">
        <MessageSquare aria-hidden className="size-3.5" />
        {followUp ? 'Follow up in words' : 'Answer in words'}
      </label>
      {behind && (
        <Callout
          tone="needs-you"
          role="status"
          actions={(
            <Button size="sm" variant="secondary" className={tall} onClick={onReview}>
              {pictures && saved.pictures !== pictures ? 'View new pictures' : 'Back to decision'}
            </Button>
          )}
        >
          {pictures && saved.pictures !== pictures ? 'New pictures are ready. Review them before confirming.' : 'This decision changed. Review it again.'}
        </Callout>
      )}
      <Textarea
        id={`words-${q.id}`}
        autoFocus
        rows={2}
        aria-label={`Answer to ${title}`}
        placeholder="Your answer…"
        value={draft}
        onChange={(event) => {
          setEmpty(false)
          setDraft(q.id, saved ? { ...saved, text: event.target.value } : { text: event.target.value, version, pictures })
        }}
        onKeyDown={(event) => {
          if (!event.nativeEvent.isComposing && (event.metaKey || event.ctrlKey) && event.key === 'Enter') {
            event.preventDefault()
            send()
          }
        }}
      />
      {empty && <p role="alert" className="text-ui-sm text-state-failed">Enter an answer before sending.</p>}
      <div className="flex justify-end gap-2">
        <Button type="button" variant="secondary" className={tall} aria-disabled={busy || undefined} onClick={() => !busy && onCancel()}>Cancel</Button>
        <Button type="submit" className={tall} aria-disabled={busy || behind || undefined}>
          {!followUp && <ArrowUp aria-hidden className="size-4" />}
          {followUp ? 'Launch a follow-up' : 'Send answer'}
        </Button>
      </div>
    </form>
  )
}

/**
 * One decision in Focus: its options in the asker's order, their pictures at a chosen size, and Confirm. Choosing
 * an option or a size sends nothing; Confirm sends the option with the version on screen, under one key per answer.
 * A session that ended with nothing to read the answer gets a follow-up session instead, as on its plain card.
 */
export function Decision({ item, position, total, blockers, onBack, onReview, onSent, onClosed, onHistory }: {
  item: AttentionItem
  position: number
  total: number
  /** Other questions of the group that block work. */
  blockers: AttentionItem[]
  onBack: () => void
  onReview: (questionID: string) => void
  onSent: (sent: Sent) => void
  onClosed: () => void
  /** Past questions, where an answer given elsewhere shows. */
  onHistory: () => void
}) {
  const q = item.question!
  const version = q.version ?? 1
  const all = choices(q)
  const defaulted = q.state === 'defaulted'
  const stored = useAnswerRefusals((s) => s[q.id])
  const refusal = stored?.text
  const problem = stored?.kind
  const marks = useOutdated()
  const proofFor = (option: string) => proofOf(q, option) ?? (markOf(q.id, version, option) in marks ? { kind: 'outdated' as const, words: marks[markOf(q.id, version, option)] } : undefined)
  // An option is confirmed only on its own pictures while they still show the session's code, and a late answer never
  // repeats the default the session already went ahead with; words stay possible in every case.
  const wentAhead = (option: string) => defaulted && option === q.default
  const allowed = (op: Operation) => op.kind !== 'option' || !(proofFor(op.option) || wentAhead(op.option))
  const [selected, setSelected] = useState<string | undefined>(q.pick !== undefined && !wentAhead(q.pick) ? q.pick : undefined)
  const pictures = picturesOf(q)
  const shown = useRef({ version, pictures })
  // What changed since the person last saw it: its pictures, or only its text or options.
  const [replaced, setReplaced] = useState<'pictures' | 'changed' | undefined>(() => {
    const draft = useWordDrafts.getState()[q.id]
    if (draft === undefined || draft.version === version) return undefined
    return pictures && draft.pictures !== pictures ? 'pictures' : 'changed'
  })
  if (shown.current.version !== version) {
    const before = shown.current.pictures
    shown.current = { version, pictures }
    setSelected(undefined)
    setReplaced(pictures && before !== pictures ? 'pictures' : 'changed')
  }
  const choice = choiceOf(q, selected)
  const proof = choice && proofFor(choice.id)
  const outdated = proof?.kind === 'outdated'
  const expired = proof?.kind === 'expired'
  // Unset until the person picks a size; until then each option shows a size it has.
  const [size, setSize] = useState<Size>()
  const [writing, setWriting] = useState(false)
  const shownArea = useRef<HTMLDivElement>(null)
  const [busy, setBusy] = useState(false)
  const attempt = useAttempts((s) => s[q.id])
  const draft = useWordDrafts((s) => s[q.id])
  const late = usePastDeadline(busy)
  const run = useStore((s) => s.runs[item.run_id])
  const viewer = useStore((s) => s.info?.member.id)
  const holder = run?.controller_member_id && run.controller_member_id !== viewer ? run.controller_member_id : undefined
  const holderName = useStore((s) => (holder ? memberName(s, holder) : undefined))
  const pick = choiceOf(q, q.pick)
  const fallback = choiceOf(q, q.default)
  const hasPictures = all.some((c) => c.pictures.desktop.length + c.pictures.phone.length > 0)
  const canCompare = choice !== undefined && choice.pictures.desktop.length > 0 && choice.pictures.phone.length > 0
  const fits: Viewport = choice?.pictures.desktop.length || !choice?.pictures.phone.length ? 'desktop' : 'phone'
  const view: Size = size === undefined || (size === 'compare' && !canCompare) ? fits : size
  const followUp = q.ended === true && !q.to_parent && !defaulted
  const answers = !holder && problem !== 'answered' && (!defaulted || q.answers === true)

  const to = q.ended && q.to_parent ? 'parent' : 'session'
  const sentOf = (op: Operation): Sent | undefined =>
    op.kind === 'option' ? { kind: 'option', choice: choiceOf(q, op.option)!, to } : op.kind === 'words' ? { kind: 'words', text: op.text, to } : undefined

  const submit = async (op: Operation) => {
    if (busy || !allowed(op)) return
    if (followUp && op.kind !== 'dismiss') {
      setAttempt(q.id, undefined)
      useStore.getState().openLaunchWithTask(followUpTask(item, q, op.kind === 'option' ? { option_id: op.option } : { text: op.text }), undefined, { question: q.id, workspace: item.workspace_id })
      return
    }
    const reserved = pendingOf(q.id, version, op)
    const key = pending.get(reserved) ?? randomID('answer')
    if (op.kind !== 'dismiss') pending.set(reserved, key)
    const seq = ++sends
    setAttempt(q.id, { version, op, key, seq, uncertain: false })
    const current = () => useAttempts.getState()[q.id]?.seq === seq
    setBusy(true)
    setReplaced(undefined)
    refused(q.id)
    const same = sameIdentity()
    try {
      const result = op.kind === 'dismiss'
        ? await api.questionDismiss(q.id)
        : await api.questionAnswer(q.id, op.kind === 'option' ? { option_id: op.option } : { text: op.text }, { version, idempotency_key: key })
      for (const reservation of [...pending.keys()]) if (reservation.startsWith(`${q.id}\n`)) pending.delete(reservation)
      if (!same() || !current()) return
      setAttempt(q.id, undefined)
      answeredHere.add(q.id)
      if (op.kind === 'words' && useWordDrafts.getState()[q.id]?.text.trim() === op.text) setDraft(q.id, undefined)
      const sent = sentOf(op)
      if (sent) onSent({ ...sent, to: result.state === 'answered_late' ? 'late' : sent.to })
      else onClosed()
    } catch (err) {
      if (definite(err)) pending.delete(reserved)
      if (!same() || !current()) return
      const kind = refusalOf(err)
      setAttempt(q.id, definite(err) ? undefined : { version, op, key, seq, uncertain: true })
      if (kind === 'changed') setSelected(undefined)
      if (kind === 'outdated' && op.kind === 'option') useOutdated.setState({ [markOf(q.id, version, op.option)]: message(err) })
      refused(q.id, { title: item.title, text: kind === 'answered' ? 'This decision was answered elsewhere.' : message(err), kind: kind === 'failed' ? undefined : kind })
    } finally {
      if (same()) setBusy(false)
      void refreshAttention()
    }
  }

  // The notice's way back: the words take the version on screen, and an option with pictures opens so the new
  // pictures are in front of the person, at any width; opening one for viewing sends nothing.
  const review = () => {
    if (draft) setDraft(q.id, { ...draft, version, pictures })
    setWriting(false)
    setReplaced(undefined)
    const shown = [pick, ...all].find((c) => c && c.pictures.desktop.length + c.pictures.phone.length > 0)
    if (shown) setSelected(shown.id)
    requestAnimationFrame(() => shownArea.current?.scrollIntoView?.({ block: 'nearest' }))
  }

  const ask = useAsks((s) => s[askOf(q)])
  // A message to a session that waits on its own needs-input question would answer that question instead.
  const awaitsInput = useAttention((s) => (s.items ?? []).some((other) => other.run_id === item.run_id && other.question?.source === 'needs-input' && other.question.id !== q.id && !other.question.ended))
  const blocked = outdated || expired
  const canAsk = blocked && !q.ended && answers && !awaitsInput
  const askForPictures = () => canAsk && void requestPictures(item.run_id, q)
  const confirmable = choice !== undefined && allowed({ kind: 'option', option: choice.id })
  const confirm = () => {
    if (confirmable) void submit({ kind: 'option', option: choice.id })
  }
  // Retry only resends the record as it failed, while it is still what the person has on screen.
  const retry = attempt?.uncertain && attempt.version === version && allowed(attempt.op) && (
    attempt.op.kind === 'dismiss'
      || !followUp && (attempt.op.kind === 'option' ? attempt.op.option === selected : draft?.version === version && draft.text.trim() === attempt.op.text)
  ) ? attempt.op : undefined
  const verb = followUp ? 'Follow up:' : 'Confirm'
  const defaultLine = fallback && q.deadline && !defaulted && (
    <>
      <Clock aria-hidden className="size-4" />
      {`Default at ${clockTime(q.deadline)} · ${fallback.letter} (${fallback.label})`}
    </>
  )
  return (
    <section aria-label={`Review ${q.text}`} className="@container flex flex-col gap-3">
      <div className="flex items-center gap-2">
        <Button variant="ghost" onClick={onBack} className={cn('-ml-2 min-w-0', tall)}>
          <ArrowLeft aria-hidden className="size-4" />
          <span className="truncate">{`Back to ${item.title}`}</span>
        </Button>
        <span className="ml-auto shrink-0 text-ui-sm text-muted tabular-nums">{`${position} of ${total}`}</span>
        {blockers.length > 0 && (
          <Button variant="secondary" onClick={() => onReview(blockers[0].question!.id)} className={cn('shrink-0 text-state-needs-you', tall)}>
            <CircleAlert aria-hidden className="size-4" />
            {`${blockers.length} blocking`}
          </Button>
        )}
      </div>
      <h2 className="text-title break-words text-text">{q.text}</h2>
      {pick && (
        <p className="text-ui-sm">
          <span className="text-accent">{`Agent picks ${pick.letter}`}</span>
          {q.reason && <span className="ml-2 text-muted">{q.reason}</span>}
        </p>
      )}
      {defaultLine && <p className="flex items-center gap-1.5 text-ui-sm text-muted @3xl:hidden">{defaultLine}</p>}
      {defaulted && fallback && <p className="text-ui-sm text-muted">Went ahead with: <span className="text-text">{`${fallback.letter} (${fallback.label})`}</span></p>}
      {q.ended && (
        <p className="text-ui-sm text-muted">
          {defaulted
            ? 'The session ended, so it takes no other answer now.'
            : q.to_parent
              ? 'The session ended: your answer goes to its parent session.'
              : 'The session ended: nothing reads an answer now. Launch a follow-up session with your answer, or dismiss the question.'}
        </p>
      )}
      {outdated && (
        <Callout ref={problem === 'outdated' ? focusOnShow : undefined} tabIndex={-1} tone="needs-you" role={problem === 'outdated' ? 'alert' : 'status'} title={<span className="flex items-center gap-1.5"><CircleAlert aria-hidden className="size-4 shrink-0" />Pictures out of date</span>} className="outline-none">
          {'before' in proof ? `The code moved from ${proof.before} to ${proof.after}. Ask for new pictures before choosing.` : proof.words}
        </Callout>
      )}
      {expired && <Callout tone="needs-you" role="status" title={<span className="flex items-center gap-1.5"><CircleAlert aria-hidden className="size-4 shrink-0" />Pictures expired</span>}>The session no longer has these pictures.</Callout>}
      {replaced === 'pictures' && <Callout tone="needs-you" role="status">New pictures are ready. Review them before confirming.</Callout>}
      {replaced === 'changed' && problem !== 'changed' && <Callout tone="needs-you" role="status">This decision changed. Review it again.</Callout>}
      {problem === 'changed' && (
        <Callout ref={focusOnShow} tabIndex={-1} tone="needs-you" role="alert" title="This decision changed. Review it again." className="outline-none">
          {refusal}
        </Callout>
      )}
      {hasPictures && !expired && (
        <RadioPills aria-label="Picture size" value={view} onValueChange={(value) => setSize(value as Size)} className="grid w-full grid-cols-3 @3xl:flex @3xl:w-max">
          {(['desktop', 'phone', 'compare'] as const).map((value) => {
            const Icon = sizeIcon[value]
            return (
              <RadioPillsItem key={value} value={value} disabled={value === 'compare' && !canCompare} aria-label={value === 'compare' ? 'Compare desktop and phone' : sizeLabel[value]} className={cn('justify-center', tall)}>
                <Icon aria-hidden className="size-4" />
                {sizeLabel[value]}
              </RadioPillsItem>
            )
          })}
        </RadioPills>
      )}
      {choice && !canCompare && choice.pictures.desktop.length + choice.pictures.phone.length > 0 && (
        <p className="text-ui-sm text-muted">Compare needs both a desktop and a phone picture.</p>
      )}
      <p className="sr-only" aria-live="polite">{choice ? `Selected ${choice.letter}, ${choice.label}.` : ''}</p>
      <div ref={shownArea} className="flex flex-col gap-3 @3xl:grid @3xl:grid-cols-[16rem_minmax(0,1fr)] @3xl:items-start">
        <RadioGroup
          aria-label={`Options for ${q.text}`}
          value={selected ?? ''}
          onValueChange={setSelected}
          orientation="vertical"
          className="grid w-full grid-cols-[repeat(auto-fit,minmax(6rem,1fr))] gap-2 @3xl:grid-cols-1"
        >
          {all.map((c) => <OptionTile key={c.id} runID={item.run_id} choice={c} picked={c.id === q.pick} />)}
        </RadioGroup>
        {hasPictures && (
          choice ? (
            view === 'compare' ? (
              <CompareView key={choice.id} runID={item.run_id} choice={choice} />
            ) : (
              <Frame key={`${choice.id}/${view}`} runID={item.run_id} choice={choice} viewport={view} />
            )
          ) : (
            <p className="grid h-[24rem] place-items-center rounded-panel border border-seam bg-canvas text-ui-sm text-muted">Choose an option or answer in words.</p>
          )
        )}
      </div>
      <div className={cn('flex flex-col gap-3 border-t border-seam pt-3', !writing && '@3xl:flex-row @3xl:items-center')}>
        {defaultLine && !writing && <p className="hidden items-center gap-1.5 text-ui-sm text-muted @3xl:flex">{defaultLine}</p>}
        {defaulted && !q.ended && !holder && q.answers !== true && <p className="text-ui-sm text-muted">You can no longer answer this decision.</p>}
        {holder && <p className="text-ui-sm text-muted">{`${holderName} controls this session, so the question is theirs to answer.`}</p>}
        {problem === 'answered' && (
          <div className="flex flex-wrap items-center gap-3">
            <p ref={focusOnShow} tabIndex={-1} role="alert" className="text-ui-sm text-text outline-none">This decision was answered elsewhere.</p>
            <Button variant="secondary" className={tall} onClick={onHistory}>View answer</Button>
          </div>
        )}
        {blocked && q.ended && <p className="text-ui-sm text-muted">This session has ended. New pictures are unavailable.</p>}
        {blocked && ask?.state === 'failed' && (
          <div className="flex flex-wrap items-center gap-3">
            <div ref={focusOnShow} tabIndex={-1} role="alert" className="min-w-0 flex-1 text-ui-sm outline-none">
              <p className="text-state-failed">Could not ask for new pictures</p>
              <p className="break-words text-muted">{ask.error}</p>
            </div>
            {canAsk && <Button variant="secondary" className={tall} onClick={askForPictures}>Retry</Button>}
          </div>
        )}
        {refusal && !problem && (
          <div className="flex flex-wrap items-center gap-3">
            <div ref={focusOnShow} tabIndex={-1} role="alert" className="min-w-0 flex-1 text-ui-sm outline-none">
              <p className="text-state-failed">Could not send your answer</p>
              <p className="break-words text-muted">{refusal}</p>
            </div>
            {retry && answers && (
              <Button variant="secondary" className={tall} aria-disabled={busy || undefined} onClick={() => void submit(retry)}>Retry</Button>
            )}
          </div>
        )}
        {answers && (writing ? (
          <div className="w-full">
            <Words question={q} title={item.title} busy={busy} followUp={followUp} onSend={(text) => void submit({ kind: 'words', text })} onCancel={() => setWriting(false)} onReview={review} />
          </div>
        ) : (
          <div className="flex flex-wrap gap-2 @3xl:ml-auto @3xl:flex-nowrap">
            {q.ended && !defaulted && (
              <Button variant="secondary" className={cn('flex-1', tall)} aria-disabled={busy || undefined} onClick={() => void submit({ kind: 'dismiss' })}>Dismiss</Button>
            )}
            <Button variant="secondary" className={cn('flex-1', tall)} aria-disabled={busy || undefined} onClick={() => !busy && setWriting(true)}>
              <MessageSquare aria-hidden className="size-4" />
              {followUp ? 'Follow up in words' : 'Answer in words'}
            </Button>
            {blocked && ask?.state === 'requested' && (
              <p role="status" className="flex min-h-11 flex-1 items-center gap-1.5 text-ui-sm text-text @3xl:order-first @3xl:whitespace-nowrap">
                <Check aria-hidden className="size-4 shrink-0 text-state-done" />
                New pictures requested. This decision is still open.
              </p>
            )}
            {blocked ? canAsk && ask?.state !== 'requested' && ask?.state !== 'failed' && (
              <Button key="ask" className={cn('flex-1', tall, focusRingInset)} aria-disabled={ask?.state === 'asking' || undefined} onClick={askForPictures}>
                <RefreshCw aria-hidden className="size-4" />
                {ask?.state === 'asking' ? 'Asking for new pictures…' : 'Ask for new pictures'}
              </Button>
            ) : (
              <Button key="confirm" className={cn('flex-1', tall, focusRingInset)} disabled={!confirmable} aria-disabled={busy || undefined} onClick={confirm}>
                {busy ? (late ? 'Checking whether your answer was sent…' : 'Sending…') : confirmable ? (
                  <>
                    <Check aria-hidden className="size-4" />
                    <span className="@3xl:hidden">{`${verb} ${choice.letter}`}</span>
                    <span className="hidden @3xl:inline">{`${verb} ${choice.letter} · ${choice.label}`}</span>
                  </>
                ) : 'Choose an option or answer in words.'}
              </Button>
            )}
          </div>
        ))}
      </div>
    </section>
  )
}
