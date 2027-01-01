import { useId } from 'react'
import { Check, Plus, TriangleAlert } from '@/components/icons'
import { ToolName, tools } from '@/components/templates/tool-name'
import { Callout } from '@/components/ui/callout'
import { Card, CardTitle } from '@/components/ui/card'
import { FailureCallout } from '@/components/ui/failure-callout'
import { ServerText } from '@/components/ui/server-text'
import { Skeleton } from '@/components/ui/skeleton'
import { useDelayed } from '@/lib/hooks'
import type { TriggerProvider } from '@/lib/types'
import { cn } from '@/lib/utils'
import type { Triggers } from '@/routes/templates/triggers'

/** The tools that can launch a template, each with how many it launches or the way to connect it. */
export function TriggerSection({ triggers, ready, onPick }: { triggers: Triggers; ready: boolean; onPick: (provider: TriggerProvider) => void }) {
  const id = useId()
  const waiting = useDelayed(!ready)
  return (
    <section aria-labelledby={id} className="@container flex min-w-0 flex-col gap-2.5">
      <div className="flex min-w-0 flex-col gap-0.5">
        <h2 id={id} className="text-title text-text">Trigger on web request</h2>
        <p className="text-ui-sm text-muted">When a connected tool reports a problem, an agent starts on the template you pick, with what it sent.</p>
      </div>
      {triggers.error && <FailureCallout error={triggers.error} onRetry={() => void triggers.reload()} />}
      {triggers.unavailable ? (
        <Callout tone="neutral">
          <ServerText text={`${triggers.unavailable} See docs/web-requests.md#before-you-start.`} />
        </Callout>
      ) : (ready || !triggers.error) && (
        <ul aria-busy={!ready} className="grid grid-cols-2 gap-2 @min-[30rem]:grid-cols-3 @min-[40rem]:grid-cols-5">
          {tools.map(({ provider, name }, i) => {
            const list = triggers.list.filter((t) => t.provider === provider)
            const unfinished = list.some((t) => t.needs_secret)
            const works = list.some((t) => t.last_request_at)
            const state = unfinished ? 'Finish setup' : works ? `${list.length} template${list.length === 1 ? '' : 's'}` : list.length ? 'Waiting for a request' : 'Connect'
            return (
              <li key={provider} className={cn('min-w-0', i === tools.length - 1 && '@max-[40rem]:col-span-2')}>
                {!ready ? <div className="h-18">{waiting && <Skeleton className="h-full rounded-card" />}</div> : <Card className="h-18 justify-between bg-soft px-3 pt-2 pb-2">
                  <CardTitle label={`${name}: ${state}`} onOpen={() => onPick(provider)} className="flex h-7 max-w-full items-center">
                    <ToolName provider={provider} />
                  </CardTitle>
                  <span className={cn('flex items-center gap-1 text-ui-sm [&_svg]:size-3.25 [&_svg]:shrink-0', unfinished ? 'text-state-warning' : list.length ? 'text-muted' : 'text-accent')}>
                    {unfinished ? <TriangleAlert aria-hidden /> : works ? <Check aria-hidden className="text-state-done" /> : !list.length && <Plus aria-hidden />}
                    {state}
                    {provider === 'other' && !list.length && <span className="hidden truncate text-muted @max-[40rem]:inline">/ Anything that can send a web request</span>}
                  </span>
                </Card>}
              </li>
            )
          })}
        </ul>
      )}
    </section>
  )
}
