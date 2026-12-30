import { useCallback, useEffect, useRef, useState } from 'react'
import { Check, ChevronDown, Plus, SquareTerminal, X } from '@/components/icons'
import { AgentGlyph } from '@/components/ui/agent-glyph'
import { Button } from '@/components/ui/button'
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from '@/components/ui/dialog'
import { FadeStrip } from '@/components/ui/fade-strip'
import { Menu, MenuContent, MenuItem, MenuLabel, MenuSeparator, MenuTrigger } from '@/components/ui/menu'
import { registerCarrier } from '@/lib/pop-out'
import { controlMoving } from '@/routes/run/control-moving'
import { api } from '@/lib/api'
import { useIsMobile } from '@/lib/breakpoints'
import { onTabListKeyDown } from '@/lib/keys'
import { message } from '@/lib/format'
import { memberName } from '@/lib/member-name'
import { shellName } from '@/lib/shell-name'
import type { DevControlFence, DevController, DevTerminal } from '@/lib/types'
import { headChip } from '@/components/ui/head-tools'
import { cn } from '@/lib/utils'
import { useStore, type RootState } from '@/store'
import { getShellSocket, initialRunShellDock, shellEnded, type RunShellDockState } from '@/store/terminal'

/** Mirrors maxRunShells in internal/scheduler/run_shell.go. */
const maxOwnShells = 4
export const limitReason = `People can run ${maxOwnShells} shells in a session; the agent’s are counted apart. Stop one to open another.`

export const shellPollMs = (visible: boolean) => (visible ? 2_000 : 10_000)

const shellControlKey = (runID: string, terminal: Pick<DevTerminal, 'terminal_id' | 'incarnation'>) =>
  `${runID}:${terminal.terminal_id}:${terminal.incarnation}`


function shellLabel(terminal: DevTerminal): string {
  const name = shellName(terminal.name)
  return terminal.process.state === 'running' ? name : `${name} ${terminal.process.state}`
}

export function controllerName(controller: DevController, names: Pick<RootState, 'members' | 'mergedInto'>): string {
  if (controller.kind === 'run_agent') return 'The agent'
  if (controller.kind === 'assistant') return 'The Assistant'
  return controller.member_id ? memberName(names, controller.member_id) : 'Someone'
}

