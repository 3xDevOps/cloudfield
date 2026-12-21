import { useCallback, useEffect, useMemo, useRef, useState, type Dispatch, type SetStateAction } from 'react'
import { useShallow } from 'zustand/react/shallow'
import { ChartColumn, Server } from '@/components/icons'
import { Button } from '@/components/ui/button'
import { Callout } from '@/components/ui/callout'
import { RadioPills, RadioPillsItem } from '@/components/ui/radio-pills'
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from '@/components/ui/select'
import { StatusMark } from '@/components/ui/status-dot'
import { Tabs, TabsContent, TabsList, TabsTrigger } from '@/components/ui/tabs'
import { ViewHeader } from '@/components/view-header'
import { api, ApiError, type Api } from '@/lib/api'
import { message } from '@/lib/format'
import { useConnectionProblem } from '@/components/shell/connection'
import type { InsightsParams, InsightsResult } from '@/lib/types'
import { cn, focusRingInset } from '@/lib/utils'
import { agentDisplayNames, useAgentList } from '@/routes/agents/use-agents'
import { Heatmap } from '@/routes/insights/heatmap'
import { SystemTab } from '@/routes/insights/system'
import { hasOutcomes, plural, rfc3339, weekRange, type SectionLoad } from '@/routes/insights/model'
import { Breakdown, FinishedList, Panel, StatsSection, Time, Usage } from '@/routes/insights/sections'
import { ranges, type RangeID } from '@/routes/insights/system/model'
import { registerRoute, type RouteProps } from '@/routes/registry'
import { useStore } from '@/store'
import { useCapability, usePageRoute } from '@/store/hooks'
import { useKept } from '@/store/kept'

const METHOD_NOT_FOUND = -32601
const all = '@all'

function WorkspaceSelect({ workspace, onWorkspace }: { workspace: string; onWorkspace: (id: string) => void }) {
  const workspaces = useStore(useShallow((s) => Object.values(s.workspaces)))
  if (workspaces.length < 2) return null
  return (
    <Select value={workspace || all} onValueChange={(value) => onWorkspace(value === all ? '' : value)}>
      <SelectTrigger aria-label="Workspace" className="h-7 w-40 max-w-full max-md:w-32">
        <SelectValue />
      </SelectTrigger>
      <SelectContent>
        <SelectItem value={all}>All workspaces</SelectItem>
        {workspaces.map((w) => <SelectItem key={w.id} value={w.id}>{w.name}</SelectItem>)}
      </SelectContent>
    </Select>
  )
}

function RangePicker({ range, onChange }: { range: RangeID; onChange: (range: RangeID) => void }) {
  return (
    <RadioPills value={range} onValueChange={(value) => onChange(value as RangeID)} aria-label="Time range">
      {ranges.map((r) => <RadioPillsItem key={r.id} value={r.id}>{r.id}</RadioPillsItem>)}
    </RadioPills>
  )
}

/** Reads one scope of the last seven days. Answers to an older request are dropped. */
type PRChecks = { checked: Set<string>; setErrors: Dispatch<SetStateAction<Record<string, string>>> }

