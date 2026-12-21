import { useEffect, type ReactNode } from 'react'
import { useAssistantAvailable } from '@/components/assistant/button'
import { Download, FolderGit2, GitBranch, KeyRound, ListFilter, Sparkles, SquareTerminal } from '@/components/icons'
import { Button } from '@/components/ui/button'
import { Callout } from '@/components/ui/callout'
import { EmptyState } from '@/components/ui/empty-state'
import { useSourceCheck } from '@/components/use-source-check'
import { api } from '@/lib/api'
import { useIsMobile } from '@/lib/breakpoints'
import { canLaunch } from '@/lib/commands'
import { memberName } from '@/lib/member-name'
import type { AgentInfo } from '@/lib/types'
import { useStore } from '@/store'
import type { OnboardingStep } from '@/store/ui'
import { useCapability, useOwnerFilter, useSelfRole, useWaitingForGrant } from '@/store/hooks'

/** A view the owner filter emptied. */
export function OwnerHidden({ ask, framed }: { ask?: ReactNode; framed?: boolean }) {
  const owner = useOwnerFilter()
  const you = useStore((s) => owner === s.info?.member.id)
  const name = useStore((s) => memberName(s, owner))
  return (
    <EmptyState
      icon={<ListFilter />}
      framed={framed}
      title={you ? 'No sessions of yours' : `No sessions of ${name}`}
      action={
        <div className="flex flex-wrap items-center justify-center gap-2">
          <Button size="sm" onClick={() => useStore.getState().setOwnerFilter('')}>Show everyone&apos;s sessions</Button>
          {ask}
        </div>
      }
    >
      The owner filter is set to {you ? 'you' : name}, so other people&apos;s sessions are hidden.
    </EmptyState>
  )
}

export function EmptyBoard({ agents, hiddenByOwner }: { agents: AgentInfo[] | null | 'unknown'; hiddenByOwner: boolean }) {
  const caps = useCapability()
  const role = useSelfRole()
  const hasWorkspace = useStore((s) => Object.keys(s.workspaces).length > 0)
  const waitingForGrant = useWaitingForGrant()
  const workspace = useStore((s) => s.workspaces[s.activeWorkspace])
  const openLaunch = useStore((s) => s.openLaunch)
  const mobile = useIsMobile()
  const { last: base, retry } = useSourceCheck(api, workspace?.id)
  useEffect(() => {
    window.addEventListener('focus', retry)
    return () => window.removeEventListener('focus', retry)
  }, [retry])
  const assistant = useAssistantAvailable()
  const ask = assistant && (
    <Button size="sm" variant="secondary" onClick={() => useStore.getState().setAssistantOpen(true)}>
      <Sparkles />
      Ask Cloudfield
    </Button>
  )
  const withAsk = (primary: React.ReactNode) => (
    <div className="flex flex-wrap items-center justify-center gap-2">
      {primary}
      {ask}
    </div>
  )

  const onboard = (step: OnboardingStep) => {
    const state = useStore.getState()
    if (workspace) state.setOnboardingWorkspace(workspace.id)
    state.setOnboardingStep(step)
    state.navigate('onboarding')
  }

  if (waitingForGrant) {
    const noAgent = Array.isArray(agents) && !agents.some((agent) => agent.installed)
    return (
      <EmptyState
        framed
        icon={<KeyRound />}
        title="Ask for workspace access"
        action={withAsk(
          <>
            <Button size="sm" onClick={() => onboard('Repository')}>Check workspace access</Button>
            {noAgent && <Button size="sm" variant="secondary" onClick={() => useStore.getState().navigate('agents')}>Set up an agent</Button>}
          </>,
        )}
      >
        Ask the workspace owner or a super admin for access.
      </EmptyState>
    )
  }
  if (!hasWorkspace) {
    return (
      <EmptyState
        framed
        icon={<FolderGit2 />}
        title="No workspace yet"
        action={withAsk(<Button size="sm" onClick={() => onboard('Repository')}>Add your repository</Button>)}
      >
        A workspace is a repository and the base branch every session starts from.
      </EmptyState>
    )
  }
  if (workspace && !base) return null
  if (workspace && base?.error && !base.missing) {
    return (
      <Callout role="alert" tone="failed" title="The base branch is not ready" actions={
        <Button size="sm" variant="secondary" onClick={() => useStore.getState().navigate('workspace', { workspaceId: workspace.id })}>Review repository</Button>
      }>
        {base.error}
      </Callout>
    )
  }
  if (workspace && base?.missing) {
    return (
      <EmptyState
        framed
        icon={<GitBranch />}
        title="Base branch missing"
        action={withAsk(<Button size="sm" onClick={() => onboard('Repository')}>Push your base branch</Button>)}
      >
        Sessions start from <code className="font-code">{workspace.base_branch}</code>, which the server cannot read yet:{' '}
        {base.error}
      </EmptyState>
    )
  }
  if (agents === null) return null
  if (Array.isArray(agents) && !agents.some((agent) => agent.installed)) {
    return (
      <EmptyState
        framed
        icon={<Download />}
        title="No agent installed"
        action={withAsk(<Button size="sm" onClick={() => useStore.getState().navigate('agents')}>Set up an agent</Button>)}
      >
        An agent is the coding CLI a session starts, such as Claude Code or Codex.
      </EmptyState>
    )
  }
  if (hiddenByOwner) return <OwnerHidden ask={ask} framed />
  return (
    <EmptyState
      framed
      icon={<SquareTerminal />}
      title="Start your first session"
      action={withAsk(canLaunch({ cap: caps, role }) && <Button size="sm" variant={mobile ? 'secondary' : 'primary'} data-launch-opener="home" onClick={openLaunch}>New session</Button>)}
    >
      A session is one agent on its own branch, in its own sandbox.
    </EmptyState>
  )
}
