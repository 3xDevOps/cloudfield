import { useEffect, useId, useLayoutEffect, useRef, useState, type KeyboardEvent, type ReactNode } from 'react'
import { AppWindow, Bot, Gauge, GitBranch, Layers2, MessagesSquare, Network, Pencil, Shield } from '@/components/icons'
import { AgentPicker, agentRows, customAgent, type PickedLogin } from '@/components/launch/agent-picker'
import { ModeSwitch } from '@/components/launch/mode-control'
import { ModelPicker } from '@/components/launch/model-picker'
import { refusals } from '@/components/launch/modes'
import { RouteLine, type RouteChange } from '@/components/launch/route-line'
import type { useAgentChoice } from '@/components/launch/run-fields'
import { stationFold } from '@/components/launch/station-fold'
import { AgentGlyph } from '@/components/ui/agent-glyph'
import { Avatar } from '@/components/ui/avatar'
import { Button } from '@/components/ui/button'
import { LevelBars } from '@/components/ui/level-bars'
import { Popover, PopoverContent, PopoverTrigger } from '@/components/ui/popover'
import { RadioPills, RadioPillsItem } from '@/components/ui/radio-pills'
import { SectionLabel } from '@/components/ui/section-label'
import { Tooltip } from '@/components/ui/tooltip'
import { WorkspaceIcon } from '@/components/ui/workspace-icon'
import type { Member, Workspace } from '@/lib/types'
import { cn, pill } from '@/lib/utils'

/** One line of a station: its icon, its control and a control held at its end. A line with neither shows empty. */
type Line = { icon?: ReactNode; content?: ReactNode; end?: ReactNode }

type AgentStation = {
  choice: ReturnType<typeof useAgentChoice>
  onSetUp: () => void
  onChoice: () => void
  owner?: string
  picked?: PickedLogin
  disabled: boolean
  /** The Account popover's contents, with the account it launches on. */
  account?: { label: string; member?: Member; content: ReactNode }
  login?: ReactNode
}

/**
 * New session's options as three stations on a route: Where, Agent and Guardrails, three lines each. A control that
 * does not apply leaves its line's place empty, so the block keeps one height whatever the agent, mode or account.
 * Wide, the stations stand in three columns under the route; narrow, they stack beside it (route-line.css).
 */
export function LaunchStations({ workspace, where, agent, guardrails, choices, onKeyDownCapture, children }: {
  workspace?: Workspace
  where: { workspace?: ReactNode; branch?: ReactNode; name?: ReactNode; repos?: ReactNode }
  agent: AgentStation
  guardrails: { sandbox?: ReactNode; prompts?: ReactNode; subsessions?: ReactNode; agents?: ReactNode; limits?: ReactNode }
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
      { icon: where.workspace && <WorkspaceIcon workspace={workspace} className="size-3.5" />, content: where.workspace },
      { icon: where.branch && <GitBranch />, content: where.branch },
      // The name field gives way to the repos at the line's end.
      { icon: where.name && <Pencil />, content: where.name && <span className="flex min-w-0 flex-1">{where.name}</span>, end: where.repos },
    ]],
    ['Agent', agentLines(agent)],
    ['Guardrails', [
      { icon: guardrails.sandbox && <Shield />, content: guardrails.sandbox },
      { icon: guardrails.prompts && <MessagesSquare />, content: guardrails.prompts },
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
        <div key={row} className={cn('col-span-2 grid h-7.5 grid-cols-subgrid items-center coarse:h-11', rise)} style={{ animationDelay: delay(row + 1) }}>
          <span aria-hidden className="flex justify-center text-icon-faint [&_svg]:size-3.5">{line.icon}</span>
          {/* Its width is what station-fold.ts reads; stacked, it stays a column's width, so what ends a line stays near. */}
          <div className="@container/line flex min-w-0 items-center gap-1.5 launch-stacked:max-w-96">
            {line.content}
            {line.end && <div className="ml-auto flex min-w-0 items-center">{line.end}</div>}
          </div>
        </div>
      ))}
    </div>
  )
}

