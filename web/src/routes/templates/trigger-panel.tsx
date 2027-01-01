import { type ReactNode, useState } from 'react'
import { Check, ChevronRight, Clock, ExternalLink, Hand, Plus, TriangleAlert } from '@/components/icons'
import { scheduleWords } from '@/components/templates/template-list'
import { ToolName, toolInWords, tools } from '@/components/templates/tool-name'
import { Button } from '@/components/ui/button'
import { CardControls, CardTitle } from '@/components/ui/card'
import { FailureCallout } from '@/components/ui/failure-callout'
import { InsetList, InsetListItem } from '@/components/ui/inset-list'
import { Menu, MenuContent, MenuItem, MenuTrigger } from '@/components/ui/menu'
import { RelativeTime } from '@/components/ui/relative-time'
import { StateBadge } from '@/components/ui/status-dot'
import type { Api } from '@/lib/api'
import { markOf, presentRun, stateTitle, stateWords, toneOf } from '@/lib/status'
import type { Schedule, Trigger, TriggerProvider, TriggerRequest } from '@/lib/types'
import { cn } from '@/lib/utils'
import { useTriggerRequests } from '@/routes/templates/triggers'
import { useStore } from '@/store'
import { useStateContext } from '@/store/hooks'

const heading = 'text-ui-sm font-medium text-muted'

const opens = <ChevronRight aria-hidden className="size-3.5 shrink-0 text-icon-faint" />

/** One connection: `children` names it, and the row says whether it works yet. */
export function TriggerRow({ trigger, onOpen, children }: { trigger: Trigger; onOpen: () => void; children: ReactNode }) {
  return (
    <InsetListItem onOpen={onOpen}>
      <span className="flex min-w-0 flex-1 flex-wrap items-center gap-x-3 gap-y-1">
        {children}
        <span className="ml-auto flex shrink-0 items-center gap-1 text-ui-sm text-muted [&_svg]:size-3.25">
          {trigger.needs_secret ? <><TriangleAlert aria-hidden className="text-state-warning" />Finish setup</>
            : trigger.last_request_at ? <><Check aria-hidden className="text-state-done" /><span>Last request <RelativeTime compact at={trigger.last_request_at} /></span></>
            : 'Waiting for a request'}
        </span>
      </span>
      {opens}
    </InsetListItem>
  )
}

/** What launches a template, each row opening where it is changed, and the ways to add more. */
export function LaunchesWhen({ schedule, triggers, known, canAdd, saving, onSchedule, onTrigger }: {
  schedule?: Schedule
  triggers: Trigger[]
  /** Whether `triggers` is all there is, so that none means by hand. */
  known: boolean
  /** Whether another tool can be connected. */
  canAdd: boolean
  saving: boolean
  onSchedule?: () => void
  onTrigger: (provider: TriggerProvider) => void
}) {
  const { rule, fire } = schedule ? scheduleWords(schedule) : {}
  const left = tools.filter((tool) => !triggers.some((t) => t.provider === tool.provider))
  return (
    <section aria-label="Launches when" className="flex min-w-0 flex-col gap-2">
      <h3 className={heading}>Launches when</h3>
      {(known || schedule) && <InsetList>
        {triggers.map((t) => <TriggerRow key={t.id} trigger={t} onOpen={() => onTrigger(t.provider)}><ToolName provider={t.provider} /></TriggerRow>)}
        {schedule && (
          <InsetListItem onOpen={saving ? undefined : onSchedule}>
            <Clock aria-hidden className="size-3.5 shrink-0 text-muted" />
            <span className="min-w-0 flex-1 text-ui break-words text-text">{rule}{fire && <>, {fire}</>}</span>
            {onSchedule && opens}
          </InsetListItem>
        )}
        {known && !schedule && !triggers.length && (
          <InsetListItem>
            <Hand aria-hidden className="size-3.5 shrink-0 text-muted" />
            <span className="text-ui text-text">By hand</span>
          </InsetListItem>
        )}
      </InsetList>}
      {((onSchedule && !schedule) || (canAdd && left.length > 0)) && (
        <div className="flex flex-wrap items-center gap-2">
          {canAdd && left.length > 0 && (
            <Menu>
              <MenuTrigger asChild><Button variant="secondary" size="sm"><Plus />Connect tool…</Button></MenuTrigger>
              <MenuContent align="start">
                {left.map(({ provider, name }) => <MenuItem key={provider} onSelect={() => onTrigger(provider)}>{name}…</MenuItem>)}
              </MenuContent>
            </Menu>
          )}
          {onSchedule && !schedule && <Button variant="secondary" size="sm" disabled={saving} onClick={onSchedule}><Clock />Add schedule…</Button>}
        </div>
      )}
    </section>
  )
}

