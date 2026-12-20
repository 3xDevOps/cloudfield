import { isAdminRole } from '@/lib/permissions'
import { useLayoutEffect, useRef, useState } from 'react'
import { GitHubRepositoryPicker, type RepositoryChoice } from '@/components/github-repository-picker'
import { WorkspaceMirrorDialog } from '@/components/workspace-mirror-dialog'
import { GitHub } from '@/components/icons'
import { Button } from '@/components/ui/button'
import { Callout } from '@/components/ui/callout'
import { Code } from '@/components/ui/code'
import { Collapsible, CollapsibleContent, CollapsibleTrigger, HowItWorks } from '@/components/ui/collapsible'
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from '@/components/ui/dialog'
import { FormField } from '@/components/ui/form-field'
import { Input } from '@/components/ui/input'
import { ApiError, api, type Api } from '@/lib/api'
import { message } from '@/lib/format'
import type { Workspace, WorkspaceMirrorResult } from '@/lib/types'
import { cn, field, focusRing } from '@/lib/utils'
import { Facts } from '@/routes/admin-dialogs/facts'
import { useStore } from '@/store'
import { useIsAdmin } from '@/store/hooks'

export function GitHubRepositoryDialog({ client = api, onCreated, onClose }: {
  client?: Api
  onCreated: (workspace: Workspace) => void
  onClose: () => void
}) {
  const admin = useIsAdmin()
  const [choice, setChoice] = useState<RepositoryChoice | null>(null)
  const selected = choice?.repo
  const account = choice?.account
  const [name, setName] = useState('')
  const [branch, setBranch] = useState('')
  const [origin, setOrigin] = useState('')
  const [workspace, setWorkspace] = useState<Workspace | null>(null)
  const [mirror, setMirror] = useState<WorkspaceMirrorResult | null>(null)
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState<string | null>(null)
  const [uncertain, setUncertain] = useState(false)
  const [sourceOpen, setSourceOpen] = useState(false)
  const generation = useRef(0)
  const [pickerKey, setPickerKey] = useState(0)
  const mutation = useRef(false)
  const reviewed = useRef<string | null>(null)

  useLayoutEffect(() => {
    const reset = () => {
      generation.current += 1
      setPickerKey(generation.current)
      mutation.current = false
      reviewed.current = null
      setChoice(null); setName(''); setBranch(''); setOrigin('')
      setWorkspace(null); setMirror(null); setBusy(false)
      setError(null); setUncertain(false); setSourceOpen(false)
    }
    if (generation.current !== 0) reset()
    const unsubscribe = useStore.subscribe((state, previous) => {
      if (state.identityKey !== previous.identityKey || state.connectionEpoch !== previous.connectionEpoch || state.info?.member.id !== previous.info?.member.id || state.info?.member.role !== previous.info?.member.role) reset()
    })
    return () => { generation.current += 1; unsubscribe() }
  }, [client])

  function fence() {
    const version = generation.current
    const { identityKey, connectionEpoch, info } = useStore.getState()
    return () => {
      const state = useStore.getState()
      return version === generation.current && identityKey === state.identityKey && connectionEpoch === state.connectionEpoch && info?.member.id === state.info?.member.id && isAdminRole(state.info?.member.role)
    }
  }

  async function importRepository() {
    if (mutation.current || workspace || uncertain || !selected || !account) return
    const current = fence()
    mutation.current = true
    setBusy(true); setError(null)
    try {
      const result = await client.workspaceImport({
        name: name.trim(), environment: {}, source_url: selected.clone_url,
        base_branch: branch.trim(), origin, auth: 'github', github_account_id: account.id,
      })
      if (!current()) return
      setMirror(result.mirror)
      setError(result.error ?? result.mirror.last_error ?? null)
      if (result.created) {
        setWorkspace(result.workspace)
        useStore.getState().upsertWorkspace(result.workspace)
      } else if (!result.error) setError('The repository import did not create a workspace.')
    } catch (cause) {
      if (!current()) return
      setError(message(cause))
      setUncertain(!(cause instanceof ApiError && (cause.code === -32602 || cause.code === -32001 || cause.code === -32002)))
    } finally {
      if (current()) { mutation.current = false; setBusy(false) }
    }
  }

  async function updateSource(action: 'refresh' | 'adopt' | 'status') {
    if (!workspace || mutation.current) return
    if (action === 'adopt' && (!mirror?.generation || !mirror.observed_commit)) return
    const current = fence()
    if (action === 'adopt' && mirror?.status === 'ready' && mirror.accepted_commit === mirror.observed_commit) {
      if (current()) onCreated(workspace)
      return
    }
    mutation.current = true
    setBusy(true); setError(null)
    if (action === 'adopt') reviewed.current = mirror!.observed_commit!
    try {
      const result = action === 'refresh' ? await client.workspaceMirrorRefresh(workspace.id)
        : action === 'adopt' ? await client.workspaceMirrorAdopt(workspace.id, mirror!.generation!, mirror!.observed_commit!)
          : await client.workspaceMirrorStatus(workspace.id)
      if (!current()) return
      setMirror(result)
      setUncertain(false)
      setError(result.last_error ?? null)
      if (action !== 'refresh' && result.status === 'ready' && result.accepted_commit && result.accepted_commit === reviewed.current) {
        onCreated(workspace)
      }
    } catch (cause) {
      if (!current()) return
      setError(message(cause))
      setUncertain(true)
    } finally {
      if (current()) { mutation.current = false; setBusy(false) }
    }
  }

  if (!admin) return null
  if (sourceOpen && workspace) return <WorkspaceMirrorDialog client={client} workspaceID={workspace.id} onStatusChange={setMirror} onClose={() => { setSourceOpen(false); setUncertain(true); void updateSource('status') }} />
  const canAdopt = !!mirror?.enabled && !!mirror.observed_commit && !!mirror.generation && mirror.status !== 'refreshing' && mirror.status !== 'disabling'
  return <Dialog open onOpenChange={(open) => { if (!open && !busy) onClose() }}>
    <DialogContent size="lg" className="grid-rows-[auto_minmax(0,1fr)_auto] overflow-hidden">
      <DialogHeader icon={<GitHub />}>
        <DialogTitle>Add GitHub repository</DialogTitle>
        <DialogDescription>Choose a repository, then review the branch and revision to use for new sessions.</DialogDescription>
      </DialogHeader>
      <div className="-mx-1 flex min-h-0 flex-col gap-3.5 overflow-y-auto px-1">
        {!workspace && !uncertain && <fieldset disabled={busy} className="min-w-0">
          <GitHubRepositoryPicker key={pickerKey} client={client} choice={choice} onChange={(next) => {
            setChoice(next); setError(null)
            setName(next?.repo.name ?? ''); setBranch(next?.repo.default_branch ?? ''); setOrigin(next?.repo.can_push ? next.repo.clone_url : '')
          }}>
          {(repositories) => selected && <section aria-label="Selected repository" className="mt-3.5 flex min-w-0 flex-col gap-3.5">
            <Facts rows={[
              ['Repository', selected.full_name],
              ['Workspace', name],
              ['Branch', branch ? <span className="font-code">{branch}</span> : 'No default branch available'],
              ['Publish changes to', origin === selected.clone_url ? selected.full_name : origin || 'Not configured'],
            ]} />
            {!origin && <p className="text-ui-sm text-muted">You can run agents with read-only source access. Choose a writable repository or fork under Advanced to publish their changes.</p>}
            {!selected.default_branch && <Callout tone="warning" role="status">This repository has no default branch. Add an initial commit on GitHub, then reload repositories, or specify an existing branch under Advanced.</Callout>}
            <Collapsible className="flex min-w-0 flex-col">
              <CollapsibleTrigger className="-ml-1 w-auto self-start pr-1.5 text-ui-sm text-muted hover:text-text">Advanced</CollapsibleTrigger>
              <CollapsibleContent className="overflow-hidden">
                <div className="flex min-w-0 flex-col gap-4 px-px pt-3 pb-px">
                  <FormField label="Workspace name"><Input value={name} onChange={(event) => setName(event.target.value)} /></FormField>
                  <FormField label="Base branch"><Input className="font-code" value={branch} onChange={(event) => setBranch(event.target.value)} /></FormField>
                  <div className="flex min-w-0 flex-col gap-1.5">
                    <FormField label="Publish destination (Origin)" help="Choose a writable repository or fork, or None to leave publishing unconfigured.">
                      <select className={cn(field, focusRing)} value={origin} onChange={(event) => setOrigin(event.target.value)}>
                        <option value="">None: do not publish</option>
                        {repositories.filter((repo) => repo.can_push).map((repo) => <option key={repo.id} value={repo.clone_url}>{repo.full_name}</option>)}
                      </select>
                    </FormField>
                    <HowItWorks><p>The selected repository is suggested when you can write to it. Importing does not push code.</p></HowItWorks>
                  </div>
                </div>
              </CollapsibleContent>
            </Collapsible>
          </section>}
          </GitHubRepositoryPicker>
        </fieldset>}
        <div className="flex min-w-0 flex-col gap-1.5">
          <p className="text-ui-sm text-muted">Your GitHub connection is stored on this server, and sessions you launch can use it.</p>
          <HowItWorks><p>Imported code is shared with workspace members; your credentials are not copied to them.</p></HowItWorks>
        </div>
        {error && <Callout tone="failed" role="alert"><span className="whitespace-pre-wrap">{error}</span></Callout>}
        {error && !workspace && !uncertain && <p className="text-ui-sm text-muted">Check your GitHub connection and reload repositories if the account or access changed. For an empty repository, add an initial commit on GitHub before importing.</p>}
        {uncertain && <Callout tone="warning" role="alert">{workspace ? 'The last operation could not be confirmed. Check source status before taking another action; do not import again.' : 'The response did not establish whether a workspace was created. Close this dialog and inspect Workspaces before importing again; do not blindly repeat creation.'}</Callout>}
        {workspace && <section aria-label="Review repository revision" className="flex min-w-0 flex-col gap-3.5">
          <p className="text-ui">Use <strong className="font-code font-medium">{mirror?.branch ?? workspace.base_branch}</strong> for new sessions.</p>
          <Facts rows={[
            ['Workspace', <>{workspace.name} <Code className="break-all">{workspace.id}</Code></>],
            ['Source', <span className="break-all">{mirror?.source_url ?? selected?.full_name}</span>],
            ['Publish changes to', <span className="break-all">{workspace.origin || 'Not configured'}</span>],
            ['Revision', mirror?.observed_commit ? <code className="font-code break-all">{mirror.observed_commit}</code> : 'No revision fetched yet'],
            !!mirror?.accepted_commit && ['Accepted revision', <code className="font-code break-all">{mirror.accepted_commit}</code>],
            ['Source status', mirror?.status ?? 'Not configured'],
          ]} />
          <p className="text-ui-sm text-muted">{canAdopt ? 'Check the revision above: Use repository makes that exact commit the base new sessions start from.' : 'The workspace is retained. A successful fetch and explicit acceptance are required before it is ready.'}</p>
          {mirror?.warning && <Callout tone="warning" role="status">{mirror.warning}</Callout>}
          {mirror?.status === 'auth-failed' && <p className="text-ui-sm text-muted">Open Source settings to reconnect GitHub using the authorizing account, then return here and retry the fetch. To change the bound account or source branch, explicitly save the new source settings for this workspace.</p>}
          <div className="flex flex-wrap gap-2">
            <Button variant="secondary" size="sm" disabled={busy} onClick={() => { void updateSource('status') }}>Check source status</Button>
            <Button variant="secondary" size="sm" disabled={busy || uncertain} onClick={() => { void updateSource('refresh') }}>Retry fetch</Button>
            <Button variant="secondary" size="sm" disabled={busy || uncertain} onClick={() => { reviewed.current = null; setSourceOpen(true) }}>Source settings</Button>
          </div>
        </section>}
      </div>
      <DialogFooter className="border-t border-seam pt-3.5">
        <Button variant="secondary" disabled={busy} onClick={onClose}>{workspace || uncertain ? 'Close' : 'Cancel'}</Button>
        {workspace ? <Button disabled={busy || uncertain || !canAdopt} onClick={() => { void updateSource('adopt') }}>{busy ? 'Working…' : 'Use repository'}</Button>
          : <Button disabled={busy || uncertain || !account || !selected || !name.trim() || !branch.trim()} onClick={() => { void importRepository() }}>{busy ? 'Fetching repository…' : 'Review repository'}</Button>}
      </DialogFooter>
    </DialogContent>
  </Dialog>
}
