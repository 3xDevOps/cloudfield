import { useState, type ReactNode } from 'react'
import { ConfigPrompt } from '@/components/agents/config-prompt'
import { canConnectGitHub, GitHubConnection, supportsGitHubOAuth } from '@/components/github-connection'
import { Button } from '@/components/ui/button'
import { Collapsible, CollapsibleContent, CollapsibleTrigger } from '@/components/ui/collapsible'
import type { Api } from '@/lib/api'
import type { GitHubConnectResult } from '@/lib/types'
import { ProfileDialog } from '@/routes/members/personal'
import { GitHubSection } from '@/routes/onboarding/github-connect'
import type { Capability } from '@/lib/capability'
import { cn, focusRingInset } from '@/lib/utils'
import { useStore } from '@/store'
import { useCommandName } from '@/store/hooks'

function Extra({ title, summary, open, children }: { title: string; summary: string; open?: boolean; children: ReactNode }) {
  return (
    <Collapsible defaultOpen={open}>
      <CollapsibleTrigger className={cn(focusRingInset, 'min-h-11 gap-2 rounded-none px-3.5 py-2 [&>svg:first-child]:size-3.5 [&>svg:first-child]:text-icon-faint')}>
        <span className="flex min-w-0 flex-1 items-baseline gap-x-3 @max-md/extras:flex-col">
          <span className="shrink-0 font-medium text-text">{title}</span>
          <span className="min-w-0 truncate text-ui-sm text-muted @max-md/extras:whitespace-normal">{summary}</span>
        </span>
      </CollapsibleTrigger>
      <CollapsibleContent className="px-3.5 pt-1 pb-3.5 pl-9">{children}</CollapsibleContent>
    </Collapsible>
  )
}

export function canImportAgentConfig(caps: Capability) {
  return caps.hasMethod('config.roots') && caps.hasMethod('config.import')
}

export function AgentExtras({
  client,
  caps,
  identity = false,
  config = true,
  github,
  onConnectGitHub,
}: {
  client: Api
  caps: Capability
  identity?: boolean
  config?: boolean
  github: GitHubConnectResult | null
  onConnectGitHub: () => void
}) {
  const [profile, setProfile] = useState(false)
  const oauth = useStore((s) => canConnectGitHub(s.info)) && supportsGitHubOAuth(caps)
  const cli = useCommandName()
  return (
    <div className="@container/extras flex min-w-0 flex-col divide-y divide-seam overflow-hidden rounded-card bg-canvas shadow-card">
      {identity && caps.hasMethod('member.git') && (
        <Extra title="Git identity" summary="The author of your agents' commits">
          <p className="text-ui text-text">
            Your agents commit as the name and email in your Profile.{' '}
            <Button variant="link" onClick={() => setProfile(true)}>Set it in Profile</Button>
          </p>
          <ProfileDialog open={profile} onOpenChange={setProfile} client={client} />
        </Extra>
      )}
      <Extra title="GitHub" summary="Push branches and open pull requests as you" open={oauth || github !== null}>
        {oauth ? <GitHubConnection client={client} quiet /> : caps.hasMethod('github.connect') && caps.hasMethod('github.probe') ? (
          <GitHubSection connection={github} onOpen={onConnectGitHub} />
        ) : (
          <p className="text-ui text-text">
            Log in with <code className="font-code">gh auth login</code> in <code className="font-code">{cli} terminal</code>, then run{' '}
            <code className="font-code">{cli} github connect</code> from your linked computer.
          </p>
        )}
      </Extra>
      {config && canImportAgentConfig(caps) && (
        <Extra title="Agent config files" summary="Have your agent upload ~/.claude, ~/.codex and similar">
          <ConfigPrompt />
        </Extra>
      )}
    </div>
  )
}
