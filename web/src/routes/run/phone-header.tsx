import { useLayoutEffect, useRef } from 'react'
import type * as React from 'react'
import { useShallow } from 'zustand/react/shallow'
import { useAssistantAvailable } from '@/components/assistant/button'
import { ChevronLeft, Lock, Network, PanelRight, Search, Sparkles } from '@/components/icons'
import { RunActions, type ExtraItem } from '@/components/run-actions'
import { ConnectionLine } from '@/components/shell/connection'
import { PerUseBadge } from '@/components/per-use-badge'
import { Button } from '@/components/ui/button'
import { FadeStrip } from '@/components/ui/fade-strip'
import { StatusMark } from '@/components/ui/status-dot'
import { TabsList, TabsTrigger } from '@/components/ui/tabs'
import { coarsePointer, useMediaQuery } from '@/lib/hooks'
import { useKeyboardUp } from '@/lib/keyboard-inset'
import { useRunAccountLine, useRunPayer } from '@/lib/run-account'
import { headerStateName, markOf, runLabel, toneOf } from '@/lib/status'
import { historyDepth, redirectRoute, sessionEntry } from '@/lib/url-state'
import { modeLabel } from '@/routes/run/agent-name'
import { RunLinearIssue } from '@/routes/run/linear-issue'
import type { RunNavigation } from '@/routes/run/header'
import { runViewIcon } from '@/routes/run/view-icons'
import { defaultView, runViewLabel, type RunView } from '@/routes/run/views'
import { useStore } from '@/store'
import { useRunAllowForNow } from '@/store/allow-for-now'
import { diffTotals } from '@/store/diff'
import { useRunPresentation } from '@/store/hooks'
import { useParks } from '@/store/parks'
import type { RunRecord } from '@/store/runs'

const tabViews: RunView[] = ['session', 'changes', 'terminal', 'trace', 'files', 'browser']
// A Standard session's agent runs only in its terminal, so its tabs lead with Terminal.
const standardTabs: RunView[] = ['terminal', 'session', 'changes', 'trace', 'files', 'browser']
// A drawn button keeps the 48px bar's padding above and below it; its touch target stays 44px tall.
const barButton = 'relative coarse:h-9 coarse:after:absolute coarse:after:inset-x-0 coarse:after:top-1/2 coarse:after:h-11 coarse:after:-translate-y-1/2'

/** A text field, the composer or the terminal's input, has focus on a touch screen with the keyboard up. */
export function useKeyboardFold(): boolean {
  const coarse = useMediaQuery(coarsePointer)
  return useKeyboardUp('textarea') && coarse
}

/** Steps back past every entry this session pushed, a subagent's included, to the page it was opened from. */
function leave() {
  const entered = sessionEntry()
  const steps = entered === undefined ? 0 : entered - 1 - historyDepth()
  if (steps < 0) window.history.go(steps)
  else redirectRoute(useStore, { name: 'sessions', params: {} })
}

