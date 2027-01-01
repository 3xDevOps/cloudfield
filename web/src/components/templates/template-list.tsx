import { useId, useLayoutEffect, useRef, useState, type KeyboardEvent, type ReactNode } from 'react'
import { modeLabel } from '@/components/launch/modes'
import { Clock, Hand } from '@/components/icons'
import { ToolName, toolName } from '@/components/templates/tool-name'
import { effective, matchesSearch, segments } from '@/components/templates/placeholders'
import type { Typed } from '@/components/templates/prompt-fill'
import { AgentGlyph } from '@/components/ui/agent-glyph'
import { Button } from '@/components/ui/button'
import { Card } from '@/components/ui/card'
import { EmptyState } from '@/components/ui/empty-state'
import { SearchField } from '@/components/ui/input'
import { RadioPills, RadioPillsItem } from '@/components/ui/radio-pills'
import { RelativeTime } from '@/components/ui/relative-time'
import { SlidingIndicator } from '@/components/ui/sliding-indicator'
import { useIsMobile } from '@/lib/breakpoints'
import type { Schedule, Template, Trigger } from '@/lib/types'
import { cn, focusRingInset } from '@/lib/utils'
import { describeRule } from '@/routes/templates/schedule'

const moves: Record<string, (i: number, last: number) => number> = {
  ArrowDown: (i, last) => Math.min(i + 1, last),
  ArrowRight: (i, last) => Math.min(i + 1, last),
  ArrowUp: (i) => Math.max(i - 1, 0),
  ArrowLeft: (i) => Math.max(i - 1, 0),
  Home: () => 0,
  End: (_, last) => last,
}

type Show = 'all' | 'request' | 'scheduled' | 'manual'

/** Cards fill the row, three at most, each at least 15rem wide unless the row itself is narrower. */
export const cardGrid = 'grid grid-cols-[repeat(auto-fill,minmax(max(min(15rem,100%),calc((100%-1.5rem)/3)),1fr))] gap-3'

/** For an overlay's onEscapeKeyDown: Escape in a non-empty template search clears it rather than closing the overlay. */
export function keepEscapeForSearch(event: globalThis.KeyboardEvent) {
  const target = event.target
  if (target instanceof HTMLInputElement && target.dataset.templateSearch !== undefined && target.value) event.preventDefault()
}

/** A schedule in words, and when it next launches or, once none is due, when it last did; `lead` starts a line. */
export function scheduleWords(schedule: Schedule, lead = false): { rule: ReactNode; fire: ReactNode } {
  const shown = describeRule(schedule.cron)
  const rule = 'words' in shown ? shown.words[0]!.toUpperCase() + shown.words.slice(1) : <><code className="font-code">{shown.cron}</code> {shown.zone}</>
  const fire = schedule.next_fire_at
    ? <>{lead ? 'Launches' : 'launches'} <RelativeTime at={schedule.next_fire_at} /></>
    : schedule.last_fire_at && <>{lead ? 'Last launched' : 'last launched'} <RelativeTime at={schedule.last_fire_at} /></>
  return { rule, fire }
}

/** The next launch first, since the rule is what truncates on a narrow card. */
function CardSchedule({ schedule }: { schedule: Schedule }) {
  const { rule, fire } = scheduleWords(schedule, true)
  return (
    <span className="flex min-w-0">
      {fire && <span className="max-w-full shrink-0 truncate">{fire} /&nbsp;</span>}
      <span className="min-w-0 truncate">{rule}</span>
    </span>
  )
}

/** The tools that launch a template, and when one last did; the schedule, where it has one too, takes the room left. */
function CardTriggers({ triggers, schedule }: { triggers: Trigger[]; schedule?: Schedule }) {
  const last = triggers.map((t) => t.last_request_at ?? '').sort().at(-1)
  return (
    <>
      <span className="flex h-5 min-w-0 shrink-0 items-center gap-3.5">{triggers.slice(0, 2).map((t) => <ToolName key={t.id} provider={t.provider} />)}</span>
      {triggers.length > 2 && <span className="shrink-0">+{triggers.length - 2}</span>}
      <span className="min-w-0 truncate">
        {triggers.some((t) => t.needs_secret) ? 'Finish setup' : last ? <>{triggers.length === 1 && 'Last request '}<RelativeTime compact at={last} /></> : 'Waiting for a request'}
        {schedule && <> / {scheduleWords(schedule).rule}</>}
      </span>
    </>
  )
}

function TaskExcerpt({ template, typed }: { template: Template; typed: Typed }) {
  return (
    <p className="line-clamp-2 min-h-10 text-ui-sm leading-5 break-words text-muted">
      {segments(template.task).map((part, i) => {
        if ('text' in part) return <span key={i}>{part.text}</span>
        const value = effective(template, typed, part.name)
        return (
          <span
            key={i}
            className={cn('rounded-chip px-1 py-px box-decoration-clone', value === undefined ? 'text-text ring-1 ring-seam ring-inset' : 'bg-accent-soft font-medium text-accent')}
          >
            {value || part.name}
          </span>
        )
      })}
    </p>
  )
}

