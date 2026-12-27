import { useEffect, useLayoutEffect, useRef, useState } from 'react'
import { useAssistantAvailable } from '@/components/assistant/button'
import { Confirm } from '@/components/confirm'
import { MessagesSquare, X } from '@/components/icons'
import { Button } from '@/components/ui/button'
import { Callout } from '@/components/ui/callout'
import { CopyButton } from '@/components/ui/copy-button'
import { Dialog, DialogContent, DialogTitle } from '@/components/ui/dialog'
import { EmptyState } from '@/components/ui/empty-state'
import { Markdown } from '@/components/ui/markdown'
import { RelativeTime } from '@/components/ui/relative-time'
import { AssistantRow, LiveActivityRow, MessageRow } from '@/components/ui/timeline'
import { api } from '@/lib/api'
import { message } from '@/lib/format'
import { prefersReducedMotion } from '@/lib/hooks'
import { useKeybindings } from '@/lib/keybindings'
import { memberColor, memberName, resolveMember } from '@/lib/member-name'
import { play } from '@/lib/motion'
import type { SessionCommand } from '@/lib/session-types'
import { clipLabel } from '@/lib/status'
import type { SideQuestion } from '@/lib/types'
import { cn } from '@/lib/utils'
import { RunFileLinks } from '@/routes/files/path-link'
import { useRunAgent } from '@/routes/run/agent-context'
import { useStore } from '@/store'
import { assistantSwitchOn } from '@/store/assistant'
import type { RunRecord } from '@/store/runs'

export const sideQuestionsID = 'side-questions'

/** The dashboard's own command, which never reaches the agent. */
export const btwCommand: SessionCommand = { name: 'btw', description: 'Ask a side question without interrupting' }

/** The question a `/btw` draft asks, empty for a bare `/btw`; null for any other draft. */
export function sideQuestionOf(body: string): string | null {
  const match = /^\/btw(?:\s([\s\S]*))?$/.exec(body.trim())
  return match ? (match[1] ?? '').trim() : null
}

export function useSideQuestionMode(mode: string | undefined) {
  const entry = useRunAgent()?.agentEntry
  const available = useAssistantAvailable()
  const loaded = useStore((s) => s.agentList?.identity === s.identityKey && s.agentList != null)
  if (mode !== 'tui' && mode !== 'acp') return 'unknown'
  if (!entry && !loaded) return 'unknown'
  if (mode === 'tui' ? entry?.standard_side_questions : entry?.side_questions) return 'native'
  // Another member's custom CLI may be absent from this viewer's catalogue.
  if (!entry || entry.assistant_side_questions) return available ? 'assistant' : 'history'
  return 'unsupported'
}

export function assistantQuestionContext(standard: boolean) {
  return standard ? 'the session task, recent sent messages, and the agent’s latest report'
    : 'recent Chat messages, plans, subagent activity, the agent’s latest report, tool output, and code changes'
}

export async function postSideQuestion(runID: string, question: Parameters<typeof api.runSideAsk>[1], key: string, assistant?: 'tui' | 'acp') {
  const result = assistant
    ? await api.runSideAsk(runID, question, key, assistant)
    : await api.runSideAsk(runID, question, key)
  useStore.getState().upsertSideQuestion(result)
  useStore.getState().openSideQuestions(runID)
}

export function AssistantQuestionReview({ run, question, onClose, onAsk }: {
  run: RunRecord
  question: string
  onClose: () => void
  onAsk: () => Promise<void>
}) {
  const ready = useStore((s) => (!s.assistantStatus?.agent || s.assistantStatus.agent === 'claude') && s.assistantStatus?.agents.some((agent) => agent.name === 'claude' && agent.ready))
  return (
    <Confirm
      title="Ask your Claude Code Assistant?"
      description={(
        <>
          <span className="block">Claude Code receives your question and earlier side questions and answers. It also receives {assistantQuestionContext(run.mode === 'tui')}. No terminal captures. It can’t run tools.</span>
          <span className="mt-2 block">Usage is charged to your own Claude Code sign-in. Everyone with access to this session can see the question and answer.</span>
        </>
      )}
      action={ready ? 'Ask my Assistant' : 'Open Assistant settings'}
      pending={ready ? 'Asking…' : 'Opening…'}
      onClose={onClose}
      onConfirm={async () => {
        if (!assistantSwitchOn(useStore.getState())) throw new Error('Side questions are unavailable right now.')
        if (!ready) {
          useStore.getState().navigate('settings', { section: 'assistant' })
          return
        }
        await onAsk()
      }}
    >
      <blockquote className="max-h-32 overflow-y-auto rounded-md bg-chrome p-3 text-ui-sm break-words whitespace-pre-wrap">{question}</blockquote>
      {!ready && <p className="text-ui-sm text-muted">Set up Claude Code for your Assistant first. Your draft stays here.</p>}
    </Confirm>
  )
}

