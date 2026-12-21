import { useState } from 'react'
import type * as React from 'react'
import { AssistantSignIn } from '@/components/assistant/sign-in'
import { CircleAlert, CircleHelp, GitMerge, List, type LucideIcon, Rocket, Shield, Sparkles, Wrench } from '@/components/icons'
import { AgentGlyph } from '@/components/ui/agent-glyph'
import { Button } from '@/components/ui/button'
import { Callout } from '@/components/ui/callout'
import { IconTile } from '@/components/ui/icon-tile'
import { InsetList, InsetListItem } from '@/components/ui/inset-list'
import { Kbd } from '@/components/ui/kbd'
import { api } from '@/lib/api'
import type { AssistantStatus } from '@/lib/assistant-types'
import { assistantAsk } from '@/lib/commands'
import { message } from '@/lib/format'
import { shortcutLabel } from '@/lib/keybindings'
import { useOpenPullRequest } from '@/routes/diff/publish-pr'
import { useStore } from '@/store'
import { refreshAssistant } from '@/store/assistant-stream'
import type { AttachedTarget } from '@/store/view-context'

interface Example {
  label: string
  text: string
  icon: LucideIcon
  /** What the prompt is about, sent even with page sharing off. */
  attachments?: AttachedTarget[]
}

const asked = (text: string, icon: LucideIcon, attachments?: AttachedTarget[]): Example => ({ label: text, text, icon, attachments })

const generalPrompts: Example[] = [
  asked("What's the status of my sessions?", List),
  { label: 'Launch a session to …', text: 'Launch a session to ', icon: Rocket },
  asked('Install Rust in my environment', Wrench),
]

/** The page's own prompts, each attached to what it is about: a run's follow its state, and nothing offers to merge a pull request the run does not have. */
function usePagePrompts(): Example[] {
  const route = useStore((s) => s.route)
  const runID = route.name === 'run' ? route.params.runId : undefined
  const run = useStore((s) => (runID ? s.runs[runID] : undefined))
  const pr = useOpenPullRequest(runID)
  if (run) {
    const target: AttachedTarget = { kind: 'run', workspace_id: run.workspace_id, run_id: run.id, label: run.id }
    const ask = assistantAsk(run)
    return [
      ...(ask ? [asked(ask.draft, run.status === 'failed' ? Wrench : CircleHelp, [target])] : []),
      ...(pr ? [asked('Review and merge when checks pass', GitMerge, [{ kind: 'pr', workspace_id: run.workspace_id, run_id: run.id, pr: pr.number, repository: pr.repository, label: `PR #${pr.number}` }])] : []),
    ]
  }
  return route.name === 'board' ? [asked('What needs me?', CircleAlert)] : []
}

/** The Assistant's mark, standing alone at the head of a start or setup. */
function Mark() {
  return <IconTile aria-hidden className="size-10.5 rounded-full bg-text/(--tone-wash) shadow-none [&_svg]:size-4"><Sparkles /></IconTile>
}

export function AssistantSetup({ status }: { status: AssistantStatus }) {
  const [signing, setSigning] = useState('')
  const signingIn = status.agents.find((agent) => agent.name === signing)
  if (signingIn) {
    return (
      <div className="flex min-h-0 flex-1 flex-col gap-3 overflow-y-auto p-4">
        <AssistantSignIn
          key={signingIn.name}
          agent={signingIn}
          onBack={() => setSigning('')}
          client={api}
          terminal={false}
          onDone={() => {
            setSigning('')
            void refreshAssistant(useStore, api)
          }}
        />
      </div>
    )
  }
  return (
    <div className="flex min-h-0 flex-1 flex-col gap-4 overflow-y-auto px-4 pt-6 pb-4">
      <div className="flex flex-col items-start gap-1.5">
        <Mark />
        <h3 className="mt-2.5 text-title text-text">Set up the Assistant</h3>
        <p className="text-ui text-muted">It manages your sessions and answers questions. It signs in on its own, apart from your sessions.</p>
      </div>
      {/* A short window would otherwise shrink the list inside this scroller and stack its rows over each other. */}
      <InsetList aria-label="Agents" className="shrink-0">
        {status.agents.map((agent) => (
          <InsetListItem key={agent.name}>
            <IconTile aria-hidden className="size-6 rounded-control-sm"><AgentGlyph agent={agent.name} colored /></IconTile>
            <div className="min-w-0 flex-1">
              <p className="truncate font-medium">{agent.display_name}</p>
              <p className="text-ui-sm break-words text-muted">{agent.ready ? 'Ready' : agent.reason}</p>
            </div>
            {!agent.ready && (
              <Button size="sm" variant="secondary" onClick={() => setSigning(agent.name)}>Sign in</Button>
            )}
          </InsetListItem>
        ))}
      </InsetList>
      <p className="text-ui-sm text-muted">Close this panel to keep working without the Assistant.</p>
    </div>
  )
}

export function AssistantFailed({ error }: { error?: string }) {
  const [busy, setBusy] = useState(false)
  const [retryError, setRetryError] = useState<string>()
  const retry = async () => {
    setBusy(true)
    setRetryError(undefined)
    try {
      useStore.getState().setAssistantStatus(await api.assistantStart({}))
    } catch (err) {
      setRetryError(message(err))
    } finally {
      setBusy(false)
    }
  }
  return (
    <Callout
      tone="failed"
      role="alert"
      title="The assistant stopped"
      className="mx-3 mt-2 mb-3 shrink-0"
      actions={<Button size="sm" variant="secondary" disabled={busy} onClick={() => void retry()}>{busy ? 'Retrying…' : 'Retry'}</Button>}
    >
      {retryError ?? error ?? 'The agent exited without saying why.'}
    </Callout>
  )
}

export function EmptyConversation({ autoApprove, account, onPick }: { autoApprove: boolean; account: React.ReactNode; onPick: (text: string) => void }) {
  const examples = [...usePagePrompts(), ...generalPrompts].slice(0, 4)
  return (
    <section aria-label="Suggestions" className="flex min-h-0 flex-1 flex-col items-center justify-center gap-4 overflow-y-auto px-4 py-4 text-center">
      <div className="flex max-w-75 flex-col items-center gap-1.5">
        <Mark />
        <h3 className="mt-2.5 text-title text-text">What should I do?</h3>
        <p className="flex items-start gap-1.5 text-ui text-muted">
          <span className="flex h-lh shrink-0 items-center"><Shield aria-hidden className="size-3.5 text-icon-faint" /></span>
          <span className="min-w-0">
            {autoApprove
              ? 'Acts with your permissions. Launches, messages and stops your sessions and saves your environment without asking.'
              : 'Acts with your permissions. Asks before it launches, messages or stops a session, or saves your environment.'}
          </span>
        </p>
        {account}
      </div>
      <div className="flex max-w-full flex-wrap justify-center gap-1.5">
        {examples.map(({ label, text, icon: Icon, attachments }) => (
          <Button
            key={label}
            size="sm"
            variant="secondary"
            className="h-auto min-h-7 max-w-full rounded-full py-1 text-left font-normal whitespace-normal"
            onClick={() => {
              onPick(text)
              if (attachments) useStore.getState().askAssistant({ draft: text, attachments })
            }}
          >
            <Icon aria-hidden className="text-icon-faint" />
            {label}
          </Button>
        ))}
      </div>
      <p className="flex items-center gap-1.5 text-ui-sm text-icon-faint coarse:hidden">
        <Kbd>{shortcutLabel('assistant')}</Kbd>
        opens the Assistant from anywhere
      </p>
    </section>
  )
}
