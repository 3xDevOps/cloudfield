import { useCallback, useEffect, useMemo, useRef, useState } from 'react'
import type { Terminal } from '@xterm/xterm'
import { toast } from 'sonner'
import type { TerminalReadSurface } from '@/components/terminal-pane'
import { useXterm } from '@/components/xterm-host'
import { api } from '@/lib/api'
import { copyText } from '@/lib/clipboard'
import { errorSentence } from '@/lib/format'
import { phoneScreen, useDelayed, useMediaQuery } from '@/lib/hooks'
import { openOAuthLink, remoteOAuthInstructions } from '@/lib/oauth-forward'
import type { RunStatus } from '@/lib/types'
import { openRunLink } from '@/routes/browser/open'
import { findRunFiles } from '@/routes/files/open'
import type { ControlMetadata, TakeoverAction } from '@/routes/terminal/attach'
import { getHistoryCache } from '@/routes/terminal/history-cache'
import { useRunTerminalSession } from '@/routes/terminal/session'
import { useTakeover } from '@/routes/terminal/use-takeover'
import { useStore } from '@/store'
import { useCapability, useSelf } from '@/store/hooks'
import { useKept } from '@/store/kept'
import { allowSessionAutoWrite, requestSessionControl, requestSessionTakeover, sessionStreamOpen, subscribeSession } from '@/store/session-stream'
import type { RunRecord } from '@/store/runs'

/**
 * Statuses a run never leaves. Mirrors `replayableStatus` in
 * internal/sshd/attach.go: past these a run is permanently sessionless, so
 * its refusal is the answer and no retry could help.
 */
export const endedStatuses: readonly RunStatus[] = ['completed', 'merged', 'abandoned', 'failed', 'interrupted']

const startingStatuses: readonly RunStatus[] = ['queued', 'provisioning']

