import { useEffect, useRef, useState } from 'react'
import { create } from 'zustand'
import { ArrowLeft, ArrowUp, Check, CircleAlert, Clock, Columns2, GitCommitHorizontal, MessageSquare, Monitor, Smartphone } from '@/components/icons'
import { choices, choiceOf, refusalOf, type Choice, type Viewport } from '@/components/focus/decisions'
import { Picture } from '@/components/focus/picture'
import { Button } from '@/components/ui/button'
import { Callout } from '@/components/ui/callout'
import { RadioGroup } from '@/components/ui/radio'
import { RadioPills, RadioPillsItem } from '@/components/ui/radio-pills'
import { Textarea } from '@/components/ui/textarea'
import { api } from '@/lib/api'
import { clockTime, message } from '@/lib/format'
import { memberName } from '@/lib/member-name'
import type { AttentionItem, AttentionQuestion, QuestionPicture } from '@/lib/types'
import { cn, focusRingInset, randomID } from '@/lib/utils'
import { followUpTask, refused, useAnswerRefusals } from '@/routes/needs-you/ask-card'
import { refreshAttention } from '@/routes/needs-you/attention'
import { sameIdentity, useStore } from '@/store'
import { usePastDeadline } from '@/store/optimistic'

type Size = Viewport | 'compare'

/** Words a person started for a question, with the version they were looking at, kept while they look elsewhere. */
export const useWordDrafts = create<Record<string, { text: string; version: number }>>(() => ({}))

/** The key of each answer whose fate is unknown, by question, version and answer, so a retry after leaving reuses it. */
const attempts = new Map<string, string>()

useStore.subscribe((state, previous) => {
  if (state.identityKey === previous.identityKey) return
  useWordDrafts.setState({}, true)
  attempts.clear()
})

const setDraft = (id: string, draft: { text: string; version: number } | undefined) =>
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
  const thumb = choice.pictures.desktop[0] ?? choice.pictures.phone[0]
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
      {thumb && (
        <span className="hidden h-16 w-28 shrink-0 overflow-hidden rounded-control border border-seam bg-canvas @3xl:block">
          <Picture runID={runID} picture={thumb} thumbnail />
        </span>
      )}
      <span className="flex min-w-0 flex-col items-start gap-1">
        <span className="break-words"><span className="text-muted">{choice.letter}</span> <span className="text-text">{choice.label}</span></span>
        {picked && <span className="hidden h-5 items-center rounded-chip bg-accent-soft px-1.5 text-ui-sm text-accent @3xl:inline-flex">Agent’s pick</span>}
      </span>
    </RadioPillsItem>
  )
}

function Frame({ runID, choice, viewport, label }: { runID: string; choice: Choice; viewport: Viewport; label?: boolean }) {
  const pictures = choice.pictures[viewport]
  const [index, setIndex] = useState(0)
  const at = Math.min(index, Math.max(pictures.length - 1, 0))
  const picture: QuestionPicture | undefined = pictures[at]
  const Icon = sizeIcon[viewport]
  // A tall phone picture alone gets a fixed frame that leaves the actions on screen; beside the desktop one it keeps its shape.
  const fixed = !picture?.width || (viewport === 'phone' && !label)
  return (
    <figure className="flex min-w-0 flex-col gap-2">
      {label && <figcaption className="flex items-center gap-1.5 text-ui-sm text-muted"><Icon aria-hidden className="size-3.5" />{sizeLabel[viewport]}</figcaption>}
      <div
        className={cn('relative w-full overflow-hidden rounded-panel border border-seam bg-canvas', fixed ? 'h-[min(28rem,38dvh)]' : 'max-h-[min(24rem,55dvh)]')}
        style={!fixed && picture?.width && picture.height ? { aspectRatio: `${picture.width} / ${picture.height}` } : undefined}
      >
        {picture ? (
          <Picture key={`${picture.packet_id}/${picture.artifact_id}`} runID={runID} picture={picture} />
        ) : (
          <p className="grid size-full place-items-center p-4 text-center text-ui-sm text-muted">{viewport === 'desktop' ? 'No desktop picture.' : 'No phone picture.'}</p>
        )}
      </div>
      {pictures.length > 1 && (
        <div className="flex flex-wrap items-center gap-2 text-ui-sm text-muted">
          <Button size="sm" variant="secondary" className={tall} disabled={at === 0} onClick={() => setIndex(at - 1)}>Previous picture</Button>
          <span aria-live="polite">{`${at + 1} of ${pictures.length}`}</span>
          <Button size="sm" variant="secondary" className={tall} disabled={at === pictures.length - 1} onClick={() => setIndex(at + 1)}>Next picture</Button>
        </div>
      )}
      {picture && (
        <p className="flex flex-wrap items-baseline justify-between gap-x-3 gap-y-1 text-ui-sm">
          <span>{!label && <span className="text-text">{choice.letter} · {choice.label} </span>}<span className="text-muted">{picture.caption}</span></span>
          <Revision picture={picture} />
        </p>
      )}
    </figure>
  )
}