/**
 * The searchable listbox of a workspace's templates, sorted as given. The arrow keys, Home and End move the
 * selection and focus together; ArrowDown in the search enters the list. On the Automations page (`page`) it adds the
 * All / On web request / Scheduled / By hand filter and, beside a phone's rows, shows each template as a card.
 */
export function TemplateList({
  templates,
  schedules,
  triggers = [],
  triggersKnown = true,
  agentNames,
  selected,
  onSelect,
  typedOf,
  page = false,
  autoFocus,
}: {
  templates: Template[]
  schedules: Schedule[]
  triggers?: Trigger[]
  /** Whether `triggers` is all there is, so that none means by hand. */
  triggersKnown?: boolean
  agentNames: Record<string, string>
  selected: string | undefined
  onSelect: (name: string) => void
  typedOf?: (template: Template) => Typed
  page?: boolean
  autoFocus?: boolean
}) {
  const [query, setQuery] = useState('')
  const [show, setShow] = useState<Show>('all')
  const listID = useId()
  const scheduledID = useId()
  const options = useRef(new Map<string, HTMLElement>())
  const phone = useIsMobile()
  const cards = page && !phone
  const scheduleOf = (name: string) => schedules.find((s) => s.template === name)
  const triggersOf = (name: string) => triggers.filter((t) => t.template === name)
  const launches: Record<Show, (name: string) => boolean> = {
    all: () => true,
    request: (name) => triggersOf(name).length > 0,
    scheduled: (name) => Boolean(scheduleOf(name)),
    manual: (name) => !scheduleOf(name) && !triggersOf(name).length,
  }
  const count = (value: Show) => templates.filter((t) => launches[value](t.name)).length
  const visible = templates.filter((t) => {
    if (!launches[show](t.name)) return false
    return matchesSearch(t, agentNames[t.harness] ?? t.harness, query)
  })
  const narrowed = Boolean(query.trim()) || show !== 'all'
  const focusable = visible.some((t) => t.name === selected) ? selected : visible[0]?.name
  useLayoutEffect(() => {
    if (selected) options.current.get(selected)?.scrollIntoView({ block: 'nearest' })
  }, [selected])
  const moveTo = (name: string) => {
    onSelect(name)
    options.current.get(name)?.focus()
  }
  const onOptionKey = (event: KeyboardEvent, name: string) => {
    if (event.key === 'Enter' || event.key === ' ') {
      event.preventDefault()
      onSelect(name)
      return
    }
    const move = moves[event.key]
    if (!move) return
    event.preventDefault()
    const target = visible[move(visible.findIndex((t) => t.name === name), visible.length - 1)]
    if (target) moveTo(target.name)
  }
  const clear = () => {
    setQuery('')
    setShow('all')
  }

  const search = (
    <SearchField
      className={cn('shrink-0', page ? 'w-62 max-w-full [&>input]:h-7 coarse:w-full coarse:[&>input]:h-11' : '[&>input]:pr-14')}
      data-template-search=""
      autoFocus={autoFocus}
      aria-label="Search templates"
      aria-controls={listID}
      placeholder="Search templates"
      value={query}
      autoComplete="off"
      spellCheck={false}
      onChange={(e) => setQuery(e.target.value)}
      onKeyDown={(e) => {
        if (e.key === 'Escape' && query) {
          e.preventDefault()
          setQuery('')
        } else if (e.key === 'ArrowDown' && focusable) {
          e.preventDefault()
          moveTo(focusable)
        }
      }}
    >
      {!page && (
        <span className="pointer-events-none absolute right-2.5 text-ui-sm text-icon-faint tabular-nums">
          {query.trim() ? `${visible.length} of ${templates.length}` : templates.length}
        </span>
      )}
    </SearchField>
  )

  const segment = (value: Show, label: string, n: number) => (
    <RadioPillsItem value={value} aria-label={`${label}, ${n}`}>
      {label}<span className="font-normal text-muted tabular-nums">{n}</span>
    </RadioPillsItem>
  )

  return (
    <div className={cn('flex min-h-0 flex-col', page ? 'gap-4' : 'gap-2')}>
      {page ? (
        <div className="flex min-w-0 items-center gap-2 max-md:flex-col max-md:items-stretch">
          {search}
          <div className="flex min-w-0 flex-auto items-center gap-2">
            <RadioPills aria-label="Show" value={show} onValueChange={(value) => setShow(value as Show)} className="min-w-0">
              {segment('all', 'All', templates.length)}
              {(triggers.length > 0 || show === 'request') && segment('request', 'On web request', count('request'))}
              {segment('scheduled', 'Scheduled', count('scheduled'))}
              {(triggersKnown || show === 'manual') && segment('manual', 'By hand', count('manual'))}
            </RadioPills>
            {narrowed && <span className="ml-auto shrink-0 text-ui-sm text-icon-faint tabular-nums">{visible.length} of {templates.length}</span>}
          </div>
        </div>
      ) : search}
      <span id={scheduledID} hidden>Scheduled</span>
      <div
        id={listID}
        role="listbox"
        aria-label="Templates"
        className={cn(
          'relative min-h-0',
          cards ? cardGrid : '-mx-1 flex flex-col gap-px overflow-y-auto px-1 pb-1',
        )}
      >
        {!cards && <SlidingIndicator activeKey={visible.some((t) => t.name === selected) ? selected : undefined} className="rounded-control bg-selection" />}
        {visible.length === 0 && (page
          ? <EmptyState title="No templates match" action={<Button variant="quiet" onClick={clear}>Clear filters</Button>} className="col-span-full py-12" />
          : <p className="flex h-(--row-height) shrink-0 items-center px-2 text-ui text-muted">No templates match</p>
        )}
        {visible.map((template) => {
          const on = template.name === selected
          const schedule = scheduleOf(template.name)
          const tools = triggersOf(template.name)
          const option = {
            ref: (el: HTMLElement | null) => {
              if (el) options.current.set(template.name, el)
              else options.current.delete(template.name)
            },
            role: 'option',
            'aria-selected': on,
            'aria-label': `Template ${template.name}`,
            'aria-describedby': [schedule && scheduledID, tools.length > 0 && !cards && `${scheduledID}-${template.name}`].filter(Boolean).join(' ') || undefined,
            tabIndex: template.name === focusable ? 0 : -1,
            onClick: () => onSelect(template.name),
            onKeyDown: (e: KeyboardEvent) => onOptionKey(e, template.name),
          }
          if (cards) {
            // On a selected card quiet text moves from --icon-faint to --text-muted, which keeps its contrast there.
            const quiet = on ? 'text-muted' : 'text-icon-faint'
            return (
              <Card
                key={template.name}
                {...option}
                className={cn(
                  focusRingInset,
                  'cursor-default rounded-card pt-3 pr-3 pb-2.5 pl-3.5',
                  on ? 'bg-selection hover:bg-selection' : 'bg-canvas hover:bg-canvas',
                )}
              >
                <span className="flex min-w-0 items-start gap-2">
                  <span className="flex h-lh shrink-0 items-center text-ui"><AgentGlyph agent={template.harness} colored className="size-3.25" /></span>
                  <span className="line-clamp-2 min-w-0 flex-1 text-ui font-medium break-words text-text">{template.name}</span>
                  <span className={cn('max-w-2/5 shrink-0 truncate text-ui-sm leading-5', quiet)}>{modeLabel(template.mode)}</span>
                </span>
                <TaskExcerpt template={template} typed={typedOf?.(template) ?? {}} />
                <span className={cn('mt-1.5 flex min-w-0 items-center gap-1.5 text-ui-sm whitespace-nowrap tabular-nums [&_svg]:size-3.25 [&_svg]:shrink-0', quiet)}>
                  {tools.length ? <CardTriggers triggers={tools} schedule={schedule} /> : schedule ? <><Clock aria-hidden /><CardSchedule schedule={schedule} /></> : triggersKnown ? <><Hand aria-hidden />By hand</> : <>&nbsp;</>}
                </span>
              </Card>
            )
          }
          return (
            <div
              key={template.name}
              {...option}
              data-indicator-key={template.name}
              className={cn(
                focusRingInset,
                'relative flex h-(--row-height) shrink-0 cursor-default items-center gap-2 rounded-control px-2.5 text-ui coarse:h-11',
                !on && 'transition-colors duration-hover hover:bg-hover motion-reduce:transition-none',
              )}
            >
              <AgentGlyph agent={template.harness} className="size-3.25" />
              <span className={cn('min-w-0 flex-1 truncate', on ? 'font-medium text-text' : 'text-muted')}>{template.name}</span>
              {tools.length > 0 && (
                <span id={`${scheduledID}-${template.name}`} className={cn('max-w-2/5 shrink-0 truncate text-ui-sm', on ? 'text-muted' : 'text-icon-faint')}>
                  {tools.some((t) => t.needs_secret) ? 'Finish setup' : tools.map((t) => toolName(t.provider)).join(', ')}
                </span>
              )}
              {schedule && <Clock aria-hidden className="size-3.25 shrink-0 text-icon-faint" />}
            </div>
          )
        })}
      </div>
    </div>
  )
}
