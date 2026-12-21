import { type ReactNode, useEffect, useRef, useState } from 'react'
import { CircleCheck, CircleX, Info, TriangleAlert } from '@/components/icons'
import { ApiError, type Api, codeMethodNotFound } from '@/lib/api'
import type { AssistantAccount } from '@/lib/assistant-types'
import { errorSentence } from '@/lib/format'
import { cn } from '@/lib/utils'
import { useStore } from '@/store'
import { useCapability } from '@/store/hooks'

const vendor: Record<string, string> = { claude: 'Claude', codex: 'Codex' }

const marks: Partial<Record<AssistantAccount['state'], ReactNode>> = {
  same: <span className="flex h-lh shrink-0 items-center"><CircleCheck aria-hidden className="size-3.5 shrink-0 text-state-done" /></span>,
  other: <span className="flex h-lh shrink-0 items-center"><TriangleAlert aria-hidden className="size-3.5 shrink-0 text-state-warning" /></span>,
  expired: <span className="flex h-lh shrink-0 items-center"><Info aria-hidden className="size-3.5 shrink-0 text-icon-faint" /></span>,
  error: <span className="flex h-lh shrink-0 items-center"><CircleX aria-hidden className="size-3.5 shrink-0 text-state-failed" /></span>,
}

export function accountSentence(account: AssistantAccount, where: 'panel' | 'settings'): ReactNode {
  const name = vendor[account.agent] ?? account.agent
  const email = account.email ? ` (${account.email})` : ''
  switch (account.state) {
    case 'same':
      return <><span className="font-medium text-text">Same {name} account</span> as your sessions{email}.</>
    case 'other':
      return (
        <>
          <span className="font-medium text-text">Different {name} account:</span> the assistant does not use the account your sessions use.
          {' '}Your sessions: {account.email ? `${account.email}, ` : ''}<code className="font-code">{account.environment}</code>.
          {where === 'panel' && account.environment !== 'an API key' && ` To switch, select Sign in again in Settings > Assistant and sign in ${account.email ? `as ${account.email}` : "with your sessions' account"}.`}
        </>
      )
    case 'expired':
      return `Can't compare: your environment's ${name} token has expired. Start a session to refresh it.`
    case 'error':
      return <>Can't compare with your sessions' {name} account: <code className="font-code">{account.error}</code></>
    default:
      return null
  }
}

/** Whether the assistant's sign-in names the account your sessions use. Information only: it reads the environment's login and changes nothing. */
export function AssistantAccountCheck({ agent, client, className, where = 'settings' }: { agent: string; client: Api; className?: string; where?: 'panel' | 'settings' }) {
  const supported = useCapability().hasMethod('assistant.account')
  const assistantState = useStore((s) => s.assistantStatus?.state)
  // A start records the account and a session refreshes an expired token,
  // so only a check that compared nothing reads again.
  const found = useRef<{ state: typeof assistantState } | null>(null)
  const retry = found.current ? found.current.state : assistantState
  const [text, setText] = useState<{ check: AssistantAccount['state']; sentence: ReactNode } | null>(null)
  useEffect(() => {
    if (!supported) return
    let live = true
    setText(null)
    client.assistantAccount(agent).then(
      (account) => {
        if (!live) return
        if (account.state === 'same' || account.state === 'other') found.current = { state: retry }
        setText({ check: account.state, sentence: accountSentence(account, where) })
      },
      // A server behind a gateway that lists every method may not have it.
      (err: unknown) => live && setText(err instanceof ApiError && err.code === codeMethodNotFound ? null : { check: 'error', sentence: <>Can't compare with your sessions' account: <code className="font-code">{errorSentence(err)}</code></> }),
    )
    return () => {
      live = false
    }
  }, [agent, client, supported, retry, where])
  if (!text?.sentence) return null
  return (
    <p role="status" className={cn('flex gap-1.5 text-ui-sm break-words text-muted', className)}>
      {marks[text.check]}
      <span className="min-w-0">{text.sentence}</span>
    </p>
  )
}
