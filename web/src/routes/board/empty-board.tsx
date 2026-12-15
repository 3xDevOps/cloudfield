import { useEffect, useState, type ReactNode } from 'react'
import { useAssistantAvailable } from '@/components/assistant/button'
import { Sparkles } from '@/components/icons'
import { Button } from '@/components/ui/button'
import { Callout } from '@/components/ui/callout'
import { EmptyState } from '@/components/ui/empty-state'
import { api, ApiError } from '@/lib/api'
import { useIsMobile } from '@/lib/breakpoints'
import { canLaunch } from '@/lib/commands'
import { message } from '@/lib/format'
import { memberName } from '@/lib/member-name'
import type { AgentInfo } from '@/lib/types'
import { useStore } from '@/store'
import type { OnboardingStep } from '@/store/ui'
import { useCapability, useOwnerFilter, useSelfRole, useWaitingForGrant } from '@/store/hooks'

// files.tree answers protocol.CodeUnavailable only when the workspace has no repository yet.
const codeUnavailable = -32004

type BaseCheck = { workspace: string; missing: boolean; error: string | null }

/** A view the owner filter emptied. */
export function OwnerHidden({ ask }: { ask?: ReactNode }) {
  const owner = useOwnerFilter()
  const you = useStore((s) => owner === s.info?.member.id)
  const name = useStore((s) => memberName(s, owner))
  return (
    <EmptyState
      title={you ? 'No sessions of yours' : `No sessions of ${name}`}
      action={
        <div className="flex flex-wrap items-center justify-center gap-2">
          <Button onClick={() => useStore.getState().setOwnerFilter('')}>Show everyone&apos;s sessions</Button>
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
  const openDialog = useStore((s) => s.openPaletteDialog)
  const mobile = useIsMobile()
  const base = useBaseCheck(workspace?.id)
  const assistant = useAssistantAvailable()
  const ask = assistant && (
    <Button variant="secondary" onClick={() => useStore.getState().setAssistantOpen(true)}>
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
      // Wider than the other states so its three actions share a row; max-w-88 is the sentence width max-w-sm leaves them.
      <EmptyState
        className="max-w-xl"
        title="Ask for workspace access"
        action={withAsk(
          <>
            <Button onClick={() => onboard('Repository')}>Check workspace access</Button>
            {noAgent && <Button variant="secondary" onClick={() => useStore.getState().navigate('agents')}>Set up an agent</Button>}
          </>,
        )}
      >
        <span className="mx-auto block max-w-88">A workspace is a repository and the branch your sessions start from. Ask the workspace owner or a super admin for access.</span>
      </EmptyState>
    )
  }
  if (!hasWorkspace) {
    return (
      <EmptyState
        title="No workspace yet"
        action={withAsk(<Button onClick={() => onboard('Repository')}>Add your repository</Button>)}
      >
        A workspace is a repository and the base branch every session starts from.
      </EmptyState>
    )
  }
  if (workspace && base === undefined) return null
  if (workspace && base?.error && !base.missing) {
    return (
      <div className="p-4">
        <Callout role="alert" tone="failed" title="Cannot check the base branch">
          {base.error}
        </Callout>
      </div>
    )
  }
  if (workspace && base?.missing) {
    return (
      <EmptyState
        title="Base branch missing"
        action={withAsk(<Button onClick={() => onboard('Repository')}>Push your base branch</Button>)}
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
        title="No agent installed"
        action={withAsk(<Button onClick={() => useStore.getState().navigate('agents')}>Set up an agent</Button>)}
      >
        An agent is the coding CLI a session starts, such as Claude Code or Codex.
      </EmptyState>
    )
  }
  if (hiddenByOwner) return <OwnerHidden ask={ask} />
  return (
    <EmptyState
      title="No sessions yet"
      action={withAsk(canLaunch({ cap: caps, role }) && <Button variant={mobile ? 'secondary' : 'primary'} onClick={() => openDialog('launch')}>New session</Button>)}
    >
      A session is one agent working on its own branch in its own sandbox, a container or virtual machine on the server.
    </EmptyState>
  )
}

function useBaseCheck(workspaceID: string | undefined): BaseCheck | null | undefined {
  const caps = useCapability()
  const checks = caps.hasMethod('files.tree')
  const [check, setCheck] = useState<BaseCheck | null>(null)
  const [attempt, setAttempt] = useState(0)
  useEffect(() => {
    const recheck = () => setAttempt((n) => n + 1)
    window.addEventListener('focus', recheck)
    return () => window.removeEventListener('focus', recheck)
  }, [])
  useEffect(() => {
    if (!workspaceID || !checks) return
    let live = true
    api
      .filesTree({ workspace_id: workspaceID, path: '' })
      .then(() => live && setCheck({ workspace: workspaceID, missing: false, error: null }))
      .catch(
        (err: unknown) =>
          live &&
          setCheck({
            workspace: workspaceID,
            missing: err instanceof ApiError && err.code === codeUnavailable,
            error: message(err),
          }),
      )
    return () => {
      live = false
    }
  }, [workspaceID, checks, attempt])
  if (!checks) return null
  return check?.workspace === workspaceID ? check : undefined
}
