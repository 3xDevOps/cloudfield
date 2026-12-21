import { useContext, useEffect, useMemo, useRef, useState } from 'react'
import { Confirm } from '@/components/confirm'
import { ChevronDown, ChevronRight, ExternalLink, GitBranch } from '@/components/icons'
import { Button, buttonVariants } from '@/components/ui/button'
import { Callout } from '@/components/ui/callout'
import { Menu, MenuContent, MenuRadioGroup, MenuRadioItem, MenuTrigger } from '@/components/ui/menu'
import { Popover, PopoverContent, PopoverTrigger } from '@/components/ui/popover'
import { Spinner } from '@/components/ui/spinner'
import { StatusMark, toneClasses } from '@/components/ui/status-dot'
import { CheckPills, ReadinessList, Reviews } from '@/components/workflow/git-checks'
import { PrimaryElsewhere, refreshGitLog, useGitLog, useOfferPrimary } from '@/components/workflow/git-data'
import { GitGraphView } from '@/components/workflow/git-graph'
import { api } from '@/lib/api'
import { message } from '@/lib/format'
import { allowed } from '@/lib/permissions'
import { workingBranch, type RoomMessage, type RunGitLogResult, type RunPRMergeMethod, type RunPullRequest } from '@/lib/types'
import { cn, focusRing } from '@/lib/utils'
import { receipt, refusal, useAgentSend } from '@/routes/diff/agent-send'
import { openPublish } from '@/routes/diff/publish-dialog'
import { refreshPullRequest, usePullRequest } from '@/routes/diff/publish-pr'
import { useRunAgent } from '@/routes/run/agent-context'
import { implicitControlWindowMs, type AgentTerminal } from '@/routes/run/agent-terminal'
import { useStore } from '@/store'
import {
  checkCounts, chooseAction, headRow, layoutGraph, prTone, prWord, readiness, resolvePrompt,
  type ActionKind, type GitGraph, type HeadRow, type Readiness,
} from '@/store/git-flow'
import { useCapability, useSelf } from '@/store/hooks'
import type { RunRecord } from '@/store/runs'

type AgentSend = ReturnType<typeof useAgentSend>

const headOnly: GitGraph = { rows: [{ kind: 'head', key: 'head', lane: 0 }], edges: [], lanes: 1 }

const methodLabel: Record<RunPRMergeMethod, string> = { squash: 'Squash and merge', merge: 'Create a merge commit', rebase: 'Rebase and merge' }

type Go = (view: 'changes') => void

/** The run's branch, pull request, checks and merge readiness as one card that updates in place. */
export function GitFlow({ runId, compact = false, onChanges = !compact, go = (view) => useStore.getState().navigate('run', { runId, view }) }: {
  runId: string
  compact?: boolean
  /** The card sits in Changes: it offers no Review changes, and its primary action is the view's one filled button. */
  onChanges?: boolean
  /** Opens Changes. The Session tree passes its tile's, so the panel opens as it does from the header. */
  go?: Go
}) {
  const run = useStore((s) => s.runs[runId])
  const agent = useRunAgent()
  if (!run) return null
  if (!agent) return <Card run={run} compact={compact} onChanges={onChanges} go={go} send={null} agentName="" />
  return <WithAgent run={run} compact={compact} onChanges={onChanges} go={go} agent={agent.agent} agentName={agent.agentName} />
}

function WithAgent({ run, compact, onChanges, go, agent, agentName }: { run: RunRecord; compact: boolean; onChanges: boolean; go: Go; agent: AgentTerminal; agentName: string }) {
  const send = useAgentSend(run, agent)
  return <Card run={run} compact={compact} onChanges={onChanges} go={go} send={send} agentName={agentName} />
}

/** Announces a settled line once it has held for a second, so a burst of refreshes reads once. */
function useAnnounced(text: string): string {
  const [said, setSaid] = useState(text)
  useEffect(() => {
    const timer = window.setTimeout(() => setSaid(text), 1000)
    return () => clearTimeout(timer)
  }, [text])
  return said
}

function Conflicts({ log, head }: { log: RunGitLogResult; head: HeadRow }) {
  return (
    <Popover>
      <PopoverTrigger className={cn(focusRing, 'ml-auto shrink-0 rounded-control pl-2 text-ui-sm tabular-nums underline-offset-2 hover:underline', toneClasses(head.tone).text)}>
        {head.state}
      </PopoverTrigger>
      <PopoverContent align="end" className="w-72 max-w-[90vw] px-3.5 py-3 text-ui-sm">
        <p className="mb-1 font-code text-balance wrap-anywhere text-text">{log.branch || 'HEAD'} @ {log.head.slice(0, 7)} vs {log.base_ref} @ {log.base.slice(0, 7)}</p>
        <p className="mb-2 text-muted">Git found conflicts between these commits as last fetched. Uncommitted edits aren’t included.</p>
        <ul className="grid gap-0.5">
          {(log.conflicts ?? []).map((conflict) => <li key={conflict.path} className="font-code break-all text-text">{conflict.path}</li>)}
        </ul>
      </PopoverContent>
    </Popover>
  )
}

