import { useContext, useEffect, useId, useRef, useState, type ReactNode } from 'react'
import { create, type StoreApi } from 'zustand'
import { useShallow } from 'zustand/react/shallow'
import { ArrowLeft, ArrowUp, Check, ChevronLeft, ChevronRight, CircleAlert, Clock, Columns2, GitCommitHorizontal, Info, MessageSquare, Monitor, RefreshCw, Smartphone, ZoomIn } from '@/components/icons'
import { AssistantPick, RecommendBeside } from '@/components/assistant/screens/recommend-line'
import { AssistantSheet } from '@/components/assistant/suggestion'
import { blocks, choices, choiceOf, proofOf, reasonOf, refusalOf, type Choice, type Viewport } from '@/components/focus/decisions'
import { Picture } from '@/components/focus/picture'
import { Zoom } from '@/components/focus/zoom'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import { Callout } from '@/components/ui/callout'
import { RadioGroup } from '@/components/ui/radio'
import { RadioPills, RadioPillsItem } from '@/components/ui/radio-pills'
import { Textarea } from '@/components/ui/textarea'
import { api } from '@/lib/api'
import { clockTime, message } from '@/lib/format'
import { memberName } from '@/lib/member-name'
import { allowed as permitted } from '@/lib/permissions'
import type { AttentionItem, AttentionQuestion, QuestionPicture, ShownCheckout } from '@/lib/types'
import { cn, focusRingInset, randomID } from '@/lib/utils'
import { answeredHere, followUpTask, noteHome, onWorkspaceLost, reaches, refused, useAnswerRefusals } from '@/routes/needs-you/ask-card'
import { readOnce, refreshAttention, useAttention } from '@/routes/needs-you/attention'
import { sameIdentity, useStore } from '@/store'
import { refusedByServer, usePastDeadline } from '@/store/optimistic'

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
type Operation = { kind: 'option'; option: string; checkout?: ShownCheckout } | { kind: 'words'; text: string } | { kind: 'dismiss' }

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
export const useAttempts = create<Record<string, Attempt>>(() => ({}))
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

/** Questions with a send in flight, from any view of them: one at a time per question. */
export const useBusy = create<Record<string, true>>(() => ({}))

const setBusy = (id: string, busy: boolean) =>
  useBusy.setState((all) => {
    const { [id]: _, ...rest } = all
    return busy ? { ...rest, [id]: true } : rest
  }, true)

/**
 * A request for new pictures sent from here: `by` is the surface that sent it, and `reason` the server's refusal reason.
 */
interface Ask {
  state: 'asking' | 'requested' | 'failed'
  error?: string
  reason?: string
  by?: string
}

/** Each request for new pictures sent from here, by question and version, kept while the person looks elsewhere. */
export const useAsks = create<Record<string, Ask>>(() => ({}))
const askOf = (q: AttentionQuestion) => `${q.id}\n${q.version ?? 1}`
const setAsk = (id: string, ask: Ask) => useAsks.setState({ [id]: ask })
// One key per question version, kept until the server settles it, so a retry cannot ask twice.
const askKeys = new Map<string, string>()
// Refusals a resend under this version cannot get past; reading the decision again can.
const settles = new Set(['version_changed', 'question_closed', 'session_ended', 'no_pictures'])
// The failure that takes focus as it appears, by surface and question version; the render that shows it uses it up.
let focusFailure: string | undefined

/** Asks the asking session for new pictures of the version on screen; the decision stays open. */
async function askForPictures(item: AttentionItem, q: AttentionQuestion, surface: string, control: HTMLElement) {
  const id = askOf(q)
  if (useAsks.getState()[id]?.state === 'asking' || !reaches(item.workspace_id)) return
  const key = askKeys.get(id) ?? randomID('pictures')
  askKeys.set(id, key)
  setAsk(id, { state: 'asking', by: surface })
  const same = sameIdentity()
  // Losing the workspace drops the key, so a request sent before that settles nothing sent after it.
  const ours = () => same() && reaches(item.workspace_id) && askKeys.get(id) === key
  try {
    await api.questionPicturesRequest(q.id, q.version ?? 1, key)
    if (!ours()) return
    askKeys.delete(id)
    setAsk(id, { state: 'requested', by: surface })
  } catch (err) {
    if (!ours()) return
    if (refusedByServer(err)) askKeys.delete(id)
    const reason = reasonOf(err)
    // The control is replaced while it asks only when Retry pressed it; focus left on nothing still belongs to it.
    const held = document.activeElement === control || (!control.isConnected && (document.activeElement === null || document.activeElement === document.body))
    if (held) focusFailure = `${surface}\n${id}`
    setAsk(id, { state: 'failed', error: message(err), reason, by: surface })
  } finally {
    void refreshAttention()
  }
}

/** How long Confirm on a decision with pictures waits for its list read before it sends with what the screen shows. */
export const confirmReadMs = 1500

