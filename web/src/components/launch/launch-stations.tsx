import { Fragment, useEffect, useId, useLayoutEffect, useRef, useState, type KeyboardEvent, type ReactNode } from 'react'
import { flushSync } from 'react-dom'
import { AppWindow, Bot, Gauge, GitBranch, Layers2, MessagesSquare, Network, Pencil, Shield } from '@/components/icons'
import { AgentPicker, agentRows, customAgent, type PickedLogin } from '@/components/launch/agent-picker'
import { ModeSwitch } from '@/components/launch/mode-control'
import { ModelPicker } from '@/components/launch/model-picker'
import { refusals } from '@/components/launch/modes'
import { railFit } from '@/components/launch/rail-fit'
import { RouteLine, type RouteChange } from '@/components/launch/route-line'
import type { useAgentChoice } from '@/components/launch/run-fields'
import { stationFold } from '@/components/launch/station-fold'
import { AgentGlyph } from '@/components/ui/agent-glyph'
import { LevelBars } from '@/components/ui/level-bars'
import { levelTones, type LevelTone } from '@/components/ui/level-track'
import { RadioPills, RadioPillsItem } from '@/components/ui/radio-pills'
import { SectionLabel } from '@/components/ui/section-label'
import { Tooltip } from '@/components/ui/tooltip'
import { WorkspaceIcon } from '@/components/ui/workspace-icon'
import type { Workspace } from '@/lib/types'
import { cn } from '@/lib/utils'

/** One line of a station: its icon, its control and a control held at its end. A line with neither shows empty. */
type Line = { icon?: ReactNode; content?: ReactNode; end?: ReactNode; note?: ReactNode }

type AgentStation = {
  choice: ReturnType<typeof useAgentChoice>
  onSetUp: () => void
  onChoice: () => void
  picked?: PickedLogin
  disabled: boolean
  login?: ReactNode
}

/**
 * New session's options as three stations on a route: Where, Agent and Guardrails, three lines each. A control that
 * does not apply leaves its line's place empty, so the block keeps one height whatever the agent or mode.
 * Wide, the stations stand in three columns under the route; narrow, they stack beside it (route-line.css).
 */
export function LaunchStations({ workspace, where, agent, guardrails, choices, onKeyDownCapture, children }: {
  workspace?: Workspace
  where: { workspace?: ReactNode; machine?: ReactNode; branch?: ReactNode; name?: ReactNode; repos?: ReactNode }
  agent: AgentStation
  /** The tones say how much the chosen sandbox access and permission prompts let the agent do. */
  guardrails: { sandbox?: ReactNode; sandboxTone: LevelTone; prompts?: ReactNode; promptsTone: LevelTone; promptsNote?: ReactNode; subsessions?: ReactNode; agents?: ReactNode; limits?: ReactNode }
  /** One key per station that changes with its choices; typed names and limits stay out, so typing pops no stop. */
  choices: string[]
  onKeyDownCapture: (event: KeyboardEvent<HTMLElement>) => void
  /** The notes under the stations. */
  children: ReactNode
}) {
  const block = useRef<HTMLDivElement>(null)
  // The stop of the station a person changed last pops. Loads and saved defaults change choices too, so only a change
  // after a press inside the stations counts.
  const [changed, setChanged] = useState<RouteChange>()
  const touched = useRef(false)
  const last = useRef(choices)
  useEffect(() => {
    const index = choices.findIndex((value, i) => value !== last.current[i])
    last.current = choices
    if (index >= 0 && touched.current) setChanged((was) => ({ index, count: (was?.count ?? 0) + 1 }))
  }, choices)
  const stations: [string, Line[]][] = [
    ['Where', [
      { icon: where.workspace && <WorkspaceIcon workspace={workspace} className="size-3.5" />, content: where.workspace, end: where.machine },
      { icon: where.branch && <GitBranch />, content: where.branch },
      // The name field gives way to the repos at the line's end.
      { icon: where.name && <Pencil />, content: where.name && <span className="flex min-w-0 flex-1">{where.name}</span>, end: where.repos },
    ]],
    ['Agent', agentLines(agent)],
    ['Guardrails', [
      { icon: guardrails.sandbox && <Shield className={levelTones[guardrails.sandboxTone].mark} />, content: guardrails.sandbox },
      { icon: guardrails.prompts && <MessagesSquare className={levelTones[guardrails.promptsTone].mark} />, content: guardrails.prompts, note: guardrails.promptsNote },
      { icon: guardrails.subsessions && <Network />, content: <>{guardrails.subsessions}{guardrails.agents}</>, end: guardrails.limits },
    ]],
  ]
  return (
    <div data-slot="launch-options" onPointerDownCapture={() => { touched.current = true }} onKeyDownCapture={(event) => { touched.current = true; onKeyDownCapture(event) }}>
      <div ref={block} className="route-stations px-3 pt-4 pb-2">
        <RouteLine stops={stations.length} enter over={() => block.current} changed={changed} />
        {stations.map(([name, lines], at) => (
          <Station key={name} name={name} lines={lines} delay={(row) => `calc(var(--duration-route-draw) * ${at / stations.length} + var(--stagger-rise) + var(--stagger-row) * ${row})`} />
        ))}
      </div>
      {children}
    </div>
  )
}

