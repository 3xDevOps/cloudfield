import { useCallback, useContext, useEffect, useLayoutEffect, useMemo, useRef, useState } from 'react'
import type * as React from 'react'
import { MessageSquarePlus, Sparkles, WifiOff, X } from '@/components/icons'
import { AssistantAccountCheck } from '@/components/assistant/account-check'
import { ActionHistory } from '@/components/assistant/action-history'
import { assistantTriggerID, useAssistantAllowed, useAssistantAvailable } from '@/components/assistant/button'
import { AssistantRequestCard, cardsHeading, ConfirmationCard, NewConversation, QueuedPrompt } from '@/components/assistant/cards'
import { AssistantComposer } from '@/components/assistant/composer'
import { HeldResume } from '@/components/assistant/held'
import { TemporaryChatToggle } from '@/components/assistant/temporary'
import { AssistantFailed, AssistantSetup, EmptyConversation } from '@/components/assistant/states'
import { ApprovalChoice, AutoApproveConfirm } from '@/components/assistant/approval-choice'
import { SetupSlot, useSetupClaims } from '@/components/assistant/setup/setup-slot'
import { AssistantSheet, AutoApproveSuggestion } from '@/components/assistant/suggestion'
import { assistantRows, Transcript, unsent } from '@/components/assistant/transcript'
import { Confirm } from '@/components/confirm'
import { AssistantDecisions } from '@/components/focus/assistant-decisions'
import { Button } from '@/components/ui/button'
import { Callout } from '@/components/ui/callout'
import { Dialog, DialogContent, DialogTitle } from '@/components/ui/dialog'
import { IconTile } from '@/components/ui/icon-tile'
import { PaneHeader } from '@/components/ui/pane-header'
import { Skeleton } from '@/components/ui/skeleton'
import { Spinner } from '@/components/ui/spinner'
import { StateBadge } from '@/components/ui/status-dot'
import { Tooltip } from '@/components/ui/tooltip'
import type { Mark, Tone } from '@/components/ui/status-dot'
import { api } from '@/lib/api'
import { transcriptFacts } from '@/lib/assistant-actions'
import { environmentInstall, environmentInstallMethod } from '@/lib/assistant-install'
import { carryAnswersFeature } from '@/lib/assistant-setup'
import { message } from '@/lib/format'
import type { AssistantActionRecord, AssistantConfirmation, AssistantState } from '@/lib/assistant-types'
import { minReadableWidth, uncoveredWidth, useIsMobile } from '@/lib/breakpoints'
import { coarsePointer, useDrag, useMediaQuery } from '@/lib/hooks'
import { useKeybindings } from '@/lib/keybindings'
import { splitterTarget } from '@/lib/keys'
import { cn } from '@/lib/utils'
import { requestAnnouncement } from '@/routes/run/session-requests'
import { useStore } from '@/store'
import { assistantSessionID, assistantWaiting, cardPending, clampAssistantWidth, maxAssistantWidth, minAssistantWidth } from '@/store/assistant'
import { connectAssistant, refreshAssistant } from '@/store/assistant-stream'
import { useIdentityKnown, useMainWidth } from '@/store/hooks'
import { assistantShareView, syncViewContext, trackViewContext } from '@/store/view-context'

const stateWord: Record<AssistantState, string> = {
  setup: 'Needs setup',
  idle: 'Ready',
  installing: 'Installing',
  starting: 'Starting',
  running: 'Generating…',
  failed: 'Failed',
}

const stateTone: Record<AssistantState, Tone> = {
  setup: 'neutral',
  idle: 'neutral',
  installing: 'working',
  starting: 'working',
  running: 'working',
  failed: 'failed',
}

/** Ready has no state colour, so it takes the answered mark: the turn ended and nothing waits. */
const stateMark: Partial<Record<AssistantState, Mark>> = {
  idle: 'reply',
  starting: 'start',
}

