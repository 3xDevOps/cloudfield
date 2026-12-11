import { useId } from 'react'
import { modes, type Refusal } from '@/components/launch/modes'
import { Button } from '@/components/ui/button'
import { Label } from '@/components/ui/label'
import { RadioPills, RadioPillsItem } from '@/components/ui/radio-pills'
import { Tooltip } from '@/components/ui/tooltip'
import type { LaunchMode } from '@/lib/types'

export function ModeControl({
  label,
  value,
  onChange,
  refused = {},
  onSetUp,
}: {
  label: string
  value: LaunchMode | undefined
  onChange: (mode: LaunchMode) => void
  refused?: Partial<Record<LaunchMode, Refusal>>
  onSetUp: () => void
}) {
  const id = useId()
  const reasons = modes.flatMap(({ value: mode }) => (refused[mode] ? [{ mode, ...refused[mode] }] : []))
  const chosen = modes.find((mode) => mode.value === value)
  return (
    <div className="flex flex-col gap-1">
      <Label asChild>
        <p id={`${id}-label`}>{label}</p>
      </Label>
      <RadioPills aria-labelledby={`${id}-label`} value={value ?? ''} onValueChange={(next) => onChange(next as LaunchMode)} className="w-full flex-wrap">
        {modes.map((mode) => {
          const refusal = refused[mode.value]
          const item = (
            <RadioPillsItem
              key={mode.value}
              value={mode.value}
              disabled={Boolean(refusal)}
              aria-describedby={refusal ? `${id}-${mode.value}-description ${id}-${mode.value}-reason` : `${id}-${mode.value}-description`}
              className="disabled:cursor-not-allowed disabled:opacity-50"
            >
              {mode.label}
              <span id={`${id}-${mode.value}-description`} hidden>{mode.description}</span>
            </RadioPillsItem>
          )
          // A disabled button fires no pointer events, so the tooltip hangs on a wrapper.
          return refusal ? (
            <Tooltip key={mode.value} content={refusal.reason}>
              <span className="inline-flex">{item}</span>
            </Tooltip>
          ) : (
            item
          )
        })}
      </RadioPills>
      {chosen && <p className="text-ui-sm text-muted">{chosen.description}</p>}
      {reasons.map(({ mode, reason, setUp }) => (
        <p key={mode} id={`${id}-${mode}-reason`} className="text-ui-sm text-muted">
          {reason}
          {setUp && (
            <>
              {' '}
              <Button type="button" variant="link" size="sm" onClick={onSetUp}>
                Set up
              </Button>
            </>
          )}
        </p>
      ))}
    </div>
  )
}