function useScope(client: Api, scope: InsightsParams['scope'], workspace: string, timeZone: string, connection: string, prs: PRChecks, onPRChange: () => void) {
  const caps = useCapability()
  const [load, setLoad] = useKept<SectionLoad>(`insights:${scope}:${workspace}:${timeZone}`, { kind: 'loading' })
  const [rereadError, setRereadError] = useState('')
  const requestID = useRef(0)
  const started = useRef(0)
  const landed = useRef(0)
  const lastParams = useRef<InsightsParams | null>(null)

  // Reads again without clearing what is shown; the team's success rate moves when a pull request merges.
  // An answer older than one already shown is dropped, so reads that overlap never put stale numbers back.
  const reload = useCallback(async (id: number, params: InsightsParams) => {
    const n = ++started.current
    try {
      const fresh = await client.insightsGet(params)
      if (id === requestID.current && n > landed.current && hasOutcomes(fresh)) {
        landed.current = n
        setLoad({ kind: 'ready', result: fresh })
      }
    } catch (error) {
      if (id === requestID.current && n > landed.current) setRereadError(message(error))
    }
  }, [client, setLoad])

  const reread = useCallback(async () => {
    if (lastParams.current) await reload(requestID.current, lastParams.current)
  }, [reload])

  // A finished run's pull request stays open in the record until run.pr.status reads it again from GitHub.
  const refreshPRs = useCallback(async (id: number, result: InsightsResult, params: InsightsParams) => {
    let changed = false
    for (const run of result.recent.filter((r) => r.pr_state === 'open').slice(0, 10)) {
      if (id !== requestID.current) return
      if (prs.checked.has(run.run_id)) continue
      prs.checked.add(run.run_id)
      try {
        const status = await client.runPRStatus({ run_id: run.run_id })
        if (status.error) prs.setErrors((errors) => ({ ...errors, [run.run_id]: status.error! }))
        if (status.pull_request && status.pull_request.state !== run.pr_state) changed = true
      } catch (error) {
        prs.setErrors((errors) => ({ ...errors, [run.run_id]: message(error) }))
      }
    }
    if (!changed || id !== requestID.current) return
    onPRChange()
    await reload(id, params)
  }, [client, prs, onPRChange, reload])

  const read = useCallback(async () => {
    const id = ++requestID.current
    const { from, to } = weekRange(new Date())
    // The last answer stays on screen while this one is read.
    setLoad((current) => (current.kind === 'ready' ? current : { kind: 'loading' }))
    setRereadError('')
    const params = { workspace_id: workspace, scope, from: rfc3339(from), to: rfc3339(to), time_zone: timeZone }
    lastParams.current = params
    const n = ++started.current
    try {
      const result = await client.insightsGet(params)
      if (id !== requestID.current) return
      if (!hasOutcomes(result)) {
        if (n > landed.current) setLoad({ kind: 'unsupported' })
        return
      }
      if (n > landed.current) {
        landed.current = n
        setLoad({ kind: 'ready', result })
      }
      if (caps.hasMethod('run.pr.status')) void refreshPRs(id, result, params)
    } catch (error) {
      if (id !== requestID.current || n < landed.current) return
      setLoad(error instanceof ApiError && (error.status === 404 || error.code === METHOD_NOT_FOUND) ? { kind: 'unsupported' } : { kind: 'failed', message: message(error) })
    }
  }, [client, workspace, scope, timeZone, caps, refreshPRs, setLoad])

  useEffect(() => {
    if (connection === 'live') void read()
  }, [connection, read])

  return { load, read, reread, rereadError }
}