const connectionWord: Record<string, string> = {
  connecting: 'Connecting…',
  reconnecting: 'Reconnecting…',
  offline: 'Offline. Retrying…',
}

function useAssistantState() {
  const status = useStore((s) => s.assistantStatus)
  const session = useStore((s) => s.acpSessions.assistant)
  const confirmations = useStore((s) => s.assistantConfirmations)
  const running = session?.state?.turn_in_flight ?? status?.state === 'running'
  const waiting = confirmations.some(cardPending) || (session?.pending.length ?? 0) > 0
  return { status, session, confirmations, running, waiting }
}

function useAnnouncement(agentName: string): string {
  const { session, confirmations, running } = useAssistantState()
  const [text, setText] = useState('')
  const pending = session?.pending.at(-1)
  const confirmation = confirmations.filter(cardPending).at(-1)
  const seen = useRef({ pending: pending?.id, confirmation: confirmation?.id, running })
  useEffect(() => {
    const prior = seen.current
    seen.current = { pending: pending?.id, confirmation: confirmation?.id, running }
    if (confirmation && confirmation.id !== prior.confirmation) setText(`Approval needed: ${confirmation.summary}`)
    else if (pending && pending.id !== prior.pending) setText(requestAnnouncement(useStore.getState().acpSessions[assistantSessionID], pending, agentName))
    else if (prior.running && !running) setText('The assistant finished its turn')
  }, [pending, confirmation, running, agentName])
  return text
}

/** A card a tapped notification named: brought into view, outlined and focused once. `fill` sets it on the bottom of the height it is given, its buttons above the composer. */
function NotifiedCard({ confirmation, fill }: { confirmation: AssistantConfirmation; fill?: boolean }) {
  const notified = useStore((s) => s.assistantCard === confirmation.id)
  const ref = useRef<HTMLDivElement>(null)
  useEffect(() => {
    if (!notified) return
    // After the panel's own opening focus, which would otherwise take it.
    const frame = requestAnimationFrame(() => {
      ref.current?.scrollIntoView({ block: 'nearest' })
      ref.current?.focus()
    })
    return () => cancelAnimationFrame(frame)
  }, [notified])
  return (
    <div
      ref={ref}
      tabIndex={notified ? -1 : undefined}
      aria-label={notified && (confirmation.method !== environmentInstallMethod || cardPending(confirmation)) ? `From your notification: ${confirmation.summary}. Approve or decline below.` : undefined}
      // The ring is drawn on the card's own edge, inside it, so a scrolling parent never clips it.
      className={cn('rounded-panel', fill && 'mt-auto', notified && 'outline-2 -outline-offset-2 outline-accent')}
      onBlur={(event) => notified && !event.currentTarget.contains(event.relatedTarget) && useStore.getState().setAssistantCard(null)}
    >
      <ConfirmationCard confirmation={confirmation} />
    </div>
  )
}

/** The waiting cards above the composer. Cards taller than its height scroll, and `data-more` says that more is below. */
function CardDock({ className, children }: { className: string; children: React.ReactNode }) {
  const dock = useRef<HTMLDivElement>(null)
  const cards = useRef<HTMLDivElement>(null)
  const [more, setMore] = useState(false)
  useLayoutEffect(() => {
    const outer = dock.current
    const inner = cards.current
    if (!outer || !inner) return
    const check = () => setMore(outer.scrollHeight - outer.scrollTop - outer.clientHeight > 1)
    check()
    const observer = new ResizeObserver(check)
    observer.observe(outer)
    observer.observe(inner)
    outer.addEventListener('scroll', check, { passive: true })
    return () => {
      observer.disconnect()
      outer.removeEventListener('scroll', check)
    }
  }, [])
  return (
    <div ref={dock} data-slot="card-dock" data-more={more || undefined} className={cn('group/dock overflow-y-auto', className)}>
      <div ref={cards} className="flex flex-col gap-2">{children}</div>
    </div>
  )
}