export function PhoneRunHeader({ run, view, views, nav, agentName, keyboard, primary, beside, detailsOpen, onDetails, onWorkflow, sideQuestions, harnessSwitch, extra, badges, pullRequest }: {
  run: RunRecord
  view: RunView
  views: RunView[]
  nav: RunNavigation
  agentName: string
  keyboard: boolean
  primary: { label: string; act: () => void; disabled?: boolean } | null
  /** A plain action before the filled one, such as Resume beside Review. */
  beside?: { label: string; act: () => void; disabled?: boolean } | null
  detailsOpen: boolean
  onDetails: (opener: HTMLElement | null) => void
  onWorkflow: (opener: HTMLElement | null) => void
  sideQuestions?: ExtraItem
  harnessSwitch?: ExtraItem | null
  extra: ExtraItem[]
  /** The access badges, at the end of the tab row. */
  badges?: React.ReactNode
  /** Kept to the Changes tab, where it cannot crowd the tabs. */
  pullRequest: React.ReactNode
}) {
  const shown = useRunPresentation(run, 'header')
  const timer = useRunAllowForNow(run)
  const parks = useParks(run)
  const assistant = useAssistantAvailable()
  // Chat shows an open request's own card, whose answer is the screen's one filled button.
  const asking = useStore((s) => (s.acpSessions[run.id]?.pending.length ?? 0) > 0)
  const totals = useStore(useShallow((s) => {
    const snapshot = s.diffs[run.id]?.snapshots[0] ?? s.diffs[run.id]?.persisted
    return snapshot?.truncated ? undefined : diffTotals(snapshot?.files)
  }))
  const notCurrent = useStore((s) => (s.diffs[run.id]?.snapshots[0] ?? s.diffs[run.id]?.persisted)?.notCurrent)
  const order = defaultView(run) === 'terminal' ? standardTabs : tabViews
  const tabs = order.filter((item) => views.includes(item) || item === view)
  // Tabs past the second can sit beyond the strip's edge beside the access badges, so the menu offers them too.
  const elsewhere: ExtraItem[] = tabs.slice(2).map((item) => ({ id: `view-${item}`, label: runViewLabel[item], Icon: runViewIcon[item], onSelect: () => nav.go(item) }))
  const strip = useRef<HTMLDivElement>(null)
  useLayoutEffect(() => {
    const row = strip.current
    if (keyboard || !row) return
    const align = () => row.querySelector('[aria-selected=true]')?.scrollIntoView({ block: 'nearest', inline: 'nearest' })
    align()
    // A rotate narrows the strip and the Changes counts widen the list; either can slide the chosen tab out of sight.
    const observer = new ResizeObserver(align)
    row.querySelectorAll('[data-slot=fade-strip], [role=tablist]').forEach((element) => observer.observe(element))
    return () => observer.disconnect()
  }, [view, keyboard])
  const panels: ExtraItem[] = [
    { id: 'details', label: detailsOpen ? 'Hide details' : 'Session details', Icon: PanelRight, onSelect: onDetails },
    { id: 'workflow', label: 'Session tree', Icon: Network, onSelect: onWorkflow },
    ...(sideQuestions ? [sideQuestions] : []),
    { id: 'search', label: 'Search…', Icon: Search, onSelect: () => useStore.getState().togglePalette(true) },
    ...(assistant ? [{ id: 'assistant', label: 'Assistant', Icon: Sparkles, onSelect: () => useStore.getState().setAssistantOpen(true) }] : []),
  ]
  const state = !run.switching ? headerStateName(run, shown, parks)
    : run.switching === run.mode ? 'Switching agents…' : `Switching to ${modeLabel[run.switching] ?? run.switching}…`
  const account = useRunAccountLine(run)
  const payer = useRunPayer(run)
  const viewTabs = (
    <TabsList aria-label="Session views" className="h-11 w-max min-w-full gap-0 px-1 coarse:h-11">
      {tabs.map((item) => (
        <TabsTrigger key={item} value={item} className="grow justify-center px-3">
          {runViewLabel[item]}
          {item === 'changes' && notCurrent && <span className="text-ui-sm font-normal text-state-failed">not current</span>}
          {item === 'changes' && totals && (totals.additions > 0 || totals.deletions > 0) && (
            <span aria-hidden className="text-ui-sm font-normal text-muted tabular-nums">+{totals.additions} −{totals.deletions}</span>
          )}
        </TabsTrigger>
      ))}
    </TabsList>
  )

  return (
    <>
      <header data-slot="pane-header" className={keyboard ? 'flex h-11 shrink-0 items-center gap-1 border-b border-seam px-1' : 'flex h-12 shrink-0 items-center gap-1 px-1'}>
        <Button variant="ghost" size="icon" label="Back" onClick={leave}>
          <ChevronLeft />
        </Button>
        <div className={keyboard ? 'flex min-w-0 flex-1 items-center gap-2' : 'flex min-w-0 flex-1 flex-col'}>
          <h1 tabIndex={-1} className="flex min-w-0 items-center gap-1.5 text-ui font-medium outline-none">
            <span className="truncate">{runLabel(run)}</span>
            {run.protected && <Lock role="img" aria-label="Protected: only the owner or an admin can message, control or stop this session" className="size-3.5 shrink-0 text-muted" />}
          </h1>
          <p className="flex min-w-0 shrink-0 items-center gap-1.5 text-ui-sm text-muted">
            <StatusMark tone={toneOf(shown)} mark={markOf(shown)} />
            <span className={keyboard ? 'whitespace-nowrap max-[399px]:sr-only' : 'min-w-0 truncate'}>
              <span role="status">{state}</span>
              {!keyboard && <span> / {agentName} / {modeLabel[run.mode] ?? run.mode}</span>}
            </span>
            {!keyboard && <RunLinearIssue run={run} compact className="coarse:h-auto coarse:px-0" />}
          </p>
        </div>
        {beside && !keyboard && <Button size="sm" variant="secondary" className={barButton} disabled={beside.disabled} onClick={beside.act}>{beside.label}</Button>}
        {primary && !keyboard && <Button size="sm" variant={asking && view === 'session' ? 'secondary' : 'primary'} className={barButton} disabled={primary.disabled} onClick={primary.act}>{primary.label}</Button>}
        <RunActions run={run} compact leading={harnessSwitch} views={[...elsewhere, ...panels]} extra={extra} />
      </header>
      {timer && <div className="flex shrink-0 flex-wrap items-center gap-1 px-3 pb-1">{badges}</div>}
      {account && !keyboard && <p className="flex flex-wrap items-center gap-x-1.5 gap-y-0.5 break-words pr-3 pb-1 pl-9 text-ui-sm text-muted coarse:pl-13">{account}{payer && <PerUseBadge title={payer.title} />}</p>}
      {/* Folded, the tabs stay mounted out of sight: each view's panel is labelled by its tab. */}
      <div ref={strip} className={keyboard ? 'sr-only' : 'flex h-11 shrink-0 items-stretch border-b border-seam'}>
        {/* Over the row's bottom line, as the tabs' underline is; the scroll padding stops a chosen tab clear of the 22px fade. */}
        {keyboard ? viewTabs : <FadeStrip className="-mb-px scroll-px-6">{viewTabs}</FadeStrip>}
        {!keyboard && !timer && <div className="flex min-w-0 shrink-0 items-center gap-1 pr-3 pl-1 empty:hidden">{badges}</div>}
      </div>
      {!keyboard && view === 'changes' && pullRequest && (
        <div className="flex h-11 shrink-0 items-center overflow-x-auto border-b border-seam px-2 [&>[role=group]]:ml-0 [&>[role=group]]:pl-0">{pullRequest}</div>
      )}
      <ConnectionLine className="border-b border-seam px-4 py-1" />
    </>
  )
}