/** Scroll padding for the tallest pinned row a scroller holds; with none left it is cleared. */
function roomFor(scroller: HTMLElement) {
  const rows = [...scroller.querySelectorAll<HTMLElement>('[data-actions]')]
  if (rows.length === 0) scroller.style.removeProperty('--actions-height')
  else scroller.style.setProperty('--actions-height', `${Math.max(...rows.map((row) => row.offsetHeight))}px`)
}

/** How far the focused control reached under a decision's actions when focus or the person's scrolling last placed it. */
type Placed = { target: Element | null; hidden: number }

/**
 * A browser counts a control partly behind a decision's pinned actions as in view, so focus that lands there scrolls it
 * clear. A layout change scrolls only by the overlap it adds to where the control was placed, never to one below them.
 */
function clearOfActions(row: HTMLElement | null, target: Element, placed: Placed, moved: boolean) {
  const scroller = row?.closest<HTMLElement>('[data-pinned-actions]')
  if (!row || !scroller || !scroller.contains(target) || row.contains(target)) return
  const box = target.getBoundingClientRect()
  const pinned = row.getBoundingClientRect()
  const hidden = box.bottom - pinned.top
  const before = placed.target === target ? placed.hidden : undefined
  placed.target = target
  placed.hidden = hidden
  if (moved && (before === undefined || box.top >= pinned.bottom)) return
  const added = before !== undefined && moved ? hidden - Math.max(before, 0) : hidden
  if (hidden <= 0 || added <= 0.5) return
  const kept = moved && before !== undefined && before > 0
  scroller.scrollBy({ top: kept ? added : hidden + 12 })
  placed.hidden = kept ? before : -12
}

/**
 * For the scroller a decision sits in: its actions stay at the bottom while the rest scrolls, and a control scrolled into
 * view stops above them, by the room the decision measures for them.
 */
export const pinnedActions = 'has-[[data-actions]]:scroll-pb-[calc(var(--actions-height,6rem)+0.75rem)] [&_[data-actions]]:sticky [&_[data-actions]]:bottom-0 [&_[data-actions]]:z-10 [&_[data-actions]]:pb-3'

/** What the screen shows of a decision with one option chosen; a read that changes it stops Confirm. */
const shownOf = (q: AttentionQuestion | undefined, option: string) => q && JSON.stringify([
  q.version ?? 1, q.state, q.ended, q.to_parent, q.answers, proofOf(q, option),
  q.options?.find((o) => o.id === option)?.pictures?.map((p) => [p.digest, p.expired === true]),
  q.pictures_requested?.by_name, q.pictures_requested?.at,
])

const listed = (list: { items?: AttentionItem[] | null; optional?: AttentionItem[]; ignored?: AttentionItem[]; defaulted?: AttentionItem[] }, questionID: string) => {
  for (const items of [list.items, list.optional, list.ignored, list.defaulted]) {
    const found = items?.find((i) => i.question?.id === questionID)
    if (found) return found.question
  }
}

/**
 * Reads the list once for Confirm, waiting at most `confirmReadMs`, so the server records the checkout a fresh read
 * observed. Only Confirm compares it; a read that lands later, fails or is refused is undefined.
 */
async function readForConfirm() {
  let timer: ReturnType<typeof setTimeout> | undefined
  const read = await Promise.race([readOnce(), new Promise<undefined>((resolve) => (timer = setTimeout(() => resolve(undefined), confirmReadMs)))])
  clearTimeout(timer)
  return read
}

/** The press that owns each question's send, from its read to its answer: losing the workspace or the person ends it for good. */
const presses = new Map<string, object>()

/** Whether the viewer is the one the server takes this session's answers from now, as the controls show it. */
function standing(s: ReturnType<typeof useStore.getState>, item: AttentionItem) {
  const run = s.runs[item.run_id]
  const viewer = s.info?.member.id
  // The member in control, else the owner while nobody is. A run not loaded here leaves it to the list.
  const vacant = run?.controller_member_id === ''
  const recipient = vacant ? run.member_id : run?.controller_member_id
  const holder = recipient && recipient !== viewer ? recipient : undefined
  const role = s.workspaces[item.workspace_id]?.role ?? s.info?.member.role ?? null
  const steers = !run || permitted('steer', { id: viewer ?? null, role }, { owner: run.member_id, protected: run.protected, steerOthers: s.workspaces[item.workspace_id]?.steer_others })
  return { holder, vacant, steers }
}

/** Options the server refused because their pictures expired, by question, version and option: a new version leaves them behind. */
export const useExpired = create<Record<string, true>>(() => ({}))
const markOf = (question: string, version: number, option: string) => `${question}\n${version}\n${option}`

useStore.subscribe((state, previous) => {
  if (state.identityKey === previous.identityKey) return
  useWordDrafts.setState({}, true)
  useAttempts.setState({}, true)
  useAsks.setState({}, true)
  useExpired.setState({}, true)
  useBusy.setState({}, true)
  pending.clear()
  askKeys.clear()
  presses.clear()
})

