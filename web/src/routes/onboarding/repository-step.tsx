import { type ReactNode, useCallback, useEffect, useRef, useState } from 'react'
import { FolderGit2 } from '@/components/icons'
import { Button } from '@/components/ui/button'
import { Callout } from '@/components/ui/callout'
import { Code } from '@/components/ui/code'
import { InsetList, InsetListItem } from '@/components/ui/inset-list'
import { Skeleton } from '@/components/ui/skeleton'
import { Spinner } from '@/components/ui/spinner'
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
  const choose = (next: Workspace, source?: 'local' | 'remote', accepted?: boolean) => {
    setChoosing(false)
    onChoose(next, source, accepted)
  }

  const identity = caps.hasMethod('member.git') && (
    <section aria-labelledby="repository-git-identity" className="flex flex-col gap-2 self-stretch border-t border-seam pt-4">
      <div className="flex items-baseline gap-2">
        <h3 id="repository-git-identity" className="text-ui font-medium text-text">Git identity</h3>
        <span className="text-ui-sm text-muted">Optional</span>
      </div>
      <GitIdentityForm key={draftOwner.current.generation} client={client} caps={caps} draft={identityDraft} />
    </section>
  )

  if (workspace && !choosing) {
    return (
      <Step
        label="Repository"
        title="Choose a repository"
        lead="A workspace is one repository and base branch, and the sessions started from it."
      >
        <div className="flex min-w-0 items-center gap-2 rounded-panel border border-seam px-3 py-2">
          <FolderGit2 aria-hidden className="size-4 shrink-0 text-muted" />
          <span className="min-w-0 truncate text-ui font-medium text-text">{workspace.name}</span>
          <Code>{workspace.base_branch}</Code>
          <span className="flex-1" />
          <Button size="sm" variant="ghost" aria-label="Choose another workspace" onClick={() => setChoosing(true)}>
            Change
          </Button>
        </div>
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
      lead="A workspace is one repository and base branch, and the sessions started from it."
      actions={(askAdmin || back) && (
        <>
          {askAdmin && <Button onClick={onNext}>Continue to Agent</Button>}
          {askAccess && (
            <Button variant="secondary" disabled={checking} aria-busy={checking || undefined} onClick={checkAgain}>
              {checking && <Spinner className="size-3 text-current" />}
              Check again
            </Button>
          )}
          {workspace && <Button variant="secondary" onClick={() => setChoosing(false)}>Keep {workspace.name}</Button>}
          {back}
        </>
      )}
    >
      {loading && <div className="h-16"><Skeleton className="size-full" /></div>}
      {error && (
        <Callout tone="failed" role="alert" actions={<Button size="sm" variant="secondary" onClick={() => void refetch()}>Retry workspace list</Button>}>
          {error}
        </Callout>
      )}
      {workspaces && workspaces.length > 0 && (
        <section aria-labelledby="repository-workspaces" className="flex min-w-0 flex-col gap-2">
          <h3 id="repository-workspaces" className="text-ui font-medium text-text">Your workspaces</h3>
          <InsetList>
            {workspaces.map((w) => (
              <InsetListItem key={w.id} className="gap-2">
                <FolderGit2 aria-hidden className="size-4 shrink-0 text-muted" />
                <span className="min-w-0 flex-1 truncate text-ui font-medium text-text">{w.name}</span>
                <Code>{w.base_branch}</Code>
                <Button size="sm" variant="secondary" aria-label={`Use ${w.name}`} onClick={() => choose(w)}>
                  Use
                </Button>
              </InsetListItem>
            ))}
          </InsetList>
        </section>
      )}
      {askAccess && (
        <Callout tone="needs-you" title="Ask for workspace access">
          Ask the workspace owner or a super admin to give you access. If the project is new, ask an admin to add it. You can set up an agent while you wait.
        </Callout>
      )}
      {askAdmin && !needsGrant && (
        <Callout tone="needs-you" title="Ask an admin to add a workspace">
          Only an admin can add a repository to this server. You can set up an agent in the meantime.
        </Callout>
      )}
      <WorkspaceCreate client={client} onCreated={choose} onRefresh={() => void refetch()} />
      {identity}
    </Step>
  )
}
