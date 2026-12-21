import { type ReactNode, useEffect, useRef, useState } from 'react'
import { toast } from 'sonner'
import { Dock, type DockContainment } from '@/components/dock'
import { TerminalPane, TerminalSpinner } from '@/components/terminal-pane'
import { type XtermController, useXterm } from '@/components/xterm-host'
import {
  AlertDialog,
  AlertDialogAction,
  AlertDialogCancel,
  AlertDialogContent,
  AlertDialogDescription,
  AlertDialogFooter,
  AlertDialogHeader,
  AlertDialogTitle,
} from '@/components/ui/alert-dialog'
import { Cable, CircleCheck, Ellipsis, RotateCcw, Save, Square, SquareTerminal } from '@/components/icons'
import { Button } from '@/components/ui/button'
import { EmptyState } from '@/components/ui/empty-state'
import { FailureCallout } from '@/components/ui/failure-callout'
import { RelativeTime } from '@/components/ui/relative-time'
import { Spinner } from '@/components/ui/spinner'
import { StateBadge } from '@/components/ui/status-dot'
import {
  Menu,
  MenuContent,
  MenuItem,
  MenuTrigger,
} from '@/components/ui/menu'
import { api, type Api } from '@/lib/api'
import { copyText } from '@/lib/clipboard'
import { errorSentence, message } from '@/lib/format'
import { phoneScreen, useDelayed, useMediaQuery } from '@/lib/hooks'
import { openOAuthLink, remoteOAuthInstructions } from '@/lib/oauth-forward'
import type { ConnectionState } from '@/lib/stream'
import {
  type AttachDataKind,
  type Attachment,
  connectAttach,
  replayGate,
  standardGeometry,
} from '@/routes/terminal/attach'
import { StopEnvironmentDialog } from '@/routes/environment/stop-environment-dialog'
import { useStore } from '@/store'
import { useCapability } from '@/store/hooks'
import {
  emitEnvTerminalSocketData,
  getEnvTerminalSocket,
  hasEnvTerminalLineSent,
  initialEnvTerminal,
  markEnvTerminalLineSent,
  registerEnvTerminalSocket,
  setEnvTerminalSocketReady,
  subscribeEnvTerminalSocket,
  unregisterEnvTerminalSocket,
} from '@/store/env-terminal'

const maxTabs = 6
const emptyReplay = new Uint8Array()

interface StructuralReplayState {
  attachmentGeneration: number
  controller: XtermController
  controllerGeneration: number
  revision: number
}

interface TerminalDockProps {
  client?: Api
  openOnMount?: boolean
  /** A line to type into the main tab after its first attach. */
  initialLine?: string
  /** Embedded intrinsic sections use the viewport cap; fixed flex layouts opt into 'parent'. */
  containment?: DockContainment
  /** The page's head: its actions, and one line with the environment's state and the hint. */
  header?: (actions: ReactNode, line: ReactNode) => ReactNode
  /** A column beside the terminal, for the page that owns it. */
  aside?: ReactNode
}

function Beside({ aside, children }: { aside: ReactNode; children: ReactNode }) {
  return aside ? <div className="flex min-h-0 flex-1">{children}{aside}</div> : children
}

