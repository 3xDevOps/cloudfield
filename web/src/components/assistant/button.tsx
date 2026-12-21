import { Sparkles } from '@/components/icons'
import { Button } from '@/components/ui/button'
import { shortcutLabel } from '@/lib/keybindings'
import { useStore } from '@/store'
import { assistantSwitchOn, assistantWaiting } from '@/store/assistant'
import { canLaunch } from '@/lib/commands'
import { useCapability, useSelfRole } from '@/store/hooks'
import { UnreadMark } from '@/components/ui/status-dot'
import { cn } from '@/lib/utils'

export const assistantTriggerID = 'assistant-trigger'

export function assistantLabel(waiting: number, updates: number): string {
  const parts = []
  if (waiting > 0) parts.push(`${waiting} ${waiting === 1 ? 'request' : 'requests'} waiting`)
  if (updates > 0) parts.push(`${updates} ${updates === 1 ? 'update' : 'updates'}`)
  return ['Assistant', ...parts].join(', ')
}

/** The assistant runs on the server and assistant.prompt needs the Launch capability, so a computer linked to no server, or anyone who cannot start a run, is not offered the assistant, nor its settings. */
export function useAssistantAllowed(): boolean {
  const cap = useCapability()
  const role = useSelfRole()
  return role !== null && cap.hasMethod('assistant.status') && canLaunch({ cap, role })
}

/** Allowed, and the member's Use the Assistant switch is on: every assistant surface but its settings shows only then. */
export function useAssistantAvailable(): boolean {
  const allowed = useAssistantAllowed()
  const on = useStore(assistantSwitchOn)
  return allowed && on
}

/** Mounted in exactly one place at a time: the sidebar's action row, or the top bar when the sidebar is hidden. A phone has its Assistant tab instead. */
export function AssistantButton({ variant = 'ghost', className }: { variant?: 'ghost' | 'secondary'; className?: string }) {
  const supported = useAssistantAvailable()
  const open = useStore((s) => s.assistantOpen)
  const setOpen = useStore((s) => s.setAssistantOpen)
  const waiting = useStore(assistantWaiting)
  const updates = useStore((s) => s.assistantNotices)
  if (!supported) return null
  return (
    <span className="relative shrink-0">
      <Button
        id={assistantTriggerID}
        variant={variant}
        size="icon"
        label={assistantLabel(waiting, updates)}
        hint={`Assistant / ${shortcutLabel('assistant')}`}
        aria-expanded={open}
        aria-controls="assistant"
        onClick={() => setOpen(!open)}
        className={className}
      >
        <Sparkles />
      </Button>
      {waiting + updates > 0 && <UnreadMark className={cn('pointer-events-none absolute top-2 right-1.5', waiting > 0 && 'bg-state-needs-you')} />}
    </span>
  )
}