export function useRunShells(runID: string, visible: boolean) {
  const run = useStore((s) => s.runs[runID])
  const dock = useStore((s) => s.shellDocks[runID] ?? initialRunShellDock)
  const paused = useStore((s) => s.pausedRuns[runID] ?? run?.paused)
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState<string | null>(null)
  const [stopRequest, setStopRequest] = useState<{ terminal: DevTerminal; controller: DevController } | null>(null)
  const revision = useRef(0)
  // Keyed by shellControlKey. They outlive the mounted shell so returning to a
  // tab reclaims the lease this page held instead of reading it as occupied.
  const writeIntent = useRef<Record<string, boolean>>({})
  const controlSessions = useRef<Record<string, string>>({})
  // Set by an action that asks for a shell; its terminal takes the keyboard
  // once it has drawn, because the control that asked is gone by then.
  const focusShell = useRef(false)
  const canOpen = paused === false && (run?.status === 'running' || run?.status === 'needs-attention')

  const refresh = useCallback(async () => {
    const current = ++revision.current
    const result = await api.devTerminalList({ run_id: runID })
    if (revision.current === current) useStore.getState().syncShellTerminals(runID, result.terminals)
  }, [runID])

  useEffect(() => {
    let cancelled = false
    let timer: number | undefined
    const poll = async () => {
      if (document.visibilityState === 'visible') {
        try {
          await refresh()
        } catch (cause) {
          if (!cancelled) setError(message(cause))
        }
      }
      if (!cancelled) timer = window.setTimeout(() => void poll(), shellPollMs(visible))
    }
    void poll()
    return () => {
      cancelled = true
      revision.current++
      clearTimeout(timer)
    }
  }, [refresh, visible])

  // Closing a tab removes the control that held focus. Hand the keyboard to
  // what the dock selected next instead of leaving it on `body`.
  const tabCount = useRef(dock.tabs.length)
  useEffect(() => {
    const closed = dock.tabs.length < tabCount.current
    tabCount.current = dock.tabs.length
    if (!closed || (document.activeElement && document.activeElement !== document.body)) return
    // Never into a tile that is not the focused one: taking the keyboard there would move the tile focus.
    const focused = useStore.getState().tiles.focused
    Array.from(document.querySelectorAll<HTMLElement>(`[data-shell-focus="${runID}"]`))
      .find((target) => !target.closest('[inert]') && (target.closest<HTMLElement>('[data-tile]')?.dataset.tile ?? focused) === focused)
      ?.focus()
  }, [dock.tabs.length])

  const atLimit = dock.terminals.filter((item) => item.started_by !== 'run_agent' && !shellEnded(item)).length >= maxOwnShells
  const open = useCallback(async (): Promise<DevTerminal | undefined> => {
    setBusy(true)
    setError(null)
    try {
      const result = await api.devTerminalStart({ run_id: runID })
      revision.current++
      writeIntent.current[shellControlKey(runID, result.terminal)] = true
      const s = useStore.getState()
      const current = s.shellDocks[runID]?.terminals ?? []
      s.syncShellTerminals(runID, [...current.filter((item) => item.terminal_id !== result.terminal.terminal_id), result.terminal])
      focusShell.current = true
      s.selectShellTab(runID, result.terminal.terminal_id)
      return result.terminal
    } catch (cause) {
      setError(message(cause))
      return undefined
    } finally {
      setBusy(false)
    }
  }, [runID])

  /** `from` is the controller the person agreed to take the shell from. */
  const stop = useCallback(async (terminal: DevTerminal, from?: DevController) => {
    const surface = { kind: 'terminal' as const, id: terminal.terminal_id, incarnation: terminal.incarnation }
    const held = getShellSocket(runID, terminal.terminal_id)?.controlMetadata?.()
    let acquired: DevControlFence | undefined
    setStopRequest(null)
    setBusy(true)
    setError(null)
    try {
      let fence: DevControlFence | undefined = held?.has_control
        ? { control_session_id: held.control_session_id, control_generation: held.control_generation }
        : undefined
      if (!fence) {
        const controller = from ?? (await api.devControlStatus({ run_id: runID, surface })).controller
        if (controller && !from && controller.control_session_id !== controlSessions.current[shellControlKey(runID, terminal)]) {
          setStopRequest({ terminal, controller })
          return
        }
        const result = await api.devControlAcquire({
          run_id: runID, surface, control_session_id: crypto.randomUUID(),
          ...(controller ? { takeover: true, expected_generation: controller.control_generation } : {}),
        })
        if (!result.controller) throw new Error('dev.control.acquire returned no controller')
        fence = acquired = {
          control_session_id: result.controller.control_session_id,
          control_generation: result.controller.control_generation,
        }
      }
      const result = await api.devTerminalStop({
        run_id: runID, terminal_id: terminal.terminal_id, incarnation: terminal.incarnation, ...fence, timeout_ms: 3000,
      })
      if (result.timed_out) setError('Terminal stop timed out; refresh the process state before another explicit stop.')
      else useStore.getState().closeShellTab(runID, terminal.terminal_id)
      await refresh()
    } catch (cause) {
      setError(message(cause))
    } finally {
      if (acquired) await api.devControlRelease({ run_id: runID, surface, ...acquired }).catch((cause) => setError(message(cause)))
      setBusy(false)
    }
  }, [runID, refresh])

  return {
    runID,
    dock,
    visible,
    canOpen,
    atLimit,
    canAdd: canOpen && !busy && !atLimit,
    busy,
    writeIntent,
    controlSessions,
    focusShell,
    open,
    show: (tab: string) => {
      focusShell.current = !dock.shellShown || dock.activeTab !== tab
      useStore.getState().selectShellTab(runID, tab)
    },
    stop,
    stopRequest,
    cancelStop: () => setStopRequest(null),
    refresh,
    error,
    setError,
  }
}

