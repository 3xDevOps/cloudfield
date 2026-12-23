import { useCallback, useMemo, useState } from 'react'
import type * as React from 'react'
import { MessageSquare, Undo2 } from '@/components/icons'
import { Confirm } from '@/components/confirm'
import { Button } from '@/components/ui/button'
import { well } from '@/components/ui/code'
import { CommandDialog, CommandEmpty, CommandGroup, CommandInput, CommandItem, CommandList } from '@/components/ui/command'
import { RelativeTime } from '@/components/ui/relative-time'
import { api } from '@/lib/api'
import { errorSentence } from '@/lib/format'
import { memberName } from '@/lib/member-name'
import { allowed } from '@/lib/permissions'
import type { SessionCommand } from '@/lib/session-types'
import type { RoomMessage } from '@/lib/types'
import { cn } from '@/lib/utils'
import { useRunAgent } from '@/routes/run/agent-context'
import { useImplicitControl, type AgentTerminal } from '@/routes/run/agent-terminal'
import { composerDraft, restoreDraft, saveComposerDraft } from '@/routes/run/composer-state'
import type { RunNavigation } from '@/routes/run/header'
import { useStore } from '@/store'
import { useCapability, useSelf } from '@/store/hooks'
import { isTerminal, type RunRecord } from '@/store/runs'
import type { SessionRow } from '@/store/session-rows'
import { loadOlderItems, sessionLease } from '@/store/session-stream'
import { unwindsOf } from '@/store/session-unwind'

/** The dashboard's own command, which never reaches the agent. */
export const unwindCommand: SessionCommand = { name: 'unwind', description: 'Go back to an earlier message. Stops running processes and subagents.' }

type UserRow = Extract<SessionRow, { kind: 'user' }>

export interface RowUnwind {
  /** Messages from this item or before cannot be unwound to. */
  after: number
  to: (row: UserRow) => void
  undo: (seq: number) => Promise<void>
}

const interruptWaitMs = 20_000

/** Resolves once the agent's turn has ended. */
function turnEnd(runID: string): Promise<void> {
  const ended = () => useStore.getState().acpSessions[runID]?.state?.turn_in_flight !== true
  return new Promise((resolve, reject) => {
    if (ended()) return resolve()
    const stop = useStore.subscribe(() => {
      if (!ended()) return
      clearTimeout(timer)
      stop()
      resolve()
    })
    const timer = setTimeout(() => {
      stop()
      reject(new Error('The agent has not stopped its turn. Nothing was unwound.'))
    }, interruptWaitMs)
  })
}

/** What an unwind put in each session's message box, for its undo to take out again unless it was changed. */
const restored = new Map<string, ReturnType<typeof composerDraft>>()

function putBack(run: RunRecord, row: UserRow): void {
  const sent: Pick<RoomMessage, 'body' | 'mentions' | 'attachments' | 'idempotency_key'> = useStore.getState().roomMessages[run.id]?.find((m) => m.id === row.id) ?? { body: row.body, attachments: row.files }
  const empty = !composerDraft(run.id).body && composerDraft(run.id).images.length === 0
  restoreDraft(run.id, sent)
  if (empty) restored.set(run.id, composerDraft(run.id))
}

function takeOut(runID: string): void {
  const put = restored.get(runID)
  restored.delete(runID)
  const draft = composerDraft(runID)
  if (put && draft.body === put.body && draft.images === put.images) saveComposerDraft(runID, { body: '', images: [] })
}

const plural = (n: number, one: string) => `${n} ${one}${n === 1 ? '' : 's'}`

const quote = 'line-clamp-2 min-w-0 break-words whitespace-pre-wrap'

