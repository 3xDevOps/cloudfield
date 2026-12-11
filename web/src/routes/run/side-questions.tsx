import { useEffect, useLayoutEffect, useRef, useState } from 'react'
import { MessageCircleDashed, X } from '@/components/icons'
import { Button } from '@/components/ui/button'
import { Callout } from '@/components/ui/callout'
import { CopyButton } from '@/components/ui/copy-button'
import { Dialog, DialogContent, DialogTitle } from '@/components/ui/dialog'
import { EmptyState } from '@/components/ui/empty-state'
import { Markdown } from '@/components/ui/markdown'
import { RelativeTime } from '@/components/ui/relative-time'
import { AssistantRow, LiveActivityRow, MessageRow } from '@/components/ui/timeline'
import { api, ApiError, codeMethodNotFound } from '@/lib/api'
import { message } from '@/lib/format'
import { prefersReducedMotion } from '@/lib/hooks'
import { useKeybindings } from '@/lib/keybindings'
import { memberName, resolveMember } from '@/lib/member-name'
import { play } from '@/lib/motion'
import type { SessionCommand } from '@/lib/session-types'
import type { SideQuestion } from '@/lib/types'
import { cn } from '@/lib/utils'
import { useStore } from '@/store'

export const sideQuestionsID = 'side-questions'

/** The dashboard's own command, which never reaches the agent. */
export const btwCommand: SessionCommand = { name: 'btw', description: 'Ask a side question without interrupting' }

/** The question a `/btw` draft asks, empty for a bare `/btw`; null for any other draft. */
export function sideQuestionOf(body: string): string | null {
  const match = /^\/btw(?:\s([\s\S]*))?$/.exec(body.trim())
  return match ? (match[1] ?? '').trim() : null
}

/** Whether the server and the session's agent answer side questions. */
export function useSideQuestionsSupported(runID: string): boolean {
  return useStore((s) => !!s.info?.features?.includes('side-questions') && s.acpSessions[runID]?.state?.side_questions === true)
}

/**
 * Whether the session's Side questions panel shows in this frame, the one that carries the session's controls, and the
 * header's toggle for it. The panel and the subagent inspector share one place: the one opened last closes the other.
 */
export function useSideQuestionsPanel(runID: string, controls: boolean, agentID: string | undefined, closeAgent: () => void) {
  const supported = useSideQuestionsSupported(runID)
  const open = useStore((s) => s.sideQuestionsPanel?.runID === runID) && controls
  useEffect(() => {
    if (open && agentID) closeAgent()
  }, [open])
  useEffect(() => {
    if (agentID) useStore.getState().closeSideQuestions(runID)
  }, [agentID])
  const shown = open && !agentID
  const onToggle = () => (shown ? useStore.getState().closeSideQuestions(runID) : useStore.getState().openSideQuestions(runID))
  return { shown, toggle: supported ? { open: shown, onToggle } : undefined }
}

const none: SideQuestion[] = []
const oldServer = 'This server has no side questions.'

function Answer({ text, enters }: { text: string; enters: boolean }) {
  const body = useRef<HTMLDivElement>(null)
  return (
    <div className={cn(enters && 'animate-entrance motion-reduce:animate-none')}>
      <AssistantRow actions={<CopyButton text={text} label="Copy the answer" source={body} />}>
        <div ref={body}><Markdown text={text} /></div>
      </AssistantRow>
    </div>
  )
}

function Entry({ question, enters }: { question: SideQuestion; enters: boolean }) {
  const other = useStore((s) => s.info?.member.id !== question.asker_member_id)
  const name = useStore((s) => memberName(s, question.asker_member_id))
  const color = useStore((s) => resolveMember(s, question.asker_member_id).member?.color)
  // An answer that lands while the panel shows its question enters; one read with the list is already there.
  const [waited] = useState(question.state === 'pending')
  return (
    <li className={cn('flex flex-col gap-3', enters && 'animate-entrance motion-reduce:animate-none')}>
      <MessageRow
        author={other ? name : undefined}
        border={other ? { color } : undefined}
        meta={(
          <>
            {other && <span aria-hidden>·</span>}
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
        if (current) setFailure(err instanceof ApiError && err.code === codeMethodNotFound ? oldServer : message(err))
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
      if (states.current.get(q.id) === 'pending' && q.state !== 'pending') setSaid(q.state === 'answered' ? 'Side question answered' : `Side question not answered: ${q.error ?? ''}`)
      states.current.set(q.id, q.state)
    }
  }, [questions])

  const scroller = useRef<HTMLDivElement>(null)
  useLayoutEffect(() => {
    scroller.current?.scrollTo({ top: scroller.current.scrollHeight })
  }, [questions.length])

  return (
    <>
      <div ref={scroller} className="flex min-h-0 flex-1 flex-col gap-4 overflow-y-auto px-3 pt-2 pb-4">
        {failure === oldServer ? <p className="text-ui-sm text-muted">{failure}</p> : (
          <>
            {failure && <Callout tone="failed" role="alert">{failure}</Callout>}
            {questions.length > 0 ? (
              <ol className="flex flex-col gap-6">
                {questions.map((q) => <Entry key={q.id} question={q} enters={read !== null && !read.has(q.id)} />)}
              </ol>
            ) : read && (
              <EmptyState icon={<MessageCircleDashed />} title="No side questions yet">
                Type /btw and a question in the composer. The agent keeps working, and the question stays out of its conversation.
              </EmptyState>
            )}
            {questions.length > 0 && <p className="text-ui-sm text-muted">Answers come from the conversation so far. Side questions cannot use tools.</p>}
          </>
        )}
      </div>
      <p role="status" className="sr-only">{said}</p>
    </>
  )
}

/**
 * The session's side questions, oldest first. Docked beside the session when `inline`, else a side sheet, and a bottom
 * sheet on phones. Mounted only while open: it leaves at once.
 */
export function SideQuestionsPanel({ runID, inline, mobile, onClosed }: {
  runID: string
  inline: boolean
  mobile: boolean
  /** Hands the keyboard back to the composer. */
  onClosed: () => void
}) {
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
    if (inline) onClosed()
  }
  // Ahead of leaving the session; a sheet answers Escape itself.
  useKeybindings('run', inline ? { 'leave-run': close } : {})

  const body = (
    <>
      <div className="flex h-8 shrink-0 items-center gap-1.5 pr-1 pl-3 coarse:h-11">
        <MessageCircleDashed aria-hidden className="size-3.5 shrink-0 text-muted" />
        <h2 className="min-w-0 flex-1 truncate text-ui-sm font-medium">Side questions</h2>
        <Button variant="ghost" size="icon-sm" label="Close side questions" hint="Close" onClick={close}>
          <X />
        </Button>
      </div>
      <SideQuestionList runID={runID} />
    </>
  )
  if (inline) {
    return (
      <aside ref={aside} id={sideQuestionsID} aria-label="Side questions" className="flex w-[28rem] shrink-0 flex-col border-l border-seam bg-canvas">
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
          onClosed()
        }}
        className={cn(mobile ? 'flex h-[calc(85dvh-var(--keyboard-inset,0px))] min-h-0 flex-col p-0' : 'w-[28rem]', !slides && 'animate-none')}
      >
        <DialogTitle className="sr-only">Side questions</DialogTitle>
        {body}
      </DialogContent>
    </Dialog>
  )
}
