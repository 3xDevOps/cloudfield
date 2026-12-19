import { useCallback, useEffect, useLayoutEffect, useRef, useState } from 'react'
import { toast } from 'sonner'
import { GitHubConnection } from '@/components/github-connection'
import { GitHubRepositoryPicker, type RepositoryChoice } from '@/components/github-repository-picker'
import { Check, Download, ExternalLink, GitBranch, GitCommitHorizontal, GitHub, KeyRound, Pencil, RefreshCw, Unplug } from '@/components/icons'
import { RepositorySource, sourceState } from '@/components/repository-source'
import {
  AlertDialog, AlertDialogAction, AlertDialogCancel, AlertDialogContent,
  AlertDialogDescription, AlertDialogFooter, AlertDialogHeader, AlertDialogTitle,
} from '@/components/ui/alert-dialog'
import { Button } from '@/components/ui/button'
import { Callout } from '@/components/ui/callout'
import { Code } from '@/components/ui/code'
import { Collapsible, CollapsibleContent, CollapsibleTrigger } from '@/components/ui/collapsible'
import { CopyButton } from '@/components/ui/copy-button'
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from '@/components/ui/dialog'
import { FormField } from '@/components/ui/form-field'
import { Input } from '@/components/ui/input'
import { RadioPills, RadioPillsItem } from '@/components/ui/radio-pills'
import { Textarea } from '@/components/ui/textarea'
import { api, type Api } from '@/lib/api'
import { copyText } from '@/lib/clipboard'
import { message } from '@/lib/format'
import type { WorkspaceMirrorAuth, WorkspaceMirrorResult } from '@/lib/types'
import { githubRepository } from '@/routes/diff/publish-target'
import { useStore } from '@/store'
import { useCapability, useIsSuperAdmin } from '@/store/hooks'

type Action = 'configure' | 'fetch' | 'adopt' | 'disable' | 'status'

