import { type ReactNode, useEffect, useRef, useState } from 'react'
import { Button } from '@/components/ui/button'
import { Callout } from '@/components/ui/callout'
import { previewMemory } from '@/lib/api-peer-preview'
import {
  listSuggestionsMethod, peerSuggestions, resolvePeerSuggestion, resolveSuggestionMethod,
  type ShareSuggestion, type SuggestionAction,
} from '@/lib/api-peer-suggest'
import { capability } from '@/lib/capability'
import { errorSentence } from '@/lib/format'
import { memoryDate } from '@/routes/settings/memory-caption'
import { type RootState, useStore } from '@/store'

type Workspace = { workspaceID: string; workspaceName: string }
type Props = Workspace & { onShared?: () => void }

function scope(s: RootState, { workspaceID, workspaceName }: Workspace, decision = false) {
  const ws = s.workspaces[workspaceID]
  const status = s.assistantStatus
  if (!s.hydrated || s.staleSince !== null || s.connection !== 'live' || s.unreachable || s.streamDead ||
    !s.identityKey || !s.info?.member.id || s.info.member.pending ||
    !s.info.features?.includes('assistant-memory') || !s.info.features.includes('assistant-team') ||
    !status || s.assistantStatusError || status.temporary || status.preferences_enabled === false || status.use_assistant === false ||
    !workspaceID || !workspaceName || ws?.name !== workspaceName || (ws.role !== 'admin' && ws.role !== 'collaborator')) return null
  const caps = capability(s.capabilities)
  if (decision) {
    if (!caps.hasMethod('assistant.memory.share')) return null
  } else if (!s.info.features.includes('assistant-memory-peer-suggestion') ||
    !caps.hasMethod(listSuggestionsMethod) || !caps.hasMethod(resolveSuggestionMethod)) return null
  return JSON.stringify([s.identityKey, s.identityEpoch, s.info.member.id, workspaceID])
}

/** Device features identify the caller. A matching result confirms participation in this workspace. */
export function PeerMemoryAction({ decision, children, ...workspace }: Workspace & {
  decision?: { id: string; version: number }
  children: ReactNode
}) {
  const owner = useStore((s) => scope(s, workspace, !!decision))
  const [confirmed, setConfirmed] = useState<string | null>(null)
  const { workspaceID } = workspace
  const id = decision?.id
  const version = decision?.version
  useEffect(() => {
    setConfirmed(null)
    if (!owner) return
    const controller = new AbortController()
    const timer = setTimeout(() => controller.abort(), 5000)
    const check = id !== undefined && version !== undefined
      ? previewMemory(workspaceID, id, version, controller.signal).then(({ quote }) => quote?.id === id && quote.version === version)
      : peerSuggestions(workspaceID, controller.signal).then(({ suggestions }) =>
        suggestions.length > 0 && suggestions.every((item) => item.workspace_id === workspaceID))
    check.catch(() => false).then((eligible) => {
      if (eligible && !controller.signal.aborted) setConfirmed(owner)
    }).finally(() => clearTimeout(timer))
    return () => {
      controller.abort()
      clearTimeout(timer)
    }
  }, [owner, workspaceID, id, version])
  return owner && owner === confirmed ? children : null
}

export function PeerSuggestion(props: Props) {
  const owner = useStore((s) => scope(s, props))
  return owner && <Review key={owner} owner={owner} {...props} />
}

function Review({ owner, ...props }: Props & { owner: string }) {
  const [items, setItems] = useState<ShareSuggestion[]>([])
  const [busy, setBusy] = useState<ShareSuggestion | 'list' | null>(null)
  const [status, setStatus] = useState('')
  const [error, setError] = useState('')
  const pending = useRef<AbortController | null>(null)
  useEffect(() => () => pending.current?.abort(), [])

  async function request(choice?: { item: ShareSuggestion; action: SuggestionAction }) {
    if (pending.current || scope(useStore.getState(), props) !== owner) return
    const controller = new AbortController()
    pending.current = controller
    setBusy(choice?.item ?? 'list')
    setError('')
    setStatus(choice ? '' : 'Checking for up to 5 seconds…')
    const fail = (message: string) => {
      setItems([])
      setStatus('')
      setError(message)
    }
    const timer = setTimeout(() => {
      if (controller.signal.aborted) return
      controller.abort()
      pending.current = null
      setBusy(null)
      fail('Unavailable')
    }, 5000)
    try {
      if (choice) {
        await resolvePeerSuggestion(choice.item, choice.action, controller.signal)
        if (controller.signal.aborted) return
        setItems((current) => current.filter((item) => item !== choice.item))
        setStatus(choice.action === 'share' ? 'Shared' : 'Dismissed')
        if (choice.action === 'share') props.onShared?.()
      } else {
        const { suggestions } = await peerSuggestions(props.workspaceID, controller.signal)
        if (controller.signal.aborted) return
        if (suggestions.some((item) => item.workspace_id !== props.workspaceID)) return fail('Unavailable')
        setItems(suggestions)
        setStatus(suggestions.length ? '' : 'No share suggestions.')
      }
    } catch (err) {
      if (!controller.signal.aborted) fail(errorSentence(err))
    } finally {
      clearTimeout(timer)
      if (pending.current === controller) {
        pending.current = null
        setBusy(null)
      }
    }
  }

  return (
    <div className="flex min-w-0 flex-col gap-2 text-ui text-text">
      {items.length === 0 && <Button type="button" variant="secondary" className="self-start" disabled={busy !== null} onClick={() => void request()}>Review share suggestions</Button>}
      {items.map((item) => {
        const { topic, quote } = item
        return (
          <div key={quote.id} className="flex min-w-0 flex-col gap-2 [overflow-wrap:anywhere]">
            <p>A teammate’s Assistant asked about <bdi>{topic}</bdi>. Share this note with teammates’ Assistants in <bdi>{props.workspaceName}</bdi> for future requests?</p>
            <blockquote dir="auto" className="whitespace-pre-wrap border-l-2 border-seam pl-3">{quote.body}</blockquote>
            <p className="text-ui-sm text-muted">{memoryDate(quote.updated_at)} · {quote.source_kind} · {quote.written_by} · {quote.id}@{quote.version}</p>
            <div className="flex flex-wrap gap-2">
              <Button type="button" variant="secondary" disabled={busy !== null} onClick={() => void request({ item, action: 'share' })}>Share it</Button>
              <Button type="button" variant="ghost" disabled={busy !== null} onClick={() => void request({ item, action: 'dismiss' })}>Not this one</Button>
            </div>
            {busy === item && <p role="status" className="text-ui-sm text-muted">Saving for up to 5 seconds…</p>}
          </div>
        )
      })}
      {status && <p role="status" className="text-ui-sm text-muted">{status}</p>}
      {error && <Callout tone="failed" role="alert">{error}</Callout>}
    </div>
  )
}
