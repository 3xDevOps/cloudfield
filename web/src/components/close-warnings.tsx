import { isAdminRole } from '@/lib/permissions'
import { useEffect, useState, type ReactNode } from 'react'
import { toast } from 'sonner'
import {
  AlertDialog,
  AlertDialogAction,
  AlertDialogCancel,
  AlertDialogContent,
  AlertDialogDescription,
  AlertDialogFooter,
  AlertDialogHeader,
  AlertDialogTitle,
} from '@/components/ui/alert-dialog'
import { CloudOff, GitBranch, GitPullRequest, Hourglass, Lock, MessageSquare, Network } from '@/components/icons'
import { Button } from '@/components/ui/button'
import { well } from '@/components/ui/code'
import { RelativeTime } from '@/components/ui/relative-time'
import { cn, focusRingShown } from '@/lib/utils'
import { closeChangedText, closeState, readCloseCheck } from '@/lib/close-check'
import { useCommandRunner } from '@/lib/commands'
import { useReturnFocus } from '@/lib/hooks'
import { runLabel } from '@/lib/status'
import type { CloseOutcome, CloseWarning, CloseWarningKind, Run, RunCloseCheck } from '@/lib/types'
import { useStore } from '@/store'
import { useSelf } from '@/store/hooks'

/** Undefined until the server answers. */
export function useCloseCheck(runID: string | null, outcome?: CloseOutcome): RunCloseCheck | undefined {
  const [check, setCheck] = useState<RunCloseCheck>()
  useEffect(() => {
    setCheck(undefined)
    if (!runID) return
    let live = true
    void readCloseCheck(runID, outcome).then((read) => {
      if (live) setCheck(read)
    })
    return () => {
      live = false
    }
  }, [runID, outcome])
  return check
}

const order: CloseWarningKind[] = ['pull_request', 'unmerged_work', 'unpublished', 'messages', 'awaited', 'subsessions', 'beside_subsessions', 'kept_subsessions', 'protected']

const icons: Record<CloseWarningKind, typeof Lock> = {
  pull_request: GitPullRequest,
  unmerged_work: GitBranch,
  awaited: Hourglass,
  subsessions: Network,
  kept_subsessions: Network,
  beside_subsessions: Network,
  messages: MessageSquare,
  protected: Lock,
  unpublished: CloudOff,
}

/** The height a confirmation without its own scrolling body gives the warnings, so its buttons stay in view. */
export const warningScroll = 'max-h-[min(50dvh,24rem)] overflow-y-auto'

export const byRisk = (a: CloseWarning, b: CloseWarning) => order.indexOf(a.kind) - order.indexOf(b.kind)

/** onLeave closes whatever dialog shows the warnings before a session link navigates away; a dialog that does not scroll its body passes a height limit in className. */
export function CloseWarnings({ check, run, onLeave, className }: { check: RunCloseCheck; run: Run; onLeave: () => void; className?: string }) {
  const listed = check.warnings.filter((warning) => !warning.subsession).sort(byRisk)
  const working = run.state === 'working'
  if (!working && !check.error && listed.length === 0) return null
  return (
    <div className={cn('flex flex-col gap-2 text-ui-sm', className)}>
      {working && <p>The agent is still working; closing stops it.</p>}
      {check.error && <p role="alert" className="break-words text-state-failed">Could not check what closing affects: {check.error.message}</p>}
      {listed.length > 0 && (
        <ul aria-label="What closing affects" className="flex flex-col gap-1.5">
          <Lines warnings={listed} run={run} onLeave={onLeave} all={check.warnings} />
        </ul>
      )}
    </div>
  )
}

/** Warning lines alone, for a list that shows each session's own warnings. `closed` says no close is ahead, as for a session kept from the archive, so no line says what closing does. */
export function CloseWarningLines({ check, run, onLeave, closed }: { check: RunCloseCheck; run: Run | undefined; onLeave: () => void; closed?: boolean }) {
  if (check.error) return <p className="break-words text-state-failed">Could not check: {check.error.message}</p>
  return (
    <ul className="flex flex-col gap-1.5 text-ui-sm text-muted">
      <Lines warnings={check.warnings.filter((warning) => !warning.subsession).sort(byRisk)} run={run} onLeave={onLeave} all={check.warnings} closed={closed} />
    </ul>
  )
}

/** Several pull requests of one session read as one line of numbers. */
function Lines({ warnings, run, onLeave, all, closed }: {
  warnings: CloseWarning[]
  run: Run | undefined
  onLeave: () => void
  all: CloseWarning[]
  closed?: boolean
}) {
  const prs = warnings.filter((warning) => warning.kind === 'pull_request' && warning.number && warning.url)
  return warnings.map((warning) => {
    if (prs.includes(warning)) {
      return warning === prs[0] ? <Line key="pull_requests" warning={warning}><PullRequests prs={prs} closed={closed} /></Line> : null
    }
    return (
      <Line key={warning.kind + (warning.url ?? '')} warning={warning}>
        {warning.kind === 'subsessions'
          ? <Subsessions warning={warning} warnings={all} onLeave={onLeave} closed={closed} />
          : <Explain warning={warning} run={run} onLeave={onLeave} closed={closed} />}
      </Line>
    )
  })
}

