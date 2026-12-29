import { useState } from 'react'
import { useShallow } from 'zustand/react/shallow'
import { CopyableCommand } from '@/components/copyable-command'
import { Button } from '@/components/ui/button'
import { Callout } from '@/components/ui/callout'
import { useStore } from '@/store'
import { serverTooOld } from '@/store/updates'

const continueKey = 'cloudfield.server-too-old-continued'

/**
 * This client is newer than its server. Unlike the update gate nothing is refused, so it is a banner over the app: the
 * check can answer while a form is half filled, and the member may carry on. An admin updates the server. Continue
 * anyway is remembered per pair of versions.
 */
export function ServerTooOld() {
  const tooOld = useStore(useShallow((s) => serverTooOld(s.update, s.info?.server_version, s.info ?? undefined) ?? { client: '', server: '' }))
  const [continued, setContinued] = useState(() => {
    try {
      return window.localStorage.getItem(continueKey)
    } catch {
      return null
    }
  })
  const pair = `${tooOld.client}/${tooOld.server}`
  if (!tooOld.client || continued === pair) return null
  return (
    <ServerTooOldBanner
      client={tooOld.client}
      server={tooOld.server}
      onContinue={() => {
        try {
          window.localStorage.setItem(continueKey, pair)
        } catch {
          // Storage that cannot be written only brings the warning back next load.
        }
        setContinued(pair)
      }}
    />
  )
}

export function ServerTooOldBanner({
  client,
  server,
  onContinue,
}: {
  client: string
  server: string
  onContinue: () => void
}) {
  return (
    <Callout
      tone="warning"
      role="status"
      aria-label="This server is older than this app"
      title="This server is older than this app"
      className="mx-2 mt-2 md:mt-0 md:mb-(--panel-gap)"
      actions={(
        <Button size="sm" variant="secondary" onClick={onContinue}>
          Continue anyway
        </Button>
      )}
    >
      {client} app / {server} server. Newer screens may fail against it. A server admin updates it with:
      <span className="mt-2 block max-w-120">
        <CopyableCommand command="cloudfield server update" wrap />
      </span>
    </Callout>
  )
}
