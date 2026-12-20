import { useLayoutEffect, useRef, useState } from 'react'
import { WorkspaceMirrorDialog } from '@/components/workspace-mirror-dialog'
import { Download } from '@/components/icons'
import { Button } from '@/components/ui/button'
import { Callout } from '@/components/ui/callout'
import { CodeBlock } from '@/components/ui/code'
import { HowItWorks } from '@/components/ui/collapsible'
import { CopyButton } from '@/components/ui/copy-button'
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from '@/components/ui/dialog'
import { FormField } from '@/components/ui/form-field'
import { Input } from '@/components/ui/input'
import { Label } from '@/components/ui/label'
import { RadioPills, RadioPillsItem } from '@/components/ui/radio-pills'
import { Textarea } from '@/components/ui/textarea'
import { ApiError, type Api } from '@/lib/api'
import { message } from '@/lib/format'
import type { Workspace, WorkspaceImportResult, WorkspaceMirrorAuth } from '@/lib/types'
import { Facts } from '@/routes/admin-dialogs/facts'
import { useStore } from '@/store'

export function ImportRepositoryDialog({ client, onClose, onImported }: { client: Api; onClose: () => void; onImported: (workspace?: Workspace) => void }) {
  const [name, setName] = useState('')
  const [source, setSource] = useState('')
  const [base, setBase] = useState('main')
  const [origin, setOrigin] = useState('')
  const [auth, setAuth] = useState<WorkspaceMirrorAuth>('public')
  const [knownHosts, setKnownHosts] = useState('')
  const [result, setResult] = useState<WorkspaceImportResult | null>(null)
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState<string | null>(null)
  const [uncertain, setUncertain] = useState(false)
  const [sourceOpen, setSourceOpen] = useState(false)
  const generation = useRef(0)

  useLayoutEffect(() => {
    const reset = () => {
      setName('')
      setSource('')
      setBase('main')
      setOrigin('')
      setAuth('public')
      setKnownHosts('')
      setResult(null)
      setBusy(false)
      setError(null)
      setUncertain(false)
      setSourceOpen(false)
    }
    reset()
    const unsubscribe = useStore.subscribe((state, previous) => {
      if (state.identityKey === previous.identityKey && state.connectionEpoch === previous.connectionEpoch) return
      generation.current += 1
      reset()
    })
    return () => { generation.current += 1; unsubscribe() }
  }, [client])

  const version = generation.current
  const { identityKey, connectionEpoch } = useStore.getState()
  const isCurrent = () => {
    const state = useStore.getState()
    return version === generation.current && identityKey === state.identityKey && connectionEpoch === state.connectionEpoch
  }

  async function submit() {
    if (busy || result?.created || uncertain) return
    setBusy(true)
    setError(null)
    try {
      const current = await client.workspaceImport({
        name: name.trim(), environment: {}, source_url: source.trim(),
        base_branch: base.trim(), origin: origin.trim(), auth,
        ...(auth === 'deploy-key' && knownHosts.trim() ? { known_hosts: knownHosts } : {}),
      })
      if (!isCurrent()) return
      setResult(current)
      if (current.created) {
        useStore.getState().upsertWorkspace(current.workspace)
        if (isCurrent()) onImported(current.workspace)
      }
    } catch (cause) {
      if (!isCurrent()) return
      setError(message(cause))
      setUncertain(!(cause instanceof ApiError && (cause.code === -32602 || cause.code === -32001)))
      onImported()
    } finally {
      if (isCurrent()) setBusy(false)
    }
  }

  if (sourceOpen && result?.created) {
    return <WorkspaceMirrorDialog workspaceID={result.workspace.id} client={client} suggestedSource={source.trim()} onClose={() => { if (!isCurrent()) return; onImported(result.workspace); if (isCurrent()) onClose() }} />
  }

  return <Dialog open onOpenChange={(open) => { if (!open && !busy) onClose() }}>
    <DialogContent size="lg" className="grid-rows-[auto_minmax(0,1fr)_auto] overflow-hidden">
      <DialogHeader icon={<Download />}>
        <DialogTitle>Import repository</DialogTitle>
        <DialogDescription>Create a workspace from a Git URL, then review the commit for new sessions. No local clone needed.</DialogDescription>
      </DialogHeader>
      <form id="import-repository" className="-mx-1 flex min-h-0 flex-col gap-3.5 overflow-y-auto px-1" onSubmit={(event) => { event.preventDefault(); void submit() }}>
        <fieldset disabled={busy || !!result?.created || uncertain} className="flex min-w-0 flex-col gap-4">
          <FormField label="Workspace name"><Input value={name} onChange={(event) => setName(event.target.value)} required /></FormField>
          <FormField label="Source URL"><Input className="font-code placeholder:font-sans" value={source} onChange={(event) => setSource(event.target.value)} placeholder="https://github.com/upstream/repository.git" required /></FormField>
          <FormField label="Source / base branch"><Input className="font-code" value={base} onChange={(event) => setBase(event.target.value)} required /></FormField>
          <div className="flex min-w-0 flex-col gap-1.5">
            <FormField label="Checkout Origin" optional help="Use a credential-free URL you can push to, such as a writable fork, or leave it blank.">
              <Input className="font-code placeholder:font-sans" value={origin} onChange={(event) => setOrigin(event.target.value)} placeholder="Leave blank for no push destination" />
            </FormField>
            <HowItWorks>
              <p>Origin is a separate checkout push destination, never inferred from the read-only source.</p>
              <p>Publishing requires your own native Git/gh credentials and upstream permission; a deploy key here grants read access only.</p>
            </HowItWorks>
          </div>
          <div className="flex min-w-0 flex-col gap-1.5">
            <Label id="import-auth">Source authentication</Label>
            <RadioPills aria-labelledby="import-auth" value={auth} onValueChange={(value) => setAuth(value as WorkspaceMirrorAuth)}>
              <RadioPillsItem value="public">Public HTTPS</RadioPillsItem>
              <RadioPillsItem value="deploy-key">Read-only deploy key</RadioPillsItem>
            </RadioPills>
            {auth === 'deploy-key' && <>
              <p className="text-ui-sm text-muted">A repository administrator must install the generated key read-only at the source.</p>
              <HowItWorks>
                <p>Use GitHub HTTPS or a generic ssh:// source. Import generates a public deploy key without fetching.</p>
                <p>Once the key is installed, choose Fetch branch and review the commit.</p>
                <p>Generic SSH requires known_hosts verified with the host administrator, not a blindly trusted scan.</p>
                <p>Do not reconfigure after installing the key: reconfiguration rotates it.</p>
              </HowItWorks>
            </>}
          </div>
          {auth === 'deploy-key' && (
            <FormField label="Pinned known_hosts (required for generic SSH)">
              <Textarea value={knownHosts} onChange={(event) => setKnownHosts(event.target.value)} className="max-h-80 font-code text-ui-sm" />
            </FormField>
          )}
        </fieldset>
        {error && <Callout tone="failed" role="alert"><span className="whitespace-pre-wrap">{error}</span></Callout>}
        {uncertain && <Callout tone="warning" role="alert">The response did not establish whether a workspace was created. Close this dialog and inspect the refreshed workspace list before considering another import. Do not blindly repeat creation.</Callout>}
        {result && <section aria-label="Import outcome" className="flex min-w-0 flex-col gap-3.5">
          <Facts rows={[
            ['Created', result.created ? 'yes' : 'no'],
            result.created && ['Retained workspace', <span className="break-all">{result.workspace.name} <code className="font-code">{result.workspace.id}</code></span>],
            ['Source state', result.mirror.status ?? (result.mirror.enabled ? 'Unknown' : 'Not configured')],
            ['Observed candidate', <code className="font-code break-all">{result.mirror.observed_commit || 'None'}</code>],
            ['Candidate generation', result.mirror.generation ?? 'Unavailable'],
            ['Accepted base', <code className="font-code break-all">{result.mirror.accepted_commit || 'None: adoption required before launch'}</code>],
          ]} />
          {result.mirror.public_key && <div className="flex min-w-0 flex-col gap-1.5">
            <p className="text-ui-sm text-muted">Install this read-only deploy key at the source, then continue to the workspace settings page to verify it:</p>
            <div className="relative min-w-0">
              <CodeBlock className="pr-10 break-all whitespace-pre-wrap">{result.mirror.public_key}</CodeBlock>
              <CopyButton text={result.mirror.public_key} label="Copy deploy key" className="absolute top-1 right-1" />
            </div>
          </div>}
          {result.error && <Callout tone="failed" role="alert"><span className="whitespace-pre-wrap">{result.error}</span></Callout>}
          {result.created && <p className="text-ui-sm text-muted">Continue to review the commit or retry a failed fetch. The workspace already exists; do not import again.</p>}
        </section>}
      </form>
      <DialogFooter className="border-t border-seam pt-3.5">
        <Button variant="secondary" disabled={busy} onClick={onClose}>{result?.created ? 'Close' : 'Cancel'}</Button>
        {result?.created ? <Button onClick={() => setSourceOpen(true)}>Continue to workspace settings</Button> : <Button type="submit" form="import-repository" disabled={busy || uncertain || !name.trim() || !source.trim() || !base.trim()}>{busy ? 'Importing…' : 'Import repository'}</Button>}
      </DialogFooter>
    </DialogContent>
  </Dialog>
}