/**
 * Whether the session's Side questions panel shows in this frame, the one that carries the session's controls, and the
 * header's toggle for it. The panel and the subagent inspector share one place: the one opened last closes the other.
 */
export function useSideQuestionsPanel(run: RunRecord, controls: boolean, agentID: string | undefined, closeAgent: () => void) {
  const runID = run.id
  const mode = useSideQuestionMode(run.mode)
  const supported = mode !== 'unknown' && mode !== 'unsupported'
  const unseen = useStore((s) => s.sideQuestionsUnseen[runID] === true)
  const open = useStore((s) => s.sideQuestionsPanel?.runID === runID) && controls && supported
  useEffect(() => {
    if (open && agentID) closeAgent()
  }, [open])
  useEffect(() => {
    if (agentID) useStore.getState().closeSideQuestions(runID)
  }, [agentID])
  const shown = open && !agentID
  const onToggle = () => (shown ? useStore.getState().closeSideQuestions(runID) : useStore.getState().openSideQuestions(runID))
  return { shown, toggle: supported ? { open: shown, unseen, onToggle } : undefined }
}

const none: SideQuestion[] = []

function Answer({ text, enters }: { text: string; enters: boolean }) {
  const body = useRef<HTMLDivElement>(null)
  return (
    <div className={cn(enters && 'animate-entrance motion-reduce:animate-none')}>
      <AssistantRow actions={<span className="flex coarse:-ml-3.75"><CopyButton text={text} label="Copy the answer" source={body} /></span>}>
        <div ref={body}><Markdown text={text} /></div>
      </AssistantRow>
    </div>
  )
}

function Entry({ question, enters }: { question: SideQuestion; enters: boolean }) {
  const other = useStore((s) => s.info?.member.id !== question.asker_member_id)
  const name = useStore((s) => memberName(s, question.asker_member_id))
  const color = useStore((s) => memberColor(resolveMember(s, question.asker_member_id).member))
  // An answer that lands while the panel shows its question enters; one read with the list is already there.
  const [waited] = useState(question.state === 'pending')
  return (
    <li className={cn('flex flex-col gap-3', enters && 'animate-entrance motion-reduce:animate-none')}>
      <MessageRow
        author={other ? name : undefined}
        border={other ? { color } : undefined}
        meta={(
          <>
            {other && <span aria-hidden>/</span>}
            <span className="shrink-0 whitespace-nowrap"><RelativeTime at={question.created_at} /></span>
          </>
        )}
      >
        {question.question}
      </MessageRow>
      {question.state === 'pending' && <LiveActivityRow tone="working">Answering…</LiveActivityRow>}
      {question.state === 'answered' && <Answer text={question.answer ?? ''} enters={waited} />}
      {question.state === 'failed' && (
        <div className={cn('pl-6', waited && 'animate-entrance motion-reduce:animate-none')}>
          <Callout tone="failed" title="Not answered">{question.error}</Callout>
        </div>
      )}
    </li>
  )
}

function SideQuestionList({ runID }: { runID: string }) {
  const mode = useStore((s) => s.runs[runID]?.mode)
  const standard = mode === 'tui'
  const sideMode = useSideQuestionMode(mode)
  const assistant = sideMode === 'assistant'
  const harness = useRunAgent()?.agentEntry?.name
  const context = assistant ? `With your approval, your Claude Code Assistant sees your question and earlier side questions and answers. It also receives ${assistantQuestionContext(standard)}. It can’t run tools or see terminal captures.`
    : !standard ? 'Answers use the conversation and recorded activity. They can’t run tools.'
    : harness === 'claude' ? 'Answers use Claude’s saved conversation, without tools or raw terminal contents.'
    : 'Answers use only the session task, recent sent user messages and the latest report, without tools or raw terminal contents.'
  const questions = useStore((s) => s.sideQuestions[runID] ?? none)
  const events = useStore((s) => s.sideQuestionEvents[runID] ?? 0)
  const [failure, setFailure] = useState<string>()
  // The questions the first read named: only those added after it enter.
  const [read, setRead] = useState<Set<string> | null>(null)
  useEffect(() => {
    let current = true
    api.runSideList(runID).then(
      (list) => {
        if (!current) return
        useStore.getState().setSideQuestions(runID, list)
        setFailure(undefined)
        setRead((held) => held ?? new Set(useStore.getState().sideQuestions[runID]!.map((q) => q.id)))
      },
      (err: unknown) => {
        if (current) setFailure(message(err))
      },
    )
    return () => {
      current = false
    }
  }, [runID, events])

  const states = useRef(new Map<string, SideQuestion['state']>())
  const [said, setSaid] = useState('')
  useEffect(() => {
    for (const q of questions) {
      if (states.current.get(q.id) === 'pending' && q.state !== 'pending') {
        setSaid(`Side question “${clipLabel(q.question)}” ${q.state === 'answered' ? 'answered' : `not answered: ${q.error ?? ''}`}`)
      }
      states.current.set(q.id, q.state)
    }
  }, [questions])

  const scroller = useRef<HTMLDivElement>(null)
  useLayoutEffect(() => {
    scroller.current?.scrollTo({ top: scroller.current.scrollHeight })
  }, [questions.length, questions.at(-1)?.state])

  return (
    <>
      <div ref={scroller} className="flex min-h-0 flex-1 flex-col gap-4 overflow-y-auto px-3 pt-2 pb-4">
        {failure && <Callout tone="failed" role="alert">{failure}</Callout>}
        {questions.length > 0 ? (
          <ol className="flex flex-col gap-6">
            {questions.map((q) => <Entry key={q.id} question={q} enters={read !== null && !read.has(q.id)} />)}
          </ol>
        ) : read && (
          <EmptyState icon={<MessagesSquare />} title="No side questions yet">
            {sideMode === 'history' ? 'Questions and answers shared with this session appear here.' : (
              <>Type <code className="font-code">/btw</code> and a question in the composer. The agent keeps working, and the question stays out of its conversation.</>
            )}
          </EmptyState>
        )}
      </div>
      {sideMode !== 'history' && (assistant || standard || questions.length > 0) && <p className="shrink-0 border-t border-seam px-3 py-2 text-ui-xs text-muted">{context}</p>}
      <p role="status" className="sr-only">{said}</p>
    </>
  )
}

