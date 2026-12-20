import { useCallback, useEffect, useRef, useState } from 'react'
import { Eye, LoaderCircle } from '@/components/icons'
import { connectionLabel } from '@/components/shell/connection'
import { TerminalPane, TerminalSpinner } from '@/components/terminal-pane'
import { Button } from '@/components/ui/button'
import { EmptyState } from '@/components/ui/empty-state'
import { useIsMobile } from '@/lib/breakpoints'
import { allowed } from '@/lib/permissions'
import { phoneScreen, useMediaQuery } from '@/lib/hooks'
import { message } from '@/lib/format'
import { endedStatuses, type AgentTerminal } from '@/routes/run/agent-terminal'
import { DraftFailure } from '@/routes/run/composer'
import { useDraftError } from '@/routes/run/composer-state'
import { usePresenceSummary } from '@/routes/run/multiplayer-controls'
import { ShellTerminal } from '@/routes/run/shell-terminal'
import { SleepCallout } from '@/routes/run/sleep-callout'
import { limitReason, StopShellDialog, terminalPanelID, TerminalTabs, type RunShells } from '@/routes/run/shells'
import { useWakeOnTyping } from '@/routes/run/typing'
import { TerminalHistory } from '@/routes/terminal/history'
import { ControlButton } from '@/routes/terminal/control-button'
import { cn } from '@/lib/utils'
import { useStore } from '@/store'
import { useSelf } from '@/store/hooks'
import { useParks } from '@/store/parks'
import { shellEnded } from '@/store/terminal'
import type { DevTerminal } from '@/lib/development-types'
import type { RunRecord } from '@/store/runs'

/** `watching` is the line under a terminal this tab does not control: who does, and the way to take over. */
function Presence({ run, agent, watching }: { run: RunRecord; agent: AgentTerminal; watching?: boolean }) {
  const { summary, title } = usePresenceSummary(run, agent)
  // "Nobody controls" would truncate beside Take control at 360px.
  const narrow = useMediaQuery('(max-width: 399px)')
  const { state } = agent.session
  const ended = endedStatuses.includes(run.status)
  const parks = useParks(run)
  const sandbox = run.sandbox?.state === 'ending'
    ? 'Closing · read-only'
    : ended
      ? 'Sandbox removed · read-only'
      : run.sandbox?.state === 'starting'
        ? 'Sandbox starting'
        : run.sandbox?.state === 'releasing'
          ? parks?.incomplete ? 'Checkout not parked yet' : 'Freeing the sandbox'
          : run.sandbox?.state === 'none' && 'No sandbox'
  const showConnection = !agent.starting && !sandbox && state.connection !== 'live'
  // Without a sandbox there is no terminal to control.
  const steerable = agent.steerable && !sandbox
  if (watching && !sandbox && !showConnection && !steerable) return null
  return (
    <div
      role="group"
      aria-label="Session presence"
      className={cn('flex min-w-0 items-center gap-2', watching ? 'h-10 shrink-0 border-t border-seam bg-chrome px-4 coarse:h-11' : 'control-matrix-clear')}
    >
      {watching && <Eye aria-hidden className="size-4 shrink-0 text-muted" />}
      {sandbox && <span className="min-w-0 truncate pr-1 text-ui-sm text-muted">{sandbox}</span>}
      {showConnection && <span className="shrink-0 text-ui-sm text-state-needs-you">{connectionLabel[state.connection]}</span>}
      {steerable && (
        <span className={cn('min-w-0 truncate text-ui-sm text-muted tabular-nums', watching && 'flex-1')} title={title}>
          {narrow ? summary.replace(/^Nobody controls/, 'No one') : summary}
        </span>
      )}
      {steerable && (
        <ControlButton
          ownsControl={agent.localControl}
          unavailable={agent.controlUnavailable}
          onTakeControl={agent.session.takeControl}
          onReleaseControl={agent.session.releaseControl}
          takeover={agent.takeover.interaction}
        />
      )}
    </div>
  )
}

