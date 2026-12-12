import { useId } from 'react'
import { Label } from '@/components/ui/label'
import { RadioPills, RadioPillsItem } from '@/components/ui/radio-pills'
import type { AgentInfo, LaunchMode, PermissionPrompts } from '@/lib/types'
import { implicitAllow, stillAsked } from '@/routes/run/auto-allow'

type State = PermissionPrompts['state']

const choices: { value: State; label: string }[] = [
  { value: 'ask', label: 'Ask me' },
  { value: 'allow', label: 'Always allow' },
]

function promptDetail(agent: AgentInfo | undefined, mode: LaunchMode, choice: State | null) {
  const native = agent?.source !== 'shipped'
    ? 'Custom agents keep their own launch commands.'
    : agent.name === 'pi'
      ? 'Pi has no built-in permission prompts.'
      : choice === 'ask'
        ? 'Cloudfield removes the permission bypass where possible. The agent decides when to ask.'
        : 'Cloudfield starts the agent with its permission bypass, even on shared accounts.'
  if (mode === 'headless') {
    const acp = choice === 'ask' ? 'Adapter requests wait in Needs you.' : 'Adapters allow eligible requests once.'
    return `${native} ${acp} Headless commands may refuse actions that need input.`
  }
  if (mode !== 'acp') return native
  if (choice === 'ask') return `${native} Cloudfield leaves tool requests for you.`
  if (!choice && agent?.source !== 'shipped') return `${native} Choose Always allow to let Cloudfield answer eligible tool requests.`
  const scope = choice === 'allow'
    ? 'Cloudfield also chooses Allow once for eligible tool requests on any account, including shared accounts.'
    : 'Cloudfield also chooses Allow once for eligible tool requests on your account. Shared accounts, including fallbacks, still ask.'
  return `${native} ${scope} ${stillAsked}`
}

export function PermissionPromptsControl({ value, setting, mode, agent, defaults, onChange, disabled }: {
  value: State | null
  setting?: PermissionPrompts
  mode: LaunchMode
  agent?: AgentInfo
  defaults: boolean
  onChange: (state: State | null) => void
  disabled: boolean
}) {
  const id = useId()
  const memberChoice = implicitAllow(setting, defaults) ? undefined : setting?.state
  const selected = value ?? memberChoice ?? null
  const detail = !setting && !value
    ? 'The server will use your setting, which may bypass permission prompts.'
    : defaults ? promptDetail(agent, mode, selected) : selected === 'allow' && stillAsked
  return (
    <div className="flex flex-col gap-1">
      <Label asChild>
        <p id={`${id}-label`}>Permission prompts</p>
      </Label>
      <RadioPills
        aria-labelledby={`${id}-label`}
        aria-describedby={detail ? `${id}-detail` : undefined}
        value={selected ?? 'default'}
        onValueChange={(next) => onChange(next === 'default' ? null : next as State)}
        disabled={disabled}
        className="w-full flex-wrap"
      >
        {!memberChoice && <RadioPillsItem value="default">Default</RadioPillsItem>}
        {choices.map((choice) => (
          <RadioPillsItem
            key={choice.value}
            value={choice.value}
            // A click on the choice already shown is a pick too, which the group's change event does not report.
            onClick={() => onChange(choice.value)}
            className="disabled:cursor-not-allowed disabled:opacity-50"
          >
            {choice.label}
            {choice.value === memberChoice && <span className="text-ui-sm font-normal text-muted">Your setting</span>}
          </RadioPillsItem>
        ))}
      </RadioPills>
      {detail && <p id={`${id}-detail`} className="text-ui-sm text-muted">{detail}</p>}
    </div>
  )
}
