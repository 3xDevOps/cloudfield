import { useShallow } from 'zustand/react/shallow'
import { restartHold } from '@/components/auto-update'
import { Button } from '@/components/ui/button'
import { Callout } from '@/components/ui/callout'
import { Code } from '@/components/ui/code'
import { api, type Api } from '@/lib/api'
import { useStore } from '@/store'
import { useCommandName } from '@/store/hooks'
import { applyClientUpdate, clientTarget, restartClient } from '@/store/updates'

/** An automatic update that runs beside unsent work, which the gate would unmount. */
export function UpdateCallout({ client = api }: { client?: Api }) {
  const cli = useCommandName()
  const shown = useStore((s) => s.updateBehindShell || s.restartHeld)
  const held = useStore((s) => s.restartHeld)
  const target = useStore(useShallow(clientTarget))
  if (!shown) return null
  const className = 'mx-2 mt-2 md:mt-0 md:mb-(--panel-gap)'
  const restart = held && <Button size="sm" variant="secondary" onClick={() => void restartClient(useStore, client)}>Restart now</Button>
  if (target.state === 'failed') {
    return (
      <Callout
        tone="failed"
        role="alert"
        title="The update failed."
        className={className}
        actions={restart || <Button size="sm" variant="secondary" onClick={() => void applyClientUpdate(useStore, client, restartHold())}>Update now</Button>}
      >
        {target.error}
      </Callout>
    )
  }
  if (target.state === 'ready_to_restart') {
    return (
      <Callout tone="done" role="status" title={`Cloudfield ${target.latest} is installed.`} className={className}>
        Restart <Code>{cli} gui</Code>, then reload this page.
      </Callout>
    )
  }
  return held ? (
    <Callout tone="review" role="status" title="Update ready. Restart to finish." className={className} actions={restart}>
      Restart now discards unsent text.
    </Callout>
  ) : (
    <Callout tone="working" role="status" title={target.state === 'restarting' ? 'Restarting…' : 'Updating Cloudfield…'} className={className}>
      The server needs a newer version.
    </Callout>
  )
}
