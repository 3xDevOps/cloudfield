import { useCallback, useEffect, useId, useRef, useState } from 'react'
import { Cable, GitHub, RefreshCw, Settings } from '@/components/icons'
import { RepositorySource, sourceState } from '@/components/repository-source'
import { WorkspaceMirrorDialog } from '@/components/workspace-mirror-dialog'
import { Button } from '@/components/ui/button'
import { Callout } from '@/components/ui/callout'
import type { Api } from '@/lib/api'
import { message } from '@/lib/format'
import type { WorkspaceMirrorResult } from '@/lib/types'

export function OnboardingSourceOption({
  client,
  workspaceID,
  canManageSource,
  githubAvailable = false,
  suggestedSource,
  onStatusChange,
}: {
  client: Api
  workspaceID: string
  canManageSource: boolean
  githubAvailable?: boolean
  suggestedSource?: string
  onStatusChange?: (status: WorkspaceMirrorResult | null) => void
}) {
  const headingID = useId()
  const [status, setStatus] = useState<WorkspaceMirrorResult | null>(null)
  const [error, setError] = useState<string | null>(null)
  const [fetching, setFetching] = useState(false)
  const [dialog, setDialog] = useState<'github' | 'public' | null>(null)
  const revision = useRef(0)
  const handleStatusChange = useCallback((current: WorkspaceMirrorResult | null) => {
    revision.current += 1
    setError(current ? null : 'Could not confirm the repository source. Check its status before continuing.')
    setStatus(current)
    onStatusChange?.(current)
  }, [onStatusChange])

  const check = useCallback(() => {
    const request = ++revision.current
    setStatus(null)
    setError(null)
    void client.workspaceMirrorStatus(workspaceID).then(
      (current) => { if (request === revision.current) handleStatusChange(current) },
      (err) => { if (request === revision.current) setError(message(err)) },
    )
  }, [client, workspaceID, handleStatusChange])
  useEffect(() => {
    check()
    return () => { revision.current += 1 }
  }, [check])

  async function fetchLatest() {
    const request = ++revision.current
    setFetching(true)
    try {
      const next = await client.workspaceMirrorRefresh(workspaceID)
      if (revision.current !== request) return
      setFetching(false)
      handleStatusChange(next)
    } catch (cause) {
      if (revision.current !== request) return
      const failure = message(cause)
      try {
        const persisted = await client.workspaceMirrorStatus(workspaceID)
        if (revision.current !== request) return
        setFetching(false)
        handleStatusChange(persisted)
        if (!persisted.last_error) setError(failure)
      } catch (readError) {
        if (revision.current !== request) return
        setFetching(false)
        handleStatusChange(null)
        setError(failure + '\n' + message(readError))
      }
    }
  }

  const state = status?.enabled ? sourceState(status) : null
  const ready = state === 'ready'
  return (
    <section aria-labelledby={headingID} className="flex min-w-0 flex-col gap-2">
      <h3 id={headingID} className={status?.enabled ? 'sr-only' : 'text-ui font-medium'}>{status?.enabled ? 'Repository source' : 'Remote repository'}</h3>
      <div role="status" aria-label="Source mirror status" className="min-w-0 space-y-2 text-ui-sm">
        {error ? <Callout tone="failed" role="alert" actions={<Button size="sm" variant="secondary" onClick={check}>Retry</Button>}>{error}</Callout>
          : !status ? <p className="text-muted">Checking repository…</p>
            : status.enabled ? <>
              <RepositorySource source={status} />
              {status.last_error && <Callout tone="failed" role="alert" className="whitespace-pre-wrap break-words">{status.last_error}</Callout>}
              {!ready && !canManageSource && <p>Ask a workspace admin to finish setup before starting sessions.</p>}
            </> : <p className="text-muted">{canManageSource
              ? 'Start sessions from a remote branch. No local clone needed.'
              : 'No remote repository connected. A workspace admin can connect one.'}</p>}
      </div>
      {canManageSource && !error && <div data-flow className="flex flex-wrap gap-2">
        {status?.enabled ? <>
          {ready && <Button size="sm" variant="secondary" disabled={fetching} onClick={() => void fetchLatest()}><RefreshCw aria-hidden />{fetching ? 'Fetching…' : 'Fetch latest'}</Button>}
          <Button size="sm" variant={ready ? 'secondary' : 'primary'} disabled={fetching} onClick={() => setDialog('public')}>
            {ready && <Settings aria-hidden />}{ready ? 'Manage source' : state === 'review' ? 'Review commit' : 'Finish setup'}
          </Button>
        </> : <>
          {githubAvailable && <Button size="sm" onClick={() => setDialog('github')}><GitHub aria-hidden />Choose from GitHub</Button>}
          <Button size="sm" variant={githubAvailable ? 'secondary' : 'primary'} onClick={() => setDialog('public')}><Cable aria-hidden />Use Git URL</Button>
        </>}
      </div>}
      {canManageSource && dialog && <WorkspaceMirrorDialog
        workspaceID={workspaceID}
        client={client}
        initialAuth={dialog}
        githubAvailable={githubAvailable}
        suggestedSource={suggestedSource}
        onStatusChange={handleStatusChange}
        onClose={() => setDialog(null)}
      />}
    </section>
  )
}
