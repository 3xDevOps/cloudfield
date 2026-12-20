import { AgentGlyph } from '@/components/ui/agent-glyph'
import { Avatar } from '@/components/ui/avatar'
import { Button } from '@/components/ui/button'
import { Callout } from '@/components/ui/callout'
import { StatusMark } from '@/components/ui/status-dot'
import { memberName } from '@/lib/member-name'
import { allowed } from '@/lib/permissions'
import { markOf, presentRun, runLabel, stateTone } from '@/lib/status'
import { workingBranch } from '@/lib/types'
import { words, type SharedFile } from '@/routes/board/overlaps/model'
import { useLineVerdict, type LineVerdict } from '@/routes/board/overlaps/use-overlaps'
import { Counts } from '@/routes/diff/patch-view'
import { useStore } from '@/store'
import { useSelf, useStateContext } from '@/store/hooks'
import type { RunRecord } from '@/store/runs'

function verdictLine(verdict: LineVerdict, base: string): { tone: 'warning' | 'neutral' | 'failed'; text: string } {
  if (verdict.kind === 'bases') return { tone: 'neutral', text: 'They start from different bases, so their lines do not line up.' }
  if (verdict.kind === 'added') return { tone: 'warning', text: 'They each add this file. Agree on one version first.' }
  if (verdict.kind === 'error') return { tone: 'failed', text: verdict.error }
  if (verdict.lines.length === 0) return { tone: 'neutral', text: `They change different lines of ${base}, which usually merges cleanly.` }
  const lines = words.format(verdict.lines.map(String))
  return { tone: 'warning', text: `Both change ${verdict.lines.length === 1 ? 'line' : 'lines'} ${lines} of ${base}. Agree on ${verdict.lines.length === 1 ? 'it' : 'them'} first.` }
}

/** A shared file's sessions side by side, each with what a person may do about it. */
export function FileDetail({ file, sessions, agentNames }: { file: SharedFile; sessions: RunRecord[]; agentNames: Record<string, string> }) {
  const editors = sessions.filter((run) => run.id in file.edits)
  const verdict = useLineVerdict(file, editors)
  const base = editors[0]?.base_branch || 'the base'
  const line = verdict && verdictLine(verdict, base)
  const slash = file.path.lastIndexOf('/') + 1
  return (
    <div className="flex min-w-0 flex-col gap-4 px-4 pt-4 pb-6 text-pretty">
      <div className="flex min-w-0 flex-col gap-1.5">
        <h3 className="min-w-0 text-title break-all">
          <span className="text-muted">{file.path.slice(0, slash)}</span>{file.path.slice(slash)}
        </h3>
        <p className="text-ui-sm text-muted">
          Changed by {editors.length} live sessions{file.people > 1 && ` of ${file.people} people`}.
        </p>
      </div>
      {line && <Callout tone={line.tone} role={line.tone === 'failed' ? 'alert' : undefined}>{line.text}</Callout>}
      <section aria-label="Sessions" className="flex flex-col gap-2">
        <h4 className="text-ui-sm text-muted">Sessions <span className="tabular-nums">{editors.length}</span></h4>
        {editors.map((run) => <SessionBlock key={run.id} run={run} path={file.path} edit={file.edits[run.id]} agentName={agentNames[run.harness] ?? run.harness} />)}
      </section>
    </div>
  )
}

function SessionBlock({ run, path, edit, agentName }: { run: RunRecord; path: string; edit: SharedFile['edits'][string]; agentName: string }) {
  const ctx = useStateContext()
  const self = useSelf(run.workspace_id)
  const steerOthers = useStore((s) => s.workspaces[run.workspace_id]?.steer_others)
  const owner = useStore((s) => s.members[run.member_id])
  const mine = useStore((s) => s.info?.member.id === run.member_id)
  const who = useStore((s) => (mine ? 'You' : memberName(s, run.member_id)))
  const navigate = useStore((s) => s.navigate)
  const openDialog = useStore((s) => s.openPaletteDialog)
  const shown = presentRun(run, ctx)
  const branch = workingBranch(run)
  const maySteer = allowed('steer', self, { owner: run.member_id, protected: run.protected, steerOthers })
  return (
    <article aria-label={runLabel(run)} className="flex flex-col gap-2 rounded-card bg-canvas p-3 pl-3.5 shadow-card">
      <div className="flex min-w-0 items-center gap-2">
        <StatusMark tone={stateTone[shown.state]} mark={markOf(shown)} />
        <Button variant="quiet" hint="Open session" className="min-w-0 flex-1 justify-start text-ui font-medium text-text" onClick={() => navigate('run', { runId: run.id })}>
          <span className="truncate">{runLabel(run)}</span>
        </Button>
        {edit && <span className="text-ui-sm"><Counts additions={edit.additions} deletions={edit.deletions} /></span>}
      </div>
      <div className="flex min-w-0 flex-col gap-1 pl-5.5 text-ui-sm text-muted">
        <span className="flex min-w-0 items-center gap-1.5">
          {!mine && <Avatar name={owner?.display_name ?? who} color={owner?.color} />}
          <span className="truncate">{who}</span>
          <span aria-hidden className="text-icon-faint">/</span>
          <AgentGlyph agent={run.harness} className="size-3.25 shrink-0" />
          <span className="truncate">{agentName}</span>
        </span>
        <span className="flex min-w-0 gap-1">
          <span className="truncate font-code" title={branch}>{branch === 'HEAD' ? 'Detached HEAD' : branch}</span>
          {run.base_branch && <span className="max-w-1/2 shrink-0 truncate">from {run.base_branch}</span>}
        </span>
      </div>
      <div className="flex flex-wrap gap-1.5">
        <Button variant="secondary" size="card" onClick={() => navigate('run', { runId: run.id, view: 'changes', file: path })}>Open in Changes</Button>
        {maySteer && <Button variant="ghost" size="card" onClick={() => openDialog('inject', run.id)}>Message the agent</Button>}
      </div>
    </article>
  )
}