export function WorkspaceMirrorDialog({
  workspaceID, client = api, initialAuth = 'public', githubAvailable, suggestedSource, onStatusChange, onClose,
}: {
  workspaceID: string
  client?: Api
  initialAuth?: 'github' | 'public'
  githubAvailable?: boolean
  suggestedSource?: string
  onStatusChange?: (result: WorkspaceMirrorResult | null) => void
  onClose: () => void
}) {
  const workspace = useStore((s) => s.workspaces[workspaceID])
  const memberID = useStore((s) => s.info?.member.id)
  const caps = useCapability()
  const canGitHub = githubAvailable ?? (caps.hasMethod('github.oauth.start') && caps.hasMethod('github.repositories.list'))
  const canInstallKey = useIsSuperAdmin()
  const [result, setResult] = useState<WorkspaceMirrorResult | null>(null)
  const [editing, setEditing] = useState(false)
  const [source, setSource] = useState(suggestedSource ?? workspace?.origin ?? '')
  const [branch, setBranch] = useState(workspace?.base_branch ?? 'main')
  const [auth, setAuth] = useState<WorkspaceMirrorAuth>(initialAuth)
  const [choice, setChoice] = useState<RepositoryChoice | null>(null)
  const [knownHosts, setKnownHosts] = useState('')
  const [action, setAction] = useState<Action | null>('status')
  const [error, setError] = useState<string | null>(null)
  const [reviewStale, setReviewStale] = useState(false)
  const [confirmation, setConfirmation] = useState<'adopt' | 'disable' | null>(null)
  const publicKeyRef = useRef<HTMLPreElement>(null)
  const commitRef = useRef<HTMLSpanElement>(null)
  const generation = useRef(0)
  const [contextVersion, setContextVersion] = useState(0)
  const previousContext = useRef({ client, workspaceID })

  useLayoutEffect(() => {
    const reset = () => {
      generation.current += 1
      setContextVersion((version) => version + 1)
      setResult(null); setSource(''); setBranch(''); setAuth(initialAuth); setChoice(null); setKnownHosts('')
      setEditing(false); setAction('status'); setError(null); setConfirmation(null); setReviewStale(false)
    }
    if (previousContext.current.client !== client || previousContext.current.workspaceID !== workspaceID) {
      previousContext.current = { client, workspaceID }
      reset()
    }
    const unsubscribe = useStore.subscribe((state, previous) => {
      if (state.identityKey !== previous.identityKey || state.connectionEpoch !== previous.connectionEpoch || state.info?.member.id !== previous.info?.member.id || state.info?.member.role !== previous.info?.member.role) reset()
    })
    return () => { generation.current += 1; unsubscribe() }
  }, [client, workspaceID, initialAuth])

  const publish = useCallback((current: WorkspaceMirrorResult | null) => {
    setResult(current)
    setReviewStale(false)
    onStatusChange?.(current)
  }, [onStatusChange])

  useEffect(() => {
    const version = generation.current
    let live = true
    void client.workspaceMirrorStatus(workspaceID).then((current) => {
      if (!live || version !== generation.current) return
      publish(current)
      setAction(null)
    }, (cause) => {
      if (!live || version !== generation.current) return
      setError(message(cause))
      setAction(null)
    })
    return () => { live = false }
  }, [client, workspaceID, publish, contextVersion])

  const busy = action !== null
  const writing = busy && action !== 'status'
  const choosing = auth === 'github' && !choice
  const configured = result?.enabled === true
  const form = result && (!configured || editing)
  const state = configured ? sourceState(result) : null
  const disabling = state === 'disabling'
  const ready = state === 'ready'
  const candidate = state === 'review' ? result?.observed_commit : undefined
  const repository = githubRepository(result?.source_url)
  const authorizer = useStore((s) => result?.github_member_id && s.members[result.github_member_id]?.display_name)
  const url = auth === 'github' ? choice?.repo.clone_url : source.trim()
  const key = auth === 'deploy-key'
  const needsHostKey = key && url && URL.canParse(url) && new URL(url).hostname.toLowerCase() !== 'github.com'
  const canSubmit = !!url && !!branch.trim() && (!needsHostKey || !!knownHosts.trim()) &&
    (auth !== 'github' || !!choice?.repo.default_branch) && (!key || canInstallKey)

  function editSource() {
    if (!result) return
    setError(null)
    setAuth(result.auth === 'github' && canGitHub ? 'github' : result.auth === 'deploy-key' && canInstallKey ? 'deploy-key' : 'public')
    setSource(result.source_url ?? '')
    setBranch(result.branch ?? '')
    setChoice(null)
    setKnownHosts('')
    setEditing(true)
  }

  async function run(operation: Action) {
    if (busy) return
    const version = generation.current
    const current = () => version === generation.current
    setAction(operation)
    setError(null)
    try {
      if (operation === 'configure') {
        if (!canSubmit) return
        const saved = await client.workspaceMirrorConfigure({
          workspace_id: workspaceID, source_url: url, branch: branch.trim(), auth,
          ...(auth === 'github' && choice ? { github_account_id: choice.account.id } : {}),
          ...(needsHostKey ? { known_hosts: knownHosts } : {}),
        })
        if (!current()) return
        publish(saved)
        setEditing(false)
        // Configuring starts a new generation and rotates deploy keys. From here
        // on, only fetch the saved source; never configure it again to retry.
        if (key) return
        setAction('fetch')
      }
      if (operation === 'adopt') {
        if (!candidate || !result?.generation || reviewStale) return
        const adopted = await client.workspaceMirrorAdopt(workspaceID, result.generation, candidate)
        if (!current()) return
        publish(adopted)
        if (adopted.status === 'ready' && adopted.accepted_commit === candidate) {
          toast.success('Repository ready for new sessions')
          onClose()
        }
      } else if (operation === 'disable') {
        const disabled = await client.workspaceMirrorDisable(workspaceID)
        if (!current()) return
        publish(disabled)
        toast.success('Repository disconnected')
        onClose()
      } else {
        const next = operation === 'status' ? await client.workspaceMirrorStatus(workspaceID) : await client.workspaceMirrorRefresh(workspaceID)
        if (current()) publish(next)
      }
    } catch (cause) {
      if (!current()) return
      setError(message(cause))
      if (operation === 'adopt') {
        setReviewStale(true)
      } else if (operation !== 'status') {
        // A failed fetch can still leave a reviewable commit. A lost write
        // response cannot tell us which source or deploy key is active.
        try {
          const persisted = await client.workspaceMirrorStatus(workspaceID)
          if (!current()) return
          publish(persisted)
          if (persisted.generation !== result?.generation) setEditing(false)
        } catch (readError) {
          if (!current()) return
          publish(null)
          setEditing(false)
          setError(`${message(cause)}\n${message(readError)}`)
        }
      }
    } finally {
      if (current()) setAction(null)
    }
  }

  const manage = <div className="flex flex-wrap gap-2">
    <Button variant="secondary" size="sm" disabled={busy} onClick={editSource}><Pencil aria-hidden />Change source</Button>
    <Button variant="ghost" size="sm" disabled={busy} onClick={() => setConfirmation('disable')}><Unplug aria-hidden />Disconnect</Button>
  </div>

  return <>
    <Dialog open onOpenChange={(open) => { if (!open && !writing) onClose() }}>
      <DialogContent showCloseButton={!writing} className="max-w-xl grid-cols-[minmax(0,1fr)] grid-rows-[auto_minmax(0,1fr)_auto] overflow-hidden">
        <DialogHeader>
          <DialogTitle>{editing ? 'Change source' : form ? 'Connect repository' : candidate ? 'Review commit' : 'Repository source'}</DialogTitle>
          <DialogDescription className="break-words">Workspace: {workspace?.name ?? workspaceID}</DialogDescription>
        </DialogHeader>
        <div key={form ? 'edit' : 'status'} className="-mx-1 min-h-0 space-y-3 overflow-y-auto px-1 text-ui">
          {error && <Callout tone="failed" role="alert" className="whitespace-pre-wrap break-words">{error}</Callout>}
          {!result && <p role="status" className="text-ui-sm text-muted">{busy ? 'Checking repository…' : 'Check the source status before making changes.'}</p>}
          {form && <form id="workspace-mirror" onSubmit={(event) => { event.preventDefault(); void run('configure') }}>
            <fieldset disabled={busy} className="min-w-0 space-y-3">
              {!choice && (canGitHub || canInstallKey) && <RadioPills className="max-w-full flex-wrap" aria-label="Authentication" value={auth} onValueChange={(value) => {
                setAuth(value as WorkspaceMirrorAuth); setError(null); setChoice(null); setBranch(result.branch ?? workspace?.base_branch ?? 'main')
              }}>
                {canGitHub && <RadioPillsItem value="github">GitHub</RadioPillsItem>}
                <RadioPillsItem value="public">Public HTTPS</RadioPillsItem>
                {canInstallKey && <RadioPillsItem value="deploy-key">Deploy key</RadioPillsItem>}
              </RadioPills>}
              {auth === 'github' ? choice ? <div className="flex items-center gap-2 rounded-control bg-canvas p-2.5">
                <GitHub aria-hidden className="size-5 shrink-0" />
                <div className="min-w-0 flex-1 break-all">
                  <p className="font-medium">{choice.repo.full_name}</p>
                  <p className="text-ui-sm text-muted">{choice.repo.private ? 'Private' : 'Public'} · @{choice.account.login}</p>
                </div>
                <Button type="button" size="sm" variant="secondary" onClick={() => setChoice(null)}>Change</Button>
              </div> : <GitHubRepositoryPicker client={client} choice={choice} onChange={(next) => {
                setChoice(next)
                const sameRepo = editing && next && repository.toLowerCase() === next.repo.full_name.toLowerCase()
                setBranch(sameRepo && result.branch ? result.branch : next?.repo.default_branch ?? '')
                setError(null)
              }} /> : <FormField label="Source URL" help={key ? 'Use a GitHub URL or an ssh:// URL. Cloudfield generates a read-only key.' : 'Use an HTTPS clone URL without credentials.'}>
                <Input value={source} onChange={(event) => setSource(event.target.value)} placeholder="https://github.com/org/repository.git" autoComplete="off" required />
              </FormField>}
              {choice && !choice.repo.default_branch && <p role="status">Add an initial commit on GitHub, then click Change to reload repositories.</p>}
              {(auth !== 'github' || choice?.repo.default_branch) && <FormField label={<><GitBranch aria-hidden className="mr-1.5 inline size-3.5" />Source branch</>} help={choice && <>Default: <Code>{choice.repo.default_branch}</Code></>}>
                <Input value={branch} onChange={(event) => setBranch(event.target.value)} required />
              </FormField>}
              {workspace && branch.trim() && branch.trim() !== workspace.base_branch && <p className="text-ui-sm text-muted">New sessions use this branch. Workspace files still show <Code>{workspace.base_branch}</Code>.</p>}
              {needsHostKey && <FormField label="Pinned known_hosts" help="Verify the host key with the host administrator before pasting it here.">
                <Textarea value={knownHosts} onChange={(event) => setKnownHosts(event.target.value)} placeholder="git.example.com ssh-ed25519 …" rows={3} required />
              </FormField>}
              {editing && <Callout tone="needs-you">Replacing the source resets commit approval.{result.auth === 'deploy-key' && ' The existing key will stop working. Revoke it at the Git host.'}</Callout>}
              {(auth !== 'github' || choice) && <p className="text-ui-sm text-muted">Members get the code, not your credentials. This won't change where sessions push.</p>}
            </fieldset>
          </form>}
          {configured && !editing && <>
            <RepositorySource source={result} />
            {disabling ? <p role="status">Disconnect in progress. Retry to finish cleanup.</p> : <>
              {result.last_error && !error?.includes(result.last_error) && <Callout tone="failed" role="status" className="break-words">{result.last_error}</Callout>}
              {result.warning && <Callout tone="needs-you">{result.warning}</Callout>}
              {candidate && <div className="space-y-2 rounded-panel border border-seam bg-canvas p-3">
                <div className="flex items-center justify-between gap-2">
                  <p className="flex items-center gap-1.5 font-medium"><GitCommitHorizontal aria-hidden className="size-4 shrink-0" />Start new sessions from this commit?</p>
                  <CopyButton label="Copy commit SHA" text={candidate} source={commitRef} />
                </div>
                <span ref={commitRef} className="block break-all font-code text-ui-sm">{candidate}</span>
                {repository && <a className="inline-flex items-center gap-1 text-ui-sm text-accent hover:underline" href={`https://github.com/${repository}/commit/${candidate}`} target="_blank" rel="noreferrer">View commit on GitHub <ExternalLink aria-hidden className="size-3" /></a>}
                {repository && result.accepted_commit && <a className="ml-3 inline-flex items-center gap-1 text-ui-sm text-accent hover:underline" href={`https://github.com/${repository}/compare/${result.accepted_commit}...${candidate}`} target="_blank" rel="noreferrer">Compare changes <ExternalLink aria-hidden className="size-3" /></a>}
                <p>Later commits on this branch apply automatically if they build on this one. Rewritten history needs another review.</p>
              </div>}
              {reviewStale && <p role="status">Check the current status and review the commit again. Nothing will be accepted automatically.</p>}
              {result.accepted_commit && <p className="break-all text-ui-sm">{ready ? 'Current commit' : 'Last accepted commit'}: <Code>{result.accepted_commit}</Code></p>}
              {result.auth === 'github' && result.status === 'auth-failed' && <>
                {memberID === result.github_member_id ? <>
                  <p className="text-ui-sm text-muted">Reconnect GitHub account ID {result.github_user_id} and retry, or change the source.</p>
                  <GitHubConnection client={client} />
                </> : <p>Ask the original member to reconnect GitHub, or choose Change source to use your account.</p>}
              </>}
              {result.auth === 'deploy-key' && !candidate && <div className="space-y-2 text-ui-sm">
                {!ready && <p>Install this deploy key on the repository with write access off, then fetch the branch.</p>}
                {result.public_key && <>
                  <pre ref={publicKeyRef} className="whitespace-pre-wrap break-all rounded-control bg-chrome p-2 font-code">{result.public_key}</pre>
                  <div className="flex flex-wrap items-center gap-3">
                    <Button type="button" variant="secondary" size="sm" onClick={() => void copyText(result.public_key!, publicKeyRef.current)}>Copy public key</Button>
                    {repository && <a className="text-accent hover:underline" href={`https://github.com/${repository}/settings/keys`} target="_blank" rel="noreferrer">Open GitHub deploy keys</a>}
                  </div>
                </>}
              </div>}
              <Collapsible>
                <CollapsibleTrigger>{candidate ? 'Source details and settings' : 'Source details'}</CollapsibleTrigger>
                <CollapsibleContent className="space-y-1 text-ui-sm text-muted">
                  <p className="break-all">Source: {result.source_url}</p>
                  {result.auth === 'github' && <p className="break-words">Authorized by {result.github_member_id === memberID ? 'you' : authorizer || result.github_member_id} · GitHub account ID {result.github_user_id}</p>}
                  {result.last_attempt_at && <p>Last checked: <time>{result.last_attempt_at}</time></p>}
                  {candidate && manage}
                </CollapsibleContent>
              </Collapsible>
              {!candidate && manage}
            </>}
          </>}
        </div>
        {(!form || !choosing || editing) && <DialogFooter className="border-t border-seam pt-3">
          {editing && <Button variant="secondary" disabled={busy} onClick={() => { setEditing(false); setError(null) }}>Cancel</Button>}
          {form && !choosing && <Button type="submit" form="workspace-mirror" disabled={busy || !canSubmit}>
            {key ? <KeyRound aria-hidden /> : <Download aria-hidden />}
            {action === 'fetch' ? 'Fetching…' : busy ? 'Connecting…' : key ? editing && result.auth === 'deploy-key' ? 'Replace deploy key' : 'Generate deploy key' : editing ? 'Replace and fetch' : 'Connect and fetch'}
          </Button>}
          {!form && (!result || reviewStale) && <Button disabled={busy} onClick={() => void run('status')}>{busy ? 'Checking…' : 'Check status'}</Button>}
          {!form && result && !reviewStale && (disabling
            ? <Button variant="danger" disabled={busy} onClick={() => setConfirmation('disable')}>Retry disconnect</Button>
            : <>
              <Button variant={candidate ? 'secondary' : 'primary'} disabled={busy} onClick={() => void run('fetch')}>
                {candidate ? <RefreshCw aria-hidden /> : <Download aria-hidden />}
                {action === 'fetch' ? 'Fetching…' : ready || candidate ? 'Fetch latest' : result.last_error ? 'Retry fetch' : 'Fetch branch'}
              </Button>
              {candidate && <Button disabled={busy} onClick={() => result.status === 'pending' ? void run('adopt') : setConfirmation('adopt')}>
                <Check aria-hidden />{action === 'adopt' ? 'Applying…' : 'Use this commit'}
              </Button>}
            </>)}
        </DialogFooter>}
      </DialogContent>
    </Dialog>
    <AlertDialog open={confirmation !== null} onOpenChange={(open) => !open && setConfirmation(null)}>
      <AlertDialogContent>
        <AlertDialogHeader>
          <AlertDialogTitle>{confirmation === 'adopt' ? 'Replace the workspace base?' : 'Disconnect repository?'}</AlertDialogTitle>
          <AlertDialogDescription className="break-words">
            {confirmation === 'adopt' ? <>The branch history changed. Replace the current base with <Code className="break-all">{candidate}</Code> for new sessions?</>
              : <>The workspace becomes local-only. Members can push its base branch again. Revoke any deploy key at the Git host separately.</>}
          </AlertDialogDescription>
        </AlertDialogHeader>
        <AlertDialogFooter>
          <AlertDialogCancel>Cancel</AlertDialogCancel>
          <AlertDialogAction onClick={() => { if (confirmation) void run(confirmation) }} disabled={busy}>
            {confirmation === 'adopt' ? 'Replace base' : 'Disconnect'}
          </AlertDialogAction>
        </AlertDialogFooter>
      </AlertDialogContent>
    </AlertDialog>
  </>
}
