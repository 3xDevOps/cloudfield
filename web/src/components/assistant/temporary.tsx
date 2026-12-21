import { useState } from 'react'
import { EyeOff } from '@/components/icons'
import { Button } from '@/components/ui/button'
import { api } from '@/lib/api'
import { message } from '@/lib/format'
import { useStore } from '@/store'

const temporaryBanner = "Temporary: the assistant won't read or save your preferences until New conversation."

export function TemporaryChatToggle({ temporary }: { temporary: boolean }) {
  const [busy, setBusy] = useState(false)
  return (
    <Button
      variant="ghost"
      size="icon-sm"
      label="Temporary chat"
      aria-pressed={temporary}
      disabled={busy}
      onClick={() => {
        const { identityKey, assistantGeneration } = useStore.getState()
        const current = () => useStore.getState().identityKey === identityKey && useStore.getState().assistantGeneration === assistantGeneration
        useStore.getState().setAssistantError(null)
        setBusy(true)
        api.assistantSettings({ temporary: !temporary }).then(
          (settings) => {
            const state = useStore.getState()
            if (current() && state.assistantStatus) state.setAssistantStatus({ ...state.assistantStatus, temporary: settings.temporary })
          },
          (err: unknown) => {
            if (current()) useStore.getState().setAssistantError(message(err))
          },
        ).finally(() => setBusy(false))
      }}
    >
      <EyeOff />
    </Button>
  )
}

export function TemporaryBanner() {
  const temporary = useStore((s) => s.assistantStatus?.temporary === true)
  return temporary ? (
    <p role="status" className="flex items-start gap-1.5 px-1 text-ui-sm text-muted">
      <span className="flex h-lh shrink-0 items-center"><EyeOff aria-hidden className="size-3.5 shrink-0 text-icon-faint" /></span>
      <span className="min-w-0">{temporaryBanner}</span>
    </p>
  ) : null
}
