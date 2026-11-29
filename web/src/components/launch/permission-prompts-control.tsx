import { RadioGroup as RadioGroupPrimitive } from 'radix-ui'
import { useId } from 'react'
import { Label } from '@/components/ui/label'
import type { PermissionPrompts } from '@/lib/types'
import { cn, focusRingInset } from '@/lib/utils'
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
      <RadioGroupPrimitive.Root
        aria-labelledby={`${id}-label`}
        aria-describedby={`${id}-detail`}
        value={value}
        onValueChange={(next) => onChange(next as State)}
        disabled={disabled}
        className="grid grid-cols-2 gap-0.5 rounded-control bg-chrome p-0.5"
      >
        {choices.map((choice) => (
          <RadioGroupPrimitive.Item
            key={choice.value}
            value={choice.value}
            // A click on the choice already shown is a pick too, which the group's change event does not report.
            onClick={() => onChange(choice.value)}
            className={cn(
              focusRingInset,
              'flex min-h-7 min-w-0 cursor-pointer items-center gap-1.5 rounded-control px-2 py-1 text-left text-ui font-medium text-muted transition-colors duration-100 motion-reduce:transition-none coarse:min-h-11',
              'hover:enabled:bg-hover-chrome hover:enabled:text-text data-[state=checked]:bg-raised data-[state=checked]:text-text data-[state=checked]:ring-1 data-[state=checked]:ring-seam',
              'disabled:cursor-not-allowed disabled:opacity-50',
            )}
          >
            {choice.label}
            {choice.value === setting && <span className="text-ui-sm font-normal text-muted">Your setting</span>}
          </RadioGroupPrimitive.Item>
        ))}
      </RadioGroupPrimitive.Root>
      <p id={`${id}-detail`} className="text-ui-sm text-muted">
        Always allow makes Cloudfield allow the agent&apos;s tool requests in an Enhanced session. {stillAsked}
      </p>
    </div>
  )
}
