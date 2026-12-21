// The template form stays with the palette: its open state is local to that
// host, not in the store's dialog union.

import { ClearDoneDialog } from '@/components/palette/clear-done-dialog'
import { CloseDialog } from '@/components/palette/close-dialog'
import { DiscardDialog } from '@/components/palette/discard-dialog'
import { CloseConfirmation } from '@/components/close-warnings'
import { ForwardDialog } from '@/components/palette/forward-dialog'
import { LaunchDialog } from '@/components/launch/launch-dialog'
import { InjectDialog } from '@/components/palette/inject-dialog'
import { WatchDialog } from '@/components/palette/watch-dialog'
import { ResumeChoice } from '@/routes/run/resume-action'
import { useRef } from 'react'
import { useLingering } from '@/components/ui/slide-out'
import { useStore } from '@/store'

export function PaletteDialogs() {
  const dialog = useStore((s) => s.paletteDialog)
  const identity = useStore((s) => s.identityKey)
  const draft = useStore((s) => s.launchDraft)
  const restores = useStore((s) => s.launchDraftRestores)
  const active = dialog === 'launch' || draft !== null
  const retained = useLingering(active)
  // Discarding starts a fresh form even if its closing slide has not finished.
  const opened = useRef({ open: false, count: 0 })
  if (active && !opened.current.open) opened.current.count++
  opened.current.open = active
  return (
    <>
      {/* A different member's launch starts over from their own accounts and saved choices; a restored draft remounts the form with it. */}
      {retained && <LaunchDialog key={`${identity ?? ''}:${opened.current.count}:${restores}`} open={dialog === 'launch'} />}
      {dialog === 'inject' && <InjectDialog />}
      {dialog === 'forward' && <ForwardDialog />}
      {dialog === 'close' && <CloseDialog />}
      {dialog === 'clear-done' && <ClearDoneDialog />}
      {dialog === 'discard' && <DiscardDialog />}
      {dialog === 'watch' && <WatchDialog />}
      <CloseConfirmation />
      <ResumeChoice />
    </>
  )
}