/** What comes before item `i` of `n` in a sentence's list: "a, b and c". */
const joiner = (i: number, n: number) => (i === 0 ? '' : i === n - 1 ? ' and ' : ', ')

function PullRequests({ prs, closed }: { prs: CloseWarning[]; closed?: boolean }) {
  const oldest = prs.map((pr) => pr.observed_at).filter((at) => at !== undefined).sort()[0]
  const checked = oldest ? <>when Cloudfield last checked <RelativeTime at={oldest} /></> : 'when Cloudfield last checked'
  const links = prs.map((pr, i) => (
    <span key={pr.url}>
      {joiner(i, prs.length)}
      <a href={pr.url} target="_blank" rel="noreferrer" className="whitespace-nowrap text-accent hover:underline">{prRef(pr)}</a>
    </span>
  ))
  return prs.length === 1
    ? <>Pull request {links} was open {checked}.{!closed && ' Closing leaves it open.'}</>
    : <>{prs.length} pull requests were open {checked}: {links}.{!closed && ' Closing leaves them open.'}</>
}

/** owner/repo#n, read from the pull request's GitHub URL. */
function prRef(pr: CloseWarning): string {
  const [owner, repo] = new URL(pr.url!).pathname.split('/').slice(1, 3)
  return `${owner}/${repo}#${pr.number}`
}

function Line({ warning, children }: { warning: CloseWarning; children: ReactNode }) {
  const Icon = icons[warning.kind]
  return (
    <li className="flex min-w-0 gap-2 break-words">
      <span className="flex h-lh shrink-0 items-center"><Icon aria-hidden className="size-3.5 shrink-0 text-icon-faint" /></span>
      <div className="min-w-0">{children}</div>
    </li>
  )
}

/** The open ones, then the ended ones listed for warnings of their own. `count` is the open ones, those the viewer cannot see included. */
function Subsessions({ warning, warnings, onLeave, closed }: { warning: CloseWarning; warnings: CloseWarning[]; onLeave: () => void; closed?: boolean }) {
  const ids = warning.run_ids ?? []
  const count = warning.count ?? 0
  const ended = count ? (warning.ended_run_ids ?? []) : ids
  const open = ids.filter((id) => !ended.includes(id))
  const lead = closed ? 'Open subsessions:'
    : count === 1 ? '1 subsession is still open. Closing stops it.' : `${count} subsessions are still open. Closing stops them.`
  return (
    <div className="flex flex-col gap-3">
      {count > 0 && <div><SubsessionList lead={lead} ids={open} others={warning.other_sessions} warnings={warnings} onLeave={onLeave} closed={closed} /></div>}
      {ended.length > 0 && <div><SubsessionList lead="Ended subsessions with open work:" ids={ended} warnings={warnings} onLeave={onLeave} closed={closed} /></div>}
    </div>
  )
}

function SubsessionList({ lead, ids, others = 0, warnings, onLeave, closed }: { lead: string; ids: string[]; others?: number; warnings: CloseWarning[]; onLeave: () => void; closed?: boolean }) {
  const runs = useStore((s) => s.runs)
  return (
    <>
      {lead}
      <ul className="mt-1 flex flex-col gap-1">
        {ids.map((id) => {
          const own = warnings.filter((warning) => warning.subsession === id).sort(byRisk)
          return (
            <li key={id}>
              <span className="font-medium text-text">{runs[id] ? runLabel(runs[id]) : id}</span>
              {own.length > 0 && (
                <ul className="mt-1 flex flex-col gap-1 pl-3">
                  <Lines warnings={own} run={runs[id]} onLeave={onLeave} all={warnings} closed={closed} />
                </ul>
              )}
            </li>
          )
        })}
        {others > 0 && <li>{otherSessions(others)}</li>}
      </ul>
    </>
  )
}

const instant = /(\d{4}-\d\d-\d\dT\d\d:\d\d:\d\dZ)/

/** The server writes times as RFC 3339; show them relative, with the exact time on hover. */
function WithTimes({ text }: { text: string }) {
  return text.split(instant).map((part, i) => (i % 2 ? <RelativeTime key={i} at={part} /> : part))
}