function Notice({ run, agent }: { run: RunRecord; agent: AgentTerminal }) {
  const roomStatusError = useStore((s) => s.roomStatusError[run.id])
  const { state, sessionMissing, retry } = agent.session
  const ended = endedStatuses.includes(run.status)
  const lines = [
    state.steerDenied && 'You can watch this session but not type in it.',
    state.message && (state.refused && sessionMissing && ended
      ? 'This session has ended and left no recorded terminal to replay.'
      : state.message),
    roomStatusError && `Presence unavailable: ${roomStatusError}`,
  ].filter(Boolean)
  const canRetry = state.refused && !ended
  if (lines.length === 0 && !canRetry) return null
  return (
    <div className="flex shrink-0 items-center gap-2 border-b border-seam px-3 py-1 text-ui-sm text-muted">
      <p role="status" className="flex min-w-0 flex-1 flex-wrap gap-x-2 break-words whitespace-pre-wrap">
        {lines.map((line) => <span key={String(line)}>{line}</span>)}
      </p>
      {canRetry && <Button size="sm" variant="ghost" onClick={retry}>Retry</Button>}
    </div>
  )
}

/**
 * On a phone an Enhanced session has no agent terminal to land on, so the
 * first time its Terminal tab is viewed it shows a running shell a person
 * started and has not hidden. It never starts one: viewing a tab must not
 * start a process or take a lease.
 */
function useRunningShellOnPhone(shells: RunShells, wanted: boolean) {
  const mobile = useIsMobile()
  const asked = useRef(false)
  const [failed, setFailed] = useState(false)
  const [waiting, setWaiting] = useState<{ from: DevTerminal[] | undefined } | null>(null)
  const { runID, visible, canOpen, refresh, show, setError } = shells
  const terminals = useStore((state) => state.shellDocks[runID]?.terminals)
  const showRunning = useCallback(() => {
    const dock = useStore.getState().shellDocks[runID]
    if (!dock || dock.shellShown) return
    const mine = dock.terminals.filter((terminal) =>
      dock.tabs.includes(terminal.terminal_id) && terminal.started_by === 'member' && !shellEnded(terminal))
    // A shell reads unavailable until it reattaches after a reload, so a running one only wins a tie.
    const running = mine.find((terminal) => terminal.process.state === 'running') ?? mine[0]
    if (running) show(running.terminal_id)
  }, [runID, show])
  useEffect(() => {
    if (!mobile || !wanted || !visible || !canOpen || asked.current || failed) return
    asked.current = true
    void (async () => {
      const before = useStore.getState().shellDocks[runID]?.terminals
      // refresh() drops a list that an Open shell or a newer poll overtook,
      // so the shell it started is never synced away.
      try {
        await refresh()
      } catch (cause) {
        setError(message(cause))
        setFailed(true)
        return
      }
      showRunning()
      // A newer poll syncs the list instead; the effect below picks it up.
      const after = useStore.getState().shellDocks[runID]?.terminals
      if (after === before) setWaiting({ from: after })
    })()
  }, [canOpen, failed, mobile, refresh, runID, setError, showRunning, visible, wanted])
  useEffect(() => {
    if (!waiting || terminals === waiting.from) return
    setWaiting(null)
    showRunning()
  }, [waiting, terminals, showRunning])
  return failed ? () => {
    asked.current = false
    setError(null)
    setFailed(false)
  } : undefined
}