const decidedWords: Record<AssistantActionRecord['outcome'], string> = {
  approved: 'was approved', auto_approved: 'was approved', succeeded: 'was approved and ran', failed: 'was approved, and its call failed',
  declined: 'was declined', expired: 'expired', withdrawn: 'was withdrawn',
}

/** Says what became of the card a tapped notification named, once it no longer waits. */
function DecidedCard() {
  const card = useStore((s) => s.assistantCard)
  const open = useStore((s) => s.assistantConfirmations.some((c) => c.id === card))
  const turns = useStore((s) => s.acpSessions.assistant?.turns)
  if (!card || open) return null
  const record = [...transcriptFacts(turns).records.values()].filter((r) => r.confirmation_id === card).at(-1)
  return (
    <Callout tone="neutral" role="status" className="mx-3 mt-3 shrink-0" actions={<Button size="sm" variant="secondary" onClick={() => useStore.getState().setAssistantCard(null)}>Dismiss</Button>}>
      {record ? `The card from your notification ${decidedWords[record.outcome]}: ${record.summary}` : 'The card from your notification no longer waits for you: it was decided, expired or withdrawn.'}
    </Callout>
  )
}

function AutoApproveLine() {
  const navigate = useStore((s) => s.navigate)
  const sheet = useContext(AssistantSheet)
  const open = () => {
    navigate('settings', { section: 'auto-approve' })
    if (sheet) useStore.getState().setAssistantOpen(false)
  }
  return (
    <Callout tone="warning" role="status" className="mx-3 mt-3 shrink-0" actions={<Button size="sm" variant="secondary" onClick={open}>Change in Settings</Button>}>
      Acts without asking: launches, saves, and messages or stops your own sessions with no card.
    </Callout>
  )
}

/** A conversation the server cannot read: its sentence, and New conversation at one tap, since nothing readable is lost. */
function UnreadableConversation({ sentence }: { sentence: string }) {
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState<string | null>(null)
  const start = () => {
    setBusy(true)
    setError(null)
    const at = useStore.getState()
    const current = () => {
      const now = useStore.getState()
      return now.identityKey === at.identityKey && now.assistantGeneration === at.assistantGeneration
    }
    // Only a conversation the server still cannot read is reset: another tab may have started a readable one.
    api.assistantReset(true).then(({ kept: _kept, ...status }) => {
      if (!current()) return
      // Restarting clears the cards, so the returned status, whose cards still wait, goes in after.
      useStore.getState().restartAssistantConversation()
      useStore.getState().setAssistantStatus(status)
    }, (err: unknown) => {
      if (!current()) return
      setError(message(err))
      setBusy(false)
    })
  }
  return (
    <Callout
      tone="failed"
      role="alert"
      className="mx-3 mt-3 shrink-0"
      actions={<Button size="sm" variant="secondary" className="max-md:w-full" disabled={busy} onClick={start}>{busy ? 'Starting…' : 'New conversation'}</Button>}
    >
      <p>{sentence}</p>
      {error && <p role="alert" className="mt-1 text-ui-sm text-state-failed">{error}</p>}
    </Callout>
  )
}

/** Shaped like the conversation it stands for: a message of yours, then an answer. */
function LoadingConversation() {
  return (
    <div aria-hidden className="flex flex-col gap-2.5 px-3 pt-4">
      <Skeleton className="ml-auto h-9 w-3/5 rounded-composer" />
      <Skeleton className="mt-2 h-2.5 w-3/5 rounded-full" />
      <Skeleton className="h-2.5 w-4/5 rounded-full" />
      <Skeleton className="h-2.5 w-2/5 rounded-full" />
    </div>
  )
}