function Revision({ picture }: { picture: QuestionPicture }) {
  if (!picture.verified || !picture.revision) {
    return <span className="text-muted" title="The session couldn’t verify which code produced this picture.">Revision unknown</span>
  }
  return <span className="flex items-center gap-1 font-mono text-muted"><GitCommitHorizontal aria-hidden className="size-3.5" />{picture.revision.slice(0, 7)}</span>
}

function Words({ question: q, title, busy, followUp, onSend, onCancel }: {
  question: AttentionQuestion
  title: string
  busy: boolean
  followUp: boolean
  onSend: (text: string) => void
  onCancel: () => void
}) {
  const draft = useWordDrafts((s) => s[q.id]?.text ?? '')
  const [empty, setEmpty] = useState(false)
  const send = () => {
    if (busy) return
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
      <Textarea
        id={`words-${q.id}`}
        autoFocus
        rows={2}
        aria-label={`Answer to ${title}`}
        placeholder="Your answer…"
        value={draft}
        onChange={(event) => {
          setEmpty(false)
          setDraft(q.id, { text: event.target.value, version: q.version ?? 1 })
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
        <Button type="submit" className={tall} aria-disabled={busy || undefined}>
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
export function Decision({ item, position, total, blockers, onBack, onReview, onSent, onClosed }: {
  item: AttentionItem
  position: number
  total: number
  /** Other questions of the group that block work. */
  blockers: AttentionItem[]
  onBack: () => void
  onReview: (questionID: string) => void
  onSent: (sent: Sent) => void
  onClosed: () => void
}) {
  const q = item.question!
  const version = q.version ?? 1
  const all = choices(q)
  const [selected, setSelected] = useState<string | undefined>(q.pick)
  const shown = useRef(version)
  const [replaced, setReplaced] = useState(() => {
    const draft = useWordDrafts.getState()[q.id]
    return draft !== undefined && draft.version !== version
  })
  if (shown.current !== version) {
    shown.current = version
    setSelected(undefined)
    setReplaced(true)
  }
  useEffect(() => {
    const draft = useWordDrafts.getState()[q.id]
    if (replaced && draft && draft.version !== version) setDraft(q.id, { ...draft, version })
  }, [replaced, q.id, version])
  const choice = choiceOf(q, selected)
  const [size, setSize] = useState<Size>(() => (all.some((c) => c.pictures.desktop.length > 0) || !all.some((c) => c.pictures.phone.length > 0) ? 'desktop' : 'phone'))
  const [writing, setWriting] = useState(false)
  const [busy, setBusy] = useState(false)
  const [problem, setProblem] = useState<'changed' | 'answered'>()
  const refusal = useAnswerRefusals((s) => s[q.id]?.text)
  const late = usePastDeadline(busy)
  const run = useStore((s) => s.runs[item.run_id])
  const viewer = useStore((s) => s.info?.member.id)
  const holder = run?.controller_member_id && run.controller_member_id !== viewer ? run.controller_member_id : undefined
  const holderName = useStore((s) => (holder ? memberName(s, holder) : undefined))
  const pick = choiceOf(q, q.pick)
  const fallback = choiceOf(q, q.default)
  const hasPictures = all.some((c) => c.pictures.desktop.length + c.pictures.phone.length > 0)
  const canCompare = choice !== undefined && choice.pictures.desktop.length > 0 && choice.pictures.phone.length > 0
  const view: Size = size !== 'compare' || canCompare ? size : choice?.pictures.desktop.length || !choice?.pictures.phone.length ? 'desktop' : 'phone'
  const defaulted = q.state === 'defaulted'
  const followUp = q.ended === true && !q.to_parent && !defaulted
  const answers = !holder && problem !== 'answered' && (!defaulted || q.answers === true)

  const send = async (answer: { option_id: string } | { text: string }, sent: Sent) => {
    if (busy) return
    if (followUp) {
      useStore.getState().openLaunchWithTask(followUpTask(item, q, answer), undefined, { question: q.id, workspace: item.workspace_id })
      return
    }
    const attempt = `${q.id}:${version}:${'option_id' in answer ? `option:${answer.option_id}` : `text:${answer.text}`}`
    const key = attempts.get(attempt) ?? randomID('answer')
    attempts.set(attempt, key)
    setBusy(true)
    setProblem(undefined)
    setReplaced(false)
    refused(q.id)
    const same = sameIdentity()
    try {
      const result = await api.questionAnswer(q.id, answer, { version, idempotency_key: key })
      attempts.delete(attempt)
      if (!same()) return
      if (sent.kind === 'words') setDraft(q.id, undefined)
      onSent({ ...sent, to: result.state === 'answered_late' ? 'late' : sent.to })
    } catch (err) {
      if (!same()) return
      const kind = refusalOf(err)
      if (kind !== 'failed') attempts.delete(attempt)
      if (kind === 'changed') setSelected(undefined)
      setProblem(kind === 'failed' ? undefined : kind)
      refused(q.id, { title: item.title, text: kind === 'answered' ? 'This decision was answered elsewhere.' : message(err) })
    } finally {
      if (same()) setBusy(false)
      void refreshAttention()
    }
  }

  const dismiss = async () => {
    if (busy) return
    setBusy(true)
    refused(q.id)
    const same = sameIdentity()
    try {
      await api.questionDismiss(q.id)
      if (same()) onClosed()
    } catch (err) {
      if (same()) refused(q.id, { title: item.title, text: message(err) })
    } finally {
      if (same()) setBusy(false)
      void refreshAttention()
    }
  }

  const to = q.ended && q.to_parent ? 'parent' : 'session'
  const confirm = () => {
    if (choice) void send({ option_id: choice.id }, { kind: 'option', choice, to })
  }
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
        <Button variant="ghost" onClick={onBack} aria-label={`Back to decisions for ${item.title}`} className={cn('-ml-2 min-w-0', tall)}>
          <ArrowLeft aria-hidden className="size-4" />
          <span className="truncate">{item.title}</span>
        </Button>
        <span className="ml-auto shrink-0 text-ui-sm text-muted tabular-nums">{`${position} of ${total}`}</span>
        {blockers.length > 0 && (
          <Button variant="secondary" onClick={() => onReview(blockers[0].question!.id)} className={cn('shrink-0 text-state-needs-you', tall)} aria-label="Review blocker">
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
      {replaced && <Callout tone="needs-you" role="status">New pictures are ready. Review them before confirming.</Callout>}
      {problem === 'changed' && (
        <Callout ref={focusOnShow} tabIndex={-1} tone="needs-you" role="alert" title="This decision changed. Review it again." className="outline-none">
          {refusal}
        </Callout>
      )}
      {hasPictures && (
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
      <div className="flex flex-col gap-3 @3xl:grid @3xl:grid-cols-[16rem_minmax(0,1fr)] @3xl:items-start">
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
              <div key={choice.id} className="grid grid-cols-[minmax(0,3fr)_minmax(0,1fr)] items-start gap-3 rounded-panel border border-seam bg-chrome p-3">
                <Frame runID={item.run_id} choice={choice} viewport="desktop" label />
                <Frame runID={item.run_id} choice={choice} viewport="phone" label />
              </div>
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
        {holder && <p className="text-ui-sm text-muted">{`${holderName} controls this session, so the question is theirs to answer.`}</p>}
        {problem === 'answered' && (
          <p ref={focusOnShow} tabIndex={-1} role="alert" className="text-ui-sm text-text outline-none">This decision was answered elsewhere.</p>
        )}
        {refusal && !problem && (
          <div ref={focusOnShow} tabIndex={-1} role="alert" className="text-ui-sm outline-none">
            <p className="text-state-failed">Could not send your answer</p>
            <p className="break-words text-muted">{refusal}</p>
          </div>
        )}
        {answers && (writing ? (
          <div className="w-full">
            <Words question={q} title={item.title} busy={busy} followUp={followUp} onSend={(text) => void send({ text }, { kind: 'words', text, to })} onCancel={() => setWriting(false)} />
          </div>
        ) : (
          <div className="flex flex-wrap gap-2 @3xl:ml-auto @3xl:flex-nowrap">
            {q.ended && !defaulted && (
              <Button variant="secondary" className={cn('flex-1', tall)} aria-disabled={busy || undefined} onClick={() => void dismiss()}>Dismiss</Button>
            )}
            <Button variant="secondary" className={cn('flex-1', tall)} aria-disabled={busy || undefined} onClick={() => !busy && setWriting(true)}>
              <MessageSquare aria-hidden className="size-4" />
              {followUp ? 'Follow up in words' : 'Answer in words'}
            </Button>
            <Button className={cn('flex-1', tall, focusRingInset)} disabled={!choice} aria-disabled={busy || undefined} onClick={confirm}>
              {busy ? (late ? 'Checking whether your answer was sent…' : 'Sending…') : choice ? (
                <>
                  <Check aria-hidden className="size-4" />
                  <span className="@3xl:hidden">{`${verb} ${choice.letter}`}</span>
                  <span className="hidden @3xl:inline">{`${verb} ${choice.letter} · ${choice.label}`}</span>
                </>
              ) : 'Choose an option or answer in words.'}
            </Button>
          </div>
        ))}
      </div>
    </section>
  )
}
