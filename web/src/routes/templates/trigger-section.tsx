import { useId } from 'react'
import { Check, Plus, TriangleAlert } from '@/components/icons'
import { ToolName, tools } from '@/components/templates/tool-name'
import { Callout } from '@/components/ui/callout'
import { Card, CardTitle } from '@/components/ui/card'
import { ServerText } from '@/components/ui/server-text'
import type { TriggerProvider } from '@/lib/types'
import { cn } from '@/lib/utils'
import type { Triggers } from '@/routes/templates/triggers'

/** The tools that can launch a template, each with how many it launches or the way to connect it. */
export function TriggerSection({ triggers, onPick }: { triggers: Triggers; onPick: (provider: TriggerProvider) => void }) {
  const id = useId()
  return (
    <section aria-labelledby={id} className="@container flex min-w-0 flex-col gap-2.5">
      <div className="flex min-w-0 flex-col gap-0.5">
        <h2 id={id} className="text-title text-text">Trigger on web request</h2>
        <p className="text-ui-sm text-muted">Connect a tool, and each problem it reports launches a template. The agent gets what the tool sent.</p>
      </div>
      {triggers.unavailable ? (
        <Callout tone="neutral" title="No tool can reach this server yet.">
          <ServerText text={`${triggers.unavailable} See docs/web-requests.md#before-you-start.`} />
        </Callout>
      ) : (
        <ul className="grid grid-cols-2 gap-2 @min-[30rem]:grid-cols-3 @min-[40rem]:grid-cols-5">
          {tools.map(({ provider, name }, i) => {
            const list = triggers.list.filter((t) => t.provider === provider)
            const unfinished = list.some((t) => t.needs_secret)
            const state = unfinished ? 'Finish setup' : list.length ? `${list.length} template${list.length === 1 ? '' : 's'}` : 'Connect'
            return (
              <li key={provider} className={cn('min-w-0', i === tools.length - 1 && '@max-[40rem]:col-span-2')}>
                <Card className="h-18 justify-between bg-soft px-3 pt-2 pb-2">
                  <CardTitle label={`${name}: ${state}`} onOpen={() => onPick(provider)} className="flex h-7 max-w-full items-center">
                    <ToolName provider={provider} />
                  </CardTitle>
                  <span className={cn('flex items-center gap-1 text-ui-sm [&_svg]:size-3.25 [&_svg]:shrink-0', unfinished ? 'text-state-needs-you' : list.length ? 'text-muted' : 'text-accent')}>
                    {unfinished ? <TriangleAlert aria-hidden /> : list.length ? <Check aria-hidden className="text-state-done" /> : <Plus aria-hidden />}
                    {state}
                  </span>
                </Card>
              </li>
            )
          })}
        </ul>
      )}
    </section>
  )
}
