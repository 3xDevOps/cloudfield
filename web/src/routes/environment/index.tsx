import { FileImage, House } from '@/components/icons'
import { ViewHeader } from '@/components/view-header'
import { well } from '@/components/ui/code'
import { cn } from '@/lib/utils'
import { useIsMobile } from '@/lib/breakpoints'
import { TerminalDock } from '@/routes/environment/terminal-dock'
import { registerRoute } from '@/routes/registry'
import { useStore } from '@/store'

/** What a new session takes from this environment, from facts the status already gives. */
function NewSessionsGet() {
  const status = useStore((s) => s.envTerminal.status)
  if (!status) return null
  const rows = [
    { Icon: FileImage, label: 'Starts from', value: status.saved_image ? 'Your saved image' : 'The standard image' },
    { Icon: House, label: 'Home files', value: 'Kept across stops and resets' },
  ]
  return (
    <section aria-labelledby="env-new-sessions" className={cn(well, 'rounded-card p-3')}>
      <h2 id="env-new-sessions" className="mb-2 text-ui font-medium text-text">What new sessions get</h2>
      <dl className="flex flex-col gap-1.5 text-ui-sm">
        {rows.map(({ Icon, label, value }) => (
          <div key={label} className="flex min-w-0 items-start gap-2">
            <span className="flex h-lh shrink-0 items-center"><Icon aria-hidden className="size-3.5 shrink-0 text-icon-faint" /></span>
            <dt className="w-20 shrink-0 text-muted">{label}</dt>
            <dd className="min-w-0 break-words text-text">{value}</dd>
          </div>
        ))}
      </dl>
    </section>
  )
}

function Environment() {
  const mobile = useIsMobile()
  return (
    <div className="@container/env flex h-full min-w-0 flex-col">
      {mobile && <ViewHeader title="Environment" />}
      <TerminalDock
        containment="fill"
        header={mobile ? undefined : (actions, line) => <ViewHeader title="Environment" subtitle={line} actions={actions || undefined} />}
        // Also on a phone, too narrow to show it: dropping it there rebuilds the terminal, and loses its focus, as the window crosses the phone width.
        aside={<aside aria-label="About this environment" className="hidden w-72 shrink-0 flex-col gap-2 overflow-y-auto border-l border-seam p-3 @4xl/env:flex"><NewSessionsGet /></aside>}
      />
    </div>
  )
}

registerRoute('environment', Environment)
