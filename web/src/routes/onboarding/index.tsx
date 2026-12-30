import { useEffect, useRef, useState } from 'react'
import { useShallow } from 'zustand/react/shallow'
import { AgentPrompt } from '@/components/agent-prompt'
import { useAssistantAvailable } from '@/components/assistant/button'
import { ChevronLeft, Sparkles } from '@/components/icons'
import { Button } from '@/components/ui/button'
import { FadeStrip } from '@/components/ui/fade-strip'
import { StepIndicator } from '@/components/ui/step-indicator'
import { ViewHeader } from '@/components/view-header'
import { agentGuidesEnabled } from '@/lib/agent-guides'
import { api, type Api } from '@/lib/api'
import { useIsMobile } from '@/lib/breakpoints'
import type { Workspace } from '@/lib/types'
import { AgentStep } from '@/routes/onboarding/agent-step'
import { FirstRunStep } from '@/routes/onboarding/first-run-step'
import { RepositoryStep } from '@/routes/onboarding/repository-step'
import { registerRoute, type RouteProps } from '@/routes/registry'
import { useStore } from '@/store'
import { useCapability } from '@/store/hooks'
import { onboardingStepIndex, onboardingSteps } from '@/store/ui'

const setupPrompt = `Follow https://cloudfield.ai/onboard.md to finish setup with me.
Stop and tell me if you can’t read it all. Pause at each User step.`

/** What each step found, from what the store already holds. */
function useResults(current: number, furthest: number, skipped: boolean, workspace: Workspace | null): string[] {
  const ready = useStore(useShallow((s) => (s.agentList?.identity === s.identityKey ? s.agentList.agents : []).filter((agent) => agent.installed === true).map((agent) => agent.display_name || agent.name)))
  return onboardingSteps.map((step, i) => {
    if (i === current) return 'In progress'
    if (i > furthest) return 'Not started'
    if (step === 'Repository') return workspace ? `${workspace.name} on ${workspace.base_branch}` : 'Skipped'
    if (step === 'Agent' && skipped) return 'Skipped'
    if (step === 'Agent' && ready.length > 0) return ready.length === 1 ? `${ready[0]} ready` : `${ready.length} agents ready`
    return i < current ? 'Done' : 'Not started'
  })
}

export function OnboardingRoute({ client = api }: RouteProps & { client?: Api }) {
  const guided = agentGuidesEnabled()
  const caps = useCapability()
  const persistedStep = useStore((s) => s.onboardingStep)
  const persistedFurthest = useStore((s) => s.onboardingFurthest)
  const agentSkipped = useStore((s) => s.onboardingAgentSkipped)
  const setOnboardingStep = useStore((s) => s.setOnboardingStep)
  const onboardingWorkspace = useStore((s) => s.onboardingWorkspace)
  const onboardingSource = useStore((s) => s.onboardingSource)
  const workspace = useStore((s) => (onboardingWorkspace ? s.workspaces[onboardingWorkspace] ?? null : null))
  const [currentStep, setStepState] = useState(() => onboardingStepIndex(persistedStep))
  // Every step already reached stays reachable: a jump backwards must not
  // strand the member on a step whose own Back is gone.
  const furthest = Math.max(currentStep, onboardingStepIndex(persistedFurthest))
  const current = onboardingSteps[currentStep]
  // The open sub-screen of the current step; empty is the step's own screen.
  const [subStep, setSubStep] = useState('')

  const setStep = (next: number) => {
    setStepState(next)
    setSubStep('')
    setOnboardingStep(onboardingSteps[next])
  }

  const back =
    currentStep > 0 || subStep ? (
      <Button variant="secondary" onClick={() => (subStep ? setSubStep('') : setStep(currentStep - 1))}>
        <ChevronLeft aria-hidden />
        Back
      </Button>
    ) : null
  // A phone has its Assistant tab.
  const assistant = useAssistantAvailable()
  const mobile = useIsMobile()
  const results = useResults(currentStep, furthest, agentSkipped, workspace)
  const bar = useRef<HTMLDivElement>(null)
  useEffect(() => {
    bar.current?.querySelector('[aria-current="step"]')?.scrollIntoView({ block: 'nearest', inline: 'nearest' })
  }, [currentStep, results.join('|')])

  return (
    <div className="flex h-full min-w-0 flex-col">
      <ViewHeader
        title="Onboarding"
        actions={assistant && !mobile && (
          <Button size="sm" variant="secondary" className="coarse:focus-visible:-outline-offset-2" onClick={() => useStore.getState().setAssistantOpen(true)}>
            <Sparkles aria-hidden />
            Ask the Assistant
          </Button>
        )}
      />
      <div className="min-h-0 flex-1 overflow-y-auto [scrollbar-gutter:stable_both-edges]">
        <div className={`mx-auto flex w-full max-w-180 min-w-0 flex-col px-4 sm:px-6 ${guided ? 'gap-4 pt-4' : 'gap-9 pt-8'}`}>
          <div ref={bar} className="-mx-1.5 flex min-w-0">
            <FadeStrip className="scroll-px-5.5 px-1.5 py-1">
              <StepIndicator
                steps={[...onboardingSteps]}
                current={currentStep}
                reached={furthest}
                skipped={[...(workspace ? [] : [onboardingStepIndex('Repository')]), ...(agentSkipped ? [onboardingStepIndex('Agent')] : [])]}
                results={results}
                onJump={setStep}
                className="w-max"
              />
            </FadeStrip>
          </div>
          {guided && (
            <AgentPrompt
              title="Don’t want to do this yourself?"
              description="Paste this into the coding agent on your computer."
              prompt={setupPrompt}
              copyLabel="Copy setup prompt"
            />
          )}
          {current === 'Repository' && (
            <RepositoryStep
              client={client}
              caps={caps}
              workspace={workspace}
              local={onboardingSource === 'local'}
              back={back}
              onChoose={(w, source, accepted) => {
                const state = useStore.getState()
                state.upsertWorkspace(w)
                state.setOnboardingWorkspace(w.id)
                state.setActiveWorkspace(w.id)
                state.setOnboardingSource(source ?? (state.onboardingRepo?.workspace === w.id ? 'local' : 'remote'))
                if (accepted) setStep(onboardingStepIndex('Agent'))
              }}
              onLocalChange={(local) => useStore.getState().setOnboardingSource(local ? 'local' : 'remote')}
              onNext={() => setStep(onboardingStepIndex('Agent'))}
            />
          )}
          {current === 'Agent' && (
            <AgentStep
              client={client}
              caps={caps}
              back={back}
              setup={subStep}
              onSetup={setSubStep}
              onNext={(skipped) => {
                useStore.getState().setOnboardingAgentSkipped(skipped)
                setStep(onboardingStepIndex('First session'))
              }}
            />
          )}
          {current === 'First session' && (
            <FirstRunStep
              client={client}
              workspace={workspace}
              back={back}
              onBackToRepository={() => setStep(onboardingStepIndex('Repository'))}
              onBackToAgent={() => setStep(onboardingStepIndex('Agent'))}
            />
          )}
        </div>
      </div>
    </div>
  )
}

registerRoute('onboarding', OnboardingRoute)
