import { useId } from 'react'
import { ChevronRight } from '@/components/icons'
import { Button } from '@/components/ui/button'
import { StatusMark } from '@/components/ui/status-dot'
import { AgentEntry } from '@/components/ui/timeline'
import { chevronTurn, cn } from '@/lib/utils'
import { useRunParams } from '@/routes/run/agent-context'
import { shelfFold } from '@/routes/run/composer-fold'
import { shelfItem, shelfList, toggleSessionBar } from '@/routes/run/session-bars'
import { AgentDot, AgentElapsed, agentStateWord, openAgent, summary, useAgent } from '@/routes/run/subagent-cards'
import { useStore } from '@/store'
import { isTerminal } from '@/store/runs'
import { agentLabel, agentState, noAgents, topAgents } from '@/store/subagents'

const rowID = 'agents-bar'

export function useRunFinished(runID: string): boolean {
  return useStore((s) => {
    const run = s.runs[runID]
    return run !== undefined && (run.state === 'finished' || isTerminal(run.status))
  })
}

function BarRow({ runID, id }: { runID: string; id: string }) {
  const agent = useAgent(runID, id)
  const current = useRunParams().agent === id
  if (!agent) return null
  const state = agentState(agent)
  const rows = agent.call?.task?.workflow?.agents
  const failed = rows?.filter((row) => row.state === 'failed').length ?? 0
  return (
    <li>
      <AgentEntry
        dot={<AgentDot state={state} />}
        label={agentLabel(agent)}
        current={current}
        onOpen={() => openAgent(runID, id)}
        state={
          <>
            <span className={cn(rows && 'sr-only')}>{agentStateWord(state)} </span>
            {rows && <span>{`${rows.filter((row) => row.state === 'done').length} of ${rows.length} ${rows.length === 1 ? 'agent' : 'agents'} done `}</span>}
            {failed > 0 && <span className="text-state-failed">{failed} failed </span>}
            <AgentElapsed agent={agent} state={state} />
          </>
        }
      />
    </li>
  )
}

/** `brief`: something else needs the row, so it shows its count alone. */
export function AgentsBar({ runID, brief }: { runID: string; brief?: boolean }) {
  const agents = useStore((s) => topAgents(s.acpSessions[runID]?.agents ?? noAgents))
  const open = useStore((s) => s.expandedRows[runID]?.[rowID] === true)
  const finished = useRunFinished(runID)
  const listID = useId()
  if (!agents) return null
  const kinds = agents.split('\n')
  const tone = kinds.some((kind) => kind.includes(':running:')) ? 'working' : kinds.some((kind) => kind.includes(':failed:')) ? 'failed' : kinds.every((kind) => kind.includes(':done:')) ? 'done' : 'neutral'
  if (tone === 'done' && finished) return null
  const said = summary(kinds)
  return (
    <section aria-label="Subagents and workflows" data-slot="agents-bar" className="contents">
      <ul id={listID} hidden={!open} className={cn(shelfList, 'py-1')}>
        {open && kinds.map((kind) => {
          const id = kind.slice(kind.indexOf(':', 2) + 1)
          return <BarRow key={id} runID={runID} id={id} />
        })}
      </ul>
      <Button variant="ghost" size="card" aria-label={said} aria-expanded={open} aria-controls={listID} className={cn(shelfItem, 'col-start-2 max-w-72')} onClick={() => toggleSessionBar(runID, rowID, !open)}>
        <StatusMark tone={tone} />
        <span className={cn('min-w-0 truncate', shelfFold.words, brief && 'hidden')}>{said}</span>
        <span className={cn('hidden font-medium text-text tabular-nums', shelfFold.count, brief && 'inline')}>{kinds.length}</span>
        <ChevronRight aria-hidden className={cn('size-3 text-icon-faint', shelfFold.detail, chevronTurn, open && '-rotate-90')} />
      </Button>
    </section>
  )
}