function UnwindConfirm({ row, later, run, agent, nav, onClose }: { row: UserRow; later: number; run: RunRecord; agent: AgentTerminal; nav: RunNavigation; onClose: () => void }) {
  const state = useStore((s) => s.acpSessions[run.id]?.state)
  const control = useImplicitControl(run, agent)
  const working = state?.turn_in_flight === true
  const tasks = (state?.tasks ?? []).map((task) => task.description || task.type || task.id)
  // The files as the message found them, which a turn that has not ended may still be recording.
  const recorded = useStore((s) => s.acpSessions[run.id]?.turns.some((turn) => turn.items.some((item) => item.kind === 'files') && turn.items.some((item) => item.seq === row.seq)) === true)
  const interrupt = () => new Promise<void>((resolve, reject) => {
    control.withControl(() => {
      const lease = sessionLease(useStore, run.id)
      return (lease ? api.runACPCancel(run.id, lease) : Promise.reject(new Error('This tab did not get control of the session. Nothing was unwound.'))).then(() => resolve(), reject)
    }, () => reject(new Error('This tab did not get control of the session. Nothing was unwound.')))
  })
  const unwind = async (how: { restore_files?: true }) => {
    if (useStore.getState().acpSessions[run.id]?.state?.turn_in_flight) {
      await interrupt()
      await turnEnd(run.id)
    }
    useStore.getState().upsertRun(await api.runUnwind(run.id, row.seq!, how, sessionLease(useStore, run.id)))
    putBack(run, row)
  }
  return (
    <Confirm
      title="Unwind to before this message?"
      description={`The agent forgets this message and ${later === 0 ? 'its reply' : `everything after it, ${later + 1} messages in all`}. This message’s text returns to the message box. ${recorded ? '' : 'Files stay as they are. '}You can undo this until the next message is sent.`}
      action={recorded ? 'Unwind, keep files' : 'Unwind'}
      alternative={recorded ? { action: 'Unwind and restore files', disabled: working, onConfirm: () => unwind({ restore_files: true }) } : undefined}
      pending="Unwinding…"
      tone={!recorded && (working || tasks.length > 0) ? 'danger' : undefined}
      onConfirm={() => unwind({})}
      focusAfter={nav.focusComposer}
      onClose={onClose}
    >
      <p className={cn(well, 'px-3 py-2 text-ui-sm')}><span className={quote}>{row.body}</span></p>
      <div className="flex flex-col gap-1 text-ui-sm text-muted">
        <p>{working ? 'Interrupts the agent’s turn, and stops' : 'Stops'} everything the agent is running: commands, subagents and workflows.</p>
        {tasks.length > 0 && (
          <ul className="list-disc space-y-0.5 pl-4 text-text">
            {tasks.slice(0, 5).map((task, index) => <li key={index} className="break-words">{task}</li>)}
            {tasks.length > 5 && <li className="text-muted">and {tasks.length - 5} more</li>}
          </ul>
        )}
      </div>
      {recorded && (
        <p className="text-ui-sm text-muted">
          {working ? 'To restore files too, cancel and interrupt the agent first.' : <><span className="text-text">Restoring reverts every file change since this message, including your own.</span> Commits and branches stay.</>}
        </p>
      )}
    </Confirm>
  )
}

function Picker({ run, targets, cleared, onPick, onClose }: { run: RunRecord; targets: UserRow[]; cleared: boolean; onPick: (row: UserRow) => void; onClose: () => void }) {
  const more = useStore((s) => s.acpSessions[run.id]?.more === true)
  const loading = useStore((s) => s.acpSessions[run.id]?.olderLoading === true)
  const self = useStore((s) => s.info?.member.id)
  const members = useStore((s) => s.members)
  const mergedInto = useStore((s) => s.mergedInto)
  const [query, setQuery] = useState('')
  // Newest first whatever is typed: a match is a message that holds the words, not a ranking.
  const needle = query.trim().toLowerCase()
  const shown = targets.filter((row) => row.body.toLowerCase().includes(needle))
  return (
    <CommandDialog open onOpenChange={(open) => { if (!open) onClose() }} title="Unwind to a message" description="Pick the message to go back to. The agent forgets it and everything after it." shouldFilter={false} showCloseButton={false}>
      <CommandInput value={query} onValueChange={setQuery} placeholder="Unwind to which message?" aria-label="Search your messages" />
      <CommandList>
        <CommandEmpty>{cleared ? 'This conversation was cleared with a command, so the agent cannot go back in it.' : targets.length === 0 ? 'No message to go back to.' : 'Nothing matches.'}</CommandEmpty>
        <CommandGroup value="messages">
          {shown.map((row) => (
            <CommandItem key={row.id} value={row.id} onSelect={() => onPick(row)} className="data-[selected=true]:[&_.text-muted]:text-text">
              <MessageSquare aria-hidden />
              <span className="flex min-w-0 flex-1 flex-col py-1.5">
                <span className={cn(quote, 'text-text')}>{row.body}</span>
                <span className="text-ui-sm text-muted tabular-nums">{(row.authorID ?? run.member_id) === self ? 'You' : memberName({ members, mergedInto }, row.authorID ?? run.member_id)} / <RelativeTime at={row.at} /></span>
              </span>
            </CommandItem>
          ))}
          {more && !cleared && (
            <CommandItem value="load-earlier" disabled={loading} onSelect={() => void loadOlderItems(useStore, api, run.id)}>
              {loading ? 'Loading earlier messages…' : 'Load earlier messages'}
            </CommandItem>
          )}
        </CommandGroup>
      </CommandList>
    </CommandDialog>
  )
}

