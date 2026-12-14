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

function promptDetail(agent: AgentInfo | undefined, mode: LaunchMode, choice: State | null, explicit: boolean) {
  const native = agent?.source !== 'shipped'
    ? 'Custom agents keep their own launch commands.'
    : agent.name === 'pi'
      ? 'Pi has no built-in permission prompts.'
      : 'The agent can still act without asking.'
  if (mode === 'tui') {
    const change = agent?.switchable ? ' It also applies if you switch to Enhanced.' : ''
    return `This choice leaves terminal prompts unchanged. Attached subsessions can inherit this choice.${change} ${native}`
  }
  const ask = 'Tool requests sent to Cloudfield wait in Needs you.'
  if (mode === 'headless') {
    const acp = choice === 'ask' ? ask : 'Cloudfield allows eligible adapter requests once each.'
    return `${acp} This choice has no effect without an adapter. ${native}`
  }
  if (choice === 'ask') return `${ask} ${native}`
  if (!choice && agent?.source !== 'shipped') return `${native} Choose Always allow to let Cloudfield answer eligible tool requests.`
  if (explicit) return `Cloudfield chooses Allow once for each eligible tool request, even if you change your personal setting later. ${native} ${stillAsked}`
  return `Cloudfield chooses Allow once for each eligible tool request on your own and shared accounts. This follows your personal setting. ${native} ${stillAsked}`
}

export function permissionPromptSelection({ value, setting, mode, agent, defaults }: {
  value: State | null
  setting?: PermissionPrompts
  mode: LaunchMode
  agent?: AgentInfo
  defaults: boolean
}) {
  const memberChoice = implicitAllow(setting, defaults) ? undefined : setting?.state
  const selected = value ?? memberChoice ?? null
  const defaultLabel = mode === 'acp' && agent?.source === 'shipped' && setting ? 'Auto-allow' : 'Default'
  const label = choices.find((choice) => choice.value === selected)?.label ?? defaultLabel
  const detail = !setting && !value
    ? 'The server will use your setting for tool requests sent to Cloudfield.'
    : defaults ? promptDetail(agent, mode, selected, value !== null) : selected === 'allow' && stillAsked
  return { memberChoice, selected, defaultLabel, label, detail }
}

export function PermissionPromptsControl({ selection, onChange, disabled }: {
  selection: ReturnType<typeof permissionPromptSelection>
  onChange: (state: State | null) => void
  disabled: boolean
}) {
  const id = useId()
  const { memberChoice, selected, defaultLabel, detail } = selection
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
        {!memberChoice && <RadioPillsItem value="default">{defaultLabel}</RadioPillsItem>}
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
