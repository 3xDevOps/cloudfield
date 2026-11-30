import { useEffect, useState } from 'react'
import { ArrowLeft, CircleAlert } from '@/components/icons'
import { Button } from '@/components/ui/button'
import { Skeleton } from '@/components/ui/skeleton'
import { Spinner } from '@/components/ui/spinner'
import { useLaunchWait, WaitingLaunch } from '@/components/waiting-launch'
import { ApiError } from '@/lib/api'
import { useIsMobile } from '@/lib/breakpoints'
import { errorSentence } from '@/lib/format'
import { useDelayed } from '@/lib/hooks'
import { useKeybindings } from '@/lib/keybindings'
import { useStore } from '@/store'
import { readRunsByID } from '@/store/run-history'

/**
 * Only a hydrated store with a live connection can tell a deleted run from an unread one, and it holds the open sessions and the
 * newest finished ones: `runId` is read from the server before it is called missing. An ID the server has no session for that is a
 * launch waiting for room shows that launch. The tile area owns Escape, so a `tiled` one registers no `leave-run`.
 */
export function MissingRun({ runId, tiled }: { runId?: string; tiled?: boolean }) {
  const hydrated = useStore((s) => s.hydrated)
  const connectionError = useStore((s) => s.hydrationError)
  const launch = useStore((s) => (runId ? s.waitingLaunches[runId] : undefined))
  // The read's answer for `id`: null once the server said it has no such session, else why the read failed.
  const [read, setRead] = useState<{ id: string; error: string | null } | null>(null)
  useEffect(() => {
    if (!runId || launch || !hydrated || connectionError !== null) return
    let current = true
    readRunsByID(useStore, [runId]).then(
      () => {
        // Still missing: the server has no such session, or a pending Delete took it off screen.
        if (current && !useStore.getState().runs[runId]) setRead({ id: runId, error: null })
      },
      (err: unknown) => {
        if (current) setRead({ id: runId, error: err instanceof ApiError && err.status === 404 ? null : errorSentence(err) })
      },
    )
    return () => {
      current = false
    }
  }, [runId, launch, hydrated, connectionError])
  const answered = !launch && read?.id === runId ? read : null
  const reading = Boolean(runId) && !launch && hydrated && answered === null
  const error = connectionError ?? answered?.error ?? null
  const dead = useStore((s) => s.streamDead)
  const navigate = useStore((s) => s.navigate)
  // A phone opens a session over its tab bar, so a session that is still loading needs its own way out.
  const mobile = useIsMobile()
  useKeybindings('run', tiled ? {} : { 'leave-run': () => navigate('board') })
  const unreachable = error !== null
  const loading = useDelayed((!hydrated || reading) && !unreachable)
  const waits = useLaunchWait()

  if (unreachable) {
    // A dead token is not an unreachable server: nothing retries, so show the recorded error.
    return (
      <section
        aria-label="Session unavailable"
        className="flex h-full min-w-0 w-full items-start px-3 py-3 sm:px-4 sm:py-4"
      >
        <div className="min-w-0 w-full max-w-3xl border-l-2 border-state-failed bg-state-failed/10 px-3 py-2.5 sm:px-4">
          <div className="flex min-w-0 items-start gap-2.5">
            <CircleAlert className="mt-0.5 size-4 shrink-0 text-state-failed" aria-hidden />
            <div className="min-w-0">
              <h1 className="text-title leading-5">Session unavailable</h1>
              <p
                role="alert"
                className="mt-0.5 break-words whitespace-pre-wrap text-ui leading-5 text-muted"
              >
                {dead || connectionError === null ? error : 'Cannot reach the server. Retrying.'}
              </p>
            </div>
          </div>
          <Button
            variant="secondary"
            size="sm"
            className="mt-2"
            onClick={() => navigate('board')}
          >
            <ArrowLeft className="size-3.5" aria-hidden />
            Back to board
          </Button>
        </div>
      </section>
    )
  }

  if (!hydrated || reading) {
    return loading ? (
      <div
        role="status"
        aria-label="Loading the session"
        className="w-full max-w-3xl px-3 py-3 sm:px-4 sm:py-4"
      >
        <div className="flex items-center gap-2">
          <Spinner className="size-4" />
          <p className="text-ui leading-5 text-muted">Loading session details…</p>
        </div>
        {mobile && (
          <Button variant="secondary" size="sm" className="mt-2" onClick={() => navigate('sessions')}>
            <ArrowLeft className="size-3.5" aria-hidden />
            Back to sessions
          </Button>
        )}
        <div className="mt-2 grid gap-1">
          <div className="h-7"><Skeleton className="size-full" /></div>
          <div className="h-7"><Skeleton className="size-full" /></div>
        </div>
      </div>
    ) : null
  }

  const notFound = (
    <section
      aria-label="Session not found"
      className="flex h-full min-w-0 w-full items-start px-3 py-3 sm:px-4 sm:py-4"
    >
      <div className="min-w-0 w-full max-w-3xl border-y border-seam/80 px-3 py-2.5 sm:px-4">
        <h1 className="text-title leading-5">Session not found</h1>
        <p className="mt-0.5 break-words text-ui leading-5 text-muted">
          This session is not on the server. It may have been deleted.
        </p>
        <Button size="sm" variant={tiled ? 'secondary' : 'primary'} className="mt-2" onClick={() => navigate('board')}>
          <ArrowLeft className="size-3.5" aria-hidden />
          Back to board
        </Button>
      </div>
    </section>
  )
  return waits && runId ? <WaitingLaunch key={runId} runId={runId} fallback={notFound} /> : notFound
}
