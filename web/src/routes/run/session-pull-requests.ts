import { useEffect, useRef } from 'react'
import { toast } from 'sonner'
import { create } from 'zustand'
import type { Tone } from '@/components/ui/status-dot'
import { api } from '@/lib/api'
import { message } from '@/lib/format'
import type { RecordedPullRequest, Run } from '@/lib/types'
import { targetLink } from '@/lib/watches'
import type { summarizePR } from '@/routes/diff/publish-pr'
import { useStore } from '@/store'
import { coalesce } from '@/store/coalesce'
import { useCapability } from '@/store/hooks'
import { isTerminal, type RunRecord } from '@/store/runs'

export type SessionPullRequest = Omit<RecordedPullRequest, 'checked_at'> & {
  checked_at?: string
  /** Only on a repo's tracked pull request, the one whose checks are read live. */
  checks?: ReturnType<typeof summarizePR>
}

// Share the open session's run.get read. Neither the recorded PRs nor the interruption comes with run.list.
const useRecorded = create<Record<string, { prs: RecordedPullRequest[]; interruption?: Run['last_interruption'] }>>(() => ({}))
const shown = new Set<string>()

useStore.subscribe((state, previous) => {
  if (state.identityKey !== previous.identityKey) useRecorded.setState({}, true)
  const reconnected = state.runSnapshots !== previous.runSnapshots
  if (!reconnected && state.prSeq === previous.prSeq && state.interruptionSeq === previous.interruptionSeq) return
  for (const runID of shown) {
    if (reconnected || state.prSeq[runID] !== previous.prSeq[runID] || state.interruptionSeq[runID] !== previous.interruptionSeq[runID]) read(runID)
  }
})

function read(runID: string) {
  coalesce(useRecorded, runID, async () => {
    const identity = useStore.getState().identityKey
    try {
      const { run, pull_requests } = await api.runWithPullRequests(runID)
      if (useStore.getState().identityKey === identity && shown.has(runID)) {
        useRecorded.setState({ [runID]: { prs: pull_requests ?? [], interruption: run.last_interruption } })
      }
    } catch (err) {
      toast.error(message(err))
    }
  })
}

export function useRecordedPullRequests(runID: string): RecordedPullRequest[] | undefined {
  return useRecorded((all) => all[runID]?.prs)
}

export function useLastInterruption(runID: string) {
  return useRecorded((all) => all[runID]?.interruption)
}

const staleMs = 10 * 60_000

/** Nothing reads an ended session's open pull requests from GitHub again by itself, so each page visit asks once per stale repo. */
export function useRecordedPullRequestReads(run: RunRecord) {
  useEffect(() => {
    shown.add(run.id)
    read(run.id)
    return () => {
      shown.delete(run.id)
      const { [run.id]: _closed, ...others } = useRecorded.getState()
      useRecorded.setState(others, true)
    }
  }, [run.id])
  const recorded = useRecordedPullRequests(run.id)
  const ended = isTerminal(run.status)
  const checkable = useCapability().hasMethod('run.pr.status')
  // The server answers run.pr.status only for whoever launched the session or owns its account; a handoff does not share the account.
  const own = useStore((s) => s.info?.member.id === (run.launched_by || run.member_id) || s.info?.member.id === (run.account_member_id || run.member_id))
  const asked = useRef(new Set<string>())
  useEffect(() => {
    if (!ended || !checkable || !own) return
    for (const pr of recorded ?? []) {
      const key = `${run.id}:${pr.repo ?? ''}`
      if (pr.state !== 'open' || asked.current.has(key) || Date.now() - Date.parse(pr.checked_at) < staleMs) continue
      asked.current.add(key)
      api.runPRStatus({ run_id: run.id, ...(pr.repo && { repo: pr.repo }) }).then(
        (result) => {
          if (result.error) toast.error(`run.pr.status: ${result.error}`)
          read(run.id)
        },
        (err: unknown) => toast.error(message(err)),
      )
    }
  }, [run.id, ended, checkable, own, recorded])
}

const same = (a: SessionPullRequest, b: Pick<SessionPullRequest, 'number' | 'repository'>) => a.number === b.number && a.repository.toLowerCase() === b.repository.toLowerCase()

/** Newest first, as `run.get` lists them, after the tracked pull requests the server has not recorded. */
export function joinPullRequests(recorded: RecordedPullRequest[], tracked: SessionPullRequest[], start?: Run['start_pr']): SessionPullRequest[] {
  const rows: SessionPullRequest[] = [
    ...tracked.filter((live) => !recorded.some((pr) => same(pr, live))),
    ...recorded.map((pr) => ({ ...pr, ...tracked.find((live) => same(pr, live)) })),
  ]
  // A launch names a PR, but says nothing about its current state. Count it just once, even before the first read.
  if (start && !rows.some((pr) => same(pr, start))) {
    rows.push({ ...start, state: 'at-launch', url: targetLink({ kind: 'pr', repo: start.repository, number: start.number }) })
  }
  return rows
}

const rank = (pr: SessionPullRequest) => (pr.state !== 'open' ? 2 : pr.checks ? 0 : 1)

export const byRank = (a: SessionPullRequest, b: SessionPullRequest) => rank(a) - rank(b)

const severity: Partial<Record<Tone, number>> = { failed: 3, working: 2, neutral: 1 }

export function leadPullRequest(rows: SessionPullRequest[], start?: Run['start_pr']): SessionPullRequest | undefined {
  const tracked = rows.filter((pr) => pr.checks && pr.state === 'open')
  const selected = start && rows.find((pr) => same(pr, start))
  return tracked.find((pr) => !pr.repo)
    ?? tracked.sort((a, b) => (severity[b.checks!.tone] ?? 0) - (severity[a.checks!.tone] ?? 0))[0]
    ?? (selected?.state === 'open' ? selected : undefined)
    ?? rows.find((pr) => pr.state === 'open')
    ?? rows.find((pr) => pr.checks && !pr.repo)
    ?? selected
    ?? rows[0]
}
