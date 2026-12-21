import { useEffect, useState } from 'react'
import { Linear } from '@/components/icons'
import { Badge } from '@/components/ui/badge'
import { Button, buttonVariants } from '@/components/ui/button'
import { Callout } from '@/components/ui/callout'
import { EmptyState } from '@/components/ui/empty-state'
import { SearchField } from '@/components/ui/input'
import { PageBody } from '@/components/ui/page-body'
import { RelativeTime } from '@/components/ui/relative-time'
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from '@/components/ui/select'
import { Skeleton } from '@/components/ui/skeleton'
import { StatusMark } from '@/components/ui/status-dot'
import { ViewHeader } from '@/components/view-header'
import { api, type Api } from '@/lib/api'
import { message } from '@/lib/format'
import { useDelayed } from '@/lib/hooks'
import { cn } from '@/lib/utils'
import type { LinearIssue, LinearTeam } from '@/lib/types'
import { canonicalIssueURL, linearTask } from '@/routes/linear/issues'
import { LinearStatusIcon } from '@/routes/linear/status-icon'
import { registerRoute, type RouteProps } from '@/routes/registry'
import { useStore } from '@/store'
import { loadLinear } from '@/store/linear'
import { isTerminal } from '@/store/runs'

const allTeams = 'all'
const searchDelay = 250
/** Issue, status, team, updated and actions; a table narrower than 52rem wraps each row, its cells on lines under the title. */
const columns = '@min-[52rem]:grid @min-[52rem]:grid-cols-[minmax(190px,1fr)_120px_48px_48px_256px] @min-[52rem]:items-center @min-[52rem]:gap-x-2.5'

/** `filtered`: this read had a search or team, so clearing them cannot say "No open issues" before the new read answers. */
type Read = { issues: LinearIssue[]; filtered: boolean } | { error: string } | null

function Status({ issue }: { issue: LinearIssue }) {
  return (
    <Badge title={issue.state.name}>
      <LinearStatusIcon type={issue.state.type} />
      <span className="min-w-0 truncate">{issue.state.name}</span>
    </Badge>
  )
}

function Actions({ issue }: { issue: LinearIssue }) {
  const open = useStore((s) => Object.values(s.runs).find((run) => run.linear_issue_url === canonicalIssueURL(issue.url) && !isTerminal(run.status))?.id)
  return (
    <span className="flex shrink-0 items-center gap-2">
      {open ? (
        <Button size="sm" variant="secondary" onClick={() => useStore.getState().navigate('run', { runId: open })}>
          <StatusMark tone="working" still />Open session
        </Button>
      ) : (
        <Button size="sm" variant="secondary" data-launch-opener={`linear:${issue.identifier}`} onClick={() => useStore.getState().openLaunchWithTask(linearTask(issue), { identifier: issue.identifier, url: issue.url })}>Start session</Button>
      )}
      <a className={buttonVariants({ variant: 'ghost', size: 'sm' })} href={issue.url} target="_blank" rel="noreferrer">
        <Linear aria-hidden className="size-3.5" />Open in Linear
      </a>
    </span>
  )
}

type Fault = 'no-key' | 'refused' | 'failed'

/** Without a key, or with one Linear refuses, Retry cannot help: Settings is the way on. */
function ReadError({ fault, error, onRetry }: { fault: Fault; error: string; onRetry: () => void }) {
  const settings = (
    <Button size="sm" variant={fault === 'failed' ? 'secondary' : 'primary'} onClick={() => useStore.getState().navigate('settings', { section: 'linear' })}>Open Linear settings</Button>
  )
  const retry = <Button size="sm" variant={fault === 'refused' ? 'secondary' : 'primary'} onClick={onRetry}>Retry</Button>
  return (
    <Callout
      tone={fault === 'no-key' ? 'neutral' : 'failed'}
      role="alert"
      title={fault === 'no-key' ? 'Linear is not connected' : fault === 'refused' ? 'Linear refused your API key' : 'Could not load issues'}
      actions={
        fault === 'no-key' ? settings : fault === 'refused' ? <>{settings}{retry}</> : <>{retry}{settings}</>
      }
    >
      {fault === 'no-key' ? 'Save a personal API key in Settings > Connections > Linear.' : error}
    </Callout>
  )
}

export function LinearRoute({ params, client = api }: RouteProps & { client?: Api }) {
  const identityKey = useStore((s) => s.identityKey)
  return <LinearPage key={identityKey} params={params} client={client} />
}

