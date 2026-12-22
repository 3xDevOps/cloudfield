import { useId } from 'react'
import { levelTones, type LevelTone } from '@/components/ui/level-track'
import { RadioPills, RadioPillsItem } from '@/components/ui/radio-pills'
import { Tooltip } from '@/components/ui/tooltip'
import type { AgentInfo, LaunchMode, PermissionPrompts } from '@/lib/types'
import { cn } from '@/lib/utils'
import { implicitAllow, stillAsked } from '@/routes/run/auto-allow'

type State = PermissionPrompts['state']

const choices: { value: State; label: string }[] = [
  { value: 'ask', label: 'Ask me' },
  { value: 'allow', label: 'Always allow' },
]

const tones: Record<State | 'default', LevelTone> = { ask: 'safe', default: 'plain', allow: 'warning' }

/** How much the chosen value lets the agent do without asking. */
export const promptTone = (selection: ReturnType<typeof permissionPromptSelection>) => tones[selection.allows ? 'allow' : selection.selected ?? 'default']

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
  // The default entry allows as Always allow does wherever the server answers for the member's untouched setting.
  const allows = selected === 'allow' || (!selected && !!setting && (label === 'Auto-allow' || mode === 'headless'))
  // What the chosen value does, short enough for one tooltip line; `detail` is the whole sentence.
  const hint = !detail ? '' : !setting && !value ? 'Follows your setting for tool requests.'
    : mode === 'tui' ? 'Leaves terminal prompts as they are.'
    : selected === 'ask' ? 'Tool requests wait for you in Needs you.'
    : allows ? 'Allows eligible tool requests once each.'
    : 'Custom agents keep their own launch commands.'
  return { memberChoice, selected, defaultLabel, label, detail, hint, allows }
}

/** The choice as a segmented switch: a line on what it does is its tooltip, the whole sentence its description. */
export function PermissionPromptsControl({ selection, onChange, disabled }: {
  selection: ReturnType<typeof permissionPromptSelection>
  onChange: (state: State | null) => void
  disabled: boolean
}) {
  const id = useId()
  const { memberChoice, selected, defaultLabel, detail, hint } = selection
  // The switch unfolds only when this box grows, so it takes the line's width, not the switch's.
  return (
    <Tooltip content={hint}>
      <span className="flex min-w-0 flex-1">
        <RadioPills
          aria-label="Permission prompts"
          aria-describedby={detail ? `${id}-detail` : undefined}
          value={selected ?? 'default'}
          onValueChange={(next) => onChange(next === 'default' ? null : next as State)}
          disabled={disabled}
        >
          {!memberChoice && (
            <RadioPillsItem value="default"><span className={cn(!selected && levelTones[promptTone(selection)].name)}>{defaultLabel}</span></RadioPillsItem>
          )}
          {choices.map((choice) => (
            <RadioPillsItem
              key={choice.value}
              value={choice.value}
              // A click on the choice already shown is a pick too, which the group's change event does not report.
              onClick={() => onChange(choice.value)}
            >
              <span className={cn(choice.value === selected && levelTones[tones[choice.value]].name)}>{choice.label}</span>
              {choice.value === memberChoice && <span className="sr-only">Your setting</span>}
            </RadioPillsItem>
          ))}
        </RadioPills>
        {detail && <span id={`${id}-detail`} className="sr-only">{detail}</span>}
      </span>
    </Tooltip>
  )
}