export function InsightsRoute({ client = api }: RouteProps & { client?: Api }) {
  const connection = useStore((s) => s.connection)
  const activeWorkspace = useStore((s) => s.activeWorkspace)
  const workspaceNames = useStore(useShallow((s) => Object.fromEntries(Object.values(s.workspaces).map((w) => [w.id, w.name]))))
  const { agents } = useAgentList(client)
  const agentNames = useMemo(() => agentDisplayNames(agents), [agents])
  const [picked, setWorkspace] = useState<string | null>(null)
  const workspace = picked ?? activeWorkspace
  const resolvedZone = Intl.DateTimeFormat().resolvedOptions().timeZone
  const timeZone = resolvedZone && resolvedZone !== 'Etc/Unknown' ? resolvedZone : ''
  const problem = useConnectionProblem()
  const navigate = useStore((s) => s.navigate)
  const tab = usePageRoute((route) => route.params.tab) === 'system' ? 'system' : 'activity'
  const [prErrors, setPRErrors] = useState<Record<string, string>>({})
  const checked = useRef(new Set<string>()).current
  const prs = useMemo(() => ({ checked, setErrors: setPRErrors }), [])
  useEffect(() => {
    checked.clear()
    setPRErrors({})
  }, [workspace, connection, checked])
  const mineReread = useRef<() => void>(() => {})
  const teamReread = useRef<() => void>(() => {})
  const rereadMine = useCallback(() => mineReread.current(), [])
  const rereadTeam = useCallback(() => teamReread.current(), [])
  const mine = useScope(client, 'mine', workspace, timeZone, connection, prs, rereadTeam)
  const team = useScope(client, 'everyone', workspace, timeZone, connection, prs, rereadMine)
  mineReread.current = () => void mine.reread()
  teamReread.current = () => void team.reread()
  const waiting = mine.load.kind === 'loading' && connection !== 'live'
  const [range, setRange] = useState<RangeID>('15m')
  return (
    <Tabs value={tab} onValueChange={(value) => navigate('insights', value === 'system' ? { tab: 'system' } : {})} asChild>
      <div className="flex h-full min-w-0 flex-col">
        <ViewHeader
          title="Insights"
          titleAdornment={
            <TabsList look="segmented" aria-label="Insights view">
              <TabsTrigger value="activity"><ChartColumn /><span className="max-md:sr-only">Activity</span></TabsTrigger>
              <TabsTrigger value="system"><Server /><span className="max-md:sr-only">System</span></TabsTrigger>
            </TabsList>
          }
          actions={tab === 'activity' ? <WorkspaceSelect workspace={workspace} onWorkspace={setWorkspace} /> : <RangePicker range={range} onChange={setRange} />}
        />
        <div className={cn(focusRingInset, 'min-h-0 flex-1 overflow-y-auto [scrollbar-gutter:stable_both-edges]')}>
          <div className="@container/insights mx-auto flex w-full max-w-260 min-w-0 flex-col gap-8 px-4 pt-6 pb-12 sm:px-6 md:pt-12">
            <p aria-hidden className="text-page-title text-text max-md:hidden">Insights</p>
            <TabsContent value="activity" className="flex min-w-0 flex-col gap-8">
              <div className="flex min-w-0 flex-col gap-3 empty:hidden">
                {waiting && (
                  <Callout tone="neutral" role="status">{problem ?? 'Connecting'}. Insights load once the server connection is live.</Callout>
                )}
                {mine.load.kind === 'unsupported' && (
                  <Callout tone="neutral" role="status">This server does not report insights. Update the server to see them.</Callout>
                )}
                {mine.load.kind === 'ready' && mine.rereadError && (
                  <Callout tone="warning" role="status">A pull request changed state, but reading Insights again failed: {mine.rereadError}</Callout>
                )}
                {timeZone === '' && mine.load.kind === 'ready' && (
                  <p className="text-ui-sm text-muted">This browser reports no time zone, so days are counted in UTC.</p>
                )}
                {mine.load.kind === 'ready' && mine.load.result.needs_you > 0 && (
                  <Button variant="secondary" size="sm" className="self-start" onClick={() => navigate('board')}>
                    <StatusMark tone="needs-you" size={12} />
                    {plural(mine.load.result.needs_you, 'session')} {mine.load.result.needs_you === 1 ? 'needs' : 'need'} you
                  </Button>
                )}
              </div>
              {mine.load.kind !== 'unsupported' && <>
              <StatsSection title="My statistics" load={waiting ? { kind: 'loading' } : mine.load} onRetry={() => void mine.read()} team={false} agentNames={agentNames} />
              <StatsSection title="Team statistics" load={waiting ? { kind: 'loading' } : team.load} onRetry={() => void team.read()} team agentNames={agentNames} />
              </>}
              {mine.load.kind === 'ready' && (
                <Details
                  result={mine.load.result}
                  workspaceOf={(id) => mine.load.kind === 'ready' ? mine.load.result.by_workspace.find((w) => w.workspace_id === id)?.name ?? workspaceNames[id] ?? id : id}
                  agentNames={agentNames}
                  prErrors={prErrors}
                />
              )}
            </TabsContent>
            <TabsContent value="system">
              <SystemTab client={client} range={range} />
            </TabsContent>
          </div>
        </div>
      </div>
    </Tabs>
  )
}

function Details({
  result,
  workspaceOf,
  agentNames,
  prErrors,
}: {
  result: InsightsResult
  workspaceOf: (id: string) => string
  agentNames: Record<string, string>
  prErrors: Record<string, string>
}) {
  const heatmap = result.heatmap.some((d) => d.runs > 0)
  return (
    <div className="flex min-w-0 flex-col gap-4">
      <p className="text-ui-sm text-muted">The sections below cover only your sessions in the last 7 days.</p>
      <FinishedList runs={result.recent} workspaceOf={workspaceOf} agentNames={agentNames} prErrors={prErrors} />
      <div className={cn('grid min-w-0 grid-cols-1 gap-4', heatmap && '@min-[64rem]/insights:grid-cols-[auto_minmax(0,1fr)]')}>
        {heatmap && (
          <Panel title="Last 26 weeks">
            <Heatmap days={result.heatmap} />
          </Panel>
        )}
        <Time result={result} />
      </div>
      <Breakdown result={result} agentNames={agentNames} />
      <Usage result={result} />
    </div>
  )
}

registerRoute('insights', InsightsRoute)