/**
 * The session's side questions, oldest first. Docked beside the session when `inline`, else a side sheet, and a bottom
 * sheet on phones. Mounted only while open: it leaves at once.
 */
export function SideQuestionsPanel({ runID, inline, mobile, fallback }: {
  runID: string
  inline: boolean
  mobile: boolean
  /** Where the keyboard goes on close, in order, when what had it at open cannot take it back. */
  fallback: () => (HTMLElement | null | undefined)[]
}) {
  const [opener] = useState(() => (document.activeElement instanceof HTMLElement && document.activeElement !== document.body ? document.activeElement : null))
  const giveFocusBack = () => {
    for (const target of [opener, ...fallback()]) {
      target?.focus()
      if (target && document.activeElement === target) return
    }
  }
  const run = useStore((s) => s.runs[runID])
  const asked = useStore((s) => s.sideQuestionsPanel?.asked ?? false)
  // Only an open the viewer asked for slides in; one shown again by a session switch appears at once.
  const [slides] = useState(asked)
  useLayoutEffect(() => {
    if (asked) useStore.getState().openSideQuestions(runID, false)
  }, [asked, runID])
  const aside = useRef<HTMLElement>(null)
  useLayoutEffect(() => {
    if (!slides || !inline || prefersReducedMotion()) return
    const slide = play(aside.current!, [{ translate: '100%' }, { translate: 'none' }], { duration: '--duration-220', easing: '--ease-sheet' })
    // Held for the frame that paints what the open mounted, as the panel column's slide is.
    slide.pause()
    requestAnimationFrame(() => requestAnimationFrame(() => slide.play()))
  }, [])
  const close = () => {
    useStore.getState().closeSideQuestions(runID)
    if (inline) giveFocusBack()
  }
  // Ahead of leaving the session; a sheet answers Escape itself.
  useKeybindings('run', inline ? { 'leave-run': close } : {})

  const body = (
    <>
      <div className="flex h-8 shrink-0 items-center gap-1.5 pr-1 pl-3 coarse:h-11">
        <MessagesSquare aria-hidden className="size-3.5 shrink-0 text-muted" />
        <h2 className="min-w-0 flex-1 truncate text-ui-sm font-medium">Side questions</h2>
        <Button variant="ghost" size="icon-sm" label="Close side questions" hint="Close" onClick={close}>
          <X />
        </Button>
      </div>
      {run ? <RunFileLinks run={run}><SideQuestionList runID={runID} /></RunFileLinks> : <SideQuestionList runID={runID} />}
    </>
  )
  if (inline) {
    return (
      <aside ref={aside} id={sideQuestionsID} aria-label="Side questions" className="flex w-[28rem] shrink-0 flex-col overflow-hidden rounded-panel bg-canvas shadow-panel">
        {body}
      </aside>
    )
  }
  return (
    <Dialog open onOpenChange={(open) => !open && close()}>
      <DialogContent
        id={sideQuestionsID}
        variant={mobile ? 'bottom' : 'side'}
        showCloseButton={false}
        aria-describedby={undefined}
        onOpenAutoFocus={(event) => {
          event.preventDefault()
          ;(event.currentTarget as HTMLElement).focus()
        }}
        onCloseAutoFocus={(event) => {
          // A phone's keyboard would rise over the chat; the opener takes the focus back there.
          if (mobile) return
          event.preventDefault()
          giveFocusBack()
        }}
        className={cn(mobile ? 'flex min-h-0 flex-col p-0 pb-[env(safe-area-inset-bottom)]' : 'w-[28rem]', !slides && 'animate-none')}
      >
        <DialogTitle className="sr-only">Side questions</DialogTitle>
        {body}
      </DialogContent>
    </Dialog>
  )
}