export type RunShells = ReturnType<typeof useRunShells>

export const terminalPanelID = (runID: string) => ({ agent: `run-agent-panel-${runID}`, shell: `run-shell-panel-${runID}` })

/** Where focus lands after a tab closes: the selected tab, else the control that opens one. */
const focusTarget = (runID: string) => ({ 'data-shell-focus': runID })

/** What closing a shell's tab can mean. Stopping needs no control beforehand:
 * `shells.stop` takes it, and asks first when someone else holds it. */
export function ShellCloseItems({ shells, terminal, onClose }: { shells: RunShells; terminal: DevTerminal; onClose?: () => void }) {
  const hide = () => {
    onClose?.()
    useStore.getState().closeShellTab(shells.runID, terminal.terminal_id)
  }
  if (shellEnded(terminal)) return <MenuItem onSelect={hide}>Close</MenuItem>
  return (
    <>
      <MenuItem onSelect={hide}>Hide, keep running</MenuItem>
      <MenuItem
        tone="danger"
        disabled={shells.busy}
        onSelect={() => {
          onClose?.()
          void shells.stop(terminal)
        }}
      >
        Stop shell
      </MenuItem>
    </>
  )
}

export function StopShellDialog({ shells }: { shells: RunShells }) {
  const members = useStore((s) => s.members)
  const mergedInto = useStore((s) => s.mergedInto)
  const shown = useRef(shells.stopRequest)
  if (shells.stopRequest) shown.current = shells.stopRequest
  const request = shown.current
  return (
    <Dialog open={shells.stopRequest !== null} onOpenChange={(open) => { if (!open) shells.cancelStop() }}>
      <DialogContent>
        {request && (
          <>
            <DialogHeader>
              <DialogTitle>Stop {shellName(request.terminal.name)}?</DialogTitle>
              <DialogDescription>
                {controllerName(request.controller, { members, mergedInto })} controls this shell. Stopping it ends its process for everyone using it.
              </DialogDescription>
            </DialogHeader>
            <DialogFooter>
              <Button variant="secondary" onClick={shells.cancelStop}>Cancel</Button>
              <Button variant="danger" disabled={shells.busy} onClick={() => void shells.stop(request.terminal, request.controller)}>
                Stop shell
              </Button>
            </DialogFooter>
          </>
        )}
      </DialogContent>
    </Dialog>
  )
}

