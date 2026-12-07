import { useRef } from 'react'
import { Button } from '@/components/ui/button'
import { cn } from '@/lib/utils'
import type { TakeoverInteraction } from '@/routes/terminal/use-takeover'
import './control-button.css'

interface ControlButtonProps {
  ownsControl: boolean
  unavailable: boolean
  onTakeControl: () => void
  onReleaseControl: () => void
  takeover?: TakeoverInteraction
  className?: string
}

// One gesture is one action: a double click or double tap never requests and then cancels.
const pressGuardMs = 500

export function ControlButton({ ownsControl, unavailable, onTakeControl, onReleaseControl, takeover, className }: ControlButtonProps) {
  const lastPress = useRef(-Infinity)
  const requesting = !ownsControl && takeover?.phase !== undefined
  // Releasing under a pending request would end it as stale for both people; the holder answers it in the dialog.
  const asked = ownsControl && takeover?.phase !== undefined
  const { label, name = label, hint, act } = ownsControl
    ? { label: 'Release', hint: asked ? 'Accept or Deny the request in the dialog that opens in a moment' : 'Give up control so someone else can take it', act: onReleaseControl }
    : requesting
      ? { label: 'Cancel', name: 'Cancel request', hint: 'Cancel your request (Esc)', act: takeover.cancel }
      : takeover?.canStart
        ? { label: 'Request control', hint: 'The person in control can deny within 10 seconds. With no answer, control moves to you.', act: takeover.begin }
        : { label: 'Take control', hint: 'Steer the agent from this tab', act: onTakeControl }
  // A request can be cancelled even when control could not be taken now.
  const disabled = asked || unavailable && !requesting
  // The requester's fill marks the three-second notice; the sentence counts down the decision.
  const progress = requesting && takeover.phase === 'review' ? undefined : takeover?.progress
  // A forward-slash leading edge; background and covered text clip separately.
  const edge = (progress ?? 0) * 120 - 20
  const clipPath = `polygon(0 0, ${edge + 20}% 0, ${edge}% 100%, 0 100%)`

  return (
    <Button
      hint={hint}
      type="button"
      size="sm"
      variant="secondary"
      aria-label={name}
      aria-disabled={disabled}
      data-requesting={requesting || undefined}
      className={cn('terminal-control-button shrink-0', className)}
      onKeyDown={(event) => { if (event.repeat && event.key === 'Enter') event.preventDefault() }}
      onClick={() => {
        const now = performance.now()
        if (disabled || now - lastPress.current < pressGuardMs) return
        lastPress.current = now
        act()
      }}
    >
      <span className="terminal-control-label" aria-hidden="true">{label}</span>
      {progress !== undefined && progress > 0 && <>
        <span className="terminal-control-fill" style={{ clipPath }} aria-hidden="true" />
        <span className="terminal-control-covered" style={{ clipPath }} aria-hidden="true">{label}</span>
      </>}
    </Button>
  )
}
