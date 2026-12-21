import { cn } from '@/lib/utils'
import { useEffect, useMemo, useState } from 'react'
import { Brain, FileText, Globe, ListTodo, Search, TriangleAlert, Wrench, type LucideIcon } from '@/components/icons'
import { Button } from '@/components/ui/button'
import { LinkedText, Markdown } from '@/components/ui/markdown'
import { DiffBlock, OutputTail, PlanEntries, ToolValue } from '@/components/ui/session-blocks'
import { Shimmer } from '@/components/ui/shimmer'
import { StatusMark } from '@/components/ui/status-dot'
import { AgentGlyph } from '@/components/ui/agent-glyph'
import { IconStack, Sep, StepChip, StepChipToggle, StepLine, StepRow, StepsHeader, StepsLiveMark, StepStatus } from '@/components/ui/steps'
import { TextSwap } from '@/components/ui/text-swap'
import { duration, toolIcon } from '@/components/ui/timeline'
import { api } from '@/lib/api'
import { useSecondClock } from '@/lib/clock'
import { message } from '@/lib/format'
import { openInFiles } from '@/routes/files/open'
import { useFileCheckout } from '@/routes/files/path-link'
import { parsePath } from '@/routes/files/paths'
import { answerTone } from '@/routes/run/request-options'
import { AnsweredText } from '@/routes/run/session-requests'
import { SubagentGroup } from '@/routes/run/subagent-cards'
import { useStore } from '@/store'
import { workSummary, type PlanEntry, type Step, type StepsRow, type WorkItem } from '@/store/session-steps'
import { loadWholeItem } from '@/store/session-stream'

const chipsShown = 4

function useOpen(runID: string, key: string, fallback = false): [boolean, () => void] {
  const open = useStore((s) => s.expandedRows[runID]?.[key] ?? fallback)
  return [open, () => useStore.getState().setSessionRow(runID, key, !open)]
}

function iconOf(tool: string): LucideIcon {
  return toolIcon[tool.toLowerCase()] ?? Wrench
}

function clock(ms: number): string {
  const s = Math.max(0, Math.floor(ms / 1000))
  return s < 60 ? `${s}s` : `${Math.floor(s / 60)}m ${s % 60}s`
}

function Elapsed({ since }: { since: string }) {
  useSecondClock(true)
  return <>{clock(Date.now() - Date.parse(since))}</>
}

export function hasDetail(entry: WorkItem): boolean {
  return Boolean(entry.command || entry.output || entry.diffs || entry.truncated || entry.input !== undefined || entry.result !== undefined)
}

export function StepsBlockHeader({ row, open, runID }: { row: StepsRow; open: boolean; runID: string }) {
  const { live } = row
  const harness = useStore((s) => s.runs[runID]?.harness)
  const glyph = (kind: string) => {
    if (kind === 'subagent' && harness) return <AgentGlyph agent={harness} />
    const Icon = iconOf(kind)
    return <Icon />
  }
  const label = live ? live.label : row.summary
  const counts = [
    row.failed > 0 && `${row.failed} failed`,
    row.plan && `to-dos ${row.plan.done} of ${row.plan.total} done`,
    !live && row.running > 0 && `${row.running} running`,
  ].filter(Boolean)
  return (
    <StepsHeader
      name={[label, live && row.summary, ...counts].filter(Boolean).join(', ')}
      open={open}
      onToggle={() => useStore.getState().setSessionRow(runID, row.id, !open)}
      lead={live ? <StepsLiveMark tone={live.tone} /> : <IconStack icons={row.icons.map(glyph)} />}
      label={(
        <TextSwap className="grid min-w-0" swapKey={label} layerClassName={live?.tone === 'needs-you' ? 'truncate font-medium text-state-needs-you' : live ? 'truncate text-text' : 'truncate'}>
          {live?.tone === 'working' ? <Shimmer text={label} className="block truncate" /> : label}
        </TextSwap>
      )}
      meta={(
        <>
          {row.failed > 0 && <><Sep /><span className="text-state-failed">{row.failed} failed</span></>}
          {row.plan && <><Sep /><span>To-dos {row.plan.done}/{row.plan.total}</span></>}
          {!live && row.running > 0 && <><Sep /><span>{row.running} running</span></>}
          {live
            ? <><Sep /><span className="text-icon-faint"><Elapsed since={row.start} /></span></>
            : row.took !== undefined && <><Sep /><span className="text-icon-faint">{clock(row.took)}</span></>}
        </>
      )}
    />
  )
}