function Card({ run, compact, onChanges, go, send, agentName }: { run: RunRecord; compact: boolean; onChanges: boolean; go: Go; send: AgentSend | null; agentName: string }) {
  const caps = useCapability()
  const self = useSelf(run.workspace_id)
  const live = run.status === 'running' || run.status === 'needs-attention'
  const tracksPR = live && caps.hasMethod('run.git.status') && caps.hasMethod('run.pr.feedback')
  const tracked = usePullRequest(run, tracksPR)
  const reads = live && caps.hasMethod('run.git.log')
  const logged = useGitLog(run.id, reads)
  const [expanded, setExpanded] = useState(false)
  const [open, setOpen] = useState(false)
  const [method, setMethod] = useState<RunPRMergeMethod>('squash')
  // What the member is asked to confirm, kept as it was when the dialog opened however the poll moves the pull request.
  const [confirming, setConfirming] = useState<{ pr: RunPullRequest; login?: string; ready: Readiness } | null>(null)
  const [acting, setActing] = useState<ActionKind | null>(null)
  const [failure, setFailure] = useState<string | null>(null)
  const [sent, setSent] = useState<RoomMessage | null>(null)
  const [queued, setQueued] = useState('')
  const delivered = useStore((s) => (sent ? s.roomMessages[run.id]?.find((entry) => entry.id === sent.id) : undefined))

  const log = reads && !logged.error ? logged.log : undefined
  const expected = tracksPR ? tracked.asked?.expected : undefined
  const moved = reads && expected && (log ? expected.branch !== log.branch || expected.head !== log.head : logged.reading)
  const feedback = tracksPR && !moved ? tracked.feedback : undefined
  const pr = feedback?.pull_request ?? null
  const judged = useMemo(
    () => (tracked.error && feedback ? { ...feedback, error: tracked.error, mergeable: undefined, merge_state_status: undefined } : feedback),
    [tracked.error, feedback],
  )
  const ready = useMemo(() => readiness(log, judged), [log, judged])
  const direct = !pr && Boolean(run.working_branch || (log && log.branch !== run.branch))
  const laidOut = useRef<GitGraph | undefined>(undefined)
  const full = useMemo(() => {
    if (!log) return headOnly
    const graphLog = direct && log.conflicts?.length ? { ...log, conflicts: [] } : log
    return layoutGraph(graphLog, expanded, laidOut.current)
  }, [log, expanded, direct])
  useEffect(() => {
    laidOut.current = full
  }, [full])
  const graph = compact && !open ? headOnly : full
  const conflicted = ready.items.find((entry) => entry.key === 'conflicts' && entry.state === 'blocked')
  const head: HeadRow = direct
    ? { label: 'Branch changes', state: conflicted ? `${conflicted.short} if merged` : '', tone: 'neutral' }
    : headRow(log, pr, ready)
  const steerOthers = useStore((s) => s.workspaces[run.workspace_id]?.steer_others)
  // The server checks steering as well as push before a merge, as for the agent's own checkout.
  const publish = live && allowed('push', self) && allowed('steer', self, { owner: run.member_id, protected: run.protected, steerOthers })
  const action = moved ? null : chooseAction(log, pr, ready, {
    publish,
    create: !direct && caps.hasMethod('run.git.status') && caps.hasMethod('run.pr.create'),
    merge: caps.hasMethod('run.pr.merge'),
    prompt: !direct && live && send !== null && send.blocked === null,
  }, onChanges)
  useOfferPrimary(run.id, onChanges && action !== null)
  useEffect(() => setSent(null), [log?.branch, log?.head, log?.base, pr?.number, pr?.base_branch, conflicted?.state])
  const dropped = useRef<number | undefined>(undefined)
  useEffect(() => () => clearTimeout(dropped.current), [])
  const said = sent ? receipt(delivered ?? sent, 'conflict list', agentName) : null
  const base = log?.base_ref || pr?.base_branch || run.base_branch
  const summary = [
    pr && feedback ? checkCounts(feedback.checks ?? []) : '',
    log ? `${log.ahead} ahead, ${log.behind} behind ${log.base_ref || 'the starting commit'}` : '',
  ].filter(Boolean).join(' / ')
  const status =
    acting === 'merge' ? `Merging #${pr?.number} into ${base}…`
      : acting === 'resolve' ? `Sending the conflict list to ${agentName}…`
        : queued && pr?.state === 'open' ? queued
          : said?.text ?? (logged.reading && !log ? 'Reading the branch…' : summary || (live ? 'Not checked yet' : 'The session is not live; its branch is not read.'))
  const announced = useAnnounced(status)
  // The branch read and the pull request read fail with the same words when git itself cannot run: say it once.
  const errors = [...new Set([reads && logged.error, tracksPR && tracked.error, feedback?.error, direct && log?.conflicts_error])].filter((entry): entry is string => !!entry)

  if (!reads && !log && !pr && !errors.length) return null

  const resolve = () => {
    if (!send || acting || !log) return
    const seq = useStore.getState().gitSeq[run.id]
    setActing('resolve')
    setFailure(null)
    setSent(null)
    const settle = (error?: string) => {
      setActing(null)
      if (error) setFailure(error)
    }
    dropped.current = window.setTimeout(() => settle('Control of the session did not arrive, so nothing was sent.'), implicitControlWindowMs + 500)
    send.dispatch(() => {
      clearTimeout(dropped.current)
      if (useStore.getState().gitSeq[run.id] !== seq) return settle('The branch changed. Check the latest conflicts before sending.')
      void send.post(resolvePrompt(log, pr)).then(
        (posted) => {
          if (posted.state !== 'sent' && posted.state !== 'queued') return settle(refusal(posted))
          setSent(posted)
          settle()
        },
        (cause) => settle(message(cause)),
      )
    })
  }
  const merge = async ({ pr, login }: { pr: RunPullRequest; login?: string }) => {
    setActing('merge')
    setFailure(null)
    setQueued('')
    try {
      const result = await api.runPRMerge({
        run_id: run.id, method, repository: pr.repository, number: pr.number, expected_head: pr.head_oid, expected_login: login, expected_base: pr.base_branch,
      })
      if (result.error) throw new Error(result.error)
      // A merge queue accepts the request and merges later.
      if (!result.merged) setQueued(result.output.stdout?.trim() || `GitHub has not merged #${pr.number}; it is ${result.pull_request?.state ?? pr.state}.`)
    } catch (cause) {
      setFailure(message(cause))
      throw cause
    } finally {
      setActing(null)
      void refreshPullRequest(run)
      refreshGitLog(run.id)
    }
  }

  const spinner = (kind: ActionKind) => acting === kind && <Spinner className="text-current" />
  const main = useContext(PrimaryElsewhere) ? 'secondary' : 'primary'
  const primary = (() => {
    switch (action) {
      case 'review':
        return <Button size="sm" variant={main} onClick={() => go('changes')}>Review changes</Button>
      case 'open-pr':
        return (
          <Button size="sm" variant={main} onClick={() => { if (!onChanges) go('changes'); openPublish(run.id) }}>
            Open pull request
          </Button>
        )
      case 'resolve':
        return (
          <Button size="sm" variant={main} disabled={acting !== null} onClick={resolve}>
            {spinner('resolve')}
            Ask agent to resolve conflicts
          </Button>
        )
      case 'merge':
        return (
          <span className="inline-flex gap-px">
            <Button size="sm" variant={main} className="rounded-r-xs pointer-fine:active:not-aria-disabled:scale-none coarse:active:not-aria-disabled:brightness-100" disabled={acting !== null} onClick={() => pr && setConfirming({ pr, login: feedback?.identity, ready })}>
              {spinner('merge')}
              {methodLabel[method]}
            </Button>
            <Menu>
              <MenuTrigger asChild>
                <Button size="sm" variant={main} className="rounded-l-xs px-1.5 pointer-fine:active:not-aria-disabled:scale-none coarse:active:not-aria-disabled:brightness-100" disabled={acting !== null} aria-label="Merge method">
                  <ChevronDown aria-hidden />
                </Button>
              </MenuTrigger>
              <MenuContent align="end">
                <MenuRadioGroup value={method} onValueChange={(next) => setMethod(next as RunPRMergeMethod)}>
                  {(Object.keys(methodLabel) as RunPRMergeMethod[]).map((key) => (
                    <MenuRadioItem key={key} value={key}>{methodLabel[key]}</MenuRadioItem>
                  ))}
                </MenuRadioGroup>
              </MenuContent>
            </Menu>
          </span>
        )
      case 'github':
        return pr ? (
          <a className={buttonVariants({ variant: 'secondary', size: 'sm' })} href={pr.url} target="_blank" rel="noreferrer">
            Open on GitHub
            <ExternalLink aria-hidden />
          </a>
        ) : null
      default:
        return null
    }
  })()

  const word = pr ? prWord(pr) : null
  const headContent = (
    <>
      <span className="min-w-0 truncate font-medium text-text">{head.label}</span>
      {ready.conflictLog && (direct || head.state === conflicted?.short) ? (
        <Conflicts log={ready.conflictLog} head={head} />
      ) : (
        head.state && <span className={cn('ml-auto shrink-0 pl-2 text-ui-sm tabular-nums', toneClasses(head.tone).text)}>{head.state}</span>
      )}
    </>
  )
  const commits = (log?.commits?.length ?? 0) + (log?.upstream?.length ?? 0)

  return (
    <section
      aria-label="Branch and pull request"
      className={cn(
        '@container/git flex min-h-0 min-w-0 flex-col overflow-y-auto rounded-card bg-canvas p-3 shadow-card [&>*:not([data-commits])]:shrink-0',
        compact ? 'gap-1' : 'gap-2',
      )}
    >
      <header className="flex min-w-0 items-center gap-2 text-ui">
        {pr ? (
          <a className="min-w-0 truncate font-medium text-text underline-offset-2 hover:underline" href={pr.url} target="_blank" rel="noreferrer">
            {pr.title} <span className="font-normal text-muted tabular-nums">#{pr.number}</span>
          </a>
        ) : (
          <span className="flex min-w-0 items-center gap-1.5">
            <GitBranch aria-hidden className="size-3.5 shrink-0 text-muted" />
            <span className="min-w-0 truncate font-code text-ui-sm text-text">{log ? log.branch || 'HEAD' : workingBranch(run)}</span>
          </span>
        )}
        {word && (
          <span className="ml-auto flex shrink-0 items-center gap-1.5 text-ui-sm text-muted">
            <StatusMark tone={prTone[word]} mark={word === 'Merged' ? 'merge' : undefined} still />
            {word}
          </span>
        )}
      </header>
      <div data-commits className={cn('overflow-y-auto [mask-image:linear-gradient(to_bottom,black_calc(100%-0.75rem),transparent)]', compact ? 'min-h-7' : 'max-h-42')}>
        <GitGraphView graph={graph} head={headContent} onExpand={() => setExpanded(true)} />
      </div>
      {compact && log && commits > 0 && (
        <Button variant="ghost" size="header" aria-expanded={open} onClick={() => setOpen(!open)} className="self-start">
          <ChevronRight aria-hidden className={cn('size-3 transition-transform motion-reduce:transition-none', open && 'rotate-90')} />
          {open ? 'Hide commits' : `Show ${commits} ${commits === 1 ? 'commit' : 'commits'}`}
        </Button>
      )}
      {pr && feedback && (compact ? (
        <p className="flex min-w-0 items-center gap-1.5 text-ui-sm text-muted">
          <StatusMark tone={ready.items[0]!.tone} label={ready.items[0]!.label} />
          <span className="min-w-0 truncate">{checkCounts(feedback.checks ?? [])}</span>
        </p>
      ) : (
        <>
          <CheckPills feedback={feedback} target={{ runId: run.id, workspaceId: run.workspace_id }} />
          <Reviews feedback={feedback} />
        </>
      ))}
      {!compact && !direct && (pr || log) && <ReadinessList ready={ready} />}
      {[...errors, ...(failure ? [failure] : [])].map((error, index) => (
        <Callout key={index} role="alert" tone="failed" className="whitespace-pre-wrap">{error}</Callout>
      ))}
      {/* The action keeps its place at the end; the status, which may say why a send failed, wraps beside it as text. */}
      <footer className="flex min-w-0 items-center gap-x-3">
        <p className={cn('min-w-0 flex-1 break-words text-ui-sm', said?.tone === 'failed' ? 'text-state-failed' : 'text-muted')}>{status}</p>
        {primary}
      </footer>
      <p aria-live="polite" className="sr-only">{announced}</p>
      {confirming && (
        <Confirm
          title={`${methodLabel[method]} #${confirming.pr.number}?`}
          description={
            <>
              Merges <span className="font-code">{confirming.pr.head_branch}</span> at{' '}
              <span className="font-code">{confirming.pr.head_oid.slice(0, 7)}</span> into{' '}
              <span className="font-code">{confirming.pr.base_branch}</span> on GitHub through the session's checkout. GitHub refuses it if
              either has changed.
            </>
          }
          action={methodLabel[method]}
          pending="Merging…"
          onConfirm={() => merge(confirming)}
          onDone={() => {}}
          onClose={() => setConfirming(null)}
        >
          <ReadinessList ready={confirming.ready} />
        </Confirm>
      )}
    </section>
  )
}