// Keys open with the question's id: alone, or followed by a line break and the version.
const ofLost = (key: string, lost: Set<string>) => lost.has(key.split('\n')[0])
const forget = <T,>(store: StoreApi<Record<string, T>>, lost: Set<string>) => {
  const all = store.getState()
  if (Object.keys(all).some((key) => ofLost(key, lost))) store.setState(Object.fromEntries(Object.entries(all).filter(([key]) => !ofLost(key, lost))), true)
}
onWorkspaceLost((lost) => {
  for (const store of [useWordDrafts, useAttempts, useAsks, useExpired, useBusy] as StoreApi<Record<string, unknown>>[]) forget(store, lost)
  for (const keys of [pending, askKeys, presses]) for (const key of [...keys.keys()]) if (ofLost(key, lost)) keys.delete(key)
})

const setDraft = (id: string, draft: Draft | undefined) =>
  useWordDrafts.setState((all) => {
    const { [id]: _, ...rest } = all
    return draft === undefined ? rest : { ...rest, [id]: draft }
  }, true)

/** What was sent; an option confirmed on out-of-date pictures carries their revision (`outdated`). */
export type Sent = ({ kind: 'option'; choice: Choice; outdated?: string } | { kind: 'words'; text: string }) & { to: 'session' | 'parent' | 'late' }

const sizeIcon = { desktop: Monitor, phone: Smartphone, compare: Columns2 }
const sizeLabel = { desktop: 'Desktop', phone: 'Phone', compare: 'Compare' }

/** A refusal takes focus when it appears, as the control that was pressed may have gone. */
const focusOnShow = (node: HTMLElement | null) => node?.focus()

function OptionTile({ runID, choice, picked, recommended }: { runID: string; choice: Choice; picked: boolean; recommended: boolean }) {
  const all = [...choice.pictures.desktop, ...choice.pictures.phone]
  const thumb = all.find((picture) => !picture.expired) ?? all[0]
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
      className="group h-auto min-h-11 w-full justify-start gap-3 rounded-card bg-canvas px-2.5 py-2 text-left text-ui whitespace-normal [&_img]:size-full shadow-card hover:bg-hover data-[state=checked]:bg-canvas data-[state=checked]:shadow-card-chosen data-[state=checked]:hover:bg-hover coarse:h-auto"
    >
      {choice.pictures.desktop.length + choice.pictures.phone.length > 0 && (
        <span className="hidden h-16 w-28 shrink-0 overflow-hidden rounded-control border border-seam bg-soft @3xl:block">
          {thumb && <Picture runID={runID} picture={thumb} thumbnail />}
        </span>
      )}
      <span className="flex min-w-0 flex-1 flex-col items-start gap-1">
        <span className="self-stretch break-words">
          {/* Floated, so only the first line makes room for it, and only on the chosen card. */}
          <Check aria-hidden className="float-right mt-0.75 ml-1.5 hidden size-3.5 text-text group-data-[state=checked]:block" />
          <span className="text-muted">{choice.letter}</span> <span className="text-text">{choice.label}</span>
        </span>
        {picked && <Badge>Agent’s pick</Badge>}
        {recommended && <AssistantPick />}
      </span>
    </RadioPillsItem>
  )
}