function ToolLabel({ entry }: { entry: WorkItem }) {
  const counts = useMemo(() => {
    if (!entry.diffs) return null
    let add = 0
    let del = 0
    for (const diff of entry.diffs) {
      for (const line of diff.patch.split('\n')) {
        if (line.startsWith('+') && !line.startsWith('+++')) add++
        else if (line.startsWith('-') && !line.startsWith('---')) del++
      }
    }
    return { add, del }
  }, [entry.diffs])
  if (entry.name) return <><span className="font-code text-text">{entry.name}</span> {entry.target}</>
  const code = entry.command ?? entry.diffs?.[0]?.path
  return (
    <>
      {code && entry.label.endsWith(code) ? <>{entry.label.slice(0, -code.length)}<span className="font-code text-text">{code}</span></> : entry.label}
      {counts && <span className="font-code tabular-nums"> <span className="text-diff-add">+{counts.add}</span> <span className="text-diff-del">−{counts.del}</span></span>}
    </>
  )
}

function ToolStep({ id, entry, live, runID }: { id: string; entry: WorkItem; live: boolean; runID: string }) {
  const [open, toggle] = useOpen(runID, id)
  const detail = hasDetail(entry)
  const Icon = iconOf(entry.tool)
  const time = entry.status === 'running'
    ? live ? <Elapsed since={entry.at} /> : null
    : entry.status === 'failed'
      ? entry.exitCode ? `Exit ${entry.exitCode}` : 'Failed'
      : duration(entry.durationMs)
  return (
    <StepRow>
      <StepLine icon={<Icon />} expanded={detail ? open : undefined} onToggle={detail ? toggle : undefined} trailing={<StepStatus status={entry.status} waiting={entry.waiting}>{time}</StepStatus>}>
        <ToolLabel entry={entry} />
      </StepLine>
    </StepRow>
  )
}

function basename(path: string): string {
  return path.split('/').filter(Boolean).at(-1) ?? path
}

function host(url: string): string | undefined {
  try {
    const parsed = new URL(url)
    return parsed.protocol === 'http:' || parsed.protocol === 'https:' ? parsed.host : undefined
  } catch {
    return undefined
  }
}

function LookupChip({ entry }: { entry: WorkItem }) {
  const checkout = useFileCheckout()
  const target = entry.target!
  if (entry.tool === 'read') {
    const file = parsePath(target)
    return <StepChip icon={FileText} tip={target} onOpen={checkout && file ? () => openInFiles(checkout.id, file) : undefined}>{basename(target)}</StepChip>
  }
  const site = entry.tool === 'fetch' ? host(target) : undefined
  if (site) return <StepChip icon={Globe} tip={target} href={target}>{site}</StepChip>
  return <StepChip icon={entry.tool === 'fetch' ? Globe : Search} tip={target}>{target}</StepChip>
}

function LookupStep({ id, entries, live, runID }: { id: string; entries: WorkItem[]; live: boolean; runID: string }) {
  const [all, toggle] = useOpen(runID, `${id}/chips`)
  const running = [...entries].reverse().find((entry) => entry.status === 'running')
  const failed = entries.filter((entry) => entry.status === 'failed').length
  const Icon = iconOf(entries[0]!.tool)
  const shown = all ? entries : entries.slice(0, chipsShown)
  return (
    <StepRow>
      <div className="flex min-h-7 min-w-0 items-start gap-2.25 text-ui-sm text-muted">
        <span aria-hidden className="flex h-7 w-3.5 shrink-0 items-center justify-center text-icon-faint [&_svg]:size-3.5"><Icon /></span>
        <div className="flex min-w-0 flex-1 flex-wrap items-center gap-1.5 py-0.75">
          <span className="flex h-5.5 min-w-0 items-center">
            {running && live ? <Shimmer text={running.label} className="block w-fit max-w-full truncate" /> : <span className="truncate">{running ? running.label : workSummary(entries.map((entry) => entry.tool))}</span>}
          </span>
          {shown.map((entry) => <LookupChip key={entry.id} entry={entry} />)}
          {entries.length > chipsShown && <StepChipToggle open={all} hidden={entries.length - chipsShown} onToggle={toggle} />}
        </div>
        {running ? <span className="flex h-7 shrink-0 items-center"><StatusMark tone="working" label="Running" /></span>
          : failed > 0 && <span className="flex h-7 shrink-0 items-center text-state-failed">{failed} failed</span>}
      </div>
    </StepRow>
  )
}

const previewChars = 280

function ThoughtStep({ id, text, streaming, durationMs, live, runID }: { id: string; text: string; streaming: boolean; durationMs?: number; live: boolean; runID: string }) {
  const [open, toggle] = useOpen(runID, id)
  const flat = text.replace(/\s+/g, ' ').trim()
  const preview = streaming && flat.length > previewChars ? `…${flat.slice(-previewChars)}` : flat
  return (
    <StepRow>
      <StepLine icon={<Brain className={streaming && live ? 'text-state-working' : undefined} />} expanded={open} onToggle={toggle}>
        {streaming ? (live ? <Shimmer text="Thinking" className="block w-fit max-w-full truncate" /> : 'Thinking') : durationMs ? `Thought for ${clock(durationMs)}` : 'Thought'}
      </StepLine>
      <div className="pb-2 pl-5.75">
        {open ? <Markdown text={text} muted live={streaming} /> : <p className="line-clamp-2 text-ui-sm break-words text-muted">{preview}</p>}
      </div>
    </StepRow>
  )
}