const shownAtFirst = 5

/** The problems tools reported to a template, each opening the session it started. */
export function RecentRequests({ client, workspaceID, template }: { client: Api; workspaceID: string; template: string }) {
  const { requests, error } = useTriggerRequests(client, workspaceID, template)
  const [all, setAll] = useState(false)
  const shown = all ? requests : requests?.slice(0, shownAtFirst)
  return (
    <section aria-label="Recent requests" className="flex min-w-0 flex-col gap-2">
      <h3 className={heading}>Recent requests</h3>
      {error && <FailureCallout error={error} />}
      {requests?.length === 0 && <p className="text-ui-sm text-muted">None yet. A problem a tool reports shows here with its session.</p>}
      {!!shown?.length && <InsetList>{shown.map((r) => <RequestRow key={r.id} request={r} />)}</InsetList>}
      {requests && requests.length > shownAtFirst && (
        <Button variant="quiet" size="sm" className="self-start" onClick={() => setAll(!all)}>{all ? 'Show fewer' : `Show ${requests.length - shownAtFirst} more`}</Button>
      )}
    </section>
  )
}

const outcomes = {
  queued: 'Waiting to start',
  limited: 'Over the hourly limit, started nothing',
  withdrawn: 'Resolved before a session started',
  failed: 'Could not start',
  launched: 'Its session was deleted',
} satisfies Record<TriggerRequest['state'], string>

function RequestRow({ request }: { request: TriggerRequest }) {
  const ctx = useStateContext()
  const live = useStore((s) => (request.run ? s.runs[request.run.id] : undefined))
  const navigate = useStore((s) => s.navigate)
  const sent = request.run
  const run = live ?? (sent && { ...sent, stateChangedAt: sent.status_changed_at ?? sent.created_at, stateChangedAtEstimated: !sent.status_changed_at })
  const shown = run && presentRun(run, ctx)
  const facts = [
    !run && outcomes[request.state],
    request.seen > 1 && `seen ${request.seen} times`,
    request.resolved && request.state === 'launched' && 'resolved',
  ].filter(Boolean).join(' / ')
  return (
    <InsetListItem className={cn('relative items-start gap-2', run && 'transition-colors hover:bg-hover motion-reduce:transition-none')}>
      <span className="flex min-w-0 flex-1 flex-col items-start gap-1">
        {run ? (
          <CardTitle onOpen={() => navigate('run', { runId: run.id })} className="font-normal after:rounded-none">{request.title}</CardTitle>
        ) : <span className="line-clamp-2 text-ui wrap-anywhere text-text">{request.title}</span>}
        <span className="flex min-w-0 flex-wrap items-center gap-x-2 gap-y-1 text-ui-sm text-muted">
          {run && shown && <StateBadge tone={toneOf(shown)} mark={markOf(shown)} title={stateTitle(shown, run.stateChangedAt)}>{stateWords(shown).label}</StateBadge>}
          {facts && <span>{facts}</span>}
        </span>
        {request.error && <span className="text-ui-sm break-words text-muted">{request.error}</span>}
      </span>
      <CardControls className="shrink-0 gap-1 text-ui-sm text-muted">
        <RelativeTime compact at={request.last_at} />
        {request.link && (
          <a href={request.link} target="_blank" rel="noreferrer" aria-label={`Open in ${toolInWords(request.provider)}`} className="grid size-6 place-items-center rounded-control-sm text-icon-faint hover:bg-hover hover:text-text coarse:size-11">
            <ExternalLink aria-hidden className="size-3.25" />
          </a>
        )}
      </CardControls>
    </InsetListItem>
  )
}
