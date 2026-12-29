import { useCallback, useRef, useState, type ReactNode } from 'react'
import { ChevronRight, GitBranch, Monitor } from '@/components/icons'
import { PublishDestination } from '@/components/publish-destination'
import { Button } from '@/components/ui/button'
import { Code } from '@/components/ui/code'
import { api, type Api } from '@/lib/api'
import type { Workspace, WorkspaceMirrorResult } from '@/lib/types'
import { actionRow } from '@/routes/onboarding/layout'
import { useSourceCheck } from '@/components/use-source-check'
import { RepoStep } from '@/routes/onboarding/repo-step'
import { OnboardingSourceOption } from '@/routes/onboarding/source-option'
import { useStore } from '@/store'
import { androidGateway, type Capability } from '@/lib/capability'
import { useIsWorkspaceAdmin } from '@/store/hooks'

type WorkspaceRepositoryProps = {
  client?: Api
  caps: Capability
  workspace: Workspace
  initialLocal?: boolean
  onLocalChange?: (local: boolean) => void
  back?: ReactNode
  onNext?: () => void
  /** Shown above the Continue row. */
  children?: ReactNode
}

export function WorkspaceRepository({ client = api, caps, workspace, initialLocal = false, onLocalChange, back, onNext, children }: WorkspaceRepositoryProps) {
  const identity = useStore((state) => state.identityKey)
  const epoch = useStore((state) => state.connectionEpoch)
  const isAdmin = useIsWorkspaceAdmin(workspace.id)
  const [local, setLocal] = useState(initialLocal)
  const canReadSource = caps.hasMethod('workspace.mirror.status')
  const context = JSON.stringify([identity, epoch, workspace.id, canReadSource, isAdmin])
  const scope = useRef({ context, client, generation: 0 })
  if (scope.current.context !== context || scope.current.client !== client) {
    scope.current = { context, client, generation: scope.current.generation + 1 }
  }
  const generation = scope.current.generation
  const [ownership, setOwnership] = useState<{ generation: number; status: WorkspaceMirrorResult } | null>(null)
  const source = ownership?.generation === generation ? ownership.status : null
  const onStatusChange = useCallback((status: WorkspaceMirrorResult | null) => {
    if (scope.current.generation === generation) setOwnership(status && { generation, status })
  }, [generation])

  const packaged = androidGateway(caps)
  // Only onboarding checks the base; the settings page reads nothing extra.
  const base = useSourceCheck(client, onNext ? workspace.id : undefined, caps)
  const verified = source?.enabled ? source.status === 'ready' && !!source.accepted_commit : base.checked && base.error === null && caps.hasMethod('files.tree')

  return <section aria-label="Workspace repository" className="flex min-w-0 flex-col gap-4">
    {canReadSource ? <OnboardingSourceOption
      key={generation}
      client={client}
      workspaceID={workspace.id}
      canManageSource={isAdmin}
      githubAvailable={caps.hasMethod('github.oauth.start') && caps.hasMethod('github.repositories.list')}
      onStatusChange={onStatusChange}
    /> : <p className="text-ui-sm text-muted">This gateway cannot check the repository source. You can link a clone, but base pushes are unavailable.</p>}
    {!source?.enabled && <p className="flex min-w-0 items-center gap-1.5 text-ui-sm text-muted"><GitBranch aria-hidden className="size-3.5 shrink-0" />Base branch <Code className="break-all">{workspace.base_branch}</Code></p>}
    <PublishDestination key={generation} client={client} workspace={workspace} editable={caps.hasMethod('workspace.origin')} source={source?.enabled ? source.source_url : undefined} />
    {!packaged && <div className="flex min-w-0 flex-col items-start gap-2 border-t border-seam pt-3">
      <div className="flex w-full items-center justify-between gap-2 max-sm:flex-col max-sm:items-start">
        <div className="min-w-0 flex-1 space-y-1">
          <h3 className="flex items-center gap-2 text-ui font-medium text-text"><Monitor aria-hidden className="size-4 text-muted" />Local clone</h3>
          {verified && !local && onNext && !source?.enabled && (
            <p className="text-ui-sm text-text"><Code>{workspace.base_branch}</Code> is ready on the server. You can continue without linking a local clone.</p>
          )}
          {!source?.enabled && base.treeError && <p className="text-ui-sm text-muted break-words">{base.treeError}</p>}
          <p className="text-ui-sm text-muted">{local && !source?.enabled
            ? <>Add an <Code>cloudfield</Code> remote without changing origin or your history.</>
            : 'Pull session branches to your computer.'}</p>
        </div>
        {!local && <Button size="sm" variant="secondary" onClick={() => { setLocal(true); onLocalChange?.(true) }}>Link local repository</Button>}
      </div>
      {local && <RepoStep client={client} caps={caps} workspace={workspace} mirrored={source?.enabled === true} sourcePending={source === null} baseMissing={!source?.enabled && base.missing} baseReady={verified} rechecking={base.checking} onRecheck={base.retry} extra={children} back={back} cancel={<Button size="sm" variant="secondary" onClick={() => { setLocal(false); onLocalChange?.(false) }}>Cancel</Button>} onNext={onNext ?? (() => { setLocal(false); onLocalChange?.(false) })} />}
    </div>}
    {(!local || packaged) && children}
    {!local && (onNext || back) && <div className={actionRow}>
      {back}
      {onNext && <Button onClick={onNext}>Continue<ChevronRight aria-hidden /></Button>}
    </div>}
  </section>
}