function Frame({ runID, choice, viewport, label, shown, fill }: {
  runID: string
  choice: Choice
  viewport: Viewport
  label?: boolean
  shown?: [number, (index: number) => void]
  /** Takes the height its row gives it and shows the top of the picture, as the phone picture beside the desktop one does. */
  fill?: boolean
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
  const shape = !fill && picture?.width && picture.height
    ? { aspectRatio: `${picture.width} / ${picture.height}`, width: `min(100%, calc(${cap} * ${picture.width} / ${picture.height}))` }
    : undefined
  return (
    <figure className={cn('min-w-0 gap-2', label ? 'row-span-full grid grid-cols-[minmax(0,1fr)] grid-rows-subgrid' : 'flex flex-col')}>
      {label && <figcaption className="flex items-center gap-1.5 text-ui-sm text-muted"><Icon aria-hidden className="size-3.5" />{sizeLabel[viewport]}</figcaption>}
      <div
        className={cn('relative mx-auto overflow-hidden rounded-panel border border-seam bg-canvas', fill ? 'min-h-24 w-full' : !shape && (viewport === 'phone' && !label ? 'h-[min(28rem,38dvh)] w-full' : 'h-[min(24rem,55dvh)] w-full'))}
        style={shape}
      >
        {picture ? (
          <>
            <Picture
              key={`${picture.packet_id}/${picture.artifact_id}`}
              runID={runID}
              picture={picture}
              name={`${choice.letter}, ${choice.label}, ${sizeLabel[viewport]}, picture ${at + 1} of ${pictures.length}`}
              crop={fill}
            />
          </>
        ) : (
          <p className="grid size-full place-items-center p-4 text-center text-ui-sm text-muted">
            {choice.pictures.desktop.length + choice.pictures.phone.length === 0 ? 'No picture for this option.' : viewport === 'desktop' ? 'No desktop picture.' : 'No phone picture.'}
          </p>
        )}
      </div>
      {pictures.length > 1 && (
        // In Compare a column can be narrower than a worded button, so its pager takes icons and wraps.
        <div className="flex flex-wrap items-center gap-2 text-ui-sm text-muted">
          {label ? (
            <>
              <Button size="icon" variant="secondary" label="Previous picture" disabled={at === 0} onClick={() => setIndex(at - 1)}><ChevronLeft /></Button>
              <span>{`${at + 1} of ${pictures.length}`}</span>
              <Button size="icon" variant="secondary" label="Next picture" disabled={at === pictures.length - 1} onClick={() => setIndex(at + 1)}><ChevronRight /></Button>
            </>
          ) : (
            <>
              <Button size="sm" variant="secondary" disabled={at === 0} onClick={() => setIndex(at - 1)}>Previous picture</Button>
              <span>{`${at + 1} of ${pictures.length}`}</span>
              <Button size="sm" variant="secondary" disabled={at === pictures.length - 1} onClick={() => setIndex(at + 1)}>Next picture</Button>
            </>
          )}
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
      <span className="min-w-0"><span className="text-text">{`${choice.letter}, ${choice.label}`}</span> <span className="text-muted">{caption}</span></span>
      <span className="ml-auto flex items-center gap-2">{children}</span>
    </div>
  )
}

function ZoomButton({ runID, choice, viewport, picture, sized }: { runID: string; choice: Choice; viewport: Viewport; picture: QuestionPicture; sized?: boolean }) {
  const [zoomed, setZoomed] = useState(false)
  const [opens, setOpens] = useState(0)
  const opener = useRef<HTMLButtonElement>(null)
  return (
    <>
      {!picture.expired && (
        <Button
          variant="secondary"
          size="icon"
          label={sized ? `Zoom ${choice.label}, ${sizeLabel[viewport]}` : `Zoom ${choice.label}`}
          ref={opener}
          onClick={() => {
            setOpens(opens + 1)
            setZoomed(true)
          }}
        >
          <ZoomIn />
        </Button>
      )}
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
      {/* Each figure takes the rows of its label, picture and pager, so both pictures share one height and pagers sit below it. */}
      <div className={cn('grid grid-cols-[minmax(0,2fr)_minmax(0,1fr)] gap-x-3 gap-y-2 rounded-panel border border-seam bg-soft p-3 @3xl:grid-cols-[minmax(0,3fr)_minmax(0,1fr)]', choice.pictures.desktop.length > 1 || choice.pictures.phone.length > 1 ? 'grid-rows-[auto_auto_auto]' : 'grid-rows-[auto_auto]')}>
        <Frame runID={runID} choice={choice} viewport="desktop" label shown={desktopAt} />
        <Frame runID={runID} choice={choice} viewport="phone" label shown={phoneAt} fill />
      </div>
      <Caption choice={choice} caption={desktop.caption === phone.caption ? desktop.caption : `Desktop: ${desktop.caption}. Phone: ${phone.caption}`}>
        {sameRevision ? <Revision picture={desktop} /> : (
          <span className="flex flex-wrap gap-x-3 text-muted">
            <span className="flex items-center gap-1">Desktop <Revision picture={desktop} /></span>
            <span className="flex items-center gap-1">Phone <Revision picture={phone} /></span>
          </span>
        )}
        <ZoomButton runID={runID} choice={choice} viewport="desktop" picture={desktop} sized />
        <ZoomButton runID={runID} choice={choice} viewport="phone" picture={phone} sized />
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

const emptyAnswer = 'Enter an answer before sending.'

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
  const blank = !draft.trim()
  const [empty, setEmpty] = useState(false)
  const field = useId()
  const send = () => {
    if (busy || behind) return
    if (blank) setEmpty(true)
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
      <label htmlFor={field} className="flex items-center gap-1.5 text-ui-sm text-text">
        <MessageSquare aria-hidden className="size-3.5" />
        {followUp ? 'Follow up in words' : 'Answer in words'}
      </label>
      {behind && (
        <Callout
          tone="needs-you"
          role="status"
          actions={(
            <Button size="sm" variant="secondary" onClick={onReview}>
              {pictures && saved.pictures !== pictures ? 'View new pictures' : 'Back to decision'}
            </Button>
          )}
        >
          {pictures && saved.pictures !== pictures ? 'New pictures are ready. Review them before confirming.' : 'This decision changed. Review it again.'}
        </Callout>
      )}
      <Textarea
        id={field}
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
      <div className="flex justify-end gap-2">
        {empty && <p role="alert" className="mr-auto min-w-0 self-center text-ui-sm text-state-failed">{emptyAnswer}</p>}
        <Button type="button" variant="secondary" aria-disabled={busy || undefined} onClick={() => !busy && onCancel()}>Cancel</Button>
        <Button
          type="submit"
          aria-disabled={busy || behind || blank || undefined}
          hint={blank ? emptyAnswer : undefined}
          aria-describedby={blank ? `${field}-blank` : undefined}
        >
          {!followUp && <ArrowUp aria-hidden className="size-4" />}
          {followUp ? 'Launch a follow-up' : 'Send answer'}
        </Button>
      </div>
      {blank && <p id={`${field}-blank`} className="sr-only">{emptyAnswer}</p>}
    </form>
  )
}

/**
 * One decision in Focus: its options in the asker's order, their pictures at a chosen size, and Confirm. Choosing
 * an option or a size sends nothing; Confirm sends the option with the version on screen, under one key per answer.
 * A session that ended with nothing to read the answer gets a follow-up session instead, as on its plain card.
 */
export function Decision({ item, position, total, blockers, surface, stepped, onBack, onReview, onSent, onClosed, onHistory }: {
  item: AttentionItem
  position: number
  total: number
  /** Inside the Assistant's order, whose header and Back place it, so it shows neither its own. */
  stepped?: boolean
  /** Other questions of the group that block work. */
  blockers: AttentionItem[]
  onBack: () => void
  onReview: (questionID: string) => void
  onSent: (sent: Sent) => void
  onClosed: () => void
  /** Past questions, where an answer given elsewhere shows. */
  onHistory: () => void
  /** Where it is shown: only the place that sent an answer moves focus to its outcome and announces it. */
  surface: string
}) {
  const q = item.question!
  const version = q.version ?? 1
  const sheet = useContext(AssistantSheet)
  noteHome(q.id, item.workspace_id)
  const all = choices(q)
  const defaulted = q.state === 'defaulted'
  const stored = useAnswerRefusals((s) => s[q.id])
  const refusal = stored?.text
  const problem = stored?.kind
  const marks = useExpired()
  const proofFor = (option: string) => (markOf(q.id, version, option) in marks ? { kind: 'expired' as const } : proofOf(q, option))
  // Out-of-date pictures warn and still confirm; an option whose pictures expired is refused, and a late answer never
  // repeats the default the session already went ahead with. Words stay possible in every case.
  const wentAhead = (option: string) => defaulted && option === q.default
  const allowed = (op: Operation) => op.kind !== 'option' || !(proofFor(op.option)?.kind === 'expired' || wentAhead(op.option))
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
  const actions = useRef<HTMLDivElement>(null)
  const decision = useRef<HTMLElement>(null)
  const placed = useRef<Placed>({ target: null, hidden: 0 })
  useEffect(() => {
    const row = actions.current
    const section = decision.current
    const scroller = row?.closest<HTMLElement>('[data-pinned-actions]')
    if (!row || !section || !scroller) return
    const resized = () => {
      roomFor(scroller)
      const active = document.activeElement
      if (active && section.contains(active)) clearOfActions(row, active, placed.current, true)
    }
    // Where the person scrolls the focused control is where they placed it.
    const scrolled = () => {
      const active = document.activeElement
      if (!active || !section.contains(active) || row.contains(active)) return
      placed.current = { target: active, hidden: active.getBoundingClientRect().bottom - row.getBoundingClientRect().top }
    }
    resized()
    const sized = new ResizeObserver(resized)
    sized.observe(row)
    sized.observe(section)
    scroller.addEventListener('scroll', scrolled, { passive: true })
    return () => {
      sized.disconnect()
      scroller.removeEventListener('scroll', scrolled)
      roomFor(scroller)
    }
  }, [])
  const busy = useBusy((s) => s[q.id] === true)
  const speaks = stored?.by === undefined || stored.by === surface
  const own = speaks ? focusOnShow : undefined
  const alert = speaks ? 'alert' as const : undefined
  const attempt = useAttempts((s) => s[q.id])
  const draft = useWordDrafts((s) => s[q.id])
  const late = usePastDeadline(busy)
  const { holder, vacant, steers } = useStore(useShallow((s) => standing(s, item)))
  const holderName = useStore((s) => (holder ? memberName(s, holder) : undefined))
  const pick = choiceOf(q, q.pick)
  const fallback = choiceOf(q, q.default)
  const hasPictures = all.some((c) => c.pictures.desktop.length + c.pictures.phone.length > 0)
  const canCompare = choice !== undefined && choice.pictures.desktop.length > 0 && choice.pictures.phone.length > 0
  const fits: Viewport = choice?.pictures.desktop.length || !choice?.pictures.phone.length ? 'desktop' : 'phone'
  const view: Size = size === undefined || (size === 'compare' && !canCompare) ? fits : size
  const followUp = q.ended === true && !q.to_parent && !defaulted
  const answers = !holder && steers && problem !== 'answered' && (!defaulted || q.answers === true)
  const reachable = useStore((s) => s.workspaces[item.workspace_id] !== undefined)

  const to = q.ended && q.to_parent ? 'parent' : 'session'
  const sentOf = (op: Operation): Sent | undefined => {
    if (op.kind === 'words') return { kind: 'words', text: op.text, to }
    if (op.kind === 'dismiss') return undefined
    // The server records the mark from the checkout this attempt sent, not from what the list shows now.
    const stale = proofOf({ ...q, current_revision: op.checkout?.revision, current_dirty: op.checkout?.dirty }, op.option)
    return { kind: 'option', choice: choiceOf(q, op.option)!, to, ...(stale?.kind === 'outdated' && { outdated: stale.before }) }
  }

  const submit = async (op: Operation) => {
    if (useBusy.getState()[q.id] || !allowed(op)) return
    if (followUp && op.kind !== 'dismiss') {
      setAttempt(q.id, undefined)
      // On a phone the Assistant covers the page New session opens on.
      if (sheet) useStore.getState().setAssistantOpen(false)
      useStore.getState().openLaunchWithTask(followUpTask(item, q, op.kind === 'option' ? { option_id: op.option } : { text: op.text }), undefined, { question: q.id, workspace: item.workspace_id })
      return
    }
    if (!reaches(item.workspace_id)) return
    const press = {}
    presses.set(q.id, press)
    // A purge for the person or the workspace ends this press for good and frees its guard; a later press owns it then.
    const owns = () => presses.get(q.id) === press
    setBusy(q.id, true)
    // Before any key or attempt, so a Confirm the read stops leaves nothing to resend.
    if (op.kind === 'option' && hasPictures) {
      const read = await readForConfirm()
      if (!owns()) return
      const shown = shownOf(q, op.option)
      const now = standing(useStore.getState(), item)
      const listNow = listed(useAttention.getState(), q.id)
      if ((read && shownOf(listed(read, q.id), op.option) !== shown) || shownOf(listNow, op.option) !== shown || now.holder || !now.steers) {
        presses.delete(q.id)
        setBusy(q.id, false)
        if (listNow?.version === q.version) setReplaced('changed')
        void refreshAttention()
        return
      }
    }
    const reserved = pendingOf(q.id, version, op)
    const key = pending.get(reserved) ?? randomID('answer')
    if (op.kind !== 'dismiss') pending.set(reserved, key)
    const seq = ++sends
    setAttempt(q.id, { version, op, key, seq, uncertain: false })
    const current = () => useAttempts.getState()[q.id]?.seq === seq
    setReplaced(undefined)
    refused(q.id)
    const same = sameIdentity()
    try {
      const result = op.kind === 'dismiss'
        ? await api.questionDismiss(q.id)
        : await api.questionAnswer(q.id, op.kind === 'option' ? { option_id: op.option, ...(op.checkout && { shown_checkout: op.checkout }) } : { text: op.text }, { version, idempotency_key: key })
      for (const reservation of [...pending.keys()]) if (reservation.startsWith(`${q.id}\n`)) pending.delete(reservation)
      if (!same() || !current() || !reaches(item.workspace_id)) return
      setAttempt(q.id, undefined)
      answeredHere.add(q.id)
      if (op.kind === 'words' && useWordDrafts.getState()[q.id]?.text.trim() === op.text) setDraft(q.id, undefined)
      const sent = sentOf(op)
      if (sent) onSent({ ...sent, to: result.state === 'answered_late' ? 'late' : sent.to })
      else onClosed()
    } catch (err) {
      const settled = refusedByServer(err)
      if (settled) pending.delete(reserved)
      if (!same() || !reaches(item.workspace_id)) return
      const kind = refusalOf(err)
      if (kind === 'expired' && op.kind === 'option') useExpired.setState({ [markOf(q.id, version, op.option)]: true })
      if (!current()) return
      setAttempt(q.id, settled ? undefined : { version, op, key, seq, uncertain: true })
      if (kind === 'changed') setSelected(undefined)
      refused(q.id, {
        title: item.title,
        text: kind === 'answered' ? 'This decision was answered elsewhere.' : message(err),
        workspace: item.workspace_id,
        kind: kind === 'failed' ? undefined : kind,
        decision: true,
        dismissal: op.kind === 'dismiss',
        by: surface,
      })
    } finally {
      if (owns()) {
        presses.delete(q.id)
        setBusy(q.id, false)
      }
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
  const blocked = outdated || expired
  const asked = q.pictures_requested
  const canAsk = reachable && blocked && !q.ended && !defaulted && answers && !asked
  const still = defaulted ? '' : ' This decision is still open.'
  const requested = reachable && !q.ended && (asked || ask?.state === 'requested') && (
    <p role="status" className={cn('flex items-start gap-1.5 text-ui-sm text-text', blocked && 'mt-2')}>
      {ask?.state === 'requested' ? <span className="flex h-lh shrink-0 items-center"><Check aria-hidden className="size-4 shrink-0 text-state-done" /></span> : <span className="flex h-lh shrink-0 items-center"><Info aria-hidden className="size-4 shrink-0 text-muted" /></span>}
      {asked ? `${asked.by_name} asked for new pictures at ${clockTime(asked.at)}.${still}` : `New pictures requested.${still}`}
    </p>
  )
  const mine = ask?.by === undefined || ask.by === surface
  // Once the list records a request, or the session ended, a local failure no longer says anything the banner does not.
  const askOutcome = q.ended ? (
    <p className="mt-2 text-ui-sm text-muted">This session has ended. New pictures are unavailable.</p>
  ) : requested || (reachable && ask?.state === 'failed' && (
    <div className="mt-2 flex flex-wrap items-start gap-x-3 gap-y-2">
      <div ref={(node) => {
        if (!node || focusFailure !== `${surface}\n${askOf(q)}`) return
        focusFailure = undefined
        node.focus()
      }} tabIndex={-1} role={mine ? 'alert' : undefined} className="min-w-0 flex-1 basis-48 text-ui-sm outline-none">
        <p className="text-state-failed">Could not ask for new pictures</p>
        <p className="break-words text-muted">{ask.error}</p>
      </div>
      {canAsk && (ask.reason !== undefined && settles.has(ask.reason)
        ? <Button variant="secondary" size="sm" onClick={() => void refreshAttention()}>Refresh</Button>
        : <Button variant="secondary" size="sm" onClick={(event) => void askForPictures(item, q, surface, event.currentTarget)}>Retry</Button>)}
    </div>
  ))
  const confirmable = choice !== undefined && allowed({ kind: 'option', option: choice.id })
  const confirm = () => {
    // The checkout the notice was drawn from goes with the answer, so the record says what the person saw.
    if (confirmable) void submit({ kind: 'option', option: choice.id, ...(q.current_revision && { checkout: { revision: q.current_revision, ...(q.current_dirty && { dirty: true }) } }) })
  }
  // Retry only resends the record as it failed, while this view shows it: Dismiss offered, the option chosen, or the words open.
  const retry = attempt?.uncertain && attempt.version === version && allowed(attempt.op) && (
    attempt.op.kind === 'dismiss'
      ? !writing && q.ended === true && !defaulted
      : !followUp && (attempt.op.kind === 'option'
        ? !writing && attempt.op.option === selected
        : writing && draft?.version === version && draft.text.trim() === attempt.op.text)
  ) ? attempt.op : undefined
  const verb = followUp ? 'Follow up:' : 'Confirm'
  const defaultLine = fallback && q.deadline && !defaulted && (
    <>
      <Clock aria-hidden className="size-4" />
      {`Default ${fallback.letter} (${fallback.label}) at ${clockTime(q.deadline)}`}
    </>
  )
  return (
    <section ref={decision} aria-label={`Review ${q.text}`} className="@container flex flex-col gap-3" onFocus={(event) => clearOfActions(actions.current, event.target, placed.current, false)}>
      {(!stepped || blockers.length > 0) && <div className="flex items-center gap-2">
        {!stepped && (
          <>
            <Button variant="ghost" onClick={onBack} className="-ml-2 min-w-0">
              <ArrowLeft aria-hidden className="size-4" />
              <span className="truncate">{`Back to ${item.title}`}</span>
            </Button>
            <span className="ml-auto shrink-0 text-ui-sm text-muted tabular-nums">{`${position} of ${total}`}</span>
          </>
        )}
        {blockers.length > 0 && (
          <Button variant="secondary" onClick={() => onReview(blockers[0].question!.id)} className="shrink-0">
            <CircleAlert aria-hidden className="size-4 text-state-needs-you" />
            {`${blockers.length} blocking`}
          </Button>
        )}
      </div>}
      {blocks(q) && <Badge tone="needs-you" className="self-start"><CircleAlert aria-hidden />Blocks work</Badge>}
      <h2 className="text-title break-words text-text">{q.text}</h2>
      {pick && (
        <p className="text-ui-sm">
          <span className="font-medium text-text">{`Agent picks ${pick.letter}`}</span>
          {q.reason && <span className="ml-2 text-muted">{q.reason}</span>}
        </p>
      )}
      <RecommendBeside question={q} />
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
        <Callout tone="warning" role="status" title="Pictures out of date">
          {!proof.dirty
            ? `The code moved from ${proof.before} to ${proof.after}. ${proof.mixed ? 'Some of these pictures' : 'These pictures'} were taken before the code moved.`
            : proof.before === proof.after
              ? `The session has uncommitted changes since ${proof.before}. These pictures were taken before them.`
              : `The code moved from ${proof.before} to ${proof.after} and has uncommitted changes. These pictures do not show the current code.`}
          {askOutcome}
        </Callout>
      )}
      {expired && (
        <Callout ref={problem === 'expired' ? own : undefined} tabIndex={-1} tone="warning" role={problem === 'expired' ? alert : 'status'} title="Pictures expired" className="outline-none">
          {problem === 'expired' && refusal && choice && markOf(q.id, version, choice.id) in marks ? refusal : 'The session no longer has these pictures.'}
          {askOutcome}
        </Callout>
      )}
      {!blocked && requested}
      {replaced === 'pictures' && <Callout tone="needs-you" role="status">New pictures are ready. Review them before confirming.</Callout>}
      {replaced === 'changed' && problem !== 'changed' && <Callout tone="needs-you" role="status">This decision changed. Review it again.</Callout>}
      {problem === 'changed' && (
        <Callout ref={own} tabIndex={-1} tone="needs-you" role={alert} title="This decision changed. Review it again." className="outline-none">
          {refusal}
        </Callout>
      )}
      {hasPictures && !expired && (
        <RadioPills aria-label="Picture size" value={view} onValueChange={(value) => setSize(value as Size)} className="grid w-full grid-cols-3 @3xl:flex @3xl:w-max">
          {(['desktop', 'phone', 'compare'] as const).map((value) => {
            const Icon = sizeIcon[value]
            return (
              <RadioPillsItem key={value} value={value} disabled={value === 'compare' && !canCompare} aria-label={value === 'compare' ? 'Compare desktop and phone' : sizeLabel[value]} className="justify-center">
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
          {all.map((c) => <OptionTile key={c.id} runID={item.run_id} choice={c} picked={c.id === q.pick} recommended={c.id === q.recommends} />)}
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
      <div ref={actions} data-actions className={cn('flex flex-col gap-3 border-t border-seam pt-3', !writing && '@3xl:flex-row @3xl:items-center')}>
        {defaultLine && !writing && <p className="hidden items-center gap-1.5 text-ui-sm text-muted @3xl:flex">{defaultLine}</p>}
        {defaulted && !q.ended && !holder && q.answers !== true && <p className="text-ui-sm text-muted">You can no longer answer this decision.</p>}
        {holder && <p className="text-ui-sm text-muted">{vacant ? `${holderName} owns this session and nobody controls it, so the question is theirs to answer.` : `${holderName} controls this session, so the question is theirs to answer.`}</p>}
        {problem === 'answered' && (
          <div className="flex flex-wrap items-center gap-3">
            <p ref={own} tabIndex={-1} role={alert} className="text-ui-sm text-text outline-none">This decision was answered elsewhere.</p>
            <Button variant="secondary" onClick={onHistory}>View answer</Button>
          </div>
        )}
        {refusal && !problem && (
          <div className="flex flex-wrap items-center gap-3">
            <div ref={own} tabIndex={-1} role={alert} className="min-w-0 flex-1 text-ui-sm outline-none">
              <p className="text-state-failed">{stored?.dismissal ? 'Could not dismiss the question' : 'Could not send your answer'}</p>
              <p className="break-words text-muted">{refusal}</p>
            </div>
            {retry && answers && (
              <Button variant="secondary" aria-disabled={busy || undefined} onClick={() => void submit(retry)}>{retry.kind === 'dismiss' ? 'Retry dismissal' : 'Retry'}</Button>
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
              <Button variant="secondary" className="flex-1" aria-disabled={busy || undefined} onClick={() => void submit({ kind: 'dismiss' })}>Dismiss</Button>
            )}
            <Button variant="secondary" className="flex-1" aria-disabled={busy || undefined} onClick={() => !busy && setWriting(true)}>
              <MessageSquare aria-hidden className="size-4" />
              {followUp ? 'Follow up in words' : 'Answer in words'}
            </Button>
            {canAsk && ask?.state !== 'requested' && ask?.state !== 'failed' && (
              <Button key="ask" variant={expired ? 'primary' : 'secondary'} className={cn('flex-1', focusRingInset)} aria-disabled={ask?.state === 'asking' || undefined} onClick={(event) => void askForPictures(item, q, surface, event.currentTarget)}>
                <RefreshCw aria-hidden className={cn('size-4', ask?.state === 'asking' && 'animate-spin')} />
                {ask?.state === 'asking' ? 'Asking for new pictures…' : 'Ask for new pictures'}
              </Button>
            )}
            {!expired && (
              <Button key="confirm" className={cn('flex-1', focusRingInset, blocked && '@max-3xl:order-first @max-3xl:basis-full')} disabled={!confirmable} aria-disabled={busy || undefined} onClick={confirm}>
                {busy ? (late ? 'Checking whether your answer was sent…' : 'Sending…') : confirmable ? (
                  <>
                    <Check aria-hidden className="size-4" />
                    <span className="@3xl:hidden">{`${verb} ${choice.letter}`}</span>
                    <span className="hidden @3xl:inline">{`${verb} ${choice.letter}, ${choice.label}`}</span>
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
