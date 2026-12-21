import { useState } from 'react'
import { Upload } from '@/components/icons'
import { Button } from '@/components/ui/button'
import { CodeBlock } from '@/components/ui/code'
import { FormField } from '@/components/ui/form-field'
import { Input } from '@/components/ui/input'
import type { Api } from '@/lib/api'
import { message } from '@/lib/format'
import { isAdminRole } from '@/lib/permissions'
import { shellQuote } from '@/lib/shell'
import type { Workspace } from '@/lib/types'
import { sameIdentity, useStore } from '@/store'
import { useCommandName, useWorkspaceRole } from '@/store/hooks'

export function PublishDestination({ client, workspace, editable, source }: {
  client: Api
  workspace: Workspace
  editable: boolean
  source?: string
}) {
  const cli = useCommandName()
  const role = useWorkspaceRole(workspace.id)
  const [draft, setDraft] = useState<string | null>(null)
  const [error, setError] = useState<string>()
  const [busy, setBusy] = useState(false)
  const origin = workspace.origin ?? ''
  const canSet = isAdminRole(role) || role === 'collaborator'
  const editing = draft !== null && canSet

  async function save() {
    if (busy || draft === null) return
    const url = draft.trim()
    if (url && (!/^https:\/\/[^/?#@\s]+\/[^?#@\s]+$/.test(url) || !URL.canParse(url))) {
      setError('Enter an HTTPS clone URL without credentials, a query or a fragment.')
      return
    }
    const same = sameIdentity()
    const { connectionEpoch } = useStore.getState()
    setBusy(true)
    setError(undefined)
    try {
      const updated = await client.workspaceOrigin(workspace.id, url)
      const state = useStore.getState()
      const current = state.workspaces[workspace.id]
      if (!same() || state.connectionEpoch !== connectionEpoch || !current) return
      // The origin response does not include the caller's workspace role.
      state.upsertWorkspace({ ...current, origin: updated.origin })
      setDraft(null)
    } catch (cause) {
      setError(message(cause))
    } finally {
      setBusy(false)
    }
  }

  return <div className="space-y-3 border-t border-seam pt-3">
    <div className="flex items-center justify-between gap-2 max-sm:flex-col max-sm:items-start">
      <div className="min-w-0 flex-1 space-y-1">
        <h3 className="flex items-center gap-2 text-ui font-medium"><Upload aria-hidden className="size-4 text-muted" />Publish destination</h3>
        <p className="break-words text-ui-sm text-muted">{origin || 'No default remote for pushes or pull requests.'}</p>
      </div>
      {canSet && !editing && <Button variant="secondary" size="sm" onClick={() => setDraft(origin)}>
        {origin ? 'Change destination' : 'Set destination'}
      </Button>}
    </div>
    {editing && <div className="space-y-2 text-ui-sm text-muted">
      <p>New sessions use this URL as <code>origin</code>. You still need write access. The source stays unchanged.</p>
      {editable ? <form className="space-y-2" onSubmit={(event) => { event.preventDefault(); void save() }}>
        <FormField label="HTTPS clone URL" error={error} help={origin ? 'Leave empty to remove the destination.' : 'Use a repository or fork you can push to.'}>
          <Input value={draft} disabled={busy} autoComplete="off" placeholder="https://github.com/team/repository.git" onChange={(event) => { setDraft(event.target.value); setError(undefined) }} />
        </FormField>
        {source?.startsWith('https://') && source !== draft && <Button type="button" variant="link" size="sm" disabled={busy} onClick={() => { setDraft(source); setError(undefined) }}>Use source URL</Button>}
        <div className="flex flex-wrap gap-2">
          <Button type="submit" size="sm" disabled={busy || draft.trim() === origin}>{busy ? 'Saving…' : draft.trim() || !origin ? 'Save destination' : 'Remove destination'}</Button>
          <Button type="button" size="sm" variant="secondary" disabled={busy} onClick={() => { setDraft(null); setError(undefined) }}>Cancel</Button>
        </div>
      </form> : <>
        <p>Run this on your linked computer with the URL you can push to:</p>
        <CodeBlock className="whitespace-pre-wrap break-words">{`${cli} workspace origin --workspace ${shellQuote(workspace.id)} https://your-git-host/your-team/your-repository.git`}</CodeBlock>
        <Button size="sm" variant="secondary" onClick={() => setDraft(null)}>Close</Button>
      </>}
    </div>}
  </div>
}