export function TerminalDock({
  client = api,
  openOnMount = false,
  initialLine,
  containment = 'viewport',
  header,
  aside,
}: TerminalDockProps) {

  const rpc = client
  const stored = useStore((s) => s.envTerminal ?? initialEnvTerminal)
  const dock = containment === 'fill' ? { ...stored, collapsed: false } : stored
  const terminalDockHeight = useStore((s) => s.terminalDockHeight)
  const openForwardDialog = useStore((s) => s.openForwardDialog)
  const paletteDialog = useStore((s) => s.paletteDialog)
  const capability = useCapability()
  const openTab = useStore((s) => s.openEnvTerminalTab)
  const closeTab = useStore((s) => s.closeEnvTerminalTab)
  const selectTab = useStore((s) => s.selectEnvTerminalTab)
  const setCollapsed = useStore((s) => s.setEnvTerminalCollapsed)
  const setStatus = useStore((s) => s.setEnvTerminalStatus)
  const reset = useStore((s) => s.resetEnvTerminal)
  const setHeight = useStore((s) => s.setTerminalDockHeight)
  const sendLine = useStore((s) => s.sendLine)
  const [confirmingStop, setConfirmingStop] = useState(false)
  const [confirmingReset, setConfirmingReset] = useState(false)
  const [saving, setSaving] = useState(false)
  const [resetting, setResetting] = useState(false)
  const [savedConfirmation, setSavedConfirmation] = useState(false)
  const [resetError, setResetError] = useState<string | null>(null)
  const [statusAttempt, setStatusAttempt] = useState(0)
  const [attachedTab, setAttachedTab] = useState<string | null>(null)
  const [replaying, setReplaying] = useState(false)
  const actionsTrigger = useRef<HTMLButtonElement>(null)
  const stopTrigger = useRef<HTMLButtonElement>(null)
  const openTrigger = useRef<HTMLButtonElement>(null)
  /** Which control opened the dialog that is open, so the keyboard goes back to it. */
  const returnToActions = useRef<'stop' | 'menu' | null>(null)

  useEffect(() => {
    if (!returnToActions.current || confirmingStop || confirmingReset || paletteDialog === 'forward') return
    const from = returnToActions.current
    returnToActions.current = null
    if (paletteDialog === null) ((from === 'stop' ? stopTrigger.current : null) ?? actionsTrigger.current ?? openTrigger.current)?.focus()
  }, [confirmingStop, confirmingReset, paletteDialog])

  const activeTab = dock.activeTab
  const activeTabRef = useRef(activeTab)
  activeTabRef.current = activeTab
  const terminalRef = useRef<XtermController['terminal']>(null)
  const controllerRef = useRef<XtermController | null>(null)
  const attachmentGenerationRef = useRef(0)
  const replayRevisionRef = useRef(0)
  const structuralReplayRef = useRef<StructuralReplayState | null>(null)
  const fullReplaySettlingGenerationRef = useRef<number | null>(null)
  const gate = useRef(
    replayGate(
      (chunk, done) => terminalRef.current?.write(chunk, done),
      (nextReplaying, full = true) => {
        if (nextReplaying) {
          setReplaying(full)
          return
        }
        if (!full) {
          setReplaying(false)
          return
        }
        const replay = structuralReplayRef.current
        if (!replay) {
          if (
            fullReplaySettlingGenerationRef.current !== null &&
            attachmentGenerationRef.current === fullReplaySettlingGenerationRef.current
          ) {
            fullReplaySettlingGenerationRef.current = null
          }
          setReplaying(false)
          return
        }
        void (async () => {
          try {
            await replay.controller.finishStructuralReplay?.(replay.controllerGeneration)
          } catch {
            // A failed viewport restore must not leave the replay hidden.
          }
          if (
            structuralReplayRef.current !== replay ||
            replayRevisionRef.current !== replay.revision ||
            attachmentGenerationRef.current !== replay.attachmentGeneration
          ) return
          if (fullReplaySettlingGenerationRef.current === replay.attachmentGeneration) {
            fullReplaySettlingGenerationRef.current = null
          }
          structuralReplayRef.current = null
          setReplaying(false)
        })()
      },
    ),
  )
  // A member can have this terminal open on more than one screen; a phone
  // follows what the others made it rather than shrinking it for them.
  const phone = useMediaQuery(phoneScreen)
  const controller = useXterm({
    enabled: activeTab !== null && !dock.collapsed,
    follow: phone,
    onData: (data) => {
      if (
        !activeTab ||
        activeTabRef.current !== activeTab ||
        fullReplaySettlingGenerationRef.current !== null ||
        gate.current.muted()
      ) return
      getEnvTerminalSocket(activeTab)?.send(data)
    },
    onResize: (cols, rows) => {
      if (!activeTab || activeTabRef.current !== activeTab) return
      getEnvTerminalSocket(activeTab)?.resize(cols, rows)
    },
    onLink: (uri) => {
      if (!capability.hasLocal('forward.start')) {
        const remote = remoteOAuthInstructions('terminal', uri)
        if (remote === null) return false
        toast.info(`Run ${remote.command}, then open this link on that machine.`, {
          description: uri,
          action: { label: 'Copy link', onClick: () => void copyText(uri, null) },
        })
        return true
      }
      return openOAuthLink(
        rpc,
        'terminal',
        uri,
        (port) => toast.success(`OAuth callback ready on localhost:${port}`),
        (err) => toast.error(`OAuth callback forward failed: ${errorSentence(err)}`),
      )
    },
  })
  controllerRef.current = controller
  const terminal = controller.terminal
  terminalRef.current = terminal
  const { geometry, setGeometry } = controller
  // Keep persistent socket callbacks from reaching a disposed xterm while a
  // route remount is between hosts.
  useEffect(() => {
    terminalRef.current = terminal
    return () => {
      if (terminalRef.current === terminal) terminalRef.current = null
    }
  }, [terminal])
  const setFindOpen = controller.setFindOpen
  const focusTerminal = controller.focusTerminal
  useEffect(() => {
    setFindOpen(false)
  }, [activeTab, setFindOpen])

  useEffect(() => {
    if (!savedConfirmation) return
    const timer = window.setTimeout(() => setSavedConfirmation(false), 4000)
    return () => window.clearTimeout(timer)
  }, [savedConfirmation])

  useEffect(() => {
    let live = true
    rpc
      .terminalStatus()
      .then((status) => {
        if (!live) return
        setStatus(status)
        if (status.running && useStore.getState().envTerminal.tabs.length === 0) {
          const tabs = ['main', ...(status.tabs ?? []).filter((tab) => tab !== 'main')]
          useStore.setState((s) => ({
            envTerminal: {
              ...s.envTerminal,
              tabs,
              activeTab: 'main',
            },
          }))
        }
      })
      .catch((err) => {
        if (live) setStatus(null, message(err))
      })
    return () => {
      live = false
    }
  }, [rpc, setStatus, statusAttempt])

  // Once only: re-running on every `collapsed` change would undo the member's
  // own press of the collapse chevron on the same tick.
  const expandedOnMount = useRef(false)
  useEffect(() => {
    if (!openOnMount || expandedOnMount.current) return
    expandedOnMount.current = true
    setCollapsed(false)
  }, [openOnMount, setCollapsed])

  const selectedOnMount = useRef(false)
  useEffect(() => {
    if (!openOnMount || selectedOnMount.current) return
    selectedOnMount.current = true
    if (!dock.tabs.includes('main')) {
      openTab()
    } else if (dock.activeTab !== 'main') {
      selectTab('main')
    }
  }, [dock.activeTab, dock.tabs, openOnMount, openTab, selectTab])

  useEffect(() => {
    if (!openOnMount || !initialLine || hasEnvTerminalLineSent('main', initialLine)) return
    sendLine('main', initialLine)
    markEnvTerminalLineSent('main', initialLine)
  }, [initialLine, openOnMount, sendLine])

  useEffect(() => {
    if (!activeTab || !terminal) return

    const socketKey = activeTab
    const attachmentGeneration = ++attachmentGenerationRef.current
    let replayAccepted = false
    const isCurrent = () =>
      attachmentGenerationRef.current === attachmentGeneration &&
      activeTabRef.current === socketKey
    const cancelStructuralReplay = () => {
      const replay = structuralReplayRef.current
      if (replay?.attachmentGeneration === attachmentGeneration) {
        structuralReplayRef.current = null
        replayRevisionRef.current++
        void replay.controller.cancelStructuralReplay?.(replay.controllerGeneration)
      }
      if (fullReplaySettlingGenerationRef.current === attachmentGeneration) {
        fullReplaySettlingGenerationRef.current = null
      }
    }
    const handlers = {
      onData: (chunk: Uint8Array, kind: AttachDataKind, settled?: () => void) =>
        emitEnvTerminalSocketData(socketKey, chunk, kind, settled),
      onAttached: (_write: boolean, size: { cols: number; rows: number }, resumed = false) => {
        if (isCurrent()) {
          setEnvTerminalSocketReady(socketKey, true)
          setAttachedTab(socketKey)
          replayAccepted = true
          if (resumed) {
            cancelStructuralReplay()
          } else {
            fullReplaySettlingGenerationRef.current = attachmentGeneration
            const replayController = controllerRef.current
            const controllerGeneration = replayController?.beginStructuralReplay?.()
            const revision = ++replayRevisionRef.current
            structuralReplayRef.current =
              replayController === null || controllerGeneration === undefined
                ? null
                : {
                    attachmentGeneration,
                    controller: replayController,
                    controllerGeneration,
                    revision,
                  }
          }
          setGeometry(size.cols, size.rows, !resumed)
          const status = useStore.getState().envTerminal.status
          setStatus({ ...(status ?? { running: false, tabs: [] }), running: true }, null)
        }
      },
      onReplayAbort: (full = true) => {
        if (!isCurrent()) return
        replayAccepted = false
        if (full) cancelStructuralReplay()
        gate.current.cancel(full)
      },
      onReplayStart: (bytes: number, full = true) => {
        if (!isCurrent()) return
        if (!replayAccepted) return
        replayAccepted = false
        if (full) fullReplaySettlingGenerationRef.current = attachmentGeneration
        gate.current.start(full ? 'full' : 'delta')
        if (bytes === 0) void gate.current.write(emptyReplay, 'replay-end')
      },
      onState: (connection: ConnectionState) => {
        if (!isCurrent()) return
        if (connection !== 'live') {
          setEnvTerminalSocketReady(socketKey, false)
          setAttachedTab(null)
        }
      },
      onRefused: (detail: string) => {
        if (!isCurrent()) return
        setAttachedTab(null)
        setStatus(useStore.getState().envTerminal.status, detail)
      },
      onWriteDenied: () => {
        if (!isCurrent()) return
        setAttachedTab(null)
        setStatus(useStore.getState().envTerminal.status, 'Terminal input was denied')
      },
      onExit: () => {
        if (isCurrent()) {
          setEnvTerminalSocketReady(socketKey, false)
          setAttachedTab(null)
          if (socketKey === 'main') {
            const status = useStore.getState().envTerminal.status
            reset()
            setStatus({ ...status, running: false, tabs: [] })
          }
        }
        if (socketKey !== 'main') closeTab(socketKey)
      },
      geometry: () => isCurrent() ? geometry() : standardGeometry,
      wantsWrite: () => true,
      follows: () => phone,
      onGeometry: (cols: number, rows: number) => {
        if (isCurrent()) setGeometry(cols, rows)
      },
    }
    const existing = getEnvTerminalSocket(socketKey)
    let attachment: Attachment
    if (existing) {
      attachment = existing
      attachment.rebind(handlers)
    } else {
      attachment = connectAttach(() => rpc.terminalSocket(socketKey), handlers)
      registerEnvTerminalSocket(socketKey, attachment)
    }

    setEnvTerminalSocketReady(socketKey, false)
    setAttachedTab(null)
    const unsubscribe = subscribeEnvTerminalSocket(socketKey, gate.current.write)
    return () => {
      unsubscribe()
      cancelStructuralReplay()
      if (attachmentGenerationRef.current === attachmentGeneration) {
        attachmentGenerationRef.current++
        gate.current.cancel(true)
      }
      if (activeTabRef.current !== socketKey) unregisterEnvTerminalSocket(socketKey)
    }
  }, [activeTab, closeTab, geometry, phone, reset, rpc, setGeometry, setStatus, terminal])

  const save = async () => {
    if (saving) return
    setSaving(true)
    try {
      const result = await rpc.envSave()
      const status = useStore.getState().envTerminal.status
      setStatus({ ...(status ?? { running: true, tabs: [] }), saved_image: result.image })
      setSavedConfirmation(true)
    } catch (err) {
      setStatus(useStore.getState().envTerminal.status, message(err))
    } finally {
      setSaving(false)
    }
  }

  const resetEnvironment = async () => {
    if (resetting) return
    setResetting(true)
    setResetError(null)
    try {
      await rpc.envReset()
      setConfirmingReset(false)
      reset()
      setStatus({ running: false, tabs: [], saved_image: '' })
    } catch (err) {
      setResetError(message(err))
    } finally {
      setResetting(false)
    }
  }

  const tabs = dock.tabs.map((tab) => ({ id: tab, label: tab, permanent: tab === 'main' }))
  const empty = dock.tabs.length === 0 && dock.status?.running !== true
  const loading = dock.status === null && dock.statusError === null
  // A loading word waits as a skeleton does, so a quick first read shows no word at all.
  const checking = useDelayed(loading)
  const open = () => {
    setCollapsed(false)
    const opened = openTab()
    if (opened) focusTerminal()
  }

  const actions = (
    (!empty || !!dock.status?.saved_image) && (
      <div className="flex max-w-full items-center justify-end gap-1.5">
        {savedConfirmation && (
          <span role="status" className="flex min-w-0 items-center gap-1.5 text-ui-sm text-muted">
            <CircleCheck aria-hidden className="size-3.5 shrink-0 text-state-done" />
            <span className="truncate">Saved - new sessions use this environment</span>
          </span>
        )}
        {!empty && (
          <Button
            ref={stopTrigger}
            type="button"
            size="sm"
            variant="secondary"
            hint={saving ? 'Stop waits for the save to finish' : undefined}
            fold="max-md:sr-only"
            aria-disabled={saving || undefined}
            onClick={() => {
              if (saving) return
              returnToActions.current = 'stop'
              setConfirmingStop(true)
            }}
          >
            <Square aria-hidden />
            Stop…
          </Button>
        )}
        {dock.status?.running && (
          <Button
            type="button"
            size="sm"
            variant="primary"
            busy={saving}
            onClick={() => void save()}
          >
            <Save aria-hidden />
            Save environment
          </Button>
        )}
        {((dock.status?.running && capability.hasLocal('forward.start')) || dock.status?.saved_image) && (
          <Menu>
            <MenuTrigger asChild>
              <Button ref={actionsTrigger} type="button" size="icon" variant="ghost" label="Environment actions">
                <Ellipsis />
              </Button>
            </MenuTrigger>
            <MenuContent align="end" onCloseAutoFocus={(event) => {
              if (returnToActions.current) event.preventDefault()
            }}>
              {dock.status?.running && capability.hasLocal('forward.start') && (
                <MenuItem icon={<Cable />} onSelect={() => {
                  returnToActions.current = 'menu'
                  openForwardDialog('terminal')
                }}>
                  Forward port
                </MenuItem>
              )}
              {dock.status?.saved_image && (
                <MenuItem
                  icon={<RotateCcw />}
                  tone="danger"
                  onSelect={() => {
                    returnToActions.current = 'menu'
                    setResetError(null)
                    setConfirmingReset(true)
                  }}
                  disabled={resetting}
                >
                  Reset to standard…
                </MenuItem>
              )}
            </MenuContent>
          </Menu>
        )}
      </div>
    )
  )
  const hint = dock.status?.running && !dock.status.saved_image ? 'Installs here reach agents after you save.' : undefined
  const badge = dock.status?.running ? <StateBadge tone="working" still>Running</StateBadge>
    : dock.status?.saved_image ? <StateBadge tone="neutral" mark="pause">Stopped</StateBadge> : null
  const started = dock.status?.running && dock.status.started_at && <span className="min-w-0 truncate">started <RelativeTime at={dock.status.started_at} /></span>
  // The hint gives way first, then the age; each ends in an ellipsis and the badge keeps its size.
  const line = dock.status && (
    <span className="flex min-w-0 items-center gap-2">
      {badge}
      {started}
      {hint && <span className="min-w-0 shrink-[4] truncate">{hint}</span>}
    </span>
  )
  // A page with no head of its own (the phone's) shows the state in the row under the tabs.
  const stateInRow = containment === 'fill' && !header

  return (
    <>
      {header?.(actions, line)}
      <Beside aside={aside}>
      <Dock
        tabs={tabs}
        activeTab={activeTab ?? ''}
        onSelectTab={(tab) => {
          setCollapsed(false)
          selectTab(tab)
          focusTerminal()
        }}
        onAddTab={empty ? undefined : open}
        maxTabs={maxTabs}
        onCloseTab={closeTab}
        height={terminalDockHeight}
        onHeightChange={setHeight}
        collapsed={dock.collapsed}
        containment={containment}
        onToggleCollapse={() => {
          const expanding = dock.collapsed
          setCollapsed(!dock.collapsed)
          if (expanding && activeTab !== null) focusTerminal()
        }}
        actions={header ? undefined : actions}
      >
        <div className="flex h-full min-h-0 flex-col overflow-hidden">
          {!header && (hint || (stateInRow && badge)) && (
            <div className="flex shrink-0 flex-col gap-0.5 border-b border-seam bg-chrome px-3 py-1 text-ui-sm text-muted">
              {stateInRow && badge && <p className="flex min-w-0 items-center gap-2">{badge}{started}</p>}
              {hint && <p>{hint}</p>}
            </div>
          )}
          <div className="min-h-0 flex-1 overflow-hidden">
            {loading ? (
              <div role="status" className="flex h-full items-center justify-center gap-2 bg-canvas p-3 text-ui text-muted">
                {checking && <><Spinner />Checking environment…</>}
              </div>
            ) : dock.statusError ? (
              <div className="h-full min-h-0 min-w-0 overflow-y-auto whitespace-pre-wrap bg-canvas p-3">
                <FailureCallout
                  error={dock.statusError}
                  onRetry={empty ? () => {
                    setStatus(null)
                    setStatusAttempt((attempt) => attempt + 1)
                  } : undefined}
                />
              </div>
            ) : empty && containment === 'fill' ? (
              <div className="h-full overflow-y-auto">
                <EmptyState
                  icon={<SquareTerminal />}
                  title="Your environment starts on first open"
                  action={<Button ref={openTrigger} type="button" size="sm" onClick={open}>Open</Button>}
                >
                  Your own long-lived sandbox with your home directory, for installing tools and signing in to agents. Save it and new sessions start from it.
                </EmptyState>
              </div>
            ) : empty ? (
              <div className="h-full space-y-2 bg-canvas p-3 text-ui">
                <p>Your environment starts on first open</p>
                <Button ref={openTrigger} type="button" size="sm" onClick={open}>
                  Open
                </Button>
              </div>
            ) : activeTab === null ? (
              <div className="h-full bg-canvas p-3">
                <Button ref={openTrigger} type="button" size="sm" onClick={open}>
                  Open
                </Button>
              </div>
            ) : (
              <TerminalPane
                controller={controller}
                writable={!replaying}
                className="overflow-auto"
                replaying={replaying}
                imageTargetKey={activeTab ?? undefined}
                imageUploadEnabled={attachedTab === activeTab && activeTab !== null}
              >
                {attachedTab !== activeTab && (
                  // Only a terminal the dock has not seen running is starting a
                  // container; anything else is reattaching to one that is up.
                  <TerminalSpinner
                    label={
                      dock.status?.running
                        ? 'Connecting to your environment'
                        : 'Starting your environment'
                    }
                  />
                )}
              </TerminalPane>
            )}
          </div>
        </div>
      </Dock>
      </Beside>
      {confirmingStop && (
        <StopEnvironmentDialog client={rpc} onClose={() => setConfirmingStop(false)} />
      )}
      {confirmingReset && (
        <AlertDialog
          open
          onOpenChange={(open) => {
            if (!resetting) setConfirmingReset(open)
          }}
        >
          <AlertDialogContent>
            <AlertDialogHeader>
              <AlertDialogTitle>Reset to the standard image?</AlertDialogTitle>
              <AlertDialogDescription>
                Your saved image {dock.status?.saved_image} is deleted
                {dock.status?.running && ' and the environment stops'}.
                Your home files remain, and the next open starts from the
                standard image.
              </AlertDialogDescription>
            </AlertDialogHeader>
            {resetError && (
              <p role="alert" className="text-ui text-state-failed">
                {resetError}
              </p>
            )}
            <AlertDialogFooter>
              <AlertDialogCancel disabled={resetting}>Cancel</AlertDialogCancel>
              <AlertDialogAction
                variant="danger"
                onClick={(event) => {
                  event.preventDefault()
                  void resetEnvironment()
                }}
                disabled={resetting}
              >
                {resetting ? 'Resetting…' : 'Reset to standard'}
              </AlertDialogAction>
            </AlertDialogFooter>
          </AlertDialogContent>
        </AlertDialog>
      )}
    </>
  )
}