export function TerminalTabs({ shells, agent }: { shells: RunShells; agent: boolean }) {
  const mobile = useIsMobile()
  const { runID, dock } = shells
  const harness = useStore((s) => s.runs[runID]?.harness ?? '')
  const [closing, setClosing] = useState<string | null>(null)
  const showAgent = () => useStore.getState().setShellShown(runID, false)
  const open = shells.canOpen ? dock.tabs.flatMap((id) => dock.terminals.find((item) => item.terminal_id === id) ?? []) : []
  const hidden = shells.canOpen ? dock.terminals.filter((item) => !dock.tabs.includes(item.terminal_id) && !shellEnded(item)) : []
  const ids = [...(agent ? [''] : []), ...open.map((item) => item.terminal_id)]
  const active = dock.shellShown ? dock.activeTab ?? '' : ''
  const index = Math.max(0, ids.indexOf(active))
  const [focused, setFocused] = useState(index)
  useEffect(() => setFocused(index), [index])
  // The strip scrolls sideways and keeps the chosen tab in view as it is picked, listed or resized. Only the strip
  // moves: scrollIntoView would also scroll the panel around it, which clips its overflow.
  const selectedTab = useRef<HTMLButtonElement>(null)
  const selectedShown = ids.includes(active)
  useEffect(() => {
    const strip = selectedTab.current?.closest<HTMLElement>('[role=tablist]')
    const chip = selectedTab.current?.closest('[role=tablist] > *')
    if (!strip || !chip) return
    const reveal = () => {
      const box = strip.getBoundingClientRect()
      const { left, right } = chip.getBoundingClientRect()
      strip.scrollLeft += Math.min(0, left - box.left) + Math.max(0, right - box.right)
    }
    const observer = new ResizeObserver(reveal)
    observer.observe(strip)
    return () => observer.disconnect()
  }, [active, selectedShown])

  const agentStarted = (terminal: DevTerminal) => terminal.started_by === 'run_agent'

  if (mobile) {
    const current = open.find((item) => item.terminal_id === active)
    const label = current ? shellLabel(current) : agent ? 'Agent' : 'Terminal'
    const check = (id: string) => <Check className={id === active ? undefined : 'invisible'} />
    return (
      <Menu>
        <MenuTrigger asChild>
          <Button variant="ghost" size="sm" aria-label={`Terminal: ${label}`} {...focusTarget(runID)}>
            {label}
            <ChevronDown />
          </Button>
        </MenuTrigger>
        <MenuContent align="start">
          {agent && <MenuItem icon={check('')} onSelect={showAgent}>Agent</MenuItem>}
          {open.map((item) => (
            <MenuItem
              key={item.terminal_id}
              icon={check(item.terminal_id)}
              description={agentStarted(item) ? 'Started by the agent' : undefined}
              onSelect={() => shells.show(item.terminal_id)}
            >
              {shellLabel(item)}
            </MenuItem>
          ))}
          {shells.canOpen && (
            <>
              <MenuSeparator />
              <MenuItem
                icon={<Plus />}
                disabled={!shells.canAdd}
                description={shells.atLimit ? limitReason : undefined}
                onSelect={() => void shells.open()}
              >
                New shell
              </MenuItem>
              {hidden.length > 0 && <MenuLabel>Hidden, still running</MenuLabel>}
              {hidden.map((item) => (
                <MenuItem key={item.terminal_id} icon={<Check className="invisible" />} onSelect={() => shells.show(item.terminal_id)}>
                  Show {shellName(item.name)}
                </MenuItem>
              ))}
            </>
          )}
        </MenuContent>
      </Menu>
    )
  }

  const tab = (id: string, i: number) => ({
    role: 'tab',
    ...(id === active ? { ...focusTarget(runID), ref: selectedTab } : {}),
    'aria-selected': id === active,
    'aria-controls': terminalPanelID(runID)[id ? 'shell' : 'agent'],
    tabIndex: i === focused ? 0 : -1,
    onFocus: () => setFocused(i),
    onClick: () => (id ? shells.show(id) : showAgent()),
  }) as const

  return (
    <>
      {open.length > 0 && (
        <FadeStrip role="tablist" aria-label="Terminals" className="flex flex-initial touch-pan-x items-center gap-0.5">
          {agent && (
            <Button
              {...tab('', 0)}
              variant="ghost"
              size="sm"
              className={headChip}
              onKeyDown={(event) => onTabListKeyDown(event, ids.length, focused, setFocused)}
            >
              <AgentGlyph agent={harness} />
              Agent
            </Button>
          )}
          {open.map((item, position) => {
            const id = item.terminal_id
            const i = position + (agent ? 1 : 0)
            const ended = shellEnded(item)
            const close = (
              <Button
                variant="ghost"
                size="icon-sm"
                label={`Close ${shellName(item.name)}`}
                tabIndex={-1}
                className={cn('size-5 opacity-0 group-hover/chip:opacity-100 focus-visible:opacity-100 coarse:size-11 coarse:opacity-100 [&_svg]:size-3', (closing === id || id === active) && 'opacity-100')}
                onClick={ended ? () => useStore.getState().closeShellTab(runID, id) : undefined}
              >
                <X />
              </Button>
            )
            return (
              <div
                key={id}
                className={cn('group/chip flex min-w-0 shrink-0 items-center rounded-control pr-0.5 transition-colors motion-reduce:transition-none', id === active ? 'bg-chosen shadow-chosen' : 'hover:bg-hover')}
              >
                <Button
                  {...tab(id, i)}
                  variant="ghost"
                  size="sm"
                  hint={agentStarted(item) ? 'Started by the agent' : undefined}
                  aria-label={agentStarted(item) ? `${shellLabel(item)}, started by the agent` : undefined}
                  aria-keyshortcuts="Delete Backspace"
                  className={cn(headChip, 'max-w-44 pr-1 hover:bg-transparent aria-selected:bg-transparent aria-selected:shadow-none coarse:pr-1')}
                  onKeyDown={(event) => {
                    const bare = !event.altKey && !event.ctrlKey && !event.metaKey && !event.shiftKey
                    if (bare && (event.key === 'Delete' || event.key === 'Backspace')) {
                      event.preventDefault()
                      if (ended) useStore.getState().closeShellTab(runID, id)
                      else setClosing(id)
                      return
                    }
                    onTabListKeyDown(event, ids.length, focused, setFocused)
                  }}
                >
                  {agentStarted(item) ? <AgentGlyph agent={harness} /> : <SquareTerminal />}
                  <span className="min-w-0 truncate">{shellLabel(item)}</span>
                </Button>
                {ended ? close : (
                  <Menu open={closing === id} onOpenChange={(next) => setClosing(next ? id : null)}>
                    <MenuTrigger asChild>{close}</MenuTrigger>
                    <MenuContent align="start">
                      <ShellCloseItems shells={shells} terminal={item} />
                    </MenuContent>
                  </Menu>
                )}
              </div>
            )
          })}
        </FadeStrip>
      )}
      {shells.canOpen && (
        <>
          <Button
            {...focusTarget(runID)}
            variant="ghost"
            size="sm"
            aria-label="New shell"
            className={headChip}
            hint={shells.atLimit ? limitReason : 'New shell in this session’s sandbox'}
            aria-disabled={!shells.canAdd || undefined}
            onClick={() => {
              if (shells.canAdd) void shells.open()
            }}
          >
            <Plus />
            <span className="hidden @sm/head:inline">Shell</span>
          </Button>
          {shells.atLimit && (
            // The disabled + Shell says why in its tooltip, which a tap never opens, so a touch screen shows the words.
            <span role="status" className="sr-only coarse:not-sr-only coarse:shrink-0 coarse:px-1 coarse:text-ui-sm coarse:text-muted">
              At most {maxOwnShells} shells{dock.terminals.some(agentStarted) && ' besides the agent’s'}
            </span>
          )}
          {hidden.length > 0 && (
            <Menu>
              <MenuTrigger asChild>
                <Button variant="ghost" size="sm" className={headChip} aria-label={`${hidden.length} hidden ${hidden.length === 1 ? 'shell' : 'shells'}`}>
                  {hidden.length} hidden
                  <ChevronDown />
                </Button>
              </MenuTrigger>
              <MenuContent align="start">
                <MenuLabel>Hidden, still running</MenuLabel>
                {hidden.map((item) => (
                  <MenuItem key={item.terminal_id} onSelect={() => shells.show(item.terminal_id)}>Show {shellName(item.name)}</MenuItem>
                ))}
              </MenuContent>
            </Menu>
          )}
        </>
      )}
    </>
  )
}

// Which shell is on show moves with Terminal; the shells themselves are read from the server.
registerCarrier<Pick<RunShellDockState, 'hidden' | 'activeTab' | 'shellShown'> & { control: boolean }>('terminal', {
  take: (runID) => {
    const held = useStore.getState().shellDocks[runID] ?? initialRunShellDock
    return { control: controlMoving.delete(runID), hidden: held.hidden, activeTab: held.activeTab, shellShown: held.shellShown }
  },
  put: (runID, { control, ...carried }) => {
    if (control) controlMoving.add(runID)
    useStore.setState((s) => ({ shellDocks: { ...s.shellDocks, [runID]: { ...(s.shellDocks[runID] ?? initialRunShellDock), ...carried } } }))
  },
})