function PlanStep({ entries, live }: { entries: PlanEntry[]; live: boolean }) {
  const done = entries.filter((entry) => entry.status === 'completed').length
  return (
    <StepRow>
      <div className="py-1">
        <section aria-label="To-dos" className="rounded-card bg-soft px-3.5 pt-2.5 pb-1 ring-1 ring-seam ring-inset">
          <div className="flex h-5.5 min-w-0 items-center gap-2.5 text-ui-sm text-muted">
            <ListTodo aria-hidden className="size-3.5 shrink-0" />
            <span className="font-medium text-text">To-dos</span>
            <span aria-hidden className="ml-auto flex min-w-0 gap-0.75 overflow-hidden">
              {entries.map((entry, index) => (
                <span key={index} className={cn('h-1 w-4.5 min-w-0.5 shrink rounded-full', entry.status === 'completed' ? 'bg-state-done' : entry.status === 'in_progress' ? 'bg-state-working' : 'bg-seam')} />
              ))}
            </span>
            {done < entries.length && <span className="shrink-0 tabular-nums">{done} of {entries.length} done</span>}
          </div>
          <PlanEntries entries={entries} live={live} />
        </section>
      </div>
    </StepRow>
  )
}

export function MoreSteps({ id, hidden, open, runID }: { id: string; hidden: number; open: boolean; runID: string }) {
  return (
    <StepRow>
      <Button variant="quiet" size="sm" className="h-7" aria-expanded={open} onClick={() => useStore.getState().setSessionRow(runID, id, !open)}>
        {open ? 'Show fewer steps' : `Show ${hidden} more steps`}
      </Button>
    </StepRow>
  )
}

export function StepView({ step, live, runID }: { step: Step; live: boolean; runID: string }) {
  switch (step.kind) {
    case 'tool':
      return <ToolStep id={step.id} entry={step.entry} live={live} runID={runID} />
    case 'lookup':
      return <LookupStep id={step.id} entries={step.entries} live={live} runID={runID} />
    case 'thought':
      return <ThoughtStep id={step.id} text={step.text} streaming={step.streaming} durationMs={step.durationMs} live={live} runID={runID} />
    case 'plan':
      return <PlanStep entries={step.entries} live={live} />
    case 'subagents':
      return (
        <StepRow>
          <div className="py-1"><SubagentGroup runID={runID} rowID={step.id} ids={step.ids} /></div>
        </StepRow>
      )
    case 'answered': {
      const tone = answerTone(step.request)
      return (
        <StepRow>
          <StepLine icon={<StatusMark tone={tone === 'neutral' ? 'ended' : tone} />}><AnsweredText request={step.request} command={step.command} /></StepLine>
        </StepRow>
      )
    }
    case 'event':
      return (
        <StepRow>
          <StepLine icon={step.tone === 'warning' ? <TriangleAlert aria-hidden className="size-3.5 shrink-0 text-state-warning" /> : <StatusMark tone={step.tone ?? 'neutral'} still />} className={step.tone && step.tone !== 'neutral' ? 'text-text' : undefined}>{step.text}</StepLine>
          {step.detail && <p className={cn('pb-2 pl-5.75 text-ui-sm break-words whitespace-pre-wrap text-muted', !step.full && 'line-clamp-2')}><LinkedText text={step.detail} /></p>}
        </StepRow>
      )
  }
}

export function StepDetail({ entry, runID }: { entry: WorkItem; runID: string }) {
  const [error, setError] = useState<string>()
  const missing = entry.truncated && entry.seq !== undefined
  useEffect(() => {
    if (!missing) return
    loadWholeItem(useStore, api, runID, entry.seq!).catch((err) => setError(message(err)))
  }, [missing, runID, entry.seq])
  const empty = !entry.command && !entry.output && !entry.diffs && entry.input === undefined && entry.result === undefined
  return (
    <StepRow>
      <div data-slot="step-detail" className="flex flex-col gap-2 pt-0.5 pb-2 pl-5.75">
        {(entry.command || entry.output) && <OutputTail command={entry.command} output={entry.output} exitCode={entry.exitCode} />}
        {entry.diffs?.map((diff) => <DiffBlock key={diff.path} path={diff.path} patch={diff.patch} />)}
        {entry.input !== undefined && <ToolValue label="Input" value={entry.input} />}
        {entry.result !== undefined && <ToolValue label="Result" value={entry.result} failed={entry.status === 'failed'} />}
        {missing && !error && <p className="text-ui-sm text-muted">Loading the full output…</p>}
        {error && <p role="alert" className="text-ui-sm text-state-failed">The full output could not be read: {error}</p>}
        {empty && !missing && <p className="text-ui-sm text-muted">No output.</p>}
      </div>
    </StepRow>
  )
}