/** The stream's connection while it is not live, as a pill over the end of the conversation. */
function ConnectionPill({ stream, word }: { stream: string; word: string }) {
  return (
    <p role="status" className="mx-auto mb-2 flex h-7.5 max-w-[calc(100%-1.5rem)] shrink-0 items-center gap-2 rounded-full bg-raised px-3 text-ui-sm text-muted shadow-overlay">
      {stream === 'offline' ? <WifiOff aria-hidden className="size-3.5 shrink-0 text-state-failed" /> : <Spinner />}
      <span className="truncate">{word}</span>
    </p>
  )
}

function Body({ textarea }: { textarea: React.RefObject<HTMLTextAreaElement | null> }) {
  const { status, session, confirmations, running } = useAssistantState()
  const unreadable = useStore((s) => s.assistantUnreadable)
  const phone = useIsMobile()
  const error = useStore((s) => s.assistantStatusError)
  const setDraft = useStore((s) => s.setAssistantDraft)
  const waitingPrompts = useStore((s) => unsent(s.assistantStatus?.queue ?? [], undefined).length > 0)
  const hasRows = useMemo(() => (session ? assistantRows(session).length > 0 : false), [session]) || waitingPrompts
  const pendingRequests = (session?.pending.length ?? 0) > 0
  const waiting = pendingRequests || confirmations.some((card) => {
    if (card.method !== environmentInstallMethod) return true
    const state = environmentInstall(card)?.state
    return !state || state === 'pending' || state === 'running'
  })
  const setupClaims = useSetupClaims(waiting)
  // With carried answers on, the setup takes the approval question's place.
  const unasked = useStore((s) => s.assistantStatus?.approval_chosen === false && !s.info?.features?.includes(carryAnswersFeature))

  if (!status) {
    return error ? (
      <div className="p-3">
        <Callout tone="failed" role="alert" title="The assistant could not be reached" actions={<Button size="sm" variant="secondary" onClick={() => void refreshAssistant(useStore, api)}>Retry</Button>}>
          {error}
        </Callout>
      </div>
    ) : <LoadingConversation />
  }
  // Stored cards need no session: they stay decidable while the assistant needs setup or failed.
  const cards = confirmations.length > 0 && (
    // Grows with its cards, but leaves sign-in or the conversation below it room.
    <div className="flex max-h-[70%] min-h-0 shrink-0 flex-col gap-2 overflow-y-auto px-3 pt-3">
      <p className="text-ui-sm text-muted">{cardsHeading(confirmations)}</p>
      {confirmations.map((confirmation) => <NotifiedCard key={confirmation.id} confirmation={confirmation} />)}
    </div>
  )
  if (status.state === 'setup') {
    const prompts = unsent(status.queue ?? [], undefined)
    return (
      // Cards, decisions and setup share one height: setup stays reachable by scrolling past them.
      <div className="flex min-h-0 flex-1 flex-col overflow-y-auto">
        <DecidedCard />
        {unreadable && <UnreadableConversation sentence={unreadable} />}
        <HeldResume client={api} where="panel" />
        {cards}
        <AssistantDecisions />
        {prompts.length > 0 && (
          <div className="flex max-h-[30%] min-h-0 shrink-0 flex-col gap-2 overflow-y-auto px-3 pt-3">
            {prompts.map((entry) => <QueuedPrompt key={entry.id} entry={entry} />)}
          </div>
        )}
        <AutoApproveConfirm />
        <AssistantSetup status={status} />
      </div>
    )
  }

  const failed = status.state === 'failed'
  // On a phone a waiting daily card takes the panel's place, set on its bottom with its buttons pinned below its input.
  const fullCard = phone && !failed && confirmations.some((c) => cardPending(c) && c.daily)
  const connection = session && connectionWord[session.stream]
  // Before the first message the question stands where the conversation will, not under an empty column.
  const choiceInBody = unasked && !hasRows && !failed && !unreadable && !fullCard
  return (
    <div className="flex min-h-0 flex-1 flex-col">
      <DecidedCard />
      {unreadable ? <UnreadableConversation sentence={unreadable} /> : session?.stream === 'refused' && (
        <Callout tone="failed" role="alert" className="mx-3 mt-3 shrink-0" title="The conversation stream was refused">
          {session.streamError}
        </Callout>
      )}
      <HeldResume client={api} where="panel" />
      {!status.resume && status.auto_approve && <AutoApproveLine />}
      {session?.truncatedBefore && (
        <Callout tone="neutral" role="status" className="mx-3 mt-3 shrink-0">
          Earlier conversation has expired. Retained items remain.
        </Callout>
      )}
      {fullCard ? (
        <div className="flex min-h-0 flex-1 flex-col gap-2 overflow-y-auto px-3 pt-3">
          {confirmations.map((confirmation) => <NotifiedCard key={confirmation.id} confirmation={confirmation} fill={confirmations.length === 1} />)}
        </div>
      ) : choiceInBody ? null : !session ? (
        <div className="flex flex-1 flex-col justify-end pt-3"><ConnectionPill stream="connecting" word="Connecting…" /></div>
      ) : setupClaims ? null : hasRows ? (
        <Transcript session={session} />
      ) : waiting || unreadable || unasked ? (
        <div className="flex-1" />
      ) : (
        <EmptyConversation
          autoApprove={status.auto_approve}
          account={status.agent && <AssistantAccountCheck agent={status.agent} client={api} where="panel" />}
          onPick={(text) => {
            setDraft(text)
            textarea.current?.focus()
          }}
        />
      )}
      <AssistantDecisions />
      {connection && session?.stream !== 'refused' && hasRows && <ConnectionPill stream={session.stream} word={connection} />}
      {unasked && (
        // One element in the body and above the composer, so a choice being saved keeps its state when the first message moves it.
        <div className={choiceInBody ? 'flex min-h-0 flex-1 flex-col overflow-y-auto py-3' : 'contents'}>
          <ApprovalChoice className={choiceInBody ? 'my-auto' : 'max-h-[40dvh]'} />
        </div>
      )}
      <SetupSlot hold={waiting} />
      <AutoApproveConfirm />
      {!unasked && !setupClaims && <AutoApproveSuggestion busy={running || waiting} hasRows={hasRows} />}
      {failed ? (
        // Where the composer was, so the reason it is gone sits where a person looks for it; waiting cards stay above.
        <>
          {cards}
          <AssistantFailed error={status.error} />
        </>
      ) : (
        <AssistantComposer
          textarea={textarea}
          running={running}
          dock={(confirmations.length > 0 || pendingRequests) && !fullCard && (
            <CardDock className={hasRows ? 'max-h-[40dvh] [@media(min-height:50rem)]:max-h-[50dvh]' : 'max-h-[65dvh]'}>
              {confirmations.length > 1 && <p className="text-ui-sm text-muted">{cardsHeading(confirmations)}</p>}
              {confirmations.map((confirmation) => <NotifiedCard key={confirmation.id} confirmation={confirmation} />)}
              {session?.pending.map((request) => <AssistantRequestCard key={request.id} request={request} />)}
            </CardDock>
          )}
        />
      )}
    </div>
  )
}

