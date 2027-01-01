import { useId, useRef, useState } from 'react'
import { modeLabel } from '@/components/launch/modes'
import { permissionLabel } from '@/components/launch/permission-control'
import { ChevronLeft, Clock, Ellipsis, Pencil } from '@/components/icons'
import { FillProgress, PromptFill, PromptFooter, runIfReady, useEntranceOnChange, type PrimaryAction, type Typed } from '@/components/templates/prompt-fill'
import { scheduleWords } from '@/components/templates/template-list'
import { AgentGlyph } from '@/components/ui/agent-glyph'
import { Button } from '@/components/ui/button'
import { Menu, MenuContent, MenuItem, MenuSeparator, MenuTrigger } from '@/components/ui/menu'
import { RelativeTime } from '@/components/ui/relative-time'
import { money } from '@/lib/format'
import type { Schedule, Template } from '@/lib/types'

const term = 'text-ui-sm text-muted'

function ScheduleFact({ schedule }: { schedule: Schedule }) {
  const { rule, fire } = scheduleWords(schedule)
  return <>{rule}{fire && <>, {fire}</>}</>
}

export function DetailPane({
  template,
  schedule,
  agentName,
  typed,
  onValue,
  primary,
  saving,
  onBack,
  onEdit,
  onSchedule,
  onDuplicate,
  onDelete,
}: {
  template: Template
  schedule?: Schedule
  agentName: string
  typed: Typed
  onValue: (name: string, value: string) => void
  primary: PrimaryAction
  saving: boolean
  onBack?: () => void
  onEdit?: () => void
  onSchedule?: () => void
  onDuplicate?: () => void
  onDelete?: () => void
}) {
  const headingID = useId()
  const body = useRef<HTMLDivElement>(null)
  const [hint, setHint] = useState<string | null>(null)
  useEntranceOnChange(body, template.name)
  const menu = onDuplicate || onDelete
  return (
    <section aria-labelledby={headingID} className="min-w-0">
      <div ref={body} className="flex min-w-0 flex-col gap-4 p-4">
        {onBack && (
          <Button variant="ghost" size="sm" className="-ml-2 self-start" onClick={onBack}>
            <ChevronLeft />Automations
          </Button>
        )}
        <div className="flex min-w-0 flex-col gap-1">
          <p className="flex min-w-0 items-center gap-1.5 text-ui-sm text-muted">
            <AgentGlyph agent={template.harness} colored className="size-3.25" />
            <span className="min-w-0 truncate">{agentName} / {modeLabel(template.mode)}</span>
          </p>
          <h2 id={headingID} className="text-title break-words text-text">{template.name}</h2>
          <p className="text-ui-sm text-muted">Saved <RelativeTime at={template.created_at} /></p>
        </div>
        {(onEdit || onSchedule || menu) && (
          <div className="flex flex-wrap items-center gap-2">
            {onEdit && <Button variant="secondary" size="sm" onClick={onEdit}><Pencil />Edit</Button>}
            {onSchedule && (
              <Button variant="secondary" size="sm" disabled={saving} onClick={onSchedule}>
                <Clock />Schedule
              </Button>
            )}
            {menu && (
              <Menu>
                <MenuTrigger asChild>
                  <Button variant="ghost" size="icon" label={`More for ${template.name}`} className="ml-auto">
                    <Ellipsis />
                  </Button>
                </MenuTrigger>
                <MenuContent align="end">
                  {onDuplicate && <MenuItem onSelect={onDuplicate}>Duplicate…</MenuItem>}
                  {onDelete && (
                    <>
                      {onDuplicate && <MenuSeparator />}
                      <MenuItem tone="danger" disabled={saving} onSelect={onDelete}>Delete…</MenuItem>
                    </>
                  )}
                </MenuContent>
              </Menu>
            )}
          </div>
        )}
        <div className="flex min-w-0 flex-col gap-3 rounded-card bg-soft px-3 pt-3 pb-1 [&_input]:scroll-mb-24">
          <div className="flex min-w-0 items-center justify-between gap-2">
            <span className="text-ui-sm font-medium text-muted">Task</span>
            <FillProgress template={template} typed={typed} />
          </div>
          <PromptFill template={template} typed={typed} onValue={onValue} onHint={setHint} onComplete={() => runIfReady(primary)} />
          <PromptFooter template={template} typed={typed} hint={hint} primary={primary} className="sticky bottom-0 -mx-3 rounded-b-card border-t border-seam bg-soft px-3" />
        </div>
        <dl className="grid min-w-0 grid-cols-[auto_minmax(0,1fr)] items-baseline gap-x-4 gap-y-2 text-ui text-text">
          <dt className={term}>Model</dt>
          <dd className={template.model ? 'font-code text-ui-sm break-words' : undefined}>{template.model || 'Agent default'}</dd>
          {template.effort && (
            <>
              <dt className={term}>Effort</dt>
              <dd>{template.effort}</dd>
            </>
          )}
          {template.permission && template.permission !== 'default' && (
            <>
              <dt className={term}>Sandbox access</dt>
              <dd>{permissionLabel(template.permission)}</dd>
            </>
          )}
          <dt className={term}>Schedule</dt>
          <dd className="break-words">{schedule ? <ScheduleFact schedule={schedule} /> : 'By hand'}</dd>
          {template.budget_usd ? (
            <>
              <dt className={term}>Budget</dt>
              <dd>{money.format(template.budget_usd)} <span className="text-ui-sm text-muted">a hint, not a cap</span></dd>
            </>
          ) : null}
        </dl>
      </div>
    </section>
  )
}