/** A named group: its name on the route's stop, then its lines, each rising in after the stop shows. */
function Station({ name, lines, delay }: { name: string; lines: Line[]; delay: (row: number) => string }) {
  const id = useId()
  const rise = 'animate-entrance motion-reduce:animate-none'
  return (
    <div role="group" aria-labelledby={id} className="grid min-w-0 grid-cols-[--spacing(4)_minmax(0,1fr)] content-start gap-x-2 gap-y-1">
      <SectionLabel id={id} className={cn('col-span-2 whitespace-nowrap', rise)} style={{ animationDelay: delay(0) }}>{name}</SectionLabel>
      {lines.map((line, row) => (
        <Fragment key={row}>
          <div className={cn('col-span-2 grid h-7.5 grid-cols-subgrid items-center coarse:h-11', rise)} style={{ animationDelay: delay(row + 1) }}>
            <span aria-hidden className="flex justify-center text-icon-faint [&_svg]:size-3.5">{line.icon}</span>
            {/* Its width is what station-fold.ts reads; stacked, it stays a column's width, so what ends a line stays near. */}
            <div className="@container/line flex min-w-0 items-center gap-1.5 launch-stacked:max-w-96">
              {line.content}
              {line.end && <div className="ml-auto flex min-w-0 items-center">{line.end}</div>}
            </div>
          </div>
          {line.note && <p role="status" className="col-start-2 text-ui-sm text-muted launch-stacked:max-w-96">{line.note}</p>}
        </Fragment>
      ))}
    </div>
  )
}

function agentLines({ choice, onSetUp, onChoice, picked, disabled, login }: AgentStation): Line[] {
  const { agents, lastAgents, agent, harness, mode, effortLevels, noAgents } = choice
  const shown = agents ?? lastAgents
  const choose = (name: string) => { onChoice(); choice.choose(name) }
  // Levels arrive lowest first; "auto" is not a step on the scale, nor is a saved level the agent no longer lists.
  const offScale = [...effortLevels.filter((level) => level === 'auto'), ...(choice.effort && !effortLevels.includes(choice.effort) ? [choice.effort] : [])]
  const level = (value: string) => ({ value, label: value })
  return [
    {
      icon: <Bot />,
      content: shown === null ? <p role="status" className="px-2 text-ui text-muted">Loading agents…</p> : (
        <AgentRail
          // The server-defined agent launches only where the deployment set it up, so it stays in More unless chosen.
          rows={agentRows(shown, picked).filter((row) => row.name !== customAgent || row.name === harness)}
          value={harness}
          onChange={choose}
          busy={agents === null}
          disabled={disabled || agents === null}
          more={<AgentPicker look="more" label="Agent" agents={shown} value={harness} onChange={choose} onSetUp={noAgents ? undefined : onSetUp} picked={picked} disabled={disabled || agents === null} />}
        />
      ),
    },
    harness ? {
      icon: <Layers2 />,
      content: (
        <>
          {/* The model's place fills the line, so effort stands at its end; it holds "Agent default" whole, and below that effort folds. */}
          <span className="flex min-w-[9.25em] flex-1">
            <ModelPicker look="pill" aria-label="Model" harness={harness} value={choice.model} onChange={(next) => { onChoice(); choice.setModel(next) }} disabled={disabled} />
          </span>
          {effortLevels.length > 0 && (
            // Another agent's scale is measured afresh, so its bars come back where they fit.
            <LevelBars key={harness} label="Effort" emptyLabel="Default" levels={effortLevels.filter((value) => value !== 'auto').map(level)} offScale={offScale.map(level)}
              icon={Gauge} fold={stationFold.effort} value={choice.effort} onValueChange={(next) => { onChoice(); choice.setEffort(next) }} disabled={disabled} />
          )}
        </>
      ),
    } : {},
    {
      icon: harness && <AppWindow />,
      content: harness && <ModeSwitch value={mode} onChange={(next) => { onChoice(); choice.setMode(next) }} refused={refusals(agent, harness)} onSetUp={onSetUp} disabled={disabled} />,
      end: login,
    },
  ]
}