export function useAgentTerminal(run: RunRecord, surfaceShown: boolean) {
  const runID = run.id
  const workspaceID = run.workspace_id
  const steerOthers = useStore((s) => s.workspaces[workspaceID]?.steer_others)
  const capability = useCapability()
  const self = useSelf(workspaceID)
  const identityKey = useStore((s) => s.identityKey)
  const terminalCacheEpoch = useStore((s) => s.terminalCacheEpoch)
  const roomStatus = useStore((s) => s.roomStatus[runID])
  const phone = useMediaQuery(phoneScreen)
  const hasAgentTerminal = run.mode !== 'acp'
  const starting = startingStatuses.includes(run.status)
  const historyCache = useMemo(() => getHistoryCache({
    identityKey,
    epoch: terminalCacheEpoch,
    runID,
    createdAt: run.created_at,
  }), [identityKey, terminalCacheEpoch, runID, run.created_at])
  const beforeDispose = useRef<((terminal: Terminal) => void) | null>(null)
  const historyTools = useRef<TerminalReadSurface | null>(null)
  const [readingHistory, setReadingHistory] = useState(true)

  const steerable = run.status === 'running' || run.status === 'needs-attention'
  const automaticWrite = surfaceShown && !phone && steerable && run.member_id === self.id
  const authorityKey = [
    self.id,
    self.role,
    run.member_id,
    run.protected ? 'protected' : 'open',
    workspaceID,
    steerOthers === undefined ? '' : String(steerOthers),
  ].join('\u0000')

  // The session is created after xterm, so input and geometry go through refs.
  const sendRef = useRef<(data: string) => void>(() => {})
  const resizeRef = useRef<(cols: number, rows: number) => void>(() => {})
  const controller = useXterm({
    enabled: hasAgentTerminal,
    follow: phone,
    scrollback: 5000,
    onData: (data) => sendRef.current(data),
    onBeforeDispose: (terminal) => beforeDispose.current?.(terminal),
    onResize: (cols, rows) => resizeRef.current(cols, rows),
    findLinks: (line) => findRunFiles(runID, line),
    onLink: (uri) => {
      if (!capability.hasLocal('forward.start')) {
        const remote = remoteOAuthInstructions(`run:${runID}`, uri)
        if (remote === null) return openRunLink(runID, uri)
        toast.info(`Run ${remote.command}, then open this link on that machine.`, {
          description: uri,
          action: { label: 'Copy link', onClick: () => void copyText(uri, null) },
        })
        return true
      }
      return openOAuthLink(
        api,
        `run:${runID}`,
        uri,
        (port) => toast.success(`OAuth callback ready on localhost:${port}`),
        (err) => toast.error(`OAuth callback forward failed: ${errorSentence(err)}`),
      ) || openRunLink(runID, uri)
    },
  })
  const session = useRunTerminalSession({
    runID,
    run,
    terminal: controller.terminal,
    geometry: controller.geometry,
    setGeometry: controller.setGeometry,
    phone,
    identityKey,
    terminalCacheEpoch,
    automaticWrite,
    authorityKey,
    beginStructuralReplay: controller.beginStructuralReplay,
    cancelStructuralReplay: controller.cancelStructuralReplay,
    finishStructuralReplay: controller.finishStructuralReplay,
  })
  sendRef.current = session.send
  resizeRef.current = session.resize

  const acp = run.acp === true
  const streamed = acp && !run.switching
  const autoWrite = useRef(automaticWrite)
  autoWrite.current = automaticWrite
  // Switching agents keeps the run and its history, but the new agent has its own ACP snapshot.
  useEffect(() => {
    if (!streamed) return
    const unsubscribe = subscribeSession(useStore, runID, autoWrite.current)
    useStore.getState().touchAcpSession(runID, sessionStreamOpen)
    return unsubscribe
  }, [streamed, runID, run.harness])
  useEffect(() => {
    if (streamed && automaticWrite) allowSessionAutoWrite(runID)
  }, [streamed, automaticWrite, runID])
  const acpStream = useStore((s) => s.acpSessions[runID]?.stream)
  const acpControl = useStore((s) => s.acpSessions[runID]?.control)
  const acpControlError = useStore((s) => s.acpSessions[runID]?.controlError)
  const acpTakeover = useStore((s) => s.acpSessions[runID]?.takeover)
  const acpTakeoverError = useStore((s) => s.acpSessions[runID]?.takeoverError)

  // A session opened again shows the control its stream last held while the stream reopens and asks again, for up to
  // reopenGraceMs, so its buttons and Details do not dim and come back. The reopened stream first reports no control,
  // then the grant, so only the grant or the end of the grace ends it. A stream that will not ask on its own keeps nothing.
  const [lastControl, setLastControl] = useKept<ControlMetadata | undefined>(`control:${runID}`, undefined)
  const [settled, setSettled] = useState<string>()
  // The run.controller event names a new holder at once; presence is polled every 10 seconds.
  const leaseHolder = run.controller_member_id !== undefined ? run.controller_member_id || undefined : roomStatus?.controller?.member_id
  const reopening = acp && automaticWrite && settled !== runID && lastControl?.has_control === true && !acpControl?.has_control && acpStream !== 'reconnecting' && acpStream !== 'offline' && (!leaseHolder || leaseHolder === self.id)
  const waited = useDelayed(reopening, reopenGraceMs)
  const kept = reopening && !waited ? lastControl : undefined
  useEffect(() => {
    if (acpControl?.has_control || waited) setSettled(runID)
  }, [acpControl, waited, runID])
  useEffect(() => {
    if (acp && acpStream === 'live' && acpControl && !kept) setLastControl(acpControl)
  }, [acp, acpStream, acpControl, kept, setLastControl])

  const { state, replaying } = session
  const live = acp ? acpStream === 'live' || kept !== undefined : state.connection === 'live'
  const controlMetadata = acp ? kept ?? acpControl : session.controlMetadata
  const roomControl = live && steerable && !state.steerDenied ? controlMetadata : undefined
  const localControl = live && (acp || state.write) && controlMetadata?.has_control === true && steerable && !state.steerDenied
  const reserved = roomStatus?.controller?.member_id === leaseHolder && roomStatus?.controller?.connected === false
  const requestAcpTakeover = useCallback((action: TakeoverAction, id: string, generation?: number) => {
    if (action === 'start') useStore.getState().acpTakeover(runID, useStore.getState().acpSessions[runID]?.takeover)
    return requestSessionTakeover(runID, action, id, generation)
  }, [runID])
  const takeover = useTakeover({
    state: acp ? acpTakeover : session.takeover,
    error: acp ? acpTakeoverError : session.takeoverError,
    control: controlMetadata,
    enabled: live && steerable && !state.steerDenied,
    occupied: Boolean(leaseHolder),
    request: acp ? requestAcpTakeover : session.requestTakeover,
  })
  const control = useMemo(() => acp ? {
    ...session,
    takeoverError: acpTakeoverError,
    takeControl: () => {
      const current = useStore.getState().acpSessions[runID]
      if (current?.controlError) useStore.getState().acpControl(runID, current.control)
      requestSessionControl(runID, true)
    },
    releaseControl: () => void requestSessionControl(runID, false),
  } : session, [acp, session, acpTakeoverError, runID])

  return {
    hasAgentTerminal,
    controller,
    session: control,
    takeover,
    starting,
    steerable,
    historyCache,
    beforeDispose,
    historyTools,
    readingHistory,
    setReadingHistory,
    roomControl,
    controlSessionID: controlMetadata?.control_session_id,
    leaseHolder,
    takeForDecision: !leaseHolder ? control.takeControl
      : leaseHolder === self.id && takeover.interaction.canStart && !reserved
        ? takeover.interaction.begin : undefined,
    localControl,
    /** The stream reopens and its last control stands in, so the session keeps its look. */
    reopening: kept !== undefined,
    liveWritable: localControl && !replaying && !readingHistory,
    controlUnavailable: !live || state.steerDenied || !steerable,
    controlError: acp ? acpControlError : state.message,
  }
}

