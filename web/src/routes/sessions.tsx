import { useEffect, useState } from 'react'
import { useShallow } from 'zustand/react/shallow'
import { ChartGantt, List } from '@/components/icons'
import { OwnerFilter } from '@/components/owner-filter'
import { SessionCleanup } from '@/components/session-cleanup'
import { SidebarRuns } from '@/components/shell/sidebar-runs'
import { WaitingLaunches } from '@/components/waiting-launch'
import { Button } from '@/components/ui/button'
import { Callout } from '@/components/ui/callout'
import { PageBody } from '@/components/ui/page-body'
import { RadioPills, RadioPillsItem } from '@/components/ui/radio-pills'
import { Spinner } from '@/components/ui/spinner'
import { ViewHeader } from '@/components/view-header'
import { api } from '@/lib/api'
import { useIsMobile } from '@/lib/breakpoints'
import { message } from '@/lib/format'
import type { RunCleanupList } from '@/lib/types'
import { redirectRoute } from '@/lib/url-state'
import { agentDisplayNames, useAgentList } from '@/routes/agents/use-agents'
import { BoardLanes } from '@/routes/board/lanes/board-lanes'
import { byAttention, useAccountNeeds, useAttention, useMentions } from '@/routes/needs-you/attention'
import { registerRoute, type RouteProps } from '@/routes/registry'
import { useStore } from '@/store'
import { cleanupAccess } from '@/store/hooks'

function Sessions({ params }: RouteProps) {
  const access = useStore(useShallow(cleanupAccess))
  const ready = useStore((s) => s.hydrated && s.staleSince === null)
  if (params.view === 'cleanup') {
    if (!ready) return null
    if (access) return <CleanupPage key={access.identity} {...access} />
  }
  return <SessionsList />
}

function CleanupPage({ identity, canDelete }: { identity: string; canDelete: boolean }) {
  const [list, setList] = useState<RunCleanupList>()
  const [error, setError] = useState<string>()
  const [turn, setTurn] = useState(0)
  const refresh = () => {
    setList(undefined)
    setError(undefined)
    setTurn((n) => n + 1)
  }
  useEffect(() => {
    const stop = new AbortController()
    void api.runCleanupList(stop.signal).then(
      (result) => { if (!stop.signal.aborted) setList(result) },
      (reason) => { if (!stop.signal.aborted) setError(message(reason)) },
    )
    return () => stop.abort()
  }, [turn])

  const remove = async (review: string, ids: string[]) => {
    if (!canDelete || identity !== cleanupAccess(useStore.getState())?.identity) return
    try {
      await api.runCleanupDelete(review, ids)
    } catch (reason) {
      setError(message(reason))
      return
    }
    const current = useStore.getState()
    if (identity !== cleanupAccess(current)?.identity) return
    for (const id of ids) current.removeRun(id)
    refresh()
  }

  return (
    <div className="flex h-full min-w-0 flex-col">
      <ViewHeader title="All workspaces" />
      <div className="min-h-0 flex-1 overflow-y-auto md:[scrollbar-gutter:stable_both-edges]">
        <PageBody width="settings">
          {error !== undefined ? (
            <Callout role="alert" tone="failed" actions={<Button variant="secondary" onClick={refresh}>Retry</Button>}>{error}</Callout>
          ) : list ? (
            <SessionCleanup
              {...list}
              estimate={(selection) => api.runCleanupEstimate(list.revision, selection)}
              onConfirm={canDelete ? remove : undefined}
              onRefresh={refresh}
            />
          ) : <Spinner label="Loading sessions" />}
        </PageBody>
      </div>
    </div>
  )
}

/** The phone's session list or lanes; a wider window has the same list in its sidebar. */
function SessionsList() {
  const mobile = useIsMobile()
  const items = useAttention((s) => s.items)
  const { merges } = useAccountNeeds()
  const mentions = useMentions()
  const lanes = useStore((s) => s.sessionsLanes)
  useEffect(() => {
    if (!mobile) redirectRoute(useStore, { name: 'board', params: {} })
  }, [mobile])
  if (!mobile) return null
  return (
    <div className="flex h-full min-w-0 flex-col">
      <ViewHeader title="Sessions" titleAdornment={<SessionsViewSwitch />} actions={<OwnerFilter />} />
      {lanes ? <SessionLanes /> : (
        <div className="flex min-h-0 min-w-0 flex-1 flex-col pt-2">
          <div className="px-2.5 pb-2 empty:hidden">
            <WaitingLaunches />
          </div>
          <div className="flex min-h-0 flex-1 flex-col px-2.5">
            <SidebarRuns regroup={(groups) => byAttention(groups, items, merges.length + mentions.length)} />
          </div>
        </div>
      )}
    </div>
  )
}

function SessionsViewSwitch() {
  const lanes = useStore((s) => s.sessionsLanes)
  const setLanes = useStore((s) => s.setSessionsLanes)
  return (
    <RadioPills aria-label="Sessions view" value={lanes ? 'lanes' : 'list'} onValueChange={(value) => setLanes(value === 'lanes')}>
      <RadioPillsItem value="list"><List aria-hidden />List</RadioPillsItem>
      <RadioPillsItem value="lanes"><ChartGantt aria-hidden />Lanes</RadioPillsItem>
    </RadioPills>
  )
}

function SessionLanes() {
  const { agents } = useAgentList()
  return <BoardLanes agentNames={agentDisplayNames(agents)} />
}

registerRoute('sessions', Sessions)