export function TerminalView({ run, agent, shells, onCaptures }: {
  run: RunRecord
  agent: AgentTerminal
  shells: RunShells
  onCaptures: (returnTo: HTMLElement | null) => void
}) {
  const shellShown = shells.dock.shellShown && shells.dock.activeTab !== null && shells.canOpen
  const tabs = <TerminalTabs shells={shells} agent={agent.hasAgentTerminal} />
  const tabbed = shells.canOpen && shells.dock.tabs.length > 0
  const { controller, session, takeover } = agent
  const { state, replaying, controlMetadata } = session
  const retryShellList = useRunningShellOnPhone(shells, !agent.hasAgentTerminal && !shellShown)
  const mobile = useIsMobile()
  // Kept while the attach is down, so a reconnect redraws nothing. A phone follows the PTY and keeps its control in the toolbar.
  const mirror = useRef(false)
  if (state.connection === 'live') mirror.current = !agent.localControl
  const watching = !useMediaQuery(phoneScreen) && mirror.current
  const resumeError = useDraftError(run.id)
  const self = useSelf(run.workspace_id)
  const steerOthers = useStore((s) => s.workspaces[run.workspace_id]?.steer_others)
  const wakeOnKey = useWakeOnTyping(run, allowed('steer', self, { owner: run.member_id, protected: run.protected, steerOthers }), true)

  return (
    <div className="tab-room-first relative flex h-full min-h-0 flex-col">
      {shells.error && (
        <div className="flex min-h-tab-0 shrink-0 items-center gap-2 border-b border-seam py-1 pr-3 pl-tab-3">
          <p role="alert" className="min-w-0 flex-1 text-ui-sm text-state-failed">{shells.error}</p>
          {retryShellList && <Button size="sm" variant="ghost" onClick={retryShellList}>Retry</Button>}
        </div>
      )}
      {/* A Standard session's main view, with no message box to hold a refused Resume or offer one. */}
      <div className="flex shrink-0 flex-col gap-2 px-3 pt-tab-2 empty:hidden">
        {!run.acp && <DraftFailure runID={run.id} failure={resumeError} compact />}
        <SleepCallout run={run} noComposer={!run.acp} />
      </div>
      <div className="relative min-h-0 flex-1">
      {shellShown && (
        <div
          data-slot="shell-terminal"
          id={terminalPanelID(run.id).shell}
          role={tabbed ? 'tabpanel' : undefined}
          aria-label={tabbed ? 'Shell' : undefined}
          className="absolute inset-0 flex flex-col"
        >
          <ShellTerminal shells={shells} tabs={tabs} onCaptures={onCaptures} />
        </div>
      )}
      {agent.hasAgentTerminal ? (
        <div
          id={terminalPanelID(run.id).agent}
          role={tabbed ? 'tabpanel' : undefined}
          aria-label={tabbed ? 'Agent' : undefined}
          inert={shellShown}
          className={cn('absolute inset-0 flex flex-col', shellShown && 'invisible')}
          onKeyDownCapture={(event) => {
            // The terminal of a session with no sandbox replays its last screen and takes no input; a key there starts one.
            // Captured: xterm stops the keys it takes from going further.
            if (event.target === controller.terminal?.textarea && !event.metaKey && !event.ctrlKey && (event.key.length === 1 || event.key === 'Enter')) wakeOnKey(event.key)
          }}
        >
          <div className="min-h-0 flex-1">
          <TerminalPane
            controller={controller}
            tabs={tabs}
            scaled={watching}
            toolbarEnd={!watching && <Presence run={run} agent={agent} />}
            notice={<Notice run={run} agent={agent} />}
            onCaptures={onCaptures}
            writable={state.write && !agent.starting && !replaying}
            controlAppearance={watching ? undefined : agent.liveWritable ? 'active'
              : state.connection !== 'live' || state.steerDenied || !agent.steerable || replaying || agent.readingHistory
                ? 'hidden' : controlMetadata?.loss ?? 'hidden'}
            takeoverProgress={takeover.holderProgress}
            readingSurface={agent.readingHistory ? agent.historyTools : undefined}
            surface={
              <TerminalHistory
                controller={controller}
                cache={agent.historyCache}
                enabled={!agent.starting && !replaying}
                beforeDispose={agent.beforeDispose}
                tools={agent.historyTools}
                onReadingChange={agent.setReadingHistory}
              />
            }
            imageTarget={run.id}
            imageUploadEnabled={!agent.starting && state.connection === 'live' && state.write && !state.steerDenied}
            replaying={replaying}
          >
            {agent.starting ? <TerminalSpinner label="Starting the session's sandbox" /> : controller.held && <TerminalSpinner label="Loading the latest state" />}
          </TerminalPane>
          </div>
          {watching && <Presence run={run} agent={agent} watching />}
        </div>
      ) : !shellShown && (
        <div className="absolute inset-0 flex flex-col">
          <div role="toolbar" aria-label="Terminal toolbar" className="flex h-8 shrink-0 items-center gap-1 border-b border-seam bg-chrome pr-1 pl-tab-1 coarse:h-11">
            {tabs}
          </div>
          <EmptyState
            title="No agent terminal"
            action={mobile && shells.canOpen && (
              <div className="flex flex-col items-center gap-2">
                <Button disabled={!shells.canAdd} onClick={() => void shells.open()}>
                  {shells.busy && <LoaderCircle aria-hidden className="animate-spin motion-reduce:animate-none" />}
                  Open shell
                </Button>
                {shells.atLimit && <p className="max-w-80 text-ui-sm text-muted">{limitReason}</p>}
              </div>
            )}
          >
            An Enhanced session talks to its agent in the Chat view. Open a shell to work in the session’s sandbox.
          </EmptyState>
        </div>
      )}
      </div>
      <StopShellDialog shells={shells} />
    </div>
  )
}
