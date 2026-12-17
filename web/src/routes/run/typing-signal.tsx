import { useLayoutEffect, useMemo, useRef } from 'react'
import { create } from 'zustand'
import { api, type TypingSignalParams } from '@/lib/api'
import { allowed } from '@/lib/permissions'
import { useComposerDraft } from '@/routes/run/composer-state'
import { sideQuestionOf } from '@/routes/run/side-questions'
import { useStore } from '@/store'
import { useCapability, useSelf } from '@/store/hooks'
import { runWatchers } from '@/store/presence'
import { typingActiveMs, typingTtlMs } from '@/store/typing'

// Chat and a docked field can share a draft. Count the fields themselves, not
// the views that might show one: e.g. a pending request replaces the field.
const useFields = create<Record<string, number>>(() => ({}))

function useAudience(runID: string) {
  const run = useStore((s) => s.runs[runID])
  const self = useSelf(run?.workspace_id)
  const workspace = useStore((s) => run && s.workspaces[run.workspace_id])
  const cap = useCapability()
  const previews = useStore((s) => s.info?.features?.includes('draft-previews') === true)
  const live = useStore((s) => s.connection === 'live' && s.hydrated && !s.unreachable)
  const presence = useStore((s) => s.presence)
  const watchers = useMemo(() => runWatchers(presence, runID).filter((id) => id !== self.id), [presence, runID, self.id])
  const enabled = live && !!self.id && !!self.role && !!run && !!workspace && watchers.length > 0 && cap.hasMethod('presence.typing') &&
    allowed('steer', self, { owner: run.member_id, protected: run.protected, steerOthers: workspace.steer_others })
  return { enabled, previews, watchers }
}

export function useSharingDrafts(runID: string): boolean {
  const { enabled, previews } = useAudience(runID)
  useLayoutEffect(() => {
    useFields.setState((fields) => ({ [runID]: (fields[runID] ?? 0) + 1 }))
    return () => {
      const fields = { ...useFields.getState() }
      if (fields[runID] === 1) delete fields[runID]
      else fields[runID] = fields[runID]! - 1
      useFields.setState(fields, true)
    }
  }, [runID])
  return enabled && previews
}

const maxBytes = 64 * 1024
function publicDraft(body: string) {
  if (!body.trim() || '/btw'.startsWith(body.trimStart()) || sideQuestionOf(body) !== null) return ''
  if (body.length > maxBytes || (body.length > maxBytes / 3 && new TextEncoder().encode(body).length > maxBytes)) return ''
  return body
}

// A run can reopen before its last request settles. Keep only the newest
// unsent state and never let a late preview overtake a stop (or vice versa).
interface Channel {
  busy: boolean
  live: boolean
  nextAt: number
  pending?: TypingSignalParams
  activeUntil?: number
  timer?: number
}
const channels = new Map<string, Channel>()

function publish(runID: string, signal: TypingSignalParams) {
  let channel = channels.get(runID)
  if (!channel) {
    if (signal.stopped) return
    channel = { busy: false, live: false, nextAt: 0 }
    channels.set(runID, channel)
  }
  if (signal.idle && channel.pending?.text === signal.text) return
  if (!signal.text && !signal.stopped && Date.now() < channel.nextAt) return
  window.clearTimeout(channel.timer)
  channel.activeUntil = signal.text && !signal.idle ? Date.now() + typingActiveMs : undefined
  channel.pending = signal
  flush(runID, channel)
}

function flush(runID: string, channel: Channel) {
  if (channel.busy) return
  const signal = channel.pending
  if (!signal || (signal.stopped && !channel.live)) {
    if (!channel.live) channels.delete(runID)
    return
  }
  const now = Date.now()
  if (!signal.stopped && now < channel.nextAt) {
    channel.timer = window.setTimeout(() => flush(runID, channel), channel.nextAt - now)
    return
  }
  if (channel.activeUntil !== undefined && now >= channel.activeUntil) signal.idle = true
  channel.pending = undefined
  channel.live = !signal.stopped
  channel.nextAt = signal.stopped ? 0 : now + (signal.text ? 200 : 3_000)
  channel.busy = true
  const done = () => {
    channel.busy = false
    flush(runID, channel)
  }
  // Presence is best effort. A missed update is superseded by the next edit or renewal.
  void api.presenceTyping(runID, signal).then(done, done)
}

export function TypingSignal({ runID }: { runID: string }) {
  const { enabled, previews, watchers } = useAudience(runID)
  const mounted = useFields((fields) => !!fields[runID])
  const { body, busy, busyPrompt } = useComposerDraft(runID)
  const sending = !!busy && busyPrompt !== false
  const sharing = mounted && enabled && !sending
  const text = useMemo(() => sharing ? publicDraft(body) : '', [body, sharing])
  const previous = useRef({ body, sharing: false, previews, watchers })

  useLayoutEffect(() => {
    const prior = previous.current
    previous.current = { body, sharing, previews, watchers }
    const edited = prior.sharing && body !== prior.body
    if (!text || (!previews && prior.previews)) publish(runID, { stopped: true })
    if (!text) return
    if (!previews) {
      if (edited) publish(runID, {})
      return
    }
    if (edited) publish(runID, { text })
    else if (!prior.sharing || !prior.previews || watchers.some((id) => !prior.watchers.includes(id))) publish(runID, { text, idle: true })
  }, [body, previews, runID, sharing, text, watchers])

  useLayoutEffect(() => {
    if (!previews || !text) return
    const timer = window.setInterval(() => publish(runID, { text, idle: true }), typingTtlMs / 3)
    return () => window.clearInterval(timer)
  }, [previews, runID, text])

  useLayoutEffect(() => () => {
    publish(runID, { stopped: true })
    useStore.getState().clearTyping(runID)
  }, [runID])
  return null
}
