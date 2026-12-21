import { useCallback, useEffect, useMemo, useRef, useState } from 'react'
import { ArrowRight, Plus, Settings, Users } from '@/components/icons'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import { Callout } from '@/components/ui/callout'
import { PageBody } from '@/components/ui/page-body'
import { ProgressBar } from '@/components/ui/progress-bar'
import { Skeleton } from '@/components/ui/skeleton'
import { WorkspaceIcon } from '@/components/ui/workspace-icon'
import { ViewHeader } from '@/components/view-header'
import { WorkspaceCreate } from '@/components/workspace-create'
import { api, type Api } from '@/lib/api'
import { useDelayed } from '@/lib/hooks'
import { message, money } from '@/lib/format'
import type { BudgetReport, Workspace } from '@/lib/types'
import { cn, focusRingInset } from '@/lib/utils'
import { WorkspaceAccessDialog } from '@/routes/workspaces/access-dialog'
import { registerRoute, type RouteProps } from '@/routes/registry'
import { isAdminRole } from '@/lib/permissions'
import { sameIdentity, useStore } from '@/store'
import { useCapability, useIsAdmin, useIsSuperAdmin, useSelfRole, useWorkspaceAccessServer } from '@/store/hooks'

// The head and every row share the card's columns, so Budget lines up however wide a row's buttons are.
const columns = '@min-[44rem]:col-span-3 @min-[44rem]:grid @min-[44rem]:grid-cols-subgrid @min-[44rem]:items-center @min-[44rem]:gap-x-4'

function Budget({ report }: { report?: BudgetReport }) {
  // Unread, or the read failed: an empty cell, never a false No budget.
  if (!report) return null
  if (!report.budget) return <span className="text-icon-faint">No budget</span>
  const { limit_usd: limit } = report.budget
  return (
    <span className="flex min-w-0 flex-col gap-1.5">
      <span className="truncate tabular-nums">
        {money.format(report.spend.cost_usd)}{report.advisory && '+'} of {money.format(limit)}
      </span>
      <ProgressBar value={report.spend.cost_usd} max={limit} className="w-full max-w-36"
        fillClassName={report.state === 'exceeded' ? 'bg-state-failed' : report.state === 'warn' ? 'bg-state-warning' : 'bg-icon-faint'} />
    </span>
  )
}