function LinearPage({ client }: RouteProps & { client: Api }) {
  const status = useStore((s) => s.linear)
  const [typed, setTyped] = useState('')
  const [query, setQuery] = useState('')
  const [team, setTeam] = useState(allTeams)
  const [teams, setTeams] = useState<LinearTeam[]>([])
  const [teamsError, setTeamsError] = useState<string | null>(null)
  const [attempt, setAttempt] = useState(0)
  const [read, setRead] = useState<Read>(null)

  useEffect(() => {
    const timer = setTimeout(() => setQuery(typed.trim()), searchDelay)
    return () => clearTimeout(timer)
  }, [typed])

  useEffect(() => {
    let live = true
    setTeamsError(null)
    client.linearTeams().then(
      (list) => { if (live) setTeams(list) },
      (err: unknown) => { if (live) setTeamsError(message(err)) },
    )
    return () => { live = false }
  }, [client, attempt])

  useEffect(() => {
    let live = true
    setRead((prev) => (prev && 'error' in prev ? null : prev))
    client
      .linearIssues({ ...(team !== allTeams ? { team } : {}), ...(query ? { query } : {}) })
      .then(
        (issues) => { if (live) setRead({ issues, filtered: query !== '' || team !== allTeams }) },
        (err: unknown) => { if (live) setRead({ error: message(err) }) },
      )
    return () => { live = false }
  }, [client, team, query, attempt])

  const noKey = status?.connected === false && !status.error
  const refused = status?.refused === true
  const listed = read && 'issues' in read ? read : null
  const issues = listed?.issues ?? null
  const loading = useDelayed(read === null)
  const filters = !noKey && !(refused && issues === null)
  const retry = () => { setAttempt((n) => n + 1); void loadLinear(useStore, client) }
  const clearFilters = () => { setTyped(''); setQuery(''); setTeam(allTeams) }

  return (
    <div className="flex h-full min-w-0 flex-col">
      <ViewHeader title="Linear" />
      <div className="min-h-0 flex-1 overflow-y-auto md:[scrollbar-gutter:stable_both-edges]">
        <PageBody className="@container gap-4 md:pt-12">
          <div className="flex min-w-0 flex-col gap-1.5">
            <p aria-hidden className="text-page-title text-text max-md:hidden">Linear</p>
            {!(read && 'error' in read) && (
              <p className="text-ui text-muted">{status?.organization ? `Open issues assigned to you in ${status.organization}` : 'Open issues assigned to you'}</p>
            )}
          </div>
          {filters && <div className="flex min-w-0 flex-wrap items-center gap-2">
            <SearchField size="sm" aria-label="Search issues" value={typed} onChange={(event) => setTyped(event.target.value)} placeholder="Search issues" className="w-62 max-sm:flex-1" />
            <Select value={team} onValueChange={setTeam}>
              <SelectTrigger look="quiet" aria-label="Team" className="w-auto max-w-48">
                <SelectValue />
              </SelectTrigger>
              <SelectContent>
                <SelectItem value={allTeams}>All teams</SelectItem>
                {teams.map((t) => <SelectItem key={t.key} value={t.key}>{t.name}</SelectItem>)}
              </SelectContent>
            </Select>
          </div>}
          {teamsError && filters && !(read && 'error' in read) && (
            <Callout tone="failed" role="alert" title="Could not load teams" actions={<Button size="sm" variant="secondary" onClick={retry}>Retry</Button>}>{teamsError}</Callout>
          )}
          {read && 'error' in read ? (
            <ReadError fault={noKey ? 'no-key' : refused ? 'refused' : 'failed'} error={read.error} onRetry={retry} />
          ) : (issues !== null || loading) && (
            <section aria-label="Issues" className="@container flex min-w-0 flex-col overflow-hidden rounded-card bg-canvas shadow-card">
              <div className={cn(columns, 'flex h-9 items-center border-b border-seam pr-2.5 pl-3.5 text-ui-sm text-icon-faint')}>
                <h2 className="truncate text-ui-sm font-normal">
                  {issues === null ? 'Loading issues' : issues.length === 1 ? '1 open issue' : `${issues.length} open issues`}
                </h2>
                <span aria-hidden className="hidden @min-[52rem]:block">Status</span>
                <span aria-hidden className="hidden @min-[52rem]:block">Team</span>
                <span aria-hidden className="hidden @min-[52rem]:block">Updated</span>
              </div>
              {issues === null && (
                <div role="status" aria-label="Loading issues">
                  {[0, 1, 2].map((row) => (
                    <div key={row} className="flex h-11 items-center pr-2.5 pl-3.5">
                      <Skeleton className="h-2.5 w-3/5 rounded-full" />
                    </div>
                  ))}
                </div>
              )}
              {issues && issues.length > 0 && (
                <ul className="flex min-w-0 flex-col py-1">
                  {issues.map((issue) => (
                    <li key={issue.identifier} className={cn(columns, 'flex min-w-0 flex-wrap items-center gap-x-3 gap-y-2 py-2.5 pr-2.5 pl-3.5 transition-colors hover:bg-hover motion-reduce:transition-none @min-[52rem]:min-h-11 @min-[52rem]:py-1.5')}>
                      <span className="flex min-w-0 flex-[1_1_100%] items-baseline gap-2 @min-[52rem]:flex-auto">
                        <span className="shrink-0 text-ui-sm text-muted tabular-nums">{issue.identifier}</span>
                        <span className="min-w-0 text-ui font-medium break-words text-text @min-[52rem]:truncate" title={issue.title}>{issue.title}</span>
                      </span>
                      <span className="flex min-w-0"><Status issue={issue} /></span>
                      <span className="truncate text-ui-sm text-muted" title={issue.team?.name}>{issue.team?.key}</span>
                      <span className="text-ui-sm whitespace-nowrap text-muted tabular-nums">{issue.updated_at && <RelativeTime at={issue.updated_at} compact />}</span>
                      <span className="flex justify-end @max-[52rem]:basis-full"><Actions issue={issue} /></span>
                    </li>
                  ))}
                </ul>
              )}
              {issues?.length === 0 && (listed?.filtered ? (
                <EmptyState title="No issues match" action={<Button size="sm" variant="quiet" onClick={clearFilters}>Clear filters</Button>} className="py-10" />
              ) : (
                <EmptyState icon={<Linear />} title="No open issues" className="py-10">Issues assigned to you in Linear show here.</EmptyState>
              ))}
            </section>
          )}
        </PageBody>
      </div>
    </div>
  )
}

registerRoute('linear', LinearRoute)