/** Under this width the header has no room beside the title and its four buttons for the longest state word, Waiting for you. */
const foldsBadge = 380
/** What the four buttons take beyond that under a finger, at 44px each. */
const fingerRoom = 100

function Content({ textarea, width, onClose }: { textarea: React.RefObject<HTMLTextAreaElement | null>; width: number; onClose: () => void }) {
  const { status, session, waiting } = useAssistantState()
  const [confirming, setConfirming] = useState(false)
  const startFresh = useCallback(() => setConfirming(true), [])
  const agent = status?.agents.find((item) => item.name === status.agent)?.display_name ?? status?.agent
  const announcement = useAnnouncement(agent || 'The assistant')
  const ready = status !== null && status.state !== 'setup'
  const onRun = useStore((s) => s.route.name === 'run')
  const sheet = useContext(AssistantSheet)
  const coarse = useMediaQuery(coarsePointer)
  const folded = ready && width - (coarse ? fingerRoom : 0) < foldsBadge
  const word = waiting ? 'Waiting for you' : status && stateWord[status.state]
  const badge = status && (
    <StateBadge tone={waiting ? 'needs-you' : stateTone[status.state]} mark={waiting ? undefined : stateMark[status.state]} folded={folded}>
      {word}
    </StateBadge>
  )
  return (
    <>
      <PaneHeader
        // Beside a session the header ends where the tile's two rows do: 32px each, 44px under a finger.
        className={cn(sheet && 'coarse:px-4 coarse:py-2', onRun && (sheet ? 'h-14' : 'h-16 coarse:h-22'))}
        title={
          <span className="flex min-w-0 items-center gap-2">
            <IconTile aria-hidden className="size-5 rounded-chip [&_svg]:size-3"><Sparkles /></IconTile>
            <span className="truncate">Assistant</span>
          </span>
        }
        level={2}
        stateLine={status && (
          // Zero wide until laid out, so it takes only what the title and buttons leave and never cuts the title.
          <span className="flex w-0 grow items-center gap-2">
            {folded ? <Tooltip content={word}><span className="flex">{badge}</span></Tooltip> : badge}
            {agent && <span className="min-w-0 truncate">{agent}</span>}
          </span>
        )}
        actionsLabel="Assistant actions"
        actions={
          <>
            {ready && <ActionHistory session={session} />}
            {ready && status.temporary !== undefined && <TemporaryChatToggle temporary={status.temporary} />}
            {ready && (
              <Button variant="ghost" size="icon-sm" label="New conversation" onClick={startFresh}>
                <MessageSquarePlus />
              </Button>
            )}
            {ready && <span aria-hidden className="mx-0.5 h-4 w-px shrink-0 bg-seam" />}
            <Button variant="ghost" size="icon-sm" label="Close assistant" onClick={onClose}>
              <X />
            </Button>
          </>
        }
      />
      <NewConversation.Provider value={ready ? startFresh : null}>
        <Body textarea={textarea} />
      </NewConversation.Provider>
      <span role="status" aria-live="polite" aria-atomic="true" className="sr-only">{announcement}</span>
      {confirming && (
        <Confirm
          title="Start a new conversation?"
          description="This discards the current conversation. What the assistant already did stays done."
          action="Start new conversation"
          pending="Starting…"
          onConfirm={async () => {
            useStore.getState().setAssistantStatus(await api.assistantReset())
            useStore.getState().restartAssistantConversation()
          }}
          onDone={() => {}}
          onClose={() => setConfirming(false)}
        />
      )}
    </>
  )
}

