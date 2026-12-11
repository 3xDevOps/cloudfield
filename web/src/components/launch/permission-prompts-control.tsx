import { useId } from 'react'
import { Label } from '@/components/ui/label'
import { RadioPills, RadioPillsItem } from '@/components/ui/radio-pills'
import type { PermissionPrompts } from '@/lib/types'
import { stillAsked } from '@/routes/run/auto-allow'

type State = PermissionPrompts['state']

const choices: { value: State; label: string }[] = [
  { value: 'ask', label: 'Ask me' },
  { value: 'allow', label: 'Always allow' },
]

/**
 * Whether Cloudfield answers the new session's agent permission requests.
 * `setting` is the member's own, which the choice starts from and which a
 * launch that keeps it does not send.
 */
export function PermissionPromptsControl({ value, setting, onChange, disabled = false }: { value: State; setting: State; onChange: (state: State) => void; disabled?: boolean }) {
  const id = useId()
  return (
    <div className="flex flex-col gap-1">
      <Label asChild>
        <p id={`${id}-label`}>Permission prompts</p>
      </Label>
      <RadioPills
        aria-labelledby={`${id}-label`}
        aria-describedby={value === 'allow' ? `${id}-detail` : undefined}
        value={value}
        onValueChange={(next) => onChange(next as State)}
        disabled={disabled}
      >
        {choices.map((choice) => (
          <RadioPillsItem
            key={choice.value}
            value={choice.value}
            // A click on the choice already shown is a pick too, which the group's change event does not report.
            onClick={() => onChange(choice.value)}
            className="disabled:cursor-not-allowed disabled:opacity-50"
          >
            {choice.label}
            {choice.value === setting && <span className="text-ui-sm font-normal text-muted">Your setting</span>}
          </RadioPillsItem>
        ))}
      </RadioPills>
      {value === 'allow' && (
        <p id={`${id}-detail`} className="text-ui-sm text-muted">
          {stillAsked}
        </p>
      )}
    </div>
  )
}
