// Mirrors protocol.LiveSessionLimit, the data of a refusal at the live session limit.

import { useEffect, useState } from 'react'
import { Button } from '@/components/ui/button'
import { api, ApiError } from '@/lib/api'
import { errorSentence } from '@/lib/format'
import { releaseFeature } from '@/lib/types'
import { useStore } from '@/store'

interface HoldingSession {
  run_id: string
  title: string
}

export function holdingSandboxes(err: unknown): HoldingSession[] | null {
  const data = err instanceof ApiError ? (err.data as { holding?: unknown } | undefined) : undefined
  if (!Array.isArray(data?.holding)) return null
  const sessions = data.holding.filter((entry): entry is HoldingSession => typeof entry?.run_id === 'string' && typeof entry.title === 'string')
  return sessions.length ? sessions : null
}

/**
 * The member's sessions that count toward the limit, least recently used first, each with Free sandbox but a Background
 * one, whose sandbox goes only at its end. `onFreed` is told once a row is freed.
 */
export function HoldingSandboxes({ sessions, onFreed }: { sessions: HoldingSession[]; onFreed: (freed: true) => void }) {
  return (
    <div className="mt-2 flex min-w-0 flex-col gap-1">
      <p className="text-ui-sm text-muted">
        These sessions hold a sandbox, least recently used first. Free sandbox commits a session’s work to its branch and
        keeps the session open; its running processes, installed packages and files git ignores go.
      </p>
      <ul aria-label="Sessions that hold a sandbox" className="-m-1 flex max-h-[20dvh] min-w-0 flex-col gap-1 overflow-y-auto p-1">
        {sessions.map((session) => <HoldingRow key={session.run_id} session={session} onFreed={onFreed} />)}
      </ul>
    </div>
  )
}

function HoldingRow({ session, onFreed }: { session: HoldingSession; onFreed: (freed: true) => void }) {
  const [phase, setPhase] = useState<'asked' | 'answered'>()
  const [error, setError] = useState<string>()
  // run.release answers once the release is done or after a while; the session's record says which.
  const releasing = useStore((s) => s.runs[session.run_id]?.sandbox?.state === 'releasing')
  const background = useStore((s) => s.runs[session.run_id]?.mode === 'headless')
  const serves = useStore((s) => s.info?.features?.includes(releaseFeature) === true)
  const freed = phase === 'answered' && !releasing
  useEffect(() => {
    if (freed) onFreed(true)
  }, [freed, onFreed])
  const free = async () => {
    setPhase('asked')
    setError(undefined)
    try {
      await api.runRelease(session.run_id)
      setPhase('answered')
    } catch (err) {
      setError(errorSentence(err))
      setPhase(undefined)
    }
  }
  const title = session.title || session.run_id
  return (
    <li className="flex min-w-0 flex-wrap items-center gap-x-2 gap-y-1">
      <span className="min-w-0 flex-1 truncate text-text" title={title}>{title}</span>
      {freed
        ? <span className="text-ui-sm text-muted">Freed</span>
        : background
          ? <span className="text-ui-sm text-muted">Background: freed when it ends</span>
          : serves && (
            <Button type="button" size="sm" variant="secondary" disabled={phase !== undefined} onClick={() => void free()}>
              {phase ? 'Freeing…' : 'Free sandbox'}
            </Button>
          )}
      {error && <p className="basis-full font-code text-ui-sm break-words text-state-failed">{error}</p>}
    </li>
  )
}