function Explain({ warning, run, onLeave, closed }: { warning: CloseWarning; run: Run | undefined; onLeave: () => void; closed?: boolean }) {
  const self = useSelf(run?.workspace_id)
  const others = warning.other_sessions ?? 0
  const sessions = (warning.run_ids?.length ?? 0) + others
  const named = <Runs ids={warning.run_ids ?? []} others={others} onLeave={onLeave} />
  switch (warning.kind) {
    case 'pull_request':
      return (
        <>
          <WithTimes text={warning.detail} />.{' '}
          {warning.url && <a href={warning.url} target="_blank" rel="noreferrer" className="whitespace-nowrap text-accent hover:underline">Open the pull request</a>}
        </>
      )
    case 'messages':
      if (sessions === 0) break
      return <>{warning.count} {warning.count === 1 ? 'message' : 'messages'} from {named} {warning.count === 1 ? 'is' : 'are'} unread or arrived in the last 30 minutes.{!closed && ' Closing means the agent never reads any still unread.'}</>
    case 'awaited':
      if (sessions === 0) break
      return <>{named} {sessions === 1 ? 'is' : 'are'} waiting for it to finish.{!closed && ` Closing wakes ${sessions === 1 ? 'it' : 'them'} with its outcome.`}</>
    case 'kept_subsessions':
      if (sessions === 0) break
      return <>{named} {sessions === 1 ? 'stays' : 'stay'} open{!closed && ' after this close'}. {sessions === 1 ? 'Its page says' : 'Their pages say'} why.</>
    case 'beside_subsessions':
      if (sessions === 0) break
      return <>{named} {sessions === 1 ? 'runs' : 'run'} in this session&apos;s VM{!closed && ` and ${sessions === 1 ? 'ends' : 'end'} with it`}. Files that are not committed go to {sessions === 1 ? 'its branch' : 'their branches'}, and files git ignores are deleted.</>
    case 'protected':
      if (run && self.id === run.member_id) return 'Protected. You can still close it as its owner.'
      if (run && isAdminRole(self.role)) return 'Protected. You can still close it as an admin.'
  }
  return `${warning.detail}.`
}

const otherSessions = (n: number) => `${n} other ${n === 1 ? 'session' : 'sessions'}`

function Runs({ ids, others, onLeave }: { ids: string[]; others: number; onLeave: () => void }) {
  const runs = useStore((s) => s.runs)
  const navigate = useStore((s) => s.navigate)
  const n = ids.length + (others > 0 ? 1 : 0)
  const links = ids.map((id, i) => (
    <span key={id}>
      {joiner(i, n)}
      <Button
        variant="link"
        className="inline shrink text-left text-ui-sm whitespace-normal wrap-anywhere"
        onClick={() => {
          onLeave()
          navigate('run', { runId: id })
        }}
      >
        {runs[id] ? runLabel(runs[id]) : id}
      </Button>
    </span>
  ))
  return <>{links}{others > 0 && joiner(ids.length, n) + otherSessions(others)}</>
}

export function CloseConfirmation() {
  const pending = useStore((s) => s.closeConfirmation)
  const run = useStore((s) => (pending ? s.runs[pending.check.run_id] : undefined))
  const dismiss = useStore((s) => s.dismissCloseConfirmation)
  const perform = useCommandRunner()
  const returnFocus = useReturnFocus()
  const gone = Boolean(pending && !run)
  useEffect(() => {
    if (gone) dismiss()
  }, [gone, dismiss])
  if (!pending || !run) return null
  return (
    <AlertDialog open onOpenChange={(open) => { if (!open) dismiss() }}>
      <AlertDialogContent {...returnFocus} size="md">
        <AlertDialogHeader className="min-w-0" icon={<pending.command.Icon />}>
          <AlertDialogTitle>Close this session anyway?</AlertDialogTitle>
          <p className="truncate text-ui font-medium text-text" title={runLabel(run)}>{runLabel(run)}</p>
          <AlertDialogDescription>
            {pending.description ?? <>{pending.command.label}: records it as {pending.outcome} and closes the session.</>}
          </AlertDialogDescription>
        </AlertDialogHeader>
        <div className={cn(well, 'min-w-0 px-3 py-2.5 empty:hidden')}>
          <CloseWarnings check={pending.check} run={run} onLeave={dismiss} className={warningScroll} />
        </div>
        <AlertDialogFooter className="flex-col md:flex-row">
          {/* Radix AlertDialog focuses Cancel when the confirmation opens. */}
          <AlertDialogCancel className={focusRingShown}>Cancel</AlertDialogCancel>
          <AlertDialogAction
            onClick={() => {
              dismiss()
              if (closeState(useStore.getState().runs[run.id]) !== pending.asked) {
                toast.info(closeChangedText)
                return
              }
              void perform(pending.command)
            }}
          >
            Close anyway
          </AlertDialogAction>
        </AlertDialogFooter>
      </AlertDialogContent>
    </AlertDialog>
  )
}