export function WorkspacesRoute({ client = api }: RouteProps & { client?: Api }) {
  const caps = useCapability()
  const isAdmin = useIsAdmin()
  const selfRole = useSelfRole()
  const superAdmin = useIsSuperAdmin()
  const scoped = useWorkspaceAccessServer()
  const members = useStore((s) => s.members)
  const budgets = useStore((s) => s.budgets)
  const canAdd = isAdmin && (caps.hasMethod('workspace.add') || caps.hasMethod('workspace.import'))
  const navigate = useStore((s) => s.navigate)
  const active = useStore((s) => s.activeWorkspace)
  const workspaceMap = useStore((s) => s.workspaces)
  const workspaces = useMemo(() => Object.values(workspaceMap), [workspaceMap])
  const [loaded, setLoaded] = useState(useStore.getState().hydrated)
  const [adding, setAdding] = useState(false)
  const [accessing, setAccessing] = useState<Workspace | null>(null)
  const [error, setError] = useState<string | null>(null)
  const [membersError, setMembersError] = useState<string | null>(null)
  const loading = useDelayed(!loaded && error === null)
  const fetchVersion = useRef(0)

  const refetch = useCallback(async () => {
    const version = ++fetchVersion.current
    setError(null)
    try {
      const same = sameIdentity()
      const fresh = await client.workspaceListFull()
      if (version !== fetchVersion.current || !same()) return
      useStore.getState().setWorkspaces(fresh)
      setLoaded(true)
    } catch (err) {
      if (version === fetchVersion.current) setError(message(err))
    }
  }, [client])

  useEffect(() => {
    if (!caps.hasMethod('member.list')) return
    const { readMembers, setMemberList } = useStore.getState()
    const same = sameIdentity()
    setMembersError(null)
    readMembers(client.memberList()).then(
      (list) => same() && setMemberList(list),
      (err: unknown) => same() && setMembersError(`Could not list members: ${message(err)}`),
    )
  }, [caps, client])

  // A read answered for an identity that has since changed is dropped, so the new identity reads again.
  const identity = useStore((s) => s.identityKey)
  useEffect(() => {
    void refetch()
    return () => { fetchVersion.current += 1 }
  }, [refetch, identity])

  const administers = (workspace: Workspace) => isAdminRole(workspace.role ?? selfRole)
  const selfID = useStore((s) => s.info?.member.id)
  const ownerOf = (workspace: Workspace) => {
    const id = workspace.owner_member_id
    if (!id) return ''
    return id === selfID ? 'you own it' : `${members[id]?.display_name ?? id} owns it`
  }

  const open = (workspace: Workspace) => {
    useStore.getState().setActiveWorkspace(workspace.id)
    navigate('board')
  }

  const empty = loaded && workspaces.length === 0
  // Sticky, so the form outlives the first workspace it creates: an import
  // still shows its outcome and deploy key after the list stops being empty.
  if (empty && canAdd && !adding) setAdding(true)
  const showCreate = canAdd && adding

  return (
    <div className="flex h-full min-h-0 min-w-0 flex-col">
      <ViewHeader
        title="Manage workspaces"
        actions={canAdd && !empty && (
          <Button size="sm" variant={adding ? 'secondary' : 'primary'} aria-expanded={adding} onClick={() => setAdding((v) => !v)}>
            {!adding && <Plus aria-hidden />}
            {adding ? 'Cancel' : 'Add workspace'}
          </Button>
        )}
      />
      <div className="min-h-0 flex-1 overflow-y-auto md:[scrollbar-gutter:stable_both-edges]">
        <PageBody className="@container gap-6 md:pt-12">
          <div className="flex min-w-0 flex-col gap-1.5">
            <p aria-hidden className="text-page-title text-text max-md:hidden">Manage workspaces</p>
            <p className="max-w-145 text-ui text-muted">A workspace is a repository and the base branch sessions start from. The sidebar shows one at a time.</p>
          </div>
          {showCreate && (
            <div className="rounded-card bg-canvas p-4 shadow-card">
              <WorkspaceCreate client={client} onRefresh={() => void refetch()} onCreated={(workspace, source) => {
                useStore.getState().upsertWorkspace(workspace)
                setAdding(false)
                navigate('workspace', { workspaceId: workspace.id, repository: source })
              }} />
            </div>
          )}
          {membersError && <Callout tone="failed" role="alert">{membersError}</Callout>}
          {error && (
            <Callout tone="failed" role="alert" actions={<Button size="sm" variant="secondary" onClick={() => void refetch()}>Retry</Button>}>
              {error}
            </Callout>
          )}
          <section aria-label="Workspaces" className="flex min-w-0 flex-col overflow-hidden rounded-card bg-canvas shadow-card @min-[44rem]:grid @min-[44rem]:grid-cols-[minmax(220px,1fr)_168px_auto] @min-[44rem]:gap-x-4">
            <div className={cn(columns, 'flex h-9 items-center border-b border-seam pr-2.5 pl-3.5 text-ui-sm text-icon-faint')}>
              <h2 className="text-ui-sm font-normal">{loaded ? `${workspaces.length} ${workspaces.length === 1 ? 'workspace' : 'workspaces'}` : 'Workspaces'}</h2>
              <span className="@max-[44rem]:hidden">Budget</span>
            </div>
            {loading && (
              <div role="status" aria-label="Loading workspaces" className="flex flex-col gap-1 p-2 @min-[44rem]:col-span-3">
                {[0, 1, 2].map((row) => <Skeleton key={row} className="h-11" />)}
              </div>
            )}
            {empty && <p className="px-3.5 py-6 text-center text-ui text-muted @min-[44rem]:col-span-3">{canAdd ? 'No workspaces yet. Add the first one above.' : 'No workspaces yet. An admin adds the first one.'}</p>}
            {loaded && workspaces.length > 0 && (
              <ul aria-label="Workspace list" className={cn(columns, 'flex min-w-0 flex-col py-1')}>
                {workspaces.map((workspace) => (
                  <li key={workspace.id} data-flow className={cn(columns, focusRingInset, 'flex min-w-0 flex-wrap items-center gap-x-3 gap-y-2 py-2.5 pr-2.5 pl-3.5 transition-colors hover:bg-hover motion-reduce:transition-none @min-[44rem]:min-h-13.5 @min-[44rem]:py-1.5')}>
                    <span className="flex min-w-0 flex-[1_1_14rem] items-center gap-3">
                      <WorkspaceIcon workspace={workspace} className="size-7.5 rounded-control text-ui" />
                      <span className="flex min-w-0 flex-col">
                        <span className="flex min-w-0 items-center gap-2">
                          <span className="min-w-0 truncate text-ui font-medium text-text">{workspace.name}</span>
                          {workspace.id === active && <Badge>Current</Badge>}
                        </span>
                        <span className="truncate text-ui-sm text-icon-faint">
                          {[workspace.base_branch && `on ${workspace.base_branch}`, ownerOf(workspace)].filter(Boolean).join(', ')}
                        </span>
                      </span>
                    </span>
                    <span className="min-w-0 text-ui-sm text-muted @max-[44rem]:hidden"><Budget report={budgets[workspace.id]} /></span>
                    <span className="flex shrink-0 items-center justify-end gap-1.5 @max-[44rem]:w-full @max-[44rem]:pl-10.5">
                      {scoped && administers(workspace) && caps.hasMethod('workspace.access.list') && (
                        <Button size="sm" variant="ghost" aria-label={`Access to ${workspace.name}`} onClick={() => setAccessing(workspace)}>
                          <Users aria-hidden />
                          Access…
                        </Button>
                      )}
                      <Button size="sm" variant="secondary" aria-label={`Settings for ${workspace.name}`} onClick={() => navigate('workspace', { workspaceId: workspace.id })}>
                        <Settings aria-hidden />
                        Settings
                      </Button>
                      <Button size="sm" variant="ghost" aria-label={`Open ${workspace.name}`} onClick={() => open(workspace)}>
                        Open
                        <ArrowRight aria-hidden />
                      </Button>
                    </span>
                  </li>
                ))}
              </ul>
            )}
          </section>
        </PageBody>
      </div>
      {accessing && (
        <WorkspaceAccessDialog
          workspaceID={accessing.id}
          client={client}
          onClose={() => setAccessing(null)}
          canChangeOwner={superAdmin && caps.hasMethod('workspace.owner.set')}
        />
      )}
    </div>
  )
}

registerRoute('workspaces', WorkspacesRoute)