export type AgentTerminal = ReturnType<typeof useAgentTerminal>

/** How long a session opened again keeps its last look while its stream reopens: a blip, as the reconnect pill waits. */
export const reopenGraceMs = 600

export const implicitControlWindowMs = 10_000

export function useImplicitControl(run: RunRecord, agent: AgentTerminal) {
  const self = useSelf()
  const holder = useStore((s) =>
    run.controller_member_id !== undefined ? run.controller_member_id || undefined : s.roomStatus[run.id]?.controller?.member_id)
  const free = !agent.localControl && holder === undefined && agent.steerable && !agent.controlUnavailable
  const implicit = free && run.member_id === self.id
  const [claiming, setClaiming] = useState(false)
  // In order, each awaited: an option change marks the draft busy, so a send queued behind it would otherwise be skipped.
  const queued = useRef<{ act: () => unknown; lost?: () => void }[]>([])
  const timer = useRef<ReturnType<typeof setTimeout>>(undefined)
  const finish = useCallback((granted: boolean) => {
    clearTimeout(timer.current)
    timer.current = undefined
    setClaiming(false)
    const acts = queued.current
    queued.current = []
    if (granted) void acts.reduce<Promise<unknown>>((done, { act }) => done.then(act, act), Promise.resolve())
    else for (const { lost } of acts) lost?.()
  }, [])
  useEffect(() => {
    if (!claiming) return
    // run.controller can name us before the grant, but only the grant identifies this tab.
    if (agent.localControl) finish(true)
    else if (agent.controlUnavailable || agent.controlError || (holder && holder !== self.id)) finish(false)
  }, [claiming, agent.localControl, agent.controlUnavailable, agent.controlError, holder, self.id, finish])
  useEffect(() => () => {
    if (timer.current !== undefined) finish(false)
  }, [finish])
  const claim = () => {
    if (timer.current !== undefined) return
    setClaiming(true)
    timer.current = setTimeout(() => finish(false), implicitControlWindowMs)
    agent.session.takeControl()
  }
  /** Runs `act` once this tab holds control, taking free control first; `lost` hears that it never will. A queued act that returns a promise holds the next until it settles. */
  const withControl = (act: () => unknown, lost?: () => void) => {
    if (agent.localControl) return act()
    if (!implicit && timer.current === undefined) return lost?.()
    queued.current.push({ act, lost })
    claim()
  }
  const canAct = agent.localControl || implicit
  // A lease-less post by the holder (even during reconnect), or the owner when free, sends immediately.
  const waits = !agent.localControl && (holder ?? run.member_id) !== self.id
  return { canAct, claiming, claimIfFree: free && self.id ? claim : undefined, waits, withControl }
}
