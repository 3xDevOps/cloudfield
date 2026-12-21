import { OptionValue } from './option-value'
import { useId } from 'react'
import { MessageSquare, Moon, SquareTerminal } from '@/components/icons'
import { modeLabel, modes, type Refusal } from '@/components/launch/modes'
import { Button } from '@/components/ui/button'
import { Label } from '@/components/ui/label'
import { RadioPills, RadioPillsItem } from '@/components/ui/radio-pills'
import { Select, SelectContent, SelectItem, SelectSeparator, SelectTrigger, SelectValue } from '@/components/ui/select'
import { Tooltip } from '@/components/ui/tooltip'
import type { LaunchMode } from '@/lib/types'

const icons = { acp: MessageSquare, tui: SquareTerminal, headless: Moon }
const setUpItem = '@setup'

/** The mode as a pill in New session's tools row: each option says what it does, or why the agent cannot run it. */
export function ModeSelect({ value, onChange, refused = {}, onSetUp, disabled = false }: {
  value: LaunchMode
  onChange: (mode: LaunchMode) => void
  refused?: Partial<Record<LaunchMode, Refusal>>
  onSetUp: () => void
  disabled?: boolean
}) {
  const setUp = modes.find((mode) => refused[mode.value]?.setUp)
  const Icon = icons[value]
  return (
    <Select value={value} onValueChange={(next) => (next === setUpItem ? onSetUp() : onChange(next as LaunchMode))} disabled={disabled}>
      <SelectTrigger look="pill" aria-label="Mode">
        <OptionValue icon={<Icon className="size-4" />} caption="Mode"><SelectValue /></OptionValue>
      </SelectTrigger>
      <SelectContent className="w-72 max-w-[calc(100vw-16px)]">
        {modes.map((mode) => (
          <SelectItem key={mode.value} value={mode.value} disabled={Boolean(refused[mode.value])} description={refused[mode.value]?.reason ?? mode.description}>{mode.label}</SelectItem>
        ))}
        {setUp && (
          <>
            <SelectSeparator />
            {/* An action, not a value: no typed key reaches it. */}
            <SelectItem value={setUpItem} textValue={'\n'}>Set up {modeLabel(setUp.value)}…</SelectItem>
          </>
        )}
      </SelectContent>
    </Select>
  )
}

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
    <div className="flex flex-col gap-1.5">
      <Label asChild>
        <p id={`${id}-label`}>{label}</p>
      </Label>
      <RadioPills aria-labelledby={`${id}-label`} value={value ?? ''} onValueChange={(next) => onChange(next as LaunchMode)}>
        {modes.map((mode) => {
          const refusal = refused[mode.value]
          const item = (
            <RadioPillsItem
              key={mode.value}
              value={mode.value}
              disabled={Boolean(refusal)}
              aria-describedby={refusal ? `${id}-${mode.value}-description ${id}-${mode.value}-reason` : `${id}-${mode.value}-description`}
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