/**
 * The agents as a segmented switch of their logos, the chosen one with its name, whose place keeps the width of the
 * longest while every agent fits, so a new choice never moves `more` after it. Narrower, it holds the chosen one
 * always and gives way as `railFit` says.
 */
function AgentRail({ rows, value, onChange, busy, disabled, more }: {
  rows: ReturnType<typeof agentRows>
  value: string
  onChange: (name: string) => void
  busy: boolean
  disabled: boolean
  more: ReactNode
}) {
  const box = useRef<HTMLDivElement>(null)
  const names = useRef<HTMLSpanElement>(null)
  const [fit, setFit] = useState<{ beside: number; name?: number }>({ beside: rows.length })
  let beside = 0
  const shown = rows.filter((row) => row.name === value || beside++ < fit.beside)
  const measure = useRef(() => {})
  measure.current = () => {
    const el = box.current!
    const rail = el.querySelector('[data-slot=radio-pills]')
    const segment = rail?.querySelector('[role=radio][aria-checked=true]') ?? rail?.querySelector('[role=radio]')
    const width = el.getBoundingClientRect().width
    // Nothing measures in a test's DOM, where every agent shows.
    if (!rail || !segment || !width) return
    const px = (...values: string[]) => values.reduce((sum, value) => sum + (parseFloat(value) || 0), 0)
    const [track, item] = [getComputedStyle(rail), getComputedStyle(segment)]
    const bare = px(item.paddingLeft, item.paddingRight) + segment.querySelector('[data-slot=agent-glyph]')!.getBoundingClientRect().width
    const label = [...(names.current?.children ?? [])].map((name) => name.getBoundingClientRect().width)
    const next = railFit({
      space: width - px(track.paddingLeft, track.paddingRight, getComputedStyle(el).columnGap) - el.lastElementChild!.getBoundingClientRect().width,
      logo: Math.max(px(item.minWidth), bare),
      chrome: bare + px(item.columnGap),
      longest: Math.max(0, ...label),
      own: label[rows.findIndex((row) => row.name === value)] ?? 0,
      others: rows.filter((row) => row.name !== value).length,
    })
    setFit((was) => (was.beside === next.beside && was.name === next.name ? was : next))
  }
  const labels = rows.map((row) => row.label).join('\n')
  useLayoutEffect(() => {
    measure.current()
    // The box for a new width, the names for a late font; what the rail draws changes neither.
    const observer = new ResizeObserver(() => flushSync(() => measure.current()))
    observer.observe(box.current!)
    for (const name of names.current?.children ?? []) observer.observe(name)
    return () => observer.disconnect()
  }, [labels, value])
  return (
    <div ref={box} aria-busy={busy} className={cn('flex min-w-0 flex-1 items-center gap-1.5', busy && 'opacity-muted')}>
      {rows.length > 0 && <RadioPills aria-label="Agent" value={value} onValueChange={onChange} disabled={disabled} className="shrink-0">
        {shown.map((row) => {
          const item = (
            <RadioPillsItem value={row.name} aria-label={row.label} disabled={!row.enabled}>
              <AgentGlyph agent={row.glyph} colored={row.enabled} />
              {row.name === value && (
                <>
                  {fit.name !== 0 && <span className="max-w-24 truncate" style={{ width: fit.name }}>{row.label}</span>}
                  {/* Every name at this segment's type and cap, out of the flow, so the rail fits by them whatever it draws. */}
                  <span ref={names} aria-hidden className="invisible absolute flex w-0 overflow-hidden">
                    {rows.map((other) => <span key={other.name} className="max-w-24 shrink-0 truncate">{other.label}</span>)}
                  </span>
                </>
              )}
            </RadioPillsItem>
          )
          // A disabled button fires no pointer events, so an agent that cannot launch hangs its tooltip on a wrapper.
          return (
            <Tooltip key={row.name} content={row.status ? `${row.label}\n${row.title}` : row.label}>
              {row.enabled ? item : <span className="inline-flex">{item}</span>}
            </Tooltip>
          )
        })}
      </RadioPills>}
      {/* Its own box, since the list's hidden form field sits beside its trigger. */}
      <span className="flex shrink-0">{more}</span>
    </div>
  )
}
