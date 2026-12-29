import { type ReactNode, useCallback, useEffect, useRef, useState } from 'react'
import { GitHubConnection, linkedGitHubSetup, supportsGitHubOAuth } from '@/components/github-connection'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import { Callout } from '@/components/ui/callout'
import { Code } from '@/components/ui/code'
import { ChevronRight, RefreshCw } from '@/components/icons'
import { InsetList, InsetListItem } from '@/components/ui/inset-list'
import { Skeleton } from '@/components/ui/skeleton'
import { WorkspaceIcon } from '@/components/ui/workspace-icon'
import { WorkspaceCreate } from '@/components/workspace-create'
import { WorkspaceRepository } from '@/components/workspace-repository'
import type { Api } from '@/lib/api'
import { message } from '@/lib/format'
import { useDelayed } from '@/lib/hooks'
import type { Workspace } from '@/lib/types'
import { GitIdentityForm, type IdentityDraft } from '@/routes/onboarding/git-identity'
import { Step } from '@/routes/onboarding/layout'
import { useStore } from '@/store'
import type { Capability } from '@/lib/capability'
import { useIsAdmin, waitsForGrant } from '@/store/hooks'

export function RepositoryStep({
  client,
  caps,
  workspace,
  local,
  onChoose,
  onLocalChange,
  back,
  onNext,
}: {
  client: Api
  caps: Capability
  workspace: Workspace | null
  local: boolean
  onChoose: (workspace: Workspace, source?: 'local' | 'remote', accepted?: boolean) => void
  onLocalChange: (local: boolean) => void
  back?: ReactNode
  onNext: () => void
}) {
  const isAdmin = useIsAdmin()
  const needsGrant = useStore((s) => waitsForGrant(s.info))
  const afterSignIn = useStore(linkedGitHubSetup)
  const [workspaces, setWorkspaces] = useState<Workspace[] | null>(null)
  const [error, setError] = useState<string | null>(null)
  const [checking, setChecking] = useState(false)
  const [choosing, setChoosing] = useState(workspace === null)
  const fetchVersion = useRef(0)
  // The form moves with the clone choice, which remounts it. A typed draft belongs to one member: the step renders
  // before hydration names the first one, so only a change from one known member to another drops it.
  const identityDraft = useRef<IdentityDraft | null>(null)
  const identityKey = useStore((s) => s.identityKey)
  const draftOwner = useRef({ member: identityKey, generation: 0 })
  if (identityKey !== null && identityKey !== draftOwner.current.member) {
    const switched = draftOwner.current.member !== null
    if (switched) identityDraft.current = null
    draftOwner.current = { member: identityKey, generation: draftOwner.current.generation + (switched ? 1 : 0) }
  }

  const refetch = useCallback(() => {
    const version = ++fetchVersion.current
    setError(null)
    return client.workspaceListFull().then((list) => {
      if (version !== fetchVersion.current) return
      setWorkspaces(list)
      useStore.getState().setWorkspaces(list)
    }).catch((err) => { if (version === fetchVersion.current) setError(message(err)) })
  }, [client])

  const checkAgain = () => {
    setChecking(true)
    void refetch().finally(() => setChecking(false))
  }

  useEffect(() => {
    void refetch()
    return () => { fetchVersion.current += 1 }
  }, [refetch])

  const loading = useDelayed(workspaces === null && error === null)
  const canAdd = isAdmin && (caps.hasMethod('workspace.add') || caps.hasMethod('workspace.import'))
  const askAdmin = workspaces?.length === 0 && !canAdd
  const askAccess = askAdmin && needsGrant && error === null
  // A grant reaches the store through member.access; this step keeps its own list.
  const granted = useStore((s) => Object.keys(s.workspaces).length > 0)
  useEffect(() => {
    if (askAccess && granted) void refetch()
  }, [askAccess, granted, refetch])
  const lead = 'A workspace is a repository and the base branch sessions start from.'
  const choose = (next: Workspace, source?: 'local' | 'remote', accepted?: boolean) => {
    setChoosing(false)
    onChoose(next, source, accepted)
  }

  const identity = caps.hasMethod('member.git') && (
    <section aria-labelledby="repository-git-identity" className="flex flex-col gap-3 self-stretch border-t border-seam pt-3">
      <div className="flex items-center gap-2">
        <h3 id="repository-git-identity" className="text-title text-text">Git identity</h3>
        <Badge>Optional</Badge>
      </div>
      <GitIdentityForm key={draftOwner.current.generation} client={client} caps={caps} draft={identityDraft} />
    </section>
  )

  if (workspace && !choosing) {
    return (
      <Step label="Repository" title="Choose a repository" lead={lead}>
        <InsetList aria-label="Workspace in use">
          <InsetListItem>
            <WorkspaceIcon workspace={workspace} className="size-6 rounded-control-sm" />
            <span className="flex min-w-0 flex-1 flex-wrap items-center gap-x-2 gap-y-0.5">
              <span className="min-w-0 truncate text-ui font-medium text-text">{workspace.name}</span>
              <Code className="min-w-0 truncate">{workspace.base_branch}</Code>
            </span>
            <Badge>In use</Badge>
            <Button size="sm" variant="ghost" aria-label="Choose another workspace" onClick={() => setChoosing(true)}>
              Change
            </Button>
          </InsetListItem>
        </InsetList>
        <WorkspaceRepository
          key={workspace.id}
          client={client}
          caps={caps}
          workspace={workspace}
          back={back}
          initialLocal={local}
          onNext={onNext}
          onLocalChange={onLocalChange}
        >
          {identity}
        </WorkspaceRepository>
      </Step>
    )
  }

  return (
    <Step
      label="Repository"
      title="Choose a repository"
      lead={lead}
      actions={(askAdmin || back) && (
        <>
          {back}
          {askAccess && (
            <Button variant="secondary" busy={checking} disabled={checking} onClick={checkAgain}>
              <RefreshCw aria-hidden />
              Check again
            </Button>
          )}
          {workspace && <Button variant="secondary" className="max-w-full min-w-0" onClick={() => setChoosing(false)}><span className="truncate">Keep {workspace.name}</span></Button>}
          {askAdmin && <Button onClick={onNext}>Continue to Agent<ChevronRight aria-hidden /></Button>}
        </>
      )}
    >
      {loading && (
        <InsetList aria-hidden>
          {[0, 1].map((n) => (
            <InsetListItem key={n}>
              <Skeleton className="size-6 rounded-control-sm" />
              <Skeleton className="h-2.5 w-2/5 rounded-full" />
            </InsetListItem>
          ))}
        </InsetList>
      )}
      {error && (
        <Callout tone="failed" role="alert" actions={<Button size="sm" variant="secondary" onClick={() => void refetch()}>Retry workspace list</Button>}>
          {error}
        </Callout>
      )}
      {afterSignIn && supportsGitHubOAuth(caps) && (
        <div className="flex min-w-0 flex-col gap-2 rounded-card bg-canvas p-3.5 shadow-card">
          <h3 className="text-title text-text">GitHub access</h3>
          <GitHubConnection client={client} afterSignIn />
        </div>
      )}
      {workspaces && workspaces.length > 0 && (
        <section aria-labelledby="repository-workspaces" className="flex min-w-0 flex-col gap-3">
          <h3 id="repository-workspaces" className="flex items-baseline gap-2 text-title text-text">
            Your workspaces
            <span className="text-ui-sm font-normal text-muted tabular-nums">{workspaces.length}</span>
          </h3>
          <InsetList>
            {workspaces.map((w) => (
              <InsetListItem key={w.id}>
                <WorkspaceIcon workspace={w} className="size-6 rounded-control-sm" />
                <span className="flex min-w-0 flex-1 flex-wrap items-center gap-x-2 gap-y-0.5">
                  <span className="min-w-0 truncate text-ui font-medium text-text">{w.name}</span>
                  <Code className="min-w-0 truncate">{w.base_branch}</Code>
                </span>
                <Button size="sm" variant="secondary" aria-label={`Use ${w.name}`} onClick={() => choose(w)}>
                  Use
                </Button>
              </InsetListItem>
            ))}
          </InsetList>
        </section>
      )}
      {askAccess && (
        <Callout tone="neutral" title="Ask for workspace access">
          The workspace owner or a super admin can give it. Set up an agent while you wait.
        </Callout>
      )}
      {askAdmin && !needsGrant && (
        <Callout tone="neutral" title="Ask an admin to add a workspace">
          Only an admin can add a repository to this server. You can set up an agent in the meantime.
        </Callout>
      )}
      <WorkspaceCreate client={client} onCreated={choose} onRefresh={() => void refetch()} />
      {identity}
    </Step>
  )
}