/** A refused stream stops; opening the panel or coming back to the window connects it again. */
const streamRefused = () => useStore.getState().acpSessions[assistantSessionID]?.stream === 'refused'

function docks(main: number): boolean {
  return main - minReadableWidth >= minAssistantWidth
}

export function useAssistantDocked(): boolean {
  const supported = useAssistantAvailable()
  const open = useStore((s) => s.assistantOpen)
  const phone = useIsMobile()
  const main = useMainWidth()
  return supported && open && !phone && docks(main)
}

const floatingWidth = (preferred: number, main: number) => Math.min(preferred, Math.max(minAssistantWidth, main - uncoveredWidth))

/** The assistant's width while it floats over `main`; 0 while it docks or is shut. */
export function useAssistantFloating(): number {
  const supported = useAssistantAvailable()
  const open = useStore((s) => s.assistantOpen)
  const phone = useIsMobile()
  const main = useMainWidth()
  const preferred = useStore((s) => clampAssistantWidth(s.assistantWidth))
  return supported && open && !phone && !docks(main) ? floatingWidth(preferred, main) : 0
}

function DesktopAside({ children, main, onClose }: { children: (width: number) => React.ReactNode; main: number; onClose: () => void }) {
  const floating = !docks(main)
  const session = useStore((s) => s.route.name === 'run')
  const room = main - minReadableWidth
  const preferred = useStore((s) => clampAssistantWidth(s.assistantWidth))
  const width = floating ? floatingWidth(preferred, main) : Math.min(preferred, room)
  const maxWidth = Math.min(maxAssistantWidth, room)
  const setWidth = useStore((s) => s.setAssistantWidth)
  const beginDrag = useDrag()

  const startResize = (event: React.PointerEvent) => {
    event.preventDefault()
    const startX = event.clientX
    const drag = beginDrag()
    window.addEventListener('pointermove', (ev) => setWidth(width - (ev.clientX - startX)), { signal: drag.signal })
    for (const end of ['pointerup', 'pointercancel']) {
      window.addEventListener(end, () => drag.abort(), { signal: drag.signal })
    }
  }
  const resizeKey = (event: React.KeyboardEvent) => {
    const next = splitterTarget(event.key, { value: width, min: minAssistantWidth, max: maxWidth, grow: 'ArrowLeft', shrink: 'ArrowRight' })
    if (next === null) return
    event.preventDefault()
    setWidth(next)
  }
  return (
    <aside
      id="assistant"
      aria-label="Assistant"
      tabIndex={-1}
      style={{ width }}
      onKeyDown={(event) => {
        if (!floating || event.key !== 'Escape' || event.defaultPrevented || event.nativeEvent.isComposing || event.keyCode === 229) return
        event.preventDefault()
        onClose()
      }}
      className={cn(
        'flex flex-col overflow-clip rounded-panel bg-canvas outline-none forced-colors:outline-1 forced-colors:outline-solid',
        floating
          ? 'absolute right-(--panel-gap) bottom-(--panel-gap) z-30 shadow-overlay animate-sheet-right motion-reduce:animate-none'
          : 'relative ml-(--panel-gap) h-full min-w-0 shrink-0 shadow-panel',
        // Below a session's tab strip and header, so the header's switches at its right end stay in reach.
        floating && (session ? 'top-16 coarse:top-22' : 'top-0'),
      )}
    >
      {children(width)}
      {!floating && (
        <div
          role="separator"
          aria-orientation="vertical"
          aria-label="Resize assistant"
          aria-controls="assistant"
          aria-valuenow={Math.round(width)}
          aria-valuemin={minAssistantWidth}
          aria-valuemax={maxWidth}
          tabIndex={0}
          onPointerDown={startResize}
          onKeyDown={resizeKey}
          className={cn(
            'absolute inset-y-0 left-0 z-10 w-2.25 cursor-col-resize touch-none outline-none coarse:-left-3 coarse:w-6',
            'after:absolute after:inset-y-0 after:left-1/2 after:w-0.75 after:-translate-x-1/2 after:rounded-full after:transition-colors after:duration-hover',
            'hover:after:bg-accent focus-visible:after:bg-accent active:after:bg-accent motion-reduce:after:transition-none',
            // Forced colours repaint the line's fill, so focus shows as an outline there.
            'forced-colors:focus-visible:outline-1 forced-colors:focus-visible:-outline-offset-1 forced-colors:focus-visible:outline-solid',
          )}
        />
      )}
    </aside>
  )
}