function agentLines({ choice, onSetUp, onChoice, owner, picked, disabled, account, login }: AgentStation): Line[] {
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
          rows={agentRows(shown, owner, picked).filter((row) => row.name !== customAgent || row.name === harness)}
          value={harness}
          onChange={choose}
          busy={agents === null}
          disabled={disabled || agents === null}
          more={<AgentPicker look="more" label="Agent" agents={shown} value={harness} onChange={choose} onSetUp={noAgents ? undefined : onSetUp} owner={owner} picked={picked} disabled={disabled || agents === null} />}
        />
      ),
      end: account && <AccountPill {...account} />,
    },
    harness ? {
      icon: <Layers2 />,
      content: (
        <>
          {/* The model's place fills the line, so effort stands at its end; it holds "Agent default" whole, and below that effort folds. */}
          <span className="flex min-w-[9.25em] flex-1">
            <ModelPicker look="pill" aria-label="Model" harness={harness} accountMemberID={choice.accountMemberID} value={choice.model} onChange={(next) => { onChoice(); choice.setModel(next) }} disabled={disabled} />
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
 * longest so a new choice never moves `more` after it. It holds as many agents as fit beside `more`, the chosen one always.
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
  const logo = useRef(0)
  const [room, setRoom] = useState(rows.length)
  let others = 0
  const shown = rows.filter((row) => row.name === value || others++ < room)
  const fit = useRef(() => {})
  fit.current = () => {
    const el = box.current!
    const [rail, last] = [el.firstElementChild!, el.lastElementChild!]
    logo.current = rail.querySelector<HTMLElement>('[role=radio][aria-checked=false]')?.offsetWidth || logo.current
    // Nothing measures in a test's DOM; with no logo measured yet every agent shows.
    if (!logo.current) return
    const free = el.getBoundingClientRect().right - last.getBoundingClientRect().right
    const listed = shown.filter((row) => row.name !== value).length
    setRoom(Math.max(0, listed + Math.floor(free / logo.current)))
  }
  const labels = rows.map((row) => row.label).join('\n')
  useLayoutEffect(() => fit.current(), [labels, value, room])
  useLayoutEffect(() => {
    // The box for a new width, the rail for a late font.
    const observer = new ResizeObserver(() => fit.current())
    observer.observe(box.current!)
    observer.observe(box.current!.firstElementChild!)
    return () => observer.disconnect()
  }, [])
  return (
    <div ref={box} aria-busy={busy} className={cn('flex min-w-0 flex-1 items-center gap-1.5', busy && 'opacity-muted')}>
      {rows.length > 0 && <RadioPills aria-label="Agent" value={value} onValueChange={onChange} disabled={disabled} className="shrink-0">
        {shown.map((row) => {
          const item = (
            <RadioPillsItem value={row.name} aria-label={row.label} disabled={!row.enabled}>
              <AgentGlyph agent={row.glyph} colored={row.enabled} />
              {row.name === value && (
                <span className="grid max-w-24">
                  {rows.map((other) => <span key={other.name} aria-hidden className="invisible col-start-1 row-start-1 truncate">{other.label}</span>)}
                  <span className="col-start-1 row-start-1 truncate">{row.label}</span>
                </span>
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

/** The account a launch runs on, as its picture; it opens the Account choices. */
function AccountPill({ label, member, content }: { label: string; member?: Member; content: ReactNode }) {
  return (
    <Popover>
      <PopoverTrigger asChild>
        <Button type="button" variant="ghost" aria-label={`Account: ${label}`} hint={`Account: ${label}`} className={cn(pill, 'coarse:min-w-11 coarse:justify-center')}>
          <Avatar name={member?.display_name ?? label} member={member} />
        </Button>
      </PopoverTrigger>
      <PopoverContent data-launch-option="" className="flex flex-col gap-3" aria-label="Account">{content}</PopoverContent>
    </Popover>
  )
}
