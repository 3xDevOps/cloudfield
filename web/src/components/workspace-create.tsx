import { useEffect, useRef, useState } from 'react'
import type * as React from 'react'
import { Cable, GitHub, Monitor } from '@/components/icons'
import { Button } from '@/components/ui/button'
import { Callout } from '@/components/ui/callout'
import { Code, CodeBlock } from '@/components/ui/code'
import { FormField } from '@/components/ui/form-field'
import { IconTile } from '@/components/ui/icon-tile'
import { Input } from '@/components/ui/input'
import { ApiError, type Api } from '@/lib/api'
import { androidGateway } from '@/lib/capability'
import { message } from '@/lib/format'
import { shellQuote } from '@/lib/shell'
import { cn } from '@/lib/utils'
import type { Workspace } from '@/lib/types'
import { ImportRepositoryDialog } from '@/routes/admin-dialogs/import-repository-dialog'
import { GitHubRepositoryDialog } from '@/routes/admin-dialogs/github-repository-dialog'
import { useStore } from '@/store'
import { useCapability, useIsAdmin } from '@/store/hooks'
import { stillWaiting, usePastDeadline } from '@/store/optimistic'

export function WorkspaceCreate({ client, onCreated, onRefresh, children }: {
  children?: React.ReactNode
  client: Api
  onCreated: (workspace: Workspace, source: 'local' | 'remote', accepted?: boolean) => void
  onRefresh: () => void
}) {
  const caps = useCapability()
  const isAdmin = useIsAdmin()
  const [choice, setChoice] = useState<'github' | 'local' | 'remote' | null>(null)
  const [imported, setImported] = useState<Workspace | null>(null)
  const [name, setName] = useState('')
  const [base, setBase] = useState('main')
  const [busy, setBusy] = useState(false)
  const late = usePastDeadline(busy)
  const [error, setError] = useState<string | null>(null)
  const [uncertain, setUncertain] = useState(false)
  const generation = useRef(0)

  useEffect(() => {
    setBusy(false)
    const unsubscribe = useStore.subscribe((state, previous) => {
      if (state.identityKey === previous.identityKey && state.connectionEpoch === previous.connectionEpoch && state.route === previous.route) return
      generation.current += 1
      setChoice(null)
      setImported(null)
      setName('')
      setBase('main')
      setBusy(false)
      setError(null)
      setUncertain(false)
    })
    return () => { generation.current += 1; unsubscribe() }
  }, [client])

  const create = async () => {
    if (busy || uncertain) return
    const version = generation.current
    setBusy(true)
    setError(null)
    try {
      const workspace = await client.workspaceAdd({ name: name.trim(), base_branch: base.trim(), environment: {} })
      if (version !== generation.current) return
      useStore.getState().upsertWorkspace(workspace)
      if (version === generation.current) onCreated(workspace, 'local')
    } catch (cause) {
      if (version !== generation.current) return
      setError(message(cause))
      setUncertain(!(cause instanceof ApiError && (cause.code === -32602 || cause.code === -32001)))
      onRefresh()
    } finally {
      if (version === generation.current) setBusy(false)
    }
  }

  const packaged = androidGateway(caps)
  const canImport = isAdmin && caps.hasMethod('workspace.import')
  const canAdd = isAdmin && caps.hasMethod('workspace.add')
  const canGitHub = canImport && caps.hasMethod('github.oauth.start') && caps.hasMethod('github.repositories.list')
  if (!canImport && !canAdd) return children ?? null

  const option = (Icon: typeof GitHub, title: string, line: string, action: React.ReactNode, chosen = false) => (
    <div className={cn('flex min-w-0 flex-col items-start gap-1 rounded-card bg-canvas p-3.5 shadow-card forced-colors:outline-1 forced-colors:outline-solid', chosen && 'shadow-card-chosen')}>
      <IconTile aria-hidden className="mb-2 size-7 [&_svg]:size-3.5"><Icon /></IconTile>
      <h4 className="text-ui font-medium text-text">{title}</h4>
      <p className="mb-2 flex-1 text-ui-sm text-muted">{line}</p>
      {action}
    </div>
  )

  return <section aria-label="Add workspace" className="flex min-w-0 flex-col gap-3">
    {choice !== 'github' && children}
    <h3 className="text-title text-text">Add a workspace</h3>
    <div className="grid grid-cols-[repeat(auto-fit,minmax(13rem,1fr))] gap-3">
      {canGitHub && option(GitHub, 'From GitHub', 'Pick a repository from your GitHub account, private ones included.',
        <Button size="sm" disabled={busy || uncertain} onClick={() => setChoice('github')}><GitHub aria-hidden />Add GitHub repository</Button>)}
      {option(Cable, 'From a Git URL', 'Public, or private with a read-only deploy key.', canImport
        ? <Button size="sm" variant="secondary" disabled={busy || uncertain} onClick={() => { setImported(null); setChoice('remote') }}>Import repository</Button>
        : <p className="text-ui-sm text-muted">This gateway cannot import repositories.</p>)}
      {!packaged && option(Monitor, 'From a local clone', 'Push a branch from a clone on this computer. History is never rewritten.', canAdd
        ? <Button size="sm" variant="secondary" disabled={busy || uncertain} onClick={() => setChoice('local')}>Create from local clone</Button>
        : <p className="text-ui-sm text-muted">This gateway cannot create workspaces.</p>, choice === 'local')}
    </div>
    {choice === 'local' && (caps.hasLocal('link.repo') ? <form aria-label="Create workspace" className="flex flex-col gap-4 pt-1" onSubmit={(event) => { event.preventDefault(); void create() }}>
      <fieldset disabled={busy || uncertain} className="grid gap-4 sm:grid-cols-2">
        <FormField label="Workspace name"><Input value={name} onChange={(event) => setName(event.target.value)} required /></FormField>
        <FormField label="Base branch" help="The branch that already exists in your clone. Nothing is uploaded until you push it."><Input value={base} onChange={(event) => setBase(event.target.value)} required /></FormField>
      </fieldset>
      {error && <Callout tone="failed" role="alert" className="whitespace-pre-wrap">{error}</Callout>}
      {uncertain && <Callout tone="warning" role="alert">Creation could not be confirmed. Inspect the refreshed workspace list before trying again; if it exists, open it and link your clone there.</Callout>}
      <div><Button type="submit" size="sm" disabled={busy || uncertain || !name.trim() || !base.trim()}>{late ? stillWaiting : busy ? 'Creating…' : 'Create workspace'}</Button></div>
    </form> : <div className="flex flex-col gap-2 pt-1 text-ui">
      <p>This hosted gateway cannot reach your clone. On the computer holding it, open the desktop app or run <Code>cloudfield gui</Code> connected to this server, then choose <strong>Create from local clone</strong>.</p>
      <p className="text-ui-sm text-muted">From a terminal instead, replace <Code>&lt;server-id&gt;</Code> with the server ID shown in Settings &gt; Remote access, and the name, branch and path below. Creating a workspace requires an admin.</p>
      <CodeBlock className="whitespace-pre-wrap break-words">{`cloudfield link ${shellQuote('<server-id>')} &&\ncloudfield workspace add myproject --base main &&\ncloudfield link ${shellQuote('<server-id>')} --repo /absolute/path/to/clone --workspace myproject &&\ngit -C /absolute/path/to/clone push -u cloudfield main`}</CodeBlock>
    </div>)}
    {choice === 'remote' && <ImportRepositoryDialog client={client} onImported={(workspace) => { if (workspace) setImported(workspace); onRefresh() }} onClose={() => { setChoice(null); if (imported) onCreated(imported, 'remote') }} />}
    {choice === 'github' && <GitHubRepositoryDialog client={client} onCreated={(workspace) => { setChoice(null); onCreated(workspace, 'remote', true) }} onClose={() => { setChoice(null); onRefresh() }} />}
  </section>
}
