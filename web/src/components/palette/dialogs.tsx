// The template form stays with the palette: its open state is local to that
// host, not in the store's dialog union.

import { ClearDoneDialog } from '@/components/palette/clear-done-dialog'
import { CloseDialog } from '@/components/palette/close-dialog'
import { DiscardDialog } from '@/components/palette/discard-dialog'
import { CloseConfirmation } from '@/components/close-warnings'
import { ForwardDialog } from '@/components/palette/forward-dialog'
import { InjectDialog } from '@/components/palette/inject-dialog'
import { WatchDialog } from '@/components/palette/watch-dialog'
import { ResumeChoice } from '@/routes/run/resume-action'
import { useStore } from '@/store'

export function PaletteDialogs() {
  const dialog = useStore((s) => s.paletteDialog)
  return (
    <>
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