/** Taking an Enhanced session's conversation back to an earlier message; without `pick` and `row` the viewer or the session cannot. */
export function useUnwind(run: RunRecord, agent: AgentTerminal, nav: RunNavigation, rows: SessionRow[]): { pick?: () => void; row?: RowUnwind; dialog: React.ReactNode } {
  const entry = useRunAgent()?.agentEntry
  const self = useSelf(run.workspace_id)
  const served = useCapability().hasMethod('run.unwind')
  const steerOthers = useStore((s) => s.workspaces[run.workspace_id]?.steer_others)
  const turns = useStore((s) => s.acpSessions[run.id]?.turns)
  const after = useMemo(() => unwindsOf(turns ?? []).start, [turns])
  const [asking, setAsking] = useState<'pick' | UserRow>()
  const can = served && entry?.unwindable === true && run.mode === 'acp' && !isTerminal(run.status) && run.sandbox?.state !== 'none' &&
    allowed('steer', self, { owner: run.member_id, protected: run.protected, steerOthers })
  const pick = useCallback(() => setAsking('pick'), [])
  const undo = useCallback(async (seq: number) => {
    useStore.getState().upsertRun(await api.runUnwind(run.id, seq, { undo: true }, sessionLease(useStore, run.id)))
    takeOut(run.id)
  }, [run.id])
  const row = useMemo(() => (can ? { after, to: setAsking, undo } : undefined), [can, after, undo])

  let dialog: React.ReactNode = null
  if (asking && can) {
    const held = rows.filter((held): held is UserRow => held.kind === 'user' && !held.unwound && (held.delivery === undefined || held.delivery === 'Sent'))
    dialog = asking === 'pick'
      ? <Picker run={run} targets={held.filter((held) => held.seq !== undefined && held.seq > after).reverse()} cleared={after === Infinity} onPick={setAsking} onClose={() => setAsking(undefined)} />
      : (
        <UnwindConfirm
          row={asking}
          later={held.length - 1 - held.findIndex((held) => held.seq === asking.seq)}
          run={run}
          agent={agent}
          nav={nav}
          onClose={() => setAsking(undefined)}
        />
      )
  }
  return { pick: can ? pick : undefined, row, dialog }
}

/** Stands in the chat for the messages an unwind took out, which it shows and hides. */
export function UnwoundRow({ row, runID, undo }: { row: Extract<SessionRow, { kind: 'unwound' }>; runID: string; undo?: RowUnwind['undo'] }) {
  const open = useStore((s) => s.expandedRows[runID]?.[row.id] ?? false)
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState<string>()
  const toggle = () => {
    useStore.getState().setSessionRow(runID, row.id, !open)
    // Following the newest message would scroll this row away as the others appear.
    if (!open) useStore.getState().revealSessionRow(runID, row.id)
  }
  const press = () => {
    setBusy(true)
    setError(undefined)
    undo!(row.seq).catch((err: unknown) => setError(errorSentence(err))).finally(() => setBusy(false))
  }
  return (
    <div className="flex flex-col gap-1 text-ui-sm text-muted">
      <div className="flex min-h-7 min-w-0 items-center gap-1">
        <Undo2 aria-hidden className="mr-1 size-3.5 shrink-0 text-icon-faint" />
        <span className="min-w-0">Unwound {plural(row.messages, 'message')}{row.files && ', files restored'}</span>
        <Button variant="ghost" size="sm" aria-expanded={open} aria-label={open ? 'Hide the unwound messages' : 'Show the unwound messages'} onClick={toggle}>{open ? 'Hide' : 'Show'}</Button>
        {undo && row.undoable && <Button variant="ghost" size="sm" disabled={busy} aria-label="Undo the unwind" onClick={press}>{busy ? 'Undoing…' : 'Undo'}</Button>}
        <span aria-hidden className="h-px min-w-4 flex-1 bg-seam max-md:hidden" />
        <span className="shrink-0 pl-1 max-md:hidden text-icon-faint tabular-nums"><RelativeTime at={row.at} /></span>
      </div>
      {error && <p role="alert" className="text-state-failed">{error}</p>}
    </div>
  )
}
