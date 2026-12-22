import { type ReactNode, type Ref, useId, useRef } from 'react'
import { enhancedAdvice, enhancedUnavailable, label, modeLines, permissionNote, standardLosses, standardNoteTitle, suggestsEnhanced } from '@/components/agents/agent-copy'
import { mockMoment } from '@/components/agents/mock-moment'
import { SessionMock } from '@/components/agents/session-mock'
import { TerminalMock } from '@/components/agents/terminal-mock'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import { Callout } from '@/components/ui/callout'
import { ChoiceCard, RadioGroup } from '@/components/ui/radio'
import type { AgentInfo } from '@/lib/types'
import { cn } from '@/lib/utils'
import { permissionPromptDefaultsFeature } from '@/routes/run/auto-allow'
import { useStore } from '@/store'

export type SetupMode = 'tui' | 'acp'

const copy = {
  tui: {
    title: 'Standard',
    description: "Your agent runs in its own terminal.",
    tradeOff: "Chat shows none of the agent's messages, tool calls or diffs. Built-in agents can act without asking. Custom commands use their own settings.",
  },
  acp: {
    title: 'Enhanced',
    description: 'Messages, tool activity, file changes, approvals and progress appear as Cloudfield controls.',
    tradeOff: "Runs through an adapter, not the agent's own screen; some agent-specific commands and screens are missing; starts a few seconds slower.",
  },
} satisfies Record<SetupMode, { title: string; description: string; tradeOff: string }>

const mocks: Record<SetupMode, ReactNode> = {
  tui: <TerminalMock items={mockMoment} />,
  acp: <SessionMock items={mockMoment} />,
}

function CardTitle({ id, mode, disabled }: { id: string; mode: SetupMode; disabled?: boolean }) {
  return (
    <span id={`${id}-title`} className={cn('text-ui font-medium', disabled ? 'text-muted' : 'text-text')}>
      {copy[mode].title}
    </span>
  )
}

function CardBody({ id, mode, note, disabled }: { id: string; mode: SetupMode; note: string; disabled?: boolean }) {
  const { description, tradeOff } = copy[mode]
  return (
    <span className="mt-1.5 flex min-w-0 flex-col gap-2">
      {mocks[mode]}
      <span id={`${id}-description`} className={cn('text-ui-sm', disabled ? 'text-muted' : 'text-text')}>
        {description}
      </span>
      <span id={`${id}-trade-off`} className="text-ui-sm text-muted">
        <span className="font-medium text-text">Trade-off: </span>
        {tradeOff}
      </span>
      <span id={`${id}-note`} className={cn('text-ui-sm', disabled ? 'text-text' : 'text-muted')}>
        {note}
      </span>
    </span>
  )
}

function ModeCard({ value, note, disabled, recommended = false, ref }: {
  value: SetupMode
  note: string
  disabled?: boolean
  recommended?: boolean
  ref?: Ref<HTMLButtonElement>
}) {
  const id = useId()
  return (
    <ChoiceCard
      ref={ref}
      value={value}
      disabled={disabled}
      label={<CardTitle id={id} mode={value} disabled={disabled} />}
      tag={recommended && <Badge id={`${id}-tag`}>Recommended</Badge>}
      aria-labelledby={`${id}-title`}
      aria-describedby={`${recommended ? `${id}-tag ` : ''}${id}-description ${id}-trade-off ${id}-note`}
    >
      <CardBody id={id} mode={value} note={note} disabled={disabled} />
    </ChoiceCard>
  )
}

function OverviewCard({ mode, note }: { mode: SetupMode; note: string }) {
  const id = useId()
  return (
    <li className="flex min-w-0 flex-col gap-0.5 rounded-card bg-canvas px-3.5 py-3 shadow-card">
      <CardTitle id={id} mode={mode} />
      <CardBody id={id} mode={mode} note={note} />
    </li>
  )
}

export function ModeOverview() {
  return (
    <div className="@container min-w-0">
      <ul aria-label="Standard and Enhanced" className="grid min-w-0 gap-3 @xl:grid-cols-2">
        <OverviewCard mode="acp" note="Works with agents that speak the Agent Client Protocol, natively or through an adapter. The agent list says which do." />
        <OverviewCard mode="tui" note="Works with every agent." />
      </ul>
    </div>
  )
}

export function ModeComparison({
  agent,
  value,
  onChange,
}: {
  agent: AgentInfo
  value: SetupMode
  onChange: (mode: SetupMode) => void
}) {
  const promptDefaults = useStore((s) => !!s.info?.features?.includes(permissionPromptDefaultsFeature))
  const unavailable = enhancedUnavailable(agent)
  const lines = modeLines(agent)
  const suggested = suggestsEnhanced(agent)
  const enhancedCard = useRef<HTMLButtonElement>(null)
  const standard = <ModeCard value="tui" note="Works with every agent." />
  return (
    <div className="@container flex min-w-0 flex-col gap-3">
      {suggested && <p className="text-ui text-text">{enhancedAdvice}</p>}
      <RadioGroup
        aria-label={`How sessions show ${label(agent)}`}
        value={value}
        onValueChange={(next) => onChange(next as SetupMode)}
        className="gap-3 @min-[640px]:grid-cols-2"
      >
        {!suggested && standard}
        <ModeCard
          ref={enhancedCard}
          value="acp"
          note={unavailable ?? permissionNote(agent, promptDefaults)}
          disabled={unavailable !== null}
          recommended={suggested}
        />
        {suggested && standard}
      </RadioGroup>
      {suggested && value === 'tui' && (
        <Callout
          tone="warning"
          role="status"
          title={standardNoteTitle}
          blockDetail
          actions={
            <Button size="sm" variant="secondary" onClick={() => {
              // Choosing Enhanced removes this button, which would drop the focus.
              enhancedCard.current?.focus()
              onChange('acp')
            }}>
              Use Enhanced
            </Button>
          }
        >
          <ul className="mt-1 list-disc pl-5">
            {standardLosses(agent).map((loss) => <li key={loss}>{loss}</li>)}
          </ul>
        </Callout>
      )}
      {lines.length > 0 && (
        <dl aria-label={`Enhanced for ${label(agent)}`} className="grid grid-cols-[auto_minmax(0,1fr)] gap-x-3 gap-y-1 text-ui-sm">
          {lines.map((line) => (
            <div key={line.term} className="contents">
              <dt className="text-muted">{line.term}</dt>
              <dd className="text-text">{line.text}</dd>
            </div>
          ))}
        </dl>
      )}
    </div>
  )
}
