import { useId } from 'react'
import { MessageSquare, Moon, SquareTerminal } from '@/components/icons'
import { modes, type Refusal } from '@/components/launch/modes'
import { stationFold } from '@/components/launch/station-fold'
import { Button } from '@/components/ui/button'
import { Label } from '@/components/ui/label'
import { RadioPills, RadioPillsItem } from '@/components/ui/radio-pills'
import { Tooltip } from '@/components/ui/tooltip'
import type { LaunchMode } from '@/lib/types'
import { cn } from '@/lib/utils'

const icons = { acp: MessageSquare, tui: SquareTerminal, headless: Moon }

/**
 * The mode as a segmented switch in New session's Agent station: each segment is its mode's icon, the chosen one also
 * its name, whose place keeps the width of the longest so the switch never changes width; a short line folds the name
 * away. A mode the agent cannot run is off with its reason in the tooltip, and Set up follows the switch where setup
 * can fix it.
 */
export function ModeSwitch({ value, onChange, refused = {}, onSetUp, disabled = false }: {
  value: LaunchMode
  onChange: (mode: LaunchMode) => void
  refused?: Partial<Record<LaunchMode, Refusal>>
  onSetUp: () => void
  disabled?: boolean
}) {
  const id = useId()
  const setUp = Object.values(refused).find((refusal) => refusal.setUp)
  return (
    <>
      {/* Never squeezed, so its track holds its segments; a short line folds the name instead. */}
      <span className="flex shrink-0">
        <RadioPills aria-label="Mode" value={value} onValueChange={(next) => onChange(next as LaunchMode)} disabled={disabled}>
          {modes.map((mode) => {
            const Icon = icons[mode.value]
            const refusal = refused[mode.value]
            const item = (
              <RadioPillsItem value={mode.value} aria-label={mode.label} disabled={Boolean(refusal)} {...(refusal && { 'aria-describedby': `${id}-${mode.value}` })}>
                <Icon aria-hidden />
                {refusal && <span id={`${id}-${mode.value}`} hidden>{refusal.reason}</span>}
                {mode.value === value && (
                  <span className={cn('grid', setUp ? stationFold.modeSetUp : stationFold.mode)}>
                    {modes.map((other) => <span key={other.value} aria-hidden className="invisible col-start-1 row-start-1">{other.label}</span>)}
                    <span className="col-start-1 row-start-1">{mode.label}</span>
                  </span>
                )}
              </RadioPillsItem>
            )
            // A disabled button fires no pointer events, so a refused segment's tooltip hangs on a wrapper.
            return (
              <Tooltip key={mode.value} content={`${mode.label}\n${refusal?.reason ?? mode.description}`}>
                {refusal ? <span className="inline-flex">{item}</span> : item}
              </Tooltip>
            )
          })}
        </RadioPills>
      </span>
      {setUp && <Button type="button" variant="link" size="sm" data-set-up="" hint={setUp.reason} disabled={disabled} onClick={onSetUp}>Set up</Button>}
    </>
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