export function AssistantPanel() {
  const phone = useIsMobile()
  const main = useMainWidth()
  const open = useStore((s) => s.assistantOpen)
  const setOpen = useStore((s) => s.setAssistantOpen)
  const generation = useStore((s) => s.assistantGeneration)
  const identity = useStore((s) => s.identityKey)
  const identityKnown = useIdentityKnown()
  const state = useStore((s) => s.assistantStatus?.state)
  const waiting = useStore(assistantWaiting) > 0
  const share = useStore(assistantShareView)
  const allowed = useAssistantAllowed()
  const supported = useAssistantAvailable()
  const textarea = useRef<HTMLTextAreaElement>(null)
  const [reconnect, setReconnect] = useState(0)
  const shown = supported && open
  const cards = useStore((s) => s.assistantConfirmations.length > 0)
  // Stored cards stay decidable in setup, so their status updates must arrive.
  const hasSession = supported && state !== undefined && (state !== 'setup' || cards)
  // Closed, the stream stays up only while the assistant works or waits on an approval.
  const streamable = hasSession && (open || state === 'running' || state === 'installing' || state === 'starting' || waiting)

  const opener = useRef<HTMLElement | null>(null)
  const close = () => {
    setOpen(false)
    if (!phone) queueMicrotask(() => (opener.current?.isConnected ? opener.current : document.getElementById(assistantTriggerID))?.focus())
  }

  useKeybindings('global', supported ? {
    assistant: (event) => {
      // Stopped as well, so a focused terminal or Browser page is not sent the chord.
      event.preventDefault()
      event.stopPropagation()
      if (useStore.getState().assistantOpen) close()
      else setOpen(true)
    },
  } : {})

  // Read once on load and on each open, before the stream decides whether there is a session; the read also says whether the switch is on.
  useEffect(() => {
    if (allowed && identityKnown && (open || useStore.getState().assistantStatus === null)) void refreshAssistant(useStore, api)
    if (open && streamRefused()) setReconnect((n) => n + 1)
  }, [allowed, identityKnown, open, identity])
  // Another tab or device may have turned the switch since: read again when this window comes back.
  useEffect(() => {
    if (!allowed || !identityKnown) return
    const reread = () => {
      if (document.visibilityState !== 'visible') return
      void refreshAssistant(useStore, api)
      if (streamRefused()) setReconnect((n) => n + 1)
    }
    window.addEventListener('focus', reread)
    document.addEventListener('visibilitychange', reread)
    return () => {
      window.removeEventListener('focus', reread)
      document.removeEventListener('visibilitychange', reread)
    }
  }, [allowed, identityKnown, identity])
  useEffect(() => (streamable ? connectAssistant(useStore, api) : undefined), [streamable, generation, identity, reconnect])
  useEffect(() => (supported && share ? trackViewContext(useStore) : undefined), [supported, share, identity])
  useEffect(() => (shown && hasSession && share ? syncViewContext(useStore, api) : undefined), [shown, hasSession, share, identity])

  // Opening by hand moves the keyboard in; a panel restored from a reload does not take it.
  const opened = useRef(shown)
  useEffect(() => {
    const was = opened.current
    opened.current = shown
    if (shown && !was && !phone) {
      opener.current = document.activeElement instanceof HTMLElement && document.activeElement !== document.body ? document.activeElement : null
      ;(textarea.current ?? document.getElementById('assistant'))?.focus()
    }
  }, [shown, phone])

  if (!shown) return null
  if (phone) {
    return (
      <Dialog open onOpenChange={setOpen}>
        <DialogContent
          id="assistant"
          variant="side"
          side="right"
          showCloseButton={false}
          aria-describedby={undefined}
          className="w-full rounded-none pl-[env(safe-area-inset-left)]"
          onOpenAutoFocus={(event) => {
            if (!textarea.current) return
            event.preventDefault()
            textarea.current.focus()
          }}
        >
          <DialogTitle className="sr-only">Assistant</DialogTitle>
          <AssistantSheet.Provider value><Content textarea={textarea} width={window.innerWidth} onClose={close} /></AssistantSheet.Provider>
        </DialogContent>
      </Dialog>
    )
  }
  return <DesktopAside main={main} onClose={close}>{(width) => <Content textarea={textarea} width={width} onClose={close} />}</DesktopAside>
}
